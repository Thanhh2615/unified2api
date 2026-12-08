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
