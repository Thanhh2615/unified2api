package app

import (
	"math"
	"strings"
)

const (
	minimalThinkingBudget = 2048
	mediumThinkingBudget  = 8192
	defaultThinkingEffort = "high"
)

var effortRanks = map[string]int{
	"off":      0,
	"none":     0,
	"no_think": 0,
	"minimal":  1,
	"low":      2,
	"medium":   3,
	"high":     4,
	"max":      5,
	"xhigh":    5,
}

var upstreamEffortByLevel = map[string]string{
	"off":      "low",
	"none":     "low",
	"no_think": "low",
	"minimal":  "low",
	"low":      "low",
	"medium":   "medium",
	"high":     "high",
	"max":      "max",
	"xhigh":    "high",
}

// Known thinking-effort virtual model suffixes.
var thinkingSuffixes = []string{"-xhigh", "-max", "-high", "-medium", "-low"}

// SplitModelEffortSuffix extracts a virtual thinking-effort suffix such as
// "claude-sonnet-4-6-high" -> ("claude-sonnet-4-6", "high").
func SplitModelEffortSuffix(modelID string, knownBaseIDs map[string]bool) (baseModel, effort string) {
	trimmed := strings.TrimSpace(modelID)
	if trimmed == "" {
		return "", ""
	}
	if knownBaseIDs != nil && knownBaseIDs[trimmed] {
		return trimmed, ""
	}
	lower := strings.ToLower(trimmed)
	for _, suffix := range thinkingSuffixes {
		if strings.HasSuffix(lower, suffix) && len(trimmed) > len(suffix) {
			candidate := trimmed[:len(trimmed)-len(suffix)]
			if knownBaseIDs == nil || knownBaseIDs[candidate] {
				return candidate, strings.TrimPrefix(suffix, "-")
			}
		}
	}
	return trimmed, ""
}

// AnthropicThinkingToEffort maps Anthropic thinking: { type, budget_tokens } onto the ladder.
func AnthropicThinkingToEffort(thinking map[string]any) string {
	if thinking == nil {
		return ""
	}
	kind := strings.ToLower(strings.TrimSpace(stringVal(thinking["type"])))
	switch kind {
	case "disabled", "none", "off":
		return "off"
	case "enabled", "adaptive":
		budget, ok := floatVal(thinking["budget_tokens"])
		if !ok || math.IsNaN(budget) || math.IsInf(budget, 0) {
			return defaultThinkingEffort
		}
		if budget <= minimalThinkingBudget {
			return "minimal"
		}
		if budget <= mediumThinkingBudget {
			return "medium"
		}
		return defaultThinkingEffort
	default:
		return ""
	}
}

// PickSupportedEffort snaps a requested effort onto the nearest effort advertised by a model.
// On a tie, the deeper rung wins so thinking is never silently under-delivered.
func PickSupportedEffort(requested string, supported []string) string {
	norm := strings.ToLower(strings.TrimSpace(requested))
	if norm == "" || len(supported) == 0 {
		return ""
	}
	byLevel := make(map[string]string, len(supported))
	for _, s := range supported {
		lvl := strings.ToLower(strings.TrimSpace(s))
		if lvl != "" {
			if _, exists := byLevel[lvl]; !exists {
				byLevel[lvl] = s
			}
		}
	}
	if exact, ok := byLevel[norm]; ok {
		return exact
	}
	reqRank, ok := effortRanks[norm]
	if !ok {
		return ""
	}
	best := ""
	bestDist := math.MaxInt
	bestRank := -1
	for lvl, raw := range byLevel {
		rank, hasRank := effortRanks[lvl]
		if !hasRank {
			continue
		}
		dist := reqRank - rank
		if dist < 0 {
			dist = -dist
		}
		if dist < bestDist || (dist == bestDist && rank > bestRank) {
			best = raw
			bestDist = dist
			bestRank = rank
		}
	}
	return best
}

// ResolveChatThinking resolves the final reasoning_effort to send upstream for a chat body.
// It returns (effort, dropThinkingFields).
func ResolveChatThinking(modelInfo *ModelInfo, suffixEffort string, body map[string]any) (string, bool) {
	if modelInfo != nil && !modelInfo.SupportsReasoning {
		return "", true
	}
	requested := strings.ToLower(strings.TrimSpace(stringVal(body["reasoning_effort"])))
	if requested == "" {
		requested = strings.ToLower(strings.TrimSpace(suffixEffort))
	}
	if requested == "" {
		if thinking, ok := body["thinking"].(map[string]any); ok {
			requested = AnthropicThinkingToEffort(thinking)
		}
	}
	if requested == "" {
		if reasoning, ok := body["reasoning"].(map[string]any); ok {
			requested = strings.ToLower(strings.TrimSpace(stringVal(reasoning["effort"])))
		}
	}
	if requested == "" {
		return "", false
	}
	if requested == "off" || requested == "none" || requested == "no_think" {
		return "", true
	}
	if modelInfo != nil && len(modelInfo.SupportedEfforts) > 0 {
		if picked := PickSupportedEffort(requested, modelInfo.SupportedEfforts); picked != "" {
			return picked, true
		}
	}
	if mapped, ok := upstreamEffortByLevel[requested]; ok {
		return mapped, true
	}
	return requested, true
}

func stringVal(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func floatVal(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case float32:
		return float64(n), true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	default:
		return 0, false
	}
}
