package opencode

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"unified2api/internal/hub"
)

func jsonReader(b []byte) io.Reader { return bytes.NewReader(b) }

func TestOpenCodeProviderLifecycleAndContracts(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	rawOC := json.RawMessage(`{
		"anonymous": true,
		"zen_keys": ["sk-zen-secret-123456"],
		"proxies": ["http://user:pass123@127.0.0.1:8888"]
	}`)
	rootCfg := hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			DataDir:       dir,
			Auth:          hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"opencode": {Enabled: true, Config: rawOC},
		},
	}
	store, err := hub.SaveInitialConfig(cfgPath, rootCfg, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	p, err := NewProvider(store)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	defer func() {
		if err := p.Shutdown(context.Background()); err != nil {
			t.Fatalf("Shutdown: %v", err)
		}
	}()

	if p.ID() != "opencode" || p.Name() != "OpenCode2API" || !p.Enabled() || p.MaxBodyBytes() != 32<<20 {
		t.Fatalf("unexpected provider identity: id=%s name=%s enabled=%v max=%d", p.ID(), p.Name(), p.Enabled(), p.MaxBodyBytes())
	}

	repo := p.UpstreamRepo()
	if repo.Repo != "jasonxu114514/opencode2api" || repo.ForkRepo != "Thanhh2615/opencode2api" || repo.EmbeddedVersion != "v1.5.2" || repo.EmbeddedCommit != "2e938ef0e3d030ceee7036a4cec8ee44d859d959" || repo.EmbeddedForkCommit != "389637e2ab2551cb1ce4ace28e44b7dff425a298" {
		t.Fatalf("unexpected UpstreamRepo: %+v", repo)
	}

	secrets := p.Secrets()
	if len(secrets) < 2 {
		t.Fatalf("expected Secrets() to include zen key and proxy creds, got %d", len(secrets))
	}

	// Verify AdminHandler responds on stripped /config route and verifies password via AdminDeps.
	adm := p.AdminHandler(hub.AdminDeps{
		VerifyPassword: func(pw string) bool { return pw == "secret-password-123" },
	})
	rec := httptest.NewRecorder()
	adm.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("AdminHandler GET /config = %d: %s", rec.Code, rec.Body.String())
	}

	// Verify GatewayHandler serves /v1/models without needing opencode's local server_keys.
	gwRec := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(gwRec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if gwRec.Code != http.StatusOK {
		t.Fatalf("GatewayHandler GET /v1/models = %d: %s", gwRec.Code, gwRec.Body.String())
	}

	// Verify ExtraGatewayRoutes registers /v1/systemone.
	extraMux := http.NewServeMux()
	p.RegisterGatewayRoutes(extraMux)
	if _, pattern := extraMux.Handler(httptest.NewRequest(http.MethodPost, "/v1/systemone", nil)); pattern == "" {
		t.Fatal("expected POST /v1/systemone registered on ExtraGatewayRoutes")
	}
}

func TestOpenCodeProxyDeletePersistsAcrossStoreReload(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	rawOC := json.RawMessage(`{
		"anonymous": true,
		"proxies": ["http://127.0.0.1:8881", "http://127.0.0.1:8882"]
	}`)
	rootCfg := hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			DataDir:       dir,
			Auth:          hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"opencode": {Enabled: true, Config: rawOC},
		},
	}
	store, err := hub.SaveInitialConfig(cfgPath, rootCfg, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	p, err := NewProvider(store)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	adm := p.AdminHandler(hub.AdminDeps{})

	// Read current config view to obtain proxy IDs.
	getRec := httptest.NewRecorder()
	adm.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/config", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /config = %d: %s", getRec.Code, getRec.Body.String())
	}
	var cfgPayload map[string]any
	if err := json.Unmarshal(getRec.Body.Bytes(), &cfgPayload); err != nil {
		t.Fatalf("decode GET /config: %v", err)
	}
	proxiesList, _ := cfgPayload["proxies"].([]any)
	if len(proxiesList) != 2 {
		t.Fatalf("expected 2 initial proxies, got %d", len(proxiesList))
	}
	secondProxy, _ := proxiesList[1].(map[string]any)

	// Send PUT /config keeping only the second proxy (deleting the first), matching ConfigPage.tsx embedded payload.
	putPayload := map[string]any{
		"zen_keys":       []any{},
		"go_keys":        []any{},
		"anonymous":      cfgPayload["anonymous"],
		"keys_direct":    cfgPayload["keys_direct"],
		"warp":           cfgPayload["warp"],
		"proxies":        []any{map[string]any{"id": secondProxy["id"]}},
		"proxyfile":      cfgPayload["proxyfile"],
		"proxy_bindings": cfgPayload["proxy_bindings"],
		"prefer":         cfgPayload["prefer"],
		"upstream":       cfgPayload["upstream"],
		"retry":          cfgPayload["retry"],
		"models":         cfgPayload["models"],
		"reasoning":      cfgPayload["reasoning"],
		"performance":    cfgPayload["performance"],
		"logging":        cfgPayload["logging"],
	}
	putBytes, err := json.Marshal(putPayload)
	if err != nil {
		t.Fatalf("marshal PUT /config: %v", err)
	}
	putRec := httptest.NewRecorder()
	putReq := httptest.NewRequest(http.MethodPut, "/config", jsonReader(putBytes))
	adm.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /config = %d: %s", putRec.Code, putRec.Body.String())
	}
	if err := p.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	// Re-open store and provider from disk to verify persistence.
	reloadedStore, err := hub.NewConfigStore(cfgPath, nil)
	if err != nil {
		t.Fatalf("NewConfigStore: %v", err)
	}
	reloadedProvider, err := NewProvider(reloadedStore)
	if err != nil {
		t.Fatalf("NewProvider(reloaded): %v", err)
	}
	defer func() { _ = reloadedProvider.Shutdown(context.Background()) }()

	reloadedRec := httptest.NewRecorder()
	reloadedProvider.AdminHandler(hub.AdminDeps{}).ServeHTTP(reloadedRec, httptest.NewRequest(http.MethodGet, "/config", nil))
	if reloadedRec.Code != http.StatusOK {
		t.Fatalf("reloaded GET /config = %d: %s", reloadedRec.Code, reloadedRec.Body.String())
	}
	var after map[string]any
	if err := json.Unmarshal(reloadedRec.Body.Bytes(), &after); err != nil {
		t.Fatalf("decode reloaded GET /config: %v", err)
	}
	afterProxies, _ := after["proxies"].([]any)
	if len(afterProxies) != 1 {
		t.Fatalf("expected 1 proxy after reload, got %d (%v)", len(afterProxies), afterProxies)
	}
	firstAfter, _ := afterProxies[0].(map[string]any)
	if firstAfter["display"] != "http://127.0.0.1:8882" {
		t.Fatalf("remaining proxy = %v, want http://127.0.0.1:8882", firstAfter["display"])
	}
}
