package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

type mockGatewayProvider struct {
	id           ProviderID
	name         string
	enabled      bool
	maxBodyBytes int64
	models       []ProviderModel
	handles      map[string]bool
	extraPath    string
	calls        int
	lastModel    string
	lastPath     string
	lastCaller   string
	modelsFn     func(context.Context) ([]ProviderModel, error)
	handlesFn    func(context.Context, string) bool
	handlerFn    func(http.ResponseWriter, *http.Request)
}

func (m *mockGatewayProvider) ID() ProviderID { return m.id }

func (m *mockGatewayProvider) Name() string { return m.name }

func (m *mockGatewayProvider) Enabled() bool { return m.enabled }

func (m *mockGatewayProvider) MaxBodyBytes() int64 { return m.maxBodyBytes }

func (m *mockGatewayProvider) Models(ctx context.Context) ([]ProviderModel, error) {
	if m.modelsFn != nil {
		return m.modelsFn(ctx)
	}
	out := make([]ProviderModel, len(m.models))
	copy(out, m.models)
	return out, nil
}

func (m *mockGatewayProvider) HandlesModel(ctx context.Context, modelID string) bool {
	if m.handlesFn != nil {
		return m.handlesFn(ctx, modelID)
	}
	if m.handles == nil {
		return false
	}
	return m.handles[modelID]
}

func (m *mockGatewayProvider) Status(_ context.Context) ProviderStatus {
	status := "disabled"
	if m.enabled {
		status = "ok"
	}
	return ProviderStatus{
		ID:           m.id,
		Name:         m.name,
		Enabled:      m.enabled,
		Status:       status,
		ModelsCount:  len(m.models),
		MaxBodyBytes: m.maxBodyBytes,
	}
}

func (m *mockGatewayProvider) GatewayHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.calls++
		m.lastPath = r.URL.Path
		m.lastCaller = GatewayCallerIDFromRequest(r)
		body, _ := io.ReadAll(r.Body)
		var payload map[string]any
		if json.Unmarshal(body, &payload) == nil {
			if model, ok := payload["model"].(string); ok {
				m.lastModel = model
			}
		}
		if m.handlerFn != nil {
			m.handlerFn(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"provider": m.id,
			"path":     r.URL.Path,
			"model":    m.lastModel,
			"caller":   m.lastCaller,
		})
	})
}

func (m *mockGatewayProvider) AdminHandler(_ AdminDeps) http.Handler {
	return http.NotFoundHandler()
}

func (m *mockGatewayProvider) Shutdown(_ context.Context) error { return nil }

func (m *mockGatewayProvider) RegisterGatewayRoutes(mux *http.ServeMux) {
	if m.extraPath == "" {
		return
	}
	mux.HandleFunc("POST "+m.extraPath, func(w http.ResponseWriter, r *http.Request) {
		m.calls++
		m.lastPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_ = json.NewEncoder(w).Encode(map[string]any{"provider": m.id, "extra": true, "path": r.URL.Path})
	})
}

func newThreeProviderTestRouter(t *testing.T, crossFailover, exposePrefixed bool) (http.Handler, *KeyStore, string, string, *mockGatewayProvider, *mockGatewayProvider, *mockGatewayProvider) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfg := RootConfig{
		Version: 1,
		Hub: HubConfig{
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			DataDir:       dir,
			Auth:          AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Routing: RoutingConfig{
				DefaultProvider:      "mock3",
				Priority:             []ProviderID{"opencode", "claude", "mock3"},
				Rules:                []RoutingRule{{Match: "claude-*", Providers: []ProviderID{"claude", "mock3"}}},
				CrossFailover:        crossFailover,
				ExposePrefixedModels: exposePrefixed,
			},
			APIKeys: []APIKeyRecord{
				{ID: "key-all", Name: "all", Key: "sk-u2a-all-0001", Scopes: []string{"*"}, Enabled: true},
				{ID: "key-oc", Name: "oc-only", Key: "sk-u2a-oc-0002", Scopes: []string{"opencode"}, Enabled: true},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {Enabled: true, Config: json.RawMessage(`{}`)},
			"claude":   {Enabled: true, Config: json.RawMessage(`{}`)},
			"mock3":    {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}
	store, err := SaveInitialConfig(cfgPath, cfg, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	oc := &mockGatewayProvider{
		id:           "opencode",
		name:         "OpenCode",
		enabled:      true,
		maxBodyBytes: 1024,
		extraPath:    "/v1/systemone",
		models: []ProviderModel{
			{ID: "shared-model", Name: "Shared OC", OwnedBy: "opencode", Provider: "opencode"},
			{ID: "gpt-5", Name: "GPT-5", OwnedBy: "openai", Provider: "opencode"},
		},
		handles: map[string]bool{"shared-model": true, "gpt-5": true},
	}
	cl := &mockGatewayProvider{
		id:           "claude",
		name:         "Claude",
		enabled:      true,
		maxBodyBytes: 128,
		models: []ProviderModel{
			{ID: "shared-model", Name: "Shared Claude", OwnedBy: "anthropic", Provider: "claude"},
			{ID: "claude-sonnet-4-5", Name: "Claude Sonnet 4.5", OwnedBy: "anthropic", Provider: "claude"},
		},
		handles: map[string]bool{"shared-model": true, "claude-sonnet-4-5": true},
	}
	m3 := &mockGatewayProvider{
		id:           "mock3",
		name:         "Mock3",
		enabled:      true,
		maxBodyBytes: 512,
		models: []ProviderModel{
			{ID: "fallback-model", Name: "Fallback", OwnedBy: "mock3", Provider: "mock3"},
		},
		handles: map[string]bool{"fallback-model": true, "claude-sonnet-4-5": true},
	}

	reg := NewRegistry()
	for _, p := range []Provider{oc, cl, m3} {
		if err := reg.Register(p); err != nil {
			t.Fatalf("Register %s: %v", p.ID(), err)
		}
	}
	keys := NewKeyStore(store)
	router := NewGatewayRouter(store, reg, keys, nil)
	return router, keys, "sk-u2a-all-0001", "sk-u2a-oc-0002", oc, cl, m3
}

func doJSONReq(t *testing.T, handler http.Handler, method, target, apiKey string, body []byte) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestGatewayRouterHealthModelsAndRouting(t *testing.T) {
	router, keys, allKey, ocKey, oc, cl, m3 := newThreeProviderTestRouter(t, false, true)

	// 1. Open GET /healthz
	rec := doJSONReq(t, router, http.MethodGet, "/healthz", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// 2. Unauthenticated /v1/models -> 401 OpenAI envelope
	rec = doJSONReq(t, router, http.MethodGet, "/v1/models", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauth /v1/models = %d, want 401", rec.Code)
	}
	var errBody map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &errBody); err != nil || errBody["error"] == nil {
		t.Fatalf("expected OpenAI error envelope, got %s", rec.Body.String())
	}

	// 3. Authenticated /v1/models dedup + prefixed models
	rec = doJSONReq(t, router, http.MethodGet, "/v1/models", allKey, nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/models = %d, want 200", rec.Code)
	}
	var modelsResp struct {
		Data []struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &modelsResp); err != nil {
		t.Fatal(err)
	}
	ids := make(map[string]string)
	sharedCount := 0
	for _, item := range modelsResp.Data {
		if item.ID == "shared-model" {
			sharedCount++
			ids[item.ID] = item.Provider
		} else {
			ids[item.ID] = item.Provider
		}
	}
	if sharedCount != 1 || ids["shared-model"] != "opencode" {
		t.Fatalf("shared-model dedup failed: count=%d provider=%q", sharedCount, ids["shared-model"])
	}
	if ids["claude/shared-model"] != "claude" || ids["mock3/fallback-model"] != "mock3" {
		t.Fatalf("expected prefixed models in /v1/models, got %v", ids)
	}

	// 4. Glob rule routes claude-sonnet-4-5 to claude (even on /v1/chat/completions)
	rec = doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", allKey, []byte(`{"model":"claude-sonnet-4-5"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "claude" || cl.calls != 1 {
		t.Fatalf("glob rule failed: status=%d header=%q cl.calls=%d body=%s", rec.Code, rec.Header().Get("X-Unified2API-Provider"), cl.calls, rec.Body.String())
	}

	// 5. Fallback to mock3 for unknown/default model
	rec = doJSONReq(t, router, http.MethodPost, "/v1/responses", allKey, []byte(`{"model":"unknown-brand-new"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "mock3" || m3.calls != 1 {
		t.Fatalf("default fallback failed: status=%d provider=%q m3.calls=%d", rec.Code, rec.Header().Get("X-Unified2API-Provider"), m3.calls)
	}

	// 6. Explicit provider path /mock3/v1/chat/completions strips prefix
	rec = doJSONReq(t, router, http.MethodPost, "/mock3/v1/chat/completions", allKey, []byte(`{"model":"anything"}`))
	if rec.Code != http.StatusOK || m3.lastPath != "/v1/chat/completions" {
		t.Fatalf("explicit path failed: status=%d lastPath=%q", rec.Code, m3.lastPath)
	}

	// 7. Inline <id>/<model> strips prefix using sjson & routes directly
	rec = doJSONReq(t, router, http.MethodPost, "/v1/messages", allKey, []byte(`{"model":"claude/shared-model","max_tokens":16}`))
	if rec.Code != http.StatusOK || cl.lastModel != "shared-model" || cl.lastPath != "/v1/messages" {
		t.Fatalf("inline prefix rewrite failed: status=%d lastModel=%q lastPath=%q body=%s", rec.Code, cl.lastModel, cl.lastPath, rec.Body.String())
	}

	// 8. Scope 403 + Anthropic vs OpenAI error envelope
	rec = doJSONReq(t, router, http.MethodPost, "/claude/v1/messages", ocKey, []byte(`{"model":"claude-sonnet-4-5"}`))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for out-of-scope provider, got %d", rec.Code)
	}
	var anthErr struct {
		Type  string         `json:"type"`
		Error map[string]any `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &anthErr); err != nil || anthErr.Type != "error" || anthErr.Error["type"] == nil {
		t.Fatalf("expected Anthropic error envelope on /v1/messages, got %s", rec.Body.String())
	}

	// 9. ExtraGatewayRoutes /v1/systemone scoped & routed to opencode
	rec = doJSONReq(t, router, http.MethodPost, "/v1/systemone", ocKey, []byte(`{"state":{}}`))
	if rec.Code != http.StatusOK || oc.lastPath != "/v1/systemone" {
		t.Fatalf("/v1/systemone failed: status=%d path=%q body=%s", rec.Code, oc.lastPath, rec.Body.String())
	}

	// 10. Body limit 413 on claude (128 bytes limit)
	bigPayload := []byte(`{"model":"claude-sonnet-4-5","prompt":"` + strings.Repeat("a", 200) + `"}`)
	rec = doJSONReq(t, router, http.MethodPost, "/claude/v1/messages", allKey, bigPayload)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for body exceeding MaxBodyBytes, got %d (%s)", rec.Code, rec.Body.String())
	}

	// 11. Recorded usage per provider
	views := keys.ListMasked()
	if len(views) < 1 || views[0].Usage.ByProvider["claude"] < 2 || views[0].Usage.ByProvider["mock3"] < 2 {
		t.Fatalf("expected per-provider usage counters, got %+v", views[0].Usage)
	}
}

func TestGatewayHealthzIsMinimalAndNoStore(t *testing.T) {
	router, _, _, ocKey, _, _, _ := newThreeProviderTestRouter(t, false, false)

	rec := doJSONReq(t, router, http.MethodGet, "/healthz", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /healthz = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode /healthz: %v (%s)", err, rec.Body.String())
	}
	if body["status"] != "ok" {
		t.Fatalf("status = %v, want ok", body["status"])
	}
	if version, _ := body["version"].(string); version == "" {
		t.Fatalf("version must be reported, got %v", body["version"])
	}
	if _, hasProviders := body["providers"]; hasProviders {
		t.Fatalf("public /healthz must not disclose providers: %s", rec.Body.String())
	}

	rec = doJSONReq(t, router, http.MethodGet, "/v1/models", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated GET /v1/models = %d, want 401", rec.Code)
	}

	rec = doJSONReq(t, router, http.MethodPost, "/claude/v1/chat/completions", ocKey, []byte(`{"model":"claude-sonnet-4-5"}`))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("scoped key on /claude route = %d, want 403", rec.Code)
	}
}

func TestGatewayRouterSetsSSENoBufferingHeader(t *testing.T) {
	router, _, allKey, _, oc, _, _ := newThreeProviderTestRouter(t, false, false)
	oc.handlerFn = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: chunk1\n\n"))
		if flusher, ok := w.(http.Flusher); ok {
			flusher.Flush()
		}
	}

	rec := doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", allKey, []byte(`{"model":"gpt-5","stream":true}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("streaming request = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Accel-Buffering"); got != "no" {
		t.Fatalf("X-Accel-Buffering = %q, want no", got)
	}
	if got := rec.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", got)
	}
	if !rec.Flushed {
		t.Fatal("expected the response to be flushed through the gateway router")
	}
}

func TestGatewayRouterCrossFailover(t *testing.T) {
	router, _, allKey, _, _, cl, m3 := newThreeProviderTestRouter(t, true, false)

	// Zero-byte 502 from claude should fail over to mock3 for claude-sonnet-4-5.
	cl.handlerFn = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"error":{"message":"upstream down"}}`))
	}
	rec := doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", allKey, []byte(`{"model":"claude-sonnet-4-5"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "mock3" {
		t.Fatalf("expected failover to mock3, got status=%d provider=%q body=%s", rec.Code, rec.Header().Get("X-Unified2API-Provider"), rec.Body.String())
	}

	// Partial write followed by error MUST NOT retry mock3.
	beforeM3Calls := m3.calls
	cl.handlerFn = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("data: partial\n\n"))
	}
	rec = doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", allKey, []byte(`{"model":"claude-sonnet-4-5"}`))
	if rec.Code != http.StatusOK || m3.calls != beforeM3Calls || !strings.Contains(rec.Body.String(), "partial") {
		t.Fatalf("must not fail over after bytes committed: status=%d m3.calls=%d->%d body=%q", rec.Code, beforeM3Calls, m3.calls, rec.Body.String())
	}
}

func TestGatewayRouterPropagatesGatewayAPIKeyContext(t *testing.T) {
	router, keys, _, _, _, cl, _ := newThreeProviderTestRouter(t, false, false)

	scopedKey, err := keys.Create("claude-plans", "sk-u2a-plans-01", []string{"claude"}, map[ProviderID]ProviderKeyScope{
		"claude": {Mode: "plans", Plans: []string{"claude_pro"}},
	})
	if err != nil {
		t.Fatalf("Create scoped key failed: %v", err)
	}

	var sawModelsScope, sawHandlesScope, sawHandlerScope string
	cl.modelsFn = func(ctx context.Context) ([]ProviderModel, error) {
		if rec, ok := GatewayAPIKeyFromContext(ctx); ok && rec.ID == scopedKey.ID {
			sawModelsScope = rec.ProviderScopes["claude"].Mode
		}
		return cl.models, nil
	}
	cl.handlesFn = func(ctx context.Context, modelID string) bool {
		if rec, ok := GatewayAPIKeyFromContext(ctx); ok && rec.ID == scopedKey.ID {
			sawHandlesScope = rec.ProviderScopes["claude"].Mode
		}
		return cl.handles[modelID]
	}
	cl.handlerFn = func(w http.ResponseWriter, r *http.Request) {
		if rec, ok := GatewayAPIKeyFromContext(r.Context()); ok && rec.ID == scopedKey.ID {
			sawHandlerScope = rec.ProviderScopes["claude"].Mode
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}

	rec := doJSONReq(t, router, http.MethodGet, "/v1/models", scopedKey.Key, nil)
	if rec.Code != http.StatusOK || sawModelsScope != "plans" {
		t.Fatalf("/v1/models failed to propagate GatewayAPIKey: code=%d saw=%q", rec.Code, sawModelsScope)
	}

	rec = doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", scopedKey.Key, []byte(`{"model":"claude-sonnet-4-5"}`))
	if rec.Code != http.StatusOK || sawHandlesScope != "plans" || sawHandlerScope != "plans" {
		t.Fatalf("/v1/chat/completions failed to propagate GatewayAPIKey: code=%d handles=%q handler=%q", rec.Code, sawHandlesScope, sawHandlerScope)
	}
}

func TestRouterExactMatchFirstPreventsVendorHijack(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfg := RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir: dir,
			Auth:    AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Routing: RoutingConfig{
				Priority: []ProviderID{"vendor", "cmdcode", "opencode", "openrouter", "nvidia-nim"},
			},
			APIKeys: []APIKeyRecord{
				{ID: "k-all", Name: "all", Key: "sk-u2a-exact-01", Scopes: []string{"*"}, Enabled: true},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"vendor":     {Enabled: true, Config: json.RawMessage(`{}`)},
			"cmdcode":    {Enabled: true, Config: json.RawMessage(`{}`)},
			"opencode":   {Enabled: true, Config: json.RawMessage(`{}`)},
			"openrouter": {Enabled: true, Config: json.RawMessage(`{}`)},
			"nvidia-nim": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}
	store, err := SaveInitialConfig(cfgPath, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}

	vendorProv := &mockGatewayProvider{id: "vendor", name: "Vendor", enabled: true, handles: map[string]bool{}}
	cmdProv := &mockGatewayProvider{id: "cmdcode", name: "CmdCode", enabled: true, handles: map[string]bool{"claude-sonnet": true}}
	ocProv := &mockGatewayProvider{id: "opencode", name: "OpenCode", enabled: true, handles: map[string]bool{"gpt-5": true}}
	orProv := &mockGatewayProvider{
		id:      "openrouter",
		name:    "OpenRouter",
		enabled: true,
		handles: map[string]bool{"vendor/model:free": true, "openrouter/free": true},
	}
	nvProv := &mockGatewayProvider{
		id:      "nvidia-nim",
		name:    "NVIDIA NIM",
		enabled: true,
		handles: map[string]bool{"nvidia/nemotron-3-ultra-550b-a55b": true},
	}

	reg := NewRegistry()
	for _, p := range []Provider{vendorProv, cmdProv, ocProv, orProv, nvProv} {
		if err := reg.Register(p); err != nil {
			t.Fatal(err)
		}
	}
	router := NewGatewayRouter(store, reg, NewKeyStore(store), nil)
	apiKey := "sk-u2a-exact-01"

	// 1. vendor/model:free must route to openrouter intact, NOT stripped by vendor-named provider.
	rec := doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", apiKey, []byte(`{"model":"vendor/model:free"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "openrouter" || orProv.lastModel != "vendor/model:free" || vendorProv.calls != 0 {
		t.Fatalf("vendor/model:free hijacked! status=%d provider=%q orModel=%q vendorCalls=%d", rec.Code, rec.Header().Get("X-Unified2API-Provider"), orProv.lastModel, vendorProv.calls)
	}

	// 2. openrouter/free must NOT strip openrouter/ into "free".
	rec = doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", apiKey, []byte(`{"model":"openrouter/free"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "openrouter" || orProv.lastModel != "openrouter/free" {
		t.Fatalf("openrouter/free improperly stripped! status=%d provider=%q model=%q", rec.Code, rec.Header().Get("X-Unified2API-Provider"), orProv.lastModel)
	}

	// 3. nvidia-nim/nvidia/nemotron-3-ultra-550b-a55b strips only nvidia-nim/ prefix.
	rec = doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", apiKey, []byte(`{"model":"nvidia-nim/nvidia/nemotron-3-ultra-550b-a55b"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "nvidia-nim" || nvProv.lastModel != "nvidia/nemotron-3-ultra-550b-a55b" {
		t.Fatalf("nvidia-nim prefix strip failed: status=%d provider=%q model=%q", rec.Code, rec.Header().Get("X-Unified2API-Provider"), nvProv.lastModel)
	}

	// 4. Preserve cmdcode/x and opencode/x inline prefix routing.
	rec = doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", apiKey, []byte(`{"model":"cmdcode/unlisted-x"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "cmdcode" || cmdProv.lastModel != "unlisted-x" {
		t.Fatalf("cmdcode/x regression: status=%d provider=%q model=%q", rec.Code, rec.Header().Get("X-Unified2API-Provider"), cmdProv.lastModel)
	}
	rec = doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", apiKey, []byte(`{"model":"opencode/gpt-5"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "opencode" || ocProv.lastModel != "gpt-5" {
		t.Fatalf("opencode/x regression: status=%d provider=%q model=%q", rec.Code, rec.Header().Get("X-Unified2API-Provider"), ocProv.lastModel)
	}
}

func TestRouterMultiSlashGlobRules(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfg := RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir: dir,
			Auth:    AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Routing: RoutingConfig{
				DefaultProvider: "nvidia-nim",
				Priority:        []ProviderID{"nvidia-nim", "openrouter", "cloudflare"},
				Rules: []RoutingRule{
					{Match: "*:free", Providers: []ProviderID{"openrouter"}},
					{Match: "@cf/**", Providers: []ProviderID{"cloudflare"}},
					{Match: "@cf/*/*", Providers: []ProviderID{"cloudflare"}},
				},
			},
			APIKeys: []APIKeyRecord{
				{ID: "k-all", Name: "all", Key: "sk-u2a-glob-01", Scopes: []string{"*"}, Enabled: true},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"nvidia-nim": {Enabled: true, Config: json.RawMessage(`{}`)},
			"openrouter": {Enabled: true, Config: json.RawMessage(`{}`)},
			"cloudflare": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}
	// Verify SaveInitialConfig passes config.go:309 path.Match(rule.Match, "probe").
	store, err := SaveInitialConfig(cfgPath, cfg, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig rejected multi-segment glob rules: %v", err)
	}

	nvProv := &mockGatewayProvider{
		id:      "nvidia-nim",
		name:    "NVIDIA NIM",
		enabled: true,
		handles: map[string]bool{
			"nvidia/nemotron-3-ultra-550b-a55b:free": true,
			"@cf/zai-org/glm-4.7-flash":              true,
		},
	}
	orProv := &mockGatewayProvider{
		id:      "openrouter",
		name:    "OpenRouter",
		enabled: true,
		handles: map[string]bool{
			"nvidia/nemotron-3-ultra-550b-a55b:free": true,
		},
	}
	cfProv := &mockGatewayProvider{
		id:      "cloudflare",
		name:    "Cloudflare",
		enabled: true,
		handles: map[string]bool{
			"@cf/zai-org/glm-4.7-flash": true,
		},
	}

	reg := NewRegistry()
	for _, p := range []Provider{nvProv, orProv, cfProv} {
		_ = reg.Register(p)
	}
	router := NewGatewayRouter(store, reg, NewKeyStore(store), nil)

	// *:free matches multi-slash vendor/model:free -> routes to openrouter even when nvidia-nim is default/first priority!
	rec := doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", "sk-u2a-glob-01", []byte(`{"model":"nvidia/nemotron-3-ultra-550b-a55b:free"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "openrouter" {
		t.Fatalf("*:free glob rule failed: status=%d provider=%q", rec.Code, rec.Header().Get("X-Unified2API-Provider"))
	}

	// @cf/** matches multi-slash @cf/zai-org/glm-4.7-flash -> routes to cloudflare!
	rec = doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", "sk-u2a-glob-01", []byte(`{"model":"@cf/zai-org/glm-4.7-flash"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "cloudflare" {
		t.Fatalf("@cf/** glob rule failed: status=%d provider=%q", rec.Code, rec.Header().Get("X-Unified2API-Provider"))
	}
}

// TestRouterMultiStarGlobRuleNotShadowed proves @cf/*/* carries its own weight:
// with no @cf/** rule registered it still routes the 3-segment
// @cf/zai-org/glm-4.7-flash to cloudflare, while a 4-segment model does not match.
func TestRouterMultiStarGlobRuleNotShadowed(t *testing.T) {
	if !matchRoutingRule("@cf/*/*", "@cf/zai-org/glm-4.7-flash") {
		t.Fatal("@cf/*/* must match the 3-segment model @cf/zai-org/glm-4.7-flash")
	}
	if matchRoutingRule("@cf/*/*", "@cf/zai-org/sub/extra") {
		t.Fatal("@cf/*/* must not match the 4-segment model @cf/zai-org/sub/extra")
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfg := RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir: dir,
			Auth:    AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Routing: RoutingConfig{
				DefaultProvider: "nvidia-nim",
				Priority:        []ProviderID{"nvidia-nim", "cloudflare"},
				Rules: []RoutingRule{
					// Deliberately no "@cf/**" rule: @cf/*/* must not depend on it.
					{Match: "@cf/*/*", Providers: []ProviderID{"cloudflare"}},
				},
			},
			APIKeys: []APIKeyRecord{
				{ID: "k-all", Name: "all", Key: "sk-u2a-glob-02", Scopes: []string{"*"}, Enabled: true},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"nvidia-nim": {Enabled: true, Config: json.RawMessage(`{}`)},
			"cloudflare": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}
	store, err := SaveInitialConfig(cfgPath, cfg, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig rejected @cf/*/* rule: %v", err)
	}

	// Both providers claim both models, so only the routing rule can pick cloudflare.
	nvProv := &mockGatewayProvider{
		id:      "nvidia-nim",
		name:    "NVIDIA NIM",
		enabled: true,
		handles: map[string]bool{
			"@cf/zai-org/glm-4.7-flash": true,
			"@cf/zai-org/sub/extra":     true,
		},
	}
	cfProv := &mockGatewayProvider{
		id:      "cloudflare",
		name:    "Cloudflare",
		enabled: true,
		handles: map[string]bool{
			"@cf/zai-org/glm-4.7-flash": true,
			"@cf/zai-org/sub/extra":     true,
		},
	}

	reg := NewRegistry()
	for _, p := range []Provider{nvProv, cfProv} {
		_ = reg.Register(p)
	}
	router := NewGatewayRouter(store, reg, NewKeyStore(store), nil)

	rec := doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", "sk-u2a-glob-02", []byte(`{"model":"@cf/zai-org/glm-4.7-flash"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "cloudflare" {
		t.Fatalf("@cf/*/* rule failed to route 3-segment model: status=%d provider=%q", rec.Code, rec.Header().Get("X-Unified2API-Provider"))
	}

	rec = doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", "sk-u2a-glob-02", []byte(`{"model":"@cf/zai-org/sub/extra"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "nvidia-nim" {
		t.Fatalf("@cf/*/* rule must not match 4-segment model, want nvidia-nim: status=%d provider=%q", rec.Code, rec.Header().Get("X-Unified2API-Provider"))
	}
}

func TestModelsBareIDTieBreak(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	cfg := RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir: dir,
			Auth:    AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Routing: RoutingConfig{
				Priority:             []ProviderID{"opencode", "claude", "cmdcode", "gemini", "openrouter", "cloudflare", "nvidia-nim"},
				ExposePrefixedModels: true,
			},
			APIKeys: []APIKeyRecord{
				{ID: "k-all", Name: "all", Key: "sk-u2a-models-01", Scopes: []string{"*"}, Enabled: true},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode":   {Enabled: true, Config: json.RawMessage(`{}`)},
			"claude":     {Enabled: true, Config: json.RawMessage(`{}`)},
			"cmdcode":    {Enabled: true, Config: json.RawMessage(`{}`)},
			"gemini":     {Enabled: true, Config: json.RawMessage(`{}`)},
			"openrouter": {Enabled: true, Config: json.RawMessage(`{}`)},
			"cloudflare": {Enabled: true, Config: json.RawMessage(`{}`)},
			"nvidia-nim": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}
	store, err := SaveInitialConfig(cfgPath, cfg, nil)
	if err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry()
	providers := []*mockGatewayProvider{
		{id: "opencode", name: "OpenCode", enabled: true, models: []ProviderModel{{ID: "glm-5", Provider: "opencode"}}},
		{id: "claude", name: "Claude", enabled: true, models: []ProviderModel{{ID: "claude-sonnet-4-5", Provider: "claude"}}},
		{id: "cmdcode", name: "CmdCode", enabled: true, models: []ProviderModel{{ID: "cc-model", Provider: "cmdcode"}}},
		{id: "gemini", name: "Gemini", enabled: true, models: []ProviderModel{{ID: "gemini-3.5-flash-lite", Provider: "gemini"}, {ID: "shared-tie-model", Provider: "gemini"}}},
		{id: "openrouter", name: "OpenRouter", enabled: true, models: []ProviderModel{{ID: "shared-tie-model", Provider: "openrouter"}, {ID: "nvidia/nemotron-3-ultra-550b-a55b:free", Provider: "openrouter"}}},
		{id: "cloudflare", name: "Cloudflare", enabled: true, models: []ProviderModel{{ID: "@cf/zai-org/glm-4.7-flash", Provider: "cloudflare"}}},
		{id: "nvidia-nim", name: "NVIDIA NIM", enabled: true, models: []ProviderModel{{ID: "nvidia/nemotron-3-ultra-550b-a55b", Provider: "nvidia-nim"}}},
	}
	for _, p := range providers {
		if err := reg.Register(p); err != nil {
			t.Fatal(err)
		}
	}
	router := NewGatewayRouter(store, reg, NewKeyStore(store), nil)

	rec := doJSONReq(t, router, http.MethodGet, "/v1/models", "sk-u2a-models-01", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /v1/models = %d", rec.Code)
	}
	var resp struct {
		Data []struct {
			ID       string `json:"id"`
			Provider string `json:"provider"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	owners := make(map[string]string)
	for _, item := range resp.Data {
		owners[item.ID] = item.Provider
	}
	// First-provider-wins: gemini precedes openrouter in Priority.
	if owners["shared-tie-model"] != "gemini" {
		t.Fatalf("bare ID tie-break owner = %q, want gemini", owners["shared-tie-model"])
	}
	if owners["openrouter/shared-tie-model"] != "openrouter" {
		t.Fatalf("expected prefixed openrouter/shared-tie-model, got %q", owners["openrouter/shared-tie-model"])
	}
	if owners["nvidia/nemotron-3-ultra-550b-a55b"] != "nvidia-nim" {
		t.Fatalf("bare nvidia model owner = %q, want nvidia-nim", owners["nvidia/nemotron-3-ultra-550b-a55b"])
	}
	if owners["nvidia-nim/nvidia/nemotron-3-ultra-550b-a55b"] != "nvidia-nim" {
		t.Fatalf("expected ExposePrefixedModels to emit nvidia-nim/nvidia/nemotron-3-ultra-550b-a55b, got %q", owners["nvidia-nim/nvidia/nemotron-3-ultra-550b-a55b"])
	}
}

func TestGatewayRouterNilRegistryDoesNotPanic(t *testing.T) {
	store := seedConfig(t, RootConfig{
		Hub: HubConfig{
			APIKeys: []APIKeyRecord{{ID: "k1", Name: "all", Key: "sk-u2a-nilreg", Scopes: []string{"*"}, Enabled: true}},
		},
	})
	router := NewGatewayRouter(store, nil, NewKeyStore(store), nil)

	rec := doJSONReq(t, router, http.MethodPost, "/claude/v1/messages", "sk-u2a-nilreg", []byte(`{"model":"claude-sonnet"}`))
	if rec.Code != http.StatusNotFound || !strings.Contains(rec.Body.String(), "provider not found") {
		t.Fatalf("explicit provider with nil registry = %d: %s, want 404 provider not found", rec.Code, rec.Body.String())
	}

	g := router.(*gatewayRouter)
	inlineRec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	g.handleInlinePrefixedProvider(inlineRec, req, APIKeyRecord{ID: "k1", Scopes: []string{"*"}}, false, "claude", "claude-sonnet", []byte(`{"model":"claude/claude-sonnet"}`), false)
	if inlineRec.Code != http.StatusNotFound || !strings.Contains(inlineRec.Body.String(), "provider_not_found") {
		t.Fatalf("inline prefixed provider with nil registry = %d: %s, want 404 provider_not_found", inlineRec.Code, inlineRec.Body.String())
	}
}

func TestEncodeGatewayModelEntryDropsImpossibleOutputLimits(t *testing.T) {
	impossibleCodeBuddy := encodeGatewayModelEntry("codebuddy/deepseek-v4.1-flash", ProviderModel{
		ID:       "deepseek-v4.1-flash",
		Provider: "codebuddy",
		Raw: map[string]any{
			"context_window":    300000,
			"max_output_tokens": 393216,
		},
	})
	if _, exists := impossibleCodeBuddy["max_output_tokens"]; exists {
		t.Fatalf("expected max_output_tokens >= context_window to be omitted, got %v", impossibleCodeBuddy["max_output_tokens"])
	}

	impossibleFreekit := encodeGatewayModelEntry("openrouter/bad", ProviderModel{
		ID:       "bad",
		Provider: "openrouter",
		Raw: map[string]any{
			"context_window": 256000,
			"max_output":     256000,
		},
	})
	if _, exists := impossibleFreekit["max_output"]; exists {
		t.Fatalf("expected max_output >= context_window to be omitted, got %v", impossibleFreekit["max_output"])
	}

	valid := encodeGatewayModelEntry("codebuddy/deepseek-v4.1-flash-sg", ProviderModel{
		ID:       "deepseek-v4.1-flash-sg",
		Provider: "codebuddy",
		Raw: map[string]any{
			"context_window":    300000,
			"max_output_tokens": 128000,
		},
	})
	if valid["max_output_tokens"] != 128000 {
		t.Fatalf("expected valid max_output_tokens=128000 to be preserved, got %v", valid["max_output_tokens"])
	}
}

func TestGatewayRouterCrossFailoverOn429(t *testing.T) {
	router, _, allKey, _, _, cl, m3 := newThreeProviderTestRouter(t, true, false)
	cl.handlerFn = func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"rate limit exceeded"}}`))
	}
	rec := doJSONReq(t, router, http.MethodPost, "/v1/chat/completions", allKey, []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"hi"}]}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected cross-failover from 429 claude to 200 mock3, got %d: %s", rec.Code, rec.Body.String())
	}
	if cl.calls != 1 || m3.calls != 1 {
		t.Fatalf("expected cl=1 m3=1 calls, got cl=%d m3=%d", cl.calls, m3.calls)
	}
}
