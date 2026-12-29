package hub

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"unified2api/internal/security"
)

const testExtOrigin = "chrome-extension://abcdefghijklmnopabcdefghijklmnop"
const testOtherExtOrigin = "chrome-extension://ponmlkjihgfedcbaponmlkjihgfedcba"

type bridgeStubProvider struct {
	*mockGatewayProvider
	handler http.Handler
}

func (p *bridgeStubProvider) AdminHandler(_ AdminDeps) http.Handler {
	return p.handler
}

func newLoopbackReq(method, target string, body string) *http.Request {
	var r *http.Request
	if body != "" {
		r = httptest.NewRequest(method, target, strings.NewReader(body))
	} else {
		r = httptest.NewRequest(method, target, nil)
	}
	r.Host = "127.0.0.1:8081"
	r.RemoteAddr = "127.0.0.1:54321"
	return r
}

func newBridgeTestAdminServer(t *testing.T, customProviders map[ProviderID]http.Handler) (*AdminServer, *ConfigStore, *AuthManager, string) {
	t.Helper()
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	dataDir := filepath.Join(dir, "data")
	hash, err := security.HashPassword("admin-secret-pass-123")
	if err != nil {
		t.Fatalf("hash password: %v", err)
	}

	providersMap := map[ProviderID]ProviderEntry{}
	for pid := range customProviders {
		providersMap[pid] = ProviderEntry{Enabled: false, Config: json.RawMessage(`{}`)}
	}
	root := RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir:       dataDir,
			GatewayListen: "127.0.0.1:8080",
			WebUIListen:   "127.0.0.1:8081",
			WebUIEnabled:  true,
			Auth: AuthConfig{
				Username:     "admin",
				PasswordHash: hash,
			},
		},
		Providers: providersMap,
	}

	store, err := SaveInitialConfig(cfgPath, root, security.NewRedactor())
	if err != nil {
		t.Fatalf("save initial config: %v", err)
	}
	reg := NewRegistry()
	for pid, h := range customProviders {
		stub := &bridgeStubProvider{
			mockGatewayProvider: &mockGatewayProvider{
				id:      pid,
				name:    string(pid),
				enabled: false,
			},
			handler: h,
		}
		if err := reg.Register(stub); err != nil {
			t.Fatalf("register %s: %v", pid, err)
		}
	}
	auth := NewAuthManager(store, nil)
	keys := NewKeyStore(store)
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     auth,
		Keys:     keys,
		Effective: EffectiveListeners{
			GatewayListen: "127.0.0.1:8080",
			WebUIListen:   "127.0.0.1:8081",
			WebUIEnabled:  true,
		},
	})
	if err != nil {
		t.Fatalf("new admin server: %v", err)
	}
	return srv, store, auth, dataDir
}

func loginTestAdmin(t *testing.T, h http.Handler) (*http.Cookie, string) {
	t.Helper()
	body := bytes.NewBufferString(`{"username":"admin","password":"admin-secret-pass-123"}`)
	req := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8081/api/hub/auth/login", body)
	req.RemoteAddr = "127.0.0.1:54321"
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("admin login failed: status=%d body=%s", rec.Code, rec.Body.String())
	}
	var session sessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatalf("expected session cookie")
	}
	return cookies[0], session.CSRFToken
}

func TestBridgeSecurityRejectsNonLoopbackPeerHostOriginBearerAndOversize(t *testing.T) {
	srv, _, _, _ := newBridgeTestAdminServer(t, map[ProviderID]http.Handler{
		"gemini": http.NotFoundHandler(),
	})
	h := srv.Handler()

	// 1. Non-loopback RemoteAddr even with spoofed loopback Host -> 403 forbidden_peer
	req := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/pair", `{"code":"`+strings.Repeat("a", 64)+`"}`)
	req.RemoteAddr = "192.168.1.50:55555"
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback peer, got %d: %s", rec.Code, rec.Body.String())
	}

	// 2. Non-loopback Host -> 403
	req = newLoopbackReq(http.MethodPost, "http://evil.example:8081/api/hub/bridge/pair", `{"code":"`+strings.Repeat("a", 64)+`"}`)
	req.Host = "evil.example:8081"
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for non-loopback host, got %d: %s", rec.Code, rec.Body.String())
	}

	// 3. Non-extension Origin -> 403
	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/pair", `{"code":"`+strings.Repeat("a", 64)+`"}`)
	req.Header.Set("Origin", "https://evil.example")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for web origin, got %d: %s", rec.Code, rec.Body.String())
	}

	// 4. Malformed chrome-extension Origin -> 403
	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/pair", `{"code":"`+strings.Repeat("a", 64)+`"}`)
	req.Header.Set("Origin", "chrome-extension://zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz")
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for invalid extension origin, got %d: %s", rec.Code, rec.Body.String())
	}

	// 5. Missing Bearer on /health & /sync -> 401
	req = newLoopbackReq(http.MethodGet, "http://127.0.0.1:8081/api/hub/bridge/health", "")
	req.Header.Set("Origin", testExtOrigin)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing bearer on /health, got %d", rec.Code)
	}

	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync", `{"provider":"gemini","kind":"api_key","value":"AIzaSyDummyTestKey12345678901234567890"}`)
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for missing bearer on /sync, got %d", rec.Code)
	}

	// 6. OPTIONS preflight echoes only validated extension origin
	req = newLoopbackReq(http.MethodOptions, "http://127.0.0.1:8081/api/hub/bridge/health", "")
	req.Header.Set("Origin", testExtOrigin)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("expected 204 on OPTIONS, got %d", rec.Code)
	}
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != testExtOrigin {
		t.Fatalf("expected ACAO %q, got %q", testExtOrigin, got)
	}

	// 7. Oversized body (> 128 KiB) -> 413
	huge := `{"code":"` + strings.Repeat("a", 140<<10) + `"}`
	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/pair", huge)
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 for oversized body, got %d", rec.Code)
	}
}

func TestBridgeHealthAllowsMissingOriginOnSafeLoopbackGetAndSupportsPost(t *testing.T) {
	srv, _, _, _ := newBridgeTestAdminServer(t, map[ProviderID]http.Handler{
		"gemini": http.NotFoundHandler(),
	})
	h := srv.Handler()
	cookie, csrf := loginTestAdmin(t, h)

	// Mint pairing code and pair extension
	req := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/pair-code", `{}`)
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair-code failed: %d %s", rec.Code, rec.Body.String())
	}
	var pc struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &pc); err != nil {
		t.Fatalf("decode pair-code: %v", err)
	}

	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/pair", fmt.Sprintf(`{"code":%q,"client_id":"edge-prof-1","extension_version":"2.2.0"}`, pc.Code))
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("pair failed: %d %s", rec.Code, rec.Body.String())
	}
	var paired struct {
		Token string `json:"token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &paired); err != nil {
		t.Fatalf("decode pair: %v", err)
	}

	// 1. Chromium MV3 GET /health omits Origin and sends Sec-Fetch-Site: none -> must return 200 without ACAO
	req = newLoopbackReq(http.MethodGet, "http://127.0.0.1:8081/api/hub/bridge/health", "")
	req.Header.Set("Authorization", "Bearer "+paired.Token)
	req.Header.Set("Sec-Fetch-Site", "none")
	req.Header.Set("Sec-Fetch-Mode", "cors")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /health without Origin (Sec-Fetch-Site: none) = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if acao := rec.Header().Get("Access-Control-Allow-Origin"); acao != "" {
		t.Fatalf("GET /health without Origin must not emit ACAO, got %q", acao)
	}

	// 2. GET /health without Origin and cross-site Sec-Fetch-Site -> must remain 403
	req = newLoopbackReq(http.MethodGet, "http://127.0.0.1:8081/api/hub/bridge/health", "")
	req.Header.Set("Authorization", "Bearer "+paired.Token)
	req.Header.Set("Sec-Fetch-Site", "cross-site")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("GET /health cross-site without Origin = %d, want 403", rec.Code)
	}

	// 3. GET /health with web Origin -> must remain 403
	req = newLoopbackReq(http.MethodGet, "http://127.0.0.1:8081/api/hub/bridge/health", "")
	req.Header.Set("Authorization", "Bearer "+paired.Token)
	req.Header.Set("Origin", "https://evil.example")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("GET /health with web Origin = %d, want 403", rec.Code)
	}

	// 4. GET /health with wrong extension Origin -> must remain 401
	req = newLoopbackReq(http.MethodGet, "http://127.0.0.1:8081/api/hub/bridge/health", "")
	req.Header.Set("Authorization", "Bearer "+paired.Token)
	req.Header.Set("Origin", testOtherExtOrigin)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("GET /health with wrong extension Origin = %d, want 401", rec.Code)
	}

	// 5. POST /health with matching extension Origin -> 200 and echoes ACAO
	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/health", "")
	req.Header.Set("Authorization", "Bearer "+paired.Token)
	req.Header.Set("Origin", testExtOrigin)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /health with extension Origin = %d %s, want 200", rec.Code, rec.Body.String())
	}
	if acao := rec.Header().Get("Access-Control-Allow-Origin"); acao != testExtOrigin {
		t.Fatalf("POST /health ACAO = %q, want %q", acao, testExtOrigin)
	}

	// 6. POST /health without Origin -> must remain 403
	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/health", "")
	req.Header.Set("Authorization", "Bearer "+paired.Token)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST /health without Origin = %d, want 403", rec.Code)
	}

	// 7. POST /sync without Origin -> must remain 403
	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync", `{}`)
	req.Header.Set("Authorization", "Bearer "+paired.Token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST /sync without Origin = %d, want 403", rec.Code)
	}
}

func TestBridgeChallengePollingMultiProfileCoexistenceAndSelfRevoke(t *testing.T) {
	srv, _, _, dataDir := newBridgeTestAdminServer(t, map[ProviderID]http.Handler{
		"gemini": http.NotFoundHandler(),
	})
	h := srv.Handler()
	cookie, csrf := loginTestAdmin(t, h)

	mintCode := func() (string, string) {
		req := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/pair-code", `{}`)
		req.AddCookie(cookie)
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("pair-code failed: %d %s", rec.Code, rec.Body.String())
		}
		var out struct {
			ChallengeID string `json:"challenge_id"`
			Code        string `json:"code"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode pair-code: %v", err)
		}
		return out.ChallengeID, out.Code
	}

	checkChallenge := func(cid string) BridgeStatusResponse {
		req := newLoopbackReq(http.MethodGet, "http://127.0.0.1:8081/api/hub/bridge/status?challenge_id="+cid, "")
		req.AddCookie(cookie)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status failed: %d", rec.Code)
		}
		var st BridgeStatusResponse
		_ = json.Unmarshal(rec.Body.Bytes(), &st)
		return st
	}

	pairClient := func(code, clientID string) string {
		body := fmt.Sprintf(`{"code":%q,"client_id":%q,"extension_version":"2.0.0"}`, code, clientID)
		req := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/pair", body)
		req.Header.Set("Origin", testExtOrigin)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("pair %s failed: %d %s", clientID, rec.Code, rec.Body.String())
		}
		var out struct {
			OK       bool   `json:"ok"`
			Token    string `json:"token"`
			ClientID string `json:"client_id"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if !out.OK || len(out.Token) != 64 || out.ClientID != clientID {
			t.Fatalf("unexpected pair resp: %+v", out)
		}
		return out.Token
	}

	// Challenge lifecycle: pending -> paired
	cid1, code1 := mintCode()
	if st := checkChallenge(cid1); st.ChallengeStatus != "pending" {
		t.Fatalf("expected challenge_status=pending, got %+v", st)
	}
	token1 := pairClient(code1, "profile-alpha")
	if st := checkChallenge(cid1); st.ChallengeStatus != "paired" || st.PairedCount != 1 {
		t.Fatalf("expected challenge_status=paired & count=1, got %+v", st)
	}

	// Reusing code1 must fail (single-use)
	req := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/pair", fmt.Sprintf(`{"code":%q,"client_id":"profile-alpha"}`, code1))
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 on reused pair code, got %d", rec.Code)
	}

	// Second browser profile sharing the EXACT same extension Origin gets its own token without clobbering profile-alpha!
	_, code2 := mintCode()
	token2 := pairClient(code2, "profile-beta")

	// Disk file must never contain plaintext tokens
	rawDisk, err := os.ReadFile(filepath.Join(dataDir, "bridge_tokens.json"))
	if err != nil {
		t.Fatalf("read bridge_tokens.json: %v", err)
	}
	if strings.Contains(string(rawDisk), token1) || strings.Contains(string(rawDisk), token2) {
		t.Fatalf("bridge_tokens.json leaked plaintext token")
	}

	// Both profiles pass authenticated /health
	for _, pair := range [][2]string{{"profile-alpha", token1}, {"profile-beta", token2}} {
		hr := newLoopbackReq(http.MethodGet, "http://127.0.0.1:8081/api/hub/bridge/health", "")
		hr.Header.Set("Origin", testExtOrigin)
		hr.Header.Set("Authorization", "Bearer "+pair[1])
		hRec := httptest.NewRecorder()
		h.ServeHTTP(hRec, hr)
		if hRec.Code != http.StatusOK {
			t.Fatalf("health for %s failed: %d %s", pair[0], hRec.Code, hRec.Body.String())
		}
		var hrBody BridgeHealthResponse
		_ = json.Unmarshal(hRec.Body.Bytes(), &hrBody)
		if !hrBody.OK || hrBody.ClientID != pair[0] {
			t.Fatalf("unexpected health response for %s: %+v", pair[0], hrBody)
		}
	}

	// Profile-alpha self-revokes -> ONLY profile-alpha is revoked; profile-beta stays alive!
	revReq := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/revoke", "")
	revReq.Header.Set("Origin", testExtOrigin)
	revReq.Header.Set("Authorization", "Bearer "+token1)
	revRec := httptest.NewRecorder()
	h.ServeHTTP(revRec, revReq)
	if revRec.Code != http.StatusOK {
		t.Fatalf("self-revoke failed: %d %s", revRec.Code, revRec.Body.String())
	}

	// Profile-alpha health is now 401
	hr1 := newLoopbackReq(http.MethodGet, "http://127.0.0.1:8081/api/hub/bridge/health", "")
	hr1.Header.Set("Origin", testExtOrigin)
	hr1.Header.Set("Authorization", "Bearer "+token1)
	hRec1 := httptest.NewRecorder()
	h.ServeHTTP(hRec1, hr1)
	if hRec1.Code != http.StatusUnauthorized {
		t.Fatalf("expected 401 for self-revoked profile-alpha, got %d", hRec1.Code)
	}

	// Profile-beta still passes health AND survives broker reload from disk
	reloaded := NewBridgeBroker(dataDir, nil)
	if reloaded.VerifyToken(testExtOrigin, token1) {
		t.Fatalf("revoked token1 must stay revoked after reload")
	}
	if !reloaded.VerifyToken(testExtOrigin, token2) {
		t.Fatalf("active token2 must verify after reload")
	}
}

func TestBridgeSyncSeparatesSaveVerifyEnableAndSupportsModernFormats(t *testing.T) {
	var mu sync.Mutex
	syncedJars := map[string]bool{}
	geminiTestOK := true
	var lastSyncedCookie, lastSyncedLabel string
	var lastSyncedAuthUser *int

	geminiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/cookies/sync":
			var in struct {
				Cookie   string `json:"cookie"`
				Label    string `json:"label"`
				AuthUser *int   `json:"authuser"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			mu.Lock()
			action := "added"
			if syncedJars[in.Cookie] {
				action = "unchanged"
			} else {
				syncedJars[in.Cookie] = true
			}
			lastSyncedCookie, lastSyncedLabel, lastSyncedAuthUser = in.Cookie, in.Label, in.AuthUser
			mu.Unlock()
			writeAuthJSON(w, http.StatusOK, map[string]any{"success": true, "id": 7, "action": action, "message": "stored"})
		case r.Method == http.MethodPost && r.URL.Path == "/cookies/7/check":
			if geminiTestOK {
				writeAuthJSON(w, http.StatusOK, map[string]any{"ok": true, "took_ms": 142})
			} else {
				writeAuthJSON(w, http.StatusOK, map[string]any{"ok": false, "took_ms": 88, "detail": "401 invalid session"})
			}
		default:
			http.NotFound(w, r)
		}
	})

	cfHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/detect-account":
			writeAuthJSON(w, http.StatusOK, map[string]any{
				"ok":         true,
				"account_id": "acc_111",
				"accounts": []map[string]string{
					{"id": "acc_111", "name": "Personal"},
					{"id": "acc_222", "name": "Work"},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/keys":
			var in struct {
				AccountID string `json:"account_id"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			writeAuthJSON(w, http.StatusCreated, map[string]any{"key": map[string]any{"id": "cf-1", "account_id": in.AccountID}})
		case r.Method == http.MethodPost && r.URL.Path == "/keys/cf-1/test":
			writeAuthJSON(w, http.StatusOK, map[string]any{"ok": true, "latency_ms": 95})
		default:
			http.NotFound(w, r)
		}
	})

	srv, store, _, _ := newBridgeTestAdminServer(t, map[ProviderID]http.Handler{
		"gemini":     geminiHandler,
		"cloudflare": cfHandler,
	})
	h := srv.Handler()
	_, code, _, _ := srv.bridge.IssuePairCode()
	token, _, err := srv.bridge.ConsumePairCode(testExtOrigin, "profile-1", code, "2.0.0")
	if err != nil {
		t.Fatalf("consume code: %v", err)
	}

	// 1. Partial Gemini jar (no OSID) whose upstream check fails: the account is
	// stored, reported verified=false, and the provider MUST stay disabled.
	geminiTestOK = false
	partialJar := `{"provider":"gemini","kind":"cookie","cookies":[{"name":"__Secure-1PSID","value":"partial-jar-secret"},{"name":"__Secure-1PSIDTS","value":"partial-ts-only"}],"label":"Work profile","authuser":2}`
	req := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync", partialJar)
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("gemini cookie sync failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "partial-jar-secret") {
		t.Fatalf("response leaked raw cookie")
	}
	if lastSyncedCookie != "__Secure-1PSID=partial-jar-secret; __Secure-1PSIDTS=partial-ts-only" || lastSyncedLabel != "Work profile" || lastSyncedAuthUser == nil || *lastSyncedAuthUser != 2 {
		t.Fatalf("expected flattened cookie + label + authuser forwarded, got cookie=%q label=%q authuser=%v", lastSyncedCookie, lastSyncedLabel, lastSyncedAuthUser)
	}
	var res BridgeSyncResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Provider != "gemini" || res.Status != "failed" || res.Verified == nil || *res.Verified || res.ProviderEnabled || res.AccountID != "7" || res.Label != "Work profile" {
		t.Fatalf("expected saved-but-unverified without auto-enable, got %+v", res)
	}
	if entry, _ := store.ProviderEntry("gemini"); entry.Enabled {
		t.Fatalf("gemini must NOT auto-enable when verification fails or OSID is missing")
	}

	// 1b. Retrying the exact same unverified jar MUST NOT bypass verification and auto-enable!
	reqDup := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync", partialJar)
	reqDup.Header.Set("Origin", testExtOrigin)
	reqDup.Header.Set("Authorization", "Bearer "+token)
	reqDup.Header.Set("Content-Type", "application/json")
	recDup := httptest.NewRecorder()
	h.ServeHTTP(recDup, reqDup)
	var resDup BridgeSyncResult
	_ = json.Unmarshal(recDup.Body.Bytes(), &resDup)
	if resDup.Status != "failed" || resDup.ProviderEnabled || resDup.Verified == nil || *resDup.Verified {
		t.Fatalf("duplicate retry of unverified jar must NOT auto-enable, got %+v", resDup)
	}
	if entry, _ := store.ProviderEntry("gemini"); entry.Enabled {
		t.Fatalf("gemini must stay disabled after duplicate retry of unverified jar")
	}

	// 2. Complete signed-in jar (__Secure-1PSID + OSID) with a passing check:
	// verified=true & auto-enabled!
	geminiTestOK = true
	fullJar := `{"provider":"gemini","kind":"cookie","cookies":[{"name":"__Secure-1PSID","value":"full-jar-secret"},{"name":"OSID","value":"full-osid-secret"}],"label":"Personal","authuser":0}`
	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync", fullJar)
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if strings.Contains(rec.Body.String(), "full-jar-secret") || strings.Contains(rec.Body.String(), "full-osid-secret") {
		t.Fatalf("response leaked raw cookie: %s", rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Verified == nil || !*res.Verified || !res.ProviderEnabled || res.AccountID != "7" {
		t.Fatalf("expected verified=true & enabled, got %+v", res)
	}
	if entry, _ := store.ProviderEntry("gemini"); !entry.Enabled {
		t.Fatalf("gemini must auto-enable after a verified signed-in jar")
	}

	// 3. Modern Cloudflare cfut_ token with >1 accounts returns needs_account + accounts list instead of blindly picking index 0!
	cfutToken := "cfut_Ab12Cd34Ef56Gh78Ij90Kl12Mn34Op56Qr78St90"
	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync",
		fmt.Sprintf(`{"provider":"auto","kind":"api_key","value":%q}`, cfutToken))
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Provider != "cloudflare" || res.Status != "needs_account" || len(res.Accounts) != 2 {
		t.Fatalf("expected needs_account with 2 accounts, got %+v", res)
	}

	// Submitting again with chosen account_id succeeds + verifies + enables!
	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync",
		fmt.Sprintf(`{"provider":"cloudflare","kind":"api_key","value":%q,"account_id":"acc_222"}`, cfutToken))
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if !res.OK || res.Status != "added" || res.AccountID != "acc_222" || res.Verified == nil || !*res.Verified || !res.ProviderEnabled {
		t.Fatalf("expected verified cloudflare save for acc_222, got %+v", res)
	}
}

// A browser "export all cookies" dump is not a Gemini jar: it also carries
// accounts.google.com (which owns its own OSID) and youtube.com entries. Filtering by
// RFC 6265 domain-match plus longest-domain-wins is what makes OSID=right-osid survive
// instead of whichever duplicate happened to be exported last.
func TestBridgeSyncGeminiCookieFiltersForeignDomainsAndDedupesBySpecificity(t *testing.T) {
	var mu sync.Mutex
	var syncedCookie string
	geminiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/cookies/sync" {
			http.NotFound(w, r)
			return
		}
		var in struct {
			Cookie string `json:"cookie"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		syncedCookie = in.Cookie
		mu.Unlock()
		writeAuthJSON(w, http.StatusOK, map[string]any{"success": true, "id": 9, "action": "added", "message": "stored"})
	})

	srv, _, _, _ := newBridgeTestAdminServer(t, map[ProviderID]http.Handler{"gemini": geminiHandler})
	h := srv.Handler()
	_, code, _, _ := srv.bridge.IssuePairCode()
	token, _, err := srv.bridge.ConsumePairCode(testExtOrigin, "profile-1", code, "2.1.2")
	if err != nil {
		t.Fatalf("consume code: %v", err)
	}

	jar := `{"provider":"gemini","kind":"cookie","cookies":[` +
		`{"name":"OSID","value":"account-osid","domain":"accounts.google.com","path":"/"},` +
		`{"name":"OSID","value":"wrong-osid","domain":".google.com","path":"/"},` +
		`{"name":"YSC","value":"youtube-session","domain":".youtube.com","path":"/"},` +
		`{"name":"__Secure-1PSID","value":"psid-val","domain":".google.com","path":"/"},` +
		`{"name":"SAPISID","value":"sapisid-val","domain":".google.com","path":"/"},` +
		`{"name":"SID","value":"sid-val","domain":".google.com","path":"/"},` +
		`{"name":"OSID","value":"right-osid","domain":"gemini.google.com","path":"/"}` +
		`],"label":"Edge profile","authuser":3}`
	req := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync", jar)
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("gemini cookie sync failed: %d %s", rec.Code, rec.Body.String())
	}
	for _, secret := range []string{"wrong-osid", "account-osid", "youtube-session", "psid-val"} {
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("response leaked raw cookie %q: %s", secret, rec.Body.String())
		}
	}

	mu.Lock()
	got := syncedCookie
	mu.Unlock()
	if want := "OSID=right-osid; __Secure-1PSID=psid-val; SAPISID=sapisid-val; SID=sid-val"; got != want {
		t.Fatalf("gemini jar not normalized:\n got: %q\nwant: %q", got, want)
	}
	for _, banned := range []string{"wrong-osid", "account-osid", "youtube-session", "YSC="} {
		if strings.Contains(got, banned) {
			t.Errorf("normalized jar still carries %q: %q", banned, got)
		}
	}
}

// A cookie name is re-joined into "k=v; k=v", so a name carrying separators, whitespace or
// control bytes can forge extra pairs (e.g. name "x; SID" would inject SID) into the jar the
// engine stores as the provider session.
func TestNormalizeBridgeCookiePayloadRejectsPairInjectionAndEmptyValues(t *testing.T) {
	raw := json.RawMessage(`[
		{"name":"__Secure-1PSID","value":"psid"},
		{"name":"evil; SID","value":"forged"},
		{"name":"evil=injected","value":"forged"},
		{"name":"evil name","value":"forged"},
		{"name":"evil\tname","value":"forged"},
		{"name":"evil\u0001name","value":"forged"},
		{"name":"empty","value":"   "},
		{"name":"OSID","value":"osid","domain":"gemini.google.com"}
	]`)
	for name, got := range map[string]string{
		"provider": normalizeBridgeCookiePayloadForProvider("gemini", raw),
		"legacy":   normalizeBridgeCookiePayload(raw),
	} {
		if want := "__Secure-1PSID=psid; OSID=osid"; got != want {
			t.Errorf("%s: got %q want %q", name, got, want)
		}
		if strings.Contains(got, "forged") || strings.Contains(got, "evil") || strings.Contains(got, "injected") {
			t.Errorf("%s: forged pair leaked: %q", name, got)
		}
		if strings.Contains(got, "empty=") {
			t.Errorf("%s: empty value kept: %q", name, got)
		}
	}
}

// The extension sends provider=gemini, but "auto" + a cookie jar must still get RFC 6265
// filtering instead of failing detection (cookie headers have no key prefix to detect).
func TestBridgeSyncAutoDetectsGeminiCookieJarBeforeFiltering(t *testing.T) {
	var mu sync.Mutex
	var syncedCookie string
	geminiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/cookies/sync" {
			http.NotFound(w, r)
			return
		}
		var in struct {
			Cookie string `json:"cookie"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		mu.Lock()
		syncedCookie = in.Cookie
		mu.Unlock()
		writeAuthJSON(w, http.StatusOK, map[string]any{"success": true, "id": 11, "action": "added", "message": "stored"})
	})

	srv, _, _, _ := newBridgeTestAdminServer(t, map[ProviderID]http.Handler{"gemini": geminiHandler})
	h := srv.Handler()
	_, code, _, _ := srv.bridge.IssuePairCode()
	token, _, err := srv.bridge.ConsumePairCode(testExtOrigin, "profile-1", code, "2.1.2")
	if err != nil {
		t.Fatalf("consume code: %v", err)
	}

	jar := `{"provider":"auto","cookies":[` +
		`{"name":"OSID","value":"wrong-osid","domain":".google.com"},` +
		`{"name":"OSID","value":"account-osid","domain":"accounts.google.com"},` +
		`{"name":"__Secure-1PSID","value":"psid-val","domain":".google.com"},` +
		`{"name":"SAPISID","value":"sapisid-val","domain":".google.com"},` +
		`{"name":"OSID","value":"right-osid","domain":"gemini.google.com"}` +
		`],"label":"auto profile"}`
	req := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync", jar)
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("auto-detect gemini sync failed: %d %s", rec.Code, rec.Body.String())
	}
	var res BridgeSyncResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if res.Provider != "gemini" || !res.OK {
		t.Fatalf("expected auto-detected gemini save, got %+v", res)
	}
	mu.Lock()
	got := syncedCookie
	mu.Unlock()
	if want := "OSID=right-osid; __Secure-1PSID=psid-val; SAPISID=sapisid-val"; got != want {
		t.Fatalf("auto-detect forwarded an unfiltered jar:\n got: %q\nwant: %q", got, want)
	}
}

func TestBridgePairCodeExpiresAfterTTL(t *testing.T) {
	now := time.Date(2026, 12, 12, 0, 0, 0, 0, time.UTC)
	b := NewBridgeBroker(t.TempDir(), func() time.Time { return now })
	_, code, _, err := b.IssuePairCode()
	if err != nil {
		t.Fatalf("issue pair code: %v", err)
	}
	now = now.Add(6 * time.Minute)
	if _, _, err := b.ConsumePairCode(testExtOrigin, "profile-1", code, "2.0.0"); err == nil {
		t.Fatalf("expected expired pair code to fail")
	}
}

func TestBridgeLocalScanSupportsCommandCodeAndMergesCloudflareAccount(t *testing.T) {
	home := t.TempDir()
	wranglerDir := filepath.Join(home, ".wrangler", "config")
	if err := os.MkdirAll(wranglerDir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfSecret := "cfut_LocalScanSharedToken1234567890abcdef1234"
	if err := os.WriteFile(filepath.Join(wranglerDir, "default.toml"),
		[]byte("api_token = \""+cfSecret+"\"\naccount_id = \"wrangler_acc_999\"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	ccSecret := "cc_OfficialCommandCodeEnvKey12345678"

	var savedCFAccount string
	makeKeyHandler := func(isCF bool) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost && (r.URL.Path == "/keys" || r.URL.Path == "/accounts") {
				if isCF {
					var in struct {
						AccountID string `json:"account_id"`
					}
					_ = json.NewDecoder(r.Body).Decode(&in)
					savedCFAccount = in.AccountID
				}
				writeAuthJSON(w, http.StatusCreated, map[string]any{"key": map[string]any{"id": "k-scan"}})
				return
			}
			http.NotFound(w, r)
		})
	}

	srv, _, _, _ := newBridgeTestAdminServer(t, map[ProviderID]http.Handler{
		"gemini":     makeKeyHandler(false),
		"cloudflare": makeKeyHandler(true),
		"cmdcode":    makeKeyHandler(false),
	})
	srv.localScanner = &LocalKeyScanner{
		lookupEnv: func(k string) (string, bool) {
			switch k {
			case "CLOUDFLARE_API_TOKEN":
				return cfSecret, true // No CLOUDFLARE_ACCOUNT_ID in env -> should merge wrangler_acc_999!
			case "COMMAND_CODE_API_KEY":
				return ccSecret, true
			default:
				return "", false
			}
		},
		homeDir: func() (string, error) { return home, nil },
	}

	h := srv.Handler()
	cookie, csrf := loginTestAdmin(t, h)
	req := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/scan-local", `{}`)
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("scan-local failed: %d %s", rec.Code, rec.Body.String())
	}
	bodyStr := rec.Body.String()
	for _, secret := range []string{cfSecret, ccSecret} {
		if strings.Contains(bodyStr, secret) {
			t.Fatalf("scan-local leaked raw secret")
		}
	}
	var resp LocalScanResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Found != 2 || resp.Added != 2 || resp.Failed != 0 {
		t.Fatalf("unexpected scan-local counts: %+v", resp)
	}
	if savedCFAccount != "wrangler_acc_999" {
		t.Fatalf("expected merged wrangler account_id, got %q", savedCFAccount)
	}
}

func TestBridgeScanLocalChecksPerItemStatusAndDoesNotAutoEnableUnverified(t *testing.T) {
	cfSecret := "cf_scan_fail_token_1234567890"
	ccSecret := "cc_scan_ok_token_1234567890"

	failCF := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeAuthError(w, http.StatusInternalServerError, "db_error", "upstream write failed")
	})
	okCC := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/accounts") {
			writeAuthJSON(w, http.StatusCreated, map[string]any{"key": map[string]any{"id": "k-cc-1"}})
			return
		}
		http.NotFound(w, r)
	})

	srv, store, _, _ := newBridgeTestAdminServer(t, map[ProviderID]http.Handler{
		"cloudflare": failCF,
		"cmdcode":    okCC,
	})
	// Ensure both providers start disabled.
	_ = store.SetProviderEnabled("cloudflare", false)
	_ = store.SetProviderEnabled("cmdcode", false)

	srv.localScanner = &LocalKeyScanner{
		lookupEnv: func(k string) (string, bool) {
			switch k {
			case "CLOUDFLARE_API_TOKEN":
				return cfSecret, true
			case "CLOUDFLARE_ACCOUNT_ID":
				return "acc-cf-1", true
			case "COMMAND_CODE_API_KEY":
				return ccSecret, true
			default:
				return "", false
			}
		},
		homeDir: func() (string, error) { return t.TempDir(), nil },
	}

	h := srv.Handler()
	cookie, csrf := loginTestAdmin(t, h)
	req := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/scan-local", `{}`)
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("scan-local status = %d: %s", rec.Code, rec.Body.String())
	}

	var resp LocalScanResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode scan-local response: %v", err)
	}
	if resp.Found != 2 || resp.Added != 1 || resp.Failed != 1 {
		t.Fatalf("unexpected counts: %+v", resp)
	}
	byProv := make(map[string]LocalScanItemView, len(resp.Items))
	for _, it := range resp.Items {
		byProv[it.Provider] = it
	}
	if cfItem := byProv["cloudflare"]; cfItem.Status != "failed" || cfItem.HTTPStatus < 400 {
		t.Fatalf("cloudflare failed item missing failure status/http_status: %+v", cfItem)
	}
	if ccItem := byProv["cmdcode"]; ccItem.Status != "added" || ccItem.HTTPStatus != http.StatusOK || ccItem.ProviderEnabled {
		t.Fatalf("cmdcode unverified local scan item must be added with http_status=200 and ProviderEnabled=false: %+v", ccItem)
	}
	if entry, ok := store.ProviderEntry("cmdcode"); !ok || entry.Enabled {
		t.Fatalf("local scan must not auto-enable unverified provider cmdcode: ok=%v enabled=%v", ok, entry.Enabled)
	}
}

func makeBridgeTestJWT(claims map[string]any) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	raw, _ := json.Marshal(claims)
	payload := base64.RawURLEncoding.EncodeToString(raw)
	return hdr + "." + payload + ".sig"
}

func TestBridgeSyncSupportsChatGPTAndCodeBuddyAndAutoDetect(t *testing.T) {
	chatgptJWT := makeBridgeTestJWT(map[string]any{
		"exp": time.Now().Add(48 * time.Hour).Unix(),
		"https://api.openai.com/profile": map[string]any{
			"email": "codex.user@example.com",
		},
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_plan_type":  "plus",
			"chatgpt_account_id": "org_123",
		},
	})
	codebuddyJWT := makeBridgeTestJWT(map[string]any{
		"iss":   "https://www.codebuddy.cn",
		"email": "dev.cb@example.com",
		"uid":   "u_cb_1",
	})
	codebuddyAPIKey := "ck_live_CodeBuddyBridgeSecret123456"

	chatgptVerifyOK := true
	var lastChatGPTPayload, lastCodeBuddyContent, lastCodeBuddyRegion string

	chatgptHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/accounts/import":
			var in struct {
				Payload string `json:"payload"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			lastChatGPTPayload = in.Payload
			writeAuthJSON(w, http.StatusOK, map[string]any{"added": 1, "updated": 0, "failed": 0})
		case r.Method == http.MethodGet && r.URL.Path == "/accounts":
			writeAuthJSON(w, http.StatusOK, map[string]any{
				"accounts": []map[string]any{
					{
						"id":           "cg_acc_1",
						"email":        "codex.user@example.com",
						"name":         "codex.user@example.com",
						"token_masked": maskBridgeSecret(chatgptJWT),
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/accounts/cg_acc_1/test":
			if chatgptVerifyOK {
				writeAuthJSON(w, http.StatusOK, map[string]any{"ok": true, "email": "codex.user@example.com"})
			} else {
				writeAuthJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "403 challenge for " + chatgptJWT})
			}
		default:
			http.NotFound(w, r)
		}
	})

	codebuddyHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/accounts/import":
			var in struct {
				Content string `json:"content"`
				Region  string `json:"region"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			lastCodeBuddyContent = in.Content
			lastCodeBuddyRegion = in.Region
			masked := maskBridgeSecret(codebuddyJWT)
			if strings.HasPrefix(in.Content, "ck_") {
				masked = maskBridgeSecret(in.Content)
			}
			writeAuthJSON(w, http.StatusOK, map[string]any{
				"ok":      true,
				"added":   1,
				"updated": 0,
				"accounts": []map[string]any{
					{
						"id":                "cb_acc_1",
						"name":              "dev.cb@example.com",
						"email":             "dev.cb@example.com",
						"region":            "cn",
						"credential_masked": masked,
					},
				},
			})
		case r.Method == http.MethodPost && r.URL.Path == "/accounts/cb_acc_1/test":
			writeAuthJSON(w, http.StatusOK, map[string]any{"id": "cb_acc_1", "ok": true, "latency_ms": 64})
		default:
			http.NotFound(w, r)
		}
	})

	srv, store, _, _ := newBridgeTestAdminServer(t, map[ProviderID]http.Handler{
		"chatgpt":   chatgptHandler,
		"codebuddy": codebuddyHandler,
	})
	h := srv.Handler()
	_, code, _, _ := srv.bridge.IssuePairCode()
	token, _, err := srv.bridge.ConsumePairCode(testExtOrigin, "profile-1", code, "2.2.0")
	if err != nil {
		t.Fatalf("consume code: %v", err)
	}

	// 1. Cookie sync is rejected for ChatGPT/CodeBuddy.
	cookieReq := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync",
		`{"provider":"chatgpt","kind":"cookie","value":"some-cookie"}`)
	cookieReq.Header.Set("Origin", testExtOrigin)
	cookieReq.Header.Set("Authorization", "Bearer "+token)
	cookieReq.Header.Set("Content-Type", "application/json")
	cookieRec := httptest.NewRecorder()
	h.ServeHTTP(cookieRec, cookieReq)
	if cookieRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for cookie sync on chatgpt, got %d", cookieRec.Code)
	}

	// 2. ChatGPT unverified save keeps provider disabled and scrubs inner JWT from verify_error!
	chatgptVerifyOK = false
	cgBody := fmt.Sprintf(`{"provider":"auto","value":%q}`, chatgptJWT)
	req := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync", cgBody)
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("chatgpt sync failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), chatgptJWT) {
		t.Fatalf("chatgpt response leaked raw JWT: %s", rec.Body.String())
	}
	var cgRes BridgeSyncResult
	_ = json.Unmarshal(rec.Body.Bytes(), &cgRes)
	if cgRes.Provider != "chatgpt" || !cgRes.OK || cgRes.Verified == nil || *cgRes.Verified || cgRes.ProviderEnabled || !strings.Contains(cgRes.VerifyError, "***") {
		t.Fatalf("unexpected unverified chatgpt result: %+v", cgRes)
	}
	if entry, _ := store.ProviderEntry("chatgpt"); entry.Enabled {
		t.Fatalf("chatgpt must stay disabled when verification fails")
	}

	// 3. ChatGPT verified Codex JSON sync succeeds and auto-enables.
	chatgptVerifyOK = true
	codexPayload := fmt.Sprintf(`{"tokens":{"access_token":%q,"refresh_token":"rt_codex_secret"}}`, chatgptJWT)
	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync",
		fmt.Sprintf(`{"provider":"auto","kind":"oauth","value":%q}`, codexPayload))
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("chatgpt codex sync failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), chatgptJWT) || strings.Contains(rec.Body.String(), "rt_codex_secret") {
		t.Fatalf("response leaked raw tokens: %s", rec.Body.String())
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &cgRes)
	if !cgRes.OK || cgRes.Provider != "chatgpt" || cgRes.Verified == nil || !*cgRes.Verified || !cgRes.ProviderEnabled || cgRes.MaskedKey != maskBridgeSecret(chatgptJWT) {
		t.Fatalf("unexpected verified chatgpt result: %+v", cgRes)
	}
	if !strings.Contains(lastChatGPTPayload, chatgptJWT) {
		t.Fatalf("expected chatgpt import payload forwarded, got %q", lastChatGPTPayload)
	}
	if entry, _ := store.ProviderEntry("chatgpt"); !entry.Enabled {
		t.Fatalf("chatgpt must auto-enable after verified sync")
	}

	// 4. CodeBuddy .info JSON auto-detect & sync (CN region) + ck_ API key auto-detect.
	cbInfo := fmt.Sprintf(`{"auth":{"accessToken":%q,"refreshToken":"rt_cb_secret","domain":"www.codebuddy.cn"},"account":{"email":"dev.cb@example.com"}}`, codebuddyJWT)
	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync",
		fmt.Sprintf(`{"provider":"auto","value":%q}`, cbInfo))
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("codebuddy .info sync failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), codebuddyJWT) || strings.Contains(rec.Body.String(), "rt_cb_secret") {
		t.Fatalf("codebuddy response leaked raw secrets: %s", rec.Body.String())
	}
	var cbRes BridgeSyncResult
	_ = json.Unmarshal(rec.Body.Bytes(), &cbRes)
	if !cbRes.OK || cbRes.Provider != "codebuddy" || cbRes.Verified == nil || !*cbRes.Verified || !cbRes.ProviderEnabled || cbRes.MaskedKey != maskBridgeSecret(codebuddyJWT) || lastCodeBuddyRegion != "cn" {
		t.Fatalf("unexpected codebuddy .info sync result: %+v region=%q", cbRes, lastCodeBuddyRegion)
	}

	req = newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/sync",
		fmt.Sprintf(`{"provider":"auto","value":%q}`, codebuddyAPIKey))
	req.Header.Set("Origin", testExtOrigin)
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("codebuddy ck_ sync failed: %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), codebuddyAPIKey) {
		t.Fatalf("codebuddy response leaked raw ck_ key")
	}
	if lastCodeBuddyContent != codebuddyAPIKey {
		t.Fatalf("expected ck_ key forwarded, got %q", lastCodeBuddyContent)
	}
}

func TestBridgeLocalScanSupportsCodexAuthAndCodeBuddyCLI(t *testing.T) {
	home := t.TempDir()
	codexDir := filepath.Join(home, ".codex")
	cbDir := filepath.Join(home, ".codebuddy")
	cbCfgDir := filepath.Join(home, ".config", "codebuddy")
	for _, d := range []string{codexDir, cbDir, cbCfgDir} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}

	codexJWT := makeBridgeTestJWT(map[string]any{
		"exp": time.Now().Add(48 * time.Hour).Unix(),
		"https://api.openai.com/profile": map[string]any{
			"email": "local.codex@example.com",
		},
		"https://api.openai.com/auth": map[string]any{
			"chatgpt_plan_type": "plus",
		},
	})
	codexAuth := fmt.Sprintf("{\n  \"OPENAI_API_KEY\": null,\n  \"tokens\": {\n    \"access_token\": %q,\n    \"refresh_token\": \"rt_local_codex\",\n    \"account_id\": \"acc_codex_1\"\n  }\n}\n", codexJWT)
	if err := os.WriteFile(filepath.Join(codexDir, "auth.json"), []byte(codexAuth), 0o600); err != nil {
		t.Fatal(err)
	}

	cbJWT := makeBridgeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai", "email": "local.cb@example.com"})
	cbInfo := fmt.Sprintf("{\n  \"auth\": {\"accessToken\": %q, \"refreshToken\": \"rt_local_cb\", \"domain\": \"www.codebuddy.ai\"},\n  \"account\": {\"email\": \"local.cb@example.com\"}\n}\n", cbJWT)
	if err := os.WriteFile(filepath.Join(cbDir, ".info"), []byte(cbInfo), 0o600); err != nil {
		t.Fatal(err)
	}
	// Encrypted envelope at ~/.config/codebuddy/auth.json must be skipped cleanly without failing scan.
	if err := os.WriteFile(filepath.Join(cbCfgDir, "auth.json"), []byte(`{"encrypted":"deadbeef","iv":"010203"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	cbEnvKey := "ck_env_LocalCodeBuddyKey123456"

	chatgptHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/accounts/import" {
			writeAuthJSON(w, http.StatusOK, map[string]any{"added": 1, "updated": 0, "failed": 0})
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/accounts" {
			writeAuthJSON(w, http.StatusOK, map[string]any{"accounts": []map[string]any{{"id": "cg_1", "email": "local.codex@example.com"}}})
			return
		}
		http.NotFound(w, r)
	})
	codebuddyHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost && r.URL.Path == "/accounts/import" {
			writeAuthJSON(w, http.StatusOK, map[string]any{
				"ok":    true,
				"added": 1,
				"accounts": []map[string]any{
					{"id": "cb_1", "name": "local.cb@example.com", "email": "local.cb@example.com"},
				},
			})
			return
		}
		http.NotFound(w, r)
	})

	srv, store, _, _ := newBridgeTestAdminServer(t, map[ProviderID]http.Handler{
		"chatgpt":   chatgptHandler,
		"codebuddy": codebuddyHandler,
	})
	srv.localScanner = &LocalKeyScanner{
		lookupEnv: func(k string) (string, bool) {
			if k == "CODEBUDDY_API_KEY" {
				return cbEnvKey, true
			}
			return "", false
		},
		homeDir: func() (string, error) { return home, nil },
	}

	h := srv.Handler()
	cookie, csrf := loginTestAdmin(t, h)
	req := newLoopbackReq(http.MethodPost, "http://127.0.0.1:8081/api/hub/bridge/scan-local", `{}`)
	req.AddCookie(cookie)
	req.Header.Set("X-CSRF-Token", csrf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("scan-local failed: %d %s", rec.Code, rec.Body.String())
	}
	bodyStr := rec.Body.String()
	for _, secret := range []string{codexJWT, "rt_local_codex", cbJWT, "rt_local_cb", cbEnvKey} {
		if strings.Contains(bodyStr, secret) {
			t.Fatalf("scan-local leaked raw secret %q", secret)
		}
	}
	var resp LocalScanResponse
	_ = json.Unmarshal(rec.Body.Bytes(), &resp)
	if resp.Found != 3 || resp.Added != 3 || resp.Failed != 0 {
		t.Fatalf("unexpected scan-local counts: %+v", resp)
	}
	for _, pid := range []ProviderID{"chatgpt", "codebuddy"} {
		if entry, ok := store.ProviderEntry(pid); !ok || entry.Enabled {
			t.Fatalf("local scan must not auto-enable %s: ok=%v enabled=%v", pid, ok, entry.Enabled)
		}
	}
}

func TestBridgeLocalScanSupportsWorkBuddyCLI(t *testing.T) {
	home := t.TempDir()
	wbDir := filepath.Join(home, ".workbuddy")
	if err := os.MkdirAll(wbDir, 0o700); err != nil {
		t.Fatal(err)
	}
	wbJWT := makeBridgeTestJWT(map[string]any{"iss": "https://www.workbuddy.ai", "email": "local.wb@example.com"})
	wbInfo := fmt.Sprintf("{\n  \"auth\": {\"accessToken\": %q, \"refreshToken\": \"rt_local_wb\", \"domain\": \"www.workbuddy.ai\"},\n  \"account\": {\"email\": \"local.wb@example.com\"}\n}\n", wbJWT)
	if err := os.WriteFile(filepath.Join(wbDir, ".info"), []byte(wbInfo), 0o600); err != nil {
		t.Fatal(err)
	}

	scanner := &LocalKeyScanner{
		lookupEnv: func(string) (string, bool) { return "", false },
		homeDir:   func() (string, error) { return home, nil },
	}
	candidates, _ := scanner.Scan()
	found := false
	for _, cand := range candidates {
		if cand.Provider == "codebuddy" && cand.Kind == "oauth" && strings.Contains(cand.Value, "www.workbuddy.ai") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected ~/.workbuddy/.info candidate, got %+v", candidates)
	}
}
