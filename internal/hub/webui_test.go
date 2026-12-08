package hub

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"unicode/utf8"

	"unified2api/web"
)

func isCJKRune(r rune) bool {
	return (r >= 0x4E00 && r <= 0x9FFF) ||
		(r >= 0x3400 && r <= 0x4DBF) ||
		(r >= 0x3040 && r <= 0x30FF) ||
		(r >= 0xAC00 && r <= 0xD7AF) ||
		(r >= 0xF900 && r <= 0xFAFF)
}

type adminTestProvider struct {
	*mockGatewayProvider
	repoMeta     UpstreamRepoMeta
	hasMirror    bool
	mirrorListen string
	adminHandler http.Handler
}

func (a *adminTestProvider) UpstreamRepo() UpstreamRepoMeta { return a.repoMeta }

func (a *adminTestProvider) MirrorHandler(_ MirrorOptions) (http.Handler, error) {
	return http.NotFoundHandler(), nil
}

func (a *adminTestProvider) MirrorListenAddr() string { return a.mirrorListen }

func (a *adminTestProvider) AdminHandler(_ AdminDeps) http.Handler {
	if a.adminHandler != nil {
		return a.adminHandler
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeAuthJSON(w, http.StatusOK, map[string]any{"path": r.URL.Path, "method": r.Method})
	})
}

func TestEmbeddedWebUICSPAndZeroCJK(t *testing.T) {
	indexBytes, err := fs.ReadFile(web.Assets, "index.html")
	if err != nil {
		t.Fatalf("expected built index.html in embedded web.Assets: %v", err)
	}
	indexHTML := string(indexBytes)
	scriptTagRe := regexp.MustCompile(`(?is)<script\b([^>]*)>`)
	for _, m := range scriptTagRe.FindAllStringSubmatch(indexHTML, -1) {
		if !strings.Contains(strings.ToLower(m[1]), "src=") {
			t.Fatalf("embedded index.html must not contain inline <script> blocks: %s", indexHTML)
		}
	}
	if strings.Contains(indexHTML, "https://") || strings.Contains(indexHTML, "http://") {
		t.Fatalf("embedded index.html must not load external CDN URLs: %s", indexHTML)
	}

	err = fs.WalkDir(web.Assets, ".", func(p string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || d.IsDir() {
			return walkErr
		}
		ext := strings.ToLower(filepath.Ext(p))
		if ext != ".html" && ext != ".js" && ext != ".css" && ext != ".svg" {
			return nil
		}
		raw, err := fs.ReadFile(web.Assets, p)
		if err != nil {
			return err
		}
		if !utf8.Valid(raw) {
			t.Fatalf("asset %s is not valid UTF-8", p)
		}
		for _, r := range string(raw) {
			if isCJKRune(r) {
				t.Fatalf("embedded asset %s contains unexpected CJK rune %U", p, r)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk web.Assets: %v", err)
	}

	store := seedConfig(t, RootConfig{
		Hub: HubConfig{
			Auth:         AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			WebUIEnabled: true,
		},
	})
	reg := NewRegistry()
	p := &adminTestProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "claude", name: "Claude", enabled: true},
		hasMirror:           true,
		mirrorListen:        "127.0.0.1:18789",
	}
	if err := reg.Register(p); err != nil {
		t.Fatalf("register mock provider: %v", err)
	}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Effective: EffectiveListeners{
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
			Mirrors:       map[string]string{"claude": "127.0.0.1:18789"},
		},
	})
	if err != nil {
		t.Fatalf("NewAdminServer: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET / status = %d, want 200", rec.Code)
	}
	csp := rec.Header().Get("Content-Security-Policy")
	if csp == "" || strings.Contains(csp, "'unsafe-inline'") || strings.Contains(csp, "'unsafe-eval'") {
		t.Fatalf("unexpected Content-Security-Policy: %q", csp)
	}
	if !strings.Contains(csp, "frame-ancestors 'none'") {
		t.Fatalf("CSP missing frame-ancestors 'none': %q", csp)
	}
	if !strings.Contains(csp, "http://127.0.0.1:18789") {
		t.Fatalf("CSP frame-src missing configured mirror origin: %q", csp)
	}
	if rec.Header().Get("X-Frame-Options") != "DENY" || rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("missing security headers: X-Frame-Options=%q X-Content-Type-Options=%q",
			rec.Header().Get("X-Frame-Options"), rec.Header().Get("X-Content-Type-Options"))
	}
}

func TestAdminAuthCSRFSettingsKeysUpdatesAndPlayground(t *testing.T) {
	store := seedConfig(t, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	})
	reg := NewRegistry()

	ghServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/repos/acme/mock/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]string{
				"tag_name": "v2.0.0",
				"html_url": "https://github.com/acme/mock/releases/tag/v2.0.0",
			})
		case strings.HasPrefix(r.URL.Path, "/repos/acme/mock/commits/"):
			_ = json.NewEncoder(w).Encode(map[string]any{
				"sha": "999999988888887777777",
				"commit": map[string]any{
					"message":   "feat: new upstream release",
					"committer": map[string]string{"date": "2026-12-08T10:00:00Z"},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer ghServer.Close()

	baseMock := &mockGatewayProvider{
		id:      "opencode",
		name:    "OpenCode2API",
		enabled: true,
		models:  []ProviderModel{{ID: "glm-5", Name: "GLM 5", Provider: "opencode"}},
		handles: map[string]bool{"glm-5": true},
		handlerFn: func(w http.ResponseWriter, _ *http.Request) {
			writeAuthJSON(w, http.StatusOK, map[string]any{
				"id":      "chatcmpl-test-1",
				"choices": []map[string]any{{"message": map[string]string{"content": "ok-reply"}}},
			})
		},
	}
	tp := &adminTestProvider{
		mockGatewayProvider: baseMock,
		repoMeta: UpstreamRepoMeta{
			ProviderID:      "opencode",
			ProviderName:    "OpenCode2API",
			Repo:            "acme/mock",
			RepoURL:         ghServer.URL + "/acme/mock",
			Branch:          "main",
			EmbeddedVersion: "v1.5.2",
			EmbeddedCommit:  "1111111",
		},
	}
	if err := reg.Register(tp); err != nil {
		t.Fatalf("register provider: %v", err)
	}

	keys := NewKeyStore(store)
	auth := NewAuthManager(store, nil)
	updates := NewUpdateCheckerWithOptions(reg, UpdateCheckerOptions{
		HTTPClient: ghServer.Client(),
		APIBaseURL: ghServer.URL,
	})
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     auth,
		Keys:     keys,
		Updates:  updates,
		Effective: EffectiveListeners{
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
	})
	if err != nil {
		t.Fatalf("NewAdminServer: %v", err)
	}
	h := srv.Handler()

	// Unauthenticated overview -> 401
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/hub/overview", nil))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("unauthenticated overview status = %d, want 401", rec.Code)
	}

	// Login -> 200 with cookie + enriched fields
	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.RemoteAddr = "127.0.0.1:41001"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, loginReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("login status = %d, body=%s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie on login")
	}
	sessionCookie := cookies[0]
	var loginPayload struct {
		Authenticated bool   `json:"authenticated"`
		CSRFToken     string `json:"csrf_token"`
		Listeners     struct {
			GatewayListen string `json:"gateway_listen"`
		} `json:"listeners"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &loginPayload); err != nil {
		t.Fatalf("decode login response: %v", err)
	}
	if !loginPayload.Authenticated || loginPayload.CSRFToken == "" || loginPayload.Listeners.GatewayListen != "127.0.0.1:18080" {
		t.Fatalf("unexpected login payload: %+v", loginPayload)
	}

	authedReq := func(method, target, body string, withCSRF bool) *http.Request {
		req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
		req.RemoteAddr = "127.0.0.1:41002"
		req.AddCookie(sessionCookie)
		if withCSRF {
			req.Header.Set("X-CSRF-Token", loginPayload.CSRFToken)
		}
		return req
	}

	// Missing CSRF on mutation -> 403
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/config/reload", `{}`, false))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("reload without CSRF status = %d, want 403", rec.Code)
	}

	// Overview + Providers + Models + Settings + Session
	for _, ep := range []string{"/api/hub/auth/session", "/api/hub/overview", "/api/hub/providers", "/api/hub/models", "/api/hub/settings"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, authedReq(http.MethodGet, ep, "", false))
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s status = %d, body=%s", ep, rec.Code, rec.Body.String())
		}
	}

	// Provider admin mount strips /api/providers/<id> prefix cleanly
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/providers/opencode/monitor", "", false))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"/monitor"`) {
		t.Fatalf("provider admin strip failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// Settings PUT updates listen -> triggers restart_required
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPut, "/api/hub/settings", `{"gateway_listen":"127.0.0.1:28080"}`, true))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"restart_required":true`) || !strings.Contains(rec.Body.String(), `"hub.gateway_listen"`) {
		t.Fatalf("PUT settings failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// API key CRUD
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/api-keys", `{"name":"smoke","scopes":["opencode"]}`, true))
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST api-keys status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var createdKey struct {
		Key    APIKeyView `json:"key"`
		RawKey string     `json:"raw_key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &createdKey); err != nil || createdKey.RawKey == "" || createdKey.Key.ID == "" {
		t.Fatalf("unexpected created key payload: err=%v body=%s", err, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPatch, "/api/hub/api-keys/"+createdKey.Key.ID, `{"enabled":false}`, true))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"enabled":false`) {
		t.Fatalf("PATCH api-key failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodDelete, "/api/hub/api-keys/"+createdKey.Key.ID, "", true))
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE api-key status = %d, want 204", rec.Code)
	}

	// Updates check + 429 cooldown
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/updates/check", `{}`, true))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"any_update":true`) {
		t.Fatalf("first updates/check failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/updates/check", `{}`, true))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("second immediate updates/check status = %d, want 429", rec.Code)
	}

	// Playground inference + 12 req/min limit
	for i := range 12 {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/playground/inference", `{"provider":"opencode","endpoint":"chat","model":"glm-5","prompt":"hi"}`, true))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"ok":true`) {
			t.Fatalf("playground call %d failed: code=%d body=%s", i+1, rec.Code, rec.Body.String())
		}
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/playground/inference", `{"provider":"opencode","endpoint":"chat","model":"glm-5","prompt":"hi"}`, true))
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("13th playground call status = %d, want 429", rec.Code)
	}

	// Account update invalidates session
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPut, "/api/hub/account", `{"current_password":"correct-horse-battery","new_password":"new-horse-battery-pass"}`, true))
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT /api/hub/account status = %d, body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodGet, "/api/hub/auth/session", "", false))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("old session after password update status = %d, want 401", rec.Code)
	}
}

func TestClaudeConfigPutReportsMirrorRestartFields(t *testing.T) {
	store := seedConfig(t, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
		Providers: map[ProviderID]ProviderEntry{
			"claude": {
				Enabled: true,
				Mirror: &MirrorConfig{
					Enabled:          true,
					Listen:           "127.0.0.1:18789",
					LegacyAPIEnabled: false,
				},
				Config: json.RawMessage(`{"retry_count":2}`),
			},
		},
	})

	retryCount := 2
	claudeAdmin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/config" {
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPut {
			var patch struct {
				RetryCount *int          `json:"retry_count"`
				Mirror     *MirrorConfig `json:"mirror"`
			}
			if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
				writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
			if patch.RetryCount != nil {
				retryCount = *patch.RetryCount
			}
			if patch.Mirror != nil {
				if patch.Mirror.Listen == "bad-addr" {
					writeAuthJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid mirror listen address"})
					return
				}
				if err := store.SaveProviderMirror("claude", *patch.Mirror); err != nil {
					writeAuthError(w, http.StatusInternalServerError, "save_failed", err.Error())
					return
				}
			}
		}
		var mirror MirrorConfig
		if entry, ok := store.ProviderEntry("claude"); ok && entry.Mirror != nil {
			mirror = *entry.Mirror
		}
		raw, _ := json.Marshal(map[string]any{
			"config": map[string]any{
				"retry_count": retryCount,
				"mirror":      mirror,
			},
		})
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Length", "999999") // verify wrapper drops stale Content-Length
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(raw)
	})

	reg := NewRegistry()
	p := &adminTestProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "claude", name: "Claude", enabled: true},
		hasMirror:           true,
		mirrorListen:        "127.0.0.1:18789",
		adminHandler:        claudeAdmin,
	}
	if err := reg.Register(p); err != nil {
		t.Fatalf("register claude mock: %v", err)
	}

	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Effective: EffectiveListeners{
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
			Mirrors:       map[string]string{"claude": "127.0.0.1:18789"},
		},
	})
	if err != nil {
		t.Fatalf("NewAdminServer: %v", err)
	}
	h := srv.Handler()

	// Login to obtain session cookie + CSRF token.
	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.RemoteAddr = "127.0.0.1:41010"
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login = %d: %s", loginRec.Code, loginRec.Body.String())
	}
	sessionCookie := loginRec.Result().Cookies()[0]
	var loginPayload struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginPayload); err != nil {
		t.Fatalf("decode login: %v", err)
	}

	doReq := func(method, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, "/api/providers/claude/config", bytes.NewBufferString(body))
		req.RemoteAddr = "127.0.0.1:41011"
		req.AddCookie(sessionCookie)
		if method != http.MethodGet {
			req.Header.Set("X-CSRF-Token", loginPayload.CSRFToken)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	type configResp struct {
		Config struct {
			RetryCount int          `json:"retry_count"`
			Mirror     MirrorConfig `json:"mirror"`
		} `json:"config"`
		RestartRequired *bool    `json:"restart_required"`
		RestartFields   []string `json:"restart_fields"`
	}

	// 1. GET /api/providers/claude/config reports restart_required=false and empty slice.
	rec := doReq(http.MethodGet, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET claude config = %d: %s", rec.Code, rec.Body.String())
	}
	var got configResp
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode GET response: %v", err)
	}
	if got.RestartRequired == nil || *got.RestartRequired || got.RestartFields == nil || len(got.RestartFields) != 0 {
		t.Fatalf("GET initial restart fields = (%v, %#v), want (false, [])", got.RestartRequired, got.RestartFields)
	}

	// 2. PUT non-mirror field keeps restart_required=false.
	rec = doReq(http.MethodPut, `{"retry_count":4}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT non-mirror = %d: %s", rec.Code, rec.Body.String())
	}
	got = configResp{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode non-mirror PUT: %v", err)
	}
	if got.Config.RetryCount != 4 || got.RestartRequired == nil || *got.RestartRequired || len(got.RestartFields) != 0 {
		t.Fatalf("non-mirror PUT = %+v, want retry_count=4 restart_required=false", got)
	}

	// 3. PUT changing mirror.listen reports restart_required=true and ["mirror.listen"].
	rec = doReq(http.MethodPut, `{"mirror":{"enabled":true,"listen":"127.0.0.1:18790","legacy_api_enabled":false}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT mirror.listen = %d: %s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Content-Length") == "999999" {
		t.Fatalf("stale Content-Length header was not cleared")
	}
	got = configResp{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode mirror.listen PUT: %v", err)
	}
	if got.RestartRequired == nil || !*got.RestartRequired || strings.Join(got.RestartFields, ",") != "mirror.listen" {
		t.Fatalf("mirror.listen PUT restart = (%v, %v), want (true, [mirror.listen])", got.RestartRequired, got.RestartFields)
	}

	// 4. PUT changing all mirror fields reports all three fields.
	rec = doReq(http.MethodPut, `{"mirror":{"enabled":false,"listen":"127.0.0.1:18790","legacy_api_enabled":true}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT all mirror fields = %d: %s", rec.Code, rec.Body.String())
	}
	got = configResp{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode all mirror PUT: %v", err)
	}
	if got.RestartRequired == nil || !*got.RestartRequired || strings.Join(got.RestartFields, ",") != "mirror.enabled,mirror.listen,mirror.legacy_api_enabled" {
		t.Fatalf("all mirror PUT restart = (%v, %v), want (true, [mirror.enabled mirror.listen mirror.legacy_api_enabled])", got.RestartRequired, got.RestartFields)
	}

	// 5. PUT reverting mirror back to startup values clears restart_required.
	rec = doReq(http.MethodPut, `{"mirror":{"enabled":true,"listen":"127.0.0.1:18789","legacy_api_enabled":false}}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT revert mirror = %d: %s", rec.Code, rec.Body.String())
	}
	got = configResp{}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode revert mirror PUT: %v", err)
	}
	if got.RestartRequired == nil || *got.RestartRequired || len(got.RestartFields) != 0 {
		t.Fatalf("revert mirror PUT restart = (%v, %v), want (false, [])", got.RestartRequired, got.RestartFields)
	}

	// 6. Error response passes through unmodified with status 400.
	rec = doReq(http.MethodPut, `{"mirror":{"enabled":true,"listen":"bad-addr","legacy_api_enabled":false}}`)
	if rec.Code != http.StatusBadRequest || strings.Contains(rec.Body.String(), "restart_required") {
		t.Fatalf("400 error should pass through untouched: code=%d body=%s", rec.Code, rec.Body.String())
	}
}
