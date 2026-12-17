package engine

import "strings"

// Client thinking-effort parameters (#131): reasoning_effort (Chat Completions),
// reasoning.effort (Responses), and generationConfig.thinkingConfig.{thinkingLevel,thinkingBudget}
// (Google Gemini native). Switches only between a model's plain and -thinking variants;
// medium and unrecognized values preserve the requested model name.

type thinkingChoice int

const (
	thinkingAsModel thinkingChoice = iota
	thinkingOff
	thinkingHigh
)

func effortThinking(effort string) thinkingChoice {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "none", "minimal", "low":
		return thinkingOff
	case "high", "xhigh":
		return thinkingHigh
	}
	return thinkingAsModel
}

func geminiThinking(level string, budget *int) thinkingChoice {
	if strings.TrimSpace(level) != "" {
		return effortThinking(level)
	}
	switch {
	case budget == nil || *budget < 0:
		return thinkingAsModel
	case *budget == 0:
		return thinkingOff
	}
	return thinkingHigh
}

// withThinking switches name/mc to the sibling plain or -thinking ModelConfig.
// If the target variant does not exist or cannot be served (e.g. login required
// with an empty cookie pool), the original mc is returned unchanged.
func withThinking(name string, mc ModelConfig, choice thinkingChoice) ModelConfig {
	if choice == thinkingAsModel {
		return mc
	}
	base := name
	for _, suffix := range []string{"-thinking-medium", "-thinking"} {
		if strings.HasSuffix(name, suffix) {
			base = strings.TrimSuffix(name, suffix)
			break
		}
	}
	target := base
	if choice == thinkingHigh {
		target = base + "-thinking"
	}
	if target == name {
		return mc
	}
	_, tmc, err := resolveModel(target)
	if err != nil {
		return mc
	}
	logf("[thinking] Switched model %s -> %s by client thinking parameter", name, target)
	return tmc
}
