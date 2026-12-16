package openrouter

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

func TestOpenRouterOAuthCompleteUsesSelectedProxy(t *testing.T) {
	var proxyHits atomic.Int32
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"key":"sk-or-proxied-123456"}`))
	}))
	defer proxySrv.Close()

	var directHits atomic.Int32
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		directHits.Add(1)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"key":"sk-or-direct-should-not-hit"}`))
	}))
	defer authSrv.Close()

	dir := t.TempDir()
	redactor := security.NewRedactor()
	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: dir,
			Auth:    hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"openrouter": {Enabled: true, Config: json.RawMessage(`{"proxy_mode":"direct"}`)},
		},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	sh, err := freekit.NewSharedHub([]freekit.ProxyProfile{
		{ID: "px-oauth", Name: "OAuth Proxy", URL: proxySrv.URL, Enabled: true},
	}, freekit.DefaultResilienceConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()

	spec, _ := freekit.DefaultSpec(freekit.ProviderOpenRouter)
	rt, err := freekit.NewStoreRuntime(store, sh, freekit.RuntimeOptions{
		Spec:     spec,
		Executor: NewExecutor(redactor),
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())

	mgr := newOAuthManager(authSrv.URL, rt)
	mux := http.NewServeMux()
	mgr.mountRoutes(mux, hub.AdminDeps{})

	startRec := httptest.NewRecorder()
	mux.ServeHTTP(startRec, httptest.NewRequest(http.MethodPost, "/oauth/start", strings.NewReader(`{}`)))
	if startRec.Code != http.StatusOK {
		t.Fatalf("start failed: %d %s", startRec.Code, startRec.Body.String())
	}
	var startResp struct {
		State string `json:"state"`
	}
	if err := json.Unmarshal(startRec.Body.Bytes(), &startResp); err != nil {
		t.Fatal(err)
	}

	completeRec := httptest.NewRecorder()
	completeBody, _ := json.Marshal(map[string]string{
		"code":     "auth-code-1",
		"state":    startResp.State,
		"name":     "Proxied Key",
		"proxy_id": "px-oauth",
	})
	mux.ServeHTTP(completeRec, httptest.NewRequest(http.MethodPost, "/oauth/complete", strings.NewReader(string(completeBody))))
	if completeRec.Code != http.StatusOK {
		t.Fatalf("complete failed: %d %s", completeRec.Code, completeRec.Body.String())
	}
	if proxyHits.Load() == 0 {
		t.Fatalf("expected OAuth token exchange to go through proxy px-oauth, proxyHits=0 directHits=%d", directHits.Load())
	}
	if directHits.Load() != 0 {
		t.Fatalf("expected OAuth token exchange NOT to bypass proxy directly, directHits=%d", directHits.Load())
	}
}
