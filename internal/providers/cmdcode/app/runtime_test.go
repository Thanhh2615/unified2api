package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func boolPtr(v bool) *bool { return &v }

func TestRuntimeIsolationTwoInstances(t *testing.T) {
	cwdBefore, err := os.Getwd()
	if err != nil {
		t.Fatalf("getwd: %v", err)
	}
	cwdCheck := func(label string) {
		t.Helper()
		for _, name := range []string{".oauth_state", ".oauth_url", "config.yaml", "usage.json"} {
			if _, statErr := os.Stat(filepath.Join(cwdBefore, name)); statErr == nil {
				t.Fatalf("%s: unexpected scratch file %q created in CWD %s", label, name, cwdBefore)
			}
		}
	}

	srvA := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/provider/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"id":"vendor-a/model-alpha","name":"Alpha","context_length":128000}]}`))
		case "/v1/generate":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"text-delta\",\"delta\":\"from-A\"}\n\n"))
			_, _ = w.Write([]byte("data: {\"type\":\"finish\",\"finishReason\":\"stop\",\"totalUsage\":{\"inputTokens\":10,\"outputTokens\":5}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srvA.Close()

	srvB := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/provider/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[{"id":"vendor-b/model-beta","name":"Beta","context_length":64000}]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srvB.Close()

	dirA := t.TempDir()
	dirB := t.TempDir()

	rtA, err := NewRuntime(RuntimeOptions{
		DataDir: dirA,
		InitialConfig: PersistedConfig{
			BaseURL:       srvA.URL,
			Accounts:      []AccountConfig{{Name: "acct-a", APIKey: "cc_test_key_instance_a_1234", Enabled: boolPtr(true)}},
			ExcludeModels: []string{},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime A: %v", err)
	}
	defer func() { _ = rtA.Shutdown(context.Background()) }()

	rtB, err := NewRuntime(RuntimeOptions{
		DataDir: dirB,
		InitialConfig: PersistedConfig{
			BaseURL:       srvB.URL,
			Accounts:      []AccountConfig{{Name: "acct-b", APIKey: "cc_test_key_instance_b_5678", Enabled: boolPtr(true)}},
			ExcludeModels: []string{},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime B: %v", err)
	}
	defer func() { _ = rtB.Shutdown(context.Background()) }()

	rtA.RefreshCatalog(context.Background())
	rtB.RefreshCatalog(context.Background())

	modelsA := rtA.Models(AccountScope{})
	modelsB := rtB.Models(AccountScope{})
	if len(modelsA) != 1 || modelsA[0].ID != "vendor-a/model-alpha" {
		t.Fatalf("instance A models = %+v, want [vendor-a/model-alpha]", modelsA)
	}
	if len(modelsB) != 1 || modelsB[0].ID != "vendor-b/model-beta" {
		t.Fatalf("instance B models = %+v, want [vendor-b/model-beta]", modelsB)
	}

	// Send chat request to instance A only; instance B usage and logs must remain isolated.
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"vendor-a/model-alpha","messages":[{"role":"user","content":"hi"}],"stream":false}`))
	rec := httptest.NewRecorder()
	rtA.HandleChatCompletions(rec, req, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("chat A status = %d body = %s", rec.Code, rec.Body.String())
	}

	if rtA.UsageSnapshot().TotalRequests != 1 {
		t.Fatalf("rtA TotalRequests = %d, want 1", rtA.UsageSnapshot().TotalRequests)
	}
	if rtB.UsageSnapshot().TotalRequests != 0 {
		t.Fatalf("rtB TotalRequests = %d, want 0 (leaked from A)", rtB.UsageSnapshot().TotalRequests)
	}
	if _, err := os.Stat(filepath.Join(dirA, "usage.json")); err != nil {
		t.Fatalf("expected usage.json inside dirA: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dirB, "usage.json")); err == nil {
		t.Fatalf("unexpected usage.json inside dirB before any B usage")
	}

	// Start OAuth on A only (custom callback without local listener); B must stay idle and no CWD scratch files created.
	authURL, _, err := rtA.StartOAuth("https://example.test/oauth/callback")
	if err != nil || authURL == "" {
		t.Fatalf("rtA.StartOAuth failed: url=%q err=%v", authURL, err)
	}
	if st := rtA.OAuthStatus(); st.State != "pending" {
		t.Fatalf("rtA OAuth state = %q, want pending", st.State)
	}
	if st := rtB.OAuthStatus(); st.State != "idle" {
		t.Fatalf("rtB OAuth state = %q, want idle (leaked from A)", st.State)
	}
	rtA.CancelOAuth()

	entriesA, _ := rtA.Logs().After(0)
	entriesB, _ := rtB.Logs().After(0)
	if len(entriesA) == 0 {
		t.Fatalf("expected log entries in rtA")
	}
	if len(entriesB) >= len(entriesA) {
		// B only logged catalog load, A logged catalog + chat + oauth
		for _, e := range entriesB {
			if strings.Contains(e.Line, "vendor-a/model-alpha") {
				t.Fatalf("rtB log ring leaked rtA entry: %q", e.Line)
			}
		}
	}

	cwdCheck("after isolation test")
}

func TestStreamingUsageRecordedExactlyOnce(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/generate" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"text-delta\",\"delta\":\"hello \"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"text-delta\",\"delta\":\"world\"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"finish\",\"finishReason\":\"stop\",\"totalUsage\":{\"inputTokens\":120,\"outputTokens\":45,\"inputTokenDetails\":{\"cacheReadTokens\":30,\"cacheWriteTokens\":12}}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:       srv.URL,
			Accounts:      []AccountConfig{{Name: "primary", APIKey: "cc_stream_usage_key_1234", Enabled: boolPtr(true)}},
			ExcludeModels: []string{},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	body := `{"model":"deepseek/deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}],"stream":true,"stream_options":{"include_usage":true}}`
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewBufferString(body))
	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, req, AccountScope{})

	if rec.Code != http.StatusOK {
		t.Fatalf("stream status = %d, body = %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "data: [DONE]") {
		t.Fatalf("expected [DONE] sentinel in SSE stream: %s", rec.Body.String())
	}

	snap := rt.UsageSnapshot()
	if snap.TotalRequests != 1 {
		t.Fatalf("TotalRequests = %d, want 1 (double-record bug!)", snap.TotalRequests)
	}
	if snap.PromptTokens != 120 || snap.CompletionTokens != 45 || snap.CacheReadTokens != 30 || snap.CacheWriteTokens != 12 {
		t.Fatalf("usage tokens = (prompt=%d, completion=%d, cacheRead=%d, cacheWrite=%d), want (120, 45, 30, 12)",
			snap.PromptTokens, snap.CompletionTokens, snap.CacheReadTokens, snap.CacheWriteTokens)
	}
}

func TestAccountScopeFilteringAndFailClosed(t *testing.T) {
	var mu sync.Mutex
	var usedKeys []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		switch r.URL.Path {
		case "/provider/v1/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"models":[
				{"id":"anthropic/claude-sonnet-4-6","category":"premium"},
				{"id":"deepseek/deepseek-v4.1-flash","category":"opensource"}
			]}`))
		case "/v1/generate":
			mu.Lock()
			usedKeys = append(usedKeys, auth)
			mu.Unlock()
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"type\":\"text-delta\",\"delta\":\"ok\"}\n\n"))
			_, _ = w.Write([]byte("data: {\"type\":\"finish\",\"finishReason\":\"stop\",\"totalUsage\":{\"inputTokens\":5,\"outputTokens\":2}}\n\n"))
			_, _ = w.Write([]byte("data: [DONE]\n\n"))
		case "/v1/web-search":
			mu.Lock()
			usedKeys = append(usedKeys, auth)
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"results":[]}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	keyPro := "cc_key_pro_account_1111"
	keyGo := "cc_key_go_account_2222"

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL: srv.URL,
			Accounts: []AccountConfig{
				{Name: "acct-pro", APIKey: keyPro, Enabled: boolPtr(true)},
				{Name: "acct-go", APIKey: keyGo, Enabled: boolPtr(true)},
			},
			ExcludeModels: []string{},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	rt.RefreshCatalog(context.Background())
	// Seed quota plans for the two accounts.
	proAcct := rt.Pool().Get(accountID(keyPro))
	goAcct := rt.Pool().Get(accountID(keyGo))
	rt.Usage().SetQuota(proAcct.ID, &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-pro", Name: "Pro"}})
	rt.Usage().SetQuota(goAcct.ID, &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-go", Name: "Go"}})

	// 1. mode="accounts" restricted to acct-go -> only keyGo is used and only opensource model is visible.
	scopeGoAcct := AccountScope{Mode: "accounts", Accounts: []string{goAcct.ID}}
	goModels := rt.Models(scopeGoAcct)
	if len(goModels) != 1 || goModels[0].ID != "deepseek/deepseek-v4.1-flash" {
		t.Fatalf("accounts(go) models = %+v, want only deepseek/deepseek-v4.1-flash", goModels)
	}
	for i := 0; i < 4; i++ {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek/deepseek-v4.1-flash","messages":[{"role":"user","content":"ping"}]}`))
		rt.HandleChatCompletions(rec, req, scopeGoAcct)
		if rec.Code != http.StatusOK {
			t.Fatalf("scoped chat #%d status=%d body=%s", i, rec.Code, rec.Body.String())
		}
	}
	mu.Lock()
	for _, k := range usedKeys {
		if k != keyGo {
			mu.Unlock()
			t.Fatalf("accounts(go) scope leaked request to key %q", k)
		}
	}
	usedKeys = nil
	mu.Unlock()

	// 2. mode="plans" restricted to individual-pro -> only keyPro is used and premium model is visible.
	scopeProPlan := AccountScope{Mode: "plans", Plans: []string{"individual-pro"}}
	proModels := rt.Models(scopeProPlan)
	if len(proModels) != 2 {
		t.Fatalf("plans(pro) models = %+v, want 2 models", proModels)
	}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/web-search", strings.NewReader(`{"query":"golang"}`))
	rt.HandleWebSearch(rec, req, scopeProPlan)
	if rec.Code != http.StatusOK {
		t.Fatalf("scoped web-search status=%d body=%s", rec.Code, rec.Body.String())
	}
	mu.Lock()
	if len(usedKeys) != 1 || usedKeys[0] != keyPro {
		mu.Unlock()
		t.Fatalf("plans(pro) web-search keys = %v, want [%s]", usedKeys, keyPro)
	}
	usedKeys = nil
	mu.Unlock()

	// 3. Unknown scope mode -> FAIL-CLOSED: 0 models, 503 no_accounts on chat & web-search, zero upstream calls.
	badScope := AccountScope{Mode: "unknown-mode"}
	if got := rt.Models(badScope); len(got) != 0 {
		t.Fatalf("unknown scope mode must fail closed with 0 models, got %+v", got)
	}
	if rt.HandlesModel("deepseek/deepseek-v4.1-flash", badScope) {
		t.Fatal("unknown scope mode must not handle any model")
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek/deepseek-v4.1-flash","messages":[{"role":"user","content":"ping"}]}`))
	rt.HandleChatCompletions(rec, req, badScope)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unknown scope chat status = %d, want 503, body=%s", rec.Code, rec.Body.String())
	}
	var errResp struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &errResp)
	if errResp.Error.Code != "no_accounts" {
		t.Fatalf("unknown scope chat error code = %q, want no_accounts", errResp.Error.Code)
	}

	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/web-search", strings.NewReader(`{"query":"golang"}`))
	rt.HandleWebSearch(rec, req, badScope)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("unknown scope web-search status = %d, want 503, body=%s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	if len(usedKeys) != 0 {
		mu.Unlock()
		t.Fatalf("unknown scope mode must not send any upstream request, got keys=%v", usedKeys)
	}
	mu.Unlock()
}

func TestRuntimeShutdownCancelsOAuthAndLoops(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/provider/v1/models":
			_, _ = w.Write([]byte(`{"models":[]}`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	defer srv.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:         t.TempDir(),
		CatalogInterval: 20 * time.Millisecond,
		QuotaInterval:   20 * time.Millisecond,
		InitialConfig: PersistedConfig{
			BaseURL:       srv.URL,
			Accounts:      []AccountConfig{{Name: "acct", APIKey: "cc_shutdown_test_key_9999", Enabled: boolPtr(true)}},
			ExcludeModels: []string{},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}

	rt.EnsureStarted()
	authURL, _, err := rt.StartOAuth("")
	if err != nil || authURL == "" {
		t.Fatalf("StartOAuth loopback failed: url=%q err=%v", authURL, err)
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := rt.Shutdown(shutdownCtx); err != nil {
		t.Fatalf("Shutdown returned error: %v", err)
	}

	if st := rt.OAuthStatus(); st.State == "pending" {
		t.Fatalf("expected OAuth flow to stop on Shutdown, still %+v", st)
	}

	// Verify loopback port was released (starting another OAuth listener on same range works cleanly).
	flow2, err := StartOAuthFlow(OAuthOptions{})
	if err != nil {
		t.Fatalf("expected loopback port available after Shutdown: %v", err)
	}
	flow2.Cancel()
}

func TestGenStreamIDReturnsErrorWithoutPanic(t *testing.T) {
	id, err := genStreamID()
	if err != nil || !strings.HasPrefix(id, "chatcmpl-") {
		t.Fatalf("genStreamID() = (%q, %v), want chatcmpl-* and nil err", id, err)
	}

	prev := streamIDRandomHex
	streamIDRandomHex = func(int) (string, error) {
		return "", errors.New("entropy exhausted")
	}
	defer func() { streamIDRandomHex = prev }()

	if idFail, errFail := genStreamID(); errFail == nil || idFail != "" {
		t.Fatalf("genStreamID() on entropy failure = (%q, %v), want empty id + error", idFail, errFail)
	}

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			ExcludeModels: []string{},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	streamResp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader("")),
	}
	streamRec := httptest.NewRecorder()
	rt.handleStreamWithOptions(streamRec, streamResp, "test-model", noopUsageRecorder{}, false)
	if streamRec.Code != http.StatusInternalServerError {
		t.Fatalf("stream handler status = %d, want 500 on entropy failure", streamRec.Code)
	}

	nonStreamBody := "data: {\"type\":\"text-delta\",\"delta\":\"hi\"}\n\ndata: {\"type\":\"finish\",\"finishReason\":\"stop\"}\n\ndata: [DONE]\n\n"
	nonStreamResp := &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(nonStreamBody)),
	}
	nonStreamRec := httptest.NewRecorder()
	rt.handleNonStream(nonStreamRec, nonStreamResp, "test-model", noopUsageRecorder{})
	if nonStreamRec.Code != http.StatusInternalServerError {
		t.Fatalf("non-stream handler status = %d, want 500 on entropy failure", nonStreamRec.Code)
	}
}

type noopUsageRecorder struct{}

func (noopUsageRecorder) Record(int, int, int, int) {}
