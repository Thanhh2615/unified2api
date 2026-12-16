package hub

import (
	"bytes"
	"encoding/json"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"unified2api/internal/security"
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
	var auditLog bytes.Buffer
	srv, err := NewAdminServer(AdminServerOptions{
		Logger:   slog.New(slog.NewJSONHandler(&auditLog, nil)),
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

	// API key reveal requires CSRF and valid admin password.
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/api-keys/"+createdKey.Key.ID+"/reveal", `{"password":"correct-horse-battery"}`, false))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST api-key reveal without CSRF status = %d, want 403", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/api-keys/"+createdKey.Key.ID+"/reveal", `{"password":"wrong-password"}`, true))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST api-key reveal wrong password status = %d, want 403", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/api-keys/nonexistent-key/reveal", `{"password":"correct-horse-battery"}`, true))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("POST api-key reveal missing key status = %d, want 404", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, authedReq(http.MethodPost, "/api/hub/api-keys/"+createdKey.Key.ID+"/reveal", `{"password":"correct-horse-battery"}`, true))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST api-key reveal status = %d, body=%s", rec.Code, rec.Body.String())
	}
	if gotCC := rec.Header().Get("Cache-Control"); gotCC != "no-store" {
		t.Fatalf("POST api-key reveal Cache-Control = %q, want no-store", gotCC)
	}
	var revealedKey struct {
		ID     string `json:"id"`
		RawKey string `json:"raw_key"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &revealedKey); err != nil || revealedKey.RawKey != createdKey.RawKey || revealedKey.ID != createdKey.Key.ID {
		t.Fatal("revealed key does not match the created key")
	}
	logs := auditLog.String()
	if strings.Count(logs, `"event":"api_key_revealed"`) != 1 || !strings.Contains(logs, `"key_id":"`+createdKey.Key.ID+`"`) {
		t.Error("expected one audit event for the successful reveal only")
	}
	if strings.Contains(logs, createdKey.RawKey) || strings.Contains(logs, "correct-horse-battery") || strings.Contains(logs, "wrong-password") {
		t.Error("reveal audit log must not contain credentials")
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

func TestAdminSettingsPublicGatewayURLUpdatesWithoutRestart(t *testing.T) {
	store := seedConfig(t, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
	})
	reg := NewRegistry()
	if err := reg.Register(&adminTestProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "claude", name: "Claude", enabled: true},
	}); err != nil {
		t.Fatalf("register provider: %v", err)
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
		},
	})
	if err != nil {
		t.Fatalf("NewAdminServer: %v", err)
	}
	h := srv.Handler()

	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.RemoteAddr = "127.0.0.1:41020"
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

	do := func(method, target, body string, withCSRF bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
		req.RemoteAddr = "127.0.0.1:41021"
		req.AddCookie(sessionCookie)
		if withCSRF {
			req.Header.Set("X-CSRF-Token", loginPayload.CSRFToken)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	rec := do(http.MethodPut, "/api/hub/settings", `{"public_gateway_url":"https://api.example.com/"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT settings = %d: %s", rec.Code, rec.Body.String())
	}
	var settings hubSettingsView
	if err := json.Unmarshal(rec.Body.Bytes(), &settings); err != nil {
		t.Fatalf("decode settings: %v", err)
	}
	if settings.PublicGatewayURL != "https://api.example.com" {
		t.Fatalf("public_gateway_url = %q, want https://api.example.com", settings.PublicGatewayURL)
	}
	if settings.RestartRequired {
		t.Fatalf("public_gateway_url must not require a restart, got %v", settings.RestartFields)
	}

	var session struct {
		Listeners listenerSummary `json:"listeners"`
	}
	rec = do(http.MethodGet, "/api/hub/auth/session", "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET session = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &session); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if session.Listeners.PublicGatewayURL != "https://api.example.com" {
		t.Fatalf("session listeners.public_gateway_url = %q", session.Listeners.PublicGatewayURL)
	}

	var overview struct {
		Listeners listenerSummary `json:"listeners"`
	}
	rec = do(http.MethodGet, "/api/hub/overview", "", false)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET overview = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &overview); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if overview.Listeners.PublicGatewayURL != "https://api.example.com" {
		t.Fatalf("overview listeners.public_gateway_url = %q", overview.Listeners.PublicGatewayURL)
	}

	rec = do(http.MethodPut, "/api/hub/settings", `{"public_gateway_url":"javascript:alert(1)"}`, true)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT invalid public_gateway_url = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if got := store.Snapshot().Hub.PublicGatewayURL; got != "https://api.example.com" {
		t.Fatalf("rejected update changed stored public_gateway_url to %q", got)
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

type secretAdminTestProvider struct {
	*mockGatewayProvider
	mu           sync.Mutex
	secrets      []string
	deps         AdminDeps
	flusherSeen  bool
	controllerOK bool
}

func (p *secretAdminTestProvider) Secrets() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.secrets)
}

func (p *secretAdminTestProvider) addSecret(secret string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.secrets = append(p.secrets, secret)
}

func (p *secretAdminTestProvider) AdminHandler(deps AdminDeps) http.Handler {
	p.mu.Lock()
	p.deps = deps
	p.mu.Unlock()
	mux := http.NewServeMux()
	mux.HandleFunc("POST /add-secret", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Secret string `json:"secret"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || strings.TrimSpace(body.Secret) == "" {
			writeAuthError(w, http.StatusBadRequest, "invalid_request", "secret required")
			return
		}
		p.addSecret(body.Secret)
		if f, ok := w.(http.Flusher); ok {
			p.flusherSeen = true
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"ok":true}`))
			f.Flush()
		}
		if err := http.NewResponseController(w).Flush(); err == nil {
			p.controllerOK = true
		}
	})
	return mux
}

func TestProviderAdminMutationRefreshesGlobalRedactorWithoutClobbering(t *testing.T) {
	redactor := security.NewRedactor()
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
	}, redactor)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	p1 := &secretAdminTestProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "p1", name: "Provider One", enabled: true},
		secrets:             []string{"sec-p1"},
	}
	p2 := &secretAdminTestProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "p2", name: "Provider Two", enabled: true},
	}

	reg := NewRegistry()
	if err := reg.Register(p1); err != nil {
		t.Fatalf("register p1: %v", err)
	}
	if err := reg.Register(p2); err != nil {
		t.Fatalf("register p2: %v", err)
	}
	store.RefreshRedactor(reg.AllSecrets()...)

	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
	})
	if err != nil {
		t.Fatalf("NewAdminServer: %v", err)
	}
	h := srv.Handler()

	// Login to obtain session cookie and CSRF token.
	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.RemoteAddr = "127.0.0.1:41050"
	loginRec := httptest.NewRecorder()
	h.ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login failed: %d %s", loginRec.Code, loginRec.Body.String())
	}
	sessionCookie := loginRec.Result().Cookies()[0]
	var loginPayload struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(loginRec.Body.Bytes(), &loginPayload); err != nil {
		t.Fatalf("decode login: %v", err)
	}

	// Mutation on p2 adds sec-p2-new; Hub wrapper must refresh global redactor preserving p1's secret and Flusher.
	req := httptest.NewRequest(http.MethodPost, "/api/providers/p2/add-secret", strings.NewReader(`{"secret":"sec-p2-new"}`))
	req.RemoteAddr = "127.0.0.1:41051"
	req.AddCookie(sessionCookie)
	req.Header.Set("X-CSRF-Token", loginPayload.CSRFToken)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("POST add-secret status = %d, want 201: %s", rec.Code, rec.Body.String())
	}
	if !p2.flusherSeen || !p2.controllerOK {
		t.Fatalf("expected http.Flusher and ResponseController.Flush support through wrapper: flusher=%v controller=%v", p2.flusherSeen, p2.controllerOK)
	}

	// Verify HTTP 2xx mutation itself refreshed global redactor before async callback.
	afterMutation := redactor.Scrub("sec-p1 sec-p2-new")
	for _, leaked := range []string{"sec-p1", "sec-p2-new"} {
		if strings.Contains(afterMutation, leaked) {
			t.Fatalf("redactor failed to scrub %q after HTTP mutation: got %q", leaked, afterMutation)
		}
	}

	// Async secret addition (e.g., OAuth callback) invokes deps.RefreshSecrets().
	if p2.deps.RefreshSecrets == nil {
		t.Fatal("expected AdminDeps.RefreshSecrets callback to be wired")
	}
	p2.addSecret("sec-p2-oauth")
	p2.deps.RefreshSecrets()

	scrubbed := redactor.Scrub("sec-p1 sec-p2-new sec-p2-oauth")
	for _, leaked := range []string{"sec-p1", "sec-p2-new", "sec-p2-oauth"} {
		if strings.Contains(scrubbed, leaked) {
			t.Fatalf("redactor failed to scrub %q: got %q", leaked, scrubbed)
		}
	}
}

func TestAdminProductionUpdatesHealthzAndApplyGuards(t *testing.T) {
	newBin := []byte("MZ-production-v1.3.0")
	newHash := testSHA256Hex(newBin)

	var ghSrv *httptest.Server
	ghSrv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/Thanhh2615/unified2api/releases/latest":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tag_name":     "v1.3.0",
				"name":         "v1.3.0",
				"body":         "Release notes",
				"html_url":     "https://github.com/Thanhh2615/unified2api/releases/tag/v1.3.0",
				"published_at": "2026-12-12T10:00:00Z",
				"assets": []map[string]any{
					{
						"name":                 "unified2api-windows-amd64.exe",
						"browser_download_url": ghSrv.URL + "/dl/unified2api-windows-amd64.exe",
						"size":                 len(newBin),
						"digest":               "sha256:" + newHash,
					},
				},
			})
		case "/dl/unified2api-windows-amd64.exe":
			_, _ = w.Write(newBin)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	store := seedConfig(t, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
	})
	reg := NewRegistry()

	loginAndHelper := func(h http.Handler) func(method, target, body string, withCSRF bool) *httptest.ResponseRecorder {
		loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
		loginReq.RemoteAddr = "127.0.0.1:41090"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, loginReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
		}
		cookie := rec.Result().Cookies()[0]
		var lp struct {
			CSRFToken string `json:"csrf_token"`
			Channel   string `json:"channel"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &lp); err != nil {
			t.Fatalf("decode login: %v", err)
		}
		return func(method, target, body string, withCSRF bool) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, target, bytes.NewBufferString(body))
			req.RemoteAddr = "127.0.0.1:41091"
			req.AddCookie(cookie)
			if withCSRF {
				req.Header.Set("X-CSRF-Token", lp.CSRFToken)
			}
			r := httptest.NewRecorder()
			h.ServeHTTP(r, req)
			return r
		}
	}

	// 1. Dev channel server rejects POST /api/hub/updates/apply with 403.
	devSrv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		Channel:  ChannelDev,
	})
	if err != nil {
		t.Fatalf("NewAdminServer(dev): %v", err)
	}
	doDev := loginAndHelper(devSrv.Handler())
	rec := doDev(http.MethodPost, "/api/hub/updates/apply", `{"version":"v1.3.0"}`, true)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("dev apply status = %d, want 403: %s", rec.Code, rec.Body.String())
	}

	// 2. Production channel server serves /api/hub/healthz, channel in session/overview, 1 release item, and apply.
	workDir := t.TempDir()
	exePath := filepath.Join(workDir, "unified2api.exe")
	if err := os.WriteFile(exePath, []byte("MZ-old-v1.1.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	prodChecker := NewReleaseUpdateChecker(ReleaseUpdateOptions{
		Repo:           DefaultReleaseRepo,
		CurrentVersion: "v1.1.0",
		HTTPClient:     ghSrv.Client(),
		APIBaseURL:     ghSrv.URL,
		GOOS:           "windows",
		GOARCH:         "amd64",
	})
	restarted := false
	prodApplier := NewReleaseApplier(ReleaseApplierOptions{
		Checker:                 prodChecker,
		DataDir:                 filepath.Join(workDir, "data"),
		ExecutablePath:          exePath,
		HTTPClient:              ghSrv.Client(),
		GOOS:                    "windows",
		AllowInsecureURLForTest: true,
		OnRestart:               func() { restarted = true },
	})
	prodSrv, err := NewAdminServer(AdminServerOptions{
		Store:          store,
		Registry:       reg,
		Auth:           NewAuthManager(store, nil),
		Keys:           NewKeyStore(store),
		Channel:        ChannelProduction,
		Updates:        prodChecker,
		ReleaseApplier: prodApplier,
	})
	if err != nil {
		t.Fatalf("NewAdminServer(prod): %v", err)
	}
	ph := prodSrv.Handler()

	// Unauthenticated GET /api/hub/healthz returns 200 JSON with version and channel.
	hzRec := httptest.NewRecorder()
	ph.ServeHTTP(hzRec, httptest.NewRequest(http.MethodGet, "/api/hub/healthz", nil))
	if hzRec.Code != http.StatusOK || !strings.Contains(hzRec.Body.String(), `"channel":"production"`) {
		t.Fatalf("GET /api/hub/healthz = %d %s", hzRec.Code, hzRec.Body.String())
	}

	doProd := loginAndHelper(ph)
	rec = doProd(http.MethodGet, "/api/hub/auth/session", "", false)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"channel":"production"`) {
		t.Fatalf("session missing production channel: %d %s", rec.Code, rec.Body.String())
	}
	rec = doProd(http.MethodGet, "/api/hub/overview", "", false)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"channel":"production"`) {
		t.Fatalf("overview missing production channel: %d %s", rec.Code, rec.Body.String())
	}
	rec = doProd(http.MethodGet, "/api/hub/updates", "", false)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"provider_id":"app"`) || !strings.Contains(rec.Body.String(), `"any_update":true`) {
		t.Fatalf("prod /api/hub/updates unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// Missing CSRF on apply -> 403.
	rec = doProd(http.MethodPost, "/api/hub/updates/apply", `{"version":"v1.3.0"}`, false)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("apply without CSRF status = %d, want 403", rec.Code)
	}

	// Valid apply (supervised) -> 200 applied + restarting:true.
	rec = doProd(http.MethodPost, "/api/hub/updates/apply", `{"version":"v1.3.0"}`, true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"applied":true`) || !strings.Contains(rec.Body.String(), `"restarting":true`) || !restarted {
		t.Fatalf("prod apply failed: code=%d restarted=%v body=%s", rec.Code, restarted, rec.Body.String())
	}

	// 3. Standalone production server (OnRestart: nil) returns explicit restarting:false + reason:manual_restart_required.
	standaloneDir := t.TempDir()
	standaloneExe := filepath.Join(standaloneDir, "unified2api.exe")
	if err := os.WriteFile(standaloneExe, []byte("MZ-old-standalone-v1.1.0"), 0o755); err != nil {
		t.Fatal(err)
	}
	standaloneApplier := NewReleaseApplier(ReleaseApplierOptions{
		Checker:                 prodChecker,
		DataDir:                 filepath.Join(standaloneDir, "data"),
		ExecutablePath:          standaloneExe,
		HTTPClient:              ghSrv.Client(),
		GOOS:                    "windows",
		GOARCH:                  "amd64",
		AllowInsecureURLForTest: true,
		OnRestart:               nil,
	})
	standaloneSrv, err := NewAdminServer(AdminServerOptions{
		Store:          store,
		Registry:       reg,
		Auth:           NewAuthManager(store, nil),
		Keys:           NewKeyStore(store),
		Channel:        ChannelProduction,
		Updates:        prodChecker,
		ReleaseApplier: standaloneApplier,
	})
	if err != nil {
		t.Fatalf("NewAdminServer(standalone): %v", err)
	}
	doStandalone := loginAndHelper(standaloneSrv.Handler())
	rec = doStandalone(http.MethodPost, "/api/hub/updates/apply", `{"version":"v1.3.0"}`, true)
	body := rec.Body.String()
	if rec.Code != http.StatusOK ||
		!strings.Contains(body, `"applied":true`) ||
		!strings.Contains(body, `"restarting":false`) ||
		!strings.Contains(body, `"reason":"manual_restart_required"`) {
		t.Fatalf("standalone apply unexpected: code=%d body=%s", rec.Code, body)
	}
}

func TestAdminHealthzBootIDAndRestartEndpoint(t *testing.T) {
	store := seedConfig(t, RootConfig{
		Hub: HubConfig{
			Auth:          AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			GatewayListen: "127.0.0.1:18080",
			WebUIListen:   "127.0.0.1:18081",
			WebUIEnabled:  true,
		},
	})
	reg := NewRegistry()
	if err := reg.Register(&adminTestProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "opencode", name: "OpenCode", enabled: true},
	}); err != nil {
		t.Fatalf("register provider: %v", err)
	}

	loginHelper := func(h http.Handler) func(method, path, body string, withCSRF bool) *httptest.ResponseRecorder {
		loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
		loginReq.RemoteAddr = "127.0.0.1:41210"
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, loginReq)
		if rec.Code != http.StatusOK {
			t.Fatalf("login failed: %d %s", rec.Code, rec.Body.String())
		}
		cookie := rec.Result().Cookies()[0]
		var payload struct {
			CSRFToken string `json:"csrf_token"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode login: %v", err)
		}
		return func(method, target, body string, withCSRF bool) *httptest.ResponseRecorder {
			req := httptest.NewRequest(method, target, strings.NewReader(body))
			req.RemoteAddr = "127.0.0.1:41211"
			req.AddCookie(cookie)
			if withCSRF {
				req.Header.Set("X-CSRF-Token", payload.CSRFToken)
			}
			out := httptest.NewRecorder()
			h.ServeHTTP(out, req)
			return out
		}
	}

	// 1. Supervised mode (OnRestart wired).
	var restartCount atomic.Int32
	restartCalled := make(chan struct{}, 2)
	supervisedSrv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
		OnRestart: func() {
			restartCount.Add(1)
			select {
			case restartCalled <- struct{}{}:
			default:
			}
		},
	})
	if err != nil {
		t.Fatalf("NewAdminServer(supervised): %v", err)
	}
	sh := supervisedSrv.Handler()

	hzRec := httptest.NewRecorder()
	sh.ServeHTTP(hzRec, httptest.NewRequest(http.MethodGet, "/api/hub/healthz", nil))
	if hzRec.Code != http.StatusOK {
		t.Fatalf("healthz status = %d", hzRec.Code)
	}
	var hz struct {
		Status string `json:"status"`
		BootID string `json:"boot_id"`
	}
	if err := json.Unmarshal(hzRec.Body.Bytes(), &hz); err != nil {
		t.Fatalf("decode healthz: %v", err)
	}
	if hz.Status != "ok" || strings.TrimSpace(hz.BootID) == "" {
		t.Fatalf("expected non-empty boot_id in healthz, got: %s", hzRec.Body.String())
	}

	doSup := loginHelper(sh)
	if rec := doSup(http.MethodGet, "/api/hub/auth/session", "", false); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"restart_supported":true`) {
		t.Fatalf("session restart_supported unexpected: %d %s", rec.Code, rec.Body.String())
	}
	if rec := doSup(http.MethodGet, "/api/hub/overview", "", false); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"restart_supported":true`) {
		t.Fatalf("overview restart_supported unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// Missing CSRF -> 403.
	if rec := doSup(http.MethodPost, "/api/hub/restart", `{}`, false); rec.Code != http.StatusForbidden {
		t.Fatalf("restart without CSRF = %d, want 403", rec.Code)
	}

	// Valid restart -> 200 restarting:true + boot_id, triggers OnRestart once.
	rec := doSup(http.MethodPost, "/api/hub/restart", `{}`, true)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"restarting":true`) || !strings.Contains(rec.Body.String(), hz.BootID) {
		t.Fatalf("POST /api/hub/restart unexpected: %d %s", rec.Code, rec.Body.String())
	}

	// Duplicate restart while in progress -> 409.
	dupRec := doSup(http.MethodPost, "/api/hub/restart", `{}`, true)
	if dupRec.Code != http.StatusConflict || !strings.Contains(dupRec.Body.String(), `"restart_in_progress"`) {
		t.Fatalf("duplicate restart = %d %s, want 409 restart_in_progress", dupRec.Code, dupRec.Body.String())
	}

	select {
	case <-restartCalled:
	case <-time.After(2 * time.Second):
		t.Fatal("expected OnRestart callback to fire")
	}
	if got := restartCount.Load(); got != 1 {
		t.Fatalf("restartCount = %d, want 1", got)
	}

	// 2. Standalone mode (OnRestart: nil).
	standaloneSrv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
	})
	if err != nil {
		t.Fatalf("NewAdminServer(standalone): %v", err)
	}
	doStandalone := loginHelper(standaloneSrv.Handler())
	if rec := doStandalone(http.MethodGet, "/api/hub/auth/session", "", false); rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"restart_supported":false`) {
		t.Fatalf("standalone session restart_supported unexpected: %d %s", rec.Code, rec.Body.String())
	}
	manRec := doStandalone(http.MethodPost, "/api/hub/restart", `{}`, true)
	if manRec.Code != http.StatusOK || !strings.Contains(manRec.Body.String(), `"restarting":false`) || !strings.Contains(manRec.Body.String(), `"manual":true`) || !strings.Contains(manRec.Body.String(), `"manual_restart_required"`) {
		t.Fatalf("standalone restart unexpected: %d %s", manRec.Code, manRec.Body.String())
	}
}

func TestAdminModelsFilterByProvider(t *testing.T) {
	store := seedConfig(t, RootConfig{
		Hub: HubConfig{
			Auth:         AuthConfig{Username: "admin", Password: "correct-horse-battery"},
			WebUIEnabled: true,
		},
	})
	reg := NewRegistry()
	geminiProv := &adminTestProvider{
		mockGatewayProvider: &mockGatewayProvider{
			id:      "gemini",
			name:    "Gemini",
			enabled: true,
			models: []ProviderModel{
				{ID: "gemini-3.8-flash", Name: "Gemini 3.8 Flash", OwnedBy: "google", Provider: "gemini"},
				{ID: "gemini-only", Name: "Gemini Only", OwnedBy: "google", Provider: "gemini"},
			},
		},
	}
	cbProv := &adminTestProvider{
		mockGatewayProvider: &mockGatewayProvider{
			id:      "codebuddy",
			name:    "CodeBuddy",
			enabled: true,
			models: []ProviderModel{
				{ID: "deepseek-v4.1-flash", Name: "DeepSeek V4.1 Flash", OwnedBy: "codebuddy", Provider: "codebuddy"},
				{ID: "gemini-3.8-flash", Name: "Gemini 3.8 Flash", OwnedBy: "codebuddy", Provider: "codebuddy"},
			},
		},
	}
	if err := reg.Register(geminiProv); err != nil {
		t.Fatalf("register gemini: %v", err)
	}
	if err := reg.Register(cbProv); err != nil {
		t.Fatalf("register codebuddy: %v", err)
	}
	srv, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     NewAuthManager(store, nil),
		Keys:     NewKeyStore(store),
	})
	if err != nil {
		t.Fatalf("NewAdminServer: %v", err)
	}

	// Login to get authenticated session cookie.
	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login", strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.Header.Set("Content-Type", "application/json")
	loginRec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(loginRec, loginReq)
	if loginRec.Code != http.StatusOK {
		t.Fatalf("login status=%d body=%s", loginRec.Code, loginRec.Body.String())
	}
	cookies := loginRec.Result().Cookies()

	// Scoped request: GET /api/hub/models?provider=codebuddy must return ONLY codebuddy models
	// with provider="codebuddy" and providers=["codebuddy"] (never gemini+codebuddy or gemini-only).
	req := httptest.NewRequest(http.MethodGet, "/api/hub/models?provider=codebuddy", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/hub/models?provider=codebuddy status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Models []struct {
			ID        string   `json:"id"`
			Provider  string   `json:"provider"`
			Providers []string `json:"providers"`
		} `json:"models"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode models: %v", err)
	}
	if len(payload.Models) != 2 {
		t.Fatalf("expected 2 codebuddy models, got %d: %+v", len(payload.Models), payload.Models)
	}
	for _, m := range payload.Models {
		if m.Provider != "codebuddy" || len(m.Providers) != 1 || m.Providers[0] != "codebuddy" {
			t.Fatalf("expected provider=codebuddy & providers=[codebuddy] for %s, got provider=%q providers=%v", m.ID, m.Provider, m.Providers)
		}
	}
}
