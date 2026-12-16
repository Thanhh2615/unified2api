package compression

import (
	"context"
	"strings"

	"unified2api/internal/hub/tokencount"
)

// ToolDescEngine compresses only top-level tool description strings in request tool
// definitions using Caveman preservation-safe rules while leaving tool names, schemas,
// parameter definitions, and enums completely untouched.
type ToolDescEngine struct{}

// NewToolDescEngine creates a Tool Description compression engine instance.
func NewToolDescEngine() *ToolDescEngine {
	return &ToolDescEngine{}
}

// ID returns the canonical engine identifier for Tool Desc.
func (e *ToolDescEngine) ID() EngineID {
	return EngineToolDesc
}

// Meta returns static registry metadata for Tool Desc.
func (e *ToolDescEngine) Meta() EngineMeta {
	return EngineMeta{
		ID:            EngineToolDesc,
		Label:         "Tool Description",
		StackPriority: 18,
		Lossy:         true,
		CacheImpact:   CacheImpactLow,
		Description:   "Compresses request tool description strings with Caveman preservation rules without altering names, schemas, or enums.",
	}
}

// Apply compresses tools[i].function.description (OpenAI Chat) or tools[i].description
// (Anthropic / OpenAI Responses) when caching guards allow and output is strictly shorter in tokens.
func (e *ToolDescEngine) Apply(ctx context.Context, p *AdaptedPayload, opts ApplyOptions) (StepStats, error) {
	if ctx != nil && ctx.Err() != nil {
		return StepStats{}, ctx.Err()
	}
	if p == nil || p.Raw == nil {
		return StepStats{}, nil
	}

	tools, _ := p.Raw["tools"].([]any)
	baseTokens := p.EstimateTokens()
	origToolTokens := estimateToolDescriptionTokens(tools)
	stats := StepStats{
		OriginalTokens:   baseTokens + origToolTokens,
		CompressedTokens: baseTokens + origToolTokens,
	}

	if len(tools) == 0 {
		return stats, nil
	}
	if opts.PreserveSystemPrompt && HasEffectiveCache(p, opts.ProviderID) {
		return stats, nil
	}

	cfg := resolveToolDescCavemanConfig(opts)
	var (
		allRules        []string
		allWarnings     []string
		allErrors       []string
		compressedCount int
	)

	for _, rawTool := range tools {
		if ctx != nil && ctx.Err() != nil {
			return stats, ctx.Err()
		}
		toolMap, ok := rawTool.(map[string]any)
		if !ok || hasCacheControl(toolMap) {
			continue
		}

		targetMap := toolMap
		if fnMap, ok := toolMap["function"].(map[string]any); ok {
			if hasCacheControl(fnMap) {
				continue
			}
			targetMap = fnMap
		}

		desc, ok := targetMap["description"].(string)
		if !ok || strings.TrimSpace(desc) == "" || containsOpaqueSentinel(desc) {
			continue
		}

		origTok := tokencount.Estimate(desc)
		res := CompressText(desc, "system", cfg)
		stats.PreservedBlockCount += res.PreservedBlockCount
		if len(res.ValidationWarnings) > 0 {
			allWarnings = append(allWarnings, res.ValidationWarnings...)
		}
		if len(res.ValidationErrors) > 0 {
			allErrors = append(allErrors, res.ValidationErrors...)
		}
		if res.FallbackApplied {
			stats.FallbackApplied = true
			continue
		}
		if res.Text == desc {
			continue
		}
		if tokencount.Estimate(res.Text) >= origTok {
			continue
		}

		targetMap["description"] = res.Text
		compressedCount++
		allRules = append(allRules, res.RulesApplied...)
	}

	compToolTokens := estimateToolDescriptionTokens(tools)
	stats.CompressedTokens = baseTokens + compToolTokens
	stats.RulesApplied = uniqueStrings(allRules)
	stats.ValidationWarnings = uniqueStrings(allWarnings)
	stats.ValidationErrors = uniqueStrings(allErrors)
	if compressedCount > 0 {
		stats.TechniquesUsed = []string{"tool-desc"}
	}
	return stats, nil
}

func resolveToolDescCavemanConfig(opts ApplyOptions) CavemanConfig {
	cfg := opts.Config.Caveman
	cfg.Enabled = true
	cfg.MinMessageLength = 0
	cfg.CompressRoles = []string{"system"}

	if opts.Intensity != "" {
		cand := CavemanIntensity(strings.ToLower(strings.TrimSpace(opts.Intensity)))
		if _, ok := cavemanIntensityRank[cand]; ok {
			cfg.Intensity = cand
		}
	}
	// Default tool descriptions to "full" intensity unless explicitly set to "ultra" or overridden via opts.Intensity.
	if opts.Intensity == "" && cfg.Intensity != CavemanIntensityUltra {
		cfg.Intensity = CavemanIntensityFull
	}
	if _, ok := cavemanIntensityRank[cfg.Intensity]; !ok {
		cfg.Intensity = CavemanIntensityFull
	}
	if len(cfg.EnabledLanguagePacks) == 0 {
		cfg.EnabledLanguagePacks = []string{"en", "vi"}
	}
	if cfg.Language == "" {
		cfg.Language = "en"
	}
	return cfg
}

func estimateToolDescriptionTokens(tools []any) int {
	total := 0
	for _, rawTool := range tools {
		toolMap, ok := rawTool.(map[string]any)
		if !ok {
			continue
		}
		target := toolMap
		if fnMap, ok := toolMap["function"].(map[string]any); ok {
			target = fnMap
		}
		if desc, ok := target["description"].(string); ok && desc != "" {
			total += tokencount.Estimate(desc)
		}
	}
	return total
}
