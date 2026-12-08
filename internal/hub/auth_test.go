package hub

import (
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestAuthSessionCSRFAndPasswordChange(t *testing.T) {
	store := seedConfig(t, RootConfig{Hub: HubConfig{Auth: AuthConfig{Password: "initial-test-password"}}})
	auth := NewAuthManager(store, nil)
	login := httptest.NewRequest(http.MethodPost, "https://hub.test/login", strings.NewReader(`{"username":"admin","password":"initial-test-password"}`))
	login.TLS = &tls.ConnectionState{}
	response := httptest.NewRecorder()
	auth.HandleLogin(response, login)
	cookies := response.Result().Cookies()
	if response.Code != http.StatusOK || len(cookies) != 1 {
		t.Fatalf("login status %d; cookies %d", response.Code, len(cookies))
	}
	cookie := cookies[0]
	if cookie.Name != AdminCookieName || cookie.Path != "/" || !cookie.HttpOnly || !cookie.Secure || cookie.SameSite != http.SameSiteStrictMode {
		t.Fatal("missing session cookie security attributes")
	}
	var payload struct {
		Username string `json:"username"`
		CSRF     string `json:"csrf_token"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &payload); err != nil || payload.Username != "admin" || payload.CSRF == "" {
		t.Fatal("missing login response fields")
	}
	request := httptest.NewRequest(http.MethodPost, "https://hub.test/action", nil)
	request.AddCookie(cookie)
	request.Header.Set("X-CSRF-Token", payload.CSRF)
	handler := auth.RequireAuth(auth.RequireCSRF(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	for _, tc := range []struct {
		origin string
		code   int
	}{
		{"https://foreign.test", 403}, {"https://hub.test", 204},
	} {
		request.Header.Set("Origin", tc.origin)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != tc.code {
			t.Fatalf("origin %s: status %d, want %d", tc.origin, response.Code, tc.code)
		}
	}
	request.Header.Del("X-CSRF-Token")
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 403 {
		t.Fatalf("missing CSRF token: %d", response.Code)
	}
	if _, err := store.UpdateHub(func(cfg *HubConfig) error { cfg.Auth.Password = "replacement-test-password"; return nil }); err != nil {
		t.Fatal(err)
	}
	response = httptest.NewRecorder()
	handler.ServeHTTP(response, request)
	if response.Code != 401 || !strings.Contains(response.Body.String(), "authentication_required") {
		t.Fatalf("old session status %d", response.Code)
	}
	if !auth.VerifyAdminPassword("replacement-test-password") || auth.VerifyAdminPassword("initial-test-password") {
		t.Fatal("password verification does not reflect current config")
	}
}

func TestAuthLogoutExpiryAndInvalidateAll(t *testing.T) {
	store := seedConfig(t, RootConfig{Hub: HubConfig{Auth: AuthConfig{Password: "initial-test-password"}}})
	auth := NewAuthManager(store, nil)
	newRequest := func() (*http.Request, string) {
		t.Helper()
		token, _, err := auth.createSession(store.authConfig(), auth.generation)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest("POST", "http://hub.test/logout", nil)
		req.AddCookie(&http.Cookie{Name: AdminCookieName, Value: token})
		return req, token
	}
	req, _ := newRequest()
	w := httptest.NewRecorder()
	auth.HandleLogout(w, req)
	cookies := w.Result().Cookies()
	if w.Code != 204 || len(cookies) != 1 || cookies[0].MaxAge != -1 {
		t.Fatal("logout did not clear cookie")
	}
	if _, ok := auth.SessionFromRequest(req); ok {
		t.Fatal("logged-out session remained valid")
	}
	req, token := newRequest()
	hash := sha256.Sum256([]byte(token))
	session := auth.sessions[hash]
	session.ExpiresAt = time.Now().Add(-time.Second)
	auth.sessions[hash] = session
	if _, ok := auth.SessionFromRequest(req); ok {
		t.Fatal("expired session remained valid")
	}
	req, _ = newRequest()
	auth.InvalidateAll()
	if _, ok := auth.SessionFromRequest(req); ok {
		t.Fatal("invalidated session remained valid")
	}
}

func TestAuthLoginStrictBodyAndDirectPeerLimit(t *testing.T) {
	auth := NewAuthManager(seedConfig(t, RootConfig{}), nil)
	send := func(method, body, peer, forwarded string) int {
		req := httptest.NewRequest(method, "http://hub.test/login", strings.NewReader(body))
		req.RemoteAddr = peer
		req.Header.Set("X-Forwarded-For", forwarded)
		w := httptest.NewRecorder()
		auth.HandleLogin(w, req)
		return w.Code
	}
	for _, body := range []string{
		`{"username":"admin","password":"wrong","extra":true}`,
		`{"username":"admin","USERNAME":"admin","password":"wrong"}`, `{} {}`,
	} {
		if got := send("POST", body, "192.0.2.1:1", ""); got != 400 {
			t.Fatalf("invalid payload status %d", got)
		}
	}
	if got := send("POST", strings.Repeat(" ", 65537), "192.0.2.2:1", ""); got != 413 {
		t.Fatalf("oversized payload status %d", got)
	}
	if got := send("GET", "", "192.0.2.3:1", ""); got != 405 {
		t.Fatalf("invalid method status %d", got)
	}
	for i := 0; i < 6; i++ {
		want := 401
		if i == 5 {
			want = 429
		}
		got := send("POST", `{"username":"admin","password":"wrong"}`, "192.0.2.4:80", string(rune('a'+i)))
		if got != want {
			t.Fatalf("attempt %d: status %d, want %d", i+1, got, want)
		}
	}
	if got := send("POST", `{"username":"admin","password":"wrong"}`, "192.0.2.5:81", ""); got != 401 {
		t.Fatalf("different peer status %d", got)
	}
}
