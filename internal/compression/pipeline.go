package compression

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// MaxCompressionHeaderBytes caps X-Unified2API-Compression response header length.
	MaxCompressionHeaderBytes = 768

	defaultBreakerThreshold = 3
	defaultBreakerCooldown  = 30 * time.Second
)

// RequestInput describes one incoming inference request submitted to the compression pipeline.
type RequestInput struct {
	Protocol          Protocol
	Body              []byte
	ProviderID        string
	Model             string
	PrincipalID       string
	SessionID         string
	KeyOverride       *KeyOverride
	RequestHeader     string
	ForceLiveZone     bool
	IsPlayground      bool
	SupportsVision    *bool
	ModelContextLimit int
	RequestMaxTokens  int
	DryRun            bool
}

// AdaptiveBudgetInfo records context-budget target and escalation telemetry for one plan.
type AdaptiveBudgetInfo struct {
	Policy         string     `json:"policy"`
	Target         int        `json:"target"`
	HeadroomBefore int        `json:"headroom_before"`
	HeadroomAfter  int        `json:"headroom_after"`
	StagesApplied  []EngineID `json:"stages_applied,omitempty"`
	Fit            bool       `json:"fit"`
}

// CompressionPlan is the resolved deterministic execution plan for a request.
type CompressionPlan struct {
	Mode          Mode                `json:"mode"`
	Source        string              `json:"source"`
	ComboID       string              `json:"combo_id,omitempty"`
	Pipeline      []PipelineStep      `json:"pipeline,omitempty"`
	AllowLossy    bool                `json:"allow_lossy"`
	SkipReason    string              `json:"skip_reason,omitempty"`
	LanguagePacks []string            `json:"language_packs,omitempty"`
	OutputStyles  *OutputStylesConfig `json:"output_styles,omitempty"`
	Adaptive      *AdaptiveBudgetInfo `json:"adaptive,omitempty"`
}

// RequestOutcome is the fail-open output of compressing one request payload.
type RequestOutcome struct {
	Body        []byte          `json:"-"`
	Compressed  bool            `json:"compressed"`
	HeaderValue string          `json:"header_value,omitempty"`
	Stats       Stats           `json:"stats"`
	SkipReason  string          `json:"skip_reason,omitempty"`
	Plan        CompressionPlan `json:"plan"`
}

type breakerEntry struct {
	consecutiveFailures int
	openUntil           time.Time
	halfOpenProbing     bool
}

type engineBreaker struct {
	mu      sync.Mutex
	entries map[EngineID]*breakerEntry
	now     func() time.Time
}

func newEngineBreaker() *engineBreaker {
	return &engineBreaker{
		entries: make(map[EngineID]*breakerEntry),
		now:     time.Now,
	}
}

func resolveBreakerParams(cfg CircuitBreakerConfig) (enabled bool, threshold int, cooldown time.Duration) {
	if !cfg.Enabled {
		return false, 0, 0
	}
	threshold = cfg.FailureThreshold
	if threshold <= 0 {
		threshold = defaultBreakerThreshold
	}
	if cfg.CooldownSec <= 0 {
		cooldown = defaultBreakerCooldown
	} else {
		cooldown = time.Duration(cfg.CooldownSec) * time.Second
	}
	return true, threshold, cooldown
}

func (b *engineBreaker) canRun(id EngineID, cfg CircuitBreakerConfig) bool {
	if b == nil {
		return true
	}
	enabled, threshold, _ := resolveBreakerParams(cfg)
	if !enabled {
		return true
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	entry := b.entries[id]
	if entry == nil {
		return true
	}
	if entry.halfOpenProbing {
		return false
	}
	if entry.openUntil.IsZero() {
		return true
	}
	now := b.now()
	if !now.Before(entry.openUntil) {
		// Cooldown elapsed: transition to half-open with single-probe exclusivity so concurrent
		// callers do not stampede a recovering engine.
		entry.openUntil = time.Time{}
		entry.halfOpenProbing = true
		entry.consecutiveFailures = max(0, threshold-1)
		return true
	}
	return false
}

func (b *engineBreaker) recordFailure(id EngineID, cfg CircuitBreakerConfig) {
	if b == nil {
		return
	}
	enabled, threshold, cooldown := resolveBreakerParams(cfg)
	if !enabled {
		return
	}

	b.mu.Lock()
	defer b.mu.Unlock()
	entry := b.entries[id]
	if entry == nil {
		entry = &breakerEntry{}
		b.entries[id] = entry
	}
	entry.halfOpenProbing = false
	entry.consecutiveFailures++
	if entry.consecutiveFailures >= threshold {
		entry.openUntil = b.now().Add(cooldown)
	}
}

func (b *engineBreaker) recordSuccess(id EngineID, cfg CircuitBreakerConfig) {
	if b == nil || !cfg.Enabled {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if entry := b.entries[id]; entry != nil {
		entry.consecutiveFailures = 0
		entry.openUntil = time.Time{}
		entry.halfOpenProbing = false
	}
}

func (b *engineBreaker) reset(id EngineID) {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if id == "" {
		clear(b.entries)
		return
	}
	delete(b.entries, id)
}

func (b *engineBreaker) state(id EngineID) (failures int, open bool) {
	if b == nil {
		return 0, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	entry := b.entries[id]
	if entry == nil {
		return 0, false
	}
	isOpen := !entry.openUntil.IsZero() && b.now().Before(entry.openUntil)
	return entry.consecutiveFailures, isOpen
}

// NewDefaultRegistry creates a Registry pre-populated with all 8 built-in compression engines.
func NewDefaultRegistry(rtk *RtkEngine) *Registry {
	reg := NewRegistry()
	reg.Register(NewSessionDedupEngine())
	reg.Register(NewReadLifecycleEngine())
	reg.Register(NewLiteEngine())
	if rtk == nil {
		rtk = NewRtkEngine("")
	}
	reg.Register(rtk)
	reg.Register(NewHeadroomEngine())
	reg.Register(NewToolDescEngine())
	reg.Register(NewCavemanEngine())
	reg.Register(NewAggressiveEngine())
	return reg
}

// SafeLosslessPipeline returns the canonical lossless pipeline steps in priority order.
func SafeLosslessPipeline() []PipelineStep {
	return []PipelineStep{
		{Engine: EngineSessionDedup},
		{Engine: EngineReadLifecycle},
		{Engine: EngineLite},
		{Engine: EngineHeadroom},
	}
}

// adaptiveLadder defines the deterministic escalation ladder from cheapest/lossless to heaviest.
var adaptiveLadder = []PipelineStep{
	{Engine: EngineSessionDedup},
	{Engine: EngineReadLifecycle},
	{Engine: EngineLite},
	{Engine: EngineRTK, Intensity: string(RtkIntensityStandard)},
	{Engine: EngineHeadroom},
	{Engine: EngineCaveman, Intensity: string(CavemanIntensityFull)},
	{Engine: EngineAggressive},
}

var staticReductionFactors = map[EngineID]float64{
	EngineSessionDedup:  0.95,
	EngineReadLifecycle: 0.88,
	EngineLite:          0.92,
	EngineRTK:           0.85,
	EngineHeadroom:      0.80,
	EngineToolDesc:      0.95,
	EngineCaveman:       0.70,
	EngineAggressive:    0.55,
}

func expectedReductionFactor(id EngineID) float64 {
	if f, ok := staticReductionFactors[id]; ok {
		return f
	}
	return 0.90
}

// ComboLookupFunc resolves a combo by exact ID or case-insensitive name.
type ComboLookupFunc func(idOrName string) (Combo, bool)

// ResolvePlan determines the effective compression plan following strict deterministic precedence:
// 1. cfg.Enabled == false (hard kill)
// 2. Exclusions (provider/model glob)
// 3. Per-API-Key Override
// 4. Request Header X-Unified2API-Compression (when AllowRequestHeaderOverride || IsPlayground)
// 5. Active Combo (cfg.ActiveComboID)
// 6. Global cfg.Engines / cfg.StackedPipeline / cfg.DefaultMode
// 7. Adaptive Context Budget escalation (sets plan.Source = "adaptive" on escalation)
// 8. Auto-trigger fallback (when ContextBudget.Mode == "off")
func ResolvePlan(
	cfg Config,
	req RequestInput,
	estimatedTokens int,
	reg *Registry,
	lookupCombo ComboLookupFunc,
) CompressionPlan {
	// 1. Master switch is a hard kill: headers, key overrides, and adaptive cannot bypass it.
	if !cfg.Enabled {
		return CompressionPlan{
			Mode:       ModeOff,
			Source:     "off",
			SkipReason: "disabled",
		}
	}

	// 2. Model/provider exclusions.
	if IsExcluded(req.ProviderID, req.Model, cfg.Exclusions) {
		return CompressionPlan{
			Mode:       ModeOff,
			Source:     "excluded",
			SkipReason: "excluded",
		}
	}

	var (
		plan            CompressionPlan
		explicitOff     bool
		explicitSource  bool
		resolvedByLayer bool
	)

	// 3. Per-API-Key override.
	if req.KeyOverride != nil {
		ov := req.KeyOverride
		ovMode := strings.ToLower(strings.TrimSpace(ov.Mode))
		if (ov.Enabled != nil && !*ov.Enabled) || ovMode == "off" {
			return CompressionPlan{
				Mode:       ModeOff,
				Source:     "api-key",
				SkipReason: "api_key_disabled",
			}
		}
		switch ovMode {
		case "safe":
			plan = CompressionPlan{
				Mode:       ModeStacked,
				Source:     "api-key",
				Pipeline:   SafeLosslessPipeline(),
				AllowLossy: false,
			}
			explicitSource = true
			resolvedByLayer = true
		case "combo":
			if ov.ComboID != "" {
				if lookupCombo != nil {
					if combo, ok := lookupCombo(ov.ComboID); ok && len(combo.Pipeline) > 0 {
						plan = planFromCombo(combo, "api-key", comboAllowsLossy(combo, reg))
						explicitSource = true
						resolvedByLayer = true
					}
				}
				if !resolvedByLayer {
					// Fail closed to lossless-only when an API key's pinned combo is missing;
					// never fall through to Layer 4 RequestHeader or lossy operator defaults.
					plan = CompressionPlan{
						Mode:       ModeStacked,
						Source:     "api-key",
						Pipeline:   SafeLosslessPipeline(),
						AllowLossy: false,
					}
					explicitSource = true
					resolvedByLayer = true
				}
			}
		}
	}

	// 4. Request header X-Unified2API-Compression.
	if !resolvedByLayer && strings.TrimSpace(req.RequestHeader) != "" && (cfg.AllowRequestHeaderOverride || req.IsPlayground) {
		if headerPlan, matched, isOff := resolveHeaderPlan(cfg, req.RequestHeader, reg, lookupCombo); matched {
			plan = headerPlan
			explicitOff = isOff
			explicitSource = true
			resolvedByLayer = true
		}
	}

	if explicitOff {
		return plan
	}

	// 5 & 6. Operator baseline (Active Combo -> Global Engines -> StackedPipeline / DefaultMode).
	if !resolvedByLayer {
		plan = resolveOperatorBaselinePlan(cfg, reg, lookupCombo)
	}

	// 7. Adaptive Context Budget (replaces auto-trigger when mode != "off").
	cbMode := strings.ToLower(strings.TrimSpace(cfg.ContextBudget.Mode))
	cbPolicy := strings.ToLower(strings.TrimSpace(cfg.ContextBudget.Policy))
	effectiveContextLimit := req.ModelContextLimit
	if effectiveContextLimit <= 0 {
		effectiveContextLimit = InferModelContextLimit(req.ProviderID, req.Model)
	}
	if cbMode != "" && cbMode != "off" && (cbPolicy == "absolute" || effectiveContextLimit > 0) {
		plan = applyAdaptiveContextBudget(plan, cfg.ContextBudget, estimatedTokens, effectiveContextLimit, req.RequestMaxTokens, reg, explicitSource)
		return plan
	}

	// 8. Auto-trigger when adaptive context budget is off: ensure at least cfg.AutoTriggerMode
	// runs whenever the request exceeds AutoTriggerTokens (unless an explicit override or active
	// combo was chosen, or the current baseline is already as aggressive or stronger).
	if (cbMode == "" || cbMode == "off") && cfg.AutoTriggerTokens > 0 && estimatedTokens >= cfg.AutoTriggerTokens {
		if !explicitSource && plan.Source != "active-combo" && cfg.AutoTriggerMode != "" && cfg.AutoTriggerMode != ModeOff {
			autoSteps := stepsForMode(cfg.AutoTriggerMode, cfg)
			if len(autoSteps) > 0 && (plan.Mode == ModeOff || modeAggressivenessRank(cfg.AutoTriggerMode, cfg, reg) > planAggressivenessRank(plan, cfg, reg)) {
				plan = CompressionPlan{
					Mode:       cfg.AutoTriggerMode,
					Source:     "auto-trigger",
					Pipeline:   autoSteps,
					AllowLossy: modeAllowsLossy(cfg.AutoTriggerMode, cfg),
				}
			}
		}
	}

	return plan
}

func resolveHeaderPlan(
	cfg Config,
	header string,
	reg *Registry,
	lookupCombo ComboLookupFunc,
) (plan CompressionPlan, matched bool, isOff bool) {
	h := strings.TrimSpace(header)
	if h == "" {
		return CompressionPlan{}, false, false
	}
	lower := strings.ToLower(h)

	switch lower {
	case "off":
		return CompressionPlan{
			Mode:       ModeOff,
			Source:     "request-header",
			SkipReason: "header_off",
		}, true, true

	case "safe":
		return CompressionPlan{
			Mode:       ModeStacked,
			Source:     "request-header",
			Pipeline:   SafeLosslessPipeline(),
			AllowLossy: false,
		}, true, false

	case "allow-lossy":
		base := resolveOperatorBaselinePlan(cfg, reg, lookupCombo)
		if base.Mode == ModeOff || len(base.Pipeline) == 0 {
			if len(cfg.StackedPipeline) > 0 {
				base.Mode = ModeStacked
				base.Pipeline = slices.Clone(cfg.StackedPipeline)
			} else {
				base.Mode = ModeStacked
				base.Pipeline = SafeLosslessPipeline()
			}
		}
		base.Source = "request-header"
		base.AllowLossy = true
		base.SkipReason = ""
		return base, true, false

	case "default":
		base := resolveGlobalConfigPlan(cfg, reg)
		base.Source = "request-header"
		return base, true, base.Mode == ModeOff
	}

	if strings.HasPrefix(lower, "engine:") {
		spec := strings.TrimSpace(lower[len("engine:"):])
		if spec == "" {
			return CompressionPlan{}, false, false
		}
		engPart := spec
		intensity := ""
		if colon := strings.IndexByte(spec, ':'); colon != -1 {
			engPart = strings.TrimSpace(spec[:colon])
			intensity = strings.TrimSpace(spec[colon+1:])
		}
		engID := EngineID(engPart)
		if !IsValidEngineID(engID) {
			return CompressionPlan{}, false, false
		}
		if err := validateEngineLevel(engID, intensity); err != nil {
			intensity = ""
		}
		return CompressionPlan{
			Mode:       ModeStacked,
			Source:     "request-header",
			Pipeline:   []PipelineStep{{Engine: engID, Intensity: intensity}},
			AllowLossy: true,
		}, true, false
	}

	comboTarget := h
	if strings.HasPrefix(lower, "combo:") {
		comboTarget = strings.TrimSpace(h[len("combo:"):])
	}
	if comboTarget != "" && lookupCombo != nil {
		if combo, ok := lookupCombo(comboTarget); ok && len(combo.Pipeline) > 0 {
			return planFromCombo(combo, "request-header", comboAllowsLossy(combo, reg)), true, false
		}
	}

	return CompressionPlan{}, false, false
}

func resolveOperatorBaselinePlan(cfg Config, reg *Registry, lookupCombo ComboLookupFunc) CompressionPlan {
	// 5. Active Combo.
	if activeID := strings.TrimSpace(cfg.ActiveComboID); activeID != "" && lookupCombo != nil {
		if combo, ok := lookupCombo(activeID); ok && len(combo.Pipeline) > 0 {
			return planFromCombo(combo, "active-combo", comboAllowsLossy(combo, reg))
		}
	}
	// 6. Global cfg.Engines / StackedPipeline / DefaultMode.
	return resolveGlobalConfigPlan(cfg, reg)
}

func comboAllowsLossy(combo Combo, reg *Registry) bool {
	return planHasLossyEngine(combo.Pipeline, reg)
}

func resolveGlobalConfigPlan(cfg Config, reg *Registry) CompressionPlan {
	enabledSteps := make([]PipelineStep, 0, len(cfg.Engines))
	for id, toggle := range cfg.Engines {
		if !toggle.Enabled || !IsValidEngineID(id) {
			continue
		}
		enabledSteps = append(enabledSteps, PipelineStep{
			Engine:    id,
			Intensity: strings.ToLower(strings.TrimSpace(toggle.Level)),
		})
	}
	if len(enabledSteps) > 0 {
		sortPipelineStepsByPriority(enabledSteps, reg)
		return CompressionPlan{
			Mode:       ModeStacked,
			Source:     "global-engines",
			Pipeline:   enabledSteps,
			AllowLossy: true,
		}
	}

	if cfg.DefaultMode == ModeStacked && len(cfg.StackedPipeline) > 0 {
		return CompressionPlan{
			Mode:       ModeStacked,
			Source:     "default",
			Pipeline:   slices.Clone(cfg.StackedPipeline),
			AllowLossy: true,
		}
	}

	if cfg.DefaultMode != "" && cfg.DefaultMode != ModeOff {
		steps := stepsForMode(cfg.DefaultMode, cfg)
		if len(steps) > 0 {
			return CompressionPlan{
				Mode:       cfg.DefaultMode,
				Source:     "default",
				Pipeline:   steps,
				AllowLossy: modeAllowsLossy(cfg.DefaultMode, cfg),
			}
		}
	}

	return CompressionPlan{
		Mode:       ModeOff,
		Source:     "off",
		SkipReason: "no_engines_enabled",
	}
}

func planFromCombo(combo Combo, source string, allowLossy bool) CompressionPlan {
	var osCfg *OutputStylesConfig
	if combo.OutputStyles.Enabled && len(combo.OutputStyles.Styles) > 0 {
		copied := OutputStylesConfig{
			Enabled:     combo.OutputStyles.Enabled,
			AutoClarity: combo.OutputStyles.AutoClarity,
			Styles:      slices.Clone(combo.OutputStyles.Styles),
		}
		osCfg = &copied
	}
	return CompressionPlan{
		Mode:          ModeStacked,
		Source:        source,
		ComboID:       combo.ID,
		Pipeline:      slices.Clone(combo.Pipeline),
		AllowLossy:    allowLossy,
		LanguagePacks: slices.Clone(combo.LanguagePacks),
		OutputStyles:  osCfg,
	}
}

func stepsForMode(mode Mode, cfg Config) []PipelineStep {
	switch mode {
	case ModeLite:
		return []PipelineStep{{Engine: EngineLite}}
	case ModeStandard:
		return []PipelineStep{{Engine: EngineCaveman, Intensity: string(cfg.Caveman.Intensity)}}
	case ModeRTK:
		return []PipelineStep{{Engine: EngineRTK, Intensity: string(cfg.RTK.Intensity)}}
	case ModeAggressive:
		return []PipelineStep{{Engine: EngineAggressive}}
	case ModeStacked:
		if len(cfg.StackedPipeline) > 0 {
			return slices.Clone(cfg.StackedPipeline)
		}
		return SafeLosslessPipeline()
	default:
		return nil
	}
}

func modeAllowsLossy(mode Mode, cfg Config) bool {
	switch mode {
	case ModeStandard, ModeRTK, ModeAggressive, ModeStacked:
		return true
	case ModeLite:
		return cfg.Lite.CompressToolResults
	default:
		return false
	}
}

func applyAdaptiveContextBudget(
	basePlan CompressionPlan,
	budgetCfg ContextBudgetConfig,
	estimatedTokens int,
	modelContextLimit int,
	requestMaxTokens int,
	reg *Registry,
	explicitSource bool,
) CompressionPlan {
	target := computeAdaptiveTarget(budgetCfg, modelContextLimit, requestMaxTokens)
	if target <= 0 {
		return basePlan
	}

	headroomBefore := target - estimatedTokens
	info := &AdaptiveBudgetInfo{
		Policy:         budgetCfg.Policy,
		Target:         target,
		HeadroomBefore: headroomBefore,
		HeadroomAfter:  headroomBefore,
		Fit:            headroomBefore >= 0,
	}

	// Already fits budget: never over-compress.
	if headroomBefore >= 0 {
		basePlan.Adaptive = info
		return basePlan
	}

	// Explicit lossless-only requests (header "safe" or KeyOverride{Mode:"safe"}) MUST NEVER
	// be escalated to lossy engines in either "floor" or "replace-autotrigger" mode.
	if explicitSource && !basePlan.AllowLossy {
		basePlan.Adaptive = info
		return basePlan
	}

	// replace-autotrigger defers to any explicit override or operator lossy plan, while still
	// escalating off or lossless-only operator defaults.
	if strings.EqualFold(budgetCfg.Mode, "replace-autotrigger") &&
		basePlan.Mode != ModeOff &&
		(explicitSource || (basePlan.AllowLossy && planHasLossyEngine(basePlan.Pipeline, reg))) {
		basePlan.Adaptive = info
		return basePlan
	}

	baseSet := make(map[EngineID]struct{}, len(basePlan.Pipeline))
	for _, st := range basePlan.Pipeline {
		baseSet[st.Engine] = struct{}{}
	}

	current := estimatedTokens
	var applied []PipelineStep
	var appliedIDs []EngineID

	for _, stage := range adaptiveLadder {
		_, alreadyInBase := baseSet[stage.Engine]
		// Skip engines already present in basePlan except Lite when upgrading lossless->lossy.
		if alreadyInBase && !(stage.Engine == EngineLite && !basePlan.AllowLossy) {
			continue
		}
		current = int(math.Round(float64(current) * expectedReductionFactor(stage.Engine)))
		applied = append(applied, stage)
		appliedIDs = append(appliedIDs, stage.Engine)
		if current <= target {
			break
		}
	}

	info.StagesApplied = appliedIDs
	info.HeadroomAfter = target - current
	info.Fit = current <= target

	if len(applied) == 0 {
		basePlan.Adaptive = info
		return basePlan
	}

	mergedByID := make(map[EngineID]PipelineStep, len(basePlan.Pipeline)+len(applied))
	for _, st := range basePlan.Pipeline {
		mergedByID[st.Engine] = st
	}
	for _, st := range applied {
		if existing, ok := mergedByID[st.Engine]; !ok || (existing.Intensity == "" && st.Intensity != "") {
			mergedByID[st.Engine] = st
		}
	}

	merged := make([]PipelineStep, 0, len(mergedByID))
	for _, st := range mergedByID {
		merged = append(merged, st)
	}
	sortPipelineStepsByPriority(merged, reg)

	// Explicitly fix OmniRoute's bug by always tagging escalated plans with Source = "adaptive".
	return CompressionPlan{
		Mode:          ModeStacked,
		Source:        "adaptive",
		ComboID:       basePlan.ComboID,
		Pipeline:      merged,
		AllowLossy:    true,
		LanguagePacks: basePlan.LanguagePacks,
		OutputStyles:  basePlan.OutputStyles,
		Adaptive:      info,
	}
}

// InferModelContextLimit returns a conservative context-window token limit for
// well-known model families when the caller does not supply ModelContextLimit.
func InferModelContextLimit(provider, model string) int {
	m := strings.ToLower(strings.TrimSpace(model))
	p := strings.ToLower(strings.TrimSpace(provider))
	if m == "" && p == "" {
		return 0
	}
	switch {
	case strings.Contains(m, "gemini"):
		return 1_000_000
	case strings.Contains(m, "claude"):
		return 200_000
	case strings.Contains(m, "gpt-4.1"):
		return 1_000_000
	case strings.Contains(m, "gpt-5") || hasModelFamilyToken(m, "o3") || hasModelFamilyToken(m, "o4"):
		return 200_000
	case strings.Contains(m, "gpt-4o") || hasModelFamilyToken(m, "o1") ||
		strings.Contains(m, "deepseek") || strings.Contains(m, "qwen") ||
		strings.Contains(m, "llama") || strings.Contains(m, "mistral") ||
		strings.Contains(m, "kimi") || strings.Contains(m, "glm") ||
		strings.Contains(m, "minimax"):
		return 128_000
	default:
		return 0
	}
}

func hasModelFamilyToken(model, token string) bool {
	if model == "" || token == "" {
		return false
	}
	search := model
	offset := 0
	for {
		idx := strings.Index(search[offset:], token)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(token)
		leftOK := start == 0 || isModelTokenBoundary(search[start-1])
		rightOK := end == len(search) || isModelTokenBoundary(search[end])
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isModelTokenBoundary(b byte) bool {
	return b == '/' || b == '-' || b == '_' || b == '.' || b == ':'
}

func computeAdaptiveTarget(cfg ContextBudgetConfig, modelContextLimit, requestMaxTokens int) int {
	policy := strings.ToLower(strings.TrimSpace(cfg.Policy))
	if policy == "absolute" {
		if cfg.AbsoluteBudget <= 0 {
			return 0
		}
		target := max(minAbsoluteBudget, cfg.AbsoluteBudget)
		if modelContextLimit > 0 && modelContextLimit < target {
			return modelContextLimit
		}
		return target
	}
	if modelContextLimit <= 0 {
		return 0
	}
	switch policy {
	case "percentage":
		pct := cfg.Percentage
		if pct <= 0 || pct > 1 {
			pct = 0.75
		}
		return max(1, int(math.Floor(float64(modelContextLimit)*pct)))

	default: // "reserve-output"
		reserve := cfg.OutputReserve
		if requestMaxTokens > reserve {
			reserve = requestMaxTokens
		}
		target := modelContextLimit - reserve - cfg.SafetyMargin
		if target < 1 {
			return 1
		}
		return target
	}
}

func planHasLossyEngine(steps []PipelineStep, reg *Registry) bool {
	for _, st := range steps {
		if reg != nil {
			if eng, ok := reg.Get(st.Engine); ok && eng.Meta().Lossy {
				return true
			}
			continue
		}
		switch st.Engine {
		case EngineRTK, EngineToolDesc, EngineCaveman, EngineAggressive:
			return true
		}
	}
	return false
}

func engineAggressivenessRank(id EngineID, allowLossy bool) int {
	switch id {
	case EngineSessionDedup, EngineReadLifecycle, EngineHeadroom:
		return 10
	case EngineLite:
		if allowLossy {
			return 20
		}
		return 15
	case EngineRTK:
		return 30
	case EngineToolDesc:
		return 35
	case EngineCaveman:
		return 40
	case EngineAggressive:
		return 50
	default:
		return 10
	}
}

func planAggressivenessRank(plan CompressionPlan, cfg Config, reg *Registry) int {
	if plan.Mode == ModeOff || len(plan.Pipeline) == 0 {
		return 0
	}
	best := 0
	for _, st := range plan.Pipeline {
		if !plan.AllowLossy && planHasLossyEngine([]PipelineStep{st}, reg) {
			continue
		}
		r := engineAggressivenessRank(st.Engine, plan.AllowLossy && cfg.Lite.CompressToolResults)
		if r > best {
			best = r
		}
	}
	return best
}

func modeAggressivenessRank(mode Mode, cfg Config, reg *Registry) int {
	if mode == "" || mode == ModeOff {
		return 0
	}
	steps := stepsForMode(mode, cfg)
	return planAggressivenessRank(CompressionPlan{
		Mode:       mode,
		Pipeline:   steps,
		AllowLossy: modeAllowsLossy(mode, cfg),
	}, cfg, reg)
}

func sortPipelineStepsByPriority(steps []PipelineStep, reg *Registry) {
	priorityOf := func(id EngineID) int {
		if reg != nil {
			if eng, ok := reg.Get(id); ok {
				return eng.Meta().StackPriority
			}
		}
		switch id {
		case EngineSessionDedup:
			return 3
		case EngineReadLifecycle:
			return 4
		case EngineLite:
			return 5
		case EngineRTK:
			return 10
		case EngineHeadroom:
			return 15
		case EngineToolDesc:
			return 18
		case EngineCaveman:
			return 20
		case EngineAggressive:
			return 30
		default:
			return 100
		}
	}
	sort.SliceStable(steps, func(i, j int) bool {
		pi, pj := priorityOf(steps[i].Engine), priorityOf(steps[j].Engine)
		if pi != pj {
			return pi < pj
		}
		return steps[i].Engine < steps[j].Engine
	})
}

type pipelineExecutionResult struct {
	outcome               RequestOutcome
	payload               *AdaptedPayload
	riskCategories        map[string]int
	fidelityRejectedCount int
}

// ExecutePipeline runs Output Styles, LiveZone prefix-freeze, RiskGate masking, the stacked
// engine pipeline (with panic recovery, per-engine circuit breaker, and Lossy FidelityGate),
// RiskGate restoration, InflationGuard, LiveZone storage, and wire restoration.
func ExecutePipeline(
	ctx context.Context,
	originalBody []byte,
	p *AdaptedPayload,
	cfg Config,
	plan CompressionPlan,
	req RequestInput,
	reg *Registry,
	liveZone *LiveZoneCache,
	breaker *engineBreaker,
) pipelineExecutionResult {
	start := time.Now()
	origTokens := estimateTotalPayloadTokens(p)

	stats := Stats{
		OriginalTokens:   origTokens,
		CompressedTokens: origTokens,
		Mode:             plan.Mode,
		Source:           plan.Source,
		ComboID:          plan.ComboID,
	}

	if p == nil || plan.Mode == ModeOff {
		stats.DurationMs = time.Since(start).Milliseconds()
		header := ""
		if cfg.Enabled && plan.Source != "" && plan.Source != "off" {
			header = FormatCompressionHeader(plan, stats)
		}
		return pipelineExecutionResult{
			outcome: RequestOutcome{
				Body:        originalBody,
				Compressed:  false,
				HeaderValue: header,
				Stats:       stats,
				SkipReason:  plan.SkipReason,
				Plan:        plan,
			},
			payload: p,
		}
	}

	// Build effective config with combo-level language pack overrides.
	execCfg := *CloneConfig(&cfg)
	if len(plan.LanguagePacks) > 0 {
		execCfg.Caveman.EnabledLanguagePacks = slices.Clone(plan.LanguagePacks)
	}
	effectiveStyles := execCfg.OutputStyles
	if plan.OutputStyles != nil && plan.OutputStyles.Enabled && len(plan.OutputStyles.Styles) > 0 {
		effectiveStyles = *plan.OutputStyles
	}

	// 1. Apply Output Styles BEFORE LiveZone & input engines so LiveZone hashes include
	//    deterministic Output Styles consistently across turns.
	osRes := ApplyOutputStyles(p, effectiveStyles, execCfg.Caveman)
	if osRes.Applied {
		stats.OutputStylesApplied = slices.Clone(osRes.AppliedIDs)
	} else if osRes.BypassReason != "" {
		stats.OutputStyleBypass = osRes.BypassReason
	}

	// 2. Cache-aware system prompt protection.
	hasCache := HasEffectiveCache(p, req.ProviderID)
	preserveSystem := ResolveSystemPromptProtected(execCfg.PreserveSystemPromptMode, hasCache)

	// 3. LiveZone prefix-freeze (enabled globally OR forced for Gemini MultiTurn).
	liveZoneActive := (execCfg.Guardrails.LiveZone.Enabled || req.ForceLiveZone) && liveZone != nil && len(p.Messages) > 0
	var (
		lzKey        LiveZoneKey
		rawSysHash   string
		rawMsgHashes []string
		lzTTL        = time.Duration(max(1, execCfg.CacheMinutes)) * time.Minute
		liveStartIdx int
	)
	if liveZoneActive {
		rawSysHash, rawMsgHashes = ComputeMessageHashes(p)
		sessionKey := strings.TrimSpace(req.SessionID)
		if sessionKey == "" && len(rawMsgHashes) > 0 {
			// Isolate concurrent sessions without explicit session headers using first-turn hash.
			prefix := rawMsgHashes[0]
			if len(prefix) > 16 {
				prefix = prefix[:16]
			}
			sessionKey = "auto:" + prefix
		}
		lzKey = LiveZoneKey{
			PrincipalID: strings.TrimSpace(req.PrincipalID),
			SessionID:   sessionKey,
			ProviderID:  strings.ToLower(strings.TrimSpace(req.ProviderID)),
			Protocol:    string(p.Protocol),
			VariantHash: computeLiveZoneVariantHash(plan, preserveSystem, effectiveStyles),
		}
		if !req.DryRun {
			frozen := liveZone.TryFreezePrefix(lzKey, p, lzTTL)
			if frozen.Hit {
				stats.LiveZoneHit = true
				liveStartIdx = frozen.LiveStartIndex
			}
		}
	}

	// Capture post-OutputStyles + post-LiveZone baseline BEFORE RiskGate masking so an input-engine
	// inflation rollback preserves both intentional Output Styles and any frozen prefix cleanly.
	engineStartTokens := estimateTotalPayloadTokens(p)
	var postStylesSnapshot *AdaptedPayload
	if osRes.Applied {
		if snap, err := p.Clone(); err == nil {
			postStylesSnapshot = snap
		}
	}

	// 4. RiskGate masking across all text slots, guaranteed restore in defer AND before InflationGuard.
	riskState, riskStats := ApplyRiskMask(p, execCfg.Guardrails.RiskGate)
	stats.RiskMaskedCount = riskStats.MaskedCount
	hasRiskMasks := riskState != nil && len(riskState.blocks) > 0
	riskRestored := false
	restoreRiskOnce := func(target *AdaptedPayload) {
		if !riskRestored && riskState != nil && target != nil {
			riskState.Restore(target)
			riskRestored = true
		}
	}
	defer func() {
		restoreRiskOnce(p)
	}()

	// 5. Stacked engine loop.
	var (
		allTechniques         []string
		allRules              []string
		allWarnings           []string
		allErrors             []string
		allRawPointers        []RawOutputPointer
		anyEngineMutated      bool
		fidelityRejectedCount int
	)

	for _, step := range plan.Pipeline {
		if ctx != nil && ctx.Err() != nil {
			break
		}
		if reg == nil {
			break
		}
		eng, ok := reg.Get(step.Engine)
		if !ok || eng == nil {
			continue
		}
		meta := eng.Meta()
		if !plan.AllowLossy && meta.Lossy {
			continue
		}

		beforeTok := estimateTotalPayloadTokens(p)
		if breaker != nil && !breaker.canRun(step.Engine, execCfg.Guardrails.CircuitBreaker) {
			stats.EngineBreakdown = append(stats.EngineBreakdown, EngineBreakdown{
				Engine:           step.Engine,
				OriginalTokens:   beforeTok,
				CompressedTokens: beforeTok,
				Rejected:         true,
				RejectReason:     "circuit_breaker_open",
			})
			continue
		}

		// Clone full payload before every step so rollback on panic, error, dropped RiskGate
		// sentinel, or FidelityGate rejection restores structural fields (tools, media, slots)
		// losslessly.
		var beforeClone *AdaptedPayload
		if cl, err := p.Clone(); err == nil {
			beforeClone = cl
		}
		checkFidelity := execCfg.Guardrails.FidelityGate.Enabled && meta.Lossy

		stepOpts := ApplyOptions{
			Config:               execCfg,
			Intensity:            step.Intensity,
			LiveStartIndex:       liveStartIdx,
			PreserveSystemPrompt: preserveSystem,
			SupportsVision:       req.SupportsVision,
			AllowLossy:           plan.AllowLossy,
			ProviderID:           req.ProviderID,
			Model:                req.Model,
		}

		stepStart := time.Now()
		stepStats, stepErr := runEngineSafely(ctx, eng, p, stepOpts)
		stepDurMs := time.Since(stepStart).Milliseconds()

		if stepErr != nil {
			if breaker != nil {
				breaker.recordFailure(step.Engine, execCfg.Guardrails.CircuitBreaker)
			}
			if beforeClone != nil {
				p = beforeClone
			}
			stats.EngineBreakdown = append(stats.EngineBreakdown, EngineBreakdown{
				Engine:           step.Engine,
				OriginalTokens:   beforeTok,
				CompressedTokens: beforeTok,
				DurationMs:       stepDurMs,
				Rejected:         true,
				RejectReason:     stepErr.Error(),
			})
			allWarnings = append(allWarnings, fmt.Sprintf("engine %s skipped: %v", step.Engine, stepErr))
			continue
		}

		if breaker != nil {
			breaker.recordSuccess(step.Engine, execCfg.Guardrails.CircuitBreaker)
		}

		// RiskGate sentinel integrity is enforced independently of FidelityGate.Enabled so
		// engines can never drop or mangle masked secrets when FidelityGate is disabled.
		if hasRiskMasks && beforeClone != nil && hasDroppedRiskSentinel(beforeClone, p, riskState) {
			p = beforeClone
			stats.EngineBreakdown = append(stats.EngineBreakdown, EngineBreakdown{
				Engine:           step.Engine,
				OriginalTokens:   beforeTok,
				CompressedTokens: beforeTok,
				DurationMs:       stepDurMs,
				Rejected:         true,
				RejectReason:     "dropped risk-masked secret sentinel",
			})
			allWarnings = append(allWarnings, fmt.Sprintf("risk gate rejected %s: dropped risk-masked secret sentinel", step.Engine))
			continue
		}

		// FidelityGate runs strictly for Lossy engines so lossless Headroom TSV conversions
		// are never falsely rejected by JSON-key checks.
		if checkFidelity && beforeClone != nil {
			if fid := VerifyFidelity(beforeClone, p, execCfg.Guardrails.FidelityGate); !fid.Passed {
				p = beforeClone
				fidelityRejectedCount++
				stats.EngineBreakdown = append(stats.EngineBreakdown, EngineBreakdown{
					Engine:           step.Engine,
					OriginalTokens:   beforeTok,
					CompressedTokens: beforeTok,
					DurationMs:       stepDurMs,
					Rejected:         true,
					RejectReason:     fid.Reason,
				})
				allWarnings = append(allWarnings, fmt.Sprintf("fidelity gate rejected %s: %s", step.Engine, fid.Reason))
				continue
			}
		}

		afterTok := estimateTotalPayloadTokens(p)
		if step.Engine == EngineToolDesc && stepStats.CompressedTokens < stepStats.OriginalTokens {
			// ToolDescEngine tracks description token counts directly.
			if afterTok == beforeTok {
				afterTok = max(0, beforeTok-(stepStats.OriginalTokens-stepStats.CompressedTokens))
			}
		}

		stepPct := 0.0
		if beforeTok > 0 && afterTok < beforeTok {
			stepPct = round2(float64(beforeTok-afterTok) * 100.0 / float64(beforeTok))
		}
		if afterTok != beforeTok || len(stepStats.TechniquesUsed) > 0 || len(stepStats.RulesApplied) > 0 {
			anyEngineMutated = true
		}

		stats.EngineBreakdown = append(stats.EngineBreakdown, EngineBreakdown{
			Engine:           step.Engine,
			OriginalTokens:   beforeTok,
			CompressedTokens: afterTok,
			SavingsPercent:   stepPct,
			TechniquesUsed:   slices.Clone(stepStats.TechniquesUsed),
			RulesApplied:     slices.Clone(stepStats.RulesApplied),
			DurationMs:       stepDurMs,
		})
		allTechniques = append(allTechniques, stepStats.TechniquesUsed...)
		allRules = append(allRules, stepStats.RulesApplied...)
		allWarnings = append(allWarnings, stepStats.ValidationWarnings...)
		allErrors = append(allErrors, stepStats.ValidationErrors...)
		allRawPointers = append(allRawPointers, stepStats.RawOutputPointers...)
		stats.PreservedBlockCount += stepStats.PreservedBlockCount
		if stepStats.FallbackApplied {
			stats.FallbackApplied = true
		}
	}

	// 6. Restore RiskGate sentinels BEFORE InflationGuard, LiveZone caching, and Restore().
	restoreRiskOnce(p)

	stats.TechniquesUsed = uniqueStrings(allTechniques)
	stats.RulesApplied = uniqueStrings(allRules)
	stats.ValidationWarnings = uniqueStrings(allWarnings)
	stats.ValidationErrors = uniqueStrings(allErrors)
	stats.RawOutputPointers = allRawPointers

	// Fail-open guard: ensure no mangled/unrestored RiskGate sentinel ever escapes into output JSON.
	if hasRiskMasks && hasResidualRiskSentinel(p) {
		stats.FallbackApplied = true
		stats.OriginalTokens = origTokens
		stats.CompressedTokens = origTokens
		stats.TokensSaved = 0
		stats.SavingsPercent = 0
		stats.ValidationWarnings = uniqueStrings(append(stats.ValidationWarnings, "risk gate detected unrestored sentinel; reverted to original payload"))
		stats.DurationMs = time.Since(start).Milliseconds()
		return pipelineExecutionResult{
			outcome: RequestOutcome{
				Body:        originalBody,
				Compressed:  false,
				HeaderValue: FormatCompressionHeader(plan, stats),
				Stats:       stats,
				Plan:        plan,
			},
			payload:               nil,
			riskCategories:        riskStats.Categories,
			fidelityRejectedCount: fidelityRejectedCount,
		}
	}

	// 7. InflationGuard (separating intentional Output Styles directives from input-engine inflation).
	finalTokens := estimateTotalPayloadTokens(p)

	if !osRes.Applied {
		if CheckInflation(origTokens, finalTokens) {
			stats.FallbackApplied = true
			stats.OriginalTokens = origTokens
			stats.CompressedTokens = origTokens
			stats.TokensSaved = 0
			stats.SavingsPercent = 0
			stats.ValidationWarnings = uniqueStrings(append(stats.ValidationWarnings, "inflation guard reverted expanded output"))
			stats.DurationMs = time.Since(start).Milliseconds()
			return pipelineExecutionResult{
				outcome: RequestOutcome{
					Body:        originalBody,
					Compressed:  false,
					HeaderValue: FormatCompressionHeader(plan, stats),
					Stats:       stats,
					Plan:        plan,
				},
				payload:               nil,
				riskCategories:        riskStats.Categories,
				fidelityRejectedCount: fidelityRejectedCount,
			}
		}
		if !anyEngineMutated && finalTokens == origTokens {
			// Nothing changed: return original body untouched without re-serialization churn,
			// while still storing prefix for LiveZone so subsequent turns can freeze it.
			if liveZoneActive && !req.DryRun {
				storePayloadPrefix(liveZone, lzKey, rawSysHash, rawMsgHashes, p, lzTTL)
			}
			stats.CompressedTokens = origTokens
			stats.TokensSaved = 0
			stats.SavingsPercent = 0
			stats.DurationMs = time.Since(start).Milliseconds()
			return pipelineExecutionResult{
				outcome: RequestOutcome{
					Body:        originalBody,
					Compressed:  false,
					HeaderValue: FormatCompressionHeader(plan, stats),
					Stats:       stats,
					Plan:        plan,
				},
				payload:               p,
				riskCategories:        riskStats.Categories,
				fidelityRejectedCount: fidelityRejectedCount,
			}
		}
	} else if CheckInflation(engineStartTokens, finalTokens) {
		// Input engines caused net inflation on top of Output Styles: revert ONLY input
		// engines back to the post-styles + post-LiveZone snapshot so Output Styles and frozen
		// prefix remain intact. If snapshot is unavailable, fail-open cleanly to originalBody.
		if postStylesSnapshot == nil {
			stats.FallbackApplied = true
			stats.OriginalTokens = origTokens
			stats.CompressedTokens = origTokens
			stats.TokensSaved = 0
			stats.SavingsPercent = 0
			stats.ValidationWarnings = uniqueStrings(append(stats.ValidationWarnings, "inflation guard reverted to original payload after missing post-styles snapshot"))
			stats.DurationMs = time.Since(start).Milliseconds()
			return pipelineExecutionResult{
				outcome: RequestOutcome{
					Body:        originalBody,
					Compressed:  false,
					HeaderValue: FormatCompressionHeader(plan, stats),
					Stats:       stats,
					Plan:        plan,
				},
				payload:               nil,
				riskCategories:        riskStats.Categories,
				fidelityRejectedCount: fidelityRejectedCount,
			}
		}
		p = postStylesSnapshot
		finalTokens = engineStartTokens
		stats.FallbackApplied = true
		stats.ValidationWarnings = uniqueStrings(append(stats.ValidationWarnings, "inflation guard reverted input engines while preserving output styles"))
	}

	// 8. Store updated prefix in LiveZoneCache on success (non-dry-run).
	if liveZoneActive && !req.DryRun {
		storePayloadPrefix(liveZone, lzKey, rawSysHash, rawMsgHashes, p, lzTTL)
	}

	// 9. Restore back to wire JSON (fail-open to originalBody on error).
	restoredBody, err := p.Restore()
	if err != nil || len(restoredBody) == 0 {
		stats.FallbackApplied = true
		stats.OriginalTokens = origTokens
		stats.CompressedTokens = origTokens
		stats.TokensSaved = 0
		stats.SavingsPercent = 0
		if err != nil {
			stats.ValidationErrors = uniqueStrings(append(stats.ValidationErrors, "restore payload failed: "+err.Error()))
		}
		stats.DurationMs = time.Since(start).Milliseconds()
		return pipelineExecutionResult{
			outcome: RequestOutcome{
				Body:        originalBody,
				Compressed:  false,
				HeaderValue: FormatCompressionHeader(plan, stats),
				Stats:       stats,
				Plan:        plan,
			},
			payload:               nil,
			riskCategories:        riskStats.Categories,
			fidelityRejectedCount: fidelityRejectedCount,
		}
	}

	tokensSaved := max(0, origTokens-finalTokens)
	savingsPct := 0.0
	if origTokens > 0 && tokensSaved > 0 {
		savingsPct = round2(float64(tokensSaved) * 100.0 / float64(origTokens))
	}

	stats.OriginalTokens = origTokens
	stats.CompressedTokens = finalTokens
	stats.TokensSaved = tokensSaved
	stats.SavingsPercent = savingsPct
	stats.DurationMs = time.Since(start).Milliseconds()

	compressed := osRes.Applied || tokensSaved > 0 || (anyEngineMutated && string(restoredBody) != string(originalBody))
	return pipelineExecutionResult{
		outcome: RequestOutcome{
			Body:        restoredBody,
			Compressed:  compressed,
			HeaderValue: FormatCompressionHeader(plan, stats),
			Stats:       stats,
			Plan:        plan,
		},
		payload:               p,
		riskCategories:        riskStats.Categories,
		fidelityRejectedCount: fidelityRejectedCount,
	}
}

func hasDroppedRiskSentinel(before, after *AdaptedPayload, state *RiskMaskState) bool {
	if state == nil || len(state.blocks) == 0 || before == nil || after == nil {
		return false
	}
	beforeText := joinSlotTexts(before.AllTextSlots(true))
	afterText := joinSlotTexts(after.AllTextSlots(true))
	for _, b := range state.blocks {
		if b.Sentinel == "" {
			continue
		}
		if strings.Contains(beforeText, b.Sentinel) && !strings.Contains(afterText, b.Sentinel) {
			return true
		}
	}
	return false
}

func hasResidualRiskSentinel(p *AdaptedPayload) bool {
	if p == nil {
		return false
	}
	for _, slot := range p.AllTextSlots(true) {
		if slot != nil && strings.Contains(slot.Text, riskSentinelPrefix) {
			return true
		}
	}
	return false
}

func runEngineSafely(ctx context.Context, eng Engine, p *AdaptedPayload, opts ApplyOptions) (stats StepStats, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("engine %s panicked: %v", eng.ID(), r)
		}
	}()
	return eng.Apply(ctx, p, opts)
}

func storePayloadPrefix(
	liveZone *LiveZoneCache,
	key LiveZoneKey,
	rawSysHash string,
	rawMsgHashes []string,
	p *AdaptedPayload,
	ttl time.Duration,
) {
	if liveZone == nil || p == nil || len(rawMsgHashes) == 0 || len(p.Messages) != len(rawMsgHashes) {
		return
	}
	slots := make([][]string, len(p.Messages))
	for i := range p.Messages {
		if p.Messages[i].Dropped {
			// Skip caching when messages were dropped so prefix indices stay strictly aligned.
			return
		}
		row := make([]string, len(p.Messages[i].Slots))
		for j, s := range p.Messages[i].Slots {
			if s != nil {
				row[j] = s.Text
			}
		}
		slots[i] = row
	}
	liveZone.StorePrefix(key, rawMsgHashes, rawSysHash, slots, ttl)
}

func computeLiveZoneVariantHash(plan CompressionPlan, preserveSystem bool, styles OutputStylesConfig) string {
	h := sha256.New()
	fmt.Fprintf(h, "mode=%s;combo=%s;lossy=%t;presSys=%t;", plan.Mode, plan.ComboID, plan.AllowLossy, preserveSystem)
	for _, st := range plan.Pipeline {
		fmt.Fprintf(h, "%s:%s,", st.Engine, st.Intensity)
	}
	if styles.Enabled && len(styles.Styles) > 0 {
		fmt.Fprintf(h, ";styles=%t:", styles.AutoClarity)
		for _, sel := range styles.Styles {
			fmt.Fprintf(h, "%s:%s,", sel.ID, sel.Level)
		}
	}
	return hex.EncodeToString(h.Sum(nil))[:16]
}

func estimateTotalPayloadTokens(p *AdaptedPayload) int {
	if p == nil {
		return 0
	}
	total := p.EstimateTokens()
	if p.Raw != nil {
		if tools, ok := p.Raw["tools"].([]any); ok && len(tools) > 0 {
			total += estimateToolDescriptionTokens(tools)
		}
	}
	return total
}

// FormatCompressionHeader builds a single-line, ASCII-only X-Unified2API-Compression header
// strictly bounded to <= 768 bytes.
func FormatCompressionHeader(plan CompressionPlan, stats Stats) string {
	mode := plan.Mode
	if mode == "" {
		mode = ModeOff
	}
	source := strings.TrimSpace(plan.Source)
	if source == "" {
		source = "off"
	}

	var parts []string
	parts = append(parts, string(mode))
	parts = append(parts, "source="+source)

	if plan.ComboID != "" {
		parts = append(parts, "combo="+plan.ComboID)
	}
	if mode != ModeOff && stats.OriginalTokens > 0 {
		parts = append(parts, fmt.Sprintf("tokens=%d->%d", stats.OriginalTokens, stats.CompressedTokens))
		parts = append(parts, fmt.Sprintf("saved=%.1f%%", sanitizeFloat(stats.SavingsPercent)))
	}
	if len(stats.OutputStylesApplied) > 0 {
		parts = append(parts, "styles="+strings.Join(stats.OutputStylesApplied, ","))
	}
	if stats.LiveZoneHit {
		parts = append(parts, "livezone=hit")
	}
	if stats.FallbackApplied {
		parts = append(parts, "fallback=1")
	}

	return sanitizeASCIIHeader(strings.Join(parts, "; "), MaxCompressionHeaderBytes)
}

func sanitizeASCIIHeader(raw string, maxBytes int) string {
	if raw == "" || maxBytes <= 0 {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(raw), maxBytes))
	for i := 0; i < len(raw) && b.Len() < maxBytes; i++ {
		ch := raw[i]
		if ch == '\r' || ch == '\n' {
			continue
		}
		if ch < 0x20 || ch > 0x7e {
			b.WriteByte('?')
			continue
		}
		b.WriteByte(ch)
	}
	return strings.TrimSpace(b.String())
}
