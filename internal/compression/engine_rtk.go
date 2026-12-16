package compression

import (
	"context"
	"regexp"
	"slices"
	"strings"
	"sync"

	"unified2api/internal/hub/tokencount"
)

// RtkTextOptions configures single-text RTK processing for direct calls, Studio preview, and tests.
type RtkTextOptions struct {
	Config      RtkConfig
	Command     string
	ToolName    string
	SkipFilters bool
	ToolResult  bool
}

// RtkTextResult captures the outcome and diagnostics of processing one text string with RTK.
type RtkTextResult struct {
	Text              string             `json:"text"`
	Compressed        bool               `json:"compressed"`
	OriginalTokens    int                `json:"original_tokens"`
	CompressedTokens  int                `json:"compressed_tokens"`
	Detection         CommandDetection   `json:"detection"`
	FilterID          string             `json:"filter_id,omitempty"`
	Renderer          string             `json:"renderer,omitempty"`
	TechniquesUsed    []string           `json:"techniques_used,omitempty"`
	RulesApplied      []string           `json:"rules_applied,omitempty"`
	RawOutputPointers []RawOutputPointer `json:"raw_output_pointers,omitempty"`
}

// RtkFilterSummary describes one compiled RTK filter for catalog and admin inspection endpoints.
type RtkFilterSummary struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Description  string   `json:"description"`
	CommandTypes []string `json:"command_types,omitempty"`
	Category     string   `json:"category"`
	Priority     int      `json:"priority"`
	Source       string   `json:"source"`
	SourceFormat string   `json:"source_format"`
}

var reRtkPipelineMarker = regexp.MustCompile(`(?i)^\s*\[(?:rtk|dedup|ccr|compressed)[:\]]`)

// RtkEngine implements command-output filtering with 56 embedded RE2 filters, 12 structural
// and semantic renderers, deduplication, grouping, smart truncation, TOML v1 custom filters,
// and redacted raw-output retention.
type RtkEngine struct {
	dataDir  string
	rawStore *RawOutputStore

	mu                  sync.RWMutex
	builtin             []*CompiledFilter
	custom              []*CompiledFilter
	combined            []*CompiledFilter
	embeddedDiagnostics []string
	customDiagnostics   []string
}

// NewRtkEngine creates an RtkEngine backed by embedded filters and <dataDir>/compression/rtk/.
func NewRtkEngine(dataDir string) *RtkEngine {
	eng := &RtkEngine{
		dataDir:  strings.TrimSpace(dataDir),
		rawStore: NewRawOutputStore(dataDir),
	}
	builtin, err := LoadEmbeddedRtkFilters()
	if err != nil {
		eng.embeddedDiagnostics = append(eng.embeddedDiagnostics, "Failed to load embedded RTK filters: "+err.Error())
	} else {
		eng.builtin = builtin
	}
	eng.ReloadCustomFilters()
	return eng
}

// ID returns the canonical engine identifier for RTK.
func (e *RtkEngine) ID() EngineID {
	return EngineRTK
}

// Meta returns static registry metadata for RTK.
func (e *RtkEngine) Meta() EngineMeta {
	return EngineMeta{
		ID:            EngineRTK,
		Label:         "RTK",
		StackPriority: 10,
		Levels: []string{
			string(RtkIntensityMinimal),
			string(RtkIntensityStandard),
			string(RtkIntensityAggressive),
		},
		Lossy:       true,
		CacheImpact: CacheImpactModerate,
		Description: "Command-output filtering engine with 56 embedded tool filters, structural renderers, deduplication, and smart truncation.",
	}
}

// RawStore returns the engine's bounded, redacted RawOutputStore.
func (e *RtkEngine) RawStore() *RawOutputStore {
	if e == nil {
		return nil
	}
	return e.rawStore
}

// ReloadCustomFilters reloads global custom filters strictly from <dataDir>/compression/rtk/.
func (e *RtkEngine) ReloadCustomFilters() {
	if e == nil {
		return
	}
	custom, diags := loadCustomRtkFilters(e.dataDir)

	e.mu.Lock()
	defer e.mu.Unlock()
	e.custom = custom
	e.customDiagnostics = diags

	merged := make([]*CompiledFilter, 0, len(custom)+len(e.builtin))
	merged = append(merged, custom...)
	merged = append(merged, e.builtin...)
	sortCompiledFilters(merged)
	e.combined = merged
}

// FilterCatalog returns sorted filter metadata across active global + builtin filters along
// with any embedded and custom filter load diagnostics.
func (e *RtkEngine) FilterCatalog() ([]RtkFilterSummary, []string) {
	if e == nil {
		return nil, nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()

	out := make([]RtkFilterSummary, 0, len(e.combined))
	for _, f := range e.combined {
		out = append(out, RtkFilterSummary{
			ID:           f.ID,
			Name:         f.Name,
			Description:  f.Description,
			CommandTypes: slices.Clone(f.CommandTypes),
			Category:     f.Category,
			Priority:     f.Priority,
			Source:       f.Source,
			SourceFormat: f.SourceFormat,
		})
	}
	var diags []string
	if len(e.embeddedDiagnostics)+len(e.customDiagnostics) > 0 {
		diags = make([]string, 0, len(e.embeddedDiagnostics)+len(e.customDiagnostics))
		diags = append(diags, e.embeddedDiagnostics...)
		diags = append(diags, e.customDiagnostics...)
	}
	return out, diags
}

func (e *RtkEngine) activeFilters(customEnabled bool) []*CompiledFilter {
	if e == nil {
		return nil
	}
	e.mu.RLock()
	defer e.mu.RUnlock()
	if customEnabled {
		return e.combined
	}
	return e.builtin
}

// MatchFilter resolves the highest-precedence filter matching text and explicitCommand.
func (e *RtkEngine) MatchFilter(text, explicitCommand string, cfg RtkConfig) *CompiledFilter {
	det := DetectCommandType(text, explicitCommand)
	return matchCompiledFilter(e.activeFilters(cfg.CustomFiltersEnabled), text, explicitCommand, det)
}

// Apply runs RTK compression across eligible tool-result and assistant slots in p while
// honoring LiveStartIndex, cache_control, tool errors, ToolMeta correlation, assistant
// code-blocks-only isolation, and strict token non-expansion.
func (e *RtkEngine) Apply(ctx context.Context, p *AdaptedPayload, opts ApplyOptions) (StepStats, error) {
	if ctx != nil && ctx.Err() != nil {
		return StepStats{}, ctx.Err()
	}
	if p == nil {
		return StepStats{}, nil
	}

	origTokens := p.EstimateTokens()
	stats := StepStats{
		OriginalTokens:   origTokens,
		CompressedTokens: origTokens,
	}

	cfg := resolveEffectiveRtkConfig(opts)
	var (
		allTechniques []string
		allRules      []string
		allPointers   []RawOutputPointer
	)

	for i := range p.Messages {
		if ctx != nil && ctx.Err() != nil {
			return stats, ctx.Err()
		}
		msg := &p.Messages[i]
		if msg.Dropped || msg.Index < opts.LiveStartIndex {
			continue
		}
		for _, slot := range msg.Slots {
			if slot == nil || slot.HasCacheControl || slot.IsToolError || slot.IsSystem {
				continue
			}
			if strings.TrimSpace(slot.Text) == "" {
				continue
			}

			var res RtkTextResult
			switch {
			case slot.IsToolResult:
				if cfg.ApplyToToolResults {
					cmd, toolName, skipFilters := resolveSlotToolMeta(slot)
					res = e.ProcessText(slot.Text, RtkTextOptions{
						Config:      cfg,
						Command:     cmd,
						ToolName:    toolName,
						SkipFilters: skipFilters,
						ToolResult:  true,
					})
				} else if cfg.ApplyToCodeBlocks && hasCodeFenceText(slot.Text) {
					res = e.processCodeBlocksOnly(slot.Text, cfg)
				} else {
					continue
				}

			case slot.Role == "assistant":
				if cfg.ApplyToAssistantMessages {
					res = e.ProcessText(slot.Text, RtkTextOptions{
						Config:     cfg,
						ToolResult: false,
					})
				} else if cfg.ApplyToCodeBlocks && hasCodeFenceText(slot.Text) {
					// Assistant code-blocks-only mode: process ONLY fenced code blocks and
					// never run filters, dedup, or truncation on surrounding prose.
					res = e.processCodeBlocksOnly(slot.Text, cfg)
				} else {
					continue
				}

			default:
				continue
			}

			if res.Compressed && res.Text != slot.Text && tokencount.Estimate(res.Text) < tokencount.Estimate(slot.Text) {
				slot.Text = res.Text
				allTechniques = append(allTechniques, res.TechniquesUsed...)
				allRules = append(allRules, res.RulesApplied...)
				allPointers = append(allPointers, res.RawOutputPointers...)
			}
		}
	}

	stats.CompressedTokens = p.EstimateTokens()
	stats.TechniquesUsed = uniqueStrings(allTechniques)
	stats.RulesApplied = uniqueStrings(allRules)
	stats.RawOutputPointers = allPointers
	return stats, nil
}

// ProcessText executes the full RTK pipeline (structural renderers -> filter matching ->
// line filtering -> semantic renderers -> fenced code whitespace -> dedup -> grouping ->
// smart truncation -> non-expansion check -> raw-output retention) on a single string.
func (e *RtkEngine) ProcessText(text string, opts RtkTextOptions) RtkTextResult {
	cfg := normalizeRuntimeRtkConfig(opts.Config)
	origTokens := tokencount.Estimate(text)
	if strings.TrimSpace(text) == "" {
		return RtkTextResult{
			Text:             text,
			OriginalTokens:   origTokens,
			CompressedTokens: origTokens,
		}
	}

	var (
		techniques []string
		rules      []string
	)

	// 1. Opt-in structural renderers run on the original text before any line filter can drop lines.
	det := DetectCommandType(text, opts.Command)
	matchedFilter := matchCompiledFilter(e.activeFilters(cfg.CustomFiltersEnabled), text, opts.Command, det)
	customOwns := filterOwnedByOperator(matchedFilter, cfg)

	structDec := tryStructuralRender(text, cfg, opts, customOwns)
	switch structDec.kind {
	case structuralPreserve:
		return RtkTextResult{
			Text:             text,
			Compressed:       false,
			OriginalTokens:   origTokens,
			CompressedTokens: origTokens,
			Detection:        det,
		}
	case structuralRendered:
		return e.finishRtkText(
			text,
			structDec.text,
			cfg,
			det,
			"",
			structDec.renderer,
			origTokens,
			[]string{"rtk-render:" + structDec.renderer},
			[]string{"rtk:render:" + structDec.renderer},
		)
	}
	if structDec.overBudget {
		rules = append(rules, "rtk:structural:over-budget")
	}

	// 2. Document-like reads bypass destructive filters, deduplication, grouping, and truncation.
	isDocRead := IsDocumentLikeRead(text, det) || (opts.SkipFilters && det.Confidence < 0.5)
	result := text
	appliedFilterID := ""
	appliedRenderer := ""
	var filterPriority []*regexp.Regexp

	// 3. Command-aware line filtering.
	if !opts.SkipFilters && !isDocRead && matchedFilter != nil {
		if isFilterEnabled(matchedFilter.ID, cfg) {
			effectiveCmd := det.Command
			if effectiveCmd == "" {
				effectiveCmd = SplitCompositeCommand(strings.TrimSpace(opts.Command))
			}
			allowDestructive := det.Confidence >= 0.5 || FilterMatchesCommand(matchedFilter, effectiveCmd)
			filtered := applyLineFilterDetailed(result, matchedFilter, cfg, allowDestructive)
			result = filtered.text
			appliedFilterID = matchedFilter.ID
			filterPriority = matchedFilter.PriorityPatterns
			if len(filtered.appliedRules) > 0 {
				techniques = append(techniques, "rtk-filter")
				rules = append(rules, filtered.appliedRules...)
			}
		}
	}

	// 4. Opt-in semantic renderers (fail-open).
	if cfg.EnableRenderers && !isDocRead {
		if rendered := ApplySemanticRenderer(result, det, cfg); rendered.Changed {
			result = rendered.Text
			appliedRenderer = rendered.Renderer
			techniques = append(techniques, "rtk-render:"+rendered.Renderer)
			rules = append(rules, "rtk:render:"+rendered.Renderer)
		}
	}

	// 5. Fenced code whitespace cleanup when applyToCodeBlocks is active.
	if cfg.ApplyToCodeBlocks && hasCodeFenceText(result) {
		stripped := StripFencedCodeWhitespace(result)
		if stripped != result {
			result = stripped
			techniques = append(techniques, "rtk-code-strip")
			rules = append(rules, "rtk:code-strip")
		}
	}

	// 6. Consecutive line deduplication — skipped for non-shell tools AND document-like reads.
	if !opts.SkipFilters && !isDocRead {
		deduped, collapsed := DeduplicateRepeatedLines(result, cfg.DeduplicateThreshold)
		if collapsed > 0 {
			result = deduped
			techniques = append(techniques, "rtk-dedup")
			rules = append(rules, "rtk:dedup")
		}
	}

	// 7. Opt-in near-duplicate line grouping — skipped for non-shell tools and document-like reads.
	if cfg.EnableGrouping && !opts.SkipFilters && !isDocRead {
		grouped, count := GroupSimilarLines(result, cfg.GroupingThreshold)
		if count > 0 {
			result = grouped
			techniques = append(techniques, "rtk-grouping")
			rules = append(rules, "rtk:grouping")
		}
	}

	// 8. Final SmartTruncate cap — skipped for document-like reads; 0 means unlimited.
	if !isDocRead {
		maxLines := EffectiveMaxLines(cfg.MaxLinesPerResult, cfg.Intensity)
		preserveHead := 24
		preserveTail := 24
		if cfg.Intensity == RtkIntensityAggressive {
			preserveHead = 16
			preserveTail = 16
		}
		priority := make([]*regexp.Regexp, 0, 2+len(filterPriority))
		priority = append(priority, SeverityPattern, reRtkPipelineMarker)
		priority = append(priority, filterPriority...)

		truncated := SmartTruncate(result, maxLines, cfg.MaxCharsPerResult, preserveHead, preserveTail, priority)
		if truncated != result {
			result = truncated
			techniques = append(techniques, "rtk-truncate")
			rules = append(rules, "rtk:truncate")
		}
	}

	return e.finishRtkText(text, result, cfg, det, appliedFilterID, appliedRenderer, origTokens, techniques, rules)
}

func (e *RtkEngine) processCodeBlocksOnly(text string, cfg RtkConfig) RtkTextResult {
	origTokens := tokencount.Estimate(text)
	var (
		techniques []string
		rules      []string
		pointers   []RawOutputPointer
		anyChanged bool
	)

	blockCfg := cfg
	blockCfg.ApplyToCodeBlocks = false

	nextText := transformFencedCodeBlocks(text, func(_ string, body string) string {
		if strings.TrimSpace(body) == "" {
			return body
		}
		candidate := body
		cmd := DetectCommandFromText(body)
		det := DetectCommandType(body, cmd)
		if !IsDocumentLikeRead(body, det) {
			proc := e.ProcessText(body, RtkTextOptions{
				Config:     blockCfg,
				Command:    cmd,
				ToolResult: cmd != "",
			})
			if proc.Compressed {
				candidate = proc.Text
				techniques = append(techniques, proc.TechniquesUsed...)
				rules = append(rules, proc.RulesApplied...)
				pointers = append(pointers, proc.RawOutputPointers...)
			}
		}

		stripped := stripCodeBlockBody(candidate)
		if stripped != candidate {
			candidate = stripped
			techniques = append(techniques, "rtk-code-strip")
			rules = append(rules, "rtk:code-strip")
		}

		if candidate != body && tokencount.Estimate(candidate) <= tokencount.Estimate(body) {
			anyChanged = true
			return candidate
		}
		return body
	})

	if !anyChanged {
		return RtkTextResult{
			Text:             text,
			Compressed:       false,
			OriginalTokens:   origTokens,
			CompressedTokens: origTokens,
		}
	}

	compTokens := tokencount.Estimate(nextText)
	if compTokens >= origTokens {
		return RtkTextResult{
			Text:             text,
			Compressed:       false,
			OriginalTokens:   origTokens,
			CompressedTokens: origTokens,
		}
	}

	return RtkTextResult{
		Text:              nextText,
		Compressed:        true,
		OriginalTokens:    origTokens,
		CompressedTokens:  compTokens,
		TechniquesUsed:    uniqueStrings(techniques),
		RulesApplied:      uniqueStrings(rules),
		RawOutputPointers: pointers,
	}
}

func (e *RtkEngine) finishRtkText(
	original string,
	result string,
	cfg RtkConfig,
	det CommandDetection,
	filterID string,
	renderer string,
	origTokens int,
	techniques []string,
	rules []string,
) RtkTextResult {
	compTokens := tokencount.Estimate(result)
	if compTokens >= origTokens {
		return RtkTextResult{
			Text:             original,
			Compressed:       false,
			OriginalTokens:   origTokens,
			CompressedTokens: origTokens,
			Detection:        det,
			FilterID:         filterID,
			Renderer:         renderer,
			TechniquesUsed:   uniqueStrings(techniques),
			RulesApplied:     uniqueStrings(rules),
		}
	}

	var pointers []RawOutputPointer
	if e != nil && e.rawStore != nil && cfg.RawOutputRetention != RtkRawRetentionNever && cfg.RawOutputRetention != "" {
		ptr, err := e.rawStore.Persist(original, RawOutputPersistOptions{
			Retention: cfg.RawOutputRetention,
			Command:   det.Command,
			MaxBytes:  cfg.RawOutputMaxBytes,
		})
		if err == nil && ptr != nil {
			pointers = append(pointers, *ptr)
			techniques = append(techniques, "rtk-raw-output-retention")
			rules = append(rules, "rtk:raw-output-retention")
		}
		e.rawStore.SchedulePurge(cfg.RawOutputMaxFiles, cfg.RawOutputMaxAgeDays)
	}

	return RtkTextResult{
		Text:              result,
		Compressed:        true,
		OriginalTokens:    origTokens,
		CompressedTokens:  compTokens,
		Detection:         det,
		FilterID:          filterID,
		Renderer:          renderer,
		TechniquesUsed:    uniqueStrings(techniques),
		RulesApplied:      uniqueStrings(rules),
		RawOutputPointers: pointers,
	}
}

func resolveEffectiveRtkConfig(opts ApplyOptions) RtkConfig {
	cfg := normalizeRuntimeRtkConfig(opts.Config.RTK)
	if opts.Intensity != "" {
		cand := RtkIntensity(strings.ToLower(strings.TrimSpace(opts.Intensity)))
		switch cand {
		case RtkIntensityMinimal, RtkIntensityStandard, RtkIntensityAggressive:
			cfg.Intensity = cand
		}
	}
	return cfg
}

func normalizeRuntimeRtkConfig(cfg RtkConfig) RtkConfig {
	switch cfg.Intensity {
	case RtkIntensityMinimal, RtkIntensityStandard, RtkIntensityAggressive:
	default:
		cfg.Intensity = RtkIntensityStandard
	}
	// Preserve 0 as unlimited for MaxLinesPerResult and MaxCharsPerResult.
	if cfg.MaxLinesPerResult < 0 {
		cfg.MaxLinesPerResult = 0
	}
	if cfg.MaxCharsPerResult < 0 {
		cfg.MaxCharsPerResult = 0
	}
	if cfg.DeduplicateThreshold < 2 {
		cfg.DeduplicateThreshold = 3
	}
	if cfg.GroupingThreshold < 2 {
		cfg.GroupingThreshold = 3
	}
	switch cfg.RawOutputRetention {
	case RtkRawRetentionNever, RtkRawRetentionFailures, RtkRawRetentionAlways:
	default:
		cfg.RawOutputRetention = RtkRawRetentionNever
	}
	if cfg.RawOutputMaxBytes <= 0 {
		cfg.RawOutputMaxBytes = defaultRawOutputBytes
	}
	if cfg.RawOutputMaxFiles <= 0 {
		cfg.RawOutputMaxFiles = defaultRawOutputFiles
	}
	if cfg.RawOutputMaxAgeDays <= 0 {
		cfg.RawOutputMaxAgeDays = defaultRawOutputAge
	}
	return cfg
}

func resolveSlotToolMeta(slot *TextSlot) (command, toolName string, skipFilters bool) {
	if slot == nil || slot.ToolMeta == nil {
		return "", "", false
	}
	if slot.ToolMeta.IsShell {
		return slot.ToolMeta.Command, slot.ToolMeta.ToolName, false
	}
	return "", slot.ToolMeta.ToolName, true
}

func filterOwnedByOperator(f *CompiledFilter, cfg RtkConfig) bool {
	if f == nil {
		return false
	}
	if len(cfg.EnabledFilters) > 0 || slices.Contains(cfg.DisabledFilters, f.ID) {
		return true
	}
	return f.Source == "global"
}

func isFilterEnabled(id string, cfg RtkConfig) bool {
	if slices.Contains(cfg.DisabledFilters, id) {
		return false
	}
	if len(cfg.EnabledFilters) == 0 {
		return true
	}
	return slices.Contains(cfg.EnabledFilters, id)
}

func hasCodeFenceText(text string) bool {
	return strings.Contains(text, "```") || strings.Contains(text, "~~~")
}
