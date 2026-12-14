package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"unified2api/internal/hub"
	claudeconfig "unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/repository"
	"unified2api/internal/security"
)

func TestMirrorHandlerLaunchTicketAndCSPAndRootRedirect(t *testing.T) {
	broker := hub.NewMirrorBroker()
	opts := hub.MirrorOptions{
		ValidateCredential: broker.ValidateCredential,
		ConsumeTicket:      broker.ConsumeTicket,
		WebUIOrigins:       func() []string { return []string{"http://127.0.0.1:8081"} },
		LegacyAPIEnabled:   false,
	}
	h := NewMirrorHandler(opts)

	// Root redirects to primary WebUI pool page.
	rootRec := httptest.NewRecorder()
	h.ServeHTTP(rootRec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rootRec.Code != http.StatusFound {
		t.Fatalf("GET / status = %d, want 302", rootRec.Code)
	}
	if loc := rootRec.Header().Get("Location"); loc != "http://127.0.0.1:8081/#claude/pool" {
		t.Fatalf("GET / Location = %q, want http://127.0.0.1:8081/#claude/pool", loc)
	}
	if csp := rootRec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'self' http://127.0.0.1:8081") {
		t.Fatalf("GET / CSP = %q", csp)
	}

	// Launch with empty email redirects to /pool and sets mirror cookie without Secure over HTTP.
	tEmpty, err := broker.IssueTicket("")
	if err != nil {
		t.Fatal(err)
	}
	launchEmptyRec := httptest.NewRecorder()
	h.ServeHTTP(launchEmptyRec, httptest.NewRequest(http.MethodGet, "/__hub_launch?ticket="+tEmpty, nil))
	if launchEmptyRec.Code != http.StatusFound || launchEmptyRec.Header().Get("Location") != "/pool" {
		t.Fatalf("GET /__hub_launch (empty email) = (%d, %q), want (302, /pool)", launchEmptyRec.Code, launchEmptyRec.Header().Get("Location"))
	}

	// Launch with email redirects to account target and sets HttpOnly SameSite=Lax non-Secure cookie.
	tEmail, err := broker.IssueTicket("alice@example.com")
	if err != nil {
		t.Fatal(err)
	}
	launchRec := httptest.NewRecorder()
	h.ServeHTTP(launchRec, httptest.NewRequest(http.MethodGet, "/__hub_launch?ticket="+tEmail, nil))
	if launchRec.Code != http.StatusFound {
		t.Fatalf("GET /__hub_launch status = %d, want 302", launchRec.Code)
	}
	var mirrorCookie *http.Cookie
	for _, c := range launchRec.Result().Cookies() {
		if c.Name == hub.MirrorCookieName {
			mirrorCookie = c
			break
		}
	}
	if mirrorCookie == nil || mirrorCookie.Value == "" {
		t.Fatalf("missing %s cookie", hub.MirrorCookieName)
	}
	if !mirrorCookie.HttpOnly || mirrorCookie.SameSite != http.SameSiteLaxMode || mirrorCookie.Path != "/" || mirrorCookie.Secure {
		t.Fatalf("unexpected mirror cookie flags: %+v", mirrorCookie)
	}
	if !broker.ValidateCredential(mirrorCookie.Value) {
		t.Fatal("cookie value not accepted by broker")
	}

	// Replay ticket without session cookie -> 401.
	replayRec := httptest.NewRecorder()
	h.ServeHTTP(replayRec, httptest.NewRequest(http.MethodGet, "/__hub_launch?ticket="+tEmail, nil))
	if replayRec.Code != http.StatusUnauthorized {
		t.Fatalf("replayed ticket status = %d, want 401", replayRec.Code)
	}

	// Replay ticket WITH an already-valid session cookie -> 302 to /new (when pool_acct is set) or /pool.
	authReplayWithAcctRec := httptest.NewRecorder()
	authReplayWithAcctReq := httptest.NewRequest(http.MethodGet, "/__hub_launch?ticket="+tEmail, nil)
	authReplayWithAcctReq.AddCookie(mirrorCookie)
	authReplayWithAcctReq.AddCookie(&http.Cookie{Name: "pool_acct", Value: "alice@example.com"})
	h.ServeHTTP(authReplayWithAcctRec, authReplayWithAcctReq)
	if authReplayWithAcctRec.Code != http.StatusFound || authReplayWithAcctRec.Header().Get("Location") != "/new" {
		t.Fatalf("authenticated replay (with pool_acct) = (%d, %q), want (302, /new)", authReplayWithAcctRec.Code, authReplayWithAcctRec.Header().Get("Location"))
	}

	authReplayPoolRec := httptest.NewRecorder()
	authReplayPoolReq := httptest.NewRequest(http.MethodGet, "/__hub_launch?ticket="+tEmail, nil)
	authReplayPoolReq.AddCookie(mirrorCookie)
	h.ServeHTTP(authReplayPoolRec, authReplayPoolReq)
	if authReplayPoolRec.Code != http.StatusFound || authReplayPoolRec.Header().Get("Location") != "/pool" {
		t.Fatalf("authenticated replay (no pool_acct) = (%d, %q), want (302, /pool)", authReplayPoolRec.Code, authReplayPoolRec.Header().Get("Location"))
	}

	// Invalid ticket without session cookie -> 401.
	badRec := httptest.NewRecorder()
	h.ServeHTTP(badRec, httptest.NewRequest(http.MethodGet, "/__hub_launch?ticket=invalid", nil))
	if badRec.Code != http.StatusUnauthorized {
		t.Fatalf("invalid ticket status = %d, want 401", badRec.Code)
	}
}

func TestMirrorHandlerLegacyAPIGating(t *testing.T) {
	called := false
	apiHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		called = true
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"object":"list","data":[]}`))
	})

	disabled := NewMirrorHandler(hub.MirrorOptions{
		ValidateCredential: func(string) bool { return true },
		LegacyAPIEnabled:   false,
		APIHandler:         apiHandler,
	})
	rec1 := httptest.NewRecorder()
	disabled.ServeHTTP(rec1, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if called || rec1.Code != http.StatusNotFound {
		t.Fatalf("disabled legacy API called=%v status=%d, want called=false status=404", called, rec1.Code)
	}

	enabled := NewMirrorHandler(hub.MirrorOptions{
		ValidateCredential: func(string) bool { return true },
		LegacyAPIEnabled:   true,
		APIHandler:         apiHandler,
	})
	rec2 := httptest.NewRecorder()
	enabled.ServeHTTP(rec2, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if !called || rec2.Code != http.StatusOK {
		t.Fatalf("enabled legacy API called=%v status=%d, want called=true status=200", called, rec2.Code)
	}
}

func TestMirrorHandlerLegacyAPIAuthAndErrorEnvelope(t *testing.T) {
	resolveCalls := 0
	apiCalls := 0
	h := NewMirrorHandler(hub.MirrorOptions{
		ValidateCredential: func(string) bool { return true },
		LegacyAPIEnabled:   true,
		ResolveAPIKey: func(token string) (hub.APIKeyRecord, bool) {
			resolveCalls++
			if token == "sk-valid" {
				return hub.APIKeyRecord{ID: "key-1", Name: "Valid", Enabled: true, Scopes: []string{"claude"}}, true
			}
			return hub.APIKeyRecord{}, false
		},
		APIHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			apiCalls++
			rec, ok := hub.GatewayAPIKeyFromContext(r.Context())
			if !ok || rec.ID != "key-1" {
				t.Fatalf("missing gateway API key in context: ok=%v rec=%+v", ok, rec)
			}
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		}),
	})

	// 1. Conflicting Authorization and x-api-key headers must fail with 401 before lookup.
	conflictReq := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewBufferString(`{}`))
	conflictReq.Header.Set("Authorization", "Bearer sk-valid")
	conflictReq.Header.Set("x-api-key", "sk-other")
	conflictRec := httptest.NewRecorder()
	h.ServeHTTP(conflictRec, conflictReq)
	if conflictRec.Code != http.StatusUnauthorized || resolveCalls != 0 || apiCalls != 0 {
		t.Fatalf("conflicting headers: status=%d resolveCalls=%d apiCalls=%d, want 401/0/0", conflictRec.Code, resolveCalls, apiCalls)
	}

	// 2. /v1/messages 401 uses Anthropic error envelope.
	msgBadReq := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewBufferString(`{}`))
	msgBadReq.Header.Set("x-api-key", "sk-wrong")
	msgBadRec := httptest.NewRecorder()
	h.ServeHTTP(msgBadRec, msgBadReq)
	if msgBadRec.Code != http.StatusUnauthorized {
		t.Fatalf("/v1/messages bad key status=%d, want 401", msgBadRec.Code)
	}
	var anthErr struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(msgBadRec.Body.Bytes(), &anthErr); err != nil {
		t.Fatal(err)
	}
	if anthErr.Type != "error" || anthErr.Error.Type != "authentication_error" {
		t.Fatalf("unexpected Anthropic 401 body: %s", msgBadRec.Body.String())
	}

	// 3. /v1/models 401 uses OpenAI error envelope.
	modelsBadReq := httptest.NewRequest(http.MethodGet, "/v1/models", nil)
	modelsBadReq.Header.Set("Authorization", "Bearer sk-wrong")
	modelsBadRec := httptest.NewRecorder()
	h.ServeHTTP(modelsBadRec, modelsBadReq)
	if modelsBadRec.Code != http.StatusUnauthorized {
		t.Fatalf("/v1/models bad key status=%d, want 401", modelsBadRec.Code)
	}
	var openAIErr map[string]any
	if err := json.Unmarshal(modelsBadRec.Body.Bytes(), &openAIErr); err != nil {
		t.Fatal(err)
	}
	if _, hasTopType := openAIErr["type"]; hasTopType {
		t.Fatalf("/v1/models should return OpenAI shape without top-level type: %s", modelsBadRec.Body.String())
	}

	// 4. Matching Authorization + x-api-key headers succeed and attach key context.
	okReq := httptest.NewRequest(http.MethodPost, "/v1/messages", bytes.NewBufferString(`{}`))
	okReq.Header.Set("Authorization", "Bearer sk-valid")
	okReq.Header.Set("x-api-key", "sk-valid")
	okRec := httptest.NewRecorder()
	h.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK || apiCalls != 1 {
		t.Fatalf("matching headers: status=%d apiCalls=%d, want 200/1", okRec.Code, apiCalls)
	}
}

func TestAdminHandlerPoolLaunchAndConfigUpdate(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "claude", "app.db")
	if err := repository.InitDB(dbPath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repository.CloseDB() })

	cfgPath := filepath.Join(tmp, "config.json")
	store, err := hub.SaveInitialConfig(cfgPath, hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: tmp,
			Auth:    hub.AuthConfig{Username: "admin", Password: "super-long-admin-password"},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"claude": {
				Enabled: true,
				Mirror:  &hub.MirrorConfig{Enabled: true, Listen: "127.0.0.1:8789", LegacyAPIEnabled: false},
				Config:  json.RawMessage(`{"retry_count":2,"web_uc_host":"uc.localhost"}`),
			},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}

	claudeconfig.LoadEmbedded(filepath.Join(tmp, "claude"), dbPath, claudeconfig.Settings{
		WebUCHost:                  "uc.localhost",
		StatusCheckIntervalSeconds: 21600,
		RetryCount:                 2,
		ChatDelete:                 true,
		MaxChatHistoryLength:       12000,
	}, nil)

	broker := hub.NewMirrorBroker()
	deps := hub.AdminDeps{
		IssueMirrorTicket: broker.IssueTicket,
		MirrorLaunchURLs: func(r *http.Request, ticket string) (string, string) {
			u := "http://127.0.0.1:8789/__hub_launch?ticket=" + ticket
			return u, u
		},
	}
	admin := NewAdminHandler(deps, store)

	// POST /pool/launch
	launchReq := httptest.NewRequest(http.MethodPost, "/pool/launch", bytes.NewBufferString(`{"email":"alice@example.com"}`))
	launchReq.Header.Set("Content-Type", "application/json")
	launchRec := httptest.NewRecorder()
	admin.ServeHTTP(launchRec, launchReq)
	if launchRec.Code != http.StatusOK {
		t.Fatalf("POST /pool/launch = %d: %s", launchRec.Code, launchRec.Body.String())
	}
	var launchResp struct {
		Ticket       string `json:"ticket"`
		LaunchURL    string `json:"launch_url"`
		DirectURL    string `json:"direct_url"`
		MirrorOrigin string `json:"mirror_origin"`
	}
	if err := json.Unmarshal(launchRec.Body.Bytes(), &launchResp); err != nil {
		t.Fatal(err)
	}
	if launchResp.Ticket == "" || launchResp.MirrorOrigin != "http://127.0.0.1:8789" || !strings.Contains(launchResp.LaunchURL, launchResp.Ticket) {
		t.Fatalf("unexpected launch response: %+v", launchResp)
	}

	// PUT /config including mirror and web_uc_host
	putBody := `{"proxy":"http://127.0.0.1:7890","web_uc_host":"uc.local","status_check_interval_seconds":21600,"retry_count":3,"chat_delete":true,"max_chat_history_length":15000,"remove_invalid_account":true,"detailed_api_log":true,"mirror":{"enabled":true,"listen":"127.0.0.1:8790","legacy_api_enabled":true}}`
	putReq := httptest.NewRequest(http.MethodPut, "/config", bytes.NewBufferString(putBody))
	putReq.Header.Set("Content-Type", "application/json")
	putRec := httptest.NewRecorder()
	admin.ServeHTTP(putRec, putReq)
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /config = %d: %s", putRec.Code, putRec.Body.String())
	}

	entry, ok := store.ProviderEntry("claude")
	if !ok || entry.Mirror == nil || !entry.Mirror.LegacyAPIEnabled || entry.Mirror.Listen != "127.0.0.1:8790" {
		t.Fatalf("mirror config not persisted to ConfigStore: %+v", entry.Mirror)
	}
	if got := claudeconfig.Get(); got.WebUCHost != "uc.local" || got.RetryCount != 3 || !got.DetailedAPILog {
		t.Fatalf("embedded claude settings not updated: %+v", got)
	}

	// GET /config returns matching mirror + web_uc_host
	getRec := httptest.NewRecorder()
	admin.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/config", nil))
	if getRec.Code != http.StatusOK || !strings.Contains(getRec.Body.String(), `"web_uc_host":"uc.local"`) || !strings.Contains(getRec.Body.String(), `"legacy_api_enabled":true`) {
		t.Fatalf("GET /config unexpected: %d %s", getRec.Code, getRec.Body.String())
	}
}

func TestClaudeMirrorAdminRejectsLaunchWhenNotListening(t *testing.T) {
	tmp := t.TempDir()
	dbPath := filepath.Join(tmp, "claude", "app.db")
	if err := repository.InitDB(dbPath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repository.CloseDB() })

	cfgPath := filepath.Join(tmp, "config.json")
	store, err := hub.SaveInitialConfig(cfgPath, hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: tmp,
			Auth:    hub.AuthConfig{Username: "admin", Password: "super-long-admin-password"},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"claude": {
				Enabled: true,
				Mirror:  &hub.MirrorConfig{Enabled: true, Listen: "127.0.0.1:8789", LegacyAPIEnabled: false},
			},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}

	broker := hub.NewMirrorBroker()
	admin := NewAdminHandler(hub.AdminDeps{
		IssueMirrorTicket: broker.IssueTicket,
		MirrorLaunchURLs: func(r *http.Request, ticket string) (string, string) {
			u := "http://127.0.0.1:8789/__hub_launch?ticket=" + ticket
			return u, u
		},
		MirrorListening: func() bool { return false },
	}, store)

	poolRec := httptest.NewRecorder()
	admin.ServeHTTP(poolRec, httptest.NewRequest(http.MethodGet, "/pool", nil))
	if poolRec.Code != http.StatusOK {
		t.Fatalf("GET /pool = %d: %s", poolRec.Code, poolRec.Body.String())
	}
	var poolResp struct {
		MirrorEnabled   bool   `json:"mirror_enabled"`
		MirrorListen    string `json:"mirror_listen"`
		MirrorListening bool   `json:"mirror_listening"`
		RestartRequired bool   `json:"restart_required"`
	}
	if err := json.Unmarshal(poolRec.Body.Bytes(), &poolResp); err != nil {
		t.Fatalf("decode /pool: %v", err)
	}
	if !poolResp.MirrorEnabled || poolResp.MirrorListening || !poolResp.RestartRequired || poolResp.MirrorListen != "127.0.0.1:8789" {
		t.Fatalf("unexpected /pool flags when not listening: %+v", poolResp)
	}

	launchReq := httptest.NewRequest(http.MethodPost, "/pool/launch", bytes.NewBufferString(`{"email":"alice@example.com"}`))
	launchReq.Header.Set("Content-Type", "application/json")
	launchRec := httptest.NewRecorder()
	admin.ServeHTTP(launchRec, launchReq)
	if launchRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("POST /pool/launch = %d, want 503: %s", launchRec.Code, launchRec.Body.String())
	}
	if !strings.Contains(launchRec.Body.String(), `"mirror_restart_required"`) || !strings.Contains(launchRec.Body.String(), `"restart_required":true`) {
		t.Fatalf("unexpected 503 body: %s", launchRec.Body.String())
	}
}

func TestAdminExportAccountsPasswordVerification(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "app.db")
	if err := repository.InitDB(dbPath); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = repository.CloseDB() })

	for _, a := range []*repository.Account{
		{Email: "alice@example.com", Status: "active", SubscriptionPlan: "claude_pro", Cookies: map[string]string{"sessionKey": "sk-ant-sid01-alice"}},
		{Email: "bob@example.com", Status: "expired", SubscriptionPlan: "claude_free", Cookies: map[string]string{"sessionKey": "sk-ant-sid01-bob"}},
		{Email: "empty@example.com", Status: "unknown", SubscriptionPlan: "", Cookies: map[string]string{}},
	} {
		if err := repository.UpsertAccount(a); err != nil {
			t.Fatal(err)
		}
	}

	// Fails closed with 503 when VerifyPassword callback is unavailable.
	noVerifier := NewAdminHandler(hub.AdminDeps{})
	unavailReq := httptest.NewRequest(http.MethodPost, "/accounts/export", bytes.NewBufferString(`{"password":"secret"}`))
	unavailReq.Header.Set("Content-Type", "application/json")
	unavailRec := httptest.NewRecorder()
	noVerifier.ServeHTTP(unavailRec, unavailReq)
	if unavailRec.Code != http.StatusServiceUnavailable {
		t.Fatalf("missing verifier status = %d, want 503", unavailRec.Code)
	}

	admin := NewAdminHandler(hub.AdminDeps{
		VerifyPassword: func(pw string) bool { return pw == "hub-master-pass" },
	})

	// Empty password -> 400
	emptyReq := httptest.NewRequest(http.MethodPost, "/accounts/export", bytes.NewBufferString(`{"password":"   "}`))
	emptyReq.Header.Set("Content-Type", "application/json")
	emptyRec := httptest.NewRecorder()
	admin.ServeHTTP(emptyRec, emptyReq)
	if emptyRec.Code != http.StatusBadRequest {
		t.Fatalf("empty password status = %d, want 400", emptyRec.Code)
	}

	// Wrong password -> 403 without leaking session keys
	badReq := httptest.NewRequest(http.MethodPost, "/accounts/export", bytes.NewBufferString(`{"password":"wrong"}`))
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	admin.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("wrong password status = %d, want 403", badRec.Code)
	}
	if strings.Contains(badRec.Body.String(), "sk-ant-sid01") {
		t.Fatalf("wrong password leaked session key: %s", badRec.Body.String())
	}

	// Valid password, all accounts -> 200 with Cache-Control: no-store
	allReq := httptest.NewRequest(http.MethodPost, "/accounts/export", bytes.NewBufferString(`{"password":"hub-master-pass"}`))
	allReq.Header.Set("Content-Type", "application/json")
	allRec := httptest.NewRecorder()
	admin.ServeHTTP(allRec, allReq)
	if allRec.Code != http.StatusOK {
		t.Fatalf("valid export status = %d: %s", allRec.Code, allRec.Body.String())
	}
	if cc := allRec.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", cc)
	}
	var allResp struct {
		Accounts []struct {
			Email            string `json:"email"`
			SessionKey       string `json:"session_key"`
			Status           string `json:"status"`
			SubscriptionPlan string `json:"subscription_plan"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(allRec.Body.Bytes(), &allResp); err != nil {
		t.Fatal(err)
	}
	if len(allResp.Accounts) != 3 || allResp.Accounts[0].SessionKey != "sk-ant-sid01-alice" || allResp.Accounts[1].SessionKey != "sk-ant-sid01-bob" || allResp.Accounts[2].SessionKey != "" {
		t.Fatalf("unexpected all export response: %+v", allResp.Accounts)
	}

	// Valid password, filtered subset -> preserves requested order and deduplicates
	subReq := httptest.NewRequest(http.MethodPost, "/accounts/export", bytes.NewBufferString(`{"password":"hub-master-pass","emails":["bob@example.com","missing@example.com","alice@example.com","bob@example.com"]}`))
	subReq.Header.Set("Content-Type", "application/json")
	subRec := httptest.NewRecorder()
	admin.ServeHTTP(subRec, subReq)
	if subRec.Code != http.StatusOK {
		t.Fatalf("filtered export status = %d: %s", subRec.Code, subRec.Body.String())
	}
	var subResp struct {
		Accounts []struct {
			Email      string `json:"email"`
			SessionKey string `json:"session_key"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(subRec.Body.Bytes(), &subResp); err != nil {
		t.Fatal(err)
	}
	if len(subResp.Accounts) != 2 || subResp.Accounts[0].Email != "bob@example.com" || subResp.Accounts[1].Email != "alice@example.com" {
		t.Fatalf("unexpected filtered export order: %+v", subResp.Accounts)
	}
}
