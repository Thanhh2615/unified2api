package gemini

import (
	"context"
	"errors"
	"regexp"
	"strings"

	"unified2api/internal/providers/gemini/engine"
	"unified2api/internal/search"
)

const (
	sourcesMarker    = "\n\n---\nSources:"
	maxAnswerSnippet = 1500
)

var sourceLinePattern = regexp.MustCompile(`^\d+\.\s*(.*?)\s+—\s+(\S+)\s*$`)

// Search implements search.Backend on top of the embedded Gemini engine's
// grounded web search. The answer text is attached to the first hit so callers
// keep the model's summary instead of links alone.
func (p *Provider) Search(ctx context.Context, req search.Request) ([]search.Result, error) {
	// A disabled provider must not boot the engine or call Google: returning an
	// error here lets search.Manager fail over to a hosted backend.
	if !p.Enabled() {
		return nil, errors.New("gemini provider is disabled")
	}
	text, err := engine.WebSearchText(ctx, req.Query)
	if err != nil {
		return nil, err
	}
	return ParseSearchText(text, req.MaxResults), nil
}

// ParseSearchText splits "answer + Sources: list" into normalized results.
// A source-less answer yields one URL-less result so callers still see it.
func ParseSearchText(text string, maxResults int) []search.Result {
	answer := strings.TrimSpace(text)
	sourceBlock := ""
	if idx := strings.Index(text, sourcesMarker); idx >= 0 {
		answer = strings.TrimSpace(text[:idx])
		sourceBlock = text[idx+len(sourcesMarker):]
	}

	results := make([]search.Result, 0, 8)
	if sourceBlock != "" {
		for _, line := range strings.Split(sourceBlock, "\n") {
			match := sourceLinePattern.FindStringSubmatch(strings.TrimSpace(line))
			if match == nil {
				continue
			}
			results = append(results, search.Result{Title: match[1], URL: match[2]})
		}
	}

	if answer != "" {
		if len(results) == 0 {
			results = append(results, search.Result{Title: "Gemini answer", Snippet: truncateAnswer(answer)})
		} else {
			results[0].Snippet = truncateAnswer(answer)
		}
	}
	if maxResults > 0 && len(results) > maxResults {
		results = results[:maxResults]
	}
	return results
}

func truncateAnswer(answer string) string {
	runes := []rune(answer)
	if len(runes) <= maxAnswerSnippet {
		return answer
	}
	return string(runes[:maxAnswerSnippet]) + "..."
}
