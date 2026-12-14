package app

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func streamResponse(body string) *http.Response {
	return &http.Response{Body: io.NopCloser(strings.NewReader(body))}
}

func decodeStreamPayloads(t *testing.T, body string) []map[string]any {
	t.Helper()
	var payloads []map[string]any
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" || payload == "[DONE]" {
			continue
		}
		var value map[string]any
		if err := json.Unmarshal([]byte(payload), &value); err != nil {
			t.Fatalf("decode SSE payload %q: %v", payload, err)
		}
		payloads = append(payloads, value)
	}
	return payloads
}

func hasStreamError(payloads []map[string]any) bool {
	for _, p := range payloads {
		if _, ok := p["error"]; ok {
			return true
		}
	}
	return false
}

func hasFinishReason(payloads []map[string]any, want string) bool {
	for _, p := range payloads {
		choices, _ := p["choices"].([]any)
		for _, c := range choices {
			item, _ := c.(map[string]any)
			if item["finish_reason"] == want {
				return true
			}
		}
	}
	return false
}

func streamToolCalls(t *testing.T, payloads []map[string]any) []map[string]any {
	t.Helper()
	var calls []map[string]any
	for _, p := range payloads {
		choices, _ := p["choices"].([]any)
		for _, c := range choices {
			item, _ := c.(map[string]any)
			delta, _ := item["delta"].(map[string]any)
			rawCalls, _ := delta["tool_calls"].([]any)
			for _, rc := range rawCalls {
				calls = append(calls, rc.(map[string]any))
			}
		}
	}
	return calls
}

func TestAuthoritativeToolCallProtocolAndFailClosed(t *testing.T) {
	rt, err := NewRuntime(RuntimeOptions{DataDir: t.TempDir()})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// 1. Authoritative tool-call supersedes provisional tool-input-delta.
	body := strings.Join([]string{
		`data: {"type":"tool-input-start","id":"c1","toolName":"write"}`,
		`data: {"type":"tool-input-delta","id":"c1","delta":"{\"path\":\"/a\",\"content\":\"draft\"}"}`,
		`data: {"type":"tool-input-end","id":"c1"}`,
		`data: {"type":"tool-call","toolCallId":"c1","toolName":"write","input":{"path":"/a","content":"authoritative"}}`,
		`data: {"type":"finish","finishReason":"tool-calls","totalUsage":{"inputTokens":20,"outputTokens":10}}`,
		`data: [DONE]`,
	}, "\n\n")
	rec := httptest.NewRecorder()
	rt.handleStreamWithOptions(rec, streamResponse(body), "m", rt.Usage(), false)
	payloads := decodeStreamPayloads(t, rec.Body.String())
	calls := streamToolCalls(t, payloads)
	if len(calls) != 1 || !strings.Contains(calls[0]["function"].(map[string]any)["arguments"].(string), `"authoritative"`) {
		t.Fatalf("authoritative tool call failed: %+v", calls)
	}
	if !hasFinishReason(payloads, "tool_calls") {
		t.Fatalf("expected tool_calls finish_reason: %s", rec.Body.String())
	}

	// 2. Provisional-only tool-input without authoritative tool-call fails closed.
	provOnly := strings.Join([]string{
		`data: {"type":"tool-input-start","id":"c1","toolName":"bash"}`,
		`data: {"type":"tool-input-delta","id":"c1","delta":"{\"command\":\"ls\"}"}`,
		`data: {"type":"tool-input-end","id":"c1"}`,
		`data: {"type":"finish","finishReason":"tool-calls"}`,
		`data: [DONE]`,
	}, "\n\n")
	rec = httptest.NewRecorder()
	rt.handleStreamWithOptions(rec, streamResponse(provOnly), "m", rt.Usage(), false)
	payloads = decodeStreamPayloads(t, rec.Body.String())
	if !hasStreamError(payloads) || len(streamToolCalls(t, payloads)) != 0 {
		t.Fatalf("provisional call must fail closed: %s", rec.Body.String())
	}

	// 3. Stream missing finish event fails closed in both stream and non-stream modes.
	noFinish := `data: {"type":"text-delta","text":"partial"}` + "\n\n" + `data: [DONE]`
	rec = httptest.NewRecorder()
	rt.handleStreamWithOptions(rec, streamResponse(noFinish), "m", rt.Usage(), false)
	if !hasStreamError(decodeStreamPayloads(t, rec.Body.String())) {
		t.Fatalf("stream without finish must emit error: %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	rt.handleNonStream(rec, streamResponse(noFinish), "m", rt.Usage())
	if rec.Code != http.StatusBadGateway || !strings.Contains(rec.Body.String(), "upstream_stream_incomplete") {
		t.Fatalf("non-stream without finish = %d %s", rec.Code, rec.Body.String())
	}

	// 4. Length finish wins over tool calls; oversized SSE line (>3 MiB) parses intact.
	huge := strings.Repeat("z", 3*1024*1024)
	hugeBody := fmt.Sprintf("data: {\"type\":\"tool-call\",\"toolCallId\":\"c9\",\"toolName\":\"write\",\"input\":{\"data\":%q}}\n\ndata: {\"type\":\"finish\",\"finishReason\":\"length\"}\n\ndata: [DONE]\n\n", huge)
	rec = httptest.NewRecorder()
	rt.handleStreamWithOptions(rec, streamResponse(hugeBody), "m", rt.Usage(), false)
	payloads = decodeStreamPayloads(t, rec.Body.String())
	if !hasFinishReason(payloads, "length") || hasFinishReason(payloads, "tool_calls") {
		t.Fatalf("length finish must win and oversized line must parse")
	}

	// 5. Large integer IDs in tool input preserve exact precision (json.Number).
	precBody := `data: {"type":"tool-call","toolCallId":"c2","toolName":"lookup","input":{"id":9007199254740993}}` + "\n\n" +
		`data: {"type":"finish","finishReason":"tool-calls"}` + "\n\n" + `data: [DONE]`
	rec = httptest.NewRecorder()
	rt.handleNonStream(rec, streamResponse(precBody), "m", rt.Usage())
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "9007199254740993") {
		t.Fatalf("integer precision lost: code=%d body=%s", rec.Code, rec.Body.String())
	}
}
