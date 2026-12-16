package engine

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"unicode"

	fhttp "github.com/bogdanfinn/fhttp"
)

func assertNoCJKOrEmoji(t *testing.T, entries []LogEntry) {
	t.Helper()
	for _, e := range entries {
		switch e.Level {
		case "info", "warn", "error":
		default:
			t.Errorf("unexpected LogEntry level %q (msg=%q)", e.Level, e.Message)
		}
		for _, r := range e.Message {
			if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
				t.Errorf("CJK rune %q found in log message: %q", r, e.Message)
				break
			}
			if r >= 0x1F300 {
				t.Errorf("emoji rune %U found in log message: %q", r, e.Message)
				break
			}
		}
	}
}

func TestChatGPTLogRingCompleteness(t *testing.T) {
	var forceRateLimit atomic.Bool
	mockTLS := &mockFHTTPDoer{fn: func(req *fhttp.Request) (*fhttp.Response, error) {
		if forceRateLimit.Load() && req.URL.Path != "/" {
			return fhttpTextResp(429, "application/json", `{"detail":"too many requests"}`), nil
		}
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
			sse := strings.Join([]string{
				`data: {"conversation_id":"conv-1","message":{"id":"m1","author":{"role":"assistant"},"recipient":"all","content":{"parts":["Hello"]},"metadata":{}}}`,
				`data: {"p":"/message/content/parts/0","o":"append","v":" world"}`,
				`data: [DONE]`,
			}, "\n") + "\n"
			return fhttpTextResp(200, "text/event-stream", sse), nil
		case "/backend-api/me":
			return fhttpJSONResp(200, map[string]any{"email": "logtest@example.com"}), nil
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
	defer func() { _ = rt.Shutdown(context.Background()) }()

	admin := rt.AdminHandler(AdminCallbacks{
		VerifyPassword: func(pw string) bool { return pw == "ok" },
	})

	// 1. Account add + test + patch + OAuth start/cancel + settings update via admin.
	exp := time.Now().Add(48 * time.Hour).Unix()
	tok := makeTestJWT("logtest@example.com", "plus", "u1", "acc1", exp)
	addRec := httptest.NewRecorder()
	admin.ServeHTTP(addRec, httptest.NewRequest(http.MethodPost, "/accounts", strings.NewReader(`{"access_token":"`+tok+`","name":"Main"}`)))
	if addRec.Code != http.StatusOK {
		t.Fatalf("POST /accounts failed: %d %s", addRec.Code, addRec.Body.String())
	}
	var addResp struct {
		Account struct {
			ID string `json:"id"`
		} `json:"account"`
	}
	_ = json.Unmarshal(addRec.Body.Bytes(), &addResp)

	testRec := httptest.NewRecorder()
	admin.ServeHTTP(testRec, httptest.NewRequest(http.MethodPost, "/accounts/"+addResp.Account.ID+"/test", strings.NewReader(`{}`)))
	if testRec.Code != http.StatusOK {
		t.Fatalf("POST /accounts/{id}/test failed: %d", testRec.Code)
	}

	patchRec := httptest.NewRecorder()
	admin.ServeHTTP(patchRec, httptest.NewRequest(http.MethodPatch, "/accounts/"+addResp.Account.ID, strings.NewReader(`{"name":"Main Renamed"}`)))
	if patchRec.Code != http.StatusOK {
		t.Fatalf("PATCH /accounts/{id} failed: %d", patchRec.Code)
	}

	oauthStart := httptest.NewRecorder()
	admin.ServeHTTP(oauthStart, httptest.NewRequest(http.MethodPost, "/oauth/start", strings.NewReader(`{"email":"oauth@example.com"}`)))
	if oauthStart.Code != http.StatusOK {
		t.Fatalf("POST /oauth/start failed: %d", oauthStart.Code)
	}
	var oauthResp struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(oauthStart.Body.Bytes(), &oauthResp)

	oauthCancel := httptest.NewRecorder()
	admin.ServeHTTP(oauthCancel, httptest.NewRequest(http.MethodPost, "/oauth/cancel", strings.NewReader(`{"session_id":"`+oauthResp.SessionID+`"}`)))
	if oauthCancel.Code != http.StatusOK {
		t.Fatalf("POST /oauth/cancel failed: %d", oauthCancel.Code)
	}

	setPut := httptest.NewRecorder()
	admin.ServeHTTP(setPut, httptest.NewRequest(http.MethodPut, "/settings", strings.NewReader(`{"default_model":"gpt-5-3"}`)))
	if setPut.Code != http.StatusOK {
		t.Fatalf("PUT /settings failed: %d", setPut.Code)
	}

	// 2. Gateway chat completion + Mirror pinned attempt + Bad JSON rejection.
	chatRec := httptest.NewRecorder()
	rt.HandleChatCompletions(chatRec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-5-3","messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if chatRec.Code != http.StatusOK {
		t.Fatalf("chat completions status = %d: %s", chatRec.Code, chatRec.Body.String())
	}

	mirrorRec := httptest.NewRecorder()
	rt.HandleChatCompletions(mirrorRec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"gpt-5-3","messages":[{"role":"user","content":"mirror hi"}]}`)), AccountScope{PinnedID: addResp.Account.ID})
	if mirrorRec.Code != http.StatusOK {
		t.Fatalf("mirror completions status = %d: %s", mirrorRec.Code, mirrorRec.Body.String())
	}

	badRec := httptest.NewRecorder()
	rt.HandleResponses(badRec, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{not-json`)), AccountScope{})
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", badRec.Code)
	}

	// 3. Upstream 429 rate-limit error logs warn level.
	forceRateLimit.Store(true)

	rlRec := httptest.NewRecorder()
	rt.HandleAnthropicMessages(rlRec, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"gpt-5-3","messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if rlRec.Code == http.StatusOK {
		t.Fatalf("expected non-200 on 429 rate limit")
	}

	// 4. Delete account via admin.
	delRec := httptest.NewRecorder()
	admin.ServeHTTP(delRec, httptest.NewRequest(http.MethodDelete, "/accounts/"+addResp.Account.ID, nil))
	if delRec.Code != http.StatusOK {
		t.Fatalf("DELETE /accounts/{id} failed: %d", delRec.Code)
	}

	logsRec := httptest.NewRecorder()
	admin.ServeHTTP(logsRec, httptest.NewRequest(http.MethodGet, "/logs", nil))
	if logsRec.Code != http.StatusOK {
		t.Fatalf("GET /logs status = %d", logsRec.Code)
	}
	var payload struct {
		Logs []LogEntry `json:"logs"`
	}
	if err := json.Unmarshal(logsRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode logs: %v", err)
	}
	assertNoCJKOrEmoji(t, payload.Logs)

	want := []struct {
		level  string
		substr []string
	}{
		{"info", []string{"Account added/updated", "logtest@example.com"}},
		{"info", []string{"Account probe passed", "logtest@example.com"}},
		{"info", []string{"Account updated", "logtest@example.com"}},
		{"info", []string{"OAuth flow started", "oauth@example.com"}},
		{"info", []string{"OAuth flow canceled"}},
		{"info", []string{"Settings updated", "gpt-5-3"}},
		{"info", []string{"Request completed", "Channel = openai_chat", "Model = gpt-5-3", "Status = 200", "Latency ="}},
		{"info", []string{"Request completed", "Channel = mirror/openai_chat", "Model = gpt-5-3", "Status = 200"}},
		{"error", []string{"Request failed", "Channel = openai_responses", "Status = 400"}},
		{"warn", []string{"Upstream rate-limited", "logtest@example.com"}},
		{"warn", []string{"Request failed", "Channel = anthropic_messages", "Status = 429"}},
		{"info", []string{"Account deleted"}},
	}
	for _, check := range want {
		matched := false
		for _, entry := range payload.Logs {
			if entry.Level != check.level {
				continue
			}
			ok := true
			for _, sub := range check.substr {
				if !strings.Contains(entry.Message, sub) {
					ok = false
					break
				}
			}
			if ok {
				matched = true
				break
			}
		}
		if !matched {
			t.Errorf("missing expected log level=%q substrings=%v in logs=%+v", check.level, check.substr, payload.Logs)
		}
	}
}
