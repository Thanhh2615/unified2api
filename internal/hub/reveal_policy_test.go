package hub_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"unified2api/internal/freekit"
	"unified2api/internal/hub"
	"unified2api/internal/providers/chatgpt"
	"unified2api/internal/providers/claude"
	clauderepo "unified2api/internal/providers/claude/repository"
	"unified2api/internal/providers/cmdcode"
	"unified2api/internal/providers/codebuddy"
	"unified2api/internal/providers/opencode"
	"unified2api/internal/security"
)

func testBoolPtr(v bool) *bool { return &v }

func makeTestChatGPTJWT(email, plan, userID, accountID string, exp int64) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims := map[string]any{
		"exp":       exp,
		"client_id": "app_2SKx67EdpoN0G6j64rFvigXD",
		"https://api.openai.com/profile": map[string]any{
			"email": email,
		},
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_plan_type":  plan,
			"chatgpt_user_id":    userID,
			"chatgpt_account_id": accountID,
		},
	}
	raw, _ := json.Marshal(claims)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return header + "." + payload + ".sig"
}

type noopFreeKitExecutor struct{}

func (noopFreeKitExecutor) Send(_ context.Context, _ *http.Client, _ string, _ freekit.KeyConfig, _ *freekit.ChatRequest) (*freekit.SendResult, error) {
	return &freekit.SendResult{StatusCode: http.StatusOK}, nil
}

func (noopFreeKitExecutor) FetchModels(_ context.Context, _ *http.Client, _ string, _ freekit.KeyConfig) ([]freekit.ModelEntry, error) {
	return nil, nil
}

type revealPolicyTestHarness struct {
	store  *hub.ConfigStore
	auth   *hub.AuthManager
	mirror *hub.MirrorBroker
	srv    *hub.AdminServer
	h      http.Handler
	cookie *http.Cookie
	csrf   string
}

func newRevealPolicyTestHarness(t *testing.T, adminPass string, extraProviders ...hub.Provider) *revealPolicyTestHarness {
	t.Helper()
	dir := t.TempDir()
	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: dir,
			Auth:    hub.AuthConfig{Username: "admin", Password: adminPass, SessionTTLMinutes: 60},
			SharedPool: &hub.SharedPoolConfig{
				Proxies: []hub.SharedProxyConfig{
					{ID: "px-1", Name: "Proxy 1", URL: "http://proxyuser:proxysecret99@127.0.0.1:8080", Enabled: true},
				},
			},
			APIKeys: []hub.APIKeyRecord{
				{ID: "key-1", Name: "Key 1", Key: "u2a-reveal-policy-secret-key-1234", Enabled: true},
			},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}
	return newRevealPolicyTestHarnessFromStore(t, store, adminPass, extraProviders...)
}

func newRevealPolicyTestHarnessFromStore(t *testing.T, store *hub.ConfigStore, adminPass string, extraProviders ...hub.Provider) *revealPolicyTestHarness {
	t.Helper()
	reg := hub.NewRegistry()
	for _, p := range extraProviders {
		if err := reg.Register(p); err != nil {
			t.Fatalf("Register(%s): %v", p.ID(), err)
		}
	}
	auth := hub.NewAuthManager(store, nil)
	mirror := hub.NewMirrorBroker(auth.VerifyAdminPassword)
	srv, err := hub.NewAdminServer(hub.AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     auth,
		Keys:     hub.NewKeyStore(store),
		Mirror:   mirror,
	})
	if err != nil {
		t.Fatalf("NewAdminServer: %v", err)
	}
	h := srv.Handler()
	cookie, csrf, _ := loginRevealTestAdmin(t, h, adminPass)
	return &revealPolicyTestHarness{
		store:  store,
		auth:   auth,
		mirror: mirror,
		srv:    srv,
		h:      h,
		cookie: cookie,
		csrf:   csrf,
	}
}

func loginRevealTestAdmin(t *testing.T, h http.Handler, password string) (*http.Cookie, string, map[string]any) {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"`+password+`"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
	}
	var payload map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	csrf, _ := payload["csrf_token"].(string)
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 || csrf == "" {
		t.Fatal("missing session cookie or CSRF token")
	}
	return cookies[0], csrf, payload
}

func (th *revealPolicyTestHarness) do(method, path, body string, withCSRF bool) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.AddCookie(th.cookie)
	if withCSRF {
		req.Header.Set("X-CSRF-Token", th.csrf)
	}
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	th.h.ServeHTTP(rec, req)
	return rec
}

func TestRevealPolicy_DefaultTrueAndBackwardCompat(t *testing.T) {
	const adminPass = "backward-compat-admin-pass-11"
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	// Existing config.json completely omitting require_reauth_for_reveal.
	legacyJSON := `{"version":1,"hub":{"data_dir":` + mustJSON(t, dir) + `,"auth":{"username":"admin","password":` + mustJSON(t, adminPass) + `,"session_ttl_minutes":60}}}`
	if err := os.WriteFile(cfgPath, []byte(legacyJSON), 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}
	store, err := hub.NewConfigStore(cfgPath, security.NewRedactor())
	if err != nil {
		t.Fatalf("NewConfigStore: %v", err)
	}
	if !store.RequireReauthForReveal() {
		t.Fatal("expected omitted require_reauth_for_reveal to default to true")
	}
	if !store.Snapshot().Hub.Auth.RequireReauthForRevealEnabled() {
		t.Fatal("expected AuthConfig.RequireReauthForRevealEnabled() to default to true")
	}

	th := newRevealPolicyTestHarnessFromStore(t, store, adminPass)

	// Login response must include require_reauth_for_reveal: true.
	_, _, loginBody := loginRevealTestAdmin(t, th.h, adminPass)
	if got, ok := loginBody["require_reauth_for_reveal"].(bool); !ok || !got {
		t.Fatalf("login require_reauth_for_reveal = %#v, want true", loginBody["require_reauth_for_reveal"])
	}

	// GET /api/hub/auth/session must include require_reauth_for_reveal: true.
	sessRec := th.do(http.MethodGet, "/api/hub/auth/session", "", false)
	if sessRec.Code != http.StatusOK {
		t.Fatalf("GET /api/hub/auth/session = %d body=%s", sessRec.Code, sessRec.Body.String())
	}
	var sessBody map[string]any
	if err := json.Unmarshal(sessRec.Body.Bytes(), &sessBody); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if got, ok := sessBody["require_reauth_for_reveal"].(bool); !ok || !got {
		t.Fatalf("session require_reauth_for_reveal = %#v, want true", sessBody["require_reauth_for_reveal"])
	}

	// GET /api/hub/settings must include require_reauth_for_reveal: true.
	settingsRec := th.do(http.MethodGet, "/api/hub/settings", "", false)
	if settingsRec.Code != http.StatusOK {
		t.Fatalf("GET /api/hub/settings = %d body=%s", settingsRec.Code, settingsRec.Body.String())
	}
	var settingsBody map[string]any
	if err := json.Unmarshal(settingsRec.Body.Bytes(), &settingsBody); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if got, ok := settingsBody["require_reauth_for_reveal"].(bool); !ok || !got {
		t.Fatalf("settings require_reauth_for_reveal = %#v, want true", settingsBody["require_reauth_for_reveal"])
	}

	// PUT /api/hub/settings MUST reject require_reauth_for_reveal via DisallowUnknownFields (400).
	putSettingsRec := th.do(http.MethodPut, "/api/hub/settings", `{"require_reauth_for_reveal":false}`, true)
	if putSettingsRec.Code != http.StatusBadRequest {
		t.Fatalf("PUT /api/hub/settings with require_reauth_for_reveal = %d body=%s, want 400", putSettingsRec.Code, putSettingsRec.Body.String())
	}
	if !store.RequireReauthForReveal() {
		t.Fatal("rejected PUT /api/hub/settings unexpectedly changed require_reauth_for_reveal")
	}
}

func TestRevealPolicy_ToggleRequiresAdminPasswordBothDirections(t *testing.T) {
	const adminPass = "toggle-policy-admin-pass-22"
	th := newRevealPolicyTestHarness(t, adminPass)

	// Missing CSRF token -> 403.
	if rec := th.do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"password":"`+adminPass+`","require_reauth_for_reveal":false}`, false); rec.Code != http.StatusForbidden {
		t.Fatalf("PUT reveal-policy without CSRF = %d, want 403", rec.Code)
	}

	// Missing password or missing boolean -> 400.
	if rec := th.do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"require_reauth_for_reveal":false}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT reveal-policy missing password = %d, want 400", rec.Code)
	}
	if rec := th.do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"password":"`+adminPass+`"}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT reveal-policy missing boolean = %d, want 400", rec.Code)
	}

	// Wrong password turning OFF (true -> false) MUST return 403 (never 401) and keep policy true.
	badOff := th.do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"password":"wrong-password","require_reauth_for_reveal":false}`, true)
	if badOff.Code != http.StatusForbidden {
		t.Fatalf("PUT reveal-policy wrong password (true->false) = %d body=%s, want 403", badOff.Code, badOff.Body.String())
	}
	if !th.store.RequireReauthForReveal() {
		t.Fatal("policy changed despite wrong password")
	}

	// Valid password turning OFF (true -> false) MUST return 200, Cache-Control: no-store, persist to disk, and NOT invalidate session.
	okOff := th.do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"password":"`+adminPass+`","require_reauth_for_reveal":false}`, true)
	if okOff.Code != http.StatusOK {
		t.Fatalf("PUT reveal-policy valid password (true->false) = %d body=%s, want 200", okOff.Code, okOff.Body.String())
	}
	if cc := okOff.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("PUT reveal-policy Cache-Control = %q, want no-store", cc)
	}
	var offResp struct {
		RequireReauthForReveal bool `json:"require_reauth_for_reveal"`
	}
	if err := json.Unmarshal(okOff.Body.Bytes(), &offResp); err != nil || offResp.RequireReauthForReveal {
		t.Fatalf("unexpected true->false response: err=%v body=%s", err, okOff.Body.String())
	}
	if _, err := th.store.Reload(); err != nil {
		t.Fatalf("Reload after disable: %v", err)
	}
	if th.store.RequireReauthForReveal() {
		t.Fatal("disabled reveal policy did not persist across Reload")
	}

	// Session MUST still be valid and report require_reauth_for_reveal: false.
	sessOff := th.do(http.MethodGet, "/api/hub/auth/session", "", false)
	if sessOff.Code != http.StatusOK || !strings.Contains(sessOff.Body.String(), `"require_reauth_for_reveal":false`) {
		t.Fatalf("session invalidated or stale after disable: code=%d body=%s", sessOff.Code, sessOff.Body.String())
	}
	settingsOff := th.do(http.MethodGet, "/api/hub/settings", "", false)
	if settingsOff.Code != http.StatusOK || !strings.Contains(settingsOff.Body.String(), `"require_reauth_for_reveal":false`) {
		t.Fatalf("settings stale after disable: code=%d body=%s", settingsOff.Code, settingsOff.Body.String())
	}

	// Turning back ON (false -> true) ALSO requires admin password (400 empty, 403 wrong, NEVER 401).
	if rec := th.do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"password":"","require_reauth_for_reveal":true}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT reveal-policy empty password (false->true) = %d, want 400", rec.Code)
	}
	if rec := th.do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"password":"wrong-again","require_reauth_for_reveal":true}`, true); rec.Code != http.StatusForbidden {
		t.Fatalf("PUT reveal-policy wrong password (false->true) = %d, want 403", rec.Code)
	}
	if th.store.RequireReauthForReveal() {
		t.Fatal("policy re-enabled despite wrong password")
	}

	// Valid password turning ON (false -> true) succeeds and preserves session.
	okOn := th.do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"password":"`+adminPass+`","require_reauth_for_reveal":true}`, true)
	if okOn.Code != http.StatusOK || !strings.Contains(okOn.Body.String(), `"require_reauth_for_reveal":true`) {
		t.Fatalf("PUT reveal-policy valid password (false->true) = %d body=%s", okOn.Code, okOn.Body.String())
	}
	if _, err := th.store.Reload(); err != nil {
		t.Fatalf("Reload after re-enable: %v", err)
	}
	if !th.store.RequireReauthForReveal() {
		t.Fatal("re-enabled reveal policy did not persist across Reload")
	}
	sessOn := th.do(http.MethodGet, "/api/hub/auth/session", "", false)
	if sessOn.Code != http.StatusOK || !strings.Contains(sessOn.Body.String(), `"require_reauth_for_reveal":true`) {
		t.Fatalf("session invalidated or stale after re-enable: code=%d body=%s", sessOn.Code, sessOn.Body.String())
	}

	// Brute force rate limit MUST lock out after 5 failed attempts with 429 + Retry-After.
	for i := 0; i < 5; i++ {
		rec := th.do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"password":"brute-wrong-`+string(rune('a'+i))+`","require_reauth_for_reveal":false}`, true)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("brute force attempt %d = %d, want 403", i+1, rec.Code)
		}
	}
	locked := th.do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"password":"`+adminPass+`","require_reauth_for_reveal":false}`, true)
	if locked.Code != http.StatusTooManyRequests || !strings.Contains(locked.Body.String(), "rate_limited") {
		t.Fatalf("6th attempt after 5 failures = %d body=%s, want 429 rate_limited", locked.Code, locked.Body.String())
	}
	if locked.Header().Get("Retry-After") == "" {
		t.Fatal("expected Retry-After header on 429 rate_limited response")
	}
}

func TestRevealPolicy_GovernsHubKeyAndPoolProxyReveal(t *testing.T) {
	const adminPass = "hub-reveal-policy-admin-33"
	dir := t.TempDir()
	const ccKey = "cc_hub_e2e_reveal_secret_777"
	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: dir,
			Auth:    hub.AuthConfig{Username: "admin", Password: adminPass, SessionTTLMinutes: 60},
			SharedPool: &hub.SharedPoolConfig{
				Proxies: []hub.SharedProxyConfig{
					{ID: "px-1", Name: "Proxy 1", URL: "http://proxyuser:proxysecret99@127.0.0.1:8080", Enabled: true},
				},
			},
			APIKeys: []hub.APIKeyRecord{
				{ID: "key-1", Name: "Key 1", Key: "u2a-reveal-policy-secret-key-1234", Enabled: true},
			},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"cmdcode": {
				Enabled: false,
				Config:  json.RawMessage(`{"accounts":[{"name":"main","api_key":"` + ccKey + `","enabled":true}]}`),
			},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}
	ccProv, err := cmdcode.NewProvider(store, nil)
	if err != nil {
		t.Fatalf("cmdcode.NewProvider: %v", err)
	}
	t.Cleanup(func() { _ = ccProv.Shutdown(context.Background()) })

	th := newRevealPolicyTestHarnessFromStore(t, store, adminPass, ccProv)

	// Fetch cmdcode account ID for end-to-end provider route checks through AdminServer.
	listRec := th.do(http.MethodGet, "/api/providers/cmdcode/accounts", "", false)
	if listRec.Code != http.StatusOK {
		t.Fatalf("GET /api/providers/cmdcode/accounts = %d body=%s", listRec.Code, listRec.Body.String())
	}
	var ccListed struct {
		Accounts []struct {
			ID string `json:"id"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(listRec.Body.Bytes(), &ccListed); err != nil || len(ccListed.Accounts) != 1 {
		t.Fatalf("decode cmdcode accounts: err=%v body=%s", err, listRec.Body.String())
	}
	ccAcctID := ccListed.Accounts[0].ID

	// 1. Default policy (true): empty password fails 400, wrong password fails 403, valid succeeds 200.
	if rec := th.do(http.MethodPost, "/api/hub/api-keys/key-1/reveal", `{}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("key reveal required empty pass = %d, want 400", rec.Code)
	}
	if rec := th.do(http.MethodPost, "/api/hub/api-keys/key-1/reveal", `{"password":"wrong"}`, true); rec.Code != http.StatusForbidden {
		t.Fatalf("key reveal required wrong pass = %d, want 403", rec.Code)
	}
	if rec := th.do(http.MethodPost, "/api/hub/api-keys/key-1/reveal", `{"password":"`+adminPass+`"}`, true); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "u2a-reveal-policy-secret-key-1234") {
		t.Fatalf("key reveal required valid pass = %d body=%s", rec.Code, rec.Body.String())
	}

	if rec := th.do(http.MethodPost, "/api/hub/pool/proxies/reveal", `{"ids":["px-1"]}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("proxy reveal required empty pass = %d, want 400", rec.Code)
	}
	if rec := th.do(http.MethodPost, "/api/hub/pool/proxies/reveal", `{"password":"wrong","ids":["px-1"]}`, true); rec.Code != http.StatusForbidden {
		t.Fatalf("proxy reveal required wrong pass = %d, want 403", rec.Code)
	}
	if rec := th.do(http.MethodPost, "/api/hub/pool/proxies/reveal", `{"password":"`+adminPass+`","ids":["px-1"]}`, true); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "proxysecret99") {
		t.Fatalf("proxy reveal required valid pass = %d body=%s", rec.Code, rec.Body.String())
	}

	// 2. Disable policy via PUT /api/hub/auth/reveal-policy with valid password.
	if rec := th.do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"password":"`+adminPass+`","require_reauth_for_reveal":false}`, true); rec.Code != http.StatusOK {
		t.Fatalf("disable reveal policy failed: %d body=%s", rec.Code, rec.Body.String())
	}

	// 3. Disabled mode: empty password reveals Hub key & pool proxies with Cache-Control: no-store, while CSRF is STILL enforced.
	if rec := th.do(http.MethodPost, "/api/hub/api-keys/key-1/reveal", `{}`, false); rec.Code != http.StatusForbidden {
		t.Fatalf("key reveal without CSRF in disabled mode = %d, want 403", rec.Code)
	}
	keyRec := th.do(http.MethodPost, "/api/hub/api-keys/key-1/reveal", `{}`, true)
	if keyRec.Code != http.StatusOK || !strings.Contains(keyRec.Body.String(), "u2a-reveal-policy-secret-key-1234") {
		t.Fatalf("key reveal disabled mode = %d body=%s", keyRec.Code, keyRec.Body.String())
	}
	if cc := keyRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("key reveal Cache-Control = %q, want no-store", cc)
	}

	if rec := th.do(http.MethodPost, "/api/hub/pool/proxies/reveal", `{"ids":["px-1"]}`, false); rec.Code != http.StatusForbidden {
		t.Fatalf("proxy reveal without CSRF in disabled mode = %d, want 403", rec.Code)
	}
	pxRec := th.do(http.MethodPost, "/api/hub/pool/proxies/reveal", `{"ids":["px-1"]}`, true)
	if pxRec.Code != http.StatusOK || !strings.Contains(pxRec.Body.String(), "proxysecret99") {
		t.Fatalf("proxy reveal disabled mode = %d body=%s", pxRec.Code, pxRec.Body.String())
	}
	if cc := pxRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("proxy reveal Cache-Control = %q, want no-store", cc)
	}

	// 4. Always-protected routes MUST STILL enforce admin password even when reveal reauth is disabled.
	if rec := th.do(http.MethodPut, "/api/hub/account", `{"current_password":"","username":"newadmin"}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT /api/hub/account empty password in disabled mode = %d, want 400", rec.Code)
	}
	if rec := th.do(http.MethodPut, "/api/hub/account", `{"current_password":"wrong-1","username":"newadmin"}`, true); rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT /api/hub/account wrong password in disabled mode = %d, want 401", rec.Code)
	}
	if rec := th.do(http.MethodPost, "/api/hub/data/export", `{"password":""}`, true); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/hub/data/export empty password in disabled mode = %d, want 400", rec.Code)
	}
	if rec := th.do(http.MethodPost, "/api/hub/data/export", `{"password":"wrong-2"}`, true); rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /api/hub/data/export wrong password in disabled mode = %d, want 401", rec.Code)
	}
	// POST /api/hub/data/import multipart form with wrong password MUST still fail with 401.
	var mpBuf bytes.Buffer
	mw := multipart.NewWriter(&mpBuf)
	_ = mw.WriteField("password", "wrong-3")
	_ = mw.Close()
	impReq := httptest.NewRequest(http.MethodPost, "/api/hub/data/import", &mpBuf)
	impReq.Header.Set("Content-Type", mw.FormDataContentType())
	impReq.AddCookie(th.cookie)
	impReq.Header.Set("X-CSRF-Token", th.csrf)
	impRec := httptest.NewRecorder()
	th.h.ServeHTTP(impRec, impReq)
	if impRec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /api/hub/data/import wrong password in disabled mode = %d, want 401", impRec.Code)
	}
	// Mirror credential validation MUST remain password-protected.
	if th.mirror.ValidateCredential("") || th.mirror.ValidateCredential("wrong-4") {
		t.Fatal("mirror credential check accepted empty or wrong password while reveal policy is disabled")
	}

	// 5. Exhaust shared reauth rate-limit budget (we already spent 4 failures above; 1 more locks out).
	if rec := th.do(http.MethodPost, "/api/hub/data/export", `{"password":"wrong-5"}`, true); rec.Code != http.StatusUnauthorized {
		t.Fatalf("5th failure /data/export = %d, want 401", rec.Code)
	}
	if rec := th.do(http.MethodPost, "/api/hub/data/export", `{"password":"`+adminPass+`"}`, true); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected locked /data/export to return 429, got %d", rec.Code)
	}

	// Even during an unrelated reauth lockout, disabled reveal mode MUST NOT block Hub or provider reveal routes!
	if rec := th.do(http.MethodPost, "/api/hub/api-keys/key-1/reveal", `{}`, true); rec.Code != http.StatusOK {
		t.Fatalf("key reveal in disabled mode blocked by unrelated lockout: %d body=%s", rec.Code, rec.Body.String())
	}
	if rec := th.do(http.MethodPost, "/api/hub/pool/proxies/reveal", `{"ids":["px-1"]}`, true); rec.Code != http.StatusOK {
		t.Fatalf("proxy reveal in disabled mode blocked by unrelated lockout: %d body=%s", rec.Code, rec.Body.String())
	}
	provRec := th.do(http.MethodPost, "/api/providers/cmdcode/accounts/"+ccAcctID+"/reveal", `{}`, true)
	if provRec.Code != http.StatusOK || !strings.Contains(provRec.Body.String(), ccKey) {
		t.Fatalf("provider reveal in disabled mode blocked by unrelated lockout: %d body=%s", provRec.Code, provRec.Body.String())
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("json.Marshal: %v", err)
	}
	return string(b)
}

func TestAuthManager_VerifyPasswordSurvivesConcurrentConfigUpdate(t *testing.T) {
	const adminPass = "concurrent-admin-password-99"
	dir := t.TempDir()
	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: dir,
			Auth: hub.AuthConfig{
				Username:               "admin",
				Password:               adminPass,
				SessionTTLMinutes:      60,
				RequireReauthForReveal: testBoolPtr(true),
			},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	// Verify snapshot deep-clone isolation on RequireReauthForReveal *bool.
	snap := store.Snapshot()
	if snap.Hub.Auth.RequireReauthForReveal == nil || !*snap.Hub.Auth.RequireReauthForReveal {
		t.Fatalf("expected non-nil true RequireReauthForReveal in snapshot, got %v", snap.Hub.Auth.RequireReauthForReveal)
	}
	*snap.Hub.Auth.RequireReauthForReveal = false
	if !store.RequireReauthForReveal() {
		t.Fatal("mutating Snapshot().Hub.Auth.RequireReauthForReveal mutated ConfigStore state")
	}

	auth := hub.NewAuthManager(store, nil)

	// Hammer UpdateHub concurrently while Argon2id verification runs; each UpdateHub
	// deep-clones AuthConfig.RequireReauthForReveal into a new *bool address.
	stop := make(chan struct{})
	var updates atomic.Int64
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		toggle := false
		for {
			select {
			case <-stop:
				return
			default:
				toggle = !toggle
				_, _ = store.UpdateHub(func(cfg *hub.HubConfig) error {
					v := toggle
					cfg.Auth.RequireReauthForReveal = &v
					return nil
				})
				updates.Add(1)
				time.Sleep(2 * time.Millisecond)
			}
		}
	}()

	for i := 0; i < 6; i++ {
		ok, limited := auth.VerifyAdminPasswordChecked(adminPass)
		if !ok || limited {
			close(stop)
			wg.Wait()
			t.Fatalf("iteration %d: VerifyAdminPasswordChecked failed during concurrent UpdateHub (ok=%v, limited=%v, updates=%d)", i+1, ok, limited, updates.Load())
		}
	}
	close(stop)
	wg.Wait()
	if updates.Load() == 0 {
		t.Fatal("expected concurrent UpdateHub calls to execute during verification")
	}

	// Changing the actual password MUST still invalidate the old password.
	const newPass = "rotated-admin-password-42"
	if _, err := store.UpdateHub(func(cfg *hub.HubConfig) error {
		cfg.Auth.Password = newPass
		return nil
	}); err != nil {
		t.Fatalf("UpdateHub password change: %v", err)
	}
	if ok, _ := auth.VerifyAdminPasswordChecked(adminPass); ok {
		t.Fatal("old password should not verify after password rotation")
	}
	if ok, limited := auth.VerifyAdminPasswordChecked(newPass); !ok || limited {
		t.Fatalf("new password failed verification: ok=%v limited=%v", ok, limited)
	}
}

func TestRevealPolicy_GovernsProviderRevealAndExport(t *testing.T) {
	const adminPass = "provider-reveal-admin-pass-77"
	verifyOK := func(pw string) bool { return pw == adminPass }

	// Fail-closed helper sanity check.
	if !(hub.AdminDeps{}).ShouldRequireRevealReauth() {
		t.Fatal("AdminDeps.ShouldRequireRevealReauth must default fail-closed to true when callback is nil")
	}
	if (hub.AdminDeps{RequireReauthForReveal: func() bool { return false }}).ShouldRequireRevealReauth() {
		t.Fatal("AdminDeps.ShouldRequireRevealReauth returned true when callback returns false")
	}

	postJSON := func(h http.Handler, path, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	t.Run("freekit_reveal_and_export", func(t *testing.T) {
		spec, ok := freekit.DefaultSpec(freekit.ProviderNvidiaNIM)
		if !ok {
			t.Fatal("missing nvidia spec")
		}
		sh, err := freekit.NewSharedHub(nil, freekit.DefaultResilienceConfig())
		if err != nil {
			t.Fatalf("NewSharedHub: %v", err)
		}
		t.Cleanup(sh.Close)

		const rawKey = "nvapi-freekit-reveal-secret-999"
		keyID := security.Fingerprint(rawKey)
		rawCfg, _ := json.Marshal(map[string]any{
			"keys": []map[string]any{
				{"id": keyID, "name": "k1", "api_key": rawKey},
			},
		})
		rt, err := freekit.NewRuntime(freekit.RuntimeOptions{
			Spec:             spec,
			SharedHub:        sh,
			DataDir:          t.TempDir(),
			InitialRawConfig: rawCfg,
			Executor:         noopFreeKitExecutor{},
			Redactor:         security.NewRedactor(),
			IsEnabled:        func() bool { return false },
		})
		if err != nil {
			t.Fatalf("freekit.NewRuntime: %v", err)
		}
		t.Cleanup(func() { _ = rt.Shutdown(nil) })

		// 1. Nil callback -> fail-closed (requires password).
		hNil := rt.AdminHandler(hub.AdminDeps{VerifyPassword: verifyOK})
		if rec := postJSON(hNil, "/keys/"+keyID+"/reveal", `{}`); rec.Code != http.StatusForbidden {
			t.Fatalf("freekit reveal nil-cb empty pass = %d, want 403", rec.Code)
		}
		if rec := postJSON(hNil, "/keys/export", `{}`); rec.Code != http.StatusForbidden {
			t.Fatalf("freekit export nil-cb empty pass = %d, want 403", rec.Code)
		}

		// 2. Callback returns true -> enforces password.
		var required atomic.Bool
		required.Store(true)
		hDyn := rt.AdminHandler(hub.AdminDeps{
			VerifyPassword:         verifyOK,
			RequireReauthForReveal: required.Load,
		})
		if rec := postJSON(hDyn, "/keys/"+keyID+"/reveal", `{"password":"wrong"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("freekit reveal required wrong pass = %d, want 403", rec.Code)
		}
		if rec := postJSON(hDyn, "/keys/"+keyID+"/reveal", `{"password":"`+adminPass+`"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), rawKey) {
			t.Fatalf("freekit reveal required valid pass = %d body=%s", rec.Code, rec.Body.String())
		}

		// 3. Callback returns false -> bypasses password even with empty body / nil verifier.
		required.Store(false)
		for _, ep := range []string{"/keys/" + keyID + "/reveal", "/keys/export"} {
			rec := postJSON(hDyn, ep, `{}`)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), rawKey) {
				t.Fatalf("freekit %s disabled mode = %d body=%s", ep, rec.Code, rec.Body.String())
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("freekit %s Cache-Control = %q, want no-store", ep, cc)
			}
		}
	})

	t.Run("claude_export_empty_password_and_policy", func(t *testing.T) {
		dir := t.TempDir()
		store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
			Version: 1,
			Hub: hub.HubConfig{
				DataDir: dir,
				Auth:    hub.AuthConfig{Username: "admin", Password: adminPass},
			},
			Providers: map[hub.ProviderID]hub.ProviderEntry{
				"claude": {Enabled: false},
			},
		}, security.NewRedactor())
		if err != nil {
			t.Fatalf("SaveInitialConfig: %v", err)
		}
		prov, err := claude.NewProvider(store)
		if err != nil {
			t.Fatalf("claude.NewProvider: %v", err)
		}
		t.Cleanup(func() { _ = prov.Shutdown(context.Background()) })

		const sessKey = "sk-ant-sid01-claude-reveal-policy-secret"
		if err := clauderepo.UpsertAccount(&clauderepo.Account{
			Email:            "reveal@example.com",
			OrgUUID:          "org-reveal",
			Cookies:          map[string]string{"sessionKey": sessKey},
			Status:           "active",
			SubscriptionPlan: "claude_pro",
		}); err != nil {
			t.Fatalf("UpsertAccount: %v", err)
		}

		// 1. Nil callback -> fail-closed: empty password gets 400, wrong gets 403, valid gets 200.
		hNil := prov.AdminHandler(hub.AdminDeps{VerifyPassword: verifyOK})
		if rec := postJSON(hNil, "/accounts/export", `{}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("claude export nil-cb empty pass = %d, want 400", rec.Code)
		}
		if rec := postJSON(hNil, "/accounts/export", `{"password":"wrong"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("claude export nil-cb wrong pass = %d, want 403", rec.Code)
		}
		if rec := postJSON(hNil, "/accounts/export", `{"password":"`+adminPass+`"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), sessKey) {
			t.Fatalf("claude export nil-cb valid pass = %d body=%s", rec.Code, rec.Body.String())
		}

		// 2. Callback returns false -> empty password succeeds 200 even with nil VerifyPassword.
		hDisabled := prov.AdminHandler(hub.AdminDeps{
			RequireReauthForReveal: func() bool { return false },
		})
		rec := postJSON(hDisabled, "/accounts/export", `{"password":""}`)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), sessKey) {
			t.Fatalf("claude export disabled mode = %d body=%s", rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("claude export Cache-Control = %q, want no-store", cc)
		}
	})

	t.Run("chatgpt_reveal_and_export", func(t *testing.T) {
		dir := t.TempDir()
		store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
			Version: 1,
			Hub: hub.HubConfig{
				DataDir: dir,
				Auth:    hub.AuthConfig{Username: "admin", Password: adminPass},
			},
			Providers: map[hub.ProviderID]hub.ProviderEntry{
				"chatgpt": {Enabled: false},
			},
		}, security.NewRedactor())
		if err != nil {
			t.Fatalf("SaveInitialConfig: %v", err)
		}
		prov, err := chatgpt.NewProvider(store, nil)
		if err != nil {
			t.Fatalf("chatgpt.NewProvider: %v", err)
		}
		t.Cleanup(func() { _ = prov.Shutdown(context.Background()) })

		jwtTok := makeTestChatGPTJWT("gpt@example.com", "plus", "u-gpt-1", "acc-gpt-1", time.Now().Add(24*time.Hour).Unix())
		var required atomic.Bool
		required.Store(true)
		hDyn := prov.AdminHandler(hub.AdminDeps{
			VerifyPassword:         verifyOK,
			RequireReauthForReveal: required.Load,
		})
		addRec := postJSON(hDyn, "/accounts", `{"access_token":"`+jwtTok+`","refresh_token":"rt-secret-gpt-1"}`)
		if addRec.Code != http.StatusOK {
			t.Fatalf("chatgpt add account = %d body=%s", addRec.Code, addRec.Body.String())
		}
		var added struct {
			Account struct {
				ID string `json:"id"`
			} `json:"account"`
		}
		if err := json.Unmarshal(addRec.Body.Bytes(), &added); err != nil || added.Account.ID == "" {
			t.Fatalf("decode chatgpt account: err=%v body=%s", err, addRec.Body.String())
		}

		// Fail-closed nil callback: empty password gets 400 BEFORE calling VerifyPassword, wrong password gets 403.
		var nilVerifyCalls atomic.Int32
		hNil := prov.AdminHandler(hub.AdminDeps{VerifyPassword: func(pw string) bool {
			nilVerifyCalls.Add(1)
			return verifyOK(pw)
		}})
		if rec := postJSON(hNil, "/accounts/"+added.Account.ID+"/reveal", `{}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("chatgpt reveal nil-cb empty pass = %d, want 400", rec.Code)
		}
		if rec := postJSON(hNil, "/accounts/export", `{}`); rec.Code != http.StatusBadRequest {
			t.Fatalf("chatgpt export nil-cb empty pass = %d, want 400", rec.Code)
		}
		if got := nilVerifyCalls.Load(); got != 0 {
			t.Fatalf("chatgpt empty password invoked VerifyPassword %d times, want 0", got)
		}
		if rec := postJSON(hNil, "/accounts/"+added.Account.ID+"/reveal", `{"password":"wrong"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("chatgpt reveal nil-cb wrong pass = %d, want 403", rec.Code)
		}
		if rec := postJSON(hNil, "/accounts/export", `{"password":"wrong"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("chatgpt export nil-cb wrong pass = %d, want 403", rec.Code)
		}

		// Required = true.
		if rec := postJSON(hDyn, "/accounts/"+added.Account.ID+"/reveal", `{"password":"wrong"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("chatgpt reveal required wrong pass = %d, want 403", rec.Code)
		}
		if rec := postJSON(hDyn, "/accounts/"+added.Account.ID+"/reveal", `{"password":"`+adminPass+`"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "rt-secret-gpt-1") {
			t.Fatalf("chatgpt reveal required valid pass = %d body=%s", rec.Code, rec.Body.String())
		}

		// Required = false.
		required.Store(false)
		for _, ep := range []string{"/accounts/" + added.Account.ID + "/reveal", "/accounts/export"} {
			rec := postJSON(hDyn, ep, `{}`)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "rt-secret-gpt-1") {
				t.Fatalf("chatgpt %s disabled mode = %d body=%s", ep, rec.Code, rec.Body.String())
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("chatgpt %s Cache-Control = %q, want no-store", ep, cc)
			}
		}
	})

	t.Run("cmdcode_reveal", func(t *testing.T) {
		dir := t.TempDir()
		const ccKey = "cc_reveal_policy_secret_9876"
		store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
			Version: 1,
			Hub: hub.HubConfig{
				DataDir: dir,
				Auth:    hub.AuthConfig{Username: "admin", Password: adminPass},
			},
			Providers: map[hub.ProviderID]hub.ProviderEntry{
				"cmdcode": {
					Enabled: false,
					Config:  json.RawMessage(`{"accounts":[{"name":"main","api_key":"` + ccKey + `","enabled":true}]}`),
				},
			},
		}, security.NewRedactor())
		if err != nil {
			t.Fatalf("SaveInitialConfig: %v", err)
		}
		prov, err := cmdcode.NewProvider(store, nil)
		if err != nil {
			t.Fatalf("cmdcode.NewProvider: %v", err)
		}
		t.Cleanup(func() { _ = prov.Shutdown(context.Background()) })

		var required atomic.Bool
		required.Store(true)
		hDyn := prov.AdminHandler(hub.AdminDeps{
			VerifyPassword:         verifyOK,
			RequireReauthForReveal: required.Load,
		})
		listRec := httptest.NewRecorder()
		hDyn.ServeHTTP(listRec, httptest.NewRequest(http.MethodGet, "/accounts", nil))
		var listed struct {
			Accounts []struct {
				ID string `json:"id"`
			} `json:"accounts"`
		}
		if err := json.Unmarshal(listRec.Body.Bytes(), &listed); err != nil || len(listed.Accounts) != 1 {
			t.Fatalf("list cmdcode accounts: err=%v body=%s", err, listRec.Body.String())
		}
		acctID := listed.Accounts[0].ID

		// Nil callback fail-closed.
		hNil := prov.AdminHandler(hub.AdminDeps{VerifyPassword: verifyOK})
		if rec := postJSON(hNil, "/accounts/"+acctID+"/reveal", `{}`); rec.Code != http.StatusForbidden {
			t.Fatalf("cmdcode reveal nil-cb = %d, want 403", rec.Code)
		}
		// Required = true.
		if rec := postJSON(hDyn, "/accounts/"+acctID+"/reveal", `{"password":"wrong"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("cmdcode reveal required wrong pass = %d, want 403", rec.Code)
		}
		if rec := postJSON(hDyn, "/accounts/"+acctID+"/reveal", `{"password":"`+adminPass+`"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), ccKey) {
			t.Fatalf("cmdcode reveal required valid pass = %d body=%s", rec.Code, rec.Body.String())
		}
		// Required = false.
		required.Store(false)
		rec := postJSON(hDyn, "/accounts/"+acctID+"/reveal", `{}`)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), ccKey) {
			t.Fatalf("cmdcode reveal disabled mode = %d body=%s", rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("cmdcode reveal Cache-Control = %q, want no-store", cc)
		}
	})

	t.Run("codebuddy_reveal_and_export", func(t *testing.T) {
		dir := t.TempDir()
		store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
			Version: 1,
			Hub: hub.HubConfig{
				DataDir: dir,
				Auth:    hub.AuthConfig{Username: "admin", Password: adminPass},
			},
			Providers: map[hub.ProviderID]hub.ProviderEntry{
				"codebuddy": {Enabled: false},
			},
		}, security.NewRedactor())
		if err != nil {
			t.Fatalf("SaveInitialConfig: %v", err)
		}
		prov, err := codebuddy.NewProvider(store, nil)
		if err != nil {
			t.Fatalf("codebuddy.NewProvider: %v", err)
		}
		t.Cleanup(func() { _ = prov.Shutdown(context.Background()) })

		var required atomic.Bool
		required.Store(true)
		hDyn := prov.AdminHandler(hub.AdminDeps{
			VerifyPassword:         verifyOK,
			RequireReauthForReveal: required.Load,
		})
		const cbKey = "ck_reveal_policy_secret_555666"
		addRec := postJSON(hDyn, "/accounts", `{"name":"cb-1","api_key":"`+cbKey+`","region":"intl"}`)
		if addRec.Code != http.StatusCreated {
			t.Fatalf("codebuddy add account = %d body=%s", addRec.Code, addRec.Body.String())
		}
		var added struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(addRec.Body.Bytes(), &added); err != nil || added.ID == "" {
			t.Fatalf("decode codebuddy account: err=%v body=%s", err, addRec.Body.String())
		}

		// Nil callback fail-closed.
		hNil := prov.AdminHandler(hub.AdminDeps{VerifyPassword: verifyOK})
		if rec := postJSON(hNil, "/accounts/"+added.ID+"/reveal", `{}`); rec.Code != http.StatusForbidden {
			t.Fatalf("codebuddy reveal nil-cb = %d, want 403", rec.Code)
		}
		if rec := postJSON(hNil, "/accounts/export", `{}`); rec.Code != http.StatusForbidden {
			t.Fatalf("codebuddy export nil-cb = %d, want 403", rec.Code)
		}

		// Required = true.
		if rec := postJSON(hDyn, "/accounts/"+added.ID+"/reveal", `{"password":"wrong"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("codebuddy reveal required wrong pass = %d, want 403", rec.Code)
		}
		if rec := postJSON(hDyn, "/accounts/"+added.ID+"/reveal", `{"password":"`+adminPass+`"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), cbKey) {
			t.Fatalf("codebuddy reveal required valid pass = %d body=%s", rec.Code, rec.Body.String())
		}

		// Required = false.
		required.Store(false)
		for _, ep := range []string{"/accounts/" + added.ID + "/reveal", "/accounts/export"} {
			rec := postJSON(hDyn, ep, `{}`)
			if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), cbKey) {
				t.Fatalf("codebuddy %s disabled mode = %d body=%s", ep, rec.Code, rec.Body.String())
			}
			if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
				t.Fatalf("codebuddy %s Cache-Control = %q, want no-store", ep, cc)
			}
		}
	})

	t.Run("opencode_reveal", func(t *testing.T) {
		dir := t.TempDir()
		const zenKey = "sk-zen-reveal-policy-secret-321"
		store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
			Version: 1,
			Hub: hub.HubConfig{
				DataDir: dir,
				Auth:    hub.AuthConfig{Username: "admin", Password: adminPass},
			},
			Providers: map[hub.ProviderID]hub.ProviderEntry{
				"opencode": {
					Enabled: false,
					Config:  json.RawMessage(`{"anonymous":false,"zen_keys":["` + zenKey + `"]}`),
				},
			},
		}, security.NewRedactor())
		if err != nil {
			t.Fatalf("SaveInitialConfig: %v", err)
		}
		prov, err := opencode.NewProvider(store)
		if err != nil {
			t.Fatalf("opencode.NewProvider: %v", err)
		}
		t.Cleanup(func() { _ = prov.Shutdown(context.Background()) })

		// Nil callback fail-closed.
		hNil := prov.AdminHandler(hub.AdminDeps{VerifyPassword: verifyOK})
		if rec := postJSON(hNil, "/config/reveal", `{}`); rec.Code != http.StatusForbidden {
			t.Fatalf("opencode reveal nil-cb = %d, want 403", rec.Code)
		}

		// Dynamic callback true -> enforces password.
		var required atomic.Bool
		required.Store(true)
		hDyn := prov.AdminHandler(hub.AdminDeps{
			VerifyPassword:         verifyOK,
			RequireReauthForReveal: required.Load,
		})
		if rec := postJSON(hDyn, "/config/reveal", `{"password":"wrong"}`); rec.Code != http.StatusForbidden {
			t.Fatalf("opencode reveal required wrong pass = %d, want 403", rec.Code)
		}
		if rec := postJSON(hDyn, "/config/reveal", `{"password":"`+adminPass+`"}`); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), zenKey) {
			t.Fatalf("opencode reveal required valid pass = %d body=%s", rec.Code, rec.Body.String())
		}

		// Dynamic callback false -> bypasses password.
		required.Store(false)
		rec := postJSON(hDyn, "/config/reveal", `{}`)
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), zenKey) {
			t.Fatalf("opencode reveal disabled mode = %d body=%s", rec.Code, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("opencode reveal Cache-Control = %q, want no-store", cc)
		}
	})
}
