// Package search provides a provider-agnostic web search facade with ordered
// backend failover, domain filtering, and bounded result counts.
package search

import "context"

const (
	defaultMaxResults = 5
	hardMaxResults    = 10
)

// Request is one normalized web search query.
type Request struct {
	Query          string
	MaxResults     int
	AllowedDomains []string
	BlockedDomains []string
	Freshness      string
}

// Result is one normalized search hit.
type Result struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	Snippet     string `json:"snippet,omitempty"`
	PublishedAt string `json:"published_at,omitempty"`
}

// Backend is implemented by every concrete search provider.
type Backend interface {
	Name() string
	Search(ctx context.Context, req Request) ([]Result, error)
}

// EffectiveMaxResults clamps a caller-supplied limit to [defaultMaxResults,
// hardMaxResults].
func EffectiveMaxResults(requested int) int {
	if requested <= 0 {
		return defaultMaxResults
	}
	if requested > hardMaxResults {
		return hardMaxResults
	}
	return requested
}
