package engine

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"unicode"
)

func assertGeminiLogsZeroCJKOrEmoji(t *testing.T, entries []LogEntry) {
	t.Helper()
	for _, e := range entries {
		switch e.Level {
		case "INFO", "WARN", "ERROR":
		default:
			t.Errorf("unexpected gemini log level %q (msg=%q)", e.Level, e.Message)
		}
		for _, r := range e.Message {
			if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
				t.Errorf("CJK rune %q in gemini log: %q", r, e.Message)
				break
			}
			if r >= 0x1F300 || (r >= 0x2600 && r <= 0x27BF) {
				t.Errorf("emoji/dingbat rune %U in gemini log: %q", r, e.Message)
				break
			}
		}
	}
}

func TestGeminiLoggingAudit(t *testing.T) {
	globalLogBuffer.Clear()

	var slogBuf bytes.Buffer
	engineLogMu.Lock()
	prevLogger := engineLog
	engineLog = slog.New(slog.NewTextHandler(&slogBuf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	engineLogMu.Unlock()
	t.Cleanup(func() {
		engineLogMu.Lock()
		engineLog = prevLogger
		engineLogMu.Unlock()
	})

	// 1. Check parseLogMeta on English system/gateway messages.
	for _, tc := range []struct {
		msg        string
		wantSource string
		wantLevel  string
	}{
		{"[gateway] Request completed | Endpoint = chat.completions | Model = gemini-3.6-flash | Status = 200 | Latency = 12ms", "gateway", "INFO"},
		{"[gateway] Request rate-limited | Endpoint = chat.completions | Status = 429 | Error = busy", "gateway", "WARN"},
		{"[gateway] Request rejected | Endpoint = responses | Status = 400 | Error = invalid JSON", "gateway", "WARN"},
		{"[gateway] Request failed | Endpoint = chat.completions | Status = 502 | Error = upstream failed", "gateway", "ERROR"},
		{"[rotate] Account #1 skipped 1PSIDTS refresh (cooldown)", "rotate", "WARN"},
	} {
		src, lvl, _ := parseLogMeta(tc.msg)
		if src != tc.wantSource || lvl != tc.wantLevel {
			t.Errorf("parseLogMeta(%q) = (%q, %q), want (%q, %q)", tc.msg, src, lvl, tc.wantSource, tc.wantLevel)
		}
	}

	// 2. Early 400 gateway rejections must appear in globalLogBuffer (/logs) and mask proxy creds.
	recBad := httptest.NewRecorder()
	handleChatCompletions(recBad, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{bad-json`)))
	if recBad.Code != http.StatusBadRequest {
		t.Fatalf("bad json status = %d, want 400", recBad.Code)
	}

	recRespBad := httptest.NewRecorder()
	handleResponses(recRespBad, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gemini-3.6-flash","input":[]}`)))
	if recRespBad.Code != http.StatusBadRequest {
		t.Fatalf("empty responses input status = %d, want 400", recRespBad.Code)
	}

	// 3. Emit English error & warn via logf and verify slog receives them at WARN/ERROR.
	logf("[rotate] Account #3 keep-alive failed: HTTP 502")
	logf("[video] Account #3 video quota exhausted; skipping until 12:00")

	recLogs := httptest.NewRecorder()
	handleAdminLogs(recLogs, httptest.NewRequest(http.MethodGet, "/admin/api/logs?tail=50", nil))
	if recLogs.Code != http.StatusOK {
		t.Fatalf("GET /logs status = %d", recLogs.Code)
	}
	var payload struct {
		Items []LogEntry `json:"items"`
	}
	if err := json.Unmarshal(recLogs.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode /logs: %v", err)
	}
	assertGeminiLogsZeroCJKOrEmoji(t, payload.Items)

	wantMsgs := []struct {
		source string
		level  string
		substr string
	}{
		{"gateway", "WARN", "Endpoint = chat.completions"},
		{"gateway", "WARN", "Endpoint = responses"},
		{"rotate", "ERROR", "keep-alive failed"},
		{"video", "WARN", "skipping until"},
	}
	for _, want := range wantMsgs {
		found := false
		for _, item := range payload.Items {
			if item.Source == want.source && item.Level == want.level && strings.Contains(item.Message, want.substr) {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing expected log source=%q level=%q substr=%q in items=%+v", want.source, want.level, want.substr, payload.Items)
		}
	}

	slogs := slogBuf.String()
	if !strings.Contains(slogs, "level=ERROR") || !strings.Contains(slogs, "level=WARN") {
		t.Errorf("expected slog to emit ERROR and WARN for logf, got: %s", slogs)
	}
}

func TestGeminiV436LogsZeroCJKOrEmoji(t *testing.T) {
	globalLogBuffer.Clear()
	withPoolCookie(t)

	// 1. Trigger #131 thinking switch log.
	_ = withThinking("gemini-4-hydrogen", Models["gemini-4-hydrogen"], thinkingHigh)

	// 2. Trigger #134 image fallback switch + success logs.
	png := []byte("PNG-AUDIT")
	stubImageFallback(t, "gemini-4-neon", true, func(mc ModelConfig, _ func(string)) (*StreamResult, error) {
		if mc.HexID == Models["gemini-image"].HexID {
			return failedImage()
		}
		return &StreamResult{
			UpstreamModel: "Nano Banana 2.1",
			Artifacts:     []MediaArtifact{{Mime: "image/png", Data: png}},
		}, nil
	})
	if _, _, _, err := callGemini(context.Background(), "a cat", "a cat", Models["gemini-image"], nil, nil, nil, nil); err != nil {
		t.Fatalf("callGemini fallback failed: %v", err)
	}

	// 3. Trigger #149 conversation repair retry failure log.
	resetConversationTestState(t)
	tools := []map[string]interface{}{{"type": "function", "function": map[string]interface{}{"name": "eval"}}}
	turns := 0
	stubConversationTestTurn(t, func(_ string, _ ModelConfig, st *convState) (*StreamResult, error) {
		turns++
		st.cid = "conv-audit"
		st.turn++
		if turns == 1 {
			return &StreamResult{Raw: conversationTestRaw(t, "```tool_call\n{\"name\":\"eval\",\"arguments\":{\"code\":\"a\"%\"b\"}}\n```")}, nil
		}
		return nil, http.ErrHandlerTimeout
	})
	_, _, _, _ = callGeminiConv([]map[string]interface{}{{"role": "user", "content": "run"}}, Models["gemini-4-neon-thinking"], tools, "auto", nil, nil)

	recLogs := httptest.NewRecorder()
	handleAdminLogs(recLogs, httptest.NewRequest(http.MethodGet, "/admin/api/logs?tail=50", nil))
	if recLogs.Code != http.StatusOK {
		t.Fatalf("GET /logs status = %d", recLogs.Code)
	}
	var payload struct {
		Items []LogEntry `json:"items"`
	}
	if err := json.Unmarshal(recLogs.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode /logs: %v", err)
	}
	if len(payload.Items) < 3 {
		t.Fatalf("expected >= 3 v4.36 log entries, got %d", len(payload.Items))
	}
	assertGeminiLogsZeroCJKOrEmoji(t, payload.Items)
}
