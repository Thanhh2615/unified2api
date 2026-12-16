package cloudflare

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"unified2api/internal/freekit"
	"unified2api/internal/hub"
	"unified2api/internal/security"
)

func TestCloudflareDetectAccountHonorsProxy(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"cf-acct-proxy","name":"Proxied CF"}]}`))
	}))
	defer proxySrv.Close()

	var directHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"success":true,"result":[{"id":"cf-acct-direct","name":"Direct CF"}]}`))
	}))
	defer upstream.Close()

	dir := t.TempDir()
	provCfg, _ := json.Marshal(map[string]any{
		"base_url":   upstream.URL + "/client/v4",
		"proxy_mode": "sticky",
	})
	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub:     hub.HubConfig{DataDir: dir, Auth: hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60}},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"cloudflare": {Enabled: true, Config: provCfg},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	sh, err := freekit.NewSharedHub([]freekit.ProxyProfile{
		{ID: "px-cf", Name: "CF Proxy", URL: proxySrv.URL, Enabled: true},
	}, freekit.DefaultResilienceConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()

	p, err := NewProvider(store, sh, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown(context.Background())

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/detect-account", strings.NewReader(`{"api_key":"cfat_secret_1"}`))
	p.AdminHandler(hub.AdminDeps{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("detect-account failed: %d %s", rec.Code, rec.Body.String())
	}
	if proxyHits.Load() == 0 {
		t.Fatalf("expected detect-account in sticky proxy_mode to route through proxy, proxyHits=0 directHits=%d", directHits.Load())
	}
	if directHits.Load() != 0 {
		t.Fatalf("expected detect-account NOT to bypass proxy directly, directHits=%d", directHits.Load())
	}
}
