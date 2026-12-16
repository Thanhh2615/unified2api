package compression

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"
)

const telemetryChannelCapacity = 512

// PreservedBlockSummary describes one masked preservation block for Studio preview display.
type PreservedBlockSummary struct {
	Kind    string `json:"kind"`
	Preview string `json:"preview"`
}

// PreviewRequest configures a dry-run compression preview in Studio.
type PreviewRequest struct {
	Protocol       Protocol        `json:"protocol,omitempty"`
	Body           json.RawMessage `json:"body,omitempty"`
	Text           string          `json:"text,omitempty"`
	Mode           Mode            `json:"mode,omitempty"`
	ComboID        string          `json:"combo_id,omitempty"`
	Pipeline       []PipelineStep  `json:"pipeline,omitempty"`
	RequestHeader  string          `json:"request_header,omitempty"`
	Config         *Config         `json:"config,omitempty"`
	ProviderID     string          `json:"provider_id,omitempty"`
	Model          string          `json:"model,omitempty"`
	SupportsVision *bool           `json:"supports_vision,omitempty"`
}

// PreviewResponse returns full dry-run diagnostics, token waterfall, and diff without touching telemetry DB.
type PreviewResponse struct {
	OriginalText          string                  `json:"original_text"`
	CompressedText        string                  `json:"compressed_text"`
	CompressedBody        json.RawMessage         `json:"compressed_body,omitempty"`
	OriginalTokens        int                     `json:"original_tokens"`
	CompressedTokens      int                     `json:"compressed_tokens"`
	TokensSaved           int                     `json:"tokens_saved"`
	SavingsPercent        float64                 `json:"savings_pct"`
	Mode                  Mode                    `json:"mode"`
	Source                string                  `json:"source"`
	ComboID               string                  `json:"combo_id,omitempty"`
	DurationMs            int64                   `json:"duration_ms"`
	HeaderValue           string                  `json:"header_value,omitempty"`
	EngineBreakdown       []EngineBreakdown       `json:"engine_breakdown"`
	Diff                  PreviewDiff             `json:"diff"`
	PreservedBlocks       []PreservedBlockSummary `json:"preserved_blocks"`
	PreservedBlockCount   int                     `json:"preserved_block_count"`
	OutputStylesApplied   []string                `json:"output_styles_applied,omitempty"`
	OutputStyleBypass     string                  `json:"output_style_bypass,omitempty"`
	OutputStylesPreview   string                  `json:"output_styles_preview,omitempty"`
	RiskMaskedCount       int                     `json:"risk_masked_count"`
	RiskCategories        map[string]int          `json:"risk_categories,omitempty"`
	FidelityRejectedCount int                     `json:"fidelity_rejected_count"`
	FallbackApplied       bool                    `json:"fallback_applied"`
	ValidationWarnings    []string                `json:"validation_warnings,omitempty"`
	ValidationErrors      []string                `json:"validation_errors,omitempty"`
	Error                 string                  `json:"error,omitempty"`
}

// CompareRequest specifies engines and/or combos to benchmark independently on the same payload.
type CompareRequest struct {
	Protocol       Protocol        `json:"protocol,omitempty"`
	Body           json.RawMessage `json:"body,omitempty"`
	Text           string          `json:"text,omitempty"`
	Engines        []EngineID      `json:"engines,omitempty"`
	ComboIDs       []string        `json:"combo_ids,omitempty"`
	Config         *Config         `json:"config,omitempty"`
	ProviderID     string          `json:"provider_id,omitempty"`
	Model          string          `json:"model,omitempty"`
	SupportsVision *bool           `json:"supports_vision,omitempty"`
}

// CompareRow captures the benchmark result for one engine or combo candidate.
type CompareRow struct {
	Kind             string            `json:"kind"` // "engine" | "combo"
	ID               string            `json:"id"`
	Label            string            `json:"label"`
	OriginalTokens   int               `json:"original_tokens"`
	CompressedTokens int               `json:"compressed_tokens"`
	TokensSaved      int               `json:"tokens_saved"`
	SavingsPercent   float64           `json:"savings_pct"`
	DurationMs       int64             `json:"duration_ms"`
	Lossy            bool              `json:"lossy"`
	FallbackApplied  bool              `json:"fallback_applied"`
	EngineBreakdown  []EngineBreakdown `json:"engine_breakdown,omitempty"`
	Error            string            `json:"error,omitempty"`
}

// CompareResponse returns sorted comparison rows across requested engines and combos.
type CompareResponse struct {
	OriginalTokens int          `json:"original_tokens"`
	Rows           []CompareRow `json:"rows"`
	Error          string       `json:"error,omitempty"`
}

// CavemanRulesView bundles embedded Caveman rule packs, language packs, and Output Styles.
type CavemanRulesView struct {
	RulesByLang   map[string][]CavemanRuleMeta `json:"rules_by_lang"`
	LanguagePacks []LanguagePackMeta           `json:"language_packs"`
	OutputStyles  []OutputStyleMeta            `json:"output_styles"`
}

// RtkTestRequest configures a direct RTK filter/renderer dry-run test.
type RtkTestRequest struct {
	Text    string     `json:"text"`
	Command string     `json:"command,omitempty"`
	Config  *RtkConfig `json:"config,omitempty"`
}

// RtkTestResponse returns detailed RTK detection, filtering, token delta, and diff diagnostics.
type RtkTestResponse struct {
	OriginalText     string           `json:"original_text"`
	CompressedText   string           `json:"compressed_text"`
	Compressed       bool             `json:"compressed"`
	OriginalTokens   int              `json:"original_tokens"`
	CompressedTokens int              `json:"compressed_tokens"`
	TokensSaved      int              `json:"tokens_saved"`
	SavingsPercent   float64          `json:"savings_pct"`
	Detection        CommandDetection `json:"detection"`
	FilterID         string           `json:"filter_id,omitempty"`
	Renderer         string           `json:"renderer,omitempty"`
	TechniquesUsed   []string         `json:"techniques_used,omitempty"`
	RulesApplied     []string         `json:"rules_applied,omitempty"`
	Diff             PreviewDiff      `json:"diff"`
}

// RtkDiscoverResult returns recurring noise templates mined from stored raw outputs.
type RtkDiscoverResult struct {
	SampleCount int              `json:"sample_count"`
	Candidates  []NoiseCandidate `json:"candidates"`
}

// RtkLearnResult returns a synthesized RTK filter draft learned from stored samples.
type RtkLearnResult struct {
	Command     string          `json:"command"`
	SampleCount int             `json:"sample_count"`
	Filter      SuggestedFilter `json:"filter"`
}

// Service is the thread-safe facade coordinating compression engines, LiveZone prefix cache,
// circuit breakers, SQLite combos/telemetry store, and async non-blocking event persistence.
type Service struct {
	dataDir   string
	getConfig func() *Config
	logger    *slog.Logger

	registry      *Registry
	cavemanEngine *CavemanEngine
	rtkEngine     *RtkEngine
	liveZone      *LiveZoneCache
	store         *Store
	breaker       *engineBreaker
	compressSem   chan struct{}

	telemetryMu sync.RWMutex
	telemetryCh chan EventRecord
	closed      bool
	closeOnce   sync.Once
	wg          sync.WaitGroup
}

// NewService initializes the compression SQLite store, RTK filter/raw-output directories,
// engine registry, LiveZone cache, circuit breaker, and background telemetry worker.
func NewService(dataDir string, getConfig func() *Config, logger *slog.Logger) (*Service, error) {
	trimmedDir := strings.TrimSpace(dataDir)
	if trimmedDir != "" {
		compDir := filepath.Join(trimmedDir, "compression")
		rtkDir := filepath.Join(compDir, "rtk")
		if err := os.MkdirAll(rtkDir, 0o700); err != nil {
			return nil, fmt.Errorf("create compression directories: %w", err)
		}
		_ = os.Chmod(compDir, 0o700)
		_ = os.Chmod(rtkDir, 0o700)
	}

	if logger == nil {
		logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}

	dbPath := DefaultTelemetryDBPath(trimmedDir)
	store, err := NewStore(dbPath)
	if err != nil {
		return nil, fmt.Errorf("init compression store: %w", err)
	}

	rtkEng := NewRtkEngine(trimmedDir)
	cavemanEng := NewCavemanEngine()
	reg := NewDefaultRegistry(rtkEng)
	reg.Register(cavemanEng)

	svc := &Service{
		dataDir:       trimmedDir,
		getConfig:     getConfig,
		logger:        logger,
		registry:      reg,
		cavemanEngine: cavemanEng,
		rtkEngine:     rtkEng,
		liveZone:      NewLiveZoneCache(0, 0),
		store:         store,
		breaker:       newEngineBreaker(),
		compressSem:   make(chan struct{}, max(min(runtime.GOMAXPROCS(0)*2, 16), 4)),
		telemetryCh:   make(chan EventRecord, telemetryChannelCapacity),
	}

	svc.wg.Add(1)
	go svc.telemetryWorker()

	return svc, nil
}

func (s *Service) telemetryWorker() {
	defer s.wg.Done()
	for ev := range s.telemetryCh {
		if s.store == nil {
			continue
		}
		if err := s.store.RecordEvent(ev); err != nil {
			s.logger.Debug("compression telemetry record failed", "error", err)
		}
	}
}

func (s *Service) enqueueTelemetry(ev EventRecord) {
	if s == nil {
		return
	}
	s.telemetryMu.RLock()
	defer s.telemetryMu.RUnlock()
	if s.closed || s.telemetryCh == nil {
		return
	}
	select {
	case s.telemetryCh <- ev:
	default:
		// Non-blocking drop when telemetry channel is saturated.
	}
}

// Close idempotently stops telemetry ingestion, drains all buffered events into SQLite,
// waits for any background RTK raw-output purge, and closes the database cleanly.
func (s *Service) Close() error {
	if s == nil {
		return nil
	}
	var closeErr error
	s.closeOnce.Do(func() {
		s.telemetryMu.Lock()
		s.closed = true
		ch := s.telemetryCh
		s.telemetryMu.Unlock()

		if ch != nil {
			close(ch)
		}
		s.wg.Wait()

		if s.rtkEngine != nil && s.rtkEngine.RawStore() != nil {
			s.rtkEngine.RawStore().WaitForPurge()
		}
		if s.store != nil {
			closeErr = s.store.Close()
		}
	})
	return closeErr
}

// IsEnabled reports whether compression is currently enabled without normalizing the full config.
func (s *Service) IsEnabled() bool {
	if s == nil || s.getConfig == nil {
		return false
	}
	cfg := s.getConfig()
	return cfg != nil && cfg.Enabled
}

// AllowsHeaderOff reports whether caller-supplied X-Unified2API-Compression header overrides are enabled.
func (s *Service) AllowsHeaderOff() bool {
	if s == nil || s.getConfig == nil {
		return false
	}
	cfg := s.getConfig()
	return cfg != nil && cfg.Enabled && cfg.AllowRequestHeaderOverride
}

// EffectiveConfig returns the normalized active compression Config (falling back to DefaultConfig).
func (s *Service) EffectiveConfig() Config {
	def := DefaultConfig()
	if s == nil || s.getConfig == nil {
		return def
	}
	raw := s.getConfig()
	if raw == nil {
		return def
	}
	norm, err := NormalizeConfig(*raw)
	if err != nil {
		return *CloneConfig(raw)
	}
	return norm
}

// GetConfig returns the effective compression Config (alias of EffectiveConfig).
func (s *Service) GetConfig() Config {
	return s.EffectiveConfig()
}

// EffectivePipeline returns the pipeline steps currently resolved for cfg (used by Admin Settings UI).
func (s *Service) EffectivePipeline(cfg Config) []PipelineStep {
	if s == nil {
		return nil
	}
	plan := resolveOperatorBaselinePlan(cfg, s.registry, s.lookupCombo)
	if len(plan.Pipeline) == 0 {
		return []PipelineStep{}
	}
	return slices.Clone(plan.Pipeline)
}

func (s *Service) lookupCombo(idOrName string) (Combo, bool) {
	if s == nil || s.store == nil {
		return Combo{}, false
	}
	c, ok, err := s.store.GetCombo(idOrName)
	if err != nil || !ok {
		return Combo{}, false
	}
	return c, true
}

func (s *Service) resolvePlan(cfg Config, req RequestInput, estimatedTokens int) CompressionPlan {
	return ResolvePlan(cfg, req, estimatedTokens, s.registry, s.lookupCombo)
}

// CompressRequest executes context compression fail-open on a single inference request payload.
func (s *Service) CompressRequest(ctx context.Context, req RequestInput) (outcome RequestOutcome) {
	outcome = RequestOutcome{
		Body:       req.Body,
		Compressed: false,
	}
	if s == nil || len(req.Body) == 0 {
		return outcome
	}

	defer func() {
		if r := recover(); r != nil {
			s.logger.Error("compression request panicked; failing open", "panic", r)
			outcome = RequestOutcome{
				Body:       req.Body,
				Compressed: false,
				SkipReason: "internal_panic",
			}
		}
	}()

	cfg := s.EffectiveConfig()
	if !cfg.Enabled {
		outcome.Plan = CompressionPlan{Mode: ModeOff, Source: "off", SkipReason: "disabled"}
		outcome.SkipReason = "disabled"
		return outcome
	}

	if s.compressSem != nil {
		select {
		case s.compressSem <- struct{}{}:
			defer func() { <-s.compressSem }()
		default:
			outcome.SkipReason = "concurrency_limit"
			return outcome
		}
	}

	p, adapted, err := AdaptBody(req.Body, req.Protocol)
	if err != nil {
		outcome.SkipReason = "invalid_payload"
		return outcome
	}
	if !adapted || p == nil {
		outcome.SkipReason = "non_chat_payload"
		return outcome
	}

	estimatedTokens := estimateTotalPayloadTokens(p)
	plan := s.resolvePlan(cfg, req, estimatedTokens)

	execRes := ExecutePipeline(ctx, req.Body, p, cfg, plan, req, s.registry, s.liveZone, s.breaker)
	outcome = execRes.outcome

	if !req.DryRun && cfg.Enabled {
		s.enqueueTelemetry(EventRecord{
			TimestampMs:         time.Now().UnixMilli(),
			Provider:            req.ProviderID,
			Model:               req.Model,
			APIKeyID:            req.PrincipalID,
			Mode:                outcome.Stats.Mode,
			Source:              outcome.Stats.Source,
			ComboID:             outcome.Stats.ComboID,
			OriginalTokens:      outcome.Stats.OriginalTokens,
			CompressedTokens:    outcome.Stats.CompressedTokens,
			TokensSaved:         outcome.Stats.TokensSaved,
			SavingsPercent:      outcome.Stats.SavingsPercent,
			DurationMs:          outcome.Stats.DurationMs,
			EngineBreakdown:     outcome.Stats.EngineBreakdown,
			OutputStylesApplied: outcome.Stats.OutputStylesApplied,
			FallbackApplied:     outcome.Stats.FallbackApplied,
			SkipReason:          outcome.SkipReason,
			RawOutputPointers:   outcome.Stats.RawOutputPointers,
		})
	}

	return outcome
}

// Preview runs a dry-run compression pass (zero DB telemetry writes, zero LiveZone mutations)
// and returns token waterfall, bounded LCS diff, preserved blocks, risk/fidelity metadata,
// and Output Styles preview.
func (s *Service) Preview(ctx context.Context, req PreviewRequest) PreviewResponse {
	resp := PreviewResponse{
		EngineBreakdown: []EngineBreakdown{},
		PreservedBlocks: []PreservedBlockSummary{},
		Diff:            PreviewDiff{Segments: []DiffSegment{}},
	}
	if s == nil {
		resp.Error = "compression service is not initialized"
		return resp
	}

	body, proto, err := resolveStudioPayloadBytes(req.Body, req.Text, req.Protocol)
	if err != nil {
		resp.Error = err.Error()
		return resp
	}

	p, adapted, err := AdaptBody(body, proto)
	if err != nil {
		resp.Error = fmt.Sprintf("failed to parse preview payload: %v", err)
		return resp
	}
	if !adapted || p == nil {
		resp.Error = "payload does not contain chat messages or Responses input"
		return resp
	}

	cfg := s.EffectiveConfig()
	if req.Config != nil {
		norm, normErr := NormalizeConfig(*req.Config)
		if normErr != nil {
			resp.Error = fmt.Sprintf("invalid preview config: %v", normErr)
			return resp
		}
		cfg = norm
	}
	cfg.Enabled = true

	origText := joinSlotTexts(p.AllTextSlots(true))
	_, blocks, _ := ExtractPreserved(origText, cfg.Caveman.PreservePatterns)
	preservedSummaries := make([]PreservedBlockSummary, 0, len(blocks))
	for _, b := range blocks {
		preservedSummaries = append(preservedSummaries, PreservedBlockSummary{
			Kind:    b.Kind,
			Preview: compactPreviewString(b.Original, 120),
		})
	}

	plan := s.resolvePreviewPlan(cfg, req, estimateTotalPayloadTokens(p))

	// Build static Output Styles preview string when enabled.
	effectiveStyles := cfg.OutputStyles
	if plan.OutputStyles != nil && plan.OutputStyles.Enabled && len(plan.OutputStyles.Styles) > 0 {
		effectiveStyles = *plan.OutputStyles
	}
	if effectiveStyles.Enabled && len(effectiveStyles.Styles) > 0 {
		lang := resolveOutputStyleLanguage(p, cfg.Caveman)
		resp.OutputStylesPreview = BuildOutputStylesInstruction(effectiveStyles.Styles, lang)
	}

	execRes := ExecutePipeline(ctx, body, p, cfg, plan, RequestInput{
		Protocol:       proto,
		Body:           body,
		ProviderID:     req.ProviderID,
		Model:          req.Model,
		RequestHeader:  req.RequestHeader,
		IsPlayground:   true,
		SupportsVision: req.SupportsVision,
		DryRun:         true,
	}, s.registry, nil, nil)

	out := execRes.outcome
	compText := origText
	if execRes.payload != nil {
		compText = joinSlotTexts(execRes.payload.AllTextSlots(true))
	} else if len(out.Body) > 0 {
		if rp, ok, rErr := AdaptBody(out.Body, proto); rErr == nil && ok && rp != nil {
			compText = joinSlotTexts(rp.AllTextSlots(true))
		}
	}

	breakdown := out.Stats.EngineBreakdown
	if breakdown == nil {
		breakdown = []EngineBreakdown{}
	}

	resp.OriginalText = origText
	resp.CompressedText = compText
	resp.CompressedBody = json.RawMessage(out.Body)
	resp.OriginalTokens = out.Stats.OriginalTokens
	resp.CompressedTokens = out.Stats.CompressedTokens
	resp.TokensSaved = out.Stats.TokensSaved
	resp.SavingsPercent = out.Stats.SavingsPercent
	resp.Mode = out.Stats.Mode
	resp.Source = out.Stats.Source
	resp.ComboID = out.Stats.ComboID
	resp.DurationMs = out.Stats.DurationMs
	resp.HeaderValue = out.HeaderValue
	resp.EngineBreakdown = breakdown
	resp.Diff = BuildTokenDiff(origText, compText)
	resp.PreservedBlocks = preservedSummaries
	resp.PreservedBlockCount = len(preservedSummaries)
	resp.OutputStylesApplied = out.Stats.OutputStylesApplied
	resp.OutputStyleBypass = out.Stats.OutputStyleBypass
	resp.RiskMaskedCount = out.Stats.RiskMaskedCount
	resp.RiskCategories = execRes.riskCategories
	resp.FidelityRejectedCount = execRes.fidelityRejectedCount
	resp.FallbackApplied = out.Stats.FallbackApplied
	resp.ValidationWarnings = out.Stats.ValidationWarnings
	resp.ValidationErrors = out.Stats.ValidationErrors
	return resp
}

func (s *Service) resolvePreviewPlan(cfg Config, req PreviewRequest, estimatedTokens int) CompressionPlan {
	if len(req.Pipeline) > 0 {
		steps := make([]PipelineStep, 0, len(req.Pipeline))
		for _, st := range req.Pipeline {
			engID := EngineID(strings.ToLower(strings.TrimSpace(string(st.Engine))))
			if IsValidEngineID(engID) {
				steps = append(steps, PipelineStep{
					Engine:    engID,
					Intensity: strings.ToLower(strings.TrimSpace(st.Intensity)),
				})
			}
		}
		if len(steps) > 0 {
			return CompressionPlan{
				Mode:       ModeStacked,
				Source:     "preview",
				Pipeline:   steps,
				AllowLossy: true,
			}
		}
	}
	if comboID := strings.TrimSpace(req.ComboID); comboID != "" {
		if combo, ok := s.lookupCombo(comboID); ok && len(combo.Pipeline) > 0 {
			return planFromCombo(combo, "preview", comboAllowsLossy(combo, s.registry))
		}
	}
	if req.Mode != "" && req.Mode != ModeOff {
		steps := stepsForMode(req.Mode, cfg)
		if len(steps) > 0 {
			return CompressionPlan{
				Mode:       req.Mode,
				Source:     "preview",
				Pipeline:   steps,
				AllowLossy: true,
			}
		}
	}
	return s.resolvePlan(cfg, RequestInput{
		Protocol:      req.Protocol,
		ProviderID:    req.ProviderID,
		Model:         req.Model,
		RequestHeader: req.RequestHeader,
		IsPlayground:  true,
		DryRun:        true,
	}, estimatedTokens)
}

// Compare benchmarks each requested engine and/or combo independently on cloned copies of
// the input payload and returns rows sorted by TokensSaved DESC.
func (s *Service) Compare(ctx context.Context, req CompareRequest) CompareResponse {
	resp := CompareResponse{
		Rows: []CompareRow{},
	}
	if s == nil {
		resp.Error = "compression service is not initialized"
		return resp
	}

	body, proto, err := resolveStudioPayloadBytes(req.Body, req.Text, req.Protocol)
	if err != nil {
		resp.Error = err.Error()
		return resp
	}

	basePayload, adapted, err := AdaptBody(body, proto)
	if err != nil {
		resp.Error = fmt.Sprintf("failed to parse compare payload: %v", err)
		return resp
	}
	if !adapted || basePayload == nil {
		resp.Error = "payload does not contain chat messages or Responses input"
		return resp
	}

	cfg := s.EffectiveConfig()
	if req.Config != nil {
		norm, normErr := NormalizeConfig(*req.Config)
		if normErr != nil {
			resp.Error = fmt.Sprintf("invalid compare config: %v", normErr)
			return resp
		}
		cfg = norm
	}
	cfg.Enabled = true

	origTokens := estimateTotalPayloadTokens(basePayload)
	resp.OriginalTokens = origTokens

	engines := req.Engines
	comboIDs := req.ComboIDs
	if len(engines) == 0 && len(comboIDs) == 0 {
		engines = AllEngineIDs()
		if combos, cErr := s.ListCombos(); cErr == nil {
			for _, c := range combos {
				comboIDs = append(comboIDs, c.ID)
			}
		}
	}

	// Benchmark individual engines.
	seenEng := make(map[EngineID]struct{}, len(engines))
	for _, rawEng := range engines {
		engID := EngineID(strings.ToLower(strings.TrimSpace(string(rawEng))))
		if _, dup := seenEng[engID]; dup {
			continue
		}
		seenEng[engID] = struct{}{}

		eng, ok := s.registry.Get(engID)
		if !ok {
			resp.Rows = append(resp.Rows, CompareRow{
				Kind:           "engine",
				ID:             string(engID),
				Label:          string(engID),
				OriginalTokens: origTokens,
				Error:          fmt.Sprintf("unknown engine %q", rawEng),
			})
			continue
		}

		cloned, clErr := basePayload.Clone()
		if clErr != nil {
			resp.Rows = append(resp.Rows, CompareRow{
				Kind:           "engine",
				ID:             string(engID),
				Label:          eng.Meta().Label,
				OriginalTokens: origTokens,
				Error:          clErr.Error(),
			})
			continue
		}

		plan := CompressionPlan{
			Mode:       ModeStacked,
			Source:     "compare",
			Pipeline:   []PipelineStep{{Engine: engID}},
			AllowLossy: true,
		}
		res := ExecutePipeline(ctx, body, cloned, cfg, plan, RequestInput{
			Protocol:       proto,
			Body:           body,
			ProviderID:     req.ProviderID,
			Model:          req.Model,
			SupportsVision: req.SupportsVision,
			DryRun:         true,
		}, s.registry, nil, nil)

		st := res.outcome.Stats
		resp.Rows = append(resp.Rows, CompareRow{
			Kind:             "engine",
			ID:               string(engID),
			Label:            eng.Meta().Label,
			OriginalTokens:   st.OriginalTokens,
			CompressedTokens: st.CompressedTokens,
			TokensSaved:      st.TokensSaved,
			SavingsPercent:   st.SavingsPercent,
			DurationMs:       st.DurationMs,
			Lossy:            eng.Meta().Lossy,
			FallbackApplied:  st.FallbackApplied,
			EngineBreakdown:  st.EngineBreakdown,
		})
	}

	// Benchmark combos.
	seenCombo := make(map[string]struct{}, len(comboIDs))
	for _, rawID := range comboIDs {
		cid := strings.TrimSpace(rawID)
		if cid == "" {
			continue
		}
		if _, dup := seenCombo[strings.ToLower(cid)]; dup {
			continue
		}
		seenCombo[strings.ToLower(cid)] = struct{}{}

		combo, ok := s.lookupCombo(cid)
		if !ok {
			resp.Rows = append(resp.Rows, CompareRow{
				Kind:           "combo",
				ID:             cid,
				Label:          cid,
				OriginalTokens: origTokens,
				Error:          fmt.Sprintf("combo %q not found", cid),
			})
			continue
		}

		cloned, clErr := basePayload.Clone()
		if clErr != nil {
			resp.Rows = append(resp.Rows, CompareRow{
				Kind:           "combo",
				ID:             combo.ID,
				Label:          combo.Name,
				OriginalTokens: origTokens,
				Error:          clErr.Error(),
			})
			continue
		}

		plan := planFromCombo(combo, "compare", comboAllowsLossy(combo, s.registry))
		res := ExecutePipeline(ctx, body, cloned, cfg, plan, RequestInput{
			Protocol:       proto,
			Body:           body,
			ProviderID:     req.ProviderID,
			Model:          req.Model,
			SupportsVision: req.SupportsVision,
			DryRun:         true,
		}, s.registry, nil, nil)

		st := res.outcome.Stats
		resp.Rows = append(resp.Rows, CompareRow{
			Kind:             "combo",
			ID:               combo.ID,
			Label:            combo.Name,
			OriginalTokens:   st.OriginalTokens,
			CompressedTokens: st.CompressedTokens,
			TokensSaved:      st.TokensSaved,
			SavingsPercent:   st.SavingsPercent,
			DurationMs:       st.DurationMs,
			Lossy:            planHasLossyEngine(combo.Pipeline, s.registry),
			FallbackApplied:  st.FallbackApplied,
			EngineBreakdown:  st.EngineBreakdown,
		})
	}

	sort.SliceStable(resp.Rows, func(i, j int) bool {
		iErr := resp.Rows[i].Error != ""
		jErr := resp.Rows[j].Error != ""
		if iErr != jErr {
			return !iErr
		}
		if resp.Rows[i].TokensSaved != resp.Rows[j].TokensSaved {
			return resp.Rows[i].TokensSaved > resp.Rows[j].TokensSaved
		}
		if resp.Rows[i].DurationMs != resp.Rows[j].DurationMs {
			return resp.Rows[i].DurationMs < resp.Rows[j].DurationMs
		}
		return resp.Rows[i].ID < resp.Rows[j].ID
	})
	return resp
}

// --- Admin API Facade Methods ---

// ListEngines returns static metadata for all registered compression engines sorted by priority.
func (s *Service) ListEngines() []EngineMeta {
	if s == nil || s.registry == nil {
		return nil
	}
	return s.registry.ListMeta()
}

// ListOutputStyles returns metadata for all static Output Styles.
func (s *Service) ListOutputStyles() []OutputStyleMeta {
	return ListOutputStyles()
}

// ListCombos lists all built-in and custom compression combos.
func (s *Service) ListCombos() ([]Combo, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("compression store is not initialized")
	}
	return s.store.ListCombos()
}

// GetCombo retrieves a combo by exact ID or case-insensitive name.
func (s *Service) GetCombo(idOrName string) (Combo, bool, error) {
	if s == nil || s.store == nil {
		return Combo{}, false, errors.New("compression store is not initialized")
	}
	return s.store.GetCombo(idOrName)
}

// CreateCombo creates and validates a new custom combo.
func (s *Service) CreateCombo(c Combo) (Combo, error) {
	if s == nil || s.store == nil {
		return Combo{}, errors.New("compression store is not initialized")
	}
	return s.store.CreateCombo(c)
}

// UpdateCombo updates an existing combo by ID.
func (s *Service) UpdateCombo(id string, c Combo) (Combo, error) {
	if s == nil || s.store == nil {
		return Combo{}, errors.New("compression store is not initialized")
	}
	return s.store.UpdateCombo(id, c)
}

// DeleteCombo deletes a non-default custom combo.
func (s *Service) DeleteCombo(id string) error {
	if s == nil || s.store == nil {
		return errors.New("compression store is not initialized")
	}
	return s.store.DeleteCombo(id)
}

// SetDefaultCombo atomically promotes id to the active default combo.
func (s *Service) SetDefaultCombo(id string) error {
	if s == nil || s.store == nil {
		return errors.New("compression store is not initialized")
	}
	return s.store.SetDefaultCombo(id)
}

// CavemanRules returns embedded Caveman rules grouped by language, language pack metadata, and Output Styles.
func (s *Service) CavemanRules(lang string) CavemanRulesView {
	normLang := strings.ToLower(strings.TrimSpace(lang))
	rulesByLang := make(map[string][]CavemanRuleMeta)
	if normLang != "" {
		rules := ListCavemanRules(normLang)
		if rules == nil {
			rules = []CavemanRuleMeta{}
		}
		rulesByLang[normLang] = rules
	} else {
		for _, l := range SupportedCompressionLanguages() {
			rules := ListCavemanRules(l)
			if rules == nil {
				rules = []CavemanRuleMeta{}
			}
			rulesByLang[l] = rules
		}
	}
	return CavemanRulesView{
		RulesByLang:   rulesByLang,
		LanguagePacks: ListCavemanLanguagePacks(),
		OutputStyles:  ListOutputStyles(),
	}
}

// RtkCustomFiltersDir returns the canonical directory storing custom RTK filter files (<dataDir>/compression/rtk).
func (s *Service) RtkCustomFiltersDir() string {
	if s == nil || s.dataDir == "" {
		return ""
	}
	return filepath.Join(s.dataDir, "compression", "rtk")
}

// RtkRawOutputDir returns the canonical directory storing redacted RTK raw outputs.
func (s *Service) RtkRawOutputDir() string {
	if s == nil || s.rtkEngine == nil || s.rtkEngine.RawStore() == nil {
		return ""
	}
	return s.rtkEngine.RawStore().RootDir()
}

// ReloadRtkCustomFilters reloads global custom RTK filters from <dataDir>/compression/rtk/.
func (s *Service) ReloadRtkCustomFilters() error {
	if s == nil || s.rtkEngine == nil {
		return errors.New("rtk engine is not initialized")
	}
	s.rtkEngine.ReloadCustomFilters()
	return nil
}

// RtkFilterCatalog returns all active built-in and custom RTK filters plus load diagnostics.
func (s *Service) RtkFilterCatalog() ([]RtkFilterSummary, []string) {
	if s == nil || s.rtkEngine == nil {
		return nil, nil
	}
	return s.rtkEngine.FilterCatalog()
}

// TestRtk executes a dry-run RTK filter and renderer test on a sample command output string.
func (s *Service) TestRtk(req RtkTestRequest) RtkTestResponse {
	if s == nil || s.rtkEngine == nil {
		return RtkTestResponse{
			OriginalText:   req.Text,
			CompressedText: req.Text,
			Diff:           PreviewDiff{Segments: []DiffSegment{}},
		}
	}

	rtkCfg := s.EffectiveConfig().RTK
	if req.Config != nil {
		rtkCfg = *req.Config
	}
	// Dry-run tests should never persist raw outputs to disk.
	rtkCfg.RawOutputRetention = RtkRawRetentionNever
	rtkCfg.Enabled = true

	res := s.rtkEngine.ProcessText(req.Text, RtkTextOptions{
		Config:     rtkCfg,
		Command:    req.Command,
		ToolResult: true,
	})

	saved := max(0, res.OriginalTokens-res.CompressedTokens)
	pct := 0.0
	if res.OriginalTokens > 0 && saved > 0 {
		pct = round2(float64(saved) * 100.0 / float64(res.OriginalTokens))
	}

	return RtkTestResponse{
		OriginalText:     req.Text,
		CompressedText:   res.Text,
		Compressed:       res.Compressed,
		OriginalTokens:   res.OriginalTokens,
		CompressedTokens: res.CompressedTokens,
		TokensSaved:      saved,
		SavingsPercent:   pct,
		Detection:        res.Detection,
		FilterID:         res.FilterID,
		Renderer:         res.Renderer,
		TechniquesUsed:   res.TechniquesUsed,
		RulesApplied:     res.RulesApplied,
		Diff:             BuildTokenDiff(req.Text, res.Text),
	}
}

// ValidateRtkToml validates an RTK TOML schema v1 document without installing it.
func (s *Service) ValidateRtkToml(content []byte) (TomlValidationResult, error) {
	return ValidateRtkTomlV1(content)
}

// InstallRtkToml validates, atomically installs <dataDir>/compression/rtk/filters.toml,
// and reloads custom filters into RtkEngine.
func (s *Service) InstallRtkToml(content []byte, overwrite bool) (TomlInstallResult, error) {
	if s == nil {
		return TomlInstallResult{}, errors.New("compression service is not initialized")
	}
	res, err := InstallGlobalRtkTomlV1(s.dataDir, content, overwrite)
	if err != nil {
		return TomlInstallResult{}, err
	}
	if s.rtkEngine != nil {
		s.rtkEngine.ReloadCustomFilters()
	}
	return res, nil
}

// DiscoverRtkNoise mines recurring boilerplate lines from persisted raw-output samples.
func (s *Service) DiscoverRtkNoise(limit int) (RtkDiscoverResult, error) {
	if s == nil || s.rtkEngine == nil || s.rtkEngine.RawStore() == nil {
		return RtkDiscoverResult{Candidates: []NoiseCandidate{}}, nil
	}
	samples, err := s.rtkEngine.RawStore().ListSamples(limit)
	if err != nil {
		return RtkDiscoverResult{}, err
	}
	candidates := DiscoverRepeatedNoise(samples)
	if candidates == nil {
		candidates = []NoiseCandidate{}
	}
	return RtkDiscoverResult{
		SampleCount: len(samples),
		Candidates:  candidates,
	}, nil
}

// LearnRtkFilter synthesizes a suggested RTK filter draft for command from persisted samples.
func (s *Service) LearnRtkFilter(command string, limit int) (RtkLearnResult, error) {
	cmd := strings.TrimSpace(command)
	if cmd == "" {
		return RtkLearnResult{}, errors.New("command is required")
	}
	if s == nil || s.rtkEngine == nil || s.rtkEngine.RawStore() == nil {
		return RtkLearnResult{
			Command:     cmd,
			SampleCount: 0,
			Filter:      SuggestFilterDraft(cmd, nil),
		}, nil
	}
	allSamples, err := s.rtkEngine.RawStore().ListSamples(limit)
	if err != nil {
		return RtkLearnResult{}, err
	}
	normCmd := strings.ToLower(cmd)
	matched := make([]RtkRawSample, 0, len(allSamples))
	for _, sample := range allSamples {
		sc := strings.ToLower(strings.TrimSpace(sample.Command))
		if sc == normCmd || strings.HasPrefix(sc, normCmd+" ") || strings.Contains(sc, normCmd) {
			matched = append(matched, sample)
		}
	}
	return RtkLearnResult{
		Command:     cmd,
		SampleCount: len(matched),
		Filter:      SuggestFilterDraft(cmd, matched),
	}, nil
}

// ReadRtkRawOutput reads one persisted redacted raw output by strict 24-hex ID.
func (s *Service) ReadRtkRawOutput(id string) ([]byte, error) {
	if s == nil || s.rtkEngine == nil || s.rtkEngine.RawStore() == nil {
		return nil, errors.New("raw output store is not configured")
	}
	return s.rtkEngine.RawStore().ReadByID(id)
}

// QueryAnalytics returns aggregated telemetry analytics for since ("24h"|"7d"|"30d"|"all").
func (s *Service) QueryAnalytics(since string) (AnalyticsSnapshot, error) {
	if s == nil || s.store == nil {
		return AnalyticsSnapshot{}, errors.New("compression store is not initialized")
	}
	return s.store.QueryAnalytics(since)
}

// ListLogs returns the latest telemetry events (clamped 1..200, default 50).
func (s *Service) ListLogs(limit int) ([]EventLogRow, error) {
	if s == nil || s.store == nil {
		return nil, errors.New("compression store is not initialized")
	}
	return s.store.ListEvents(limit)
}

// ClearLogs removes all stored compression telemetry events.
func (s *Service) ClearLogs() error {
	if s == nil || s.store == nil {
		return errors.New("compression store is not initialized")
	}
	return s.store.ClearEvents()
}

// ResetBreaker resets circuit-breaker state for engineID (or all engines if engineID is empty).
func (s *Service) ResetBreaker(engineID EngineID) {
	if s == nil || s.breaker == nil {
		return
	}
	s.breaker.reset(engineID)
}

func resolveStudioPayloadBytes(body json.RawMessage, text string, proto Protocol) ([]byte, Protocol, error) {
	trimmedBody := strings.TrimSpace(string(body))
	if trimmedBody != "" && trimmedBody != "null" {
		return []byte(trimmedBody), proto, nil
	}
	if strings.TrimSpace(text) != "" {
		if proto == ProtocolOpenAIResponses {
			wrapped, err := json.Marshal(map[string]any{
				"model": "preview",
				"input": []map[string]any{
					{
						"type": "message",
						"role": "user",
						"content": []map[string]any{
							{"type": "input_text", "text": text},
						},
					},
				},
			})
			if err != nil {
				return nil, "", err
			}
			return wrapped, proto, nil
		}
		wrapped, err := json.Marshal(map[string]any{
			"model": "preview",
			"messages": []map[string]any{
				{"role": "user", "content": text},
			},
		})
		if err != nil {
			return nil, "", err
		}
		if proto == "" {
			proto = ProtocolOpenAIChat
		}
		return wrapped, proto, nil
	}
	return nil, "", errors.New("either body or text is required")
}

func compactPreviewString(s string, maxChars int) string {
	collapsed := strings.Join(strings.Fields(s), " ")
	if maxChars <= 0 || len(collapsed) <= maxChars {
		return collapsed
	}
	return sliceUTF8Prefix(collapsed, maxChars)
}
