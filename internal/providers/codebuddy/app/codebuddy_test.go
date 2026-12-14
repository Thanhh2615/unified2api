package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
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
