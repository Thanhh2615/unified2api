package engine

import "context"

// WebSearchText runs one grounded web search and returns the answer text plus a
// trailing "Sources:" list. It is a thin, context-aware export of mcpWebSearch
// so the Hub's hosted web tools can reuse the in-house search backend without
// touching any upstream-synced file.
func WebSearchText(ctx context.Context, query string) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	type outcome struct {
		text string
		err  error
	}
	done := make(chan outcome, 1)
	go func() {
		text, err := mcpWebSearch(ctx, query)
		done <- outcome{text: text, err: err}
	}()
	select {
	case <-ctx.Done():
		return "", ctx.Err()
	case result := <-done:
		return result.text, result.err
	}
}
