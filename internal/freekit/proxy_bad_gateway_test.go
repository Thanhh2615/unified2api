package freekit

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"unified2api/internal/hub"
	"unified2api/internal/security"
)

type stubProxyValidateExecutor struct{}

func (stubProxyValidateExecutor) BuildModelsURL(baseURL string) string { return baseURL + "/models" }
func (stubProxyValidateExecutor) FetchModels(context.Context, *http.Client, string, KeyConfig) ([]ModelEntry, error) {
	return nil, nil
}
func (stubProxyValidateExecutor) ValidateKey(ctx context.Context, client *http.Client, baseURL string, key KeyConfig) KeyTestResult {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, baseURL+"/key", nil)
	if err != nil {
		return KeyTestResult{Error: err.Error()}
	}
	resp, err := client.Do(req)
	if err != nil {
		return KeyTestResult{Status: http.StatusBadGateway, Error: err.Error()}
	}
	defer resp.Body.Close()
	return KeyTestResult{OK: resp.StatusCode == http.StatusOK, Status: resp.StatusCode}
}
func (stubProxyValidateExecutor) Send(context.Context, *http.Client, string, KeyConfig, *ChatRequest) (*SendResult, error) {
	return nil, nil
}

func TestFreeKitProxyBadGatewayPausedAndHTTPSProxyTransport(t *testing.T) {
	var directHits atomic.Int32
	directUpstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer directUpstream.Close()

	var connects atomic.Int32
	proxy502 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		connects.Add(1)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy502.Close()

	dir := t.TempDir()
	provCfg, _ := json.Marshal(map[string]any{
		"base_url":   "https://127.0.0.1:1",
		"proxy_mode": "direct",
		"keys": []map[string]any{
			{"id": "k-502", "name": "Key 502", "api_key": "sk-freekit-1", "proxy_id": "px-502"},
			{"id": "k-paused", "name": "Key Paused", "api_key": "sk-freekit-2", "proxy_id": "px-paused"},
		},
	})
	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub:     hub.HubConfig{DataDir: dir, Auth: hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60}},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			ProviderOpenRouter: {Enabled: true, Config: provCfg},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}

	sh, err := NewSharedHub([]ProxyProfile{
		{ID: "px-502", Name: "Proxy 502", URL: proxy502.URL, Enabled: true},
		{ID: "px-paused", Name: "Proxy Paused", URL: directUpstream.URL, Enabled: true, Paused: true},
		{ID: "px-https", Name: "HTTPS Proxy", URL: "https://proxy.example.invalid:8443", Enabled: true},
	}, ResilienceConfig{
		SingleFlightRecovery: boolPtr(false),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()

	spec, _ := DefaultSpec(ProviderOpenRouter)
	exec := stubProxyValidateExecutor{}
	rt, err := NewStoreRuntime(store, sh, RuntimeOptions{
		Spec:            spec,
		Executor:        exec,
		ValidateKeyFunc: exec.ValidateKey,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())

	// 1. CONNECT 502 from bound proxy fails with Bad Gateway cleanly.
	res, err := rt.TestKey(context.Background(), "k-502")
	if err != nil {
		t.Fatal(err)
	}
	if res.OK || !strings.Contains(res.Error, "Bad Gateway") || connects.Load() == 0 {
		t.Fatalf("TestKey via CONNECT-502 proxy = %+v connects=%d, want Bad Gateway", res, connects.Load())
	}

	// 2. Paused bound proxy fails closed without falling back directly.
	if _, perr := rt.ProxyClientFor(context.Background(), "px-paused", "s1"); !errors.Is(perr, ErrProxyUnavailable) {
		t.Fatalf("ProxyClientFor(paused) = %v, want ErrProxyUnavailable", perr)
	}
	if got := directHits.Load(); got != 0 {
		t.Fatalf("direct target received %d request(s) for paused proxy, want 0", got)
	}

	// 3. HTTPS proxy transport disables ForceAttemptHTTP2 so HTTP/1.1 CONNECT works reliably.
	httpsClient, err := rt.ProxyClientFor(context.Background(), "px-https", "s1")
	if err != nil {
		t.Fatalf("ProxyClientFor(px-https) = %v", err)
	}
	if tr, ok := httpsClient.Transport.(*http.Transport); !ok || tr.ForceAttemptHTTP2 {
		t.Fatalf("expected HTTPS proxy transport to disable ForceAttemptHTTP2, got %T", httpsClient.Transport)
	}
}
