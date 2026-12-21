package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestRestricted11140QuarantinesAndFailsOverToHealthyAccount(t *testing.T) {
	restrictedBody := `{"code":11140,"msg":"request illegal","requestId":"177c2afb2553937ea0c40c0647883866","displayMsg":{"en":"Your account has been restricted due to unusual activity"},"actions":["EDIT_INPUT","SUBMIT_FEEDBACK"]}`

	var calledTokens []string
	var mu sync.Mutex
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			auth := r.Header.Get("Authorization")
			mu.Lock()
			calledTokens = append(calledTokens, auth)
			mu.Unlock()
			if strings.Contains(auth, "tok-banned") {
				return &http.Response{
					StatusCode: http.StatusForbidden,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(restrictedBody)),
				}, nil
			}
			return makeCodeBuddySSEOKResponse("healthy-reply"), nil
		}),
	}

	var persistedCount atomic.Int32
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{ID: "acct-banned", Name: "banned@example.com", Region: RegionIntl, AuthKind: AuthKindOAuth, AccessToken: "tok-banned", Enabled: true},
		{ID: "acct-good", Name: "good@example.com", Region: RegionIntl, AuthKind: AuthKindOAuth, AccessToken: "tok-good", Enabled: true},
	}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    client,
		IsEnabled:     func() bool { return true },
		OnSave: func(PersistedConfig) error {
			persistedCount.Add(1)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// First request starts on acct-banned -> receives 403 11140 -> must quarantine acct-banned and failover to acct-good.
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","stream":false,"messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, req, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 after 11140 failover; body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "healthy-reply") {
		t.Fatalf("expected healthy-reply in body, got: %s", rec.Body.String())
	}
	if persistedCount.Load() == 0 {
		t.Fatalf("expected PersistConfig to be called when recording 11140 restriction")
	}

	banned, ok := rt.pool.Get("acct-banned")
	if !ok {
		t.Fatalf("acct-banned missing from pool")
	}
	if banned.CooldownUntil == nil || time.Until(*banned.CooldownUntil) < 5*time.Hour {
		t.Fatalf("acct-banned CooldownUntil = %v, want >= 5h quarantine", banned.CooldownUntil)
	}
	if !IsAccountRestrictedError(0, banned.LastError) {
		t.Fatalf("acct-banned LastError = %q, want 11140 marker recorded", banned.LastError)
	}

	// AccountView must expose status "restricted" and PoolStats.Restricted == 1.
	views := rt.pool.Views()
	foundRestricted := false
	for _, v := range views {
		if v.ID == "acct-banned" {
			if v.Status != "restricted" {
				t.Fatalf("acct-banned view status = %q, want %q", v.Status, "restricted")
			}
			foundRestricted = true
		}
	}
	if !foundRestricted {
		t.Fatalf("acct-banned view not found")
	}
	if stats := rt.pool.DetailedStats(); stats.Restricted != 1 {
		t.Fatalf("DetailedStats().Restricted = %d, want 1", stats.Restricted)
	}

	// Second request must NOT hit acct-banned again.
	mu.Lock()
	calledTokens = nil
	mu.Unlock()
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","stream":false,"messages":[{"role":"user","content":"second"}]}`))
	rec2 := httptest.NewRecorder()
	rt.HandleChatCompletions(rec2, req2, AccountScope{})
	if rec2.Code != http.StatusOK {
		t.Fatalf("second request status = %d, want 200", rec2.Code)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(calledTokens) != 1 || !strings.Contains(calledTokens[0], "tok-good") {
		t.Fatalf("second request called tokens = %v, want only tok-good", calledTokens)
	}
}

func TestRateLimit6004HonorsResetAtTimestamp(t *testing.T) {
	resetAt := time.Now().UTC().Add(4 * time.Hour).Unix()
	body6004 := map[string]any{
		"code":    6004,
		"msg":     "usage exceeds frequency limit",
		"resetAt": resetAt,
		"extra":   map[string]any{"resetAt": resetAt},
	}
	raw6004, _ := json.Marshal(body6004)

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusTooManyRequests,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(bytes.NewReader(raw6004)),
			}, nil
		}),
	}

	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{ID: "acct-rl", Name: "rl@example.com", Region: RegionIntl, AuthKind: AuthKindOAuth, AccessToken: "tok-rl", Enabled: true},
	}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    client,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","stream":false,"messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, req, AccountScope{})
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}

	acct, _ := rt.pool.Get("acct-rl")
	if acct.CooldownUntil == nil {
		t.Fatalf("expected CooldownUntil to be set for 6004 resetAt")
	}
	rem := time.Until(*acct.CooldownUntil)
	if rem < 3*time.Hour+50*time.Minute || rem > 4*time.Hour+5*time.Minute {
		t.Fatalf("cooldown remaining = %v, want ~4h from resetAt (not fixed 60s)", rem)
	}
}

func TestStickySessionKeepsConversationOnSameAccountAndFailsOverWhenUnavailable(t *testing.T) {
	var used []string
	var mu sync.Mutex
	var failFirst atomic.Bool
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			auth := r.Header.Get("Authorization")
			mu.Lock()
			used = append(used, auth)
			mu.Unlock()
			if failFirst.Load() && strings.Contains(auth, "tok-a") {
				return &http.Response{
					StatusCode: http.StatusForbidden,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"code":11140,"msg":"request illegal","requestId":"req-sticky-1"}`)),
				}, nil
			}
			return makeCodeBuddySSEOKResponse("ok"), nil
		}),
	}

	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{ID: "acct-a", Name: "a@example.com", Region: RegionIntl, AuthKind: AuthKindOAuth, AccessToken: "tok-a", Enabled: true},
		{ID: "acct-b", Name: "b@example.com", Region: RegionIntl, AuthKind: AuthKindOAuth, AccessToken: "tok-b", Enabled: true},
	}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    client,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// Three consecutive turns in the same conversation must stay pinned to the first chosen account.
	for i := 0; i < 3; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","stream":false,"messages":[{"role":"user","content":"turn"}]}`))
		req.Header.Set("X-Session-Id", "conv-sticky-42")
		rec := httptest.NewRecorder()
		rt.HandleChatCompletions(rec, req, AccountScope{})
		if rec.Code != http.StatusOK {
			t.Fatalf("turn %d status = %d, want 200", i+1, rec.Code)
		}
	}
	mu.Lock()
	if len(used) != 3 || used[0] != used[1] || used[1] != used[2] {
		t.Fatalf("expected all 3 turns of same session on same account, got %v", used)
	}
	used = nil
	mu.Unlock()

	// Once acct-a gets 11140, the same session fails over cleanly to acct-b and sticks to acct-b.
	failFirst.Store(true)
	req4 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","stream":false,"messages":[{"role":"user","content":"turn4"}]}`))
	req4.Header.Set("X-Session-Id", "conv-sticky-42")
	rec4 := httptest.NewRecorder()
	rt.HandleChatCompletions(rec4, req4, AccountScope{})
	if rec4.Code != http.StatusOK {
		t.Fatalf("turn 4 status = %d, want 200 after sticky failover", rec4.Code)
	}
	mu.Lock()
	if len(used) != 2 || !strings.Contains(used[1], "tok-b") {
		t.Fatalf("turn 4 calls = %v, want failover to tok-b", used)
	}
	mu.Unlock()
}

func TestAccountProbePreserves11140RestrictionStatus(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return jsonResponse(http.StatusOK, map[string]any{
				"code": 0,
				"data": map[string]any{
					"models": []map[string]any{{"id": "deepseek-v4.1-flash", "name": "DeepSeek"}},
				},
			}), nil
		}),
	}

	until := time.Now().UTC().Add(5 * time.Hour)
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{
			ID:            "acct-r",
			Name:          "restricted@example.com",
			Region:        RegionIntl,
			AuthKind:      AuthKindOAuth,
			AccessToken:   "tok-r",
			Enabled:       true,
			LastError:     `{"code":11140,"msg":"request illegal","requestId":"req-probe-11140"}`,
			FailCount:     1,
			CooldownUntil: &until,
		},
	}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    client,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	res, err := rt.TestAccount(context.Background(), "acct-r")
	if err != nil {
		t.Fatalf("TestAccount error: %v", err)
	}
	if ok, _ := res["ok"].(bool); ok {
		t.Fatalf("TestAccount returned ok=true for 11140-restricted account; must report restricted instead of masking it")
	}
	acct, _ := rt.pool.Get("acct-r")
	if !IsAccountRestrictedError(0, acct.LastError) {
		t.Fatalf("TestAccount wiped 11140 LastError: %q", acct.LastError)
	}
	if acct.CooldownUntil == nil {
		t.Fatalf("TestAccount cleared CooldownUntil on 11140-restricted account")
	}
}

func TestQuickAppealEndpointSubmitsFeedbackAndGeneratesSSOJumpURL(t *testing.T) {
	var feedbackReceived struct {
		content    string
		clientType string
		userID     string
		machineID  string
		path       string
	}
	var authCodeCalled atomic.Bool

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/v2/feedback":
				feedbackReceived.path = r.URL.Path
				_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
				if err != nil {
					t.Errorf("invalid Content-Type %q: %v", r.Header.Get("Content-Type"), err)
				}
				mr := multipart.NewReader(r.Body, params["boundary"])
				for {
					part, perr := mr.NextPart()
					if errors.Is(perr, io.EOF) {
						break
					}
					if perr != nil {
						t.Errorf("read multipart: %v", perr)
						break
					}
					valBytes, _ := io.ReadAll(part)
					switch part.FormName() {
					case "content":
						feedbackReceived.content = string(valBytes)
					case "client_type":
						feedbackReceived.clientType = string(valBytes)
					case "user_id":
						feedbackReceived.userID = string(valBytes)
					case "machine_id":
						feedbackReceived.machineID = string(valBytes)
					}
				}
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"feedback_id":  "fb-11140-ok",
						"redirect_url": "https://www.codebuddy.ai/feedback/fb-11140-ok",
					},
				}), nil
			case "/billing/saas/generate-authcode":
				authCodeCalled.Store(true)
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"auth_code": "sso-code-xyz",
					},
				}), nil
			default:
				return jsonResponse(http.StatusNotFound, map[string]any{"code": 404}), nil
			}
		}),
	}

	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{
			ID:          "acct-appeal",
			Name:        "user@example.com",
			Email:       "user@example.com",
			UserID:      "uid-999",
			Region:      RegionIntl,
			AuthKind:    AuthKindOAuth,
			AccessToken: "tok-appeal",
			Domain:      "www.codebuddy.ai",
			Enabled:     true,
			LastError:   `{"code":11140,"msg":"request illegal","requestId":"177c2afb2553937ea0c40c0647883866"}`,
		},
	}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    client,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	handler := rt.AdminHandler(AdminCallbacks{})
	req := httptest.NewRequest(http.MethodPost, "/accounts/acct-appeal/appeal", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}

	var resp AppealResult
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !resp.Submitted || resp.FeedbackID != "fb-11140-ok" {
		t.Fatalf("expected submitted=true & feedback_id=fb-11140-ok, got %+v", resp)
	}
	if resp.RequestID != "177c2afb2553937ea0c40c0647883866" {
		t.Fatalf("request_id = %q, want 177c2afb2553937ea0c40c0647883866", resp.RequestID)
	}
	if !authCodeCalled.Load() || !strings.Contains(resp.SSOAppealURL, "jumpLoginByCode?code=sso-code-xyz") {
		t.Fatalf("expected SSO jump URL with sso-code-xyz, got %q", resp.SSOAppealURL)
	}
	if !strings.Contains(feedbackReceived.content, "177c2afb2553937ea0c40c0647883866") || feedbackReceived.userID != "uid-999" {
		t.Fatalf("feedback multipart missing expected fields: %+v", feedbackReceived)
	}
	if resp.SupportEmail != "workbuddycode_ai@tencent.com" || !strings.HasPrefix(resp.MailtoURL, "mailto:workbuddycode_ai@tencent.com?") {
		t.Fatalf("unexpected support email / mailto: %+v", resp)
	}
}

func TestQuickAppealEndpointGracefulFallbackWhenUpstreamFails(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("proxy connect timeout")
		}),
	}

	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{
			ID:          "acct-cn",
			Name:        "cnuser@example.com",
			Email:       "cnuser@example.com",
			UserID:      "uid-cn",
			Region:      RegionCN,
			AuthKind:    AuthKindOAuth,
			AccessToken: "tok-cn",
			Domain:      "www.codebuddy.cn",
			Enabled:     true,
			LastError:   `{"code":11140,"msg":"request illegal","requestId":"req-cn-11140"}`,
		},
	}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    client,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	handler := rt.AdminHandler(AdminCallbacks{})
	req := httptest.NewRequest(http.MethodPost, "/accounts/acct-cn/appeal", strings.NewReader(`{"content":"Please review my account"}`))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 with fallback links even when upstream fails; body=%s", rec.Code, rec.Body.String())
	}
	var resp AppealResult
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if resp.Submitted {
		t.Fatalf("expected submitted=false on transport failure")
	}
	if resp.SubmitError == "" {
		t.Fatalf("expected submit_error to explain upstream failure")
	}
	if resp.SupportEmail != "codebuddy@tencent.com" {
		t.Fatalf("CN support email = %q, want codebuddy@tencent.com", resp.SupportEmail)
	}
	if !strings.Contains(resp.SupportURL, "cloud.tencent.com/online-service") {
		t.Fatalf("CN support URL = %q, want online-service fallback", resp.SupportURL)
	}
	if resp.AppealText != "Please review my account" {
		t.Fatalf("appeal_text = %q, want custom content", resp.AppealText)
	}
}

func TestQuickAppealFallsBackToPortalFeedbackOn404(t *testing.T) {
	var paths []string
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			paths = append(paths, r.URL.Path)
			if r.URL.Path == "/v2/feedback" {
				return jsonResponse(http.StatusNotFound, map[string]any{"error_msg": "404 Route Not Found"}), nil
			}
			if r.URL.Path == "/portal/feedback" {
				return jsonResponse(http.StatusOK, map[string]any{"success": true, "feedbackId": "portal-fb-77"}), nil
			}
			return jsonResponse(http.StatusNotFound, map[string]any{}), nil
		}),
	}
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{ID: "acct-p", Name: "portal@example.com", Region: RegionIntl, AuthKind: AuthKindOAuth, AccessToken: "tok-p", Enabled: true},
	}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    client,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	res, err := rt.SubmitQuickAppeal(context.Background(), "acct-p", "Review request", false)
	if err != nil {
		t.Fatalf("SubmitQuickAppeal: %v", err)
	}
	if !res.Submitted || res.FeedbackID != "portal-fb-77" || res.EndpointUsed != "/portal/feedback" {
		t.Fatalf("expected portal fallback success, got %+v (paths=%v)", res, paths)
	}
}

func TestCodeBuddyFailoverHardeningIdempotentRefreshAndHTTP200JSONError(t *testing.T) {
	pool := NewAccountPool([]Account{
		{ID: "acct-1", Name: "one", AuthKind: AuthKindOAuth, AccessToken: "old-a", RefreshToken: "old-r", Enabled: true},
		{ID: "acct-2", Name: "two", AuthKind: AuthKindOAuth, AccessToken: "tok-2", Enabled: true},
	})
	refreshed := Account{ID: "acct-1", AuthKind: AuthKindOAuth, AccessToken: "new-a", RefreshToken: "new-r"}
	if _, ok := pool.ApplyRefreshedAccount(Account{ID: "acct-1", AuthKind: AuthKindOAuth, AccessToken: "old-a", RefreshToken: "old-r"}, refreshed); !ok {
		t.Fatal("first ApplyRefreshedAccount should succeed")
	}
	// Sibling singleflight goroutine presenting stale expected tokens when current already equals refreshed must succeed idempotently.
	if got, ok := pool.ApplyRefreshedAccount(Account{ID: "acct-1", AuthKind: AuthKindOAuth, AccessToken: "old-a", RefreshToken: "old-r"}, refreshed); !ok || got.AccessToken != "new-a" {
		t.Fatalf("second identical ApplyRefreshedAccount should be idempotent, got ok=%v tok=%q", ok, got.AccessToken)
	}

	// HTTP 200 JSON error body with zero SSE data: lines must return error instead of empty success.
	if _, err := collectSSEResponse(strings.NewReader(`{"code":11140,"msg":"request illegal"}`), "gpt-5", nil); err == nil {
		t.Fatal("expected collectSSEResponse to reject HTTP 200 JSON error body")
	}

	// Non-11140 403 and 402 must apply cooldown and clear sticky session bindings.
	pool.BindSession("sess-403", "acct-1")
	pool.RecordFailure("acct-1", http.StatusForbidden, "forbidden", 0)
	a1, _ := pool.Get("acct-1")
	if a1.CooldownUntil == nil || !a1.CooldownUntil.After(time.Now().UTC()) {
		t.Fatalf("expected 403 cooldown on acct-1, got %+v", a1.CooldownUntil)
	}
	cands := pool.PickCandidatesForSession("", AccountScope{}, "sess-403")
	if len(cands) != 1 || cands[0].ID != "acct-2" {
		t.Fatalf("expected failover to acct-2 after 403 cleared sticky, got %+v", cands)
	}
}
