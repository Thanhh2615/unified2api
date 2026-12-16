package engine

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
)

func makeTestJWT(email, plan, userID, accountID string, exp int64) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`))
	claims := map[string]any{
		"exp":       exp,
		"client_id": openAIPlatformClientID,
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

type mockFHTTPDoer struct {
	fn func(req *fhttp.Request) (*fhttp.Response, error)
}

func (m mockFHTTPDoer) Do(req *fhttp.Request) (*fhttp.Response, error) {
	return m.fn(req)
}

func fhttpJSONResp(status int, body any) *fhttp.Response {
	raw, _ := json.Marshal(body)
	return &fhttp.Response{
		StatusCode: status,
		Header:     fhttp.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(bytes.NewReader(raw)),
	}
}

func fhttpTextResp(status int, ct, body string) *fhttp.Response {
	return &fhttp.Response{
		StatusCode: status,
		Header:     fhttp.Header{"Content-Type": {ct}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestRepositoryPersistenceAndScoping(t *testing.T) {
	dir := t.TempDir()
	repo, err := OpenRepository(dir)
	if err != nil {
		t.Fatalf("OpenRepository failed: %v", err)
	}
	defer func() {
		if cerr := repo.Close(); cerr != nil {
			t.Fatalf("Close failed: %v", cerr)
		}
	}()

	ctx := context.Background()
	exp := time.Now().Add(48 * time.Hour).Unix()
	a1 := Account{AccessToken: makeTestJWT("alice@example.com", "plus", "u1", "acc1", exp), RefreshToken: "rt_alice"}
	if err := ApplyTokenClaims(&a1); err != nil {
		t.Fatalf("ApplyTokenClaims a1: %v", err)
	}
	a2 := Account{AccessToken: makeTestJWT("bob@example.com", "free", "u2", "acc2", exp)}
	if err := ApplyTokenClaims(&a2); err != nil {
		t.Fatalf("ApplyTokenClaims a2: %v", err)
	}

	s1, updated, err := repo.UpsertAccount(ctx, a1)
	if err != nil || updated {
		t.Fatalf("UpsertAccount a1: updated=%v err=%v", updated, err)
	}
	s2, _, err := repo.UpsertAccount(ctx, a2)
	if err != nil {
		t.Fatalf("UpsertAccount a2: %v", err)
	}

	// Plan scope filter
	picked, err := repo.NextActiveAccount(ctx, AccountScope{Mode: "plans", Plans: []string{"plus"}}, nil, nil)
	if err != nil || picked.ID != s1.ID {
		t.Fatalf("expected plus account %s, got %s err=%v", s1.ID, picked.ID, err)
	}

	// Accounts scope filter (allowlist)
	picked, err = repo.NextActiveAccount(ctx, AccountScope{Mode: "accounts", Accounts: []string{s2.Email}}, nil, nil)
	if err != nil || picked.ID != s2.ID {
		t.Fatalf("expected scoped account %s, got %s err=%v", s2.ID, picked.ID, err)
	}

	// Fail-closed check for empty accounts scope
	if _, err := repo.NextActiveAccount(ctx, AccountScope{Mode: "accounts"}, nil, nil); err == nil {
		t.Fatalf("expected error for fail-closed empty accounts scope")
	}

	repo.RecordUsage(ctx, s1.ID, 120, 80)
	stats, reqs, pTok, cTok := repo.Stats(ctx)
	if stats.Total != 2 || stats.Active != 2 || reqs != 1 || pTok != 120 || cTok != 80 {
		t.Fatalf("unexpected stats: %+v reqs=%d p=%d c=%d", stats, reqs, pTok, cTok)
	}

	secrets := repo.AllSecrets(ctx)
	if len(secrets) < 3 {
		t.Fatalf("expected at least 3 secrets (2 access + 1 refresh), got %d", len(secrets))
	}
}

func TestPOWAndTurnstile(t *testing.T) {
	pow := POW{}
	pTok := pow.BuildPToken(upstreamUserAgent, []string{"https://chatgpt.com/backend-api/sentinel/sdk.js"}, defaultDataBuild)
	if !strings.HasPrefix(pTok, "gAAAAAC") {
		t.Fatalf("unexpected pToken prefix: %q", pTok)
	}
	proof, err := pow.BuildProofToken("test-seed", "0", upstreamUserAgent, []string{"https://chatgpt.com/backend-api/sentinel/sdk.js"}, defaultDataBuild)
	if err != nil {
		t.Fatalf("BuildProofToken failed: %v", err)
	}
	if !strings.HasPrefix(proof, "gAAAAAB") {
		t.Fatalf("unexpected proof prefix: %q", proof)
	}
	tsVM := Turnstile{}
	program := `[[2,100,"sentinel-ok"],[3,100]]`
	dx := base64.StdEncoding.EncodeToString([]byte(tsVM.XORString(program, pTok)))
	ts := tsVM.Solve(dx, pTok)
	if ts != base64.StdEncoding.EncodeToString([]byte("sentinel-ok")) {
		t.Fatalf("unexpected turnstile token: %q", ts)
	}
}

func TestToolsSearchAndImportParser(t *testing.T) {
	tools := []any{
		map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        "get_weather",
				"description": "Lookup city weather",
				"parameters":  map[string]any{"type": "object"},
			},
		},
	}
	msgs := WithToolPrompt([]map[string]any{{"role": "user", "content": "weather in Hanoi"}}, tools, "auto")
	if len(msgs) != 2 || msgs[0]["role"] != "system" {
		t.Fatalf("expected injected system prompt, got %+v", msgs)
	}

	raw := "Checking now.\n<tool_calls><tool_call><tool_name>get_weather</tool_name><parameters><city>Hanoi</city><days>3</days></parameters></tool_call></tool_calls>"
	calls := ParseToolCalls(raw)
	if len(calls) != 1 || calls[0].Name != "get_weather" || calls[0].Arguments["city"] != "Hanoi" {
		t.Fatalf("unexpected parsed tool calls: %+v", calls)
	}
	if vis := VisibleToolText(raw); vis != "Checking now." {
		t.Fatalf("unexpected visible text: %q", vis)
	}

	cleaned := CleanSearchText("Result \ue200url\ue202OpenAI\ue202https://openai.com\ue201 .")
	if cleaned != "Result OpenAI (https://openai.com)." {
		t.Fatalf("unexpected cleaned search text: %q", cleaned)
	}
	anns := SearchAnnotations(cleaned)
	if len(anns) != 1 || anns[0]["url"] != "https://openai.com" {
		t.Fatalf("unexpected search annotations: %+v", anns)
	}

	exp := time.Now().Add(48 * time.Hour).Unix()
	jwt1 := makeTestJWT("one@example.com", "plus", "u1", "a1", exp)
	jwt2 := makeTestJWT("two@example.com", "team", "u2", "a2", exp)
	parsed, err := ParseImportPayload(jwt1 + "\n" + jwt2)
	if err != nil || len(parsed) != 2 {
		t.Fatalf("multiline JWT import failed: len=%d err=%v", len(parsed), err)
	}
	jsonExport := `{"accounts":[{"credentials":{"access_token":"` + jwt1 + `","refresh_token":"rt1"}}]}`
	parsedJSON, err := ParseImportPayload(jsonExport)
	if err != nil || len(parsedJSON) != 1 || parsedJSON[0].RefreshToken != "rt1" {
		t.Fatalf("JSON export import failed: %+v err=%v", parsedJSON, err)
	}
}

func TestOAuthAndSourceSync(t *testing.T) {
	exp := time.Now().Add(72 * time.Hour).Unix()
	oauthJWT := makeTestJWT("oauth@example.com", "pro", "u_oauth", "acc_oauth", exp)
	cpaJWT := makeTestJWT("cpa@example.com", "plus", "u_cpa", "acc_cpa", exp)
	subJWT := makeTestJWT("sub@example.com", "team", "u_sub", "acc_sub", exp)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/accounts/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  oauthJWT,
				"refresh_token": "rt_new",
				"id_token":      "id_new",
			})
		case "/oauth/token":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  makeTestJWT("oauth@example.com", "pro", "u_oauth", "acc_oauth", exp+3600),
				"refresh_token": "rt_rotated",
			})
		case "/v0/management/auth-files":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"files": []map[string]any{{"name": "cpa1.json"}},
			})
		case "/v0/management/auth-files/download":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  cpaJWT,
				"refresh_token": "rt_cpa",
			})
		case "/api/v1/admin/accounts":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"items": []map[string]any{{"id": "101"}},
					"total": 1,
				},
			})
		case "/api/v1/admin/accounts/data":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{
					"accounts": []map[string]any{
						{"credentials": map[string]any{"access_token": subJWT, "refresh_token": "rt_sub"}},
					},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: DefaultPersistedConfig(),
		HTTPClient:    srv.Client(),
		AuthBaseURL:   srv.URL,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer rt.Shutdown(context.Background())

	ctx := context.Background()
	started := rt.OAuth().Start("oauth@example.com")
	if !strings.Contains(started.AuthorizeURL, "code_challenge=") {
		t.Fatalf("missing PKCE challenge in authorize URL: %s", started.AuthorizeURL)
	}
	acct, err := rt.OAuth().Finish(ctx, started.SessionID, "https://platform.openai.com/auth/callback?code=authcode123&state="+started.SessionID)
	// State mismatch because state includes random suffix; test direct code with sessionID:
	if err == nil {
		t.Fatalf("expected state mismatch error for forged state")
	}
	acct, err = rt.OAuth().Finish(ctx, started.SessionID, "authcode123")
	if err != nil || acct.Email != "oauth@example.com" || acct.Plan != "pro" {
		t.Fatalf("OAuth Finish failed: acct=%+v err=%v", acct, err)
	}
	saved, _, err := rt.Repo().UpsertAccount(ctx, acct)
	if err != nil {
		t.Fatalf("UpsertAccount failed: %v", err)
	}
	refreshed, changed, err := rt.RefreshAccount(ctx, saved.ID, true)
	if err != nil || !changed || refreshed.RefreshToken != "rt_rotated" {
		t.Fatalf("RefreshAccount failed: changed=%v rt=%q err=%v", changed, refreshed.RefreshToken, err)
	}

	cpaSrc, err := rt.Repo().SaveSource(ctx, ImportSource{
		Kind:      SourceKindCPA,
		Name:      "Local CPA",
		BaseURL:   srv.URL,
		SecretKey: "cpa-secret",
	})
	if err != nil {
		t.Fatalf("SaveSource CPA: %v", err)
	}
	cpaRes, err := rt.SyncSource(ctx, cpaSrc)
	if err != nil || cpaRes.Added != 1 {
		t.Fatalf("CPA SyncSource failed: res=%+v err=%v", cpaRes, err)
	}

	subSrc, err := rt.Repo().SaveSource(ctx, ImportSource{
		Kind:    SourceKindSub2API,
		Name:    "Local Sub2API",
		BaseURL: srv.URL,
		APIKey:  "sub-key",
	})
	if err != nil {
		t.Fatalf("SaveSource Sub2API: %v", err)
	}
	subRes, err := rt.SyncSource(ctx, subSrc)
	if err != nil || subRes.Added != 1 {
		t.Fatalf("Sub2API SyncSource failed: res=%+v err=%v", subRes, err)
	}
}

func TestGatewayProtocolsAndTextOnlyGuard(t *testing.T) {
	mockTLS := mockFHTTPDoer{fn: func(req *fhttp.Request) (*fhttp.Response, error) {
		switch req.URL.Path {
		case "/":
			return fhttpTextResp(200, "text/html", `<html data-build="build-123"><script src="https://chatgpt.com/backend-api/sentinel/sdk.js"></script></html>`), nil
		case "/backend-api/models":
			return fhttpJSONResp(200, map[string]any{
				"models": []map[string]any{
					{"slug": "gpt-5-3", "title": "GPT-5.3", "max_tokens": 256000},
					{"slug": "gpt-image-1", "title": "GPT Image 1"},
					{"slug": "whisper-1", "title": "Whisper"},
				},
			}), nil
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
			sse := strings.Join([]string{
				`data: {"conversation_id":"conv-1","message":{"id":"m1","author":{"role":"assistant"},"recipient":"all","content":{"parts":["Hello"]},"metadata":{}}}`,
				`data: {"p":"/message/content/parts/0","o":"append","v":" world"}`,
				`data: [DONE]`,
			}, "\n") + "\n"
			return fhttpTextResp(200, "text/event-stream", sse), nil
		case "/backend-api/conversation/id/conv-1":
			return fhttpJSONResp(200, map[string]any{"ok": true}), nil
		case "/backend-api/me":
			return fhttpJSONResp(200, map[string]any{"email": "chat@example.com"}), nil
		default:
			return fhttpTextResp(404, "text/plain", "not found"), nil
		}
	}}

	cfg := DefaultPersistedConfig()
	rmConv := false
	cfg.RemoveConversation = &rmConv
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		TLSClient:     mockTLS,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer rt.Shutdown(context.Background())

	exp := time.Now().Add(48 * time.Hour).Unix()
	acct := Account{AccessToken: makeTestJWT("chat@example.com", "plus", "u1", "acc1", exp)}
	_ = ApplyTokenClaims(&acct)
	if _, _, err := rt.Repo().UpsertAccount(context.Background(), acct); err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}

	// Dynamic catalog refresh must strip image & audio models
	if _, err := rt.RefreshCatalog(context.Background()); err != nil {
		t.Fatalf("RefreshCatalog: %v", err)
	}
	if rt.HandlesModel("gpt-image-1", AccountScope{}) || rt.HandlesModel("whisper-1", AccountScope{}) {
		t.Fatalf("image/audio models must never be handled in text-only mode")
	}
	if !rt.HandlesModel("gpt-5-3", AccountScope{}) {
		t.Fatalf("expected gpt-5-3 to be handled")
	}

	// OpenAI /v1/chat/completions non-streaming
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-5-3","messages":[{"role":"user","content":"hi"}]}`))
	rt.HandleChatCompletions(rec, req, AccountScope{})
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Hello world") {
		t.Fatalf("chat completions failed: status=%d body=%s", rec.Code, rec.Body.String())
	}

	// OpenAI /v1/chat/completions streaming
	recStream := httptest.NewRecorder()
	reqStream := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-5-3","stream":true,"messages":[{"role":"user","content":"hi"}]}`))
	rt.HandleChatCompletions(recStream, reqStream, AccountScope{})
	if recStream.Code != http.StatusOK || !strings.Contains(recStream.Body.String(), "data: [DONE]") {
		t.Fatalf("chat streaming failed: status=%d body=%s", recStream.Code, recStream.Body.String())
	}

	// OpenAI /v1/responses
	recResp := httptest.NewRecorder()
	reqResp := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-5-3","input":"hi"}`))
	rt.HandleResponses(recResp, reqResp, AccountScope{})
	if recResp.Code != http.StatusOK || !strings.Contains(recResp.Body.String(), `"output_text":"Hello world"`) {
		t.Fatalf("responses failed: status=%d body=%s", recResp.Code, recResp.Body.String())
	}

	// Anthropic /v1/messages
	recAnth := httptest.NewRecorder()
	reqAnth := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"gpt-5-3","messages":[{"role":"user","content":"hi"}]}`))
	rt.HandleAnthropicMessages(recAnth, reqAnth, AccountScope{})
	if recAnth.Code != http.StatusOK || !strings.Contains(recAnth.Body.String(), `"text":"Hello world"`) {
		t.Fatalf("anthropic messages failed: status=%d body=%s", recAnth.Code, recAnth.Body.String())
	}

	// Reject disallowed image model explicitly
	recImg := httptest.NewRecorder()
	reqImg := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-image-1","messages":[{"role":"user","content":"draw"}]}`))
	rt.HandleChatCompletions(recImg, reqImg, AccountScope{})
	if recImg.Code == http.StatusOK {
		t.Fatalf("expected non-200 for disallowed media model, got 200")
	}

	// Admin reveal requires valid password
	admin := rt.AdminHandler(AdminCallbacks{
		VerifyPassword: func(pw string) bool { return pw == "secret-admin" },
	})
	recBadPw := httptest.NewRecorder()
	admin.ServeHTTP(recBadPw, httptest.NewRequest(http.MethodPost, "/accounts/"+acct.ID+"/reveal", strings.NewReader(`{"password":"wrong"}`)))
	if recBadPw.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for wrong password, got %d", recBadPw.Code)
	}
	recGoodPw := httptest.NewRecorder()
	admin.ServeHTTP(recGoodPw, httptest.NewRequest(http.MethodPost, "/accounts/"+acct.ID+"/reveal", strings.NewReader(`{"password":"secret-admin"}`)))
	if recGoodPw.Code != http.StatusOK || !strings.Contains(recGoodPw.Body.String(), acct.AccessToken) {
		t.Fatalf("expected 200 with access_token, got %d body=%s", recGoodPw.Code, recGoodPw.Body.String())
	}
	if cc := recGoodPw.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("expected Cache-Control: no-store on reveal, got %q", cc)
	}
}

func TestFailClosedModelsProxySecretsAndMaskSecret(t *testing.T) {
	if got := MaskSecret(""); got != "" {
		t.Fatalf("expected empty mask, got %q", got)
	}
	if got := MaskSecret("abc"); got != "***" {
		t.Fatalf("expected *** for short secret, got %q", got)
	}

	cfg := DefaultPersistedConfig()
	cfg.ProxyURL = "http://gptuser:gptproxypass77@127.0.0.1:8080"
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	exp := time.Now().Add(48 * time.Hour).Unix()
	acct := Account{AccessToken: makeTestJWT("plus@example.com", "plus", "u1", "acc1", exp)}
	_ = ApplyTokenClaims(&acct)
	if _, _, err := rt.Repo().UpsertAccount(context.Background(), acct); err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}

	if all := rt.Models(AccountScope{}); len(all) == 0 {
		t.Fatalf("expected unrestricted models > 0")
	}
	if got := rt.Models(AccountScope{Mode: "accounts", Accounts: []string{"does-not-exist"}}); len(got) != 0 {
		t.Fatalf("expected 0 models for unmatched accounts scope, got %d", len(got))
	}
	if got := rt.Models(AccountScope{Mode: "plans", Plans: []string{"pro"}}); len(got) != 0 {
		t.Fatalf("expected 0 models for unmatched plan scope, got %d", len(got))
	}

	secrets := rt.Secrets()
	foundProxyPass := false
	for _, s := range secrets {
		if s == "gptproxypass77" {
			foundProxyPass = true
		}
	}
	if !foundProxyPass {
		t.Fatalf("expected proxy password in Secrets(), got %v", secrets)
	}
}

func TestRedactProxyAndMaskedGuardAndBatchAdmin(t *testing.T) {
	if got := RedactProxyCredentials("http://user:pass@127.0.0.1:8080"); got != "http://***@127.0.0.1:8080" {
		t.Fatalf("expected uniform ***@ redaction, got %q", got)
	}

	mockTLS := mockFHTTPDoer{fn: func(req *fhttp.Request) (*fhttp.Response, error) {
		if req.URL.Path == "/backend-api/me" {
			if req.Header.Get("Chatgpt-Account-Id") == "acc2" {
				return fhttpTextResp(401, "application/json", `{"detail":"invalid token"}`), nil
			}
			return fhttpJSONResp(200, map[string]any{"email": "good@example.com"}), nil
		}
		return fhttpTextResp(404, "text/plain", "not found"), nil
	}}

	cfg := DefaultPersistedConfig()
	cfg.ProxyURL = "http://globalu:globalsecret@127.0.0.1:9091"
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		TLSClient:     mockTLS,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	exp := time.Now().Add(48 * time.Hour).Unix()
	good := Account{
		AccessToken: makeTestJWT("good@example.com", "plus", "u1", "acc1", exp),
		Proxy:       "http://pxu:pxpass@127.0.0.1:8888",
		Status:      StatusError,
		FailCount:   3,
		LastError:   "old error",
	}
	_ = ApplyTokenClaims(&good)
	savedGood, _, err := rt.Repo().UpsertAccount(context.Background(), good)
	if err != nil {
		t.Fatal(err)
	}
	bad := Account{
		AccessToken: makeTestJWT("bad@example.com", "free", "u2", "acc2", exp),
		Status:      StatusError,
		FailCount:   2,
		LastError:   "401 unauthorized",
	}
	_ = ApplyTokenClaims(&bad)
	if _, _, err := rt.Repo().UpsertAccount(context.Background(), bad); err != nil {
		t.Fatal(err)
	}

	var refreshedSecrets int32
	admin := rt.AdminHandler(AdminCallbacks{
		VerifyPassword: func(pw string) bool { return pw == "admin-ok" },
		RefreshSecrets: func() { atomic.AddInt32(&refreshedSecrets, 1) },
	})

	// PATCH with masked proxy must preserve real credentials and reset fail_count/last_error on enabled:true.
	patchRec := httptest.NewRecorder()
	admin.ServeHTTP(patchRec, httptest.NewRequest(http.MethodPatch, "/accounts/"+savedGood.ID, strings.NewReader(`{
		"enabled":true,"proxy":"http://***@127.0.0.1:8888"
	}`)))
	if patchRec.Code != http.StatusOK {
		t.Fatalf("patch failed status=%d body=%s", patchRec.Code, patchRec.Body.String())
	}
	gotGood, _ := rt.Repo().GetAccount(context.Background(), savedGood.ID)
	if gotGood.Proxy != "http://pxu:pxpass@127.0.0.1:8888" {
		t.Fatalf("masked placeholder overwrote proxy: %q", gotGood.Proxy)
	}
	if gotGood.FailCount != 0 || gotGood.LastError != "" || gotGood.Status != StatusActive {
		t.Fatalf("expected active with reset errors, got %+v", gotGood)
	}

	// GET /settings masks proxy_url & PUT /settings ignores masked placeholder.
	setGet := httptest.NewRecorder()
	admin.ServeHTTP(setGet, httptest.NewRequest(http.MethodGet, "/settings", nil))
	if strings.Contains(setGet.Body.String(), "globalsecret") || !strings.Contains(setGet.Body.String(), "http://***@127.0.0.1:9091") {
		t.Fatalf("expected masked proxy_url in settings, got %s", setGet.Body.String())
	}
	setPut := httptest.NewRecorder()
	admin.ServeHTTP(setPut, httptest.NewRequest(http.MethodPut, "/settings", strings.NewReader(`{"proxy_url":"http://***@127.0.0.1:9091"}`)))
	if setPut.Code != http.StatusOK || rt.ConfigSnapshot().ProxyURL != "http://globalu:globalsecret@127.0.0.1:9091" {
		t.Fatalf("settings proxy overwritten by mask: %q", rt.ConfigSnapshot().ProxyURL)
	}

	// Batch export requires password.
	expBad := httptest.NewRecorder()
	admin.ServeHTTP(expBad, httptest.NewRequest(http.MethodPost, "/accounts/export", strings.NewReader(`{"password":"no"}`)))
	if expBad.Code != http.StatusForbidden {
		t.Fatalf("expected 403 export, got %d", expBad.Code)
	}
	expOk := httptest.NewRecorder()
	admin.ServeHTTP(expOk, httptest.NewRequest(http.MethodPost, "/accounts/export", strings.NewReader(`{"password":"admin-ok"}`)))
	if expOk.Code != http.StatusOK || !strings.Contains(expOk.Body.String(), savedGood.AccessToken) {
		t.Fatalf("expected 200 export with access_token, got %d body=%s", expOk.Code, expOk.Body.String())
	}

	// Test-all & delete-invalid endpoints exist and return clean summaries.
	testAllRec := httptest.NewRecorder()
	admin.ServeHTTP(testAllRec, httptest.NewRequest(http.MethodPost, "/accounts/test-all", strings.NewReader(`{}`)))
	if testAllRec.Code != http.StatusOK {
		t.Fatalf("test-all status=%d body=%s", testAllRec.Code, testAllRec.Body.String())
	}
	delInvRec := httptest.NewRecorder()
	admin.ServeHTTP(delInvRec, httptest.NewRequest(http.MethodPost, "/accounts/delete-invalid", strings.NewReader(`{}`)))
	if delInvRec.Code != http.StatusOK {
		t.Fatalf("delete-invalid status=%d body=%s", delInvRec.Code, delInvRec.Body.String())
	}
	var delBody struct {
		Removed int `json:"removed"`
	}
	_ = json.Unmarshal(delInvRec.Body.Bytes(), &delBody)
	if delBody.Removed != 1 {
		t.Fatalf("expected 1 invalid account removed, got %+v", delBody)
	}
}

func TestHasHiddenModelTagAndModernFallbackCatalog(t *testing.T) {
	if !hasHiddenModelTag(map[string]any{"slug": "alpha-x", "tags": []any{"hidden", "history_off_approved"}}) {
		t.Fatalf("expected hidden-tagged model to be filtered out")
	}
	if hasHiddenModelTag(map[string]any{"slug": "gpt-6-2", "tags": []any{"default"}}) {
		t.Fatalf("did not expect public model to be filtered out")
	}
	fallback := StaticFallbackModels()
	seen := map[string]bool{}
	for _, m := range fallback {
		seen[strings.ToLower(m.ID)] = true
	}
	for _, want := range []string{"gpt-6-2", "gpt-6", "gpt-5-6", "gpt-5", "gpt-4o"} {
		if !seen[want] {
			t.Fatalf("expected %q in StaticFallbackModels(), got %d entries", want, len(fallback))
		}
	}
}

func TestRefreshCatalogReplacesStaticFallbackAndSupportsPlanFailover(t *testing.T) {
	firstAcctFailed := false
	mockTLS := mockFHTTPDoer{fn: func(req *fhttp.Request) (*fhttp.Response, error) {
		switch req.URL.Path {
		case "/":
			return fhttpTextResp(200, "text/html", `<html data-build="build-123"><script src="https://chatgpt.com/backend-api/sentinel/sdk.js"></script></html>`), nil
		case "/backend-api/models":
			if !firstAcctFailed {
				firstAcctFailed = true
				return fhttpJSONResp(401, map[string]any{"detail": "token expired"}), nil
			}
			return fhttpJSONResp(200, map[string]any{
				"models": []map[string]any{
					{"slug": "gpt-6-2", "title": "GPT-6.2", "max_tokens": 262144},
					{"slug": "gpt-6.3-astra-wm", "title": "GPT-6.3 Astra", "max_tokens": 262144},
				},
			}), nil
		default:
			return fhttpTextResp(404, "text/plain", "not found"), nil
		}
	}}

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: DefaultPersistedConfig(),
		TLSClient:     mockTLS,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	exp := time.Now().Add(48 * time.Hour).Unix()
	for _, spec := range []struct {
		email, uid, aid string
	}{
		{"bad@example.com", "u1", "acc1"},
		{"good@example.com", "u2", "acc2"},
	} {
		acct := Account{AccessToken: makeTestJWT(spec.email, "plus", spec.uid, spec.aid, exp)}
		_ = ApplyTokenClaims(&acct)
		if _, _, err := rt.Repo().UpsertAccount(context.Background(), acct); err != nil {
			t.Fatalf("UpsertAccount(%s): %v", spec.email, err)
		}
	}

	count, err := rt.RefreshCatalog(context.Background())
	if err != nil {
		t.Fatalf("RefreshCatalog should fail over to second plus account, got err=%v", err)
	}
	if count != 2 {
		t.Fatalf("RefreshCatalog count = %d, want 2 live models (without stale StaticFallbackModels)", count)
	}
	models := rt.Models(AccountScope{})
	ids := make(map[string]bool, len(models))
	for _, m := range models {
		ids[m.ID] = true
	}
	for _, stale := range []string{"gpt-4o", "gpt-4o-mini", "gpt-5", "o3", "o4-mini", "auto"} {
		if ids[stale] {
			t.Fatalf("retired static fallback model %q must not remain after live catalog refresh; got=%v", stale, ids)
		}
	}
	if !ids["gpt-6-2"] || !ids["gpt-6.3-astra-wm"] {
		t.Fatalf("expected live models gpt-6-2 and gpt-6.3-astra-wm, got=%v", ids)
	}
}

func TestEnsureCatalogLoadedAndHandleModels(t *testing.T) {
	calls := 0
	mockTLS := mockFHTTPDoer{fn: func(req *fhttp.Request) (*fhttp.Response, error) {
		switch req.URL.Path {
		case "/":
			return fhttpTextResp(200, "text/html", `<html data-build="build-123"><script src="https://chatgpt.com/backend-api/sentinel/sdk.js"></script></html>`), nil
		case "/backend-api/models":
			calls++
			return fhttpJSONResp(200, map[string]any{
				"models": []map[string]any{
					{"slug": "gpt-6.3-astra-wm", "title": "GPT-6.3 Astra", "max_tokens": 262144},
				},
			}), nil
		default:
			return fhttpTextResp(404, "text/plain", "not found"), nil
		}
	}}

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: DefaultPersistedConfig(),
		TLSClient:     mockTLS,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime failed: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	exp := time.Now().Add(48 * time.Hour).Unix()
	acct := Account{AccessToken: makeTestJWT("live@example.com", "plus", "u1", "acc1", exp)}
	_ = ApplyTokenClaims(&acct)
	if _, _, err := rt.Repo().UpsertAccount(context.Background(), acct); err != nil {
		t.Fatalf("UpsertAccount: %v", err)
	}

	// Even with a canceled request context, EnsureCatalogLoaded detaches and populates live catalog once.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/v1/models", nil).WithContext(canceledCtx)
	rt.HandleModels(rec, req, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("HandleModels status=%d body=%s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Data []struct {
			ID            string   `json:"id"`
			Name          string   `json:"name"`
			ContextWindow int      `json:"context_window"`
			Plans         []string `json:"plans"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode HandleModels response: %v", err)
	}
	if len(payload.Data) != 1 || payload.Data[0].ID != "gpt-6.3-astra-wm" || payload.Data[0].ContextWindow != 262144 {
		t.Fatalf("expected only live model gpt-6.3-astra-wm with context_window=262144, got %+v", payload.Data)
	}
	// Second call must reuse cached live catalog (no extra upstream fetch).
	rt.EnsureCatalogLoaded(context.Background())
	if calls != 1 {
		t.Fatalf("expected EnsureCatalogLoaded to fetch upstream once, got %d", calls)
	}
}
