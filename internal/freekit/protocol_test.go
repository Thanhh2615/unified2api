package freekit

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"unified2api/internal/security"
)

func TestAnthropicProtocolSyncAndSSEAndMalformed(t *testing.T) {
	// 1. Decode Anthropic request with system, image, thinking, and tools.
	raw := []byte(`{
		"model": "gemini-3.5-flash-lite",
		"max_tokens": 2048,
		"system": [{"type": "text", "text": "Be concise."}],
		"thinking": {"type": "enabled", "budget_tokens": 4096},
		"tools": [{
			"name": "get_weather",
			"description": "Get weather",
			"input_schema": {"type": "object", "properties": {"city": {"type": "string"}}}
		}],
		"tool_choice": {"type": "tool", "name": "get_weather"},
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "Check Tokyo"},
					{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "iVBORw0KGgo="}}
				]
			},
			{
				"role": "assistant",
				"content": [
					{"type": "thinking", "thinking": "Need tool"},
					{"type": "tool_use", "id": "toolu_1", "name": "get_weather", "input": {"city": "Tokyo"}}
				]
			},
			{
				"role": "user",
				"content": [
					{"type": "tool_result", "tool_use_id": "toolu_1", "content": "22C sunny"}
				]
			}
		],
		"stream": true
	}`)
	req, err := DecodeAnthropicRequest(raw)
	if err != nil {
		t.Fatalf("DecodeAnthropicRequest failed: %v", err)
	}
	if req.Model != "gemini-3.5-flash-lite" || req.OutputTokenBudget() != 2048 || !req.Stream {
		t.Fatalf("decoded request mismatch: %+v", req)
	}
	if req.EnableThinking == nil || !*req.EnableThinking || req.ReasoningBudget != 4096 {
		t.Fatalf("thinking mismatch: enable=%v budget=%d", req.EnableThinking, req.ReasoningBudget)
	}
	if len(req.Messages) != 4 || req.Messages[0].Role != "system" || req.Messages[3].Role != "tool" {
		t.Fatalf("messages conversion mismatch: %+v", req.Messages)
	}
	parts := req.Messages[1].Content.PartsValue()
	if len(parts) != 2 || parts[1].Type != "image_url" || !strings.HasPrefix(parts[1].ImageURL.URL, "data:image/png;base64,") {
		t.Fatalf("image conversion mismatch: %+v", parts)
	}

	// 2. Sync Anthropic response encode.
	syncResp := EncodeAnthropicResponse(&ChatResponse{
		ID:               "resp-1",
		Model:            "gemini-3.5-flash-lite",
		ReasoningContent: "thought step",
		Content:          "22C in Tokyo.",
		ToolCalls: []ToolCall{{
			ID:       "call_1",
			Type:     "function",
			Function: ToolCallFunc{Name: "get_weather", Arguments: `{"city":"Tokyo"}`},
		}},
		FinishReason: "tool_calls",
		Usage:        UsageInfo{PromptTokens: 12, CompletionTokens: 8, CachedTokens: 3},
	}, "gemini-3.5-flash-lite")
	if syncResp["stop_reason"] != "tool_use" {
		t.Fatalf("stop_reason = %v, want tool_use", syncResp["stop_reason"])
	}

	// 3. Ordered Anthropic SSE (message_start -> content_block_* -> message_delta -> message_stop).
	stream := newSliceStream([]StreamDelta{
		{ID: "c1", Model: "gemini-3.5-flash-lite", ReasoningContent: "pondering"},
		{Content: "Answer"},
		{ToolCalls: []ToolCallDelta{{Index: 0, ID: "tc1", Name: "get_weather", Arguments: `{"city":`}}},
		{ToolCalls: []ToolCallDelta{{Index: 0, Arguments: `"Tokyo"}`}}},
		{FinishReason: "tool_calls", Usage: &UsageInfo{PromptTokens: 10, CompletionTokens: 5}},
	})
	rec := httptest.NewRecorder()
	if _, err := WriteAnthropicStream(rec, stream, "gemini-3.5-flash-lite"); err != nil {
		t.Fatalf("WriteAnthropicStream failed: %v", err)
	}
	sseBody := rec.Body.String()
	order := []string{
		"event: message_start",
		"event: content_block_start",
		"thinking_delta",
		"text_delta",
		"input_json_delta",
		"event: content_block_stop",
		"event: message_delta",
		"event: message_stop",
	}
	lastIdx := 0
	for _, token := range order {
		rel := strings.Index(sseBody[lastIdx:], token)
		if rel < 0 {
			t.Fatalf("Anthropic SSE missing or out of order token %q after offset %d\n%s", token, lastIdx, sseBody)
		}
		lastIdx += rel + len(token)
	}

	// 4. Malformed JSON returns structured 400.
	if _, err := DecodeAnthropicRequest([]byte(`{"model":`)); err == nil {
		t.Fatal("expected malformed JSON error")
	} else if pe, ok := AsProtocolError(err); !ok || pe.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected structured 400 ProtocolError, got %T %v", err, err)
	}
}

func TestResponsesProtocolSyncAndSSEAndMalformed(t *testing.T) {
	raw := []byte(`{
		"model": "openai/gpt-oss-120b",
		"instructions": "You are helpful.",
		"max_output_tokens": 1024,
		"reasoning": {"effort": "high"},
		"tools": [{"type": "function", "name": "lookup", "parameters": {"type": "object"}}],
		"input": [
			{"type": "message", "role": "user", "content": [{"type": "input_text", "text": "Hi"}]},
			{"type": "function_call", "call_id": "call_9", "name": "lookup", "arguments": "{\"q\":\"x\"}"},
			{"type": "function_call_output", "call_id": "call_9", "output": "ok"}
		],
		"stream": true
	}`)
	req, err := DecodeResponsesRequest(raw)
	if err != nil {
		t.Fatalf("DecodeResponsesRequest failed: %v", err)
	}
	if req.ReasoningEffort != "high" || req.OutputTokenBudget() != 1024 || len(req.Tools) != 1 {
		t.Fatalf("Responses decode mismatch: %+v", req)
	}
	if len(req.Messages) != 4 || req.Messages[0].Role != "system" || req.Messages[2].Role != "assistant" || req.Messages[3].Role != "tool" {
		t.Fatalf("Responses input messages mismatch: %+v", req.Messages)
	}

	// Sync encode with function_call and reasoning.
	respObj := EncodeResponsesResponse(&ChatResponse{
		ID:               "r1",
		Model:            "openai/gpt-oss-120b",
		ReasoningContent: "checked",
		Content:          "Done",
		ToolCalls: []ToolCall{{
			ID:       "call_1",
			Type:     "function",
			Function: ToolCallFunc{Name: "lookup", Arguments: `{"q":"a"}`},
		}},
		FinishReason: "tool_calls",
		Usage:        UsageInfo{PromptTokens: 10, CompletionTokens: 6, TotalTokens: 16},
	}, "openai/gpt-oss-120b")
	b, _ := json.Marshal(respObj)
	if !strings.Contains(string(b), `"type":"function_call"`) || !strings.Contains(string(b), `"type":"reasoning"`) {
		t.Fatalf("Responses sync output missing items: %s", b)
	}

	// Ordered Responses SSE (response.created -> response.completed).
	stream := newSliceStream([]StreamDelta{
		{ReasoningContent: "think"},
		{Content: "hello"},
		{ToolCalls: []ToolCallDelta{{Index: 0, ID: "fc1", Name: "lookup", Arguments: `{"q":"a"}`}}},
		{FinishReason: "tool_calls", Usage: &UsageInfo{PromptTokens: 4, CompletionTokens: 2, TotalTokens: 6}},
	})
	rec := httptest.NewRecorder()
	if _, err := WriteResponsesStream(rec, stream, "openai/gpt-oss-120b"); err != nil {
		t.Fatalf("WriteResponsesStream failed: %v", err)
	}
	sseBody := rec.Body.String()
	for _, token := range []string{
		"event: response.created",
		"event: response.in_progress",
		"event: response.reasoning_summary_text.delta",
		"event: response.output_text.delta",
		"event: response.function_call_arguments.delta",
		"event: response.completed",
	} {
		if !strings.Contains(sseBody, token) {
			t.Fatalf("Responses SSE missing %q\n%s", token, sseBody)
		}
	}

	// Malformed JSON returns structured 400.
	if _, err := DecodeResponsesRequest([]byte(`{bad`)); err == nil {
		t.Fatal("expected malformed JSON error")
	} else if pe, ok := AsProtocolError(err); !ok || pe.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected structured 400 ProtocolError, got %T %v", err, err)
	}
}

func TestPeekResponseForErrorAndInBandStreamErrorAndRateLimitHeaders(t *testing.T) {
	redactor := security.NewRedactor()
	redactor.ReplaceValues([]string{"sk-top-secret-12345"})

	// 1. Valid SSE reattaches peeked bytes cleanly.
	validSSEPayload := "data: {\"id\":\"1\",\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\ndata: [DONE]\n\n"
	validResp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(validSSEPayload)),
	}
	reattached, ce, se := PeekResponseForError(validResp, ProviderNvidiaNIM, true, redactor, time.Minute)
	if ce != nil || se != nil || reattached == nil {
		t.Fatalf("expected valid SSE to pass peek, got ce=%v se=%v", ce, se)
	}
	fullBytes, _ := io.ReadAll(reattached.Body)
	reattached.Body.Close()
	if string(fullBytes) != validSSEPayload {
		t.Fatalf("reattached SSE bytes mismatch:\ngot:  %q\nwant: %q", string(fullBytes), validSSEPayload)
	}

	// 2. HTTP 200 with JSON error payload before SSE data triggers sanitized error with secret redacted.
	errJSON200 := `{"error":{"code":"rate_limit_exceeded","message":"Key sk-top-secret-12345 hit limit","raw_internal":"should_not_appear"}}`
	fake200 := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(errJSON200)),
	}
	_, ce2, se2 := PeekResponseForError(fake200, ProviderNvidiaNIM, true, redactor, time.Minute)
	if ce2 == nil || se2 == nil {
		t.Fatal("expected 200-with-JSON-error to be caught by PeekResponseForError")
	}
	if strings.Contains(se2.Message, "sk-top-secret-12345") || strings.Contains(se2.Message, "should_not_appear") {
		t.Fatalf("sanitized error leaked secret or raw body: %+v", se2)
	}
	if se2.Code != "rate_limit_exceeded" || se2.Class == "" {
		t.Fatalf("sanitized error missing code/class: %+v", se2)
	}

	// 3. In-band SSE error event after HTTP 200 was committed.
	inBandSSE := "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\ndata: {\"error\":{\"code\":\"server_error\",\"message\":\"upstream failed with sk-top-secret-12345\"}}\n\n"
	stream := NewOpenAISSEStream(io.NopCloser(strings.NewReader(inBandSSE)), ProviderOpenRouter, redactor)
	rec := httptest.NewRecorder()
	_, _ = WriteAnthropicStream(rec, stream, "openrouter/free")
	out := rec.Body.String()
	if !strings.Contains(out, "event: error") || strings.Contains(out, "sk-top-secret-12345") {
		t.Fatalf("expected redacted in-band SSE error event, got:\n%s", out)
	}

	// 4. Rate limit header parser.
	h := http.Header{}
	h.Set("x-ratelimit-limit-requests", "40")
	h.Set("x-ratelimit-remaining-requests", "38")
	h.Set("x-ratelimit-reset-requests", "15s")
	h.Set("x-ratelimit-limit-tokens", "8000")
	h.Set("x-ratelimit-remaining-tokens", "7500")
	rl := ParseRateLimitHeaders(h, time.Unix(1700000000, 0))
	if rl == nil || rl.RequestsLimit != 40 || rl.RequestsRemaining != 38 || rl.TokensLimit != 8000 {
		t.Fatalf("ParseRateLimitHeaders = %+v", rl)
	}

	// 5. OpenAI Chat request Extra field preservation & malformed 400.
	chatReq, err := DecodeOpenAIChatRequest([]byte(`{"model":"nvidia-nim/meta/llama-3.3-70b-instruct","messages":[{"role":"user","content":"hi"}],"custom_vendor_flag":true}`))
	if err != nil {
		t.Fatalf("DecodeOpenAIChatRequest failed: %v", err)
	}
	if string(chatReq.Extra["custom_vendor_flag"]) != "true" {
		t.Fatalf("expected Extra to preserve custom_vendor_flag, got %v", chatReq.Extra)
	}
	marshaled, err := json.Marshal(chatReq)
	if err != nil || !strings.Contains(string(marshaled), `"custom_vendor_flag":true`) {
		t.Fatalf("Marshal ChatRequest dropped Extra: %s (%v)", marshaled, err)
	}

	// 6. Valid non-stream JSON response >64KiB containing the word "error" must not truncate.
	bigText := "error handled cleanly " + strings.Repeat("x", 70<<10)
	bigRespJSON := `{"id":"c1","choices":[{"message":{"role":"assistant","content":"` + bigText + `"},"finish_reason":"stop"}]}`
	bigResp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(bigRespJSON)),
	}
	checkedBig, ceBig, seBig := PeekResponseForError(bigResp, ProviderOpenRouter, false, redactor, time.Minute)
	if ceBig != nil || seBig != nil || checkedBig == nil {
		t.Fatalf("expected valid large non-stream response to pass peek, got ce=%v se=%v", ceBig, seBig)
	}
	gotBig, _ := io.ReadAll(checkedBig.Body)
	checkedBig.Body.Close()
	if string(gotBig) != bigRespJSON {
		t.Fatalf("large response truncated: got %d bytes, want %d", len(gotBig), len(bigRespJSON))
	}
}

func TestOpenAISSEStreamParsingAndEdgeCases(t *testing.T) {
	sse := strings.Join([]string{
		": keepalive",
		"event: message",
		"id: 1",
		"",
		"data:   ",
		"data: {not-valid-json}",
		`data: {"id":"c1","model":"m1","choices":[{"delta":{"role":"assistant","content":null,"reasoning":"think-1"}}]}`,
		`data: {"id":"c1","model":"m1","choices":[{"delta":{"reasoning_content":"think-2","content":"hello","tool_calls":[{"index":0,"id":"tc1","type":"function","function":{"name":"lookup","arguments":"{\"a\":1}"}}]}}]}`,
		`data: {"id":"c1","model":"m1","choices":[{"delta":{},"finish_reason":null}]}`,
		`data: {"id":"c1","model":"m1","choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":10,"completion_tokens":5,"prompt_tokens_details":{"cached_tokens":3},"cache_creation_input_tokens":2,"completion_tokens_details":{"reasoning_tokens":4}}}`,
		"data: [DONE]",
		`data: {"choices":[{"delta":{"content":"ignored after done"}}]}`,
	}, "\n") + "\n"

	stream := NewOpenAISSEStream(io.NopCloser(strings.NewReader(sse)), ProviderOpenRouter, nil)
	defer stream.Close()

	var deltas []StreamDelta
	for {
		d, err := stream.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("Next() unexpected error: %v", err)
		}
		deltas = append(deltas, d)
	}

	if len(deltas) != 3 {
		t.Fatalf("got %d deltas, want 3: %+v", len(deltas), deltas)
	}
	if deltas[0].Role != "assistant" || deltas[0].Content != "" || deltas[0].ReasoningContent != "think-1" {
		t.Fatalf("delta[0] = %+v", deltas[0])
	}
	if deltas[1].ReasoningContent != "think-2" || deltas[1].Content != "hello" || len(deltas[1].ToolCalls) != 1 || deltas[1].ToolCalls[0].Name != "lookup" {
		t.Fatalf("delta[1] = %+v", deltas[1])
	}
	if deltas[2].FinishReason != "stop" || deltas[2].Usage == nil {
		t.Fatalf("delta[2] = %+v", deltas[2])
	}
	u := deltas[2].Usage
	if u.PromptTokens != 10 || u.CompletionTokens != 5 || u.TotalTokens != 15 || u.CachedTokens != 3 || u.CacheCreationTokens != 2 || u.ReasoningTokens != 4 {
		t.Fatalf("usage = %+v", *u)
	}
}

type sliceStream struct {
	deltas []StreamDelta
	idx    int
}

func newSliceStream(deltas []StreamDelta) *sliceStream {
	return &sliceStream{deltas: deltas}
}

func (s *sliceStream) Next() (StreamDelta, error) {
	if s.idx >= len(s.deltas) {
		return StreamDelta{}, io.EOF
	}
	d := s.deltas[s.idx]
	s.idx++
	return d, nil
}

func (s *sliceStream) Close() error { return nil }
