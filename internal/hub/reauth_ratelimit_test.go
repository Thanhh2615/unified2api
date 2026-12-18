package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"unified2api/internal/security"
)

type reauthTestProvider struct {
	*mockGatewayProvider
}

func (p *reauthTestProvider) AdminHandler(deps AdminDeps) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /accounts/export", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Password string `json:"password"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		if deps.VerifyPassword == nil || !deps.VerifyPassword(body.Password) {
			writeAuthError(w, http.StatusForbidden, "invalid_credentials", "invalid admin password")
			return
		}
		writeAuthJSON(w, http.StatusOK, map[string]any{"accounts": []any{}})
	})
	return mux
}

func TestHubReauthDoesNotLockOutAfterRepeatedFailures(t *testing.T) {
	const adminPass = "correct-horse-battery-99"
	dir := t.TempDir()
	store, err := SaveInitialConfig(filepath.Join(dir, "config.json"), RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir: dir,
			Auth:    AuthConfig{Username: "admin", Password: adminPass, SessionTTLMinutes: 60},
			SharedPool: &SharedPoolConfig{
				Proxies: []SharedProxyConfig{{ID: "px-1", Name: "Proxy 1", URL: "http://u:secret@127.0.0.1:8080", Enabled: true}},
			},
			APIKeys: []APIKeyRecord{{ID: "key-1", Name: "Key 1", Key: "u2a-secret-key-1234", Enabled: true}},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}

	reg := NewRegistry()
	prov := &reauthTestProvider{mockGatewayProvider: &mockGatewayProvider{id: "codebuddy", name: "CodeBuddy", enabled: true}}
	if err := reg.Register(prov); err != nil {
		t.Fatal(err)
	}

	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Pool:     &stubPoolBackend{},
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginReauthTestAdmin(t, h, adminPass)

	post := func(target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, target, strings.NewReader(body))
		req.AddCookie(cookie)
		req.Header.Set("X-CSRF-Token", csrf)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}
	put := func(target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPut, target, strings.NewReader(body))
		req.AddCookie(cookie)
		req.Header.Set("X-CSRF-Token", csrf)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// 1. Repeated wrong password attempts (>5) across Hub + provider re-auth endpoints MUST NEVER return 429.
	attempts := []struct {
		fn   func(string, string) *httptest.ResponseRecorder
		path string
		body string
		want int
	}{
		{post, "/api/hub/api-keys/key-1/reveal", `{"password":"wrong-1"}`, http.StatusForbidden},
		{post, "/api/hub/pool/proxies/reveal", `{"password":"wrong-2","ids":["px-1"]}`, http.StatusForbidden},
		{post, "/api/hub/data/export", `{"password":"wrong-3"}`, http.StatusUnauthorized},
		{put, "/api/hub/account", `{"current_password":"wrong-4","username":"admin2"}`, http.StatusUnauthorized},
		{post, "/api/providers/codebuddy/accounts/export", `{"password":"wrong-5"}`, http.StatusForbidden},
		{put, "/api/hub/auth/reveal-policy", `{"password":"wrong-6","require_reauth_for_reveal":false}`, http.StatusForbidden},
		{post, "/api/hub/api-keys/key-1/reveal", `{"password":"wrong-7"}`, http.StatusForbidden},
	}
	for i, tc := range attempts {
		rec := tc.fn(tc.path, tc.body)
		if rec.Code != tc.want {
			t.Fatalf("wrong attempt %d (%s) status=%d, want %d: %s", i+1, tc.path, rec.Code, tc.want, rec.Body.String())
		}
	}

	// 2. Subsequent valid password requests MUST immediately succeed across Hub and provider endpoints.
	okKey := post("/api/hub/api-keys/key-1/reveal", `{"password":"`+adminPass+`"}`)
	if okKey.Code != http.StatusOK || !strings.Contains(okKey.Body.String(), "u2a-secret-key-1234") {
		t.Fatalf("valid password /api-keys/reveal after repeated failures: status=%d body=%s", okKey.Code, okKey.Body.String())
	}
	okExport := post("/api/hub/data/export", `{"password":"`+adminPass+`"}`)
	if okExport.Code != http.StatusOK {
		t.Fatalf("valid password /data/export after repeated failures: status=%d body=%s", okExport.Code, okExport.Body.String())
	}
	okProv := post("/api/providers/codebuddy/accounts/export", `{"password":"`+adminPass+`"}`)
	if okProv.Code != http.StatusOK {
		t.Fatalf("valid password provider export after repeated failures: status=%d body=%s", okProv.Code, okProv.Body.String())
	}
}

func loginReauthTestAdmin(t *testing.T, h http.Handler, password string) (*http.Cookie, string) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"`+password+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || payload.CSRFToken == "" {
		t.Fatal("missing session cookie or CSRF token")
	}
	return cookies[0], payload.CSRFToken
}

func TestHubReauthConcurrentBurstNoLockout(t *testing.T) {
	const adminPass = "concurrent-burst-admin-pass-77"
	dir := t.TempDir()
	store, err := SaveInitialConfig(filepath.Join(dir, "config.json"), RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir: dir,
			Auth:    AuthConfig{Username: "admin", Password: adminPass, SessionTTLMinutes: 60},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	auth := NewAuthManager(store, nil)
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: NewRegistry(),
		Auth:     auth,
		Keys:     NewKeyStore(store),
	})
	if err != nil {
		t.Fatal(err)
	}
	h := srv.Handler()
	cookie, csrf := loginReauthTestAdmin(t, h, adminPass)

	const totalGoroutines = 20
	start := make(chan struct{})
	var (
		wg       sync.WaitGroup
		got403   atomic.Int32
		got429   atomic.Int32
		gotOther atomic.Int32
	)
	for i := 0; i < totalGoroutines; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			body := `{"password":"wrong-burst-password","require_reauth_for_reveal":false}`
			req := httptest.NewRequest(http.MethodPut, "/api/hub/auth/reveal-policy", strings.NewReader(body))
			req.AddCookie(cookie)
			req.Header.Set("X-CSRF-Token", csrf)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, req)
			switch rec.Code {
			case http.StatusForbidden:
				got403.Add(1)
			case http.StatusTooManyRequests:
				got429.Add(1)
			default:
				gotOther.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()

	if gotOther.Load() != 0 || got429.Load() != 0 || got403.Load() != totalGoroutines {
		t.Fatalf("expected all %d wrong attempts to return 403 with zero 429, got 403=%d 429=%d other=%d", totalGoroutines, got403.Load(), got429.Load(), gotOther.Load())
	}

	req := httptest.NewRequest(http.MethodPut, "/api/hub/auth/reveal-policy", strings.NewReader(`{"password":"`+adminPass+`","require_reauth_for_reveal":false}`))
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid password after concurrent burst status=%d body=%s, want 200", rec.Code, rec.Body.String())
	}
}

func TestAuthManagerVerifyAdminPasswordContextCancelAndLoginIsolation(t *testing.T) {
	const adminPass = "isolation-check-admin-pass-88"
	store := seedConfig(t, RootConfig{
		Hub: HubConfig{
			Auth: AuthConfig{Username: "admin", Password: adminPass, SessionTTLMinutes: 60},
		},
	})
	auth := NewAuthManager(store, nil)

	// Fill all verifySlots to simulate saturated re-auth concurrency.
	for i := 0; i < cap(auth.verifySlots); i++ {
		auth.verifySlots <- struct{}{}
	}
	defer func() {
		for i := 0; i < cap(auth.verifySlots); i++ {
			<-auth.verifySlots
		}
	}()

	// 1. A canceled context MUST return false immediately instead of blocking on verifySlots.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if auth.VerifyAdminPasswordContext(ctx, adminPass) {
		t.Fatal("VerifyAdminPasswordContext succeeded with canceled context while verifySlots saturated")
	}

	// 2. Saturated verifySlots MUST NOT starve HandleLogin (which uses its own argonSlots).
	req := httptest.NewRequest(http.MethodPost, "http://hub.test/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"`+adminPass+`"}`))
	rec := httptest.NewRecorder()
	auth.HandleLogin(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("HandleLogin starved by saturated verifySlots: status=%d body=%s", rec.Code, rec.Body.String())
	}
}
