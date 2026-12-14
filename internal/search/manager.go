package search

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

// Manager tries backends in a fixed order and returns the first usable answer.
// A backend that errors or yields no results is skipped so one flaky vendor can
// never take hosted web search down.
type Manager struct {
	order    []string
	backends map[string]Backend
	timeout  time.Duration
}

// NewManager builds a Manager. An empty order falls back to the sorted backend
// names so behaviour stays deterministic.
func NewManager(order []string, backends map[string]Backend, timeout time.Duration) *Manager {
	cleaned := make([]string, 0, len(order))
	seen := make(map[string]struct{}, len(order))
	for _, name := range order {
		key := strings.ToLower(strings.TrimSpace(name))
		if key == "" {
			continue
		}
		if _, dup := seen[key]; dup {
			continue
		}
		if _, ok := backends[key]; !ok {
			continue
		}
		seen[key] = struct{}{}
		cleaned = append(cleaned, key)
	}
	if len(cleaned) == 0 {
		for name := range backends {
			cleaned = append(cleaned, name)
		}
		sort.Strings(cleaned)
	}
	if timeout <= 0 {
		timeout = 20 * time.Second
	}
	return &Manager{order: cleaned, backends: backends, timeout: timeout}
}

const maxSearchOverallTimeout = 30 * time.Second

// Search runs the ordered backends and returns normalized, filtered results.
// A total deadline bounds sequential failover so slow backends cannot multiply
// request latency unboundedly across all configured vendors.
func (m *Manager) Search(ctx context.Context, req Request) ([]Result, error) {
	query := strings.TrimSpace(req.Query)
	if query == "" {
		return nil, errors.New("search query is required")
	}
	req.Query = query
	req.MaxResults = EffectiveMaxResults(req.MaxResults)

	overallTimeout := m.timeout
	if len(m.order) > 1 {
		overallTimeout = min(m.timeout*2, maxSearchOverallTimeout)
		if m.timeout > maxSearchOverallTimeout {
			overallTimeout = m.timeout
		}
	}
	overallCtx, overallCancel := context.WithTimeout(ctx, overallTimeout)
	defer overallCancel()

	var failures []error
	for _, name := range m.order {
		if err := overallCtx.Err(); err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			failures = append(failures, fmt.Errorf("search deadline exceeded: %w", err))
			break
		}
		backend := m.backends[name]
		if backend == nil {
			continue
		}
		attemptCtx, cancel := context.WithTimeout(overallCtx, m.timeout)
		results, err := backend.Search(attemptCtx, req)
		cancel()
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return nil, ctxErr
			}
			failures = append(failures, fmt.Errorf("%s: %w", name, err))
			if overallCtx.Err() != nil {
				break
			}
			continue
		}
		filtered := filterResults(results, req)
		if len(filtered) == 0 {
			failures = append(failures, fmt.Errorf("%s: no results", name))
			continue
		}
		return filtered, nil
	}

	if len(failures) == 0 {
		return nil, errors.New("no search backend configured")
	}
	return nil, fmt.Errorf("all search backends failed: %w", errors.Join(failures...))
}

// filterResults drops blocked domains, keeps the allowed set when present, and
// caps the answer at MaxResults.
func filterResults(results []Result, req Request) []Result {
	limit := EffectiveMaxResults(req.MaxResults)
	out := make([]Result, 0, min(limit, len(results)))
	for _, item := range results {
		host := resultHost(item.URL)
		if host == "" {
			// Source-less answers (e.g. a grounded LLM summary) survive only when
			// the caller asked for no domain filter, because there is no host to
			// match against.
			if len(req.AllowedDomains) == 0 && len(req.BlockedDomains) == 0 {
				out = append(out, item)
			}
			if len(out) >= limit {
				break
			}
			continue
		}
		if len(req.AllowedDomains) > 0 && !hostMatches(host, req.AllowedDomains) {
			continue
		}
		if len(req.BlockedDomains) > 0 && hostMatches(host, req.BlockedDomains) {
			continue
		}
		out = append(out, item)
		if len(out) >= limit {
			break
		}
	}
	return out
}

func resultHost(rawURL string) string {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSuffix(parsed.Hostname(), "."))
}

func hostMatches(host string, domains []string) bool {
	for _, domain := range domains {
		cleaned := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(domain, ".")))
		if cleaned == "" {
			continue
		}
		if host == cleaned || strings.HasSuffix(host, "."+cleaned) {
			return true
		}
	}
	return false
}
