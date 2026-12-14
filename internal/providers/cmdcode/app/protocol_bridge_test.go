package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestHandleResponsesNonStreamAndStream(t *testing.T) {
	var mu sync.Mutex
	var lastCCReq CCRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/generate" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req CCRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode cc request: %v", err)
		}
		mu.Lock()
		lastCCReq = req
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"reasoning-delta\",\"delta\":\"thinking step\"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"text-delta\",\"delta\":\"hello \"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"text-delta\",\"delta\":\"responses\"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"tool-call\",\"toolCallId\":\"call_1\",\"toolName\":\"get_weather\",\"input\":{\"city\":\"Hanoi\"}}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"finish\",\"finishReason\":\"tool-calls\",\"totalUsage\":{\"inputTokens\":80,\"outputTokens\":25,\"inputTokenDetails\":{\"cacheReadTokens\":15,\"cacheWriteTokens\":5}}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:       srv.URL,
			Accounts:      []AccountConfig{{Name: "main", APIKey: "cc_resp_key_1234", Enabled: boolPtr(true)}},
			ExcludeModels: []string{},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	payload := `{
		"model": "deepseek/deepseek-v4.1-flash",
		"instructions": "You are precise.",
		"reasoning": {"effort": "high"},
		"tools": [{"type":"function","name":"get_weather","description":"weather","parameters":{"type":"object","properties":{"city":{"type":"string"}}}}],
		"input": [
			{"role":"user","content":[
				{"type":"input_text","text":"Check image and weather"},
				{"type":"input_image","image_url":"data:image/png;base64,iVBORw0KGgo="}
			]},
			{"type":"function_call","call_id":"prev_1","name":"get_weather","arguments":"{\"city\":\"Saigon\"}"},
			{"type":"function_call_output","call_id":"prev_1","output":"30C sunny"}
		],
		"stream": false
	}`

	// 1. Non-stream Responses call.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(payload))
	rt.HandleResponses(rec, req, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("non-stream /v1/responses status=%d body=%s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	gotCC := lastCCReq
	mu.Unlock()
	if gotCC.Params.System != "You are precise." {
		t.Fatalf("cc system = %q, want instructions", gotCC.Params.System)
	}
	if gotCC.Params.ReasoningEffort != "high" {
		t.Fatalf("cc reasoning_effort = %q, want high", gotCC.Params.ReasoningEffort)
	}
	if len(gotCC.Params.Tools) != 1 || gotCC.Params.Tools[0].Name != "get_weather" {
		t.Fatalf("cc tools = %+v", gotCC.Params.Tools)
	}
	if len(gotCC.Params.Messages) != 3 {
		t.Fatalf("cc messages len = %d, want 3 (user, assistant tool_call, tool result): %+v", len(gotCC.Params.Messages), gotCC.Params.Messages)
	}

	var respObj struct {
		Object string `json:"object"`
		Status string `json:"status"`
		Output []struct {
			Type      string `json:"type"`
			CallID    string `json:"call_id"`
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
			Summary   []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"summary"`
			Content []struct {
				Type string `json:"type"`
				Text string `json:"text"`
			} `json:"content"`
		} `json:"output"`
		Usage struct {
			InputTokens        int `json:"input_tokens"`
			OutputTokens       int `json:"output_tokens"`
			TotalTokens        int `json:"total_tokens"`
			InputTokensDetails struct {
				CachedTokens int `json:"cached_tokens"`
			} `json:"input_tokens_details"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &respObj); err != nil {
		t.Fatalf("decode responses body: %v", err)
	}
	if respObj.Object != "response" || respObj.Status != "completed" {
		t.Fatalf("unexpected response envelope: %+v", respObj)
	}
	if len(respObj.Output) != 3 || respObj.Output[0].Type != "reasoning" || respObj.Output[1].Type != "message" || respObj.Output[2].Type != "function_call" {
		t.Fatalf("unexpected output items: %+v", respObj.Output)
	}
	if respObj.Output[2].CallID != "call_1" || respObj.Output[2].Name != "get_weather" || !strings.Contains(respObj.Output[2].Arguments, "Hanoi") {
		t.Fatalf("unexpected function_call item: %+v", respObj.Output[2])
	}
	if respObj.Usage.InputTokens != 80 || respObj.Usage.OutputTokens != 25 || respObj.Usage.InputTokensDetails.CachedTokens != 15 {
		t.Fatalf("unexpected usage: %+v", respObj.Usage)
	}

	// 2. Streaming Responses call.
	streamPayload := strings.Replace(payload, `"stream": false`, `"stream": true`, 1)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(streamPayload))
	rt.HandleResponses(rec, req, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("stream /v1/responses status=%d body=%s", rec.Code, rec.Body.String())
	}
	bodyStr := rec.Body.String()
	for _, wantEvt := range []string{
		"event: response.created",
		"event: response.output_item.added",
		"event: response.reasoning_summary_text.delta",
		"event: response.output_text.delta",
		"event: response.function_call_arguments.delta",
		"event: response.output_item.done",
		"event: response.completed",
	} {
		if !strings.Contains(bodyStr, wantEvt) {
			t.Fatalf("responses SSE missing %q:\n%s", wantEvt, bodyStr)
		}
	}

	// TotalRequests must be 2 (1 non-stream + 1 stream, never double-counted).
	if got := rt.UsageSnapshot().TotalRequests; got != 2 {
		t.Fatalf("TotalRequests = %d, want 2", got)
	}
}

func TestHandleAnthropicMessagesNonStreamAndStream(t *testing.T) {
	var mu sync.Mutex
	var lastCCReq CCRequest

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/generate" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var req CCRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode cc request: %v", err)
		}
		mu.Lock()
		lastCCReq = req
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"reasoning-delta\",\"delta\":\"let me think\"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"text-delta\",\"delta\":\"Calling tool.\"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"tool-call\",\"toolCallId\":\"toolu_1\",\"toolName\":\"search\",\"input\":{\"q\":\"go\"}}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"finish\",\"finishReason\":\"tool-calls\",\"totalUsage\":{\"inputTokens\":90,\"outputTokens\":30,\"inputTokenDetails\":{\"cacheReadTokens\":20,\"cacheWriteTokens\":10}}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:       srv.URL,
			Accounts:      []AccountConfig{{Name: "main", APIKey: "cc_anth_key_1234", Enabled: boolPtr(true)}},
			ExcludeModels: []string{},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	payload := `{
		"model": "anthropic/claude-sonnet-4-6",
		"max_tokens": 2048,
		"system": [{"type":"text","text":"Be concise."}],
		"thinking": {"type":"enabled","budget_tokens":8192},
		"tools": [{"name":"search","description":"search docs","input_schema":{"type":"object","properties":{"q":{"type":"string"}}}}],
		"messages": [
			{"role":"user","content":[
				{"type":"text","text":"Look at this"},
				{"type":"image","source":{"type":"base64","media_type":"image/png","data":"iVBORw0KGgo="}}
			]},
			{"role":"assistant","content":[
				{"type":"thinking","thinking":"old thought"},
				{"type":"tool_use","id":"toolu_0","name":"search","input":{"q":"init"}}
			]},
			{"role":"user","content":[
				{"type":"tool_result","tool_use_id":"toolu_0","content":"init result"}
			]}
		],
		"stream": false
	}`

	// 1. Non-stream Anthropic Messages.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(payload))
	rt.HandleAnthropicMessages(rec, req, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("non-stream /v1/messages status=%d body=%s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	gotCC := lastCCReq
	mu.Unlock()
	if gotCC.Params.System != "Be concise." || gotCC.Params.ReasoningEffort != "medium" {
		t.Fatalf("cc system=%q reasoning=%q", gotCC.Params.System, gotCC.Params.ReasoningEffort)
	}

	var anthResp struct {
		Type       string `json:"type"`
		Role       string `json:"role"`
		StopReason string `json:"stop_reason"`
		Content    []struct {
			Type     string         `json:"type"`
			Text     string         `json:"text"`
			Thinking string         `json:"thinking"`
			ID       string         `json:"id"`
			Name     string         `json:"name"`
			Input    map[string]any `json:"input"`
		} `json:"content"`
		Usage struct {
			InputTokens              int `json:"input_tokens"`
			OutputTokens             int `json:"output_tokens"`
			CacheReadInputTokens     int `json:"cache_read_input_tokens"`
			CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &anthResp); err != nil {
		t.Fatalf("decode anthropic response: %v", err)
	}
	if anthResp.Type != "message" || anthResp.Role != "assistant" || anthResp.StopReason != "tool_use" {
		t.Fatalf("unexpected anthropic envelope: %+v", anthResp)
	}
	if len(anthResp.Content) != 3 || anthResp.Content[0].Type != "thinking" || anthResp.Content[1].Type != "text" || anthResp.Content[2].Type != "tool_use" {
		t.Fatalf("unexpected anthropic content blocks: %+v", anthResp.Content)
	}
	if anthResp.Content[2].ID != "toolu_1" || anthResp.Content[2].Name != "search" || anthResp.Content[2].Input["q"] != "go" {
		t.Fatalf("unexpected tool_use block: %+v", anthResp.Content[2])
	}
	if anthResp.Usage.InputTokens != 90 || anthResp.Usage.OutputTokens != 30 || anthResp.Usage.CacheReadInputTokens != 20 || anthResp.Usage.CacheCreationInputTokens != 10 {
		t.Fatalf("unexpected anthropic usage: %+v", anthResp.Usage)
	}

	// 2. Streaming Anthropic Messages.
	streamPayload := strings.Replace(payload, `"stream": false`, `"stream": true`, 1)
	rec = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(streamPayload))
	rt.HandleAnthropicMessages(rec, req, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("stream /v1/messages status=%d body=%s", rec.Code, rec.Body.String())
	}
	bodyStr := rec.Body.String()
	for _, wantEvt := range []string{
		"event: message_start",
		"event: content_block_start",
		"event: content_block_delta",
		`"thinking_delta"`,
		`"text_delta"`,
		`"input_json_delta"`,
		"event: content_block_stop",
		"event: message_delta",
		`"stop_reason":"tool_use"`,
		"event: message_stop",
	} {
		if !strings.Contains(bodyStr, wantEvt) {
			t.Fatalf("anthropic SSE missing %q:\n%s", wantEvt, bodyStr)
		}
	}
	if got := rt.UsageSnapshot().TotalRequests; got != 2 {
		t.Fatalf("TotalRequests = %d, want 2", got)
	}
}

func TestProtocolBridgeErrorEnvelopesAndFailClosed(t *testing.T) {
	// Upstream drops stream before sending finish.
	incompleteSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"text-delta\",\"delta\":\"cut off\"}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer incompleteSrv.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:       incompleteSrv.URL,
			Accounts:      []AccountConfig{{Name: "main", APIKey: "cc_err_key_1234", Enabled: boolPtr(true)}},
			ExcludeModels: []string{"blocked-"},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// 1. Anthropic 400/404/503/502 error envelopes must follow {"type":"error","error":{"type":...,"message":...}}.
	assertAnthropicErr := func(name string, status int, body string) {
		t.Helper()
		var env struct {
			Type  string `json:"type"`
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(body), &env); err != nil || env.Type != "error" || env.Error.Type == "" || env.Error.Message == "" {
			t.Fatalf("%s: expected Anthropic error envelope (status %d), got %s", name, status, body)
		}
	}

	// 400 bad body on /v1/messages
	rec := httptest.NewRecorder()
	rt.HandleAnthropicMessages(rec, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{}`)), AccountScope{})
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("400 status = %d", rec.Code)
	}
	assertAnthropicErr("400", rec.Code, rec.Body.String())

	// 404 excluded model on /v1/messages
	rec = httptest.NewRecorder()
	rt.HandleAnthropicMessages(rec, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"blocked-m","messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if rec.Code != http.StatusNotFound {
		t.Fatalf("404 status = %d", rec.Code)
	}
	assertAnthropicErr("404", rec.Code, rec.Body.String())

	// 503 AccountScope fail-closed on BOTH /v1/messages and /v1/responses
	badScope := AccountScope{Mode: "invalid-scope"}
	rec = httptest.NewRecorder()
	rt.HandleAnthropicMessages(rec, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"ok-m","messages":[{"role":"user","content":"hi"}]}`)), badScope)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("scoped /v1/messages status = %d, want 503", rec.Code)
	}
	assertAnthropicErr("503", rec.Code, rec.Body.String())

	rec = httptest.NewRecorder()
	rt.HandleResponses(rec, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"ok-m","input":"hi"}`)), badScope)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("scoped /v1/responses status = %d, want 503", rec.Code)
	}

	// 2. Non-stream missing finish -> 502 fail-closed on both endpoints.
	rec = httptest.NewRecorder()
	rt.HandleAnthropicMessages(rec, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"ok-m","messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("incomplete non-stream /v1/messages status = %d, want 502", rec.Code)
	}
	assertAnthropicErr("502", rec.Code, rec.Body.String())

	rec = httptest.NewRecorder()
	rt.HandleResponses(rec, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"ok-m","input":"hi"}`)), AccountScope{})
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("incomplete non-stream /v1/responses status = %d, want 502", rec.Code)
	}

	// 3. Stream missing finish -> fail-closed error event, NEVER completed/message_stop.
	rec = httptest.NewRecorder()
	rt.HandleAnthropicMessages(rec, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"ok-m","stream":true,"messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if !strings.Contains(rec.Body.String(), "event: error") || strings.Contains(rec.Body.String(), "event: message_stop") {
		t.Fatalf("incomplete anthropic stream must fail closed without message_stop:\n%s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	rt.HandleResponses(rec, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"ok-m","stream":true,"input":"hi"}`)), AccountScope{})
	if !strings.Contains(rec.Body.String(), "event: response.failed") || strings.Contains(rec.Body.String(), "event: response.completed") {
		t.Fatalf("incomplete responses stream must fail closed without response.completed:\n%s", rec.Body.String())
	}
}
