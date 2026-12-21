package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"path"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"unified2api/internal/webtools"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"unified2api/internal/buildinfo"
	"unified2api/internal/compression"
)

const (
	defaultGatewayMaxBodyBytes  = 64 << 20
	maxFailoverErrorReplayBytes = 64 << 10
	internalCallerHeader        = "X-Unified2API-Caller-ID"
	CompressionHeaderName       = "X-Unified2API-Compression"
	SessionHeaderName           = "X-Unified2API-Session-Id"
)

type playgroundBypassKey struct{}
type gatewayAPIKeyCtxKey struct{}
type playgroundAccountPinKey struct{}

// withInternalPlaygroundBypass authorizes in-process Playground calls originating from Hub Admin.
func withInternalPlaygroundBypass(ctx context.Context) context.Context {
	return context.WithValue(ctx, playgroundBypassKey{}, true)
}

func isInternalPlaygroundBypass(ctx context.Context) bool {
	v, _ := ctx.Value(playgroundBypassKey{}).(bool)
	return v
}

// GatewayAccountPinFromContext returns a pin supplied by the authenticated admin playground.
func GatewayAccountPinFromContext(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	pin, _ := ctx.Value(playgroundAccountPinKey{}).(string)
	return pin
}

// WithGatewayAPIKey attaches the Hub-authenticated APIKeyRecord to ctx.
func WithGatewayAPIKey(ctx context.Context, rec APIKeyRecord) context.Context {
	cloned := rec
	cloned.Scopes = slices.Clone(rec.Scopes)
	cloned.ProviderScopes = cloneProviderKeyScopes(rec.ProviderScopes)
	cloned.Compression = compression.CloneKeyOverride(rec.Compression)
	return context.WithValue(ctx, gatewayAPIKeyCtxKey{}, cloned)
}

// GatewayAPIKeyFromContext returns the Hub-authenticated APIKeyRecord attached by GatewayRouter.
func GatewayAPIKeyFromContext(ctx context.Context) (APIKeyRecord, bool) {
	if ctx == nil {
		return APIKeyRecord{}, false
	}
	rec, ok := ctx.Value(gatewayAPIKeyCtxKey{}).(APIKeyRecord)
	if !ok {
		return APIKeyRecord{}, false
	}
	rec.Scopes = slices.Clone(rec.Scopes)
	rec.ProviderScopes = cloneProviderKeyScopes(rec.ProviderScopes)
	rec.Compression = compression.CloneKeyOverride(rec.Compression)
	return rec, true
}

// GatewayCallerIDFromRequest returns the Hub-authenticated API key ID attached by GatewayRouter.
func GatewayCallerIDFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	return strings.TrimSpace(r.Header.Get(internalCallerHeader))
}

type extraRouteProvider struct {
	provider Provider
	mux      *http.ServeMux
}

type gatewayRouter struct {
	store       *ConfigStore
	registry    *Registry
	keys        *KeyStore
	logger      *slog.Logger
	extraRoutes []extraRouteProvider
	extras      GatewayExtras
}

// GatewayExtras carries optional Hub-owned services into the gateway router.
// Zero values keep every hosted route disabled, so existing callers keep their
// exact previous behaviour.
type GatewayExtras struct {
	Search      *SearchService
	Fetch       *webtools.Fetcher
	Compression *compression.Service
}

// NewGatewayRouter creates a provider-agnostic N-provider HTTP gateway router.
func NewGatewayRouter(store *ConfigStore, registry *Registry, keys *KeyStore, logger *slog.Logger) http.Handler {
	return NewGatewayRouterWithExtras(store, registry, keys, logger, GatewayExtras{})
}

// NewGatewayRouterWithExtras is NewGatewayRouter plus hosted web tools wiring.
func NewGatewayRouterWithExtras(store *ConfigStore, registry *Registry, keys *KeyStore, logger *slog.Logger, extras GatewayExtras) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	var routes []extraRouteProvider
	if registry != nil {
		for _, p := range registry.All() {
			if ep, ok := p.(ExtraGatewayRoutes); ok {
				pmux := http.NewServeMux()
				ep.RegisterGatewayRoutes(pmux)
				routes = append(routes, extraRouteProvider{provider: p, mux: pmux})
			}
		}
	}
	return &gatewayRouter{
		store:       store,
		registry:    registry,
		keys:        keys,
		logger:      logger,
		extraRoutes: routes,
		extras:      extras,
	}
}

func (g *gatewayRouter) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// Strip any caller-supplied internal header before routing decisions.
	r.Header.Del(internalCallerHeader)

	if r.URL.Path == "/healthz" && r.Method == http.MethodGet {
		g.handleHealthz(w, r)
		return
	}
	if r.URL.Path == "/v1/models" && r.Method == http.MethodGet {
		g.handleModels(w, r)
		return
	}
	if r.URL.Path == "/v1/messages/count_tokens" && r.Method == http.MethodPost {
		g.handleCountTokens(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/v1/dashboard/billing/subscription" {
		g.handleBillingSubscription(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/v1/dashboard/billing/usage" {
		g.handleBillingUsage(w, r)
		return
	}
	if r.Method == http.MethodGet && r.URL.Path == "/v1/search" {
		g.handleWebSearch(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/v1/fetch" {
		g.handleWebFetch(w, r)
		return
	}
	if r.Method == http.MethodPost && r.URL.Path == "/v1/mcp" {
		g.handleMCP(w, r)
		return
	}

	w = newSSENoBufferWriter(w)

	if explicitID, subPath, ok := splitExplicitProviderPath(r.URL.Path); ok {
		g.handleExplicitProvider(w, r, explicitID, subPath)
		return
	}

	if r.Method == http.MethodPost {
		if task, ok := standardTaskPath(r.URL.Path); ok {
			g.handleStandardTask(w, r, task)
			return
		}
		if isStandardGatewayPath(r.URL.Path) {
			g.handleStandardInference(w, r)
			return
		}
	}

	for _, extra := range g.extraRoutes {
		if h, pattern := extra.mux.Handler(r); pattern != "" {
			g.handleExtraRoute(w, r, extra.provider, h)
			return
		}
	}

	writeGatewayError(w, isAnthropicPath(r.URL.Path), http.StatusNotFound, "gateway endpoint not found", "not_found_error", "not_found")
}

func (g *gatewayRouter) authenticate(w http.ResponseWriter, r *http.Request) (APIKeyRecord, bool, bool) {
	if isInternalPlaygroundBypass(r.Context()) {
		return APIKeyRecord{ID: "playground", Scopes: []string{"*"}, Enabled: true}, true, true
	}
	if g.keys == nil {
		writeGatewayError(w, isAnthropicPath(r.URL.Path), http.StatusUnauthorized, "invalid API key", "authentication_error", "invalid_api_key")
		return APIKeyRecord{}, false, false
	}
	rec, ok := g.keys.AuthenticateRequest(r)
	if !ok {
		writeGatewayError(w, isAnthropicPath(r.URL.Path), http.StatusUnauthorized, "invalid API key", "authentication_error", "invalid_api_key")
		return APIKeyRecord{}, false, false
	}
	return rec, false, true
}

func (g *gatewayRouter) keyHasScope(rec APIKeyRecord, bypass bool, id ProviderID) bool {
	if bypass || g.keys == nil {
		return slices.Contains(rec.Scopes, "*") || slices.Contains(rec.Scopes, string(id))
	}
	return g.keys.HasScope(rec, id)
}

func (g *gatewayRouter) recordUsage(rec APIKeyRecord, bypass bool, id ProviderID) {
	if bypass || g.keys == nil || rec.ID == "" {
		return
	}
	g.keys.RecordUsage(rec.ID, id)
}

func (g *gatewayRouter) handleHealthz(w http.ResponseWriter, r *http.Request) {
	// Public endpoint: reachable from any tunnel or reverse proxy, so it reports
	// liveness only. Internal listener and provider detail stays in the
	// authenticated Admin WebUI (/api/hub/overview).
	overall := "ok"
	if g.registry != nil {
		for _, p := range g.registry.All() {
			st := p.Status(r.Context())
			if st.Enabled && st.Status != "ok" {
				overall = "degraded"
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":  overall,
		"version": buildinfo.Version,
	})
}

func (g *gatewayRouter) handleModels(w http.ResponseWriter, r *http.Request) {
	rec, bypass, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	routing := g.routingConfig()
	ctx := WithGatewayAPIKey(r.Context(), rec)
	ordered := g.orderedEnabledProviders(rec, bypass, routing, "")
	exposePrefixed := routing.ExposePrefixedModels

	seen := make(map[string]struct{})
	data := make([]map[string]any, 0)

	for _, p := range ordered {
		models, err := p.Models(ctx)
		if err != nil {
			continue
		}
		for _, model := range models {
			if model.ID == "" {
				continue
			}
			if _, dup := seen[model.ID]; !dup {
				seen[model.ID] = struct{}{}
				data = append(data, encodeGatewayModelEntry(model.ID, model))
			}
			if exposePrefixed {
				prefixedID := string(p.ID()) + "/" + model.ID
				if _, dup := seen[prefixedID]; !dup {
					seen[prefixedID] = struct{}{}
					data = append(data, encodeGatewayModelEntry(prefixedID, model))
				}
			}
		}
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
}

func gatewayPositiveInt(v any) int {
	switch n := v.(type) {
	case int:
		if n > 0 {
			return n
		}
	case int64:
		if n > 0 {
			return int(n)
		}
	case float64:
		if !math.IsNaN(n) && !math.IsInf(n, 0) && n >= 1 && n <= float64(math.MaxInt) {
			return int(n)
		}
	case json.Number:
		if parsed, err := n.Int64(); err == nil && parsed > 0 {
			return int(parsed)
		}
	}
	return 0
}

func encodeGatewayModelEntry(id string, m ProviderModel) map[string]any {
	ownedBy := m.OwnedBy
	if ownedBy == "" {
		ownedBy = string(m.Provider)
	}
	entry := map[string]any{
		"id":       id,
		"object":   "model",
		"owned_by": ownedBy,
		"provider": string(m.Provider),
	}
	if m.Name != "" {
		entry["name"] = m.Name
	}
	for k, v := range m.Raw {
		if _, exists := entry[k]; !exists {
			entry[k] = v
		}
	}
	cw := gatewayPositiveInt(entry["context_window"])
	if cw == 0 {
		cw = gatewayPositiveInt(entry["context_length"])
	}
	if cw > 0 {
		for _, key := range []string{"max_output_tokens", "max_output", "max_completion_tokens"} {
			if mo := gatewayPositiveInt(entry[key]); mo >= cw {
				delete(entry, key)
			}
		}
	}
	return entry
}

func (g *gatewayRouter) handleExplicitProvider(w http.ResponseWriter, r *http.Request, id ProviderID, subPath string) {
	rec, bypass, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	isAnth := isAnthropicPath(subPath)
	if g.registry == nil {
		writeGatewayError(w, isAnth, http.StatusNotFound, "provider not found", "not_found_error", "provider_not_found")
		return
	}
	p, exists := g.registry.Get(id)
	if !exists {
		writeGatewayError(w, isAnth, http.StatusNotFound, "provider not found", "not_found_error", "provider_not_found")
		return
	}
	if !g.keyHasScope(rec, bypass, p.ID()) {
		writeGatewayError(w, isAnth, http.StatusForbidden, "API key does not grant access to provider "+string(p.ID()), "permission_error", "insufficient_scope")
		return
	}
	if !p.Enabled() {
		writeGatewayError(w, isAnth, http.StatusServiceUnavailable, "provider "+string(p.ID())+" is disabled", "service_unavailable_error", "provider_disabled")
		return
	}
	isCompPath := r.Method == http.MethodPost && isStandardGatewayPath(subPath)
	shouldCompress := isCompPath && g.shouldCompressRequest(r, rec, bypass)
	readLimit := p.MaxBodyBytes()
	if shouldCompress && readLimit > 0 {
		if capBytes := preCompressionReadCap(readLimit); capBytes > readLimit {
			readLimit = capBytes
		}
	}
	body, ok := g.readLimitedBody(w, r, readLimit, isAnth)
	if !ok {
		return
	}
	var compHeader string
	if shouldCompress {
		body, compHeader = g.maybeCompressForTarget(r, subPath, p.ID(), rec, bypass, body)
		if p.MaxBodyBytes() > 0 && int64(len(body)) > p.MaxBodyBytes() {
			writeGatewayError(w, isAnth, http.StatusRequestEntityTooLarge, "request body exceeds provider limit", "invalid_request_error", "request_too_large")
			return
		}
	} else if isCompPath && g.compressionEnabled() {
		_, compHeader = g.maybeCompressForTarget(r, subPath, p.ID(), rec, bypass, body)
	}
	forwarded := cloneGatewayRequest(r, subPath, body, rec)
	g.recordUsage(rec, bypass, p.ID())
	w.Header().Set("X-Unified2API-Provider", string(p.ID()))
	if compHeader != "" {
		w.Header().Set(CompressionHeaderName, compHeader)
	}
	p.GatewayHandler().ServeHTTP(w, forwarded)
}

func (g *gatewayRouter) handleExtraRoute(w http.ResponseWriter, r *http.Request, p Provider, h http.Handler) {
	rec, bypass, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	if !g.keyHasScope(rec, bypass, p.ID()) {
		writeGatewayError(w, false, http.StatusForbidden, "API key does not grant access to provider "+string(p.ID()), "permission_error", "insufficient_scope")
		return
	}
	if !p.Enabled() {
		writeGatewayError(w, false, http.StatusServiceUnavailable, "provider "+string(p.ID())+" is disabled", "service_unavailable_error", "provider_disabled")
		return
	}
	body, ok := g.readLimitedBody(w, r, p.MaxBodyBytes(), false)
	if !ok {
		return
	}
	forwarded := cloneGatewayRequest(r, r.URL.Path, body, rec)
	g.recordUsage(rec, bypass, p.ID())
	w.Header().Set("X-Unified2API-Provider", string(p.ID()))
	h.ServeHTTP(w, forwarded)
}

func (g *gatewayRouter) handleStandardInference(w http.ResponseWriter, r *http.Request) {
	rec, bypass, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	isAnth := isAnthropicPath(r.URL.Path)

	enabledScoped := g.enabledScopedProviders(rec, bypass)
	if len(enabledScoped) == 0 {
		if g.hasAnyEnabledProvider() {
			writeGatewayError(w, isAnth, http.StatusForbidden, "API key scope excludes all enabled providers", "permission_error", "insufficient_scope")
			return
		}
		writeGatewayError(w, isAnth, http.StatusServiceUnavailable, "no enabled providers available", "service_unavailable_error", "no_enabled_providers")
		return
	}

	shouldCompress := g.shouldCompressRequest(r, rec, bypass)
	maxProviderCap := int64(0)
	hasUnlimited := false
	for _, p := range enabledScoped {
		limit := p.MaxBodyBytes()
		if limit <= 0 {
			hasUnlimited = true
		} else if limit > maxProviderCap {
			maxProviderCap = limit
		}
	}
	readCap := maxProviderCap
	if hasUnlimited && defaultGatewayMaxBodyBytes > readCap {
		readCap = defaultGatewayMaxBodyBytes
	} else if shouldCompress && maxProviderCap > 0 {
		if capBytes := preCompressionReadCap(maxProviderCap); capBytes > readCap {
			readCap = capBytes
		}
	}
	body, ok := g.readLimitedBody(w, r, readCap, isAnth)
	if !ok {
		return
	}

	model := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	ctx := WithGatewayAPIKey(r.Context(), rec)
	if prefixID, strippedModel, hasPrefix := g.matchInlineProviderPrefix(model); hasPrefix && !g.shouldSkipInlinePrefixStrip(ctx, rec, bypass, enabledScoped, prefixID, model, strippedModel) {
		g.handleInlinePrefixedProvider(w, r, rec, bypass, prefixID, strippedModel, body, isAnth)
		return
	}

	routing := g.routingConfig()
	candidates := g.selectAutoCandidates(ctx, rec, bypass, routing, model, enabledScoped)
	if len(candidates) == 0 {
		writeGatewayError(w, isAnth, http.StatusServiceUnavailable, "no eligible provider for request", "service_unavailable_error", "no_provider")
		return
	}

	if !routing.CrossFailover || len(candidates) == 1 {
		target := candidates[0]
		targetBody := body
		var compHeader string
		if shouldCompress {
			targetBody, compHeader = g.maybeCompressForTarget(r, r.URL.Path, target.ID(), rec, bypass, body)
			if target.MaxBodyBytes() > 0 && int64(len(targetBody)) > target.MaxBodyBytes() {
				writeGatewayError(w, isAnth, http.StatusRequestEntityTooLarge, "request body exceeds provider limit", "invalid_request_error", "request_too_large")
				return
			}
		} else {
			if target.MaxBodyBytes() > 0 && int64(len(targetBody)) > target.MaxBodyBytes() {
				writeGatewayError(w, isAnth, http.StatusRequestEntityTooLarge, "request body exceeds provider limit", "invalid_request_error", "request_too_large")
				return
			}
			if g.compressionEnabled() {
				_, compHeader = g.maybeCompressForTarget(r, r.URL.Path, target.ID(), rec, bypass, body)
			}
		}
		forwarded := cloneGatewayRequest(r, r.URL.Path, targetBody, rec)
		g.recordUsage(rec, bypass, target.ID())
		w.Header().Set("X-Unified2API-Provider", string(target.ID()))
		if compHeader != "" {
			w.Header().Set(CompressionHeaderName, compHeader)
		}
		target.GatewayHandler().ServeHTTP(w, forwarded)
		return
	}

	g.forwardWithCrossFailover(w, r, rec, bypass, candidates, body, isAnth)
}

// handleStandardTask routes non-chat inference paths (embeddings, rerank) to the
// first provider that claims the requested task for the model.
func (g *gatewayRouter) handleStandardTask(w http.ResponseWriter, r *http.Request, task string) {
	rec, bypass, ok := g.authenticate(w, r)
	if !ok {
		return
	}

	enabledScoped := g.enabledScopedProviders(rec, bypass)
	if len(enabledScoped) == 0 {
		if g.hasAnyEnabledProvider() {
			writeGatewayError(w, false, http.StatusForbidden, "API key scope excludes all enabled providers", "permission_error", "insufficient_scope")
			return
		}
		writeGatewayError(w, false, http.StatusServiceUnavailable, "no enabled providers available", "service_unavailable_error", "no_enabled_providers")
		return
	}

	readCap := int64(0)
	hasUnlimited := false
	for _, p := range enabledScoped {
		limit := p.MaxBodyBytes()
		if limit <= 0 {
			hasUnlimited = true
		} else if limit > readCap {
			readCap = limit
		}
	}
	if hasUnlimited && defaultGatewayMaxBodyBytes > readCap {
		readCap = defaultGatewayMaxBodyBytes
	}
	body, ok := g.readLimitedBody(w, r, readCap, false)
	if !ok {
		return
	}

	model := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	ctx := WithGatewayAPIKey(r.Context(), rec)
	if prefixID, strippedModel, hasPrefix := g.matchInlineProviderPrefix(model); hasPrefix && !g.shouldSkipInlinePrefixStrip(ctx, rec, bypass, enabledScoped, prefixID, model, strippedModel) {
		g.handleInlinePrefixedProvider(w, r, rec, bypass, prefixID, strippedModel, body, false)
		return
	}

	routing := g.routingConfig()
	ordered := g.orderedEnabledProviders(rec, bypass, routing, model)
	targets := selectTaskCandidates(ctx, ordered, model, task)
	if len(targets) == 0 {
		writeGatewayError(w, false, http.StatusServiceUnavailable, "no eligible provider for request", "service_unavailable_error", "no_provider")
		return
	}

	if !routing.CrossFailover || len(targets) == 1 {
		target := targets[0]
		if target.MaxBodyBytes() > 0 && int64(len(body)) > target.MaxBodyBytes() {
			writeGatewayError(w, false, http.StatusRequestEntityTooLarge, "request body exceeds provider limit", "invalid_request_error", "request_too_large")
			return
		}
		forwarded := cloneGatewayRequest(r, r.URL.Path, body, rec)
		g.recordUsage(rec, bypass, target.ID())
		w.Header().Set("X-Unified2API-Provider", string(target.ID()))
		target.GatewayHandler().ServeHTTP(w, forwarded)
		return
	}

	g.forwardWithCrossFailover(w, r, rec, bypass, targets, body, false)
}

// selectTaskCandidates keeps providers that can serve task for model. Unlike
// chat routing it never falls back to the whole list: an unclaimed task/model
// pair must surface as no_provider instead of hitting an arbitrary upstream.
func selectTaskCandidates(ctx context.Context, providers []Provider, model, task string) []Provider {
	if model == "" {
		return nil
	}
	out := make([]Provider, 0, len(providers))
	for _, p := range providers {
		if tp, ok := p.(TaskAwareProvider); ok {
			if tp.HandlesTask(ctx, model, task) {
				out = append(out, p)
			}
			continue
		}
		if p.HandlesModel(ctx, model) {
			out = append(out, p)
		}
	}
	return out
}

func (g *gatewayRouter) handleInlinePrefixedProvider(w http.ResponseWriter, r *http.Request, rec APIKeyRecord, bypass bool, id ProviderID, strippedModel string, body []byte, isAnth bool) {
	if g.registry == nil {
		writeGatewayError(w, isAnth, http.StatusNotFound, "provider not found", "not_found_error", "provider_not_found")
		return
	}
	p, exists := g.registry.Get(id)
	if !exists {
		writeGatewayError(w, isAnth, http.StatusNotFound, "provider not found", "not_found_error", "provider_not_found")
		return
	}
	if !g.keyHasScope(rec, bypass, p.ID()) {
		writeGatewayError(w, isAnth, http.StatusForbidden, "API key does not grant access to provider "+string(p.ID()), "permission_error", "insufficient_scope")
		return
	}
	if !p.Enabled() {
		writeGatewayError(w, isAnth, http.StatusServiceUnavailable, "provider "+string(p.ID())+" is disabled", "service_unavailable_error", "provider_disabled")
		return
	}
	rewritten, err := sjson.SetBytes(body, "model", strippedModel)
	if err != nil {
		writeGatewayError(w, isAnth, http.StatusBadRequest, "invalid JSON request body", "invalid_request_error", "invalid_json")
		return
	}
	var compHeader string
	if r.Method == http.MethodPost && isStandardGatewayPath(r.URL.Path) {
		rewritten, compHeader = g.maybeCompressForTarget(r, r.URL.Path, p.ID(), rec, bypass, rewritten)
	}
	if p.MaxBodyBytes() > 0 && int64(len(rewritten)) > p.MaxBodyBytes() {
		writeGatewayError(w, isAnth, http.StatusRequestEntityTooLarge, "request body exceeds provider limit", "invalid_request_error", "request_too_large")
		return
	}
	forwarded := cloneGatewayRequest(r, r.URL.Path, rewritten, rec)
	g.recordUsage(rec, bypass, p.ID())
	w.Header().Set("X-Unified2API-Provider", string(p.ID()))
	if compHeader != "" {
		w.Header().Set(CompressionHeaderName, compHeader)
	}
	p.GatewayHandler().ServeHTTP(w, forwarded)
}

func (g *gatewayRouter) forwardWithCrossFailover(w http.ResponseWriter, r *http.Request, rec APIKeyRecord, bypass bool, candidates []Provider, body []byte, isAnth bool) {
	compressible := g.shouldCompressRequest(r, rec, bypass) && isStandardGatewayPath(r.URL.Path)
	if !compressible {
		var valid []Provider
		for _, p := range candidates {
			if p.MaxBodyBytes() > 0 && int64(len(body)) > p.MaxBodyBytes() {
				continue
			}
			valid = append(valid, p)
		}
		if len(valid) == 0 {
			writeGatewayError(w, isAnth, http.StatusRequestEntityTooLarge, "request body exceeds provider limit", "invalid_request_error", "request_too_large")
			return
		}

		for i, target := range valid {
			if i == len(valid)-1 {
				forwarded := cloneGatewayRequest(r, r.URL.Path, body, rec)
				g.recordUsage(rec, bypass, target.ID())
				w.Header().Set("X-Unified2API-Provider", string(target.ID()))
				target.GatewayHandler().ServeHTTP(w, forwarded)
				return
			}
			probe := newFailoverResponseWriter(w, string(target.ID()), "")
			forwarded := cloneGatewayRequest(r, r.URL.Path, body, rec)
			target.GatewayHandler().ServeHTTP(probe, forwarded)
			if probe.committed || !shouldCrossFailoverStatus(probe.statusCode) {
				if !probe.committed {
					probe.commitPassthrough()
				}
				g.recordUsage(rec, bypass, target.ID())
				return
			}
			g.logger.Warn("gateway cross-failover retrying next candidate", "component", "gateway", "failed_provider", target.ID(), "status", probe.statusCode)
		}
		return
	}

	var lastFailed *failoverResponseWriter
	for i, target := range candidates {
		candBody, compHeader := g.maybeCompressForTarget(r, r.URL.Path, target.ID(), rec, bypass, body)
		if target.MaxBodyBytes() > 0 && int64(len(candBody)) > target.MaxBodyBytes() {
			continue
		}
		if i == len(candidates)-1 {
			forwarded := cloneGatewayRequest(r, r.URL.Path, candBody, rec)
			g.recordUsage(rec, bypass, target.ID())
			w.Header().Set("X-Unified2API-Provider", string(target.ID()))
			if compHeader != "" {
				w.Header().Set(CompressionHeaderName, compHeader)
			} else {
				w.Header().Del(CompressionHeaderName)
			}
			target.GatewayHandler().ServeHTTP(w, forwarded)
			return
		}
		probe := newFailoverResponseWriter(w, string(target.ID()), compHeader)
		forwarded := cloneGatewayRequest(r, r.URL.Path, candBody, rec)
		target.GatewayHandler().ServeHTTP(probe, forwarded)
		if probe.committed || !shouldCrossFailoverStatus(probe.statusCode) {
			if !probe.committed {
				probe.commitPassthrough()
			}
			g.recordUsage(rec, bypass, target.ID())
			return
		}
		lastFailed = probe
		g.logger.Warn("gateway cross-failover retrying next candidate", "component", "gateway", "failed_provider", target.ID(), "status", probe.statusCode)
	}
	if lastFailed != nil {
		lastFailed.replaySuppressed(w)
		return
	}
	writeGatewayError(w, isAnth, http.StatusRequestEntityTooLarge, "request body exceeds provider limit", "invalid_request_error", "request_too_large")
}

func gatewayPathToCompressionProtocol(gatewayPath string) (compression.Protocol, bool) {
	switch gatewayPath {
	case "/v1/chat/completions":
		return compression.ProtocolOpenAIChat, true
	case "/v1/responses":
		return compression.ProtocolOpenAIResponses, true
	case "/v1/messages":
		return compression.ProtocolAnthropic, true
	default:
		return "", false
	}
}

func extractRequestMaxTokens(body []byte) int {
	for _, field := range []string{"max_completion_tokens", "max_tokens", "max_output_tokens"} {
		if res := gjson.GetBytes(body, field); res.Exists() {
			if n := res.Int(); n > 0 {
				return int(n)
			}
		}
	}
	return 0
}

func (g *gatewayRouter) compressionEnabled() bool {
	return g.extras.Compression != nil && g.extras.Compression.IsEnabled()
}

func (g *gatewayRouter) shouldCompressRequest(r *http.Request, rec APIKeyRecord, bypass bool) bool {
	if !g.compressionEnabled() {
		return false
	}
	hasExplicitKeyPin := false
	if rec.Compression != nil {
		mode := strings.ToLower(strings.TrimSpace(rec.Compression.Mode))
		if (rec.Compression.Enabled != nil && !*rec.Compression.Enabled) || mode == "off" {
			return false
		}
		if mode == "safe" || mode == "combo" {
			hasExplicitKeyPin = true
		}
	}
	if !hasExplicitKeyPin && r != nil && strings.EqualFold(strings.TrimSpace(r.Header.Get(CompressionHeaderName)), "off") {
		if bypass || g.extras.Compression.AllowsHeaderOff() {
			return false
		}
	}
	return true
}

func preCompressionReadCap(providerMax int64) int64 {
	if providerMax <= 0 {
		return defaultGatewayMaxBodyBytes
	}
	if providerMax >= defaultGatewayMaxBodyBytes {
		return providerMax
	}
	capBytes := providerMax * 2
	if capBytes < 16<<20 {
		capBytes = 16 << 20
	}
	if capBytes > defaultGatewayMaxBodyBytes {
		capBytes = defaultGatewayMaxBodyBytes
	}
	return capBytes
}

func (g *gatewayRouter) maybeCompressForTarget(
	r *http.Request,
	gatewayPath string,
	targetID ProviderID,
	rec APIKeyRecord,
	bypass bool,
	body []byte,
) ([]byte, string) {
	if !g.compressionEnabled() || len(body) == 0 {
		return body, ""
	}
	proto, ok := gatewayPathToCompressionProtocol(gatewayPath)
	if !ok {
		return body, ""
	}
	model := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	reqHeader := strings.TrimSpace(r.Header.Get(CompressionHeaderName))
	sessionID := strings.TrimSpace(r.Header.Get(SessionHeaderName))
	if sessionID == "" {
		sessionID = strings.TrimSpace(r.Header.Get("X-Session-Id"))
	}

	outcome := g.extras.Compression.CompressRequest(r.Context(), compression.RequestInput{
		Protocol:         proto,
		Body:             body,
		ProviderID:       string(targetID),
		Model:            model,
		PrincipalID:      rec.ID,
		SessionID:        sessionID,
		KeyOverride:      rec.Compression,
		RequestHeader:    reqHeader,
		ForceLiveZone:    targetID == "gemini",
		IsPlayground:     bypass,
		RequestMaxTokens: extractRequestMaxTokens(body),
	})
	if len(outcome.Body) == 0 {
		return body, outcome.HeaderValue
	}
	return outcome.Body, outcome.HeaderValue
}

func (g *gatewayRouter) routingConfig() RoutingConfig {
	if g.store == nil {
		return RoutingConfig{}
	}
	return g.store.readOnlySnapshot().Hub.Routing
}

func (g *gatewayRouter) hasAnyEnabledProvider() bool {
	if g.registry == nil {
		return false
	}
	for _, p := range g.registry.All() {
		if p.Enabled() {
			return true
		}
	}
	return false
}

func (g *gatewayRouter) enabledScopedProviders(rec APIKeyRecord, bypass bool) []Provider {
	if g.registry == nil {
		return nil
	}
	var out []Provider
	for _, p := range g.registry.All() {
		if p.Enabled() && g.keyHasScope(rec, bypass, p.ID()) {
			out = append(out, p)
		}
	}
	return out
}

func (g *gatewayRouter) orderedEnabledProviders(rec APIKeyRecord, bypass bool, routing RoutingConfig, model string) []Provider {
	if g.registry == nil {
		return nil
	}
	seen := make(map[ProviderID]struct{})
	out := make([]Provider, 0)
	addID := func(id ProviderID) {
		if id == "" {
			return
		}
		if _, dup := seen[id]; dup {
			return
		}
		p, ok := g.registry.Get(id)
		if !ok || !p.Enabled() || !g.keyHasScope(rec, bypass, p.ID()) {
			return
		}
		seen[id] = struct{}{}
		out = append(out, p)
	}

	if model != "" {
		for _, rule := range routing.Rules {
			if matchRoutingRule(rule.Match, model) {
				for _, id := range rule.Providers {
					addID(id)
				}
			}
		}
	}
	for _, id := range routing.Priority {
		addID(id)
	}
	addID(routing.DefaultProvider)
	for _, p := range g.registry.All() {
		addID(p.ID())
	}
	return out
}

func (g *gatewayRouter) selectAutoCandidates(ctx context.Context, rec APIKeyRecord, bypass bool, routing RoutingConfig, model string, enabledScoped []Provider) []Provider {
	ordered := g.orderedEnabledProviders(rec, bypass, routing, model)
	if len(ordered) == 0 {
		ordered = enabledScoped
	}
	if model != "" {
		supporting := make([]Provider, 0, len(ordered))
		for _, p := range ordered {
			if p.HandlesModel(ctx, model) {
				supporting = append(supporting, p)
			}
		}
		if len(supporting) > 0 {
			return supporting
		}
	}

	// If no provider claims the model, promote default_provider ahead of remaining fallback candidates.
	if routing.DefaultProvider != "" {
		for i, p := range ordered {
			if p.ID() == routing.DefaultProvider && i > 0 {
				reordered := make([]Provider, 0, len(ordered))
				reordered = append(reordered, p)
				reordered = append(reordered, ordered[:i]...)
				reordered = append(reordered, ordered[i+1:]...)
				return reordered
			}
		}
	}
	return ordered
}

func (g *gatewayRouter) shouldSkipInlinePrefixStrip(ctx context.Context, rec APIKeyRecord, bypass bool, enabledScoped []Provider, prefixID ProviderID, fullModel, strippedModel string) bool {
	// 1. If another enabled scoped provider handles the full unstripped model ID, never hijack it.
	for _, p := range enabledScoped {
		if p.ID() != prefixID && p.HandlesModel(ctx, fullModel) {
			return true
		}
	}
	// 2. If the prefix provider itself is enabled & scoped and handles the full model ID
	// (e.g. openrouter/free) while NOT handling the stripped suffix ("free"), skip stripping.
	if g.registry != nil {
		if prefixProv, ok := g.registry.Get(prefixID); ok && prefixProv.Enabled() && g.keyHasScope(rec, bypass, prefixID) {
			if prefixProv.HandlesModel(ctx, fullModel) && !prefixProv.HandlesModel(ctx, strippedModel) {
				return true
			}
		}
	}
	return false
}

const maxCompiledRoutingRuleCacheEntries = 4096

type compiledRoutingPattern struct {
	badPattern    bool
	hasDoubleStar bool
	hasSlash      bool
	re            *regexp.Regexp
}

var (
	routingRulePatternCache sync.Map
	routingRuleCacheCount   atomic.Int64
)

func getCompiledRoutingPattern(pattern string) *compiledRoutingPattern {
	if cached, ok := routingRulePatternCache.Load(pattern); ok {
		return cached.(*compiledRoutingPattern)
	}
	entry := &compiledRoutingPattern{
		hasDoubleStar: strings.Contains(pattern, "**"),
		hasSlash:      strings.Contains(pattern, "/"),
	}
	if _, err := path.Match(pattern, "probe"); err != nil {
		entry.badPattern = true
	} else if entry.hasDoubleStar || !entry.hasSlash {
		if re, err := regexp.Compile(globToRegex(pattern, !entry.hasSlash)); err == nil {
			entry.re = re
		}
	}
	if routingRuleCacheCount.Load() < maxCompiledRoutingRuleCacheEntries {
		if actual, loaded := routingRulePatternCache.LoadOrStore(pattern, entry); loaded {
			return actual.(*compiledRoutingPattern)
		}
		routingRuleCacheCount.Add(1)
	}
	return entry
}

func matchRoutingRule(pattern, model string) bool {
	entry := getCompiledRoutingPattern(pattern)
	if entry.badPattern {
		return false
	}
	if matched, err := path.Match(pattern, model); err == nil && matched {
		return true
	}
	if !entry.hasDoubleStar && entry.hasSlash {
		return false
	}
	if entry.re == nil {
		return false
	}
	return entry.re.MatchString(model)
}

func globToRegex(pattern string, starMatchesSlash bool) string {
	var b strings.Builder
	b.WriteString("^(?s:")
	for i := 0; i < len(pattern); i++ {
		ch := pattern[i]
		switch ch {
		case '\\':
			if i+1 < len(pattern) {
				i++
				b.WriteString(regexp.QuoteMeta(string(pattern[i])))
			} else {
				b.WriteString(`\\`)
			}
		case '*':
			if i+1 < len(pattern) && pattern[i+1] == '*' {
				for i+1 < len(pattern) && pattern[i+1] == '*' {
					i++
				}
				b.WriteString(".*")
			} else if starMatchesSlash {
				b.WriteString(".*")
			} else {
				b.WriteString("[^/]*")
			}
		case '?':
			if starMatchesSlash {
				b.WriteByte('.')
			} else {
				b.WriteString("[^/]")
			}
		case '[':
			end := i + 1
			if end < len(pattern) && (pattern[end] == '^' || pattern[end] == '!') {
				end++
			}
			if end < len(pattern) && pattern[end] == ']' {
				end++
			}
			for end < len(pattern) && pattern[end] != ']' {
				if pattern[end] == '\\' && end+1 < len(pattern) {
					end += 2
					continue
				}
				end++
			}
			if end < len(pattern) && pattern[end] == ']' {
				classBody := pattern[i+1 : end]
				if strings.HasPrefix(classBody, "!") {
					classBody = "^" + classBody[1:]
				}
				b.WriteByte('[')
				b.WriteString(classBody)
				b.WriteByte(']')
				i = end
			} else {
				b.WriteString(`\[`)
			}
		default:
			b.WriteString(regexp.QuoteMeta(string(ch)))
		}
	}
	b.WriteString(")$")
	return b.String()
}

func (g *gatewayRouter) matchInlineProviderPrefix(model string) (ProviderID, string, bool) {
	if g.registry == nil {
		return "", "", false
	}
	slash := strings.IndexByte(model, '/')
	if slash <= 0 || slash >= len(model)-1 {
		return "", "", false
	}
	candidate := ProviderID(strings.TrimSpace(model[:slash]))
	if _, ok := g.registry.Get(candidate); !ok {
		return "", "", false
	}
	return candidate, model[slash+1:], true
}

func (g *gatewayRouter) readLimitedBody(w http.ResponseWriter, r *http.Request, limit int64, isAnth bool) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}
	capBytes := limit
	if capBytes <= 0 {
		capBytes = defaultGatewayMaxBodyBytes
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, capBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeGatewayError(w, isAnth, http.StatusRequestEntityTooLarge, "request body exceeds limit", "invalid_request_error", "request_too_large")
			return nil, false
		}
		writeGatewayError(w, isAnth, http.StatusBadRequest, "failed to read request body", "invalid_request_error", "invalid_request")
		return nil, false
	}
	return data, true
}

func cloneGatewayRequest(r *http.Request, path string, body []byte, rec APIKeyRecord) *http.Request {
	r2 := r.Clone(WithGatewayAPIKey(r.Context(), rec))
	r2.URL.Path = path
	r2.URL.RawPath = ""
	r2.Body = io.NopCloser(bytes.NewReader(body))
	r2.ContentLength = int64(len(body))
	r2.TransferEncoding = nil
	r2.Header.Del("Content-Length")
	r2.Header.Del("Transfer-Encoding")
	r2.Header.Del(CompressionHeaderName)
	r2.Header.Del(SessionHeaderName)
	r2.GetBody = func() (io.ReadCloser, error) {
		return io.NopCloser(bytes.NewReader(body)), nil
	}
	if rec.ID != "" {
		r2.Header.Set(internalCallerHeader, rec.ID)
	}
	return r2
}

func splitExplicitProviderPath(p string) (ProviderID, string, bool) {
	if p == "" || p == "/healthz" || strings.HasPrefix(p, "/v1/") || !strings.HasPrefix(p, "/") {
		return "", "", false
	}
	rest := p[1:]
	slash := strings.IndexByte(rest, '/')
	if slash <= 0 {
		return "", "", false
	}
	subPath := rest[slash:]
	if !strings.HasPrefix(subPath, "/v1/") {
		return "", "", false
	}
	return ProviderID(rest[:slash]), subPath, true
}

func isStandardGatewayPath(p string) bool {
	switch p {
	case "/v1/chat/completions", "/v1/responses", "/v1/messages":
		return true
	default:
		return false
	}
}

// standardTaskPath maps the non-chat inference paths to their gateway task.
func standardTaskPath(p string) (string, bool) {
	switch p {
	case "/v1/embeddings":
		return GatewayTaskEmbedding, true
	case "/v1/rerank":
		return GatewayTaskRerank, true
	default:
		return "", false
	}
}

func isAnthropicPath(p string) bool {
	return p == "/v1/messages" || strings.HasSuffix(p, "/v1/messages")
}

func writeGatewayError(w http.ResponseWriter, anthropic bool, status int, message, errType, code string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if anthropic {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"type": "error",
			"error": map[string]any{
				"type":    errType,
				"message": message,
			},
		})
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"message": message,
			"type":    errType,
			"code":    code,
		},
	})
}

// sseNoBufferWriter marks every text/event-stream response as unbuffered so a
// public tunnel or reverse proxy forwards streamed tokens immediately instead of
// holding them until the stream closes.
type sseNoBufferWriter struct {
	http.ResponseWriter
	wroteHeader bool
}

func newSSENoBufferWriter(w http.ResponseWriter) http.ResponseWriter {
	if w == nil {
		return nil
	}
	return &sseNoBufferWriter{ResponseWriter: w}
}

func (w *sseNoBufferWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (w *sseNoBufferWriter) applyHeaders() {
	if w.wroteHeader {
		return
	}
	w.wroteHeader = true
	header := w.Header()
	if !strings.HasPrefix(strings.ToLower(header.Get("Content-Type")), "text/event-stream") {
		return
	}
	if header.Get("X-Accel-Buffering") == "" {
		header.Set("X-Accel-Buffering", "no")
	}
	if header.Get("Cache-Control") == "" {
		header.Set("Cache-Control", "no-cache")
	}
}

func (w *sseNoBufferWriter) WriteHeader(code int) {
	w.applyHeaders()
	w.ResponseWriter.WriteHeader(code)
}

func (w *sseNoBufferWriter) Write(p []byte) (int, error) {
	w.applyHeaders()
	return w.ResponseWriter.Write(p)
}

func (w *sseNoBufferWriter) Flush() {
	w.applyHeaders()
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// failoverResponseWriter buffers 5xx headers/body before any non-error bytes commit so
// cross_failover can retry the next provider cleanly without corrupting partial streams.
type failoverResponseWriter struct {
	target            http.ResponseWriter
	providerID        string
	compressionHeader string
	header            http.Header
	statusCode        int
	committed         bool
	suppressed        bool
	suppressedBody    bytes.Buffer
}

func newFailoverResponseWriter(w http.ResponseWriter, providerID, compressionHeader string) *failoverResponseWriter {
	return &failoverResponseWriter{
		target:            w,
		providerID:        providerID,
		compressionHeader: compressionHeader,
		header:            make(http.Header),
		statusCode:        http.StatusOK,
	}
}

func (f *failoverResponseWriter) Header() http.Header {
	if f.committed {
		return f.target.Header()
	}
	return f.header
}

func shouldCrossFailoverStatus(code int) bool {
	return code >= http.StatusInternalServerError || code == http.StatusTooManyRequests
}

func (f *failoverResponseWriter) WriteHeader(code int) {
	if f.committed || f.suppressed {
		return
	}
	f.statusCode = code
	if shouldCrossFailoverStatus(code) {
		f.suppressed = true
		return
	}
	f.commitHeader(code)
}

func (f *failoverResponseWriter) Write(p []byte) (int, error) {
	if f.suppressed {
		if rem := maxFailoverErrorReplayBytes - f.suppressedBody.Len(); rem > 0 {
			if len(p) > rem {
				_, _ = f.suppressedBody.Write(p[:rem])
			} else {
				_, _ = f.suppressedBody.Write(p)
			}
		}
		return len(p), nil
	}
	if !f.committed {
		f.commitHeader(f.statusCode)
	}
	return f.target.Write(p)
}

func (f *failoverResponseWriter) Flush() {
	if f.suppressed {
		return
	}
	if !f.committed {
		f.commitHeader(f.statusCode)
	}
	if flusher, ok := f.target.(http.Flusher); ok {
		flusher.Flush()
	}
}

func (f *failoverResponseWriter) Unwrap() http.ResponseWriter {
	if f.committed {
		return f.target
	}
	return nil
}

func (f *failoverResponseWriter) commitPassthrough() {
	if !f.committed && !f.suppressed {
		f.commitHeader(f.statusCode)
	}
}

func (f *failoverResponseWriter) commitHeader(code int) {
	f.committed = true
	dst := f.target.Header()
	for k, vals := range f.header {
		dst[k] = slices.Clone(vals)
	}
	dst.Set("X-Unified2API-Provider", f.providerID)
	if f.compressionHeader != "" {
		dst.Set(CompressionHeaderName, f.compressionHeader)
	} else {
		dst.Del(CompressionHeaderName)
	}
	f.target.WriteHeader(code)
}

func (f *failoverResponseWriter) replaySuppressed(w http.ResponseWriter) {
	dst := w.Header()
	for k, vals := range f.header {
		if strings.EqualFold(k, CompressionHeaderName) || strings.EqualFold(k, "Content-Length") {
			continue
		}
		dst[k] = slices.Clone(vals)
	}
	dst.Set("X-Unified2API-Provider", f.providerID)
	dst.Del(CompressionHeaderName)
	w.WriteHeader(f.statusCode)
	if f.suppressedBody.Len() > 0 {
		_, _ = w.Write(f.suppressedBody.Bytes())
	}
}
