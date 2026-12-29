package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	fhttp "github.com/bogdanfinn/fhttp"
)

func testBackendClient(serverURL string, acct Account) *BackendClient {
	proxy := NewProxyManager(DefaultPersistedConfig, nil, nil)
	return NewBackendClient(acct, "", proxy, nil).WithBaseURL(serverURL)
}

func TestBackendClientMemoryConversationAndPlanMethods(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var lastURI, lastMethod, lastContentType, lastAuthorization, lastAccountID, lastTargetPath string
	var lastBody []byte
	responseStatus := http.StatusOK
	responseBody := `{"settings":{"m3m":true,"m3m_opted_out":false}}`

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, r.Method+" "+r.URL.RequestURI())
		lastURI = r.URL.RequestURI()
		lastMethod = r.Method
		lastContentType = r.Header.Get("Content-Type")
		lastAuthorization = r.Header.Get("Authorization")
		lastAccountID = r.Header.Get("ChatGPT-Account-ID")
		lastTargetPath = r.Header.Get("X-OpenAI-Target-Path")
		lastBody = body
		status, payload := responseStatus, responseBody
		mu.Unlock()
		w.WriteHeader(status)
		_, _ = w.Write([]byte(payload))
	}))
	defer server.Close()

	client := testBackendClient(server.URL, Account{AccessToken: "tok-123", AccountID: "acct-abc"})

	settings, err := client.MemorySettings(context.Background())
	if err != nil || !settings.MemoryEnabled || settings.MemoryOptedOut == nil || *settings.MemoryOptedOut {
		t.Fatalf("MemorySettings = %+v err=%v", settings, err)
	}
	if lastMethod != http.MethodGet || lastURI != userSettingsPath {
		t.Fatalf("memory query request = %s %s", lastMethod, lastURI)
	}
	if lastAuthorization != "Bearer tok-123" || lastAccountID != "acct-abc" || lastTargetPath != userSettingsPath {
		t.Fatalf("headers auth=%q acct=%q target=%q", lastAuthorization, lastAccountID, lastTargetPath)
	}

	for _, enabled := range []bool{false, true} {
		if err := client.SetMemoryEnabled(context.Background(), enabled); err != nil {
			t.Fatalf("SetMemoryEnabled(%v): %v", enabled, err)
		}
		wantURI := "/backend-api/settings/account_user_setting?feature=m3m&value=" + map[bool]string{false: "false", true: "true"}[enabled]
		if lastMethod != http.MethodPatch || lastURI != wantURI {
			t.Fatalf("memory update request = %s %s, want PATCH %s", lastMethod, lastURI, wantURI)
		}
		if len(lastBody) != 0 || lastContentType != "" {
			t.Fatalf("memory update expected empty body and no content-type, got body=%q ct=%q", string(lastBody), lastContentType)
		}
		if lastTargetPath != "/backend-api/settings/account_user_setting" || lastAccountID != "acct-abc" {
			t.Fatalf("memory update target=%q acct=%q", lastTargetPath, lastAccountID)
		}
	}

	mu.Lock()
	responseBody = `{"success":true}`
	mu.Unlock()
	if err := client.ClearConversations(context.Background()); err != nil {
		t.Fatalf("ClearConversations success=true: %v", err)
	}
	if lastMethod != http.MethodPatch || lastURI != conversationsPath || lastContentType != "application/json" {
		t.Fatalf("clear conversations request = %s %s ct=%q", lastMethod, lastURI, lastContentType)
	}
	var clearPayload map[string]any
	if err := json.Unmarshal(lastBody, &clearPayload); err != nil || clearPayload["is_visible"] != false {
		t.Fatalf("clear payload = %s err=%v", string(lastBody), err)
	}

	mu.Lock()
	responseBody = ""
	mu.Unlock()
	if err := client.ClearConversations(context.Background()); err != nil {
		t.Fatalf("ClearConversations empty 200: %v", err)
	}

	mu.Lock()
	responseBody = `{"success":false}`
	mu.Unlock()
	if err := client.ClearConversations(context.Background()); err == nil {
		t.Fatal("expected error when ClearConversations returns success=false")
	}

	mu.Lock()
	responseStatus = http.StatusOK
	responseBody = `{"settings":{"image_gen_enabled":true}}`
	mu.Unlock()
	if _, err := client.MemorySettings(context.Background()); err == nil {
		t.Fatal("expected explicit error when settings.m3m is missing")
	}

	mu.Lock()
	responseStatus = http.StatusUnauthorized
	responseBody = `{"detail":"Unauthorized"}`
	mu.Unlock()
	if _, err := client.MemorySettings(context.Background()); !errors.Is(err, ErrTokenInvalidated) {
		t.Fatalf("MemorySettings 401 err = %v, want ErrTokenInvalidated", err)
	}
	if err := client.SetMemoryEnabled(context.Background(), false); !errors.Is(err, ErrTokenInvalidated) {
		t.Fatalf("SetMemoryEnabled 401 err = %v, want ErrTokenInvalidated", err)
	}
	if err := client.ClearConversations(context.Background()); !errors.Is(err, ErrTokenInvalidated) {
		t.Fatalf("ClearConversations 401 err = %v, want ErrTokenInvalidated", err)
	}

	mu.Lock()
	responseStatus = http.StatusOK
	responseBody = `{"accounts":{"default":{"account":{"account_id":"acct-001","plan_type":"self_serve_business_prolite"},"entitlement":{"has_active_subscription":true}}}}`
	mu.Unlock()
	plan, accountID, err := client.AccountPlan(context.Background())
	if err != nil || plan != "self_serve_business_prolite" || accountID != "acct-001" {
		t.Fatalf("AccountPlan = %q %q err=%v", plan, accountID, err)
	}

	mu.Lock()
	responseBody = `{"accounts":{"other":{"account":{"account_id":"acct-x"},"entitlement":{}}}}`
	mu.Unlock()
	if _, _, err := client.AccountPlan(context.Background()); err == nil {
		t.Fatal("expected error for malformed account plan payload")
	}
	_ = calls
}

func TestOAuthRefreshErrorClassificationAndRuneTruncation(t *testing.T) {
	longDetail := strings.Repeat("配额错误😀", 120)
	detailRunes := utf8.RuneCountInString(longDetail)
	if detailRunes <= 300 || !utf8.ValidString(longDetail) {
		t.Fatalf("invalid test fixture runes=%d valid=%v", detailRunes, utf8.ValidString(longDetail))
	}
	var lastForm string
	status := http.StatusBadRequest
	body := `{"error":"invalid_grant","error_description":"` + longDetail + `"}`
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		lastForm = r.Form.Get("grant_type") + ":" + r.Form.Get("refresh_token") + ":" + r.Form.Get("client_id")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	defer server.Close()

	oauth := NewOAuthManager(NewProxyManager(DefaultPersistedConfig, server.Client(), nil))
	oauth.authBase = server.URL
	exp := time.Now().Add(48 * time.Hour).Unix()
	acct := Account{AccessToken: makeTestJWT("refresh@example.com", "plus", "u1", "a1", exp), RefreshToken: "rt-old"}

	_, _, err := oauth.RefreshAccountToken(context.Background(), acct, true)
	var oauthErr *OAuthRefreshError
	if !errors.As(err, &oauthErr) || !oauthErr.Definitive || oauthErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("400 invalid_grant err=%v definitive=%v", err, oauthErr != nil && oauthErr.Definitive)
	}
	if utf8.RuneCountInString(oauthErr.Detail) > 300 || !utf8.ValidString(oauthErr.Detail) {
		t.Fatalf("detail not rune-safe truncated: runes=%d valid=%v", utf8.RuneCountInString(oauthErr.Detail), utf8.ValidString(oauthErr.Detail))
	}
	if lastForm != "refresh_token:rt-old:"+openAIPlatformClientID {
		t.Fatalf("unexpected oauth form %q", lastForm)
	}

	status = http.StatusBadGateway
	body = "gateway unavailable"
	_, _, err = oauth.RefreshAccountToken(context.Background(), acct, true)
	if !errors.As(err, &oauthErr) || oauthErr.Definitive {
		t.Fatalf("502 should be non-definitive, got %v", err)
	}

	status = http.StatusForbidden
	body = `{"error":"access_denied","error_description":"policy blocked"}`
	_, _, err = oauth.RefreshAccountToken(context.Background(), acct, true)
	if !errors.As(err, &oauthErr) || oauthErr.Definitive {
		t.Fatalf("403 without token keywords should be non-definitive, got %v", err)
	}

	status = http.StatusForbidden
	body = `{"error":"invalid_grant","error_description":"refresh_token revoked"}`
	_, _, err = oauth.RefreshAccountToken(context.Background(), acct, true)
	if !errors.As(err, &oauthErr) || !oauthErr.Definitive {
		t.Fatalf("403 revoked should be definitive, got %v", err)
	}
}

func TestMemoryRefreshRetryTransientSafetyAndDeadAccount(t *testing.T) {
	email := "refresh@example.com"
	deadEmail := "dead@example.com"
	oldToken := makeTestJWT(email, "plus", "u-ref", "acct-ref", time.Now().Add(48*time.Hour).Unix())
	newToken := makeTestJWT(email, "plus", "u-ref", "acct-ref", time.Now().Add(96*time.Hour).Unix())
	deadToken := makeTestJWT(deadEmail, "free", "u-dead", "acct-dead", time.Now().Add(48*time.Hour).Unix())

	var oauthMode atomic.Value
	oauthMode.Store("transient")
	var oauthCalls atomic.Int32
	oauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oauthCalls.Add(1)
		switch oauthMode.Load().(string) {
		case "ok":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  newToken,
				"refresh_token": "rt-new",
			})
		case "transient":
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("bad gateway"))
		case "revoked":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"refresh token revoked"}`))
		}
	}))
	defer oauth.Close()

	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		if auth != "Bearer "+newToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"detail":"token expired"}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == userSettingsPath {
			_ = json.NewEncoder(w).Encode(map[string]any{"settings": map[string]any{"m3m": false}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer backend.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:        t.TempDir(),
		InitialConfig:  DefaultPersistedConfig(),
		BackendBaseURL: backend.URL,
		AuthBaseURL:    oauth.URL,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer rt.Shutdown(context.Background())
	ctx := context.Background()

	saved, _, err := rt.repo.UpsertAccount(ctx, Account{
		Email: email, AccessToken: oldToken, RefreshToken: "rt-old", Plan: "plus",
		AccountID: "acct-ref", Enabled: true, Status: StatusActive, CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("UpsertAccount refresh: %v", err)
	}
	dead, _, err := rt.repo.UpsertAccount(ctx, Account{
		Email: deadEmail, AccessToken: deadToken, RefreshToken: "rt-dead", Plan: "free",
		AccountID: "acct-dead", Enabled: true, Status: StatusActive, CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatalf("UpsertAccount dead: %v", err)
	}

	admin := rt.AdminHandler(AdminCallbacks{})

	// Case A: transient OAuth 502 must keep the account active.
	rec := httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts/"+saved.ID+"/memory", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("transient refresh expected 502, got %d body=%s", rec.Code, rec.Body.String())
	}
	afterTransient, err := rt.repo.GetAccount(ctx, saved.ID)
	if err != nil {
		t.Fatalf("account should still exist after transient refresh failure: %v", err)
	}
	if afterTransient.Status != StatusActive || !afterTransient.Enabled {
		t.Fatalf("transient oauth error falsely changed account: %+v", afterTransient)
	}

	// Case B: successful OAuth refresh + single retry returns memory state and persists tokens.
	oauthMode.Store("ok")
	rec = httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts/"+saved.ID+"/memory", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("refresh retry expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		MemoryEnabled bool `json:"memory_enabled"`
		Account       struct {
			ID     string `json:"id"`
			Status string `json:"status"`
			Plan   string `json:"plan"`
		} `json:"account"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.MemoryEnabled || resp.Account.ID != saved.ID || resp.Account.Status != StatusActive || resp.Account.Plan != "plus" {
		t.Fatalf("unexpected memory response: %s", rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), newToken) || strings.Contains(rec.Body.String(), "access_token") {
		t.Fatalf("memory response exposed credentials: %s", rec.Body.String())
	}
	afterRefresh, err := rt.repo.GetAccount(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if afterRefresh.AccessToken != newToken || afterRefresh.RefreshToken != "rt-new" || afterRefresh.Status != StatusActive || afterRefresh.Plan != "plus" {
		t.Fatalf("unexpected persisted account after refresh: %+v", afterRefresh)
	}

	// Case C: definitive invalid_grant marks account error but keeps credentials.
	oauthMode.Store("revoked")
	rec = httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts/"+dead.ID+"/memory", nil))
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "token is invalid") {
		t.Fatalf("revoked expected 502 invalid token, got %d body=%s", rec.Code, rec.Body.String())
	}
	afterDead, err := rt.repo.GetAccount(ctx, dead.ID)
	if err != nil {
		t.Fatalf("expected dead account retained without auto-remove: %v", err)
	}
	if afterDead.Status != StatusError {
		t.Fatalf("expected dead account status error, got %q", afterDead.Status)
	}
	if oauthCalls.Load() < 3 {
		t.Fatalf("expected >=3 oauth calls, got %d", oauthCalls.Load())
	}
}

func TestConditionalTokenPersistenceAndPlanPreservation(t *testing.T) {
	ctx := context.Background()
	repo, err := OpenRepository(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	exp := time.Now().Add(72 * time.Hour).Unix()
	tokenA := makeTestJWT("paid@example.com", "plus", "u1", "a1", exp)
	tokenB := makeTestJWT("paid@example.com", "plus", "u1", "a1", exp+3600)
	tokenC := makeTestJWT("paid@example.com", "plus", "u1", "a1", exp+7200)
	noPlanToken := makeTestJWT("paid@example.com", "", "u1", "a1", exp+10800)
	explicitFree := makeTestJWT("paid@example.com", "free", "u1", "a1", exp+14400)

	base := Account{Email: "paid@example.com", Plan: "plus", Status: StatusActive, Enabled: true}
	base.AccessToken = tokenA
	base.RefreshToken = "rt-a"
	if err := ApplyTokenClaims(&base); err != nil {
		t.Fatal(err)
	}
	saved, _, err := repo.UpsertAccount(ctx, base)
	if err != nil {
		t.Fatal(err)
	}

	// Simulate concurrent import updating the stored token to B.
	refreshedB := saved
	refreshedB.AccessToken = tokenB
	refreshedB.RefreshToken = "rt-b"
	current, replaced, err := repo.ReplaceAccountTokenIfMatches(ctx, saved.ID, tokenA, refreshedB)
	if err != nil || !replaced || current.AccessToken != tokenB {
		t.Fatalf("replace A->B replaced=%v err=%v current=%q", replaced, err, current.AccessToken)
	}

	// Stale refresh/delete based on token A must be ignored.
	stale := refreshedB
	stale.AccessToken = tokenC
	stale.RefreshToken = "rt-stale"
	if _, replaced, err := repo.ReplaceAccountTokenIfMatches(ctx, saved.ID, tokenA, stale); err != nil || replaced {
		t.Fatalf("stale replace must not apply: replaced=%v err=%v", replaced, err)
	}
	if marked, err := repo.MarkInvalidIfTokenMatches(ctx, saved.ID, tokenA, "stale 401"); err != nil || marked {
		t.Fatalf("stale invalid mark must not apply: marked=%v err=%v", marked, err)
	}
	if deleted, err := repo.DeleteAccountIfTokenMatches(ctx, saved.ID, tokenA); err != nil || deleted {
		t.Fatalf("stale delete must not apply: deleted=%v err=%v", deleted, err)
	}
	stillB, err := repo.GetAccount(ctx, saved.ID)
	if err != nil || stillB.AccessToken != tokenB || stillB.Status != StatusActive {
		t.Fatalf("account changed by stale token operations: %+v err=%v", stillB, err)
	}

	// Re-import with a token missing plan claim must preserve verified paid plan.
	reimport := Account{Email: "paid@example.com", AccessToken: noPlanToken, RefreshToken: "rt-reimport", Status: StatusActive, Enabled: true}
	if err := ApplyTokenClaims(&reimport); err != nil {
		t.Fatal(err)
	}
	if reimport.Plan != "free" {
		t.Fatalf("expected ApplyTokenClaims to default missing plan to free, got %q", reimport.Plan)
	}
	updated, _, err := repo.UpsertAccount(ctx, reimport)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Plan != "plus" {
		t.Fatalf("re-import without plan claim downgraded paid plan to %q", updated.Plan)
	}

	// Explicit free claim is authoritative and allowed to update plan.
	freeImport := Account{Email: "paid@example.com", AccessToken: explicitFree, RefreshToken: "rt-free", Status: StatusActive, Enabled: true}
	if err := ApplyTokenClaims(&freeImport); err != nil {
		t.Fatal(err)
	}
	updated, _, err = repo.UpsertAccount(ctx, freeImport)
	if err != nil {
		t.Fatal(err)
	}
	if updated.Plan != "free" {
		t.Fatalf("explicit free plan claim should update plan, got %q", updated.Plan)
	}

	// Auto-remove policy only removes when token still matches.
	rtCfg := DefaultPersistedConfig()
	rtCfg.AutoRemoveInvalid = true
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: rtCfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(ctx)
	acct, _, err := rt.repo.UpsertAccount(ctx, Account{
		Email: "remove@example.com", AccessToken: tokenA, RefreshToken: "rt-remove",
		Status: StatusActive, Enabled: true, CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.markInvalidIfTokenMatches(ctx, acct.ID, tokenB, "stale")
	if _, err := rt.repo.GetAccount(ctx, acct.ID); err != nil {
		t.Fatalf("stale token mark should not remove account: %v", err)
	}
	rt.markInvalidIfTokenMatches(ctx, acct.ID, tokenA, "definitive invalid_grant")
	if _, err := rt.repo.GetAccount(ctx, acct.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("matching definitive invalid token should remove account, got err=%v", err)
	}
}

func TestAdminMemoryValidationAndActions(t *testing.T) {
	memoryEnabled := true
	var clearCalls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == userSettingsPath:
			_ = json.NewEncoder(w).Encode(map[string]any{"settings": map[string]any{"m3m": memoryEnabled, "m3m_opted_out": false}})
		case r.Method == http.MethodPatch && r.URL.Path == "/backend-api/settings/account_user_setting":
			memoryEnabled = r.URL.Query().Get("value") == "true"
			_ = json.NewEncoder(w).Encode(map[string]any{"m3m": memoryEnabled})
		case r.Method == http.MethodPatch && r.URL.Path == conversationsPath:
			clearCalls.Add(1)
			_, _ = w.Write([]byte(`{"success":true}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer backend.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:        t.TempDir(),
		InitialConfig:  DefaultPersistedConfig(),
		BackendBaseURL: backend.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	ctx := context.Background()
	token := makeTestJWT("admin-memory@example.com", "plus", "u-am", "acct-am", time.Now().Add(48*time.Hour).Unix())
	acct, _, err := rt.repo.UpsertAccount(ctx, Account{
		Email: "admin-memory@example.com", AccessToken: token, RefreshToken: "rt-am",
		Plan: "plus", AccountID: "acct-am", Status: StatusActive, Enabled: true, CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	admin := rt.AdminHandler(AdminCallbacks{})

	rec := httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts/missing/memory", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("missing account memory expected 404, got %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/accounts/"+acct.ID+"/memory", strings.NewReader(`{}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("missing enabled expected 400, got %d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/accounts/"+acct.ID+"/memory", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("query memory expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var memoryResp map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &memoryResp); err != nil || memoryResp["memory_enabled"] != true {
		t.Fatalf("unexpected memory query response %s err=%v", rec.Body.String(), err)
	}
	if bytes.Contains(rec.Body.Bytes(), []byte(token)) {
		t.Fatal("memory query response leaked access token")
	}

	rec = httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/accounts/"+acct.ID+"/memory", strings.NewReader(`{"enabled":false}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("update memory expected 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &memoryResp); err != nil || memoryResp["memory_enabled"] != false {
		t.Fatalf("unexpected memory update response %s err=%v", rec.Body.String(), err)
	}
	if memoryEnabled {
		t.Fatal("expected upstream memory state to be disabled after toggle")
	}

	rec = httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/accounts/"+acct.ID+"/conversations/clear", nil))
	if rec.Code != http.StatusOK || clearCalls.Load() != 1 {
		t.Fatalf("clear conversations expected 200/1 call, got %d calls=%d body=%s", rec.Code, clearCalls.Load(), rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &memoryResp); err != nil || memoryResp["cleared"] != true {
		t.Fatalf("unexpected clear response %s err=%v", rec.Body.String(), err)
	}
}

func protocolSSEResponse() *fhttp.Response {
	sse := strings.Join([]string{
		`data: {"conversation_id":"conv-1","message":{"id":"m1","author":{"role":"assistant"},"recipient":"all","content":{"parts":["Hello"]},"metadata":{}}}`,
		`data: {"p":"/message/content/parts/0","o":"append","v":" world"}`,
		`data: [DONE]`,
	}, "\n") + "\n"
	return fhttpTextResp(200, "text/event-stream", sse)
}

func protocolTestMock(newToken string, onConversation func(token string) *fhttp.Response) mockFHTTPDoer {
	return mockFHTTPDoer{fn: func(req *fhttp.Request) (*fhttp.Response, error) {
		switch req.URL.Path {
		case "/":
			return fhttpTextResp(200, "text/html", `<html data-build="build-123"><script src="https://chatgpt.com/backend-api/sentinel/sdk.js"></script></html>`), nil
		case "/backend-api/sentinel/chat-requirements/prepare":
			return fhttpJSONResp(200, map[string]any{
				"prepare_token": "prep_tok",
				"proofofwork":   map[string]any{"required": true, "seed": "seed1", "difficulty": "0"},
				"turnstile":     map[string]any{"required": false},
			}), nil
		case "/backend-api/sentinel/chat-requirements/finalize":
			return fhttpJSONResp(200, map[string]any{"token": "sent_tok"}), nil
		case "/backend-api/f/conversation/prepare":
			return fhttpJSONResp(200, map[string]any{"conduit_token": "cond_tok"}), nil
		case "/backend-api/f/conversation":
			token := strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ")
			if onConversation != nil {
				return onConversation(token), nil
			}
			if token != newToken {
				return fhttpJSONResp(401, map[string]any{"detail": "token expired"}), nil
			}
			return protocolSSEResponse(), nil
		default:
			return fhttpTextResp(404, "text/plain", "not found"), nil
		}
	}}
}

func testChatRequest() *http.Request {
	return httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"gpt-5-3","messages":[{"role":"user","content":"hi"}]}`))
}

func TestProtocol401RefreshNetworkFailureKeepsAccount(t *testing.T) {
	email := "keep@example.com"
	oldToken := makeTestJWT(email, "plus", "u-keep", "acct-keep", time.Now().Add(48*time.Hour).Unix())
	var oauthCalls atomic.Int32
	oauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oauthCalls.Add(1)
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("bad gateway"))
	}))
	defer oauth.Close()

	cfg := DefaultPersistedConfig()
	cfg.AutoRemoveInvalid = true
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    oauth.Client(),
		AuthBaseURL:   oauth.URL,
		TLSClient:     protocolTestMock("unused", nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	ctx := context.Background()
	saved, _, err := rt.repo.UpsertAccount(ctx, Account{
		Email: email, AccessToken: oldToken, RefreshToken: "rt-old", Plan: "plus",
		AccountID: "acct-keep", Status: StatusActive, Enabled: true, CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, testChatRequest(), AccountScope{})
	if rec.Code == http.StatusOK {
		t.Fatalf("expected failed request while OAuth refresh returns 502, got 200 body=%s", rec.Body.String())
	}
	if oauthCalls.Load() != 1 {
		t.Fatalf("expected exactly one refresh attempt, got %d", oauthCalls.Load())
	}
	after, err := rt.repo.GetAccount(ctx, saved.ID)
	if err != nil {
		t.Fatalf("transient refresh failure deleted healthy account: %v", err)
	}
	if after.Status != StatusActive || after.AccessToken != oldToken {
		t.Fatalf("transient refresh failure mutated account: status=%q tokenChanged=%v", after.Status, after.AccessToken != oldToken)
	}
}

func TestProtocol401RefreshRetriesOnceWithNewToken(t *testing.T) {
	email := "retry@example.com"
	oldToken := makeTestJWT(email, "plus", "u-retry", "acct-retry", time.Now().Add(48*time.Hour).Unix())
	newToken := makeTestJWT(email, "plus", "u-retry", "acct-retry", time.Now().Add(96*time.Hour).Unix())
	var oauthCalls atomic.Int32
	oauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oauthCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  newToken,
			"refresh_token": "rt-new",
		})
	}))
	defer oauth.Close()

	cfg := DefaultPersistedConfig()
	cfg.AutoRemoveInvalid = true
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    oauth.Client(),
		AuthBaseURL:   oauth.URL,
		TLSClient:     protocolTestMock(newToken, nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	ctx := context.Background()
	saved, _, err := rt.repo.UpsertAccount(ctx, Account{
		Email: email, AccessToken: oldToken, RefreshToken: "rt-old", Plan: "plus",
		AccountID: "acct-retry", Status: StatusActive, Enabled: true, CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}

	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, testChatRequest(), AccountScope{})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Hello world") {
		t.Fatalf("expected retry after 401 to succeed, status=%d body=%s", rec.Code, rec.Body.String())
	}
	if oauthCalls.Load() != 1 {
		t.Fatalf("expected one OAuth refresh, got %d", oauthCalls.Load())
	}
	after, err := rt.repo.GetAccount(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.AccessToken != newToken || after.RefreshToken != "rt-new" || after.Status != StatusActive || after.Plan != "plus" {
		t.Fatalf("unexpected account after retry refresh: %+v", after)
	}
}

func TestProtocol401DedupesConcurrentTokenUpdate(t *testing.T) {
	email := "dedupe@example.com"
	oldToken := makeTestJWT(email, "plus", "u-dedupe", "acct-dedupe", time.Now().Add(48*time.Hour).Unix())
	importedToken := makeTestJWT(email, "plus", "u-dedupe", "acct-dedupe", time.Now().Add(96*time.Hour).Unix())
	var oauthCalls atomic.Int32
	oauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oauthCalls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer oauth.Close()

	var rt *Runtime
	var savedID string
	var importOnce sync.Once
	mock := protocolTestMock(importedToken, func(token string) *fhttp.Response {
		if token == oldToken {
			importOnce.Do(func() {
				updated, err := rt.repo.GetAccount(context.Background(), savedID)
				if err == nil {
					updated.AccessToken = importedToken
					updated.RefreshToken = "rt-imported"
					_, _, _ = rt.repo.ReplaceAccountTokenIfMatches(context.Background(), savedID, oldToken, updated)
				}
			})
			return fhttpJSONResp(401, map[string]any{"detail": "stale token"})
		}
		if token == importedToken {
			return protocolSSEResponse()
		}
		return fhttpJSONResp(401, map[string]any{"detail": "unexpected token"})
	})
	var err error
	rt, err = NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: DefaultPersistedConfig(),
		HTTPClient:    oauth.Client(),
		AuthBaseURL:   oauth.URL,
		TLSClient:     mock,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	ctx := context.Background()
	saved, _, err := rt.repo.UpsertAccount(ctx, Account{
		Email: email, AccessToken: oldToken, RefreshToken: "rt-old", Plan: "plus",
		AccountID: "acct-dedupe", Status: StatusActive, Enabled: true, CreatedAt: time.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	savedID = saved.ID

	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, testChatRequest(), AccountScope{})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Hello world") {
		t.Fatalf("expected deduped token retry to succeed, status=%d body=%s", rec.Code, rec.Body.String())
	}
	if oauthCalls.Load() != 0 {
		t.Fatalf("expected no OAuth call when newer token already persisted, got %d", oauthCalls.Load())
	}
	after, err := rt.repo.GetAccount(ctx, saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if after.AccessToken != importedToken || after.RefreshToken != "rt-imported" {
		t.Fatalf("concurrent imported token was overwritten: %+v", after)
	}
}

func TestScheduledRefreshLowNoiseAndSinglePlanSync(t *testing.T) {
	now := time.Now().UTC()
	freshExp := now.Add(72 * time.Hour).Unix()
	expiringExp := now.Add(2 * time.Hour).Unix()
	refreshedExp := now.Add(96 * time.Hour).Unix()
	emailExpiring := "expiring@example.com"
	refreshedToken := makeTestJWT(emailExpiring, "plus", "u-exp", "acct-exp", refreshedExp)

	var oauthCalls atomic.Int32
	oauth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oauthCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  refreshedToken,
			"refresh_token": "rt-exp-new",
		})
	}))
	defer oauth.Close()

	var planCalls atomic.Int32
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/accounts/check/v4-2023-04-27" {
			http.NotFound(w, r)
			return
		}
		planCalls.Add(1)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accounts": map[string]any{
				"default": map[string]any{
					"account":     map[string]any{"account_id": "acct-sync", "plan_type": "self_serve_business_prolite"},
					"entitlement": map[string]any{"has_active_subscription": true},
				},
			},
		})
	}))
	defer backend.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:        t.TempDir(),
		InitialConfig:  DefaultPersistedConfig(),
		HTTPClient:     oauth.Client(),
		AuthBaseURL:    oauth.URL,
		BackendBaseURL: backend.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	ctx := context.Background()

	n := now
	seed := func(email, plan, token string) Account {
		acct, _, err := rt.repo.UpsertAccount(ctx, Account{
			Email: email, AccessToken: token, RefreshToken: "rt-" + email, Plan: plan,
			AccountID: "acct-" + strings.Split(email, "@")[0], Status: StatusActive, Enabled: true,
			CreatedAt: n, LastRefreshAt: &n,
		})
		if err != nil {
			t.Fatal(err)
		}
		return acct
	}
	expiring := seed(emailExpiring, "plus", makeTestJWT(emailExpiring, "plus", "u-exp", "acct-exp", expiringExp))
	healthy1 := seed("healthy1@example.com", "plus", makeTestJWT("healthy1@example.com", "plus", "u-h1", "acct-h1", freshExp))
	healthy2 := seed("healthy2@example.com", "plus", makeTestJWT("healthy2@example.com", "plus", "u-h2", "acct-h2", freshExp))
	free1 := seed("free1@example.com", "free", makeTestJWT("free1@example.com", "free", "u-f1", "acct-f1", freshExp))
	free2 := seed("free2@example.com", "free", makeTestJWT("free2@example.com", "free", "u-f2", "acct-f2", freshExp))

	summary := rt.RefreshScheduled(ctx)
	if summary.Checked != 1 || summary.Refreshed != 1 || summary.Failed != 0 {
		t.Fatalf("unexpected scheduled summary: %+v", summary)
	}
	if oauthCalls.Load() != 1 {
		t.Fatalf("expected only expiring account refreshed, oauth calls=%d", oauthCalls.Load())
	}
	if planCalls.Load() != 1 {
		t.Fatalf("expected exactly one plan sync probe, calls=%d", planCalls.Load())
	}
	afterExp, _ := rt.repo.GetAccount(ctx, expiring.ID)
	if afterExp.AccessToken != refreshedToken || afterExp.RefreshToken != "rt-exp-new" {
		t.Fatalf("expiring account not refreshed: %+v", afterExp)
	}
	for _, id := range []string{healthy1.ID, healthy2.ID} {
		acct, _ := rt.repo.GetAccount(ctx, id)
		if acct.Status != StatusActive || acct.AccessToken == "" {
			t.Fatalf("healthy account disturbed: %+v", acct)
		}
	}
	f1, _ := rt.repo.GetAccount(ctx, free1.ID)
	f2, _ := rt.repo.GetAccount(ctx, free2.ID)
	synced := 0
	if f1.Plan == "self_serve_business_prolite" {
		synced++
	}
	if f2.Plan == "self_serve_business_prolite" {
		synced++
	}
	if synced != 1 {
		t.Fatalf("expected exactly one free account plan synced in first round, free1=%q free2=%q", f1.Plan, f2.Plan)
	}

	round2 := rt.RefreshScheduled(ctx)
	if round2.Refreshed != 0 || oauthCalls.Load() != 1 {
		t.Fatalf("second scheduled sweep should not refresh healthy tokens: summary=%+v oauthCalls=%d", round2, oauthCalls.Load())
	}
	if planCalls.Load() != 2 {
		t.Fatalf("expected second free account plan sync on round 2, calls=%d", planCalls.Load())
	}
	f1, _ = rt.repo.GetAccount(ctx, free1.ID)
	f2, _ = rt.repo.GetAccount(ctx, free2.ID)
	if f1.Plan != "self_serve_business_prolite" || f2.Plan != "self_serve_business_prolite" {
		t.Fatalf("expected both free accounts upgraded to dynamic plan, free1=%q free2=%q", f1.Plan, f2.Plan)
	}
}

func TestRefreshTokenForEmailConcurrentSingleflight(t *testing.T) {
	now := time.Now().UTC()
	oldToken := makeTestJWT("single@example.com", "plus", "u1", "a1", now.Add(time.Hour).Unix())
	newToken := makeTestJWT("single@example.com", "plus", "u1", "a1", now.Add(96*time.Hour).Unix())

	var hits atomic.Int32
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		time.Sleep(40 * time.Millisecond)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  newToken,
			"refresh_token": "rt-new",
		})
	}))
	defer oauthSrv.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: DefaultPersistedConfig(),
		HTTPClient:    oauthSrv.Client(),
		AuthBaseURL:   oauthSrv.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())

	if _, _, err := rt.repo.UpsertAccount(context.Background(), Account{
		Email: "single@example.com", AccessToken: oldToken, RefreshToken: "rt-old",
		Plan: "plus", Status: StatusActive, Enabled: true,
	}); err != nil {
		t.Fatal(err)
	}

	const workers = 8
	var wg sync.WaitGroup
	tokens := make([]string, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			tok, _, rerr := rt.refreshTokenForEmail(context.Background(), "single@example.com", oldToken, true, 0)
			tokens[idx] = tok
			errs[idx] = rerr
		}(i)
	}
	wg.Wait()

	if hits.Load() != 1 {
		t.Fatalf("expected exactly 1 /oauth/token call across %d concurrent goroutines, got %d", workers, hits.Load())
	}
	for i := 0; i < workers; i++ {
		if errs[i] != nil || tokens[i] != newToken {
			t.Fatalf("worker %d got token=%q err=%v, want %q", i, tokens[i], errs[i], newToken)
		}
	}
}

func TestOAuthRefresh502SetsTwoMinuteCooldown(t *testing.T) {
	now := time.Now().UTC()
	oldToken := makeTestJWT("jitter@example.com", "plus", "u1", "a1", now.Add(time.Hour).Unix())
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte("bad gateway"))
	}))
	defer oauthSrv.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: DefaultPersistedConfig(),
		HTTPClient:    oauthSrv.Client(),
		AuthBaseURL:   oauthSrv.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())

	acct, _, err := rt.repo.UpsertAccount(context.Background(), Account{
		Email: "jitter@example.com", AccessToken: oldToken, RefreshToken: "rt-old",
		Plan: "plus", Status: StatusActive, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	_, authFailed, rerr := rt.refreshTokenForEmail(context.Background(), acct.Email, oldToken, true, 0)
	if authFailed {
		t.Fatalf("HTTP 502 must not be marked authFailed, err=%v", rerr)
	}
	if !isTransientError(rerr) {
		t.Fatalf("expected OAuthRefreshError HTTP 502 to be transient, got %v", rerr)
	}
	after, gerr := rt.repo.GetAccount(context.Background(), acct.ID)
	if gerr != nil {
		t.Fatal(gerr)
	}
	if after.Status != StatusActive {
		t.Fatalf("account must stay active after OAuth 502, got %q", after.Status)
	}
	if after.CooldownUntil == nil || !after.CooldownUntil.After(time.Now().UTC().Add(90*time.Second)) {
		t.Fatalf("expected persisted CooldownUntil > now+90s after OAuth 502, got %+v", after.CooldownUntil)
	}
}

func TestOAuthRefreshExplicitFreeDowngradeAllowed(t *testing.T) {
	now := time.Now().UTC()
	plusToken := makeTestJWT("downgrade@example.com", "plus", "u1", "a1", now.Add(time.Hour).Unix())
	explicitFreeToken := makeTestJWT("downgrade@example.com", "free", "u1", "a1", now.Add(48*time.Hour).Unix())
	missingClaimToken := makeTestJWT("downgrade@example.com", "", "u1", "a1", now.Add(72*time.Hour).Unix())

	nextTok := missingClaimToken
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": nextTok, "refresh_token": "rt-2"})
	}))
	defer oauthSrv.Close()

	mgr := NewOAuthManager(NewProxyManager(DefaultPersistedConfig, oauthSrv.Client(), nil))
	mgr.authBase = oauthSrv.URL

	acct := Account{Email: "downgrade@example.com", Plan: "plus", AccessToken: plusToken, RefreshToken: "rt-1"}
	gotMissing, changed, err := mgr.RefreshAccountToken(context.Background(), acct, true)
	if err != nil || !changed || gotMissing.Plan != "plus" {
		t.Fatalf("missing plan claim must preserve plus: plan=%q changed=%v err=%v", gotMissing.Plan, changed, err)
	}

	nextTok = explicitFreeToken
	gotFree, changed, err := mgr.RefreshAccountToken(context.Background(), acct, true)
	if err != nil || !changed || gotFree.Plan != "free" {
		t.Fatalf("explicit free claim must downgrade to free: plan=%q changed=%v err=%v", gotFree.Plan, changed, err)
	}
}

func TestRecoverLegacyRateLimitedAndClearCooldownAPI(t *testing.T) {
	dir := t.TempDir()
	repo1, err := OpenRepository(dir)
	if err != nil {
		t.Fatal(err)
	}
	legacy, _, err := repo1.UpsertAccount(context.Background(), Account{
		Email: "legacy@example.com", AccessToken: makeTestJWT("legacy@example.com", "plus", "u1", "a1", time.Now().Add(24*time.Hour).Unix()),
		Plan: "plus", Status: StatusRateLimited, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = repo1.Close()

	rt, err := NewRuntime(RuntimeOptions{DataDir: dir, InitialConfig: DefaultPersistedConfig()})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())

	recovered, err := rt.repo.GetAccount(context.Background(), legacy.ID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Status != StatusActive {
		t.Fatalf("legacy rate_limited row must migrate to active on startup, got %q", recovered.Status)
	}

	until := time.Now().UTC().Add(3 * time.Minute)
	if err := rt.repo.SetCooldown(context.Background(), legacy.ID, until, "upstream_429"); err != nil {
		t.Fatalf("SetCooldown: %v", err)
	}
	cooling, _ := rt.repo.GetAccount(context.Background(), legacy.ID)
	if cooling.EffectiveStatus(time.Now().UTC()) != StatusRateLimited || !cooling.View().CooldownActive {
		t.Fatalf("expected EffectiveStatus=rate_limited & CooldownActive=true, got %+v", cooling.View())
	}
	stats, _, _, _ := rt.repo.Stats(context.Background())
	if stats.RateLimited != 1 || stats.Active != 0 {
		t.Fatalf("expected stats RateLimited=1 Active=0 while cooling, got %+v", stats)
	}

	admin := rt.AdminHandler(AdminCallbacks{})
	recBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPatch, "/accounts/"+legacy.ID, strings.NewReader(`{"status":"rate_limited"}`))
	admin.ServeHTTP(recBad, reqBad)
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("manual status=rate_limited PATCH = %d (%s), want 400", recBad.Code, recBad.Body.String())
	}

	recClear := httptest.NewRecorder()
	reqClear := httptest.NewRequest(http.MethodPost, "/accounts/"+legacy.ID+"/cooldown/clear", strings.NewReader(`{}`))
	admin.ServeHTTP(recClear, reqClear)
	if recClear.Code != http.StatusOK {
		t.Fatalf("POST /cooldown/clear = %d (%s), want 200", recClear.Code, recClear.Body.String())
	}
	cleared, _ := rt.repo.GetAccount(context.Background(), legacy.ID)
	if cleared.CooldownUntil != nil || cleared.View().CooldownActive {
		t.Fatalf("expected cooldown cleared via API, got %+v", cleared.View())
	}

	if err := rt.repo.SetCooldown(context.Background(), legacy.ID, time.Now().UTC().Add(2*time.Minute), "again"); err != nil {
		t.Fatal(err)
	}
	recEnable := httptest.NewRecorder()
	reqEnable := httptest.NewRequest(http.MethodPatch, "/accounts/"+legacy.ID, strings.NewReader(`{"enabled":true}`))
	admin.ServeHTTP(recEnable, reqEnable)
	if recEnable.Code != http.StatusOK {
		t.Fatalf("PATCH enabled=true = %d (%s)", recEnable.Code, recEnable.Body.String())
	}
	reEnabled, _ := rt.repo.GetAccount(context.Background(), legacy.ID)
	if reEnabled.CooldownUntil != nil || reEnabled.View().CooldownActive {
		t.Fatalf("expected cooldown cleared on re-enable PATCH, got %+v", reEnabled.View())
	}
}

func TestParseRetryAfterHeaderAndSSERateLimit(t *testing.T) {
	now := time.Now().UTC()
	hdrErr := &UpstreamHTTPError{Context: "/conv", StatusCode: http.StatusTooManyRequests, RetryAfter: 120 * time.Second}
	if d, ok := ParseRateLimitRetryAfter(hdrErr, now); !ok || d != 120*time.Second {
		t.Fatalf("header Retry-After = %v %v, want 120s true", d, ok)
	}
	jsonErr := &UpstreamHTTPError{Context: "/conv", StatusCode: http.StatusTooManyRequests, Body: `{"error":{"resets_in_seconds":95}}`}
	if d, ok := ParseRateLimitRetryAfter(jsonErr, now); !ok || d != 95*time.Second {
		t.Fatalf("JSON resets_in_seconds = %v %v, want 95s true", d, ok)
	}

	sseBody := "data: {\"error\":\"usage_cap_reached\"}\n\ndata: [DONE]\n\n"
	_, err := readConversationSSE(strings.NewReader(sseBody), nil)
	if !IsRateLimitError(err) {
		t.Fatalf("expected SSE usage_cap_reached to satisfy IsRateLimitError, got %v", err)
	}
	var sseErr *UpstreamSSEError
	if !errors.As(err, &sseErr) || !sseErr.RateLimited {
		t.Fatalf("expected *UpstreamSSEError{RateLimited:true}, got %T %v", err, err)
	}

	var attempts atomic.Int32
	mockTLS := protocolTestMock("", func(_ string) *fhttp.Response {
		attempts.Add(1)
		return fhttpTextResp(http.StatusOK, "text/event-stream", sseBody)
	})

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: DefaultPersistedConfig(),
		TLSClient:     mockTLS,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	acct, _, err := rt.repo.UpsertAccount(context.Background(), Account{
		Email: "sse@example.com", AccessToken: makeTestJWT("sse@example.com", "plus", "u1", "a1", now.Add(24*time.Hour).Unix()),
		Plan: "plus", Status: StatusActive, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, _, turnErr := rt.runTextTurnWithMeta(context.Background(), AccountScope{}, "auto", []map[string]any{{"role": "user", "content": "hi"}}, "", false, nil)
	if !IsRateLimitError(turnErr) {
		t.Fatalf("expected rate limit error from SSE turn, got %v", turnErr)
	}
	after, _ := rt.repo.GetAccount(context.Background(), acct.ID)
	if after.Status != StatusActive {
		t.Fatalf("SSE rate limit must NOT persist status=rate_limited, got %q", after.Status)
	}
	if after.CooldownUntil == nil || !after.CooldownUntil.After(now.Add(30*time.Second)) {
		t.Fatalf("expected persisted cooldown after SSE rate limit, got %+v", after.CooldownUntil)
	}
}

func TestRefreshScheduledKeepaliveDefinitiveInvalidationAndPlanSyncCursor(t *testing.T) {
	now := time.Now().UTC()
	freshExp := now.Add(96 * time.Hour).Unix()
	oldTime := now.Add(-5 * 24 * time.Hour)

	var oauthHitsMu sync.Mutex
	var oauthHits []string
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		rtTok := r.Form.Get("refresh_token")
		oauthHitsMu.Lock()
		oauthHits = append(oauthHits, rtTok)
		oauthHitsMu.Unlock()
		if rtTok == "rt-revoked" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"revoked"}`))
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  makeTestJWT("ok@example.com", "plus", "u", "a", now.Add(120*time.Hour).Unix()),
			"refresh_token": rtTok + "-new",
		})
	}))
	defer oauthSrv.Close()

	var planAuthsMu sync.Mutex
	var planAuths []string
	backendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/backend-api/accounts/check/v4-2023-04-27" {
			http.NotFound(w, r)
			return
		}
		planAuthsMu.Lock()
		planAuths = append(planAuths, r.Header.Get("Authorization"))
		planAuthsMu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{
			"accounts": map[string]any{
				"default": map[string]any{
					"account":     map[string]any{"account_id": "acct-free", "plan_type": "free"},
					"entitlement": map[string]any{"has_active_subscription": false},
				},
			},
		})
	}))
	defer backendSrv.Close()

	cfg := DefaultPersistedConfig()
	cfg.AutoRemoveInvalid = false
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:        t.TempDir(),
		InitialConfig:  cfg,
		HTTPClient:     oauthSrv.Client(),
		AuthBaseURL:    oauthSrv.URL,
		BackendBaseURL: backendSrv.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())
	ctx := context.Background()

	seedOld := func(email, rtVal string, age time.Time, plan string) Account {
		a, _, err := rt.repo.UpsertAccount(ctx, Account{
			Email: email, AccessToken: makeTestJWT(email, plan, "u-"+email, "a-"+email, freshExp),
			RefreshToken: rtVal, Plan: plan, Status: StatusActive, Enabled: true,
			CreatedAt: age, LastRefreshAt: &age,
		})
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	revoked := seedOld("revoked@example.com", "rt-revoked", oldTime.Add(-4*time.Hour), "plus")
	_ = seedOld("old1@example.com", "rt-old1", oldTime.Add(-3*time.Hour), "plus")
	_ = seedOld("old2@example.com", "rt-old2", oldTime.Add(-2*time.Hour), "plus")
	_ = seedOld("old3@example.com", "rt-old3", oldTime.Add(-1*time.Hour), "plus")
	f1 := seedOld("free1@example.com", "rt-f1", now, "free")
	f2 := seedOld("free2@example.com", "rt-f2", now, "free")

	_ = rt.RefreshScheduled(ctx)
	oauthHitsMu.Lock()
	gotHits := len(oauthHits)
	oauthHitsMu.Unlock()
	if gotHits > 3 {
		t.Fatalf("keepalive must cap at 3 oldest accounts, got %d OAuth calls", gotHits)
	}
	afterRevoked, _ := rt.repo.GetAccount(ctx, revoked.ID)
	if afterRevoked.Status != StatusError {
		t.Fatalf("definitive invalid_grant in RefreshScheduled must mark account error, got %q", afterRevoked.Status)
	}

	_ = rt.RefreshScheduled(ctx)
	planAuthsMu.Lock()
	defer planAuthsMu.Unlock()
	if len(planAuths) < 2 {
		t.Fatalf("expected 2 planSync probes across 2 sweeps, got %d", len(planAuths))
	}
	if planAuths[0] == planAuths[1] {
		t.Fatalf("planSync cursor stuck on same account across sweeps (%q)", f1.Email+"/"+f2.Email)
	}

	// RefreshAccount direct call must also handle definitive invalid_grant.
	rev2 := seedOld("revoked2@example.com", "rt-revoked", now, "plus")
	if _, _, err := rt.RefreshAccount(ctx, rev2.ID, true); err == nil {
		t.Fatal("expected definitive error from RefreshAccount")
	}
	afterRev2, _ := rt.repo.GetAccount(ctx, rev2.ID)
	if afterRev2.Status != StatusError {
		t.Fatalf("definitive invalid_grant in RefreshAccount must mark account error, got %q", afterRev2.Status)
	}
}

func TestGatewayDistinguishes403ScopeMismatchVs429CooldownAnd400MediaModel(t *testing.T) {
	now := time.Now().UTC()
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: DefaultPersistedConfig(),
		TLSClient:     protocolTestMock("", nil),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(context.Background())

	freeAcct, _, err := rt.repo.UpsertAccount(context.Background(), Account{
		Email: "free-only@example.com", AccessToken: makeTestJWT("free-only@example.com", "free", "u1", "a1", now.Add(24*time.Hour).Unix()),
		Plan: "free", Status: StatusActive, Enabled: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	endpoints := []struct {
		name string
		call func(scope AccountScope, body string) *httptest.ResponseRecorder
		body func(model string, stream bool) string
	}{
		{
			name: "chat_completions",
			call: func(scope AccountScope, body string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body))
				rt.HandleChatCompletions(rec, req, scope)
				return rec
			},
			body: func(model string, stream bool) string {
				b, _ := json.Marshal(map[string]any{
					"model":    model,
					"stream":   stream,
					"messages": []any{map[string]any{"role": "user", "content": "hi"}},
				})
				return string(b)
			},
		},
		{
			name: "responses",
			call: func(scope AccountScope, body string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(body))
				rt.HandleResponses(rec, req, scope)
				return rec
			},
			body: func(model string, stream bool) string {
				b, _ := json.Marshal(map[string]any{"model": model, "stream": stream, "input": "hi"})
				return string(b)
			},
		},
		{
			name: "anthropic_messages",
			call: func(scope AccountScope, body string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(body))
				rt.HandleAnthropicMessages(rec, req, scope)
				return rec
			},
			body: func(model string, stream bool) string {
				b, _ := json.Marshal(map[string]any{
					"model":    model,
					"stream":   stream,
					"messages": []any{map[string]any{"role": "user", "content": "hi"}},
				})
				return string(b)
			},
		},
	}

	proScope := AccountScope{Mode: "plans", Plans: []string{"pro"}}
	for _, ep := range endpoints {
		// 1. Scope mismatch -> 403 no_authorized_account (including chat stream!)
		for _, stream := range []bool{false, true} {
			if ep.name != "chat_completions" && stream {
				continue
			}
			rec := ep.call(proScope, ep.body("auto", stream))
			if rec.Code != http.StatusForbidden || !strings.Contains(rec.Body.String(), "no_authorized_account") {
				t.Fatalf("%s (stream=%v) scope mismatch = %d %s, want 403 no_authorized_account",
					ep.name, stream, rec.Code, rec.Body.String())
			}
			// 2. Blocked media model -> 400
			recMedia := ep.call(AccountScope{}, ep.body("gpt-image-1", stream))
			if recMedia.Code != http.StatusBadRequest {
				t.Fatalf("%s (stream=%v) media model = %d %s, want 400",
					ep.name, stream, recMedia.Code, recMedia.Body.String())
			}
		}
	}

	// 3. All authorized accounts cooling -> 429 insufficient_quota + Retry-After > 0
	if err := rt.repo.SetCooldown(context.Background(), freeAcct.ID, time.Now().UTC().Add(90*time.Second), "429"); err != nil {
		t.Fatal(err)
	}
	for _, ep := range endpoints {
		for _, stream := range []bool{false, true} {
			if ep.name != "chat_completions" && stream {
				continue
			}
			rec := ep.call(AccountScope{}, ep.body("auto", stream))
			if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), "insufficient_quota") {
				t.Fatalf("%s (stream=%v) all cooling = %d %s, want 429 insufficient_quota",
					ep.name, stream, rec.Code, rec.Body.String())
			}
			if ra := strings.TrimSpace(rec.Header().Get("Retry-After")); ra == "" || ra == "0" {
				t.Fatalf("%s (stream=%v) missing Retry-After header: %q", ep.name, stream, ra)
			}
			if strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
				t.Fatalf("%s (stream=%v) committed text/event-stream before first token on error", ep.name, stream)
			}
		}
	}
}

func TestIsRateLimitMarkerRejectsNonRateLimitExceededAndSubstrings(t *testing.T) {
	shouldReject := []string{
		"",
		"context_length_exceeded",
		"max_tokens exceeded for this model",
		"request_id 14290 failed",
		"upstream port 4290 unreachable",
		"invalid_request_error",
	}
	for _, input := range shouldReject {
		if isRateLimitMarker(input) {
			t.Fatalf("isRateLimitMarker(%q) = true, want false", input)
		}
	}

	shouldMatch := []string{
		"rate_limit_exceeded",
		"quota_exceeded",
		"insufficient_quota",
		"usage_cap",
		"too_many_requests",
		"limit_reached",
		"429",
		"HTTP 429: slow down",
		"status=429",
		"rate_limit",
	}
	for _, input := range shouldMatch {
		if !isRateLimitMarker(input) {
			t.Fatalf("isRateLimitMarker(%q) = false, want true", input)
		}
	}
}

func TestWave2ChatGPTHardening(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()
	freshExp := now.Add(48 * time.Hour).Unix()

	// 1. SetCooldown keeps winning longer reason & Stats counts RAM-only cooling account.
	repo, err := OpenRepository(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer repo.Close()

	acct, _, err := repo.UpsertAccount(ctx, Account{
		Email: "cool@example.com", AccessToken: makeTestJWT("cool@example.com", "plus", "u1", "a1", freshExp),
		Plan: "plus", Status: StatusActive, Enabled: true, CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	longUntil := now.Add(10 * time.Minute)
	if err := repo.SetCooldown(ctx, acct.ID, longUntil, "long_reason"); err != nil {
		t.Fatal(err)
	}
	if err := repo.SetCooldown(ctx, acct.ID, now.Add(2*time.Minute), "short_reason"); err != nil {
		t.Fatal(err)
	}
	got, err := repo.GetAccount(ctx, acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.CooldownReason != "long_reason" {
		t.Fatalf("shorter SetCooldown overwrote reason: got %q, want %q", got.CooldownReason, "long_reason")
	}

	// Simulate RAM-only active cooldown with nil DB CooldownUntil.
	if err := repo.db.WithContext(ctx).Model(&Account{}).Where("id = ?", acct.ID).Update("cooldown_until", nil).Error; err != nil {
		t.Fatal(err)
	}
	stats, _, _, _ := repo.Stats(ctx)
	if stats.RateLimited != 1 || stats.Active != 0 {
		t.Fatalf("Stats() dropped RAM-cooling account: active=%d rate_limited=%d", stats.Active, stats.RateLimited)
	}

	// 2. withAccountBackend skips OAuth refresh when Email == "".
	var oauthCalls atomic.Int32
	oauthSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		oauthCalls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	}))
	defer oauthSrv.Close()

	var planAuths []string
	var planAuthsMu sync.Mutex
	backendSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/backend-api/me" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"detail":"invalid token"}`))
			return
		}
		if r.URL.Path == "/backend-api/accounts/check/v4-2023-04-27" {
			planAuthsMu.Lock()
			planAuths = append(planAuths, r.Header.Get("Authorization"))
			planAuthsMu.Unlock()
			_ = json.NewEncoder(w).Encode(map[string]any{"accounts": map[string]any{}})
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer backendSrv.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:        t.TempDir(),
		InitialConfig:  DefaultPersistedConfig(),
		HTTPClient:     oauthSrv.Client(),
		AuthBaseURL:    oauthSrv.URL,
		BackendBaseURL: backendSrv.URL,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer rt.Shutdown(ctx)

	noEmail, _, err := rt.repo.UpsertAccount(ctx, Account{
		Email: "legacy-empty@example.com", AccessToken: makeTestJWT("", "plus", "u-ne", "a-ne", freshExp),
		RefreshToken: "rt-ne", Plan: "plus", Status: StatusActive, Enabled: true, CreatedAt: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := rt.repo.db.WithContext(ctx).Model(&Account{}).Where("id = ?", noEmail.ID).Update("email", "").Error; err != nil {
		t.Fatal(err)
	}
	_, _ = rt.withAccountBackend(ctx, noEmail.ID, func(client *BackendClient) error {
		return &UpstreamHTTPError{StatusCode: http.StatusUnauthorized, Body: "unauthorized"}
	})
	if oauthCalls.Load() != 0 {
		t.Fatalf("withAccountBackend called OAuth refresh for empty-email account (%d calls)", oauthCalls.Load())
	}

	// 3. RefreshScheduled planSync skips cooling accounts.
	f1Tok := makeTestJWT("f1@example.com", "free", "u-f1", "a-f1", freshExp)
	f2Tok := makeTestJWT("f2@example.com", "free", "u-f2", "a-f2", freshExp)
	f1, _, err := rt.repo.UpsertAccount(ctx, Account{
		Email: "f1@example.com", AccessToken: f1Tok, RefreshToken: "rt-f1",
		Plan: "free", Status: StatusActive, Enabled: true, CreatedAt: now, LastRefreshAt: &now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := rt.repo.UpsertAccount(ctx, Account{
		Email: "f2@example.com", AccessToken: f2Tok, RefreshToken: "rt-f2",
		Plan: "free", Status: StatusActive, Enabled: true, CreatedAt: now, LastRefreshAt: &now,
	}); err != nil {
		t.Fatal(err)
	}
	if err := rt.repo.SetCooldown(ctx, f1.ID, now.Add(5*time.Minute), "rate_limit"); err != nil {
		t.Fatal(err)
	}
	_ = rt.RefreshScheduled(ctx)
	planAuthsMu.Lock()
	for _, auth := range planAuths {
		if auth == "Bearer "+f1Tok {
			planAuthsMu.Unlock()
			t.Fatalf("RefreshScheduled planSync probed cooling account f1")
		}
	}
	planAuthsMu.Unlock()

	// 4. effectiveRateLimitWait surfaces earliest ready time when retryWait > 0.
	rlErr := &UpstreamHTTPError{StatusCode: http.StatusTooManyRequests, RetryAfter: 180 * time.Second}
	if wait := effectiveRateLimitWait(30*time.Second, rlErr, now); wait != 30*time.Second {
		t.Fatalf("effectiveRateLimitWait(30s, 180s) = %v, want 30s", wait)
	}
	if wait := effectiveRateLimitWait(180*time.Second, rlErr, now); wait != 180*time.Second {
		t.Fatalf("effectiveRateLimitWait(180s, 180s) = %v, want 180s", wait)
	}
	if wait := effectiveRateLimitWait(0, rlErr, now); wait != 180*time.Second {
		t.Fatalf("effectiveRateLimitWait(0, 180s) = %v, want 180s", wait)
	}
}
