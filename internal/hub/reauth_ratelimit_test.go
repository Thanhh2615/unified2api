package hub

import (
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
	verifyFn func(string) bool
}

func (p *reauthTestProvider) AdminHandler(deps AdminDeps) http.Handler {
	p.verifyFn = deps.VerifyPassword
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

func TestHubReauthRateLimitSharedAcrossRoutes(t *testing.T) {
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

	// 1. Wrong attempts below threshold followed by valid password MUST succeed (resets streak).
	for i := 0; i < 2; i++ {
		rec := post("/api/hub/api-keys/key-1/reveal", `{"password":"wrong-password"}`)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("pre-threshold wrong attempt %d status=%d, want 403", i+1, rec.Code)
		}
	}
	okRec := post("/api/hub/api-keys/key-1/reveal", `{"password":"`+adminPass+`"}`)
	if okRec.Code != http.StatusOK || !strings.Contains(okRec.Body.String(), "u2a-secret-key-1234") {
		t.Fatalf("valid password before threshold failed: status=%d body=%s", okRec.Code, okRec.Body.String())
	}

	// 2. Five wrong password attempts spread across Hub + provider re-auth endpoints exhaust the shared budget.
	attempts := []struct {
		fn     func(string, string) *httptest.ResponseRecorder
		path   string
		body   string
		wantIn []int
	}{
		{post, "/api/hub/api-keys/key-1/reveal", `{"password":"wrong-1"}`, []int{403}},
		{post, "/api/hub/pool/proxies/reveal", `{"password":"wrong-2","ids":["px-1"]}`, []int{403}},
		{post, "/api/hub/data/export", `{"password":"wrong-3"}`, []int{401}},
		{put, "/api/hub/account", `{"current_password":"wrong-4","username":"admin2"}`, []int{401}},
		{post, "/api/providers/codebuddy/accounts/export", `{"password":"wrong-5"}`, []int{403}},
	}
	for i, tc := range attempts {
		rec := tc.fn(tc.path, tc.body)
		if rec.Code != tc.wantIn[0] {
			t.Fatalf("wrong attempt %d (%s) status=%d, want %d: %s", i+1, tc.path, rec.Code, tc.wantIn[0], rec.Body.String())
		}
	}

	// 3. Sixth attempt across another route MUST return 429 Too Many Requests even with the RIGHT password.
	lockedExport := post("/api/hub/data/export", `{"password":"`+adminPass+`"}`)
	if lockedExport.Code != http.StatusTooManyRequests || !strings.Contains(lockedExport.Body.String(), "rate_limited") {
		t.Fatalf("6th attempt /data/export status=%d body=%s, want 429 rate_limited", lockedExport.Code, lockedExport.Body.String())
	}
	if lockedExport.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429 re-auth rate limit response")
	}
	if strings.Contains(lockedExport.Body.String(), adminPass) {
		t.Fatalf("rate limit response leaked admin password")
	}

	// 4. Provider re-auth endpoint MUST also reject with 429 on locked budget.
	lockedProv := post("/api/providers/codebuddy/accounts/export", `{"password":"`+adminPass+`"}`)
	if lockedProv.Code != http.StatusTooManyRequests || !strings.Contains(lockedProv.Body.String(), "rate_limited") {
		t.Fatalf("locked provider export status=%d body=%s, want 429 rate_limited", lockedProv.Code, lockedProv.Body.String())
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

func TestHubReauthRateLimitConcurrentBurst(t *testing.T) {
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
		badRetry atomic.Int32
	)
	for i := 0; i < totalGoroutines; i++ {
		wg.Add(1)
		go func(idx int) {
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
				if !strings.Contains(rec.Body.String(), "rate_limited") || rec.Header().Get("Retry-After") == "" {
					badRetry.Add(1)
				}
			default:
				gotOther.Add(1)
			}
		}(i)
	}
	close(start)
	wg.Wait()

	if gotOther.Load() != 0 {
		t.Fatalf("unexpected status codes in burst: other=%d (403=%d 429=%d)", gotOther.Load(), got403.Load(), got429.Load())
	}
	if got403.Load() > maxReauthFailures {
		t.Fatalf("TOCTOU leak: %d wrong-password attempts reached Argon2id (403), max allowed=%d (429=%d)", got403.Load(), maxReauthFailures, got429.Load())
	}
	if got403.Load() != maxReauthFailures || got429.Load() != totalGoroutines-maxReauthFailures {
		t.Fatalf("expected exactly %d 403 and %d 429 responses, got 403=%d 429=%d", maxReauthFailures, totalGoroutines-maxReauthFailures, got403.Load(), got429.Load())
	}
	if badRetry.Load() != 0 {
		t.Fatalf("%d rate-limited responses lacked rate_limited error code or Retry-After header", badRetry.Load())
	}
	auth.mu.Lock()
	inFlight := auth.reauthInFlight
	auth.mu.Unlock()
	if inFlight != 0 {
		t.Fatalf("reauthInFlight leaked: got %d, want 0", inFlight)
	}
}
