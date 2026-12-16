package app

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"unicode"
)

func assertCodeBuddyLogsClean(t *testing.T, entries []LogEntry) {
	t.Helper()
	for _, e := range entries {
		switch e.Level {
		case "info", "warn", "error":
		default:
			t.Errorf("unexpected LogEntry level %q (msg=%q)", e.Level, e.Message)
		}
		for _, r := range e.Message {
			if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
				t.Errorf("CJK rune %q in log: %q", r, e.Message)
				break
			}
			if r >= 0x1F300 {
				t.Errorf("emoji rune %U in log: %q", r, e.Message)
				break
			}
		}
	}
}

func TestCodeBuddyLogfLevelsAndGatewayLogRing(t *testing.T) {
	var slogBuf bytes.Buffer
	slogger := slog.New(slog.NewTextHandler(&slogBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))

	var mode atomic.Int32 // 0=ok, 1=429, 2=500
	httpClient := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "models") {
				return jsonResponse(http.StatusOK, map[string]any{
					"data": []map[string]any{{"id": "claude-sonnet-4-6", "name": "Claude Sonnet 4.6"}},
				}), nil
			}
			switch mode.Load() {
			case 1:
				return jsonResponse(http.StatusTooManyRequests, map[string]any{"error": map[string]any{"message": "rate limited"}}), nil
			case 2:
				return jsonResponse(http.StatusInternalServerError, map[string]any{"error": map[string]any{"message": "backend crash"}}), nil
			default:
				return sseResponse(
					`{"id":"c1","choices":[{"delta":{"content":"pong"}}]}`,
					`{"id":"c1","choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5}}`,
				), nil
			}
		}),
	}

	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{ID: "acct-1", Name: "Primary", Region: RegionIntl, AuthKind: AuthKindAPIKey, APIKey: "ck_test_123", Enabled: true},
	}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    httpClient,
		Logger:        slogger,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// 1. Verify rt.logf classifies error, warn, and zero-failure info properly.
	rt.logf("[CodeBuddy] Model catalog refresh failed: %s", "dial timeout")
	rt.logf("[CodeBuddy] Upstream 400 sensitive/schema rejection for Primary; retrying once")
	rt.logf("[CodeBuddy] Account probe sweep completed | Total = 1 | Healthy = 1 | Failed = 0")
	rt.logf("[CodeBuddy] Settings updated")

	// 2. Gateway chat completions (non-stream + stream) + responses + bad JSON.
	recChat := httptest.NewRecorder()
	rt.HandleChatCompletions(recChat, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if recChat.Code != http.StatusOK {
		t.Fatalf("chat completions status = %d: %s", recChat.Code, recChat.Body.String())
	}

	recStream := httptest.NewRecorder()
	rt.HandleChatCompletions(recStream, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"claude-sonnet-4-6","stream":true,"messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if recStream.Code != http.StatusOK {
		t.Fatalf("chat streaming status = %d", recStream.Code)
	}

	recResp := httptest.NewRecorder()
	rt.HandleResponses(recResp, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"claude-sonnet-4-6","input":"hi"}`)), AccountScope{})
	if recResp.Code != http.StatusOK {
		t.Fatalf("responses status = %d", recResp.Code)
	}

	recBad := httptest.NewRecorder()
	rt.HandleAnthropicMessages(recBad, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{invalid`)), AccountScope{})
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", recBad.Code)
	}

	// 3. Upstream 429 -> cooldown + warn logs.
	mode.Store(1)
	rec429 := httptest.NewRecorder()
	rt.HandleChatCompletions(rec429, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if rec429.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rec429.Code)
	}

	// Reset cooldown, then trigger upstream 500 -> error logs.
	rt.pool.Update("acct-1", func(a *Account) { a.CooldownUntil = nil })
	mode.Store(2)
	rec500 := httptest.NewRecorder()
	rt.HandleChatCompletions(rec500, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"claude-sonnet-4-6","messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if rec500.Code != http.StatusInternalServerError {
		t.Fatalf("expected 500, got %d", rec500.Code)
	}

	admin := rt.AdminHandler(AdminCallbacks{VerifyPassword: func(string) bool { return true }})
	logsRec := httptest.NewRecorder()
	admin.ServeHTTP(logsRec, httptest.NewRequest(http.MethodGet, "/logs", nil))
	if logsRec.Code != http.StatusOK {
		t.Fatalf("GET /logs status = %d", logsRec.Code)
	}
	var payload struct {
		Logs []LogEntry `json:"logs"`
	}
	if err := json.Unmarshal(logsRec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode /logs: %v", err)
	}
	assertCodeBuddyLogsClean(t, payload.Logs)

	want := []struct {
		level  string
		substr []string
	}{
		{"error", []string{"Model catalog refresh failed: dial timeout"}},
		{"warn", []string{"sensitive/schema rejection", "retrying once"}},
		{"info", []string{"Account probe sweep completed", "Failed = 0"}},
		{"info", []string{"Settings updated"}},
		{"info", []string{"Request completed", "Channel = openai_chat", "Model = claude-sonnet-4-6", "Account = Primary", "Status = 200", "Latency ="}},
		{"info", []string{"Request completed", "Channel = openai_chat_stream", "Status = 200"}},
		{"info", []string{"Request completed", "Channel = openai_responses", "Status = 200"}},
		{"error", []string{"Request rejected", "Channel = anthropic_messages", "Status = 400"}},
		{"warn", []string{"Cooldown applied", "Account = Primary", "Status = 429"}},
		{"warn", []string{"Request failed", "Channel = openai_chat", "Status = 429"}},
		{"error", []string{"Cooldown applied", "Account = Primary", "Status = 500"}},
		{"error", []string{"Request failed", "Channel = openai_chat", "Status = 500"}},
	}
	for _, check := range want {
		found := false
		for _, e := range payload.Logs {
			if e.Level != check.level {
				continue
			}
			ok := true
			for _, sub := range check.substr {
				if !strings.Contains(e.Message, sub) {
					ok = false
					break
				}
			}
			if ok {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing expected log level=%q substrings=%v in logs=%+v", check.level, check.substr, payload.Logs)
		}
	}

	slogs := slogBuf.String()
	if !strings.Contains(slogs, "level=ERROR") || !strings.Contains(slogs, "level=WARN") {
		t.Errorf("expected slog to receive ERROR and WARN levels, got: %s", slogs)
	}
}
