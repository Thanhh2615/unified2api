package hub

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"unified2api/internal/search"
)

const (
	maxFetchRequestBody        = 16 << 10
	maxWebSearchRequestTimeout = 30 * time.Second
)

// handleWebSearch serves GET /v1/search using the configured backend order.
func (g *gatewayRouter) handleWebSearch(w http.ResponseWriter, r *http.Request) {
	rec, bypass, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	if !g.requireWebToolsScope(w, r, rec, bypass) {
		return
	}
	if g.extras.Search == nil || !g.extras.Search.Enabled() {
		writeGatewayError(w, false, http.StatusServiceUnavailable, "hosted web search is disabled", "service_unavailable_error", "search_disabled")
		return
	}
	manager := g.extras.Search.Manager()
	if manager == nil {
		writeGatewayError(w, false, http.StatusServiceUnavailable, "no search backend is configured", "service_unavailable_error", "search_unavailable")
		return
	}

	params := r.URL.Query()
	query := strings.TrimSpace(params.Get("q"))
	if query == "" {
		writeGatewayError(w, false, http.StatusBadRequest, "q is required", "invalid_request_error", "missing_query")
		return
	}
	g.recordUsage(rec, bypass, webToolsUsageScope)
	request := search.Request{
		Query:          query,
		MaxResults:     parsePositiveInt(params.Get("max_results")),
		AllowedDomains: splitCSVParam(params.Get("allow_domain")),
		BlockedDomains: splitCSVParam(params.Get("block_domain")),
		Freshness:      strings.TrimSpace(params.Get("freshness")),
	}

	searchCtx, cancel := context.WithTimeout(r.Context(), maxWebSearchRequestTimeout)
	defer cancel()
	results, err := manager.Search(searchCtx, request)
	if err != nil {
		if r.Context().Err() != nil {
			writeGatewayError(w, false, 499, "client canceled request", "request_canceled", "client_canceled")
			return
		}
		g.logger.Warn("hosted web search failed", "error", err)
		writeGatewayError(w, false, http.StatusBadGateway, "all search backends failed", "api_error", "search_failed")
		return
	}
	writeGatewayOK(w, map[string]any{"object": "list", "data": results})
}

// handleWebFetch serves POST /v1/fetch through the SSRF-guarded fetcher.
func (g *gatewayRouter) handleWebFetch(w http.ResponseWriter, r *http.Request) {
	rec, bypass, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	if !g.requireWebToolsScope(w, r, rec, bypass) {
		return
	}
	if g.extras.Fetch == nil {
		writeGatewayError(w, false, http.StatusServiceUnavailable, "hosted web fetch is not available", "service_unavailable_error", "fetch_unavailable")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxFetchRequestBody))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeGatewayError(w, false, http.StatusRequestEntityTooLarge, "request body exceeds maximum size", "invalid_request_error", "request_too_large")
			return
		}
		writeGatewayError(w, false, http.StatusBadRequest, "could not read request body", "invalid_request_error", "invalid_body")
		return
	}
	var input struct {
		URL string `json:"url"`
	}
	if err := json.Unmarshal(body, &input); err != nil {
		writeGatewayError(w, false, http.StatusBadRequest, "request body must be JSON", "invalid_request_error", "invalid_json")
		return
	}
	trimmedURL := strings.TrimSpace(input.URL)
	if trimmedURL == "" {
		writeGatewayError(w, false, http.StatusBadRequest, "fetch failed: target url is invalid or not publicly reachable", "invalid_request_error", "fetch_failed")
		return
	}
	g.recordUsage(rec, bypass, webToolsUsageScope)

	page, fetchErr := g.extras.Fetch.Fetch(r.Context(), trimmedURL)
	if fetchErr != nil {
		if r.Context().Err() != nil {
			writeGatewayError(w, false, 499, "client canceled request", "request_canceled", "client_canceled")
			return
		}
		g.logger.Warn("hosted web fetch failed", "component", "webtools", "error", fetchErr)
		status, errType, message := sanitizedWebFetchFailure(fetchErr)
		writeGatewayError(w, false, status, message, errType, "fetch_failed")
		return
	}
	writeGatewayOK(w, page)
}

// webToolsUsageScope books hosted web-tool calls in their own usage bucket.
const webToolsUsageScope ProviderID = "webtools"

// requireWebToolsScope admits only wildcard keys: hosted search and fetch spend
// backend-wide quota and fetch on the Hub's behalf, so a key scoped to one
// provider must never reach them.
func (g *gatewayRouter) requireWebToolsScope(w http.ResponseWriter, r *http.Request, rec APIKeyRecord, bypass bool) bool {
	if bypass || slices.Contains(rec.Scopes, "*") {
		return true
	}
	writeGatewayError(w, isAnthropicPath(r.URL.Path), http.StatusForbidden, "this API key is not allowed to use hosted web tools", "permission_error", "insufficient_scope")
	return false
}

// sanitizedWebFetchFailure maps a fetcher error to a client-safe status and
// message: invalid or SSRF-rejected targets stay 400, while transport and
// upstream failures become 502 without dial, resolver, or vendor detail.
func sanitizedWebFetchFailure(err error) (int, string, string) {
	message := err.Error()
	invalid := message == "url is required" ||
		message == "url host is required" ||
		strings.HasPrefix(message, "invalid url:") ||
		strings.HasPrefix(message, "unsupported url scheme") ||
		strings.HasPrefix(message, "refusing to fetch private or reserved address")
	if invalid {
		return http.StatusBadRequest, "invalid_request_error", "fetch failed: target url is invalid or not publicly reachable"
	}
	if status, ok := webFetchUpstreamStatus(message); ok {
		return http.StatusBadGateway, "bad_gateway", fmt.Sprintf("fetch failed: upstream returned status %d", status)
	}
	return http.StatusBadGateway, "bad_gateway", "fetch failed: target blocked or unreachable"
}

func webFetchUpstreamStatus(message string) (int, bool) {
	const prefix = "upstream status "
	if !strings.HasPrefix(message, prefix) {
		return 0, false
	}
	status, err := strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(message, prefix)))
	if err != nil || status < 100 || status > 599 {
		return 0, false
	}
	return status, true
}

func writeGatewayOK(w http.ResponseWriter, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(payload)
}

// searchRequest builds a normalized search request from tool arguments.
func searchRequest(query string, maxResults int, allowed, blocked []string) search.Request {
	return search.Request{
		Query:          strings.TrimSpace(query),
		MaxResults:     maxResults,
		AllowedDomains: allowed,
		BlockedDomains: blocked,
	}
}

func parsePositiveInt(raw string) int {
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value <= 0 {
		return 0
	}
	return value
}

func splitCSVParam(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
