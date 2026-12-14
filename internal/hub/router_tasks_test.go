package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
)

type taskAwareMockProvider struct {
	*mockGatewayProvider
	tasks map[string]bool
}

func (p *taskAwareMockProvider) HandlesTask(_ context.Context, modelID, task string) bool {
	return p.tasks[task+"|"+modelID]
}

func newTaskTestRouter(t *testing.T) (http.Handler, *mockGatewayProvider, *taskAwareMockProvider) {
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
				// Chat-only provider first: task routing must skip it, not fall back.
				Priority: []ProviderID{"taskless", "embedder"},
			},
			APIKeys: []APIKeyRecord{
				{ID: "key-all", Name: "all", Key: "sk-u2a-all-0001", Scopes: []string{"*"}, Enabled: true},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"taskless": {Enabled: true, Config: json.RawMessage(`{}`)},
			"embedder": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}
	store, err := SaveInitialConfig(cfgPath, cfg, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	taskless := &mockGatewayProvider{id: "taskless", name: "Taskless", enabled: true, maxBodyBytes: 1024}
	embedder := &taskAwareMockProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "embedder", name: "Embedder", enabled: true, maxBodyBytes: 1024},
		tasks:               map[string]bool{"embedding|acme-embed-1": true},
	}

	reg := NewRegistry()
	for _, p := range []Provider{taskless, embedder} {
		if err := reg.Register(p); err != nil {
			t.Fatalf("Register %s: %v", p.ID(), err)
		}
	}
	router := NewGatewayRouter(store, reg, NewKeyStore(store), nil)
	return router, taskless, embedder
}

func TestGatewayRoutesEmbeddingsToTaskAwareProvider(t *testing.T) {
	router, taskless, embedder := newTaskTestRouter(t)

	rec := doJSONReq(t, router, http.MethodPost, "/v1/embeddings", "sk-u2a-all-0001", []byte(`{"model":"acme-embed-1","input":"hello"}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if taskless.calls != 0 {
		t.Fatalf("chat-only provider received %d embeddings calls, want 0", taskless.calls)
	}
	if embedder.calls != 1 {
		t.Fatalf("task-aware provider calls = %d, want 1", embedder.calls)
	}
	if embedder.lastPath != "/v1/embeddings" {
		t.Fatalf("forwarded path = %q, want /v1/embeddings", embedder.lastPath)
	}
	if embedder.lastModel != "acme-embed-1" {
		t.Fatalf("forwarded model = %q", embedder.lastModel)
	}
	if got := rec.Header().Get("X-Unified2API-Provider"); got != "embedder" {
		t.Fatalf("X-Unified2API-Provider = %q, want embedder", got)
	}
}

func TestGatewayTaskRouteReturnsNoProviderWhenUnclaimed(t *testing.T) {
	router, taskless, embedder := newTaskTestRouter(t)

	rec := doJSONReq(t, router, http.MethodPost, "/v1/rerank", "sk-u2a-all-0001", []byte(`{"model":"acme-rerank-1","query":"q","documents":["a"]}`))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "no_provider") {
		t.Fatalf("body = %s, want no_provider", rec.Body.String())
	}
	if taskless.calls != 0 || embedder.calls != 0 {
		t.Fatalf("unclaimed task reached a provider: taskless=%d embedder=%d", taskless.calls, embedder.calls)
	}
}

func TestGatewayTaskRouteRejectsEmptyModelAsNoProvider(t *testing.T) {
	router, taskless, embedder := newTaskTestRouter(t)

	rec := doJSONReq(t, router, http.MethodPost, "/v1/embeddings", "sk-u2a-all-0001", []byte(`{"input":"hello"}`))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("empty model status = %d, want 503: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "no_provider") {
		t.Fatalf("empty model body = %s, want no_provider", rec.Body.String())
	}
	if taskless.calls != 0 || embedder.calls != 0 {
		t.Fatalf("empty model task reached provider: taskless=%d embedder=%d", taskless.calls, embedder.calls)
	}
}

func TestGatewayTaskRouteHonorsRoutingPriorityRulesAndCrossFailover(t *testing.T) {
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
				// Registration order is alpha, beta; priority puts beta first, rule puts beta before alpha for rerank-*.
				Priority:      []ProviderID{"beta", "alpha"},
				CrossFailover: true,
				Rules: []RoutingRule{
					{Match: "rerank-*", Providers: []ProviderID{"beta", "alpha"}},
				},
			},
			APIKeys: []APIKeyRecord{
				{ID: "key-all", Name: "all", Key: "sk-u2a-all-0001", Scopes: []string{"*"}, Enabled: true},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"alpha": {Enabled: true, Config: json.RawMessage(`{}`)},
			"beta":  {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}
	store, err := SaveInitialConfig(cfgPath, cfg, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	alpha := &taskAwareMockProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "alpha", name: "Alpha", enabled: true, maxBodyBytes: 4096},
		tasks:               map[string]bool{"embedding|shared-embed": true, "rerank|rerank-1": true},
	}
	beta := &taskAwareMockProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "beta", name: "Beta", enabled: true, maxBodyBytes: 4096},
		tasks:               map[string]bool{"embedding|shared-embed": true, "rerank|rerank-1": true},
	}
	reg := NewRegistry()
	for _, p := range []Provider{alpha, beta} {
		if err := reg.Register(p); err != nil {
			t.Fatal(err)
		}
	}
	router := NewGatewayRouter(store, reg, NewKeyStore(store), nil)

	// Priority puts beta ahead of alpha even though alpha was registered first.
	rec := doJSONReq(t, router, http.MethodPost, "/v1/embeddings", "sk-u2a-all-0001", []byte(`{"model":"shared-embed","input":"hi"}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "beta" {
		t.Fatalf("priority routing failed: status=%d provider=%q body=%s", rec.Code, rec.Header().Get("X-Unified2API-Provider"), rec.Body.String())
	}

	// CrossFailover on /v1/rerank: beta returns 502, router fails over to alpha.
	beta.handlerFn = func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}
	rec = doJSONReq(t, router, http.MethodPost, "/v1/rerank", "sk-u2a-all-0001", []byte(`{"model":"rerank-1","query":"q","documents":["d"]}`))
	if rec.Code != http.StatusOK || rec.Header().Get("X-Unified2API-Provider") != "alpha" {
		t.Fatalf("cross-failover on /v1/rerank failed: status=%d provider=%q body=%s", rec.Code, rec.Header().Get("X-Unified2API-Provider"), rec.Body.String())
	}
	if alpha.calls != 1 {
		t.Fatalf("expected alpha fallback calls=1, got %d", alpha.calls)
	}
}
