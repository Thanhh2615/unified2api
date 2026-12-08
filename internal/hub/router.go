package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"

	"unified2api/internal/buildinfo"
)

const (
	defaultGatewayMaxBodyBytes = 64 << 20
	internalCallerHeader       = "X-Unified2API-Caller-ID"
)

type playgroundBypassKey struct{}
type gatewayAPIKeyCtxKey struct{}

// withInternalPlaygroundBypass authorizes in-process Playground calls originating from Hub Admin.
func withInternalPlaygroundBypass(ctx context.Context) context.Context {
	return context.WithValue(ctx, playgroundBypassKey{}, true)
}

func isInternalPlaygroundBypass(ctx context.Context) bool {
	v, _ := ctx.Value(playgroundBypassKey{}).(bool)
	return v
}

// WithGatewayAPIKey attaches the Hub-authenticated APIKeyRecord to ctx.
func WithGatewayAPIKey(ctx context.Context, rec APIKeyRecord) context.Context {
	cloned := rec
	cloned.Scopes = slices.Clone(rec.Scopes)
	cloned.ProviderScopes = cloneProviderKeyScopes(rec.ProviderScopes)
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
}

// NewGatewayRouter creates a provider-agnostic N-provider HTTP gateway router.
func NewGatewayRouter(store *ConfigStore, registry *Registry, keys *KeyStore, logger *slog.Logger) http.Handler {
	if logger == nil {
		logger = slog.Default()
	}
	var extras []extraRouteProvider
	if registry != nil {
		for _, p := range registry.All() {
			if ep, ok := p.(ExtraGatewayRoutes); ok {
				pmux := http.NewServeMux()
				ep.RegisterGatewayRoutes(pmux)
				extras = append(extras, extraRouteProvider{provider: p, mux: pmux})
			}
		}
	}
	return &gatewayRouter{
		store:       store,
		registry:    registry,
		keys:        keys,
		logger:      logger,
		extraRoutes: extras,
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

	if explicitID, subPath, ok := splitExplicitProviderPath(r.URL.Path); ok {
		g.handleExplicitProvider(w, r, explicitID, subPath)
		return
	}

	if r.Method == http.MethodPost && isStandardGatewayPath(r.URL.Path) {
		g.handleStandardInference(w, r)
		return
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
	var statuses []ProviderStatus
	overall := "ok"
	if g.registry != nil {
		all := g.registry.All()
		statuses = make([]ProviderStatus, 0, len(all))
		for _, p := range all {
			st := p.Status(r.Context())
			if st.Enabled && st.Status != "ok" {
				overall = "degraded"
			}
			statuses = append(statuses, st)
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status":    overall,
		"version":   buildinfo.Version,
		"providers": statuses,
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
	return entry
}

func (g *gatewayRouter) handleExplicitProvider(w http.ResponseWriter, r *http.Request, id ProviderID, subPath string) {
	rec, bypass, ok := g.authenticate(w, r)
	if !ok {
		return
	}
	isAnth := isAnthropicPath(subPath)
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
	body, ok := g.readLimitedBody(w, r, p.MaxBodyBytes(), isAnth)
	if !ok {
		return
	}
	forwarded := cloneGatewayRequest(r, subPath, body, rec)
	g.recordUsage(rec, bypass, p.ID())
	w.Header().Set("X-Unified2API-Provider", string(p.ID()))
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
	body, ok := g.readLimitedBody(w, r, readCap, isAnth)
	if !ok {
		return
	}

	model := strings.TrimSpace(gjson.GetBytes(body, "model").String())
	if prefixID, strippedModel, hasPrefix := g.matchInlineProviderPrefix(model); hasPrefix {
		g.handleInlinePrefixedProvider(w, r, rec, bypass, prefixID, strippedModel, body, isAnth)
		return
	}

	routing := g.routingConfig()
	ctx := WithGatewayAPIKey(r.Context(), rec)
	candidates := g.selectAutoCandidates(ctx, rec, bypass, routing, model, enabledScoped)
	if len(candidates) == 0 {
		writeGatewayError(w, isAnth, http.StatusServiceUnavailable, "no eligible provider for request", "service_unavailable_error", "no_provider")
		return
	}

	if !routing.CrossFailover || len(candidates) == 1 {
		target := candidates[0]
		if target.MaxBodyBytes() > 0 && int64(len(body)) > target.MaxBodyBytes() {
			writeGatewayError(w, isAnth, http.StatusRequestEntityTooLarge, "request body exceeds provider limit", "invalid_request_error", "request_too_large")
			return
		}
		forwarded := cloneGatewayRequest(r, r.URL.Path, body, rec)
		g.recordUsage(rec, bypass, target.ID())
		w.Header().Set("X-Unified2API-Provider", string(target.ID()))
		target.GatewayHandler().ServeHTTP(w, forwarded)
		return
	}

	g.forwardWithCrossFailover(w, r, rec, bypass, candidates, body, isAnth)
}

func (g *gatewayRouter) handleInlinePrefixedProvider(w http.ResponseWriter, r *http.Request, rec APIKeyRecord, bypass bool, id ProviderID, strippedModel string, body []byte, isAnth bool) {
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
	if p.MaxBodyBytes() > 0 && int64(len(body)) > p.MaxBodyBytes() {
		writeGatewayError(w, isAnth, http.StatusRequestEntityTooLarge, "request body exceeds provider limit", "invalid_request_error", "request_too_large")
		return
	}
	rewritten, err := sjson.SetBytes(body, "model", strippedModel)
	if err != nil {
		writeGatewayError(w, isAnth, http.StatusBadRequest, "invalid JSON request body", "invalid_request_error", "invalid_json")
		return
	}
	forwarded := cloneGatewayRequest(r, r.URL.Path, rewritten, rec)
	g.recordUsage(rec, bypass, p.ID())
	w.Header().Set("X-Unified2API-Provider", string(p.ID()))
	p.GatewayHandler().ServeHTTP(w, forwarded)
}

func (g *gatewayRouter) forwardWithCrossFailover(w http.ResponseWriter, r *http.Request, rec APIKeyRecord, bypass bool, candidates []Provider, body []byte, isAnth bool) {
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
		probe := newFailoverResponseWriter(w, string(target.ID()))
		forwarded := cloneGatewayRequest(r, r.URL.Path, body, rec)
		target.GatewayHandler().ServeHTTP(probe, forwarded)
		if probe.committed || probe.statusCode < http.StatusInternalServerError {
			if !probe.committed {
				probe.commitPassthrough()
			}
			g.recordUsage(rec, bypass, target.ID())
			return
		}
		g.logger.Warn("gateway cross-failover retrying next candidate", "component", "gateway", "failed_provider", target.ID(), "status", probe.statusCode)
	}
}

func (g *gatewayRouter) routingConfig() RoutingConfig {
	if g.store == nil {
		return RoutingConfig{}
	}
	return g.store.Snapshot().Hub.Routing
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
			if matched, err := path.Match(rule.Match, model); err == nil && matched {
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

// failoverResponseWriter buffers 5xx headers/body before any non-error bytes commit so
// cross_failover can retry the next provider cleanly without corrupting partial streams.
type failoverResponseWriter struct {
	target     http.ResponseWriter
	providerID string
	header     http.Header
	statusCode int
	committed  bool
	suppressed bool
}

func newFailoverResponseWriter(w http.ResponseWriter, providerID string) *failoverResponseWriter {
	return &failoverResponseWriter{
		target:     w,
		providerID: providerID,
		header:     make(http.Header),
		statusCode: http.StatusOK,
	}
}

func (f *failoverResponseWriter) Header() http.Header {
	if f.committed {
		return f.target.Header()
	}
	return f.header
}

func (f *failoverResponseWriter) WriteHeader(code int) {
	if f.committed || f.suppressed {
		return
	}
	f.statusCode = code
	if code >= http.StatusInternalServerError {
		f.suppressed = true
		return
	}
	f.commitHeader(code)
}

func (f *failoverResponseWriter) Write(p []byte) (int, error) {
	if f.suppressed {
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
	f.target.WriteHeader(code)
}
