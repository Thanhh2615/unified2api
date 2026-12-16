package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"unified2api/internal/search"
	"unified2api/internal/webtools"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) {
	return f(r)
}

type errReader struct {
	prefix []byte
	err    error
}

func (r *errReader) Read(p []byte) (int, error) {
	if len(r.prefix) > 0 {
		n := copy(p, r.prefix)
		r.prefix = r.prefix[n:]
		return n, nil
	}
	return 0, r.err
}

func makeTestJWT(claims map[string]any) string {
	hdr := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS256","typ":"JWT"}`))
	bodyBytes, _ := json.Marshal(claims)
	body := base64.RawURLEncoding.EncodeToString(bodyBytes)
	return hdr + "." + body + ".sig"
}

func jsonResponse(status int, body any) *http.Response {
	raw, _ := json.Marshal(body)
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(raw)),
	}
}

func sseResponse(chunks ...string) *http.Response {
	var b strings.Builder
	for _, c := range chunks {
		b.WriteString("data: ")
		b.WriteString(c)
		b.WriteString("\n\n")
	}
	b.WriteString("data: [DONE]\n\n")
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(b.String())),
	}
}

func TestRegionDetectionAndEndpoints(t *testing.T) {
	cnJWT := makeTestJWT(map[string]any{"iss": "https://www.codebuddy.cn", "sub": "u_cn"})
	intlJWT := makeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai", "sub": "u_intl"})

	if got := DetectRegion("", cnJWT, RegionIntl); got != RegionCN {
		t.Fatalf("expected cn from JWT iss, got %q", got)
	}
	if got := DetectRegion("", intlJWT, RegionCN); got != RegionIntl {
		t.Fatalf("expected intl from JWT iss, got %q", got)
	}
	if got := DetectRegion("workbuddy.cn", "", RegionIntl); got != RegionCN {
		t.Fatalf("expected cn from domain, got %q", got)
	}

	if got := ChatBaseURL(Account{Region: RegionCN}); got != EndpointCNCLI {
		t.Fatalf("expected %s, got %s", EndpointCNCLI, got)
	}
	if got := ChatBaseURL(Account{Region: RegionIntl}); got != EndpointIntlCLI {
		t.Fatalf("expected %s, got %s", EndpointIntlCLI, got)
	}
	if got := ChatBaseURL(Account{Region: RegionCN, Domain: "www.workbuddy.cn"}); got != EndpointCNWork {
		t.Fatalf("expected %s, got %s", EndpointCNWork, got)
	}
	if got := BillingBaseURL(Account{Region: RegionCN}); got != EndpointCNWeb {
		t.Fatalf("expected %s, got %s", EndpointCNWeb, got)
	}
}

func TestThinkingLadderAndSuffixSplitting(t *testing.T) {
	known := map[string]bool{
		"claude-sonnet-4-6": true,
		"gpt-5.4":           true,
	}
	base, eff := SplitModelEffortSuffix("claude-sonnet-4-6-high", known)
	if base != "claude-sonnet-4-6" || eff != "high" {
		t.Fatalf("unexpected split: base=%q eff=%q", base, eff)
	}
	base, eff = SplitModelEffortSuffix("claude-sonnet-4-6", known)
	if base != "claude-sonnet-4-6" || eff != "" {
		t.Fatalf("unexpected exact split: base=%q eff=%q", base, eff)
	}

	// Tie-break prefers deeper rung.
	if got := PickSupportedEffort("medium", []string{"low", "high"}); got != "high" {
		t.Fatalf("expected tie-break high, got %q", got)
	}
	if got := AnthropicThinkingToEffort(map[string]any{"type": "enabled", "budget_tokens": 1024}); got != "minimal" {
		t.Fatalf("expected minimal, got %q", got)
	}
	if got := AnthropicThinkingToEffort(map[string]any{"type": "enabled", "budget_tokens": 16000}); got != "high" {
		t.Fatalf("expected high, got %q", got)
	}
	if got := AnthropicThinkingToEffort(map[string]any{"type": "disabled"}); got != "off" {
		t.Fatalf("expected off, got %q", got)
	}

	info := &ModelInfo{ID: "claude-sonnet-4-6", SupportsReasoning: true, SupportedEfforts: []string{"low", "medium", "high"}}
	resolved, drop := ResolveChatThinking(info, "xhigh", map[string]any{})
	if resolved != "high" || !drop {
		t.Fatalf("expected high + drop=true, got %q %v", resolved, drop)
	}
}

func TestSanitizeCodingAgentAndSchemaNormalization(t *testing.T) {
	raw := map[string]any{
		"model": "claude-sonnet-4-6",
		"messages": []any{
			map[string]any{
				"role":    "system",
				"content": "x-anthropic-billing-header: abc=1\nYou are Claude Code, Anthropic's official CLI for Claude.\nFollow the repo rules.",
			},
			map[string]any{
				"role":    "user",
				"content": strings.Repeat("A", 1200),
			},
		},
		"tools": []any{
			map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        "mcp.search/run",
					"description": strings.Repeat("d", 70*1024),
					"parameters": map[string]any{
						"type": "object",
						"properties": map[string]any{
							"q": map[string]any{"type": []any{"string", "invalid_type"}},
						},
						"required":             []any{"q", "nonexistent"},
						"additionalProperties": false,
					},
				},
			},
		},
	}

	res := SanitizeChatBody(raw, SanitizeOptions{
		SanitizeAgent: true,
		PromptCache:   true,
	})
	body := res.Body

	msgs := body["messages"].([]any)
	sys := msgs[0].(map[string]any)["content"].(string)
	if strings.Contains(strings.ToLower(sys), "claude code") {
		t.Fatalf("expected agent identity stripped from system prompt, got %q", sys)
	}
	if strings.Contains(strings.ToLower(sys), "x-anthropic-billing-header") {
		t.Fatalf("expected billing header stripped from system prompt, got %q", sys)
	}

	tools := body["tools"].([]any)
	fn := tools[0].(map[string]any)["function"].(map[string]any)
	if !validToolNameRe.MatchString(fn["name"].(string)) {
		t.Fatalf("expected sanitized tool name, got %q", fn["name"])
	}
	if desc, ok := fn["description"].(string); ok && len(desc) >= 70*1024 {
		t.Fatalf("expected oversized tool description compacted, len=%d", len(desc))
	}
	params := fn["parameters"].(map[string]any)
	reqList := params["required"].([]any)
	if len(reqList) != 1 || reqList[0] != "q" {
		t.Fatalf("expected dangling required key dropped, got %#v", reqList)
	}
	qProp := params["properties"].(map[string]any)["q"].(map[string]any)
	if qProp["type"] != "string" {
		t.Fatalf("expected nullable type array simplified to string, got %#v", qProp["type"])
	}

	// Auto cache_control should be injected on long user message.
	userContent, ok := msgs[1].(map[string]any)["content"].([]any)
	if !ok || len(userContent) == 0 {
		t.Fatalf("expected user message converted to cached content block, got %#v", msgs[1].(map[string]any)["content"])
	}
	lastBlock := userContent[len(userContent)-1].(map[string]any)
	cc, ok := lastBlock["cache_control"].(map[string]any)
	if !ok || cc["type"] != "ephemeral" {
		t.Fatalf("expected ephemeral cache_control, got %#v", lastBlock["cache_control"])
	}
}

func TestParseImportPayloadAndEncryptedRejection(t *testing.T) {
	// 1. ck_ API key
	accts, err := ParseImportPayload("ck_live_1234567890abcdef", RegionIntl)
	if err != nil || len(accts) != 1 || accts[0].AuthKind != AuthKindAPIKey {
		t.Fatalf("expected 1 API key account, got %v err=%v", accts, err)
	}

	// 2. .info / CodeBuddy CLI JSON format
	cnJWT := makeTestJWT(map[string]any{"iss": "https://www.codebuddy.cn", "uid": "u_99", "email": "dev@example.com"})
	infoJSON := `{"auth":{"accessToken":"` + cnJWT + `","refreshToken":"rt_abc","expiresAt":1999999999,"domain":"www.codebuddy.cn"},"account":{"uid":"u_99","email":"dev@example.com","nickname":"DevCN"}}`
	accts, err = ParseImportPayload(infoJSON, RegionIntl)
	if err != nil || len(accts) != 1 {
		t.Fatalf("expected 1 parsed .info account, got %v err=%v", accts, err)
	}
	if accts[0].Region != RegionCN || accts[0].RefreshToken != "rt_abc" || accts[0].Name != "DevCN" {
		t.Fatalf("unexpected parsed .info account: %+v", accts[0])
	}

	// 3. Encrypted envelope rejection
	enc := `{"encrypted":"deadbeef","iv":"123456"}`
	if _, err := ParseImportPayload(enc, RegionIntl); err == nil {
		t.Fatalf("expected error for encrypted credential envelope")
	}
}

func TestOAuthFlowAndRefreshSingleflight(t *testing.T) {
	var pollCalls int32
	var refreshCalls int32

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case r.URL.Path == oauthAuthStatePath:
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"state":   "st_123",
						"authUrl": "https://www.codebuddy.ai/login?state=st_123",
					},
				}), nil
			case r.URL.Path == oauthAuthTokenPath:
				n := atomic.AddInt32(&pollCalls, 1)
				if n == 1 {
					return jsonResponse(http.StatusOK, map[string]any{"code": oauthPendingCode, "msg": "waiting"}), nil
				}
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"accessToken":  makeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai"}),
						"refreshToken": "rt_new",
						"expiresIn":    3600,
						"domain":       "www.codebuddy.ai",
					},
				}), nil
			case r.URL.Path == oauthLoginAccount:
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"uid":      "u_100",
						"nickname": "IntlDev",
						"email":    "intl@example.com",
					},
				}), nil
			case r.URL.Path == oauthTokenRefresh:
				atomic.AddInt32(&refreshCalls, 1)
				time.Sleep(30 * time.Millisecond)
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"accessToken":  "tok_refreshed",
						"refreshToken": "rt_refreshed",
						"expiresIn":    7200,
					},
				}), nil
			default:
				return jsonResponse(http.StatusNotFound, map[string]any{"error": r.URL.Path}), nil
			}
		}),
	}

	mgr := NewOAuthManager(client)
	sess, err := mgr.StartLogin(context.Background(), RegionIntl)
	if err != nil || sess.State != "st_123" || sess.Status != "pending" {
		t.Fatalf("unexpected oauth start: %+v err=%v", sess, err)
	}

	// First poll -> still pending
	s1, acct1, err := mgr.PollLogin(context.Background(), sess.State)
	if err != nil || s1.Status != "pending" || acct1 != nil {
		t.Fatalf("expected pending on first poll, got %+v acct=%v err=%v", s1, acct1, err)
	}
	// Second poll -> completed with profile
	s2, acct2, err := mgr.PollLogin(context.Background(), sess.State)
	if err != nil || s2.Status != "completed" || acct2 == nil {
		t.Fatalf("expected completed on second poll, got %+v acct=%v err=%v", s2, acct2, err)
	}
	if acct2.Name != "IntlDev" || acct2.Email != "intl@example.com" {
		t.Fatalf("unexpected account profile: %+v", acct2)
	}

	// Concurrent refresh must collapse into 1 upstream call via singleflight.
	acct2.ID = "cb_sf_1"
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			refreshed, err := mgr.RefreshAccount(context.Background(), *acct2)
			if err != nil || refreshed.AccessToken != "tok_refreshed" {
				t.Errorf("unexpected refresh result: %+v err=%v", refreshed, err)
			}
		}()
	}
	wg.Wait()
	if got := atomic.LoadInt32(&refreshCalls); got != 1 {
		t.Fatalf("expected singleflight refresh count=1, got %d", got)
	}
}

func TestCheckinClassification(t *testing.T) {
	if got := classifyCheckin(true, 1001, true, "already checked in today"); got != "already" {
		t.Fatalf("expected already, got %q", got)
	}
	if got := classifyCheckin(true, 1001, true, "\u5df2\u7b7e\u5230"); got != "already" {
		t.Fatalf("expected already for unicode response, got %q", got)
	}
	if got := classifyCheckin(true, 1002, true, "activity not open yet"); got != "inactive" {
		t.Fatalf("expected inactive, got %q", got)
	}
	if got := classifyCheckin(true, 1002, true, "\u6d3b\u52a8\u5df2\u7ed3\u675f"); got != "inactive" {
		t.Fatalf("expected inactive for unicode response, got %q", got)
	}
}

func TestChatProxyServerToolsAndProtocols(t *testing.T) {
	var upstreamCalls int32
	var lastAuthHeader string
	var lastConvHeader string

	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/v3/config" {
				return jsonResponse(http.StatusOK, map[string]any{
					"models": []any{
						map[string]any{
							"id":   "claude-sonnet-4-6",
							"name": "Claude Sonnet 4.6",
							"reasoning": map[string]any{
								"effort":           "medium",
								"supportedEfforts": []string{"low", "medium", "high"},
							},
						},
					},
				}), nil
			}
			if r.URL.Path == "/v2/chat/completions" {
				lastAuthHeader = r.Header.Get("Authorization")
				lastConvHeader = r.Header.Get("X-Conversation-ID")
				var reqBody map[string]any
				_ = json.NewDecoder(r.Body).Decode(&reqBody)
				if stream, _ := reqBody["stream"].(bool); !stream {
					t.Errorf("expected upstream stream=true always, got %v", reqBody["stream"])
				}

				call := atomic.AddInt32(&upstreamCalls, 1)
				// Call 1: return a server-side WebSearch tool call
				if call == 1 && hasInjectedSearchTool(reqBody) {
					return sseResponse(
						`{"id":"cmpl_1","object":"chat.completion.chunk","created":1,"model":"claude-sonnet-4-6","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_ws_1","type":"function","function":{"name":"WebSearch","arguments":"{\"query\":\"unified2api docs\"}"}}]},"finish_reason":null}]}`,
						`{"id":"cmpl_1","object":"chat.completion.chunk","created":1,"model":"claude-sonnet-4-6","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
					), nil
				}
				return sseResponse(
					`{"id":"cmpl_2","object":"chat.completion.chunk","created":2,"model":"claude-sonnet-4-6","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"thinking step","content":"Unified2API integrates CodeBuddy."},"finish_reason":null}]}`,
					`{"id":"cmpl_2","object":"chat.completion.chunk","created":2,"model":"claude-sonnet-4-6","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":20,"completion_tokens":12,"total_tokens":32}}`,
				), nil
			}
			return jsonResponse(http.StatusNotFound, map[string]any{"error": r.URL.Path}), nil
		}),
	}

	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{
			ID:       "cb_test_1",
			Name:     "TestKey",
			Enabled:  true,
			Region:   RegionIntl,
			AuthKind: AuthKindAPIKey,
			APIKey:   "ck_test_secret_123456",
		},
	}

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    mockHTTP,
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	var searchRan int32
	rt.SetWebTools(WebToolsCallbacks{
		SearchEnabled: func() bool { return true },
		Search: func(ctx context.Context, req search.Request) ([]search.Result, error) {
			atomic.AddInt32(&searchRan, 1)
			return []search.Result{
				{Title: "Unified2API Docs", URL: "https://example.com/docs", Snippet: "Multi-provider gateway."},
			}, nil
		},
		Fetch: func(ctx context.Context, rawURL string) (webtools.FetchedPage, error) {
			return webtools.FetchedPage{URL: rawURL, Title: "Docs", Text: "Content"}, nil
		},
	})

	// 1. Anthropic /v1/messages with server-side web_search_20250305 tool
	anthBody := `{
		"model": "claude-sonnet-4-6",
		"max_tokens": 256,
		"stream": false,
		"messages": [{"role": "user", "content": "Search unified2api docs"}],
		"tools": [{"type": "web_search_20250305", "name": "web_search", "max_uses": 2}]
	}`
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(anthBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Session-Id", "sess-abc")
	rec := httptest.NewRecorder()
	rt.HandleAnthropicMessages(rec, req, AccountScope{})

	if rec.Code != http.StatusOK {
		t.Fatalf("anthropic status=%d body=%s", rec.Code, rec.Body.String())
	}
	if atomic.LoadInt32(&searchRan) != 1 {
		t.Fatalf("expected server web_search callback executed once, got %d", searchRan)
	}
	if !strings.Contains(rec.Body.String(), "server_tool_use") || !strings.Contains(rec.Body.String(), "Unified2API integrates CodeBuddy.") {
		t.Fatalf("unexpected anthropic response body: %s", rec.Body.String())
	}
	if lastAuthHeader != "Bearer ck_test_secret_123456" {
		t.Fatalf("expected Bearer ck_ auth header, got %q", lastAuthHeader)
	}
	if lastConvHeader == "" {
		t.Fatalf("expected X-Conversation-ID header set")
	}

	// 2. OpenAI /v1/chat/completions non-stream
	chatBody := `{"model":"claude-sonnet-4-6-high","stream":false,"messages":[{"role":"user","content":"Hello"}]}`
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(chatBody))
	req2.Header.Set("Content-Type", "application/json")
	rec2 := httptest.NewRecorder()
	rt.HandleChatCompletions(rec2, req2, AccountScope{})
	if rec2.Code != http.StatusOK {
		t.Fatalf("chat completions status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	if !strings.Contains(rec2.Body.String(), "Unified2API integrates CodeBuddy.") {
		t.Fatalf("unexpected chat completions body: %s", rec2.Body.String())
	}

	// 3. OpenAI /v1/responses non-stream
	respBody := `{"model":"claude-sonnet-4-6","stream":false,"input":"Ping"}`
	req3 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(respBody))
	req3.Header.Set("Content-Type", "application/json")
	rec3 := httptest.NewRecorder()
	rt.HandleResponses(rec3, req3, AccountScope{})
	if rec3.Code != http.StatusOK {
		t.Fatalf("responses status=%d body=%s", rec3.Code, rec3.Body.String())
	}
	if !strings.Contains(rec3.Body.String(), `"object":"response"`) {
		t.Fatalf("unexpected responses body: %s", rec3.Body.String())
	}
}

func hasInjectedSearchTool(body map[string]any) bool {
	tools, _ := body["tools"].([]any)
	for _, raw := range tools {
		tmap, _ := raw.(map[string]any)
		fn, _ := tmap["function"].(map[string]any)
		if fn["name"] == InjectedSearchToolName {
			return true
		}
	}
	return false
}

func TestFailClosedModelsProxySecretsAndMaskSecret(t *testing.T) {
	if got := MaskSecret(""); got != "" {
		t.Fatalf("expected empty mask for empty string, got %q", got)
	}
	if got := MaskSecret("ab"); got != "***" {
		t.Fatalf("expected *** for short secret, got %q", got)
	}

	cfg := DefaultPersistedConfig()
	cfg.ProxyURL = "http://cbuser:cbproxypass99@127.0.0.1:8080"
	cfg.Accounts = []Account{
		{
			ID:       "cb_intl_1",
			Name:     "IntlOnly",
			Enabled:  true,
			Region:   RegionIntl,
			AuthKind: AuthKindAPIKey,
			APIKey:   "ck_intl_secret_123456",
		},
	}

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// Unrestricted scope returns models.
	if all := rt.Models(AccountScope{}); len(all) == 0 {
		t.Fatalf("expected unrestricted models > 0")
	}
	// Restrictive scope with zero matching accounts must fail closed.
	if got := rt.Models(AccountScope{Mode: "accounts", Accounts: []string{"nonexistent"}}); len(got) != 0 {
		t.Fatalf("expected 0 models for unmatched accounts scope, got %d", len(got))
	}
	if got := rt.Models(AccountScope{Mode: "plans", Plans: []string{"cn"}}); len(got) != 0 {
		t.Fatalf("expected 0 models for unmatched cn region scope, got %d", len(got))
	}

	secrets := rt.Secrets()
	foundProxyPass := false
	for _, s := range secrets {
		if s == "cbproxypass99" {
			foundProxyPass = true
		}
	}
	if !foundProxyPass {
		t.Fatalf("expected proxy password in Secrets(), got %v", secrets)
	}
}

func TestAdminProxyPoolHardeningAndBatchActions(t *testing.T) {
	proxyEcho := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer proxyEcho.Close()

	var authFailCount int32
	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/v3/config" {
				if strings.Contains(r.Header.Get("Authorization"), "ck_bad_invalid") {
					atomic.AddInt32(&authFailCount, 1)
					return jsonResponse(http.StatusUnauthorized, map[string]any{"error": "invalid key"}), nil
				}
				return jsonResponse(http.StatusOK, map[string]any{
					"models": []any{map[string]any{"id": "claude-sonnet-4-6", "name": "Claude Sonnet 4.6"}},
				}), nil
			}
			return jsonResponse(http.StatusOK, map[string]any{}), nil
		}),
	}

	cfg := DefaultPersistedConfig()
	cfg.ProxyURL = "http://globalu:globalpass@127.0.0.1:9090"
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    mockHTTP,
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	var refreshCalls int32
	admin := rt.AdminHandler(AdminCallbacks{
		VerifyPassword: func(pw string) bool { return pw == "admin-ok" },
		RefreshSecrets: func() { atomic.AddInt32(&refreshCalls, 1) },
	})

	// 1. Add account with per-account authenticated proxy & verify masked view.
	addRec := httptest.NewRecorder()
	admin.ServeHTTP(addRec, httptest.NewRequest(http.MethodPost, "/accounts", strings.NewReader(`{
		"name":"GoodKey","region":"intl","api_key":"ck_good_1234567890","proxy":"http://alice:pw123@127.0.0.1:8888"
	}`)))
	if addRec.Code != http.StatusCreated {
		t.Fatalf("add good account status=%d body=%s", addRec.Code, addRec.Body.String())
	}
	var addedView AccountView
	if err := json.Unmarshal(addRec.Body.Bytes(), &addedView); err != nil {
		t.Fatal(err)
	}
	if addedView.Proxy != "http://***@127.0.0.1:8888" {
		t.Fatalf("expected masked proxy http://***@127.0.0.1:8888, got %q", addedView.Proxy)
	}

	// Simulate dirty error state before masked PATCH re-enable.
	rt.Pool().RecordFailure(addedView.ID, http.StatusUnauthorized, "401 expired", 0)

	// 2. PATCH sending masked placeholder MUST preserve stored credentials & reset errors when enabled=true.
	patchRec := httptest.NewRecorder()
	admin.ServeHTTP(patchRec, httptest.NewRequest(http.MethodPatch, "/accounts/"+addedView.ID, strings.NewReader(`{
		"enabled":true,"proxy":"http://***@127.0.0.1:8888"
	}`)))
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch account status=%d body=%s", patchRec.Code, patchRec.Body.String())
	}
	acctAfter, _ := rt.Pool().Get(addedView.ID)
	if acctAfter.Proxy != "http://alice:pw123@127.0.0.1:8888" {
		t.Fatalf("masked proxy overwrote credentials: %q", acctAfter.Proxy)
	}
	if acctAfter.FailCount != 0 || acctAfter.LastError != "" {
		t.Fatalf("expected fail_count=0 and empty last_error after enable, got fail=%d err=%q", acctAfter.FailCount, acctAfter.LastError)
	}

	// 3. BindAccountsProxyBatch updates proxy URL cleanly and exposes counts.
	if err := rt.BindAccountsProxyBatch(map[string]string{
		addedView.ID: "socks5h://poolu:poolp@127.0.0.1:1080",
	}); err != nil {
		t.Fatalf("BindAccountsProxyBatch: %v", err)
	}
	counts := rt.AccountProxyCountsByURL()
	if counts["socks5h://poolu:poolp@127.0.0.1:1080"] != 1 {
		t.Fatalf("expected count=1 for bound proxy, got %+v", counts)
	}

	// 4. Add a second broken key and test batch endpoints.
	badRec := httptest.NewRecorder()
	admin.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/accounts", strings.NewReader(`{
		"name":"BadKey","region":"intl","api_key":"ck_bad_invalid_123456"
	}`)))
	if badRec.Code != http.StatusCreated {
		t.Fatalf("add bad account status=%d body=%s", badRec.Code, badRec.Body.String())
	}

	testAllRec := httptest.NewRecorder()
	admin.ServeHTTP(testAllRec, httptest.NewRequest(http.MethodPost, "/accounts/test-all", strings.NewReader(`{}`)))
	if testAllRec.Code != http.StatusOK {
		t.Fatalf("test-all status=%d body=%s", testAllRec.Code, testAllRec.Body.String())
	}
	var testAllBody struct {
		Total   int `json:"total"`
		Healthy int `json:"healthy"`
		Failed  int `json:"failed"`
	}
	_ = json.Unmarshal(testAllRec.Body.Bytes(), &testAllBody)
	if testAllBody.Total != 2 || testAllBody.Healthy != 1 || testAllBody.Failed != 1 {
		t.Fatalf("unexpected test-all summary: %+v", testAllBody)
	}

	// Export requires valid password.
	expBad := httptest.NewRecorder()
	admin.ServeHTTP(expBad, httptest.NewRequest(http.MethodPost, "/accounts/export", strings.NewReader(`{"password":"wrong"}`)))
	if expBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong export password, got %d", expBad.Code)
	}
	expOk := httptest.NewRecorder()
	admin.ServeHTTP(expOk, httptest.NewRequest(http.MethodPost, "/accounts/export", strings.NewReader(`{"password":"admin-ok"}`)))
	if expOk.Code != http.StatusOK || !strings.Contains(expOk.Body.String(), "ck_good_1234567890") {
		t.Fatalf("expected unmasked export, got status=%d body=%s", expOk.Code, expOk.Body.String())
	}

	// Delete-invalid cleans up disabled/failing entries.
	delInvRec := httptest.NewRecorder()
	admin.ServeHTTP(delInvRec, httptest.NewRequest(http.MethodPost, "/accounts/delete-invalid", strings.NewReader(`{}`)))
	if delInvRec.Code != http.StatusOK {
		t.Fatalf("delete-invalid status=%d body=%s", delInvRec.Code, delInvRec.Body.String())
	}
	var delInvBody struct {
		Removed int `json:"removed"`
	}
	_ = json.Unmarshal(delInvRec.Body.Bytes(), &delInvBody)
	if delInvBody.Removed != 1 {
		t.Fatalf("expected 1 invalid account removed, got %+v", delInvBody)
	}

	// GET /settings hides password and PUT /settings ignores masked proxy_url.
	setGet := httptest.NewRecorder()
	admin.ServeHTTP(setGet, httptest.NewRequest(http.MethodGet, "/settings", nil))
	if strings.Contains(setGet.Body.String(), "globalpass") || !strings.Contains(setGet.Body.String(), "http://***@127.0.0.1:9090") {
		t.Fatalf("expected masked proxy_url in GET /settings, got %s", setGet.Body.String())
	}
	setPut := httptest.NewRecorder()
	admin.ServeHTTP(setPut, httptest.NewRequest(http.MethodPut, "/settings", strings.NewReader(`{"proxy_url":"http://***@127.0.0.1:9090"}`)))
	if setPut.Code != http.StatusOK || rt.ConfigSnapshot().ProxyURL != "http://globalu:globalpass@127.0.0.1:9090" {
		t.Fatalf("masked proxy_url overwrite detected: %q", rt.ConfigSnapshot().ProxyURL)
	}

	// POST /proxy/test endpoint exists.
	pxTest := httptest.NewRecorder()
	admin.ServeHTTP(pxTest, httptest.NewRequest(http.MethodPost, "/proxy/test", strings.NewReader(`{"proxy_url":"`+proxyEcho.URL+`"}`)))
	if pxTest.Code != http.StatusOK {
		t.Fatalf("expected /proxy/test 200, got %d body=%s", pxTest.Code, pxTest.Body.String())
	}
}

func TestClearedGlobalProxyIgnoresEnvProxy(t *testing.T) {
	var envProxyHits atomic.Int32
	envProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		envProxyHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	defer envProxy.Close()

	for _, name := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		t.Setenv(name, envProxy.URL)
	}
	for _, name := range []string{"NO_PROXY", "no_proxy"} {
		t.Setenv(name, "")
	}

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	cfg := DefaultPersistedConfig()
	cfg.ProxyURL = "http://127.0.0.1:8888"
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// Clear the global proxy URL via admin PUT /settings.
	admin := rt.AdminHandler(AdminCallbacks{})
	clearRec := httptest.NewRecorder()
	admin.ServeHTTP(clearRec, httptest.NewRequest(http.MethodPut, "/settings", strings.NewReader(`{"proxy_url":""}`)))
	if clearRec.Code != http.StatusOK {
		t.Fatalf("PUT /settings clear proxy status=%d body=%s", clearRec.Code, clearRec.Body.String())
	}

	if tr, ok := rt.baseClient().Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Fatalf("expected baseClient transport.Proxy == nil after clearing proxy, got %T (Proxy!=nil)", rt.baseClient().Transport)
	}
	if tr, ok := rt.streamClient().Transport.(*http.Transport); !ok || tr.Proxy != nil {
		t.Fatalf("expected streamClient transport.Proxy == nil after clearing proxy, got %T (Proxy!=nil)", rt.streamClient().Transport)
	}

	resp, err := rt.baseClient().Get(target.URL)
	if err != nil {
		t.Fatalf("direct request after clearing proxy failed: %v", err)
	}
	resp.Body.Close()

	if got := envProxyHits.Load(); got != 0 {
		t.Fatalf("cleared global proxy routed %d request(s) through HTTP_PROXY env", got)
	}
}

func TestCatalogFallsBackToEnterpriseModelsWhenV3ConfigEmpty(t *testing.T) {
	var enterpriseHits atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/v3/config":
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"msg":  "OK",
					"data": map[string]any{"models": []any{}},
				}), nil
			case "/console/enterprises/personal/models":
				enterpriseHits.Add(1)
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"msg":  "OK",
					"data": map[string]any{
						"agents": []map[string]any{
							{"name": "cli", "models": []string{"gpt-6.2-astra", "gemini-4-hydrogen"}},
						},
						"models": []map[string]any{
							{"id": "gpt-6.2-astra", "name": "GPT-6.2-Astra", "vendor": "e", "supportsToolCall": true},
							{"id": "gemini-4-hydrogen", "name": "Gemini-4-Hydrogen", "vendor": "e", "supportsImages": true},
						},
					},
				}), nil
			default:
				return jsonResponse(http.StatusNotFound, map[string]any{"code": 404}), nil
			}
		}),
	}
	store := NewCatalogStore(client)
	acct := Account{
		ID:          "cb_test",
		Region:      RegionIntl,
		Domain:      "www.codebuddy.ai",
		AuthKind:    AuthKindOAuth,
		AccessToken: makeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai", "sub": "u1"}),
	}
	models, err := store.FetchForAccount(context.Background(), acct)
	if err != nil {
		t.Fatalf("FetchForAccount failed: %v", err)
	}
	if enterpriseHits.Load() == 0 {
		t.Fatalf("expected fallback to /console/enterprises/personal/models when /v3/config returned 0 models")
	}
	if len(models) != 2 || models[0].ID != "gpt-6.2-astra" {
		t.Fatalf("unexpected discovered models: %+v", models)
	}
}

func TestCatalogFetchHeadersMergeAndMetadataNormalization(t *testing.T) {
	var seenCLIUA, seenWorkBuddyUA bool
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			ua := r.Header.Get("User-Agent")
			if strings.Contains(ua, "CodeBuddy/") && r.Header.Get("X-IDE-Type") == "CLI" {
				seenCLIUA = true
			}
			if strings.Contains(ua, "WorkBuddy/") && r.Header.Get("X-IDE-Type") == "WorkBuddy" {
				seenWorkBuddyUA = true
			}
			switch r.URL.Path {
			case "/v3/config":
				// Mirror live www.codebuddy.ai: reject Go default UA / missing UA with HTTP 400.
				if ua == "" || strings.HasPrefix(ua, "Go-http-client") {
					return jsonResponse(http.StatusBadRequest, map[string]any{}), nil
				}
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"msg":  "OK",
					"data": map[string]any{
						"agents": []map[string]any{
							{"name": "cli", "models": []string{"gpt-5.4", "gpt-6-astra"}},
						},
						"models": []map[string]any{
							{
								"id":               "gpt-5.4",
								"name":             "GPT-5.4",
								"vendor":           "e",
								"maxInputTokens":   272000,
								"maxOutputTokens":  72000,
								"supportsImages":   true,
								"supportsToolCall": true,
								"reasoning": map[string]any{
									"defaultEffort":    "high",
									"supportedEfforts": []string{"low", "medium", "high", "xhigh"},
								},
							},
							{
								"id":               "gpt-6-astra",
								"name":             "GPT-6-Astra",
								"vendor":           "e",
								"maxAllowedSize":   1000000,
								"maxOutputTokens":  128000,
								"supportsToolCall": true,
							},
							{
								"id":   "kling-video-v3",
								"name": "Kling-Video-V3",
								"tags": []string{"text-to-video", "image-to-video"},
							},
						},
					},
				}), nil
			case "/console/enterprises/personal/models":
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"msg":  "OK",
					"data": map[string]any{
						"agents": []map[string]any{
							{"name": "cli", "models": []string{"gpt-6.2-astra", "gemini-4-hydrogen", "hy4std", "gpt-6-astra"}},
						},
						"models": []map[string]any{
							{
								"id":                "gpt-6.2-astra",
								"name":              "GPT-6.2-Astra",
								"vendor":            "e",
								"iconId":            "openai",
								"maxInputTokens":    1000000,
								"maxOutputTokens":   128000,
								"supportsImages":    true,
								"supportsReasoning": true,
								"supportsToolCall":  true,
								"reasoning":         map[string]any{"effort": "high"},
							},
							{
								"id":                "gemini-4-hydrogen",
								"name":              "Gemini-4-Hydrogen",
								"vendor":            "e",
								"maxAllowedSize":    1000000,
								"maxOutputTokens":   65536,
								"supportsImages":    true,
								"supportsReasoning": true,
								"supportsToolCall":  true,
							},
							{
								"id":              "hy4std",
								"name":            "Hy4",
								"vendor":          "j",
								"contextWindow":   map[string]any{"defaultLength": 200000},
								"maxOutputTokens": 64000,
							},
							{
								"id":              "gpt-6-astra",
								"name":            "GPT-6-Astra",
								"vendor":          "e",
								"contextWindow":   map[string]any{"defaultLength": 400000},
								"maxOutputTokens": 128000,
							},
						},
					},
				}), nil
			default:
				return jsonResponse(http.StatusNotFound, map[string]any{"code": 404}), nil
			}
		}),
	}
	store := NewCatalogStore(client)
	oauthAcct := Account{
		ID:          "cb_oauth_1",
		Region:      RegionIntl,
		Domain:      "www.codebuddy.ai",
		AuthKind:    AuthKindOAuth,
		AccessToken: makeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai", "sub": "u1"}),
	}
	models, err := store.FetchForAccount(context.Background(), oauthAcct)
	if err != nil {
		t.Fatalf("FetchForAccount(oauth) failed: %v", err)
	}
	if !seenCLIUA {
		t.Fatalf("expected FetchForAccount to send CLI User-Agent and X-IDE-Type=CLI")
	}

	byID := map[string]ModelInfo{}
	for _, m := range models {
		byID[m.ID] = m
	}
	for _, want := range []string{"gpt-5.4", "gpt-6-astra", "gpt-6.2-astra", "gemini-4-hydrogen", "hy4std"} {
		if _, ok := byID[want]; !ok {
			t.Fatalf("expected merged catalog to contain %q; got keys=%v", want, byID)
		}
	}
	if _, leaked := byID["kling-video-v3"]; leaked {
		t.Fatalf("video-only model kling-video-v3 should be filtered out")
	}
	if got := byID["gpt-5.4"].ContextWindow; got != 272000 {
		t.Fatalf("gpt-5.4 ContextWindow=%d, want 272000 from maxInputTokens", got)
	}
	if got := byID["gpt-5.4"].DefaultEffort; got != "high" {
		t.Fatalf("gpt-5.4 DefaultEffort=%q, want high from reasoning.defaultEffort", got)
	}
	if got := byID["gpt-6.2-astra"].ContextWindow; got != 1000000 {
		t.Fatalf("gpt-6.2-astra ContextWindow=%d, want 1000000", got)
	}
	if got := byID["gpt-6.2-astra"].Vendor; got != "OpenAI" {
		t.Fatalf("gpt-6.2-astra Vendor=%q, want OpenAI (not obfuscated 'e')", got)
	}
	if got := byID["gemini-4-hydrogen"].Vendor; got != "Google" {
		t.Fatalf("gemini-4-hydrogen Vendor=%q, want Google", got)
	}
	if got := byID["hy4std"].Vendor; got != "Tencent" {
		t.Fatalf("hy4std Vendor=%q, want Tencent", got)
	}

	wbAcct := Account{
		ID:       "cb_wb_1",
		Region:   RegionIntl,
		Domain:   "www.workbuddy.ai",
		AuthKind: AuthKindAPIKey,
		APIKey:   "ck_workbuddy_test_key_123456",
	}
	if _, err := store.FetchForAccount(context.Background(), wbAcct); err != nil {
		t.Fatalf("FetchForAccount(workbuddy) failed: %v", err)
	}
	if !seenWorkBuddyUA {
		t.Fatalf("expected FetchForAccount to send WorkBuddy User-Agent and X-IDE-Type=WorkBuddy for ck_ account")
	}
}

func TestCatalogRefreshFailoverAndOAuthRefresh(t *testing.T) {
	freshToken := makeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai", "sub": "u2", "exp": time.Now().Add(2 * time.Hour).Unix()})
	expiredToken := makeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai", "sub": "u2", "exp": time.Now().Add(-10 * time.Minute).Unix()})

	var refreshHits atomic.Int32
	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case "/v2/plugin/auth/token/refresh":
				refreshHits.Add(1)
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"accessToken":  freshToken,
						"refreshToken": "rt_new_2",
						"expiresIn":    3600,
					},
				}), nil
			case "/v3/config", "/console/enterprises/personal/models":
				auth := r.Header.Get("Authorization")
				if auth != "Bearer "+freshToken {
					return jsonResponse(http.StatusUnauthorized, map[string]any{"code": 401}), nil
				}
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"agents": []map[string]any{{"name": "cli", "models": []string{"gpt-6.2-astra"}}},
						"models": []map[string]any{
							{"id": "gpt-6.2-astra", "name": "GPT-6.2-Astra", "vendor": "e", "maxInputTokens": 1000000},
						},
					},
				}), nil
			default:
				return jsonResponse(http.StatusNotFound, map[string]any{}), nil
			}
		}),
	}

	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{
			ID:       "cb_broken_1",
			Name:     "Broken First",
			Enabled:  true,
			Region:   RegionIntl,
			Domain:   "www.codebuddy.ai",
			AuthKind: AuthKindAPIKey,
			APIKey:   "ck_broken_111111",
		},
		{
			ID:           "cb_oauth_2",
			Name:         "Healthy OAuth Second",
			Enabled:      true,
			Region:       RegionIntl,
			Domain:       "www.codebuddy.ai",
			AuthKind:     AuthKindOAuth,
			AccessToken:  expiredToken,
			RefreshToken: "rt_old_2",
			ExpiresAt:    time.Now().Add(-5 * time.Minute).Unix(),
		},
	}

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    mockHTTP,
		IsEnabled:     func() bool { return false },
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// GET /models should auto-refresh even while provider toggle is disabled,
	// fail over from broken account #1 to OAuth account #2, refresh its expired token,
	// and return the live model catalog with dynamic_count > 0.
	admin := rt.AdminHandler(AdminCallbacks{})
	rec := httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/models", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /models status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Models       []ModelInfo `json:"models"`
		CatalogError string      `json:"catalog_error"`
		DynamicCount int         `json:"dynamic_count"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode GET /models: %v", err)
	}
	if refreshHits.Load() == 0 {
		t.Fatalf("expected expired OAuth account #2 to be refreshed during catalog discovery")
	}
	if payload.CatalogError != "" {
		t.Fatalf("expected empty catalog_error after failover, got %q", payload.CatalogError)
	}
	if payload.DynamicCount == 0 || len(payload.Models) != 1 || payload.Models[0].ID != "gpt-6.2-astra" {
		t.Fatalf("expected live catalog with gpt-6.2-astra, got dynamic=%d models=%+v", payload.DynamicCount, payload.Models)
	}
	updated, ok := rt.Pool().Get("cb_oauth_2")
	if !ok || updated.AccessToken != freshToken {
		t.Fatalf("expected refreshed token to be persisted in pool")
	}
}

func TestAccountProbePopulatesCatalog(t *testing.T) {
	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/v3/config" || r.URL.Path == "/console/enterprises/personal/models" {
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"agents": []map[string]any{{"name": "cli", "models": []string{"gemini-4-argon"}}},
						"models": []map[string]any{
							{"id": "gemini-4-argon", "name": "Gemini-4-Argon", "vendor": "e", "maxInputTokens": 1000000},
						},
					},
				}), nil
			}
			return jsonResponse(http.StatusNotFound, map[string]any{}), nil
		}),
	}
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{
		ID:          "cb_probe_1",
		Name:        "Probe Account",
		Enabled:     true,
		Region:      RegionIntl,
		Domain:      "www.codebuddy.ai",
		AuthKind:    AuthKindOAuth,
		AccessToken: makeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai", "sub": "u3"}),
	}}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    mockHTTP,
		IsEnabled:     func() bool { return false },
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	res, err := rt.TestAccount(context.Background(), "cb_probe_1")
	if err != nil || res["ok"] != true {
		t.Fatalf("TestAccount failed: res=%+v err=%v", res, err)
	}
	if rt.Catalog().DynamicCount() == 0 {
		t.Fatalf("expected TestAccount to populate live catalog directly")
	}
	if info, _ := rt.Catalog().Lookup("gemini-4-argon"); info == nil {
		t.Fatalf("expected gemini-4-argon in catalog after TestAccount")
	}
}

func TestEnsureCatalogLoadedDeduplicatesAndPopulates(t *testing.T) {
	var hits atomic.Int32
	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/v3/config" {
				hits.Add(1)
				time.Sleep(25 * time.Millisecond)
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"agents": []map[string]any{{"name": "cli", "models": []string{"gpt-6.2-astra"}}},
						"models": []map[string]any{
							{"id": "gpt-6.2-astra", "name": "GPT-6.2-Astra", "vendor": "e", "maxInputTokens": 1000000},
						},
					},
				}), nil
			}
			return jsonResponse(http.StatusNotFound, map[string]any{}), nil
		}),
	}
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{
		ID:          "cb_ensure_1",
		Name:        "Ensure Account",
		Enabled:     true,
		Region:      RegionIntl,
		Domain:      "www.codebuddy.ai",
		AuthKind:    AuthKindOAuth,
		AccessToken: makeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai", "sub": "u4"}),
	}}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    mockHTTP,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			rt.EnsureCatalogLoaded(context.Background())
		}()
	}
	wg.Wait()

	if got := hits.Load(); got != 1 {
		t.Fatalf("expected concurrent EnsureCatalogLoaded to fetch once, got %d", got)
	}
	models := rt.Models(AccountScope{})
	if len(models) != 1 || models[0].ID != "gpt-6.2-astra" {
		t.Fatalf("expected live gpt-6.2-astra model after EnsureCatalogLoaded, got %+v", models)
	}
}

func TestCatalogDetectsFreeFromZeroCreditsAndActivePromotions(t *testing.T) {
	now := time.Now().UTC()
	validFrom := now.Add(-24 * time.Hour).Format(time.RFC3339)
	validUntil := now.Add(24 * time.Hour).Format(time.RFC3339)
	expiredFrom := now.Add(-72 * time.Hour).Format(time.RFC3339)
	expiredUntil := now.Add(-24 * time.Hour).Format(time.RFC3339)

	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.Path == "/console/enterprises/personal/models" {
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"agents": []map[string]any{
							{"name": "cli", "models": []string{"deepseek-v4.1-flash", "hy4flash-free", "promo-only-model", "expired-promo-model", "gpt-6.2-astra"}},
						},
						"modelPromotions": []map[string]any{
							{
								"id":       "promo-active",
								"enabled":  true,
								"discount": map[string]any{"discountedCredits": "0x", "factor": 0},
								"modelIds": []string{"promo-only-model", "deepseek-v4.1-flash"},
								"schedule": map[string]any{"validFrom": validFrom, "validUntil": validUntil},
							},
							{
								"id":       "promo-expired",
								"enabled":  true,
								"discount": map[string]any{"discountedCredits": "0x", "factor": 0},
								"modelIds": []string{"expired-promo-model"},
								"schedule": map[string]any{"validFrom": expiredFrom, "validUntil": expiredUntil},
							},
						},
						"models": []map[string]any{
							{"id": "deepseek-v4.1-flash", "name": "Deepseek-V4.1-Flash", "vendor": "f", "credits": "x0.00"},
							{"id": "hy4flash-free", "name": "Hy4 flash", "vendor": "j", "credits": "x0.00"},
							{"id": "promo-only-model", "name": "Promo Model", "vendor": "f", "credits": "x0.20"},
							{"id": "expired-promo-model", "name": "Expired Promo", "vendor": "f", "credits": "x0.20"},
							{"id": "gpt-6.2-astra", "name": "GPT-6.2-Astra", "vendor": "e", "credits": "x4.34"},
						},
					},
				}), nil
			}
			return jsonResponse(http.StatusNotFound, map[string]any{}), nil
		}),
	}
	store := NewCatalogStore(client)
	acct := Account{
		ID:          "cb_free_1",
		Region:      RegionIntl,
		Domain:      "www.codebuddy.ai",
		AuthKind:    AuthKindOAuth,
		AccessToken: makeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai", "sub": "u5"}),
	}
	models, err := store.FetchForAccount(context.Background(), acct)
	if err != nil {
		t.Fatalf("FetchForAccount failed: %v", err)
	}
	byID := map[string]ModelInfo{}
	for _, m := range models {
		byID[m.ID] = m
	}
	for _, freeID := range []string{"deepseek-v4.1-flash", "hy4flash-free", "promo-only-model"} {
		if !byID[freeID].IsFree {
			t.Fatalf("expected %s to be marked IsFree=true, got %+v", freeID, byID[freeID])
		}
	}
	for _, paidID := range []string{"expired-promo-model", "gpt-6.2-astra"} {
		if byID[paidID].IsFree {
			t.Fatalf("expected %s to be IsFree=false, got %+v", paidID, byID[paidID])
		}
	}
}

func TestDecodeCatalogModelsDropsImpossibleMaxOutputTokens(t *testing.T) {
	raw := `{
		"code": 0,
		"data": {
			"models": [
				{
					"id": "deepseek-v4.1-flash",
					"name": "Deepseek-V4.1-Flash",
					"vendor": "f",
					"contextWindow": {"defaultLength": 300000},
					"maxOutputTokens": 393216
				},
				{
					"id": "equal-limit",
					"name": "Equal Limit",
					"vendor": "f",
					"contextWindow": {"defaultLength": 256000},
					"maxOutputTokens": 256000
				},
				{
					"id": "deepseek-v4.1-flash-sg",
					"name": "Deepseek-V4.1-Flash",
					"vendor": "f",
					"contextWindow": {"defaultLength": 300000},
					"maxOutputTokens": 128000
				}
			]
		}
	}`
	models, err := decodeCatalogModels(strings.NewReader(raw), RegionIntl)
	if err != nil {
		t.Fatalf("decodeCatalogModels failed: %v", err)
	}
	byID := make(map[string]ModelInfo, len(models))
	for _, m := range models {
		byID[m.ID] = m
	}
	if got := byID["deepseek-v4.1-flash"].MaxOutputTokens; got != 0 {
		t.Fatalf("deepseek-v4.1-flash MaxOutputTokens = %d, want 0 when >= ContextWindow (300000)", got)
	}
	if got := byID["equal-limit"].MaxOutputTokens; got != 0 {
		t.Fatalf("equal-limit MaxOutputTokens = %d, want 0 when == ContextWindow (256000)", got)
	}
	if got := byID["deepseek-v4.1-flash-sg"].MaxOutputTokens; got != 128000 {
		t.Fatalf("deepseek-v4.1-flash-sg MaxOutputTokens = %d, want 128000", got)
	}

	merged := mergeModelInfo(
		ModelInfo{ID: "deepseek-v4.1-flash", ContextWindow: 300000, MaxOutputTokens: 64000},
		ModelInfo{ID: "deepseek-v4.1-flash", ContextWindow: 300000, MaxOutputTokens: 393216},
	)
	if merged.MaxOutputTokens != 64000 {
		t.Fatalf("mergeModelInfo MaxOutputTokens = %d, want 64000 (ignoring impossible 393216 >= 300000)", merged.MaxOutputTokens)
	}

	mergedZeroCtxBase := mergeModelInfo(
		ModelInfo{ID: "deepseek-v4.1-flash", ContextWindow: 0, MaxOutputTokens: 393216},
		ModelInfo{ID: "deepseek-v4.1-flash", ContextWindow: 300000, MaxOutputTokens: 64000},
	)
	if mergedZeroCtxBase.MaxOutputTokens != 64000 {
		t.Fatalf("mergeModelInfo(zero-ctx base) MaxOutputTokens = %d, want 64000", mergedZeroCtxBase.MaxOutputTokens)
	}
}

func TestOAuthPollPending12151AndTransientErrorsPreservePending(t *testing.T) {
	var tokenPollCalls int32
	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case oauthAuthStatePath:
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"state":   "st_retry_1",
						"authUrl": "https://www.codebuddy.ai/login?platform=CLI&state=st_retry_1",
					},
				}), nil
			case oauthAuthTokenPath:
				switch atomic.AddInt32(&tokenPollCalls, 1) {
				case 1:
					// Code 12151 (account selection pending) with non-object data must remain pending.
					return jsonResponse(http.StatusOK, map[string]any{
						"code": 12151,
						"msg":  "not choose login account",
						"data": "",
					}), nil
				case 2:
					// Transient upstream 502 must not poison session status to terminal error.
					return jsonResponse(http.StatusBadGateway, map[string]any{
						"code": 502,
						"msg":  "temporary gateway error",
						"data": "",
					}), nil
				case 3:
					// Transient transport error must also keep session pending without leaking state token.
					return nil, &url.Error{Op: "Get", URL: r.URL.String(), Err: context.DeadlineExceeded}
				default:
					return jsonResponse(http.StatusOK, map[string]any{
						"code": 0,
						"data": map[string]any{
							"accessToken":  makeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai", "uid": "u_retry", "email": "retry@example.com"}),
							"refreshToken": "rt_retry",
							"expiresIn":    3600,
							"domain":       "www.codebuddy.ai",
						},
					}), nil
				}
			default:
				return jsonResponse(http.StatusNotFound, map[string]any{"error": r.URL.Path}), nil
			}
		}),
	}

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: DefaultPersistedConfig(),
		HTTPClient:    mockHTTP,
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	sess, err := rt.oauth.StartLogin(context.Background(), RegionIntl)
	if err != nil {
		t.Fatalf("StartLogin failed: %v", err)
	}

	pollHTTP := func() map[string]any {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/providers/codebuddy/oauth/poll?state="+sess.State, nil)
		rt.handleAdminOAuthPoll(AdminCallbacks{})(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("expected HTTP 200, got %d body=%s", rec.Code, rec.Body.String())
		}
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("unmarshal poll response: %v", err)
		}
		return out
	}

	// 1. Code 12151 -> still pending without error.
	r1 := pollHTTP()
	if r1["status"] != "pending" || r1["auth_state"] != sess.State {
		t.Fatalf("poll #1 (code 12151): got %+v, want status=pending auth_state=%s", r1, sess.State)
	}

	// 2. HTTP 502 -> still pending with transient error notice.
	r2 := pollHTTP()
	if r2["status"] != "pending" || r2["auth_state"] != sess.State {
		t.Fatalf("poll #2 (HTTP 502): got %+v, want status=pending auth_state=%s", r2, sess.State)
	}

	// 3. Network timeout -> still pending with transient error notice and no leaked state query param.
	r3 := pollHTTP()
	if r3["status"] != "pending" || r3["auth_state"] != sess.State {
		t.Fatalf("poll #3 (timeout): got %+v, want status=pending auth_state=%s", r3, sess.State)
	}
	if errMsg := stringVal(r3["error"]); strings.Contains(errMsg, "state=") || strings.Contains(errMsg, sess.State) {
		t.Fatalf("poll #3 leaked auth state in transient error message: %q", errMsg)
	}

	// 4. Subsequent poll succeeds and persists account cleanly.
	r4 := pollHTTP()
	if r4["status"] != "completed" || r4["account_name"] != "retry@example.com" {
		t.Fatalf("poll #4 (success): got %+v, want status=completed account_name=retry@example.com", r4)
	}
	if rt.pool.Len() != 1 {
		t.Fatalf("expected 1 persisted account in pool, got %d", rt.pool.Len())
	}
}

func TestOAuthPollConcurrentSingleflightAndAuthHeaders(t *testing.T) {
	var tokenPollCalls int32
	var profileAuthHeader atomic.Value
	var profileNoAuthHeader atomic.Value
	profileEntered := make(chan struct{}, 1)
	profileRelease := make(chan struct{})

	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case oauthAuthStatePath:
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"state":   "st_sf_1",
						"authUrl": "https://www.codebuddy.ai/login?platform=CLI&state=st_sf_1",
					},
				}), nil
			case oauthAuthTokenPath:
				if atomic.AddInt32(&tokenPollCalls, 1) > 1 {
					// Simulate one-time state consumption on upstream.
					return jsonResponse(http.StatusOK, map[string]any{
						"code": 11218,
						"msg":  "state already consumed",
					}), nil
				}
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"accessToken":  makeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai"}),
						"refreshToken": "rt_sf",
						"expiresIn":    3600,
						"domain":       "www.codebuddy.ai",
					},
				}), nil
			case oauthLoginAccount:
				profileAuthHeader.Store(r.Header.Get("Authorization"))
				profileNoAuthHeader.Store(r.Header.Get("X-No-Authorization"))
				select {
				case profileEntered <- struct{}{}:
				default:
				}
				<-profileRelease
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"uid":      "u_sf",
						"nickname": "IncognitoUser",
						"email":    "incognito@example.com",
					},
				}), nil
			default:
				return jsonResponse(http.StatusNotFound, map[string]any{"error": r.URL.Path}), nil
			}
		}),
	}

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: DefaultPersistedConfig(),
		HTTPClient:    mockHTTP,
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	sess, err := rt.oauth.StartLogin(context.Background(), RegionIntl)
	if err != nil {
		t.Fatalf("StartLogin failed: %v", err)
	}

	results := make([]map[string]any, 2)
	statuses := make([]int, 2)
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "/api/providers/codebuddy/oauth/poll?state="+sess.State, nil)
			rt.handleAdminOAuthPoll(AdminCallbacks{})(rec, req)
			statuses[idx] = rec.Code
			var out map[string]any
			if uerr := json.Unmarshal(rec.Body.Bytes(), &out); uerr != nil {
				t.Errorf("poll[%d] unmarshal failed: %v body=%s", idx, uerr, rec.Body.String())
			}
			results[idx] = out
		}(i)
	}
	<-profileEntered
	close(profileRelease)
	wg.Wait()

	for i, code := range statuses {
		if code != http.StatusOK {
			t.Fatalf("poll[%d] expected HTTP 200, got %d", i, code)
		}
	}
	if got := atomic.LoadInt32(&tokenPollCalls); got != 1 {
		t.Fatalf("expected exactly 1 upstream /v2/plugin/auth/token call via singleflight, got %d", got)
	}
	for i, res := range results {
		if res["status"] != "completed" || res["account_name"] != "IncognitoUser" {
			t.Fatalf("concurrent poll[%d] = %+v, want status=completed account_name=IncognitoUser", i, res)
		}
	}
	profileAuthHeaderStr, _ := profileAuthHeader.Load().(string)
	if !strings.HasPrefix(profileAuthHeaderStr, "Bearer ") {
		t.Fatalf("expected Bearer Authorization header on profile fetch, got %q", profileAuthHeaderStr)
	}
	profileNoAuthHeaderStr, _ := profileNoAuthHeader.Load().(string)
	if profileNoAuthHeaderStr != "" {
		t.Fatalf("expected X-No-Authorization removed on authenticated profile fetch, got %q", profileNoAuthHeaderStr)
	}
}

func TestOAuthPollSurfacesPersistFailureAndExpiredSession(t *testing.T) {
	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.Path {
			case oauthAuthStatePath:
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"state":   "st_persist_fail",
						"authUrl": "https://www.codebuddy.ai/login?platform=CLI&state=st_persist_fail",
					},
				}), nil
			case oauthAuthTokenPath:
				return jsonResponse(http.StatusOK, map[string]any{
					"code": 0,
					"data": map[string]any{
						"accessToken":  makeTestJWT(map[string]any{"iss": "https://www.codebuddy.ai", "uid": "u_pf", "email": "pf@example.com"}),
						"refreshToken": "rt_pf",
						"expiresIn":    3600,
						"domain":       "www.codebuddy.ai",
					},
				}), nil
			default:
				return jsonResponse(http.StatusNotFound, map[string]any{"error": r.URL.Path}), nil
			}
		}),
	}

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: DefaultPersistedConfig(),
		HTTPClient:    mockHTTP,
		OnSave: func(PersistedConfig) error {
			return io.ErrShortWrite
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	sess, err := rt.oauth.StartLogin(context.Background(), RegionIntl)
	if err != nil {
		t.Fatalf("StartLogin failed: %v", err)
	}

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/providers/codebuddy/oauth/poll?state="+sess.State, nil)
	rt.handleAdminOAuthPoll(AdminCallbacks{})(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if out["status"] != "error" || !strings.Contains(stringVal(out["error"]), "short write") {
		t.Fatalf("expected persist failure to surface as status=error, got %+v", out)
	}

	// Expired session must fail with terminal error and preserve auth_state without hitting upstream.
	rt.oauth.mu.Lock()
	rt.oauth.sessions["st_expired"] = &OAuthSession{
		State:     "st_expired",
		Region:    RegionIntl,
		BaseURL:   EndpointIntlCLI,
		Status:    "pending",
		CreatedAt: time.Now().UTC().Add(-time.Hour),
		ExpiresAt: time.Now().UTC().Add(-time.Minute),
	}
	rt.oauth.mu.Unlock()

	recExp := httptest.NewRecorder()
	reqExp := httptest.NewRequest(http.MethodGet, "/api/providers/codebuddy/oauth/poll?state=st_expired", nil)
	rt.handleAdminOAuthPoll(AdminCallbacks{})(recExp, reqExp)
	if recExp.Code != http.StatusOK {
		t.Fatalf("expected HTTP 200, got %d body=%s", recExp.Code, recExp.Body.String())
	}
	var outExp map[string]any
	if err := json.Unmarshal(recExp.Body.Bytes(), &outExp); err != nil {
		t.Fatalf("unmarshal expired response: %v", err)
	}
	if outExp["status"] != "error" || outExp["auth_state"] != "st_expired" {
		t.Fatalf("expected expired session status=error with auth_state=st_expired, got %+v", outExp)
	}
}

func TestHandleChatCompletionsStreamNormalizesToolCallsAndFinishReason(t *testing.T) {
	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Path, "/v2/chat/completions") {
				body := strings.Join([]string{
					`data: {"id":"chatcmpl-cb1","object":"chat.completion.chunk","created":1700000000,"model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"role":"","tool_calls":[{"id":"call_1","function":{"name":"read_file","arguments":"{\"path\":\"a.txt\"}"}}]},"finish_reason":""}]}`,
					`data: {"id":"chatcmpl-cb1","object":"chat.completion.chunk","created":1700000000,"model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
					`data: [DONE]`,
					`data: [DONE]`,
					``,
				}, "\n\n")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(&errReader{prefix: []byte(body), err: errors.New("read past terminal event")}),
				}, nil
			}
			return jsonResponse(http.StatusOK, map[string]any{"data": []any{}}), nil
		}),
	}
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{
		ID:       "acc-stream",
		Name:     "stream@test",
		Region:   RegionIntl,
		AuthKind: AuthKindAPIKey,
		APIKey:   "ck_test_stream_key",
		Enabled:  true,
	}}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    mockHTTP,
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"read a.txt"}]}`))
	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, req, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	out := rec.Body.String()
	if strings.Contains(out, `"role":""`) {
		t.Fatalf("expected empty delta.role stripped, got: %s", out)
	}
	if !strings.Contains(out, `"type":"function"`) || !strings.Contains(out, `"index":0`) {
		t.Fatalf("expected tool_call type=function and index=0 normalized, got: %s", out)
	}
	if !strings.Contains(out, `"finish_reason":"tool_calls"`) {
		t.Fatalf("expected finish_reason rewritten to tool_calls when tool_calls emitted, got: %s", out)
	}
	if count := strings.Count(out, "data: [DONE]"); count != 1 {
		t.Errorf("terminal events = %d, want one", count)
	}
	accounts := rt.Pool().SnapshotAccounts()
	if len(accounts) != 1 || accounts[0].TotalRequests != 1 {
		t.Fatal("explicit terminal event must record exactly one successful request")
	}
}

func TestHandleChatCompletionsStreamScannerErrorSkipsSyntheticFinish(t *testing.T) {
	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Path, "/v2/chat/completions") {
				prefix := []byte(`data: {"id":"chatcmpl-err","object":"chat.completion.chunk","created":1700000000,"model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"role":"assistant","content":"partial"},"finish_reason":null}]}` + "\n\n")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(&errReader{prefix: prefix, err: errors.New("upstream connection reset")}),
				}, nil
			}
			return jsonResponse(http.StatusOK, map[string]any{"data": []any{}}), nil
		}),
	}
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{
		ID:       "acc-scanner-err",
		Name:     "err@test",
		Region:   RegionIntl,
		AuthKind: AuthKindAPIKey,
		APIKey:   "ck_test_err_key",
		Enabled:  true,
	}}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    mockHTTP,
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hello"}]}`))
	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, req, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	out := rec.Body.String()
	if strings.Contains(out, `"finish_reason":"stop"`) || strings.Contains(out, `"finish_reason":"tool_calls"`) {
		t.Fatalf("scanner error must not emit synthetic finish chunk, got: %s", out)
	}
	if strings.Contains(out, "data: [DONE]") {
		t.Fatalf("scanner error must not emit synthetic [DONE], got: %s", out)
	}
	accounts := rt.Pool().SnapshotAccounts()
	if len(accounts) != 1 || accounts[0].TotalRequests != 0 {
		t.Fatalf("scanner error must not record success, accounts=%+v", accounts)
	}
}

func TestHandleChatCompletionsStreamRewritesFinishReasonWhenToolCallsInSameChunk(t *testing.T) {
	mockHTTP := &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			if strings.Contains(req.URL.Path, "/v2/chat/completions") {
				body := strings.Join([]string{
					`data: {"id":"chatcmpl-cb2","object":"chat.completion.chunk","created":1700000000,"model":"deepseek-v4.1-flash","choices":[{"index":0,"delta":{"role":"","tool_calls":[{"id":"call_same","function":{"name":"read_file","arguments":"{}"}}]},"finish_reason":"stop"}]}`,
					`data: [DONE]`,
					``,
				}, "\n\n")
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(body)),
				}, nil
			}
			return jsonResponse(http.StatusOK, map[string]any{"data": []any{}}), nil
		}),
	}
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{{
		ID:       "acc-same-chunk",
		Name:     "same@test",
		Region:   RegionIntl,
		AuthKind: AuthKindAPIKey,
		APIKey:   "ck_test_same_key",
		Enabled:  true,
	}}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    mockHTTP,
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"read"}]}`))
	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, req, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}
	out := rec.Body.String()
	if !strings.Contains(out, `"finish_reason":"tool_calls"`) {
		t.Fatalf("expected finish_reason rewritten to tool_calls when tool_calls and finish_reason in same chunk, got: %s", out)
	}
}

func TestCollectSSEResponseStopsAtDone(t *testing.T) {
	payload := "data: {\"id\":\"chatcmpl-done\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"ok\"}}]}\n\ndata: [DONE]\n\n"
	body := &errReader{prefix: []byte(payload), err: errors.New("read after [DONE] should not happen")}
	got, err := collectSSEResponse(body, "fallback", nil)
	if err != nil {
		t.Fatalf("collectSSEResponse read past [DONE]: %v", err)
	}
	if got.Content != "ok" {
		t.Fatalf("content = %q, want ok", got.Content)
	}
}

func TestCollectSSEResponseNormalizesFinishReasonWithToolCalls(t *testing.T) {
	payload := "data: {\"id\":\"chatcmpl-tool\",\"choices\":[{\"index\":0,\"delta\":{\"tool_calls\":[{\"index\":0,\"id\":\"call_1\",\"type\":\"function\",\"function\":{\"name\":\"read_file\",\"arguments\":\"{}\"}}]},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
	got, err := collectSSEResponse(strings.NewReader(payload), "fallback", nil)
	if err != nil {
		t.Fatalf("collectSSEResponse failed: %v", err)
	}
	if got.FinishReason != "tool_calls" {
		t.Fatalf("finish_reason = %q, want tool_calls", got.FinishReason)
	}
	if len(got.ToolCalls) != 1 {
		t.Fatalf("tool calls = %d, want 1", len(got.ToolCalls))
	}
}
