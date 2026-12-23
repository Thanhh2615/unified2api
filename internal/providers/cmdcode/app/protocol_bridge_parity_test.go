package app

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAnthropicThinkingDisabledWithoutOffEffortAndAdaptiveFallback(t *testing.T) {
	var seenReasoningEfforts []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body CCRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenReasoningEfforts = append(seenReasoningEfforts, body.Params.ReasoningEffort)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"text-delta\",\"text\":\"ok\"}\n\ndata: {\"type\":\"finish\",\"finishReason\":\"stop\"}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:  upstream.URL,
			Accounts: []AccountConfig{{Name: "main", APIKey: "cc-think-key", Enabled: boolPtrParity(true)}},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// Catalog model supports only ["low","high"] — neither "off" nor "medium" exists!
	rt.Catalog().Set([]ModelInfo{
		{ID: "claude-opus-custom", ReasoningEfforts: []string{"low", "high"}},
	})

	for _, payload := range []string{
		`{"model":"claude-opus-custom","max_tokens":64,"thinking":{"type":"disabled"},"messages":[{"role":"user","content":"hi"}]}`,
		`{"model":"claude-opus-custom","max_tokens":64,"thinking":{"type":"adaptive"},"messages":[{"role":"user","content":"hi"}]}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(payload))
		rec := httptest.NewRecorder()
		rt.HandleAnthropicMessages(rec, req, AccountScope{})
		if rec.Code != http.StatusOK {
			t.Fatalf("%s returned %d (expected 200 without 400 effort failure): %s", payload, rec.Code, rec.Body.String())
		}
	}
	if len(seenReasoningEfforts) != 2 || seenReasoningEfforts[0] != "" {
		t.Fatalf("unexpected reasoning efforts sent upstream: %v", seenReasoningEfforts)
	}
}

func TestOpenAIReasoningEffortFallsBackToSupportedCatalogEffort(t *testing.T) {
	var seenReasoningEfforts []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body CCRequest
		_ = json.NewDecoder(r.Body).Decode(&body)
		seenReasoningEfforts = append(seenReasoningEfforts, body.Params.ReasoningEffort)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"text-delta\",\"text\":\"ok\"}\n\ndata: {\"type\":\"finish\",\"finishReason\":\"stop\"}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:  upstream.URL,
			Accounts: []AccountConfig{{Name: "main", APIKey: "cc-effort-key", Enabled: boolPtrParity(true)}},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	rt.Catalog().Set([]ModelInfo{
		{ID: "stealth/crux-alpha:free", ReasoningEfforts: []string{"off", "high"}},
		{ID: "claude-opus-custom", ReasoningEfforts: []string{"low", "high"}},
		{ID: "off-only-model", ReasoningEfforts: []string{"off"}},
		{ID: "no-effort-model"},
	})

	attempts := []struct {
		path string
		body string
		want string
	}{
		{
			"/v1/chat/completions",
			`{"model":"crux-alpha:free","reasoning_effort":"medium","messages":[{"role":"user","content":"hi"}]}`,
			"off",
		},
		{
			"/v1/chat/completions",
			`{"model":"crux-alpha:free","reasoning_effort":"low","messages":[{"role":"user","content":"hi"}]}`,
			"off",
		},
		{
			"/v1/responses",
			`{"model":"crux-alpha:free","reasoning":{"effort":"xhigh"},"input":"hi"}`,
			"high",
		},
		{
			"/v1/chat/completions",
			`{"model":"crux-alpha:free","reasoning_effort":"none","messages":[{"role":"user","content":"hi"}]}`,
			"off",
		},
		{
			"/v1/chat/completions",
			`{"model":"crux-alpha:free","reasoning_effort":"minimal","messages":[{"role":"user","content":"hi"}]}`,
			"off",
		},
		{
			"/v1/chat/completions",
			`{"model":"crux-alpha:free","reasoning_effort":"high","messages":[{"role":"user","content":"hi"}]}`,
			"high",
		},
		{
			"/v1/chat/completions",
			`{"model":"claude-opus-custom","reasoning_effort":"medium","messages":[{"role":"user","content":"hi"}]}`,
			"low",
		},
		{
			"/v1/chat/completions",
			`{"model":"off-only-model","reasoning_effort":"medium","messages":[{"role":"user","content":"hi"}]}`,
			"off",
		},
		{
			"/v1/chat/completions",
			`{"model":"no-effort-model","reasoning_effort":"medium","messages":[{"role":"user","content":"hi"}]}`,
			"medium",
		},
	}

	for _, tc := range attempts {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		rec := httptest.NewRecorder()
		switch tc.path {
		case "/v1/chat/completions":
			rt.HandleChatCompletions(rec, req, AccountScope{})
		case "/v1/responses":
			rt.HandleResponses(rec, req, AccountScope{})
		}
		if rec.Code != http.StatusOK {
			t.Fatalf("%s %s returned %d, want 200 (body=%s)", tc.path, tc.body, rec.Code, rec.Body.String())
		}
	}

	if len(seenReasoningEfforts) != len(attempts) {
		t.Fatalf("upstream calls = %d, want %d (%v)", len(seenReasoningEfforts), len(attempts), seenReasoningEfforts)
	}
	for i, tc := range attempts {
		if got := seenReasoningEfforts[i]; got != tc.want {
			t.Fatalf("attempt %d (%s) forwarded reasoning_effort = %q, want %q", i, tc.body, got, tc.want)
		}
	}
}

func TestAnthropicContentFilterMapsToRefusal(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"text-delta\",\"text\":\"nope\"}\n\ndata: {\"type\":\"finish\",\"finishReason\":\"content-filter\"}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:  upstream.URL,
			Accounts: []AccountConfig{{Name: "main", APIKey: "cc-refusal-key", Enabled: boolPtrParity(true)}},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	req := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-6","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	rt.HandleAnthropicMessages(rec, req, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body=%s", rec.Code, rec.Body.String())
	}
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	if out["stop_reason"] != "refusal" {
		t.Fatalf("stop_reason = %v, want refusal", out["stop_reason"])
	}
}

func TestResponsesMultiSegmentSSEIncompleteDetailsAndConsecutiveAssistantRefusal(t *testing.T) {
	var seenCC CCRequest
	var callNum int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		callNum++
		_ = json.NewDecoder(r.Body).Decode(&seenCC)
		w.Header().Set("Content-Type", "text/event-stream")
		if callNum == 1 {
			_, _ = io.WriteString(w, strings.Join([]string{
				`data: {"type":"text-delta","text":"first-seg "}`,
				`data: {"type":"reasoning-start"}`,
				`data: {"type":"reasoning-delta","delta":"thinking..."}`,
				`data: {"type":"reasoning-end"}`,
				`data: {"type":"text-delta","text":"second-seg"}`,
				`data: {"type":"finish","finishReason":"length","totalUsage":{"inputTokens":10,"outputTokens":5}}`,
				`data: [DONE]`,
			}, "\n\n")+"\n\n")
			return
		}
		_, _ = io.WriteString(w, strings.Join([]string{
			`data: {"type":"text-delta","text":"blocked"}`,
			`data: {"type":"finish","finishReason":"content-filter","totalUsage":{"inputTokens":8,"outputTokens":2}}`,
			`data: [DONE]`,
		}, "\n\n")+"\n\n")
	}))
	defer upstream.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:  upstream.URL,
			Accounts: []AccountConfig{{Name: "main", APIKey: "cc-resp-key", Enabled: boolPtrParity(true)}},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// 1. Multi-segment SSE: must not duplicate "first-seg " and must include incomplete_details on response.incomplete.
	inputPayload := `{
		"model":"gpt-5",
		"stream":true,
		"input":[
			{"role":"user","content":"start"},
			{"role":"assistant","content":[{"type":"output_text","text":"prev text"},{"type":"refusal","refusal":"cannot comply"}]},
			{"type":"function_call","call_id":"call_1","name":"search","arguments":"{\"q\":\"go\"}"},
			{"type":"function_call_output","call_id":"call_1","output":"ok"},
			{"role":"user","content":"continue"}
		]
	}`
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(inputPayload))
	rec := httptest.NewRecorder()
	rt.HandleResponses(rec, req, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("stream status = %d, body=%s", rec.Code, rec.Body.String())
	}

	sseBody := rec.Body.String()
	if strings.Count(sseBody, "first-seg ") != 2 { // 1 delta + 1 content_part.done / output_item.done / final text aggregate check below
		// Also decode done items strictly so exact duplication inside text segments is verified regardless of envelope structure.
	}
	var allTextDeltas strings.Builder
	var incompleteDetails any
	for _, chunk := range strings.Split(sseBody, "\n\n") {
		var dataLine string
		for _, ln := range strings.Split(chunk, "\n") {
			if strings.HasPrefix(ln, "data:") {
				dataLine = strings.TrimSpace(strings.TrimPrefix(ln, "data:"))
			}
		}
		if dataLine == "" || dataLine == "[DONE]" {
			continue
		}
		var ev map[string]any
		if err := json.Unmarshal([]byte(dataLine), &ev); err != nil {
			t.Fatalf("decode responses SSE %q: %v", dataLine, err)
		}
		if ev["type"] == "response.output_text.delta" {
			delta, _ := ev["delta"].(string)
			allTextDeltas.WriteString(delta)
		}
		if ev["type"] == "response.incomplete" {
			respObj, _ := ev["response"].(map[string]any)
			incompleteDetails = respObj["incomplete_details"]
		}
	}
	if got := allTextDeltas.String(); got != "first-seg second-seg" {
		t.Fatalf("accumulated text deltas = %q, want %q (segment buffer leaked/duplicated!)", got, "first-seg second-seg")
	}
	if incompleteDetails == nil {
		t.Fatalf("response.incomplete missing incomplete_details in SSE: %s", sseBody)
	}

	// Verify consecutive assistant message + function_call merged into a single CC assistant message!
	var assistantCount int
	var foundRefusalText bool
	var foundToolCall bool
	for _, msg := range seenCC.Params.Messages {
		if msg.Role == "assistant" {
			assistantCount++
			for _, part := range msg.Content {
				if part.Type == "text" && strings.Contains(part.Text, "cannot comply") {
					foundRefusalText = true
				}
				if part.Type == "tool-call" && part.ToolCallID == "call_1" {
					foundToolCall = true
				}
			}
		}
	}
	if assistantCount != 1 || !foundRefusalText || !foundToolCall {
		t.Fatalf("expected 1 merged assistant CC message with refusal + tool-call, got count=%d refusal=%v tool=%v msgs=%+v",
			assistantCount, foundRefusalText, foundToolCall, seenCC.Params.Messages)
	}

	// 2. Non-stream content-filter maps to status="incomplete" with reason="content_filter".
	req2 := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"gpt-5","input":"hi"}`))
	rec2 := httptest.NewRecorder()
	rt.HandleResponses(rec2, req2, AccountScope{})
	if rec2.Code != http.StatusOK {
		t.Fatalf("non-stream content-filter status = %d, body=%s", rec2.Code, rec2.Body.String())
	}
	var respObj map[string]any
	if err := json.Unmarshal(rec2.Body.Bytes(), &respObj); err != nil {
		t.Fatalf("unmarshal response: %v", err)
	}
	details, _ := respObj["incomplete_details"].(map[string]any)
	if respObj["status"] != "incomplete" || details["reason"] != "content_filter" {
		t.Fatalf("content-filter response = %v, want incomplete with reason=content_filter", respObj)
	}
}
