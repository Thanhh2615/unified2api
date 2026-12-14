package openrouter

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"unified2api/internal/freekit"
	"unified2api/internal/hub"
	"unified2api/internal/security"
)

func TestOAuthStartRejectsOversizedBody(t *testing.T) {
	// handleStart never dereferences rt, so a nil runtime keeps this test focused
	// on body-cap semantics instead of provider bootstrapping.
	mgr := newOAuthManager("http://127.0.0.1:1", nil)
	mux := http.NewServeMux()
	mgr.mountRoutes(mux, hub.AdminDeps{})

	oversized := strings.Repeat("a", maxOAuthBodyBytes+1)
	startRec := httptest.NewRecorder()
	mux.ServeHTTP(startRec, httptest.NewRequest(http.MethodPost, "/oauth/start", strings.NewReader(oversized)))

	if startRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("POST /oauth/start with oversized body = %d, want 413: %s", startRec.Code, startRec.Body.String())
	}
	if !strings.Contains(startRec.Body.String(), `"payload_too_large"`) {
		t.Fatalf("oversized body error code = %s, want payload_too_large", startRec.Body.String())
	}

	mgr.mu.Lock()
	pending, status := len(mgr.pending), mgr.status
	mgr.mu.Unlock()
	if pending != 0 || status != "idle" {
		t.Fatalf("oversized body must not create an OAuth session: pending=%d status=%q", pending, status)
	}

	// Empty bodies keep working after the cap is enforced.
	emptyRec := httptest.NewRecorder()
	mux.ServeHTTP(emptyRec, httptest.NewRequest(http.MethodPost, "/oauth/start", nil))
	if emptyRec.Code != http.StatusOK {
		t.Fatalf("POST /oauth/start with empty body = %d, want 200: %s", emptyRec.Code, emptyRec.Body.String())
	}
}

// TestOAuthStartRestrictsCallbackHost pins L-1: a caller-supplied callback_url
// must stay on loopback, so an authorization code can never be delivered to an
// attacker-controlled host.
func TestOAuthStartRestrictsCallbackHost(t *testing.T) {
	mgr := newOAuthManager("http://127.0.0.1:1", nil)
	mux := http.NewServeMux()
	mgr.mountRoutes(mux, hub.AdminDeps{})
	start := func(body string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/oauth/start", strings.NewReader(body)))
		return rec
	}

	for _, host := range []string{"127.0.0.1:8081", "localhost:8081", "[::1]:8081"} {
		rec := start(`{"callback_url":"http://` + host + `/oauth/openrouter/callback"}`)
		if rec.Code != http.StatusOK {
			t.Fatalf("loopback callback %q = %d: %s, want 200", host, rec.Code, rec.Body.String())
		}
	}

	for _, target := range []string{
		"https://evil.example.com/oauth/openrouter/callback",
		"http://127.0.0.1.evil.example.com/callback",
		"http://localhost@evil.example.com/callback",
		"http://10.0.0.5:8081/callback",
	} {
		rec := start(`{"callback_url":"` + target + `"}`)
		if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid_callback") {
			t.Fatalf("external callback %q = %d: %s, want 400 invalid_callback", target, rec.Code, rec.Body.String())
		}
	}

	mgr.mu.Lock()
	pending := len(mgr.pending)
	mgr.mu.Unlock()
	if pending == 0 {
		t.Fatal("a loopback start should have created a pending OAuth session")
	}
}

// TestOAuthCompleteRejectsStateReplay pins single-use state: the first exchange
// consumes the state even when the exchange itself fails, so a replay is refused.
func TestOAuthCompleteRejectsStateReplay(t *testing.T) {
	dir := t.TempDir()
	redactor := security.NewRedactor()
	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: dir,
			Auth:    hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{"openrouter": {Enabled: true, Config: json.RawMessage(`{}`)}},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	sharedHub, err := freekit.NewSharedHub(nil, freekit.DefaultResilienceConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer sharedHub.Close()

	provider, err := NewProviderWithOptions(store, sharedHub, func() {}, Options{AuthBaseURL: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	defer provider.Shutdown(context.Background())

	mgr := provider.oauth
	mux := http.NewServeMux()
	mgr.mountRoutes(mux, hub.AdminDeps{})

	startRec := httptest.NewRecorder()
	mux.ServeHTTP(startRec, httptest.NewRequest(http.MethodPost, "/oauth/start", nil))
	if startRec.Code != http.StatusOK {
		t.Fatalf("POST /oauth/start = %d: %s", startRec.Code, startRec.Body.String())
	}
	mgr.mu.Lock()
	state := mgr.lastState
	mgr.mu.Unlock()
	if state == "" {
		t.Fatal("expected a pending OAuth state")
	}

	complete := func() *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		body := `{"code":"code-1","state":"` + state + `"}`
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/oauth/complete", strings.NewReader(body)))
		return rec
	}
	if first := complete(); first.Code == http.StatusOK {
		t.Fatalf("first exchange unexpectedly succeeded: %s", first.Body.String())
	}
	replay := complete()
	if replay.Code != http.StatusForbidden || !strings.Contains(replay.Body.String(), "invalid_state") {
		t.Fatalf("state replay = %d: %s, want 403 invalid_state", replay.Code, replay.Body.String())
	}
}

func TestOAuthStartValidatesDefaultLoopbackHost(t *testing.T) {
	mgr := newOAuthManager("http://127.0.0.1:1", nil)
	mux := http.NewServeMux()
	mgr.mountRoutes(mux, hub.AdminDeps{})

	parseCallback := func(t *testing.T, req *http.Request) *url.URL {
		t.Helper()
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("POST /oauth/start = %d: %s", rec.Code, rec.Body.String())
		}
		var payload struct {
			AuthURL string `json:"auth_url"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatal(err)
		}
		authU, err := url.Parse(payload.AuthURL)
		if err != nil {
			t.Fatal(err)
		}
		cbU, err := url.Parse(authU.Query().Get("callback_url"))
		if err != nil {
			t.Fatal(err)
		}
		return cbU
	}

	// Untrusted Host / X-Forwarded-Proto must fall back to default loopback 127.0.0.1:8081.
	spoofed := httptest.NewRequest(http.MethodPost, "/oauth/start", strings.NewReader(`{}`))
	spoofed.Host = "evil.example.com:8443"
	spoofed.Header.Set("X-Forwarded-Proto", "https")
	cbSpoofed := parseCallback(t, spoofed)
	if cbSpoofed.Scheme != "http" || cbSpoofed.Host != "127.0.0.1:8081" {
		t.Fatalf("spoofed Host callback_url = %q, want http://127.0.0.1:8081/...", cbSpoofed.String())
	}

	userinfoSpoofed := httptest.NewRequest(http.MethodPost, "/oauth/start", strings.NewReader(`{}`))
	userinfoSpoofed.Host = "127.0.0.1@evil.example.com"
	cbUserinfo := parseCallback(t, userinfoSpoofed)
	if cbUserinfo.Host != "127.0.0.1:8081" {
		t.Fatalf("userinfo Host callback_url = %q, want 127.0.0.1:8081", cbUserinfo.String())
	}

	// Valid loopback Host is preserved.
	local := httptest.NewRequest(http.MethodPost, "/oauth/start", strings.NewReader(`{}`))
	local.Host = "localhost:9090"
	cbLocal := parseCallback(t, local)
	if cbLocal.Host != "localhost:9090" {
		t.Fatalf("loopback Host callback_url = %q, want localhost:9090", cbLocal.String())
	}
}
