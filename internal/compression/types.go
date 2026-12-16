package compression

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"math"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
)

// Protocol identifies the upstream wire format handled by the compression adapter.
type Protocol string

const (
	ProtocolOpenAIChat      Protocol = "openai_chat"
	ProtocolAnthropic       Protocol = "anthropic_messages"
	ProtocolOpenAIResponses Protocol = "openai_responses"
)

// Mode selects the high-level compression strategy.
type Mode string

const (
	ModeOff        Mode = "off"
	ModeLite       Mode = "lite"
	ModeStandard   Mode = "standard"
	ModeRTK        Mode = "rtk"
	ModeAggressive Mode = "aggressive"
	ModeStacked    Mode = "stacked"
)

// EngineID uniquely identifies a compression engine in canonical stackPriority order.
type EngineID string

const (
	EngineSessionDedup  EngineID = "session-dedup"
	EngineReadLifecycle EngineID = "read-lifecycle"
	EngineLite          EngineID = "lite"
	EngineRTK           EngineID = "rtk"
	EngineHeadroom      EngineID = "headroom"
	EngineToolDesc      EngineID = "tool-desc"
	EngineCaveman       EngineID = "caveman"
	EngineAggressive    EngineID = "aggressive"
)

// AllEngineIDs returns all valid engine identifiers in canonical stackPriority order.
func AllEngineIDs() []EngineID {
	return []EngineID{
		EngineSessionDedup,
		EngineReadLifecycle,
		EngineLite,
		EngineRTK,
		EngineHeadroom,
		EngineToolDesc,
		EngineCaveman,
		EngineAggressive,
	}
}

// IsValidEngineID reports whether id is a recognized compression engine.
func IsValidEngineID(id EngineID) bool {
	return slices.Contains(AllEngineIDs(), id)
}

// PreserveSystemPromptMode controls when system prompts are protected from mutation.
type PreserveSystemPromptMode string

const (
	PreserveSystemAlways      PreserveSystemPromptMode = "always"
	PreserveSystemWhenNoCache PreserveSystemPromptMode = "whenNoCache"
	PreserveSystemNever       PreserveSystemPromptMode = "never"
)

// CavemanIntensity controls the rule aggressiveness of the Caveman prompt compressor.
type CavemanIntensity string

const (
	CavemanIntensityLite  CavemanIntensity = "lite"
	CavemanIntensityFull  CavemanIntensity = "full"
	CavemanIntensityUltra CavemanIntensity = "ultra"
)

// RtkIntensity scales line and character caps in the RTK command-output filter.
type RtkIntensity string

const (
	RtkIntensityMinimal    RtkIntensity = "minimal"
	RtkIntensityStandard   RtkIntensity = "standard"
	RtkIntensityAggressive RtkIntensity = "aggressive"
)

// RtkRawOutputRetention controls when raw tool outputs are persisted for inspection.
type RtkRawOutputRetention string

const (
	RtkRawRetentionNever    RtkRawOutputRetention = "never"
	RtkRawRetentionFailures RtkRawOutputRetention = "failures"
	RtkRawRetentionAlways   RtkRawOutputRetention = "always"
)

// OutputStyleLevel controls verbosity of injected output style directives.
type OutputStyleLevel string

const (
	OutputStyleLevelLite  OutputStyleLevel = "lite"
	OutputStyleLevelFull  OutputStyleLevel = "full"
	OutputStyleLevelUltra OutputStyleLevel = "ultra"
)

const (
	maxExclusionEntries            = 200
	maxExclusionChars              = 200
	minCacheMinutes                = 1
	maxCacheMinutes                = 60
	minHeadroomRows                = 2
	maxHeadroomRows                = 10000
	minLiteToolLength              = 256
	maxLiteToolLength              = 1000000
	minAbsoluteBudget              = 1024
	maxCavemanPreservePatterns     = 16
	maxCavemanPreservePatternBytes = 256
)

type EngineToggle struct {
	Enabled bool   `json:"enabled"`
	Level   string `json:"level,omitempty"`
}

type PipelineStep struct {
	Engine    EngineID `json:"engine"`
	Intensity string   `json:"intensity,omitempty"`
}

type CavemanConfig struct {
	Enabled              bool             `json:"enabled"`
	CompressRoles        []string         `json:"compress_roles,omitempty"`
	SkipRules            []string         `json:"skip_rules,omitempty"`
	MinMessageLength     int              `json:"min_message_length"`
	PreservePatterns     []string         `json:"preserve_patterns,omitempty"`
	Intensity            CavemanIntensity `json:"intensity"`
	Language             string           `json:"language"`
	AutoDetectLanguage   bool             `json:"auto_detect_language"`
	EnabledLanguagePacks []string         `json:"enabled_language_packs,omitempty"`
}

type RtkConfig struct {
	Enabled                  bool                  `json:"enabled"`
	Intensity                RtkIntensity          `json:"intensity"`
	ApplyToToolResults       bool                  `json:"apply_to_tool_results"`
	ApplyToCodeBlocks        bool                  `json:"apply_to_code_blocks"`
	ApplyToAssistantMessages bool                  `json:"apply_to_assistant_messages"`
	EnabledFilters           []string              `json:"enabled_filters,omitempty"`
	DisabledFilters          []string              `json:"disabled_filters,omitempty"`
	MaxLinesPerResult        int                   `json:"max_lines_per_result"`
	MaxCharsPerResult        int                   `json:"max_chars_per_result"`
	DeduplicateThreshold     int                   `json:"deduplicate_threshold"`
	CustomFiltersEnabled     bool                  `json:"custom_filters_enabled"`
	RawOutputRetention       RtkRawOutputRetention `json:"raw_output_retention"`
	RawOutputMaxBytes        int                   `json:"raw_output_max_bytes"`
	RawOutputMaxFiles        int                   `json:"raw_output_max_files"`
	RawOutputMaxAgeDays      int                   `json:"raw_output_max_age_days"`
	EnableGrouping           bool                  `json:"enable_grouping"`
	GroupingThreshold        int                   `json:"grouping_threshold"`
	EnableRenderers          bool                  `json:"enable_renderers"`
	Renderers                []string              `json:"renderers,omitempty"`
}

type LiteConfig struct {
	CompressToolResults    bool `json:"compress_tool_results"`
	MaxToolLength          int  `json:"max_tool_length"`
	ReplaceNonVisionImages bool `json:"replace_non_vision_images"`
}

type HeadroomConfig struct {
	MinRows int `json:"min_rows"`
}

type SessionDedupConfig struct {
	MinBlockChars int `json:"min_block_chars"`
	MinLines      int `json:"min_lines"`
}

type ReadLifecycleConfig struct {
	Enabled bool `json:"enabled"`
}

type ToolDescConfig struct {
	Enabled bool `json:"enabled"`
}

type AggressiveConfig struct {
	SummarizerEnabled   bool    `json:"summarizer_enabled"`
	MaxTokensPerMessage int     `json:"max_tokens_per_message"`
	MinSavingsThreshold float64 `json:"min_savings_threshold"`
	VerbatimTurns       int     `json:"verbatim_turns"`
	LightTurns          int     `json:"light_turns"`
	ModerateTurns       int     `json:"moderate_turns"`
	FullSummaryTurns    int     `json:"full_summary_turns"`
}

type OutputStyleSelection struct {
	ID    string           `json:"id"`
	Level OutputStyleLevel `json:"level"`
}

type OutputStylesConfig struct {
	Enabled     bool                   `json:"enabled"`
	AutoClarity bool                   `json:"auto_clarity"`
	Styles      []OutputStyleSelection `json:"styles,omitempty"`
}

type ContextBudgetConfig struct {
	Mode           string  `json:"mode"`
	Policy         string  `json:"policy"`
	OutputReserve  int     `json:"output_reserve"`
	SafetyMargin   int     `json:"safety_margin"`
	Percentage     float64 `json:"percentage"`
	AbsoluteBudget int     `json:"absolute_budget"`
}

type RiskGateConfig struct {
	Enabled bool `json:"enabled"`
}

type FidelityGateConfig struct {
	Enabled           bool    `json:"enabled"`
	MinPreservedRatio float64 `json:"min_preserved_ratio"`
	MinJSONKeyRatio   float64 `json:"min_json_key_ratio"`
}

type LiveZoneConfig struct {
	Enabled bool `json:"enabled"`
}

type CircuitBreakerConfig struct {
	Enabled          bool `json:"enabled"`
	FailureThreshold int  `json:"failure_threshold"`
	CooldownSec      int  `json:"cooldown_sec"`
}

type GuardrailsConfig struct {
	RiskGate       RiskGateConfig       `json:"risk_gate"`
	FidelityGate   FidelityGateConfig   `json:"fidelity_gate"`
	LiveZone       LiveZoneConfig       `json:"live_zone"`
	CircuitBreaker CircuitBreakerConfig `json:"circuit_breaker"`
}

type KeyOverride struct {
	Mode    string `json:"mode,omitempty"`
	ComboID string `json:"combo_id,omitempty"`
	Enabled *bool  `json:"enabled,omitempty"`
}

type Combo struct {
	ID            string             `json:"id"`
	Name          string             `json:"name"`
	Description   string             `json:"description"`
	Pipeline      []PipelineStep     `json:"pipeline"`
	LanguagePacks []string           `json:"language_packs,omitempty"`
	OutputStyles  OutputStylesConfig `json:"output_styles"`
	IsDefault     bool               `json:"is_default"`
	IsBuiltin     bool               `json:"is_builtin"`
	CreatedAt     string             `json:"created_at"`
	UpdatedAt     string             `json:"updated_at"`
}

type EngineBreakdown struct {
	Engine           EngineID `json:"engine"`
	OriginalTokens   int      `json:"original_tokens"`
	CompressedTokens int      `json:"compressed_tokens"`
	SavingsPercent   float64  `json:"savings_percent"`
	TechniquesUsed   []string `json:"techniques_used,omitempty"`
	RulesApplied     []string `json:"rules_applied,omitempty"`
	DurationMs       int64    `json:"duration_ms"`
	Rejected         bool     `json:"rejected,omitempty"`
	RejectReason     string   `json:"reject_reason,omitempty"`
}

type RawOutputPointer struct {
	ID       string `json:"id"`
	Command  string `json:"command,omitempty"`
	Bytes    int    `json:"bytes"`
	SHA256   string `json:"sha256"`
	Redacted bool   `json:"redacted"`
}

type Stats struct {
	OriginalTokens      int                `json:"original_tokens"`
	CompressedTokens    int                `json:"compressed_tokens"`
	TokensSaved         int                `json:"tokens_saved"`
	SavingsPercent      float64            `json:"savings_percent"`
	Mode                Mode               `json:"mode"`
	Source              string             `json:"source"`
	ComboID             string             `json:"combo_id,omitempty"`
	DurationMs          int64              `json:"duration_ms"`
	TechniquesUsed      []string           `json:"techniques_used,omitempty"`
	RulesApplied        []string           `json:"rules_applied,omitempty"`
	ValidationWarnings  []string           `json:"validation_warnings,omitempty"`
	ValidationErrors    []string           `json:"validation_errors,omitempty"`
	FallbackApplied     bool               `json:"fallback_applied,omitempty"`
	PreservedBlockCount int                `json:"preserved_block_count,omitempty"`
	OutputStylesApplied []string           `json:"output_styles_applied,omitempty"`
	OutputStyleBypass   string             `json:"output_style_bypass,omitempty"`
	RiskMaskedCount     int                `json:"risk_masked_count,omitempty"`
	LiveZoneHit         bool               `json:"live_zone_hit,omitempty"`
	EngineBreakdown     []EngineBreakdown  `json:"engine_breakdown,omitempty"`
	RawOutputPointers   []RawOutputPointer `json:"raw_output_pointers,omitempty"`
}

// Config is the single source of truth for context compression settings persisted in HubConfig.
type Config struct {
	Enabled                    bool                      `json:"enabled"`
	DefaultMode                Mode                      `json:"default_mode"`
	ActiveComboID              string                    `json:"active_combo_id,omitempty"`
	AutoTriggerTokens          int                       `json:"auto_trigger_tokens"`
	AutoTriggerMode            Mode                      `json:"auto_trigger_mode"`
	CacheMinutes               int                       `json:"cache_minutes"`
	PreserveSystemPromptMode   PreserveSystemPromptMode  `json:"preserve_system_prompt_mode"`
	Engines                    map[EngineID]EngineToggle `json:"engines,omitempty"`
	StackedPipeline            []PipelineStep            `json:"stacked_pipeline,omitempty"`
	Caveman                    CavemanConfig             `json:"caveman"`
	RTK                        RtkConfig                 `json:"rtk"`
	Lite                       LiteConfig                `json:"lite"`
	Headroom                   HeadroomConfig            `json:"headroom"`
	SessionDedup               SessionDedupConfig        `json:"session_dedup"`
	ReadLifecycle              ReadLifecycleConfig       `json:"read_lifecycle"`
	ToolDesc                   ToolDescConfig            `json:"tool_desc"`
	Aggressive                 AggressiveConfig          `json:"aggressive"`
	OutputStyles               OutputStylesConfig        `json:"output_styles"`
	ContextBudget              ContextBudgetConfig       `json:"context_budget"`
	Guardrails                 GuardrailsConfig          `json:"guardrails"`
	Exclusions                 []string                  `json:"exclusions,omitempty"`
	AllowRequestHeaderOverride bool                      `json:"allow_request_header_override"`
}

// DefaultConfig returns a safe, opt-in compression configuration with freshly allocated collections.
func DefaultConfig() Config {
	return Config{
		Enabled:                  false,
		DefaultMode:              ModeStacked,
		ActiveComboID:            "safe-lossless",
		AutoTriggerTokens:        0,
		AutoTriggerMode:          ModeLite,
		CacheMinutes:             5,
		PreserveSystemPromptMode: PreserveSystemAlways,
		Engines: map[EngineID]EngineToggle{
			EngineSessionDedup:  {Enabled: true},
			EngineReadLifecycle: {Enabled: true},
			EngineLite:          {Enabled: true},
			EngineRTK:           {Enabled: false, Level: string(RtkIntensityStandard)},
			EngineHeadroom:      {Enabled: true},
			EngineToolDesc:      {Enabled: false},
			EngineCaveman:       {Enabled: false, Level: string(CavemanIntensityLite)},
			EngineAggressive:    {Enabled: false},
		},
		StackedPipeline: []PipelineStep{
			{Engine: EngineSessionDedup},
			{Engine: EngineReadLifecycle},
			{Engine: EngineLite},
			{Engine: EngineHeadroom},
		},
		Caveman: CavemanConfig{
			Enabled:              false,
			CompressRoles:        []string{"user"},
			MinMessageLength:     50,
			Intensity:            CavemanIntensityLite,
			Language:             "en",
			AutoDetectLanguage:   true,
			EnabledLanguagePacks: []string{"en", "vi"},
		},
		RTK: RtkConfig{
			Enabled:                  false,
			Intensity:                RtkIntensityStandard,
			ApplyToToolResults:       true,
			ApplyToCodeBlocks:        false,
			ApplyToAssistantMessages: false,
			MaxLinesPerResult:        120,
			MaxCharsPerResult:        12000,
			DeduplicateThreshold:     3,
			CustomFiltersEnabled:     true,
			RawOutputRetention:       RtkRawRetentionNever,
			RawOutputMaxBytes:        1 << 20,
			RawOutputMaxFiles:        5000,
			RawOutputMaxAgeDays:      14,
			EnableGrouping:           false,
			GroupingThreshold:        3,
			EnableRenderers:          true,
		},
		Lite: LiteConfig{
			CompressToolResults:    true,
			MaxToolLength:          2000,
			ReplaceNonVisionImages: false,
		},
		Headroom: HeadroomConfig{
			MinRows: 8,
		},
		SessionDedup: SessionDedupConfig{
			MinBlockChars: 80,
			MinLines:      3,
		},
		ReadLifecycle: ReadLifecycleConfig{
			Enabled: true,
		},
		ToolDesc: ToolDescConfig{
			Enabled: false,
		},
		Aggressive: AggressiveConfig{
			SummarizerEnabled:   false,
			MaxTokensPerMessage: 2048,
			MinSavingsThreshold: 0.05,
			VerbatimTurns:       2,
			LightTurns:          4,
			ModerateTurns:       7,
			FullSummaryTurns:    10,
		},
		OutputStyles: OutputStylesConfig{
			Enabled:     false,
			AutoClarity: true,
		},
		ContextBudget: ContextBudgetConfig{
			Mode:           "off",
			Policy:         "reserve-output",
			OutputReserve:  4096,
			SafetyMargin:   1024,
			Percentage:     0.75,
			AbsoluteBudget: 0,
		},
		Guardrails: GuardrailsConfig{
			RiskGate: RiskGateConfig{Enabled: true},
			FidelityGate: FidelityGateConfig{
				Enabled:           true,
				MinPreservedRatio: 0.95,
				MinJSONKeyRatio:   0.90,
			},
			LiveZone: LiveZoneConfig{Enabled: false},
			CircuitBreaker: CircuitBreakerConfig{
				Enabled:          true,
				FailureThreshold: 3,
				CooldownSec:      30,
			},
		},
		AllowRequestHeaderOverride: true,
	}
}

// UnmarshalJSON seeds Config with safe DefaultConfig() values before decoding so partial
// JSON objects (for example {"enabled": true}) preserve default-true safety guardrails
// while honoring explicit false overrides and rejecting unknown fields.
func (c *Config) UnmarshalJSON(data []byte) error {
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("compression config must be a JSON object")
	}

	type configAlias Config
	alias := configAlias(DefaultConfig())
	// Clear pre-seeded Engines map before Decode so a caller-supplied "engines" object
	// replaces rather than merges into DefaultConfig().Engines.
	alias.Engines = nil

	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&alias); err != nil {
		return err
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		if err == nil {
			return errors.New("unexpected trailing content after compression config object")
		}
		return err
	}
	if alias.Engines == nil {
		alias.Engines = DefaultConfig().Engines
	}
	*c = Config(alias)
	return nil
}

// CloneConfig returns a nil-safe deep copy of cfg.
func CloneConfig(cfg *Config) *Config {
	if cfg == nil {
		return nil
	}
	out := *cfg
	if cfg.Engines != nil {
		out.Engines = maps.Clone(cfg.Engines)
	}
	out.StackedPipeline = slices.Clone(cfg.StackedPipeline)
	out.Exclusions = slices.Clone(cfg.Exclusions)
	out.Caveman.CompressRoles = slices.Clone(cfg.Caveman.CompressRoles)
	out.Caveman.SkipRules = slices.Clone(cfg.Caveman.SkipRules)
	out.Caveman.PreservePatterns = slices.Clone(cfg.Caveman.PreservePatterns)
	out.Caveman.EnabledLanguagePacks = slices.Clone(cfg.Caveman.EnabledLanguagePacks)
	out.RTK.EnabledFilters = slices.Clone(cfg.RTK.EnabledFilters)
	out.RTK.DisabledFilters = slices.Clone(cfg.RTK.DisabledFilters)
	out.RTK.Renderers = slices.Clone(cfg.RTK.Renderers)
	out.OutputStyles.Styles = slices.Clone(cfg.OutputStyles.Styles)
	return &out
}

// CloneKeyOverride returns a nil-safe deep copy of o.
func CloneKeyOverride(o *KeyOverride) *KeyOverride {
	if o == nil {
		return nil
	}
	out := *o
	if o.Enabled != nil {
		v := *o.Enabled
		out.Enabled = &v
	}
	return &out
}

// NormalizeKeyOverride validates and normalizes a per-API-key compression override.
func NormalizeKeyOverride(o *KeyOverride) (*KeyOverride, error) {
	if o == nil {
		return nil, nil
	}
	out := CloneKeyOverride(o)
	out.Mode = strings.ToLower(strings.TrimSpace(out.Mode))
	if out.Mode == "" {
		out.Mode = "inherit"
	}
	switch out.Mode {
	case "inherit", "off", "safe", "combo":
	default:
		return nil, fmt.Errorf("invalid key override mode %q", out.Mode)
	}
	out.ComboID = strings.TrimSpace(out.ComboID)
	if out.Mode == "combo" && out.ComboID == "" {
		return nil, errors.New("key override combo_id is required when mode is combo")
	}
	return out, nil
}

// NormalizeConfig fills zero-value sub-fields with safe defaults and validates all bounds.
func NormalizeConfig(cfg Config) (Config, error) {
	def := DefaultConfig()
	out := *CloneConfig(&cfg)

	var err error
	if out.DefaultMode, err = normalizeMode(out.DefaultMode, def.DefaultMode); err != nil {
		return Config{}, fmt.Errorf("default_mode: %w", err)
	}
	if out.AutoTriggerMode, err = normalizeMode(out.AutoTriggerMode, def.AutoTriggerMode); err != nil {
		return Config{}, fmt.Errorf("auto_trigger_mode: %w", err)
	}
	if out.AutoTriggerTokens < 0 {
		return Config{}, errors.New("auto_trigger_tokens must be >= 0")
	}
	out.ActiveComboID = strings.TrimSpace(out.ActiveComboID)

	if out.CacheMinutes == 0 {
		out.CacheMinutes = def.CacheMinutes
	} else if out.CacheMinutes < minCacheMinutes || out.CacheMinutes > maxCacheMinutes {
		return Config{}, fmt.Errorf("cache_minutes must be between %d and %d", minCacheMinutes, maxCacheMinutes)
	}

	if out.PreserveSystemPromptMode, err = normalizePreserveSystemMode(out.PreserveSystemPromptMode, def.PreserveSystemPromptMode); err != nil {
		return Config{}, err
	}

	if out.Engines == nil {
		out.Engines = maps.Clone(def.Engines)
	} else {
		cleanedEngines := make(map[EngineID]EngineToggle, len(out.Engines))
		for id, toggle := range out.Engines {
			normID := EngineID(strings.ToLower(strings.TrimSpace(string(id))))
			if !IsValidEngineID(normID) {
				return Config{}, fmt.Errorf("invalid engine id %q in engines", id)
			}
			toggle.Level = strings.ToLower(strings.TrimSpace(toggle.Level))
			if err := validateEngineLevel(normID, toggle.Level); err != nil {
				return Config{}, err
			}
			cleanedEngines[normID] = toggle
		}
		out.Engines = cleanedEngines
	}

	if len(out.StackedPipeline) > 0 {
		cleanedPipeline := make([]PipelineStep, 0, len(out.StackedPipeline))
		for _, step := range out.StackedPipeline {
			normID := EngineID(strings.ToLower(strings.TrimSpace(string(step.Engine))))
			if !IsValidEngineID(normID) {
				return Config{}, fmt.Errorf("invalid engine id %q in stacked_pipeline", step.Engine)
			}
			intensity := strings.ToLower(strings.TrimSpace(step.Intensity))
			if err := validateEngineLevel(normID, intensity); err != nil {
				return Config{}, err
			}
			cleanedPipeline = append(cleanedPipeline, PipelineStep{
				Engine:    normID,
				Intensity: intensity,
			})
		}
		out.StackedPipeline = cleanedPipeline
	}

	if err := normalizeCavemanConfig(&out.Caveman, def.Caveman); err != nil {
		return Config{}, err
	}
	if err := normalizeRtkConfig(&out.RTK, def.RTK); err != nil {
		return Config{}, err
	}
	if err := normalizeLiteConfig(&out.Lite, def.Lite); err != nil {
		return Config{}, err
	}
	if err := normalizeHeadroomConfig(&out.Headroom, def.Headroom); err != nil {
		return Config{}, err
	}
	if err := normalizeSessionDedupConfig(&out.SessionDedup, def.SessionDedup); err != nil {
		return Config{}, err
	}
	if err := normalizeAggressiveConfig(&out.Aggressive, def.Aggressive); err != nil {
		return Config{}, err
	}
	if err := normalizeOutputStylesConfig(&out.OutputStyles); err != nil {
		return Config{}, err
	}
	if err := normalizeContextBudgetConfig(&out.ContextBudget, def.ContextBudget); err != nil {
		return Config{}, err
	}
	if err := normalizeGuardrailsConfig(&out.Guardrails, def.Guardrails); err != nil {
		return Config{}, err
	}
	if out.Exclusions, err = normalizeExclusions(out.Exclusions); err != nil {
		return Config{}, err
	}

	return out, nil
}

func normalizeMode(m Mode, fallback Mode) (Mode, error) {
	norm := Mode(strings.ToLower(strings.TrimSpace(string(m))))
	if norm == "" {
		return fallback, nil
	}
	switch norm {
	case ModeOff, ModeLite, ModeStandard, ModeRTK, ModeAggressive, ModeStacked:
		return norm, nil
	default:
		return "", fmt.Errorf("invalid compression mode %q", m)
	}
}

func normalizePreserveSystemMode(m PreserveSystemPromptMode, fallback PreserveSystemPromptMode) (PreserveSystemPromptMode, error) {
	raw := strings.TrimSpace(string(m))
	if raw == "" {
		return fallback, nil
	}
	switch strings.ToLower(raw) {
	case "always":
		return PreserveSystemAlways, nil
	case "whennocache":
		return PreserveSystemWhenNoCache, nil
	case "never":
		return PreserveSystemNever, nil
	default:
		return "", fmt.Errorf("invalid preserve_system_prompt_mode %q", m)
	}
}

func validateEngineLevel(id EngineID, level string) error {
	if level == "" {
		return nil
	}
	switch id {
	case EngineCaveman:
		switch CavemanIntensity(level) {
		case CavemanIntensityLite, CavemanIntensityFull, CavemanIntensityUltra:
			return nil
		default:
			return fmt.Errorf("invalid caveman intensity %q", level)
		}
	case EngineRTK:
		switch RtkIntensity(level) {
		case RtkIntensityMinimal, RtkIntensityStandard, RtkIntensityAggressive:
			return nil
		default:
			return fmt.Errorf("invalid rtk intensity %q", level)
		}
	default:
		return nil
	}
}

func normalizeCavemanConfig(c *CavemanConfig, def CavemanConfig) error {
	if c.MinMessageLength < 0 {
		return errors.New("caveman.min_message_length must be >= 0")
	}
	intensity := CavemanIntensity(strings.ToLower(strings.TrimSpace(string(c.Intensity))))
	if intensity == "" {
		intensity = def.Intensity
	}
	switch intensity {
	case CavemanIntensityLite, CavemanIntensityFull, CavemanIntensityUltra:
		c.Intensity = intensity
	default:
		return fmt.Errorf("invalid caveman.intensity %q", c.Intensity)
	}

	lang := strings.ToLower(strings.TrimSpace(c.Language))
	if lang == "" {
		lang = def.Language
	}
	c.Language = lang

	roles := dedupeLowerTrim(c.CompressRoles)
	if len(roles) == 0 {
		roles = slices.Clone(def.CompressRoles)
	}
	for _, r := range roles {
		switch r {
		case "user", "assistant", "system":
		default:
			return fmt.Errorf("invalid caveman.compress_roles entry %q", r)
		}
	}
	c.CompressRoles = roles
	c.SkipRules = dedupeTrim(c.SkipRules)
	c.PreservePatterns = dedupeTrim(c.PreservePatterns)
	if len(c.PreservePatterns) > maxCavemanPreservePatterns {
		return fmt.Errorf("caveman.preserve_patterns cannot exceed %d patterns", maxCavemanPreservePatterns)
	}
	for _, pat := range c.PreservePatterns {
		if len(pat) > maxCavemanPreservePatternBytes {
			return fmt.Errorf("caveman.preserve_patterns entry exceeds %d bytes", maxCavemanPreservePatternBytes)
		}
		if _, err := regexp2.Compile(pat, regexp2.Multiline); err != nil {
			return fmt.Errorf("invalid caveman.preserve_patterns entry %q: %w", pat, err)
		}
	}

	packs := dedupeLowerTrim(c.EnabledLanguagePacks)
	if len(packs) == 0 {
		packs = slices.Clone(def.EnabledLanguagePacks)
	}
	c.EnabledLanguagePacks = packs
	return nil
}

func normalizeRtkConfig(c *RtkConfig, def RtkConfig) error {
	intensity := RtkIntensity(strings.ToLower(strings.TrimSpace(string(c.Intensity))))
	if intensity == "" {
		intensity = def.Intensity
	}
	switch intensity {
	case RtkIntensityMinimal, RtkIntensityStandard, RtkIntensityAggressive:
		c.Intensity = intensity
	default:
		return fmt.Errorf("invalid rtk.intensity %q", c.Intensity)
	}

	// Zero means unlimited for both max_lines_per_result and max_chars_per_result.
	if c.MaxLinesPerResult < 0 {
		return errors.New("rtk.max_lines_per_result must be >= 0")
	}
	if c.MaxCharsPerResult < 0 {
		return errors.New("rtk.max_chars_per_result must be >= 0")
	}
	if c.DeduplicateThreshold == 0 {
		c.DeduplicateThreshold = def.DeduplicateThreshold
	} else if c.DeduplicateThreshold < 2 {
		return errors.New("rtk.deduplicate_threshold must be >= 2")
	}

	retention := RtkRawOutputRetention(strings.ToLower(strings.TrimSpace(string(c.RawOutputRetention))))
	if retention == "" {
		retention = def.RawOutputRetention
	}
	switch retention {
	case RtkRawRetentionNever, RtkRawRetentionFailures, RtkRawRetentionAlways:
		c.RawOutputRetention = retention
	default:
		return fmt.Errorf("invalid rtk.raw_output_retention %q", c.RawOutputRetention)
	}

	if c.RawOutputMaxBytes == 0 {
		c.RawOutputMaxBytes = def.RawOutputMaxBytes
	} else if c.RawOutputMaxBytes < 0 {
		return errors.New("rtk.raw_output_max_bytes must be >= 0")
	}
	if c.RawOutputMaxFiles == 0 {
		c.RawOutputMaxFiles = def.RawOutputMaxFiles
	} else if c.RawOutputMaxFiles < 0 {
		return errors.New("rtk.raw_output_max_files must be >= 0")
	}
	if c.RawOutputMaxAgeDays == 0 {
		c.RawOutputMaxAgeDays = def.RawOutputMaxAgeDays
	} else if c.RawOutputMaxAgeDays < 0 {
		return errors.New("rtk.raw_output_max_age_days must be >= 0")
	}
	if c.GroupingThreshold == 0 {
		c.GroupingThreshold = def.GroupingThreshold
	} else if c.GroupingThreshold < 2 {
		return errors.New("rtk.grouping_threshold must be >= 2")
	}

	c.EnabledFilters = dedupeLowerTrim(c.EnabledFilters)
	c.DisabledFilters = dedupeLowerTrim(c.DisabledFilters)
	c.Renderers = dedupeLowerTrim(c.Renderers)
	return nil
}

func normalizeLiteConfig(c *LiteConfig, def LiteConfig) error {
	if c.MaxToolLength == 0 {
		c.MaxToolLength = def.MaxToolLength
		return nil
	}
	if c.MaxToolLength < minLiteToolLength || c.MaxToolLength > maxLiteToolLength {
		return fmt.Errorf("lite.max_tool_length must be between %d and %d", minLiteToolLength, maxLiteToolLength)
	}
	return nil
}

func normalizeHeadroomConfig(c *HeadroomConfig, def HeadroomConfig) error {
	if c.MinRows == 0 {
		c.MinRows = def.MinRows
		return nil
	}
	if c.MinRows < minHeadroomRows || c.MinRows > maxHeadroomRows {
		return fmt.Errorf("headroom.min_rows must be between %d and %d", minHeadroomRows, maxHeadroomRows)
	}
	return nil
}

func normalizeSessionDedupConfig(c *SessionDedupConfig, def SessionDedupConfig) error {
	if c.MinBlockChars == 0 {
		c.MinBlockChars = def.MinBlockChars
	} else if c.MinBlockChars < 0 {
		return errors.New("session_dedup.min_block_chars must be >= 0")
	}
	if c.MinLines == 0 {
		c.MinLines = def.MinLines
	} else if c.MinLines < 0 {
		return errors.New("session_dedup.min_lines must be >= 0")
	}
	return nil
}

func normalizeAggressiveConfig(c *AggressiveConfig, def AggressiveConfig) error {
	if c.MaxTokensPerMessage == 0 {
		c.MaxTokensPerMessage = def.MaxTokensPerMessage
	} else if c.MaxTokensPerMessage < 0 {
		return errors.New("aggressive.max_tokens_per_message must be >= 0")
	}
	if c.MinSavingsThreshold == 0 {
		c.MinSavingsThreshold = def.MinSavingsThreshold
	} else if isInvalidUnitFloat(c.MinSavingsThreshold) {
		return errors.New("aggressive.min_savings_threshold must be between 0 and 1")
	}
	if c.VerbatimTurns == 0 {
		c.VerbatimTurns = def.VerbatimTurns
	} else if c.VerbatimTurns < 0 {
		return errors.New("aggressive.verbatim_turns must be >= 0")
	}
	if c.LightTurns == 0 {
		c.LightTurns = def.LightTurns
	} else if c.LightTurns < 0 {
		return errors.New("aggressive.light_turns must be >= 0")
	}
	if c.ModerateTurns == 0 {
		c.ModerateTurns = def.ModerateTurns
	} else if c.ModerateTurns < 0 {
		return errors.New("aggressive.moderate_turns must be >= 0")
	}
	if c.FullSummaryTurns == 0 {
		c.FullSummaryTurns = def.FullSummaryTurns
	} else if c.FullSummaryTurns < 0 {
		return errors.New("aggressive.full_summary_turns must be >= 0")
	}
	return nil
}

func normalizeOutputStylesConfig(c *OutputStylesConfig) error {
	if len(c.Styles) == 0 {
		c.Styles = nil
		return nil
	}
	seen := make(map[string]struct{}, len(c.Styles))
	cleaned := make([]OutputStyleSelection, 0, len(c.Styles))
	for _, s := range c.Styles {
		id := strings.ToLower(strings.TrimSpace(s.ID))
		if id == "" {
			return errors.New("output_styles.styles entry has empty id")
		}
		level := OutputStyleLevel(strings.ToLower(strings.TrimSpace(string(s.Level))))
		if level == "" {
			level = OutputStyleLevelFull
		}
		switch level {
		case OutputStyleLevelLite, OutputStyleLevelFull, OutputStyleLevelUltra:
		default:
			return fmt.Errorf("invalid output style level %q for %q", s.Level, id)
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		cleaned = append(cleaned, OutputStyleSelection{ID: id, Level: level})
	}
	c.Styles = cleaned
	return nil
}

func normalizeContextBudgetConfig(c *ContextBudgetConfig, def ContextBudgetConfig) error {
	c.Mode = strings.ToLower(strings.TrimSpace(c.Mode))
	if c.Mode == "" {
		c.Mode = def.Mode
	}
	switch c.Mode {
	case "off", "floor", "replace-autotrigger":
	default:
		return fmt.Errorf("invalid context_budget.mode %q", c.Mode)
	}

	c.Policy = strings.ToLower(strings.TrimSpace(c.Policy))
	if c.Policy == "" {
		c.Policy = def.Policy
	}
	switch c.Policy {
	case "reserve-output", "percentage", "absolute":
	default:
		return fmt.Errorf("invalid context_budget.policy %q", c.Policy)
	}

	if c.OutputReserve == 0 {
		c.OutputReserve = def.OutputReserve
	} else if c.OutputReserve < 0 {
		return errors.New("context_budget.output_reserve must be >= 0")
	}
	if c.SafetyMargin < 0 {
		return errors.New("context_budget.safety_margin must be >= 0")
	}
	if c.Percentage == 0 {
		c.Percentage = def.Percentage
	} else if isInvalidUnitFloat(c.Percentage) {
		return errors.New("context_budget.percentage must be between 0 and 1")
	}
	if c.AbsoluteBudget < 0 {
		return errors.New("context_budget.absolute_budget must be >= 0")
	}
	if c.Mode != "off" && c.Policy == "absolute" && c.AbsoluteBudget < minAbsoluteBudget {
		return fmt.Errorf("context_budget.absolute_budget must be >= %d when policy is absolute", minAbsoluteBudget)
	}
	return nil
}

func normalizeGuardrailsConfig(c *GuardrailsConfig, def GuardrailsConfig) error {
	if c.FidelityGate.MinPreservedRatio == 0 {
		c.FidelityGate.MinPreservedRatio = def.FidelityGate.MinPreservedRatio
	} else if isInvalidUnitFloat(c.FidelityGate.MinPreservedRatio) {
		return errors.New("guardrails.fidelity_gate.min_preserved_ratio must be between 0 and 1")
	}
	if c.FidelityGate.MinJSONKeyRatio == 0 {
		c.FidelityGate.MinJSONKeyRatio = def.FidelityGate.MinJSONKeyRatio
	} else if isInvalidUnitFloat(c.FidelityGate.MinJSONKeyRatio) {
		return errors.New("guardrails.fidelity_gate.min_json_key_ratio must be between 0 and 1")
	}
	if c.CircuitBreaker.FailureThreshold == 0 {
		c.CircuitBreaker.FailureThreshold = def.CircuitBreaker.FailureThreshold
	} else if c.CircuitBreaker.FailureThreshold < 0 {
		return errors.New("guardrails.circuit_breaker.failure_threshold must be >= 0")
	}
	if c.CircuitBreaker.CooldownSec == 0 {
		c.CircuitBreaker.CooldownSec = def.CircuitBreaker.CooldownSec
	} else if c.CircuitBreaker.CooldownSec < 0 {
		return errors.New("guardrails.circuit_breaker.cooldown_sec must be >= 0")
	}
	return nil
}

func normalizeExclusions(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		entry := strings.ToLower(strings.TrimSpace(raw))
		if entry == "" {
			continue
		}
		if utf8.RuneCountInString(entry) > maxExclusionChars {
			return nil, fmt.Errorf("exclusions entry exceeds %d characters", maxExclusionChars)
		}
		if _, dup := seen[entry]; dup {
			continue
		}
		seen[entry] = struct{}{}
		out = append(out, entry)
		if len(out) > maxExclusionEntries {
			return nil, fmt.Errorf("exclusions cannot exceed %d entries", maxExclusionEntries)
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

func isInvalidUnitFloat(v float64) bool {
	return math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 1
}

func dedupeLowerTrim(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		v := strings.ToLower(strings.TrimSpace(raw))
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func dedupeTrim(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, raw := range in {
		v := strings.TrimSpace(raw)
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
