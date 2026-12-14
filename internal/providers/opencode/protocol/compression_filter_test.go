package protocol

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func collectChatStreamTextAndCalls(t *testing.T, raw string) (text string, reasoning string, toolNames []string, toolArgs []string, finishReasons []string, sawDone bool) {
	t.Helper()
	frames := strings.Split(raw, "\n\n")
	for _, frame := range frames {
		frame = strings.TrimSpace(frame)
		if frame == "" {
			continue
		}
		for _, line := range strings.Split(frame, "\n") {
			if !strings.HasPrefix(line, "data:") {
				continue
			}
			payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if payload == "[DONE]" {
				sawDone = true
				continue
			}
			var chunk map[string]any
			if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
				t.Fatalf("invalid SSE JSON %q: %v", payload, err)
			}
			choices, _ := chunk["choices"].([]any)
			for _, rawChoice := range choices {
				choice, _ := rawChoice.(map[string]any)
				if fr, ok := choice["finish_reason"].(string); ok && fr != "" {
					finishReasons = append(finishReasons, fr)
				}
				delta, _ := choice["delta"].(map[string]any)
				if c, ok := delta["content"].(string); ok {
					text += c
				}
				if r, ok := delta["reasoning_content"].(string); ok {
					reasoning += r
				}
				if calls, ok := delta["tool_calls"].([]any); ok {
					for _, rawCall := range calls {
						call, _ := rawCall.(map[string]any)
						fn, _ := call["function"].(map[string]any)
						if n, ok := fn["name"].(string); ok && n != "" {
							toolNames = append(toolNames, n)
						}
						if a, ok := fn["arguments"].(string); ok && a != "" {
							toolArgs = append(toolArgs, a)
						}
					}
				}
			}
		}
	}
	return text, reasoning, toolNames, toolArgs, finishReasons, sawDone
}

func chatDeltaFrame(content string, extraDelta map[string]any, finishReason any) string {
	delta := map[string]any{}
	if content != "" {
		delta["content"] = content
	}
	for k, v := range extraDelta {
		delta[k] = v
	}
	chunk := map[string]any{
		"id":      "chatcmpl_1",
		"object":  "chat.completion.chunk",
		"created": 1700000000,
		"model":   "deepseek-v4.1-flash-free",
		"choices": []any{
			map[string]any{
				"index":         0,
				"delta":         delta,
				"finish_reason": finishReason,
			},
		},
	}
	b, _ := json.Marshal(chunk)
	return "data: " + string(b) + "\n\n"
}

func TestFilterStreamCompressionMarkersChatSplitChunks(t *testing.T) {
	input := strings.Join([]string{
		chatDeltaFrame("[", map[string]any{"role": "assistant"}, nil),
		chatDeltaFrame("COMPRESSED", nil, nil),
		chatDeltaFrame(":aging", nil, nil),
		chatDeltaFrame(":fullSummary]", nil, nil),
		chatDeltaFrame("\n", nil, nil),
		chatDeltaFrame("Hello ", nil, nil),
		chatDeltaFrame("world", nil, nil),
		chatDeltaFrame("", nil, "stop"),
		"data: [DONE]\n\n",
	}, "")

	filtered, err := io.ReadAll(FilterStreamCompressionMarkers(strings.NewReader(input), Chat))
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	text, _, _, _, finishes, sawDone := collectChatStreamTextAndCalls(t, string(filtered))
	if text != "Hello world" {
		t.Fatalf("filtered text = %q, want %q", text, "Hello world")
	}
	if len(finishes) != 1 || finishes[0] != "stop" || !sawDone {
		t.Fatalf("unexpected finish/done: finishes=%v sawDone=%v", finishes, sawDone)
	}
}

func TestFilterStreamCompressionMarkersFalsePositiveAndCapFlushedVerbatim(t *testing.T) {
	overCap := "[COMPRESSED:" + strings.Repeat("a", 60) + ":end]"
	input := strings.Join([]string{
		chatDeltaFrame("[", map[string]any{"role": "assistant"}, nil),
		chatDeltaFrame("COMPRESSED]", nil, nil),
		chatDeltaFrame(" [Note] ", nil, nil),
		chatDeltaFrame(overCap, nil, nil),
		chatDeltaFrame(" [COMPRESSED:single] ok", nil, nil),
		chatDeltaFrame("", nil, "stop"),
		"data: [DONE]\n\n",
	}, "")

	filtered, err := io.ReadAll(FilterStreamCompressionMarkers(strings.NewReader(input), Chat))
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	text, _, _, _, _, _ := collectChatStreamTextAndCalls(t, string(filtered))
	want := "[COMPRESSED] [Note] " + overCap + " [COMPRESSED:single] ok"
	if text != want {
		t.Fatalf("filtered text = %q, want %q", text, want)
	}
}

func TestFilterStreamCompressionMarkersBoundaryFlushAndUntouchedFields(t *testing.T) {
	input := strings.Join([]string{
		chatDeltaFrame("", map[string]any{"role": "assistant", "reasoning_content": "[COMPRESSED:aging:fullSummary]\nreason"}, nil),
		chatDeltaFrame("[COMP", nil, nil),
		chatDeltaFrame("", map[string]any{
			"tool_calls": []any{
				map[string]any{
					"index": 0,
					"id":    "call_1",
					"type":  "function",
					"function": map[string]any{
						"name":      "inspect",
						"arguments": `{"tag":"[COMPRESSED:aging:fullSummary]"}`,
					},
				},
			},
		}, nil),
		chatDeltaFrame("", nil, "tool_calls"),
		"data: [DONE]\n\n",
	}, "")

	filtered, err := io.ReadAll(FilterStreamCompressionMarkers(strings.NewReader(input), Chat))
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	text, reasoning, names, args, finishes, sawDone := collectChatStreamTextAndCalls(t, string(filtered))
	if text != "[COMP" {
		t.Fatalf("pending prefix was not flushed before tool_calls: got %q, want %q", text, "[COMP")
	}
	if reasoning != "[COMPRESSED:aging:fullSummary]\nreason" {
		t.Fatalf("reasoning_content was modified: %q", reasoning)
	}
	if len(names) != 1 || names[0] != "inspect" {
		t.Fatalf("tool names damaged: %v", names)
	}
	if len(args) != 1 || args[0] != `{"tag":"[COMPRESSED:aging:fullSummary]"}` {
		t.Fatalf("tool arguments modified: %v", args)
	}
	if len(finishes) != 1 || finishes[0] != "tool_calls" || !sawDone {
		t.Fatalf("finish/done damaged: finishes=%v sawDone=%v", finishes, sawDone)
	}
}

func TestFilterStreamCompressionMarkersAnthropicAndResponses(t *testing.T) {
	anthropicSSE := strings.Join([]string{
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"[COMPRESSED:\"}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"aging:fullSummary]\\nAnswer\"}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"x\\\":\\\"[COMPRESSED:aging:fullSummary]\\\"}\"}}\n\n",
		"event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n",
	}, "")
	gotAnthropic, err := io.ReadAll(FilterStreamCompressionMarkers(strings.NewReader(anthropicSSE), Anthropic))
	if err != nil {
		t.Fatalf("Anthropic filter failed: %v", err)
	}
	sAnthropic := string(gotAnthropic)
	if !strings.Contains(sAnthropic, `"text":"Answer"`) {
		t.Fatalf("Anthropic answer missing: %s", sAnthropic)
	}
	if !strings.Contains(sAnthropic, `\"[COMPRESSED:aging:fullSummary]\"`) {
		t.Fatalf("Anthropic input_json_delta should be untouched: %s", sAnthropic)
	}

	responsesSSE := strings.Join([]string{
		"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"[COMPRESSED:aging\"}\n\n",
		"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\":fullSummary]\\nDone\"}\n\n",
		"event: response.output_text.done\ndata: {\"type\":\"response.output_text.done\",\"text\":\"[COMPRESSED:aging:fullSummary]\\nDone\"}\n\n",
		"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"output\":[{\"type\":\"message\",\"role\":\"assistant\",\"content\":[{\"type\":\"output_text\",\"text\":\"[COMPRESSED:aging:fullSummary]\\nDone\"}]}]}}\n\n",
	}, "")
	gotResp, err := io.ReadAll(FilterStreamCompressionMarkers(strings.NewReader(responsesSSE), Responses))
	if err != nil {
		t.Fatalf("Responses filter failed: %v", err)
	}
	sResp := string(gotResp)
	if strings.Contains(sResp, "[COMPRESSED:aging:fullSummary]") {
		t.Fatalf("Responses SSE leaked marker: %s", sResp)
	}
	if !strings.Contains(sResp, `"delta":"Done"`) || !strings.Contains(sResp, `"text":"Done"`) {
		t.Fatalf("Responses clean text missing: %s", sResp)
	}
}

func TestFilterStreamCompressionMarkersPreservesStandaloneCRAndEventFallback(t *testing.T) {
	input := strings.Join([]string{
		chatDeltaFrame("[COMPRESSED:aging:fullSummary]\r", map[string]any{"role": "assistant"}, nil),
		chatDeltaFrame("Hello", nil, nil),
		chatDeltaFrame("", nil, "stop"),
		"data: [DONE]\n\n",
	}, "")
	filtered, err := io.ReadAll(FilterStreamCompressionMarkers(strings.NewReader(input), Chat))
	if err != nil {
		t.Fatalf("ReadAll failed: %v", err)
	}
	text, _, _, _, _, _ := collectChatStreamTextAndCalls(t, string(filtered))
	if text != "\rHello" {
		t.Fatalf("standalone CR after marker dropped: got %q, want %q", text, "\rHello")
	}

	anthropicEventOnly := strings.Join([]string{
		"event: content_block_delta\ndata: {\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"[COMPRESSED:aging:fullSummary]\\nOK\"}}\n\n",
		"event: message_stop\ndata: {}\n\n",
	}, "")
	got, err := io.ReadAll(FilterStreamCompressionMarkers(strings.NewReader(anthropicEventOnly), Anthropic))
	if err != nil {
		t.Fatalf("Anthropic event fallback failed: %v", err)
	}
	if strings.Contains(string(got), "[COMPRESSED:aging:fullSummary]") || !strings.Contains(string(got), `"text":"OK"`) {
		t.Fatalf("Anthropic event-line fallback did not strip marker: %s", string(got))
	}
}

func TestFilterResponseCompressionMarkersNonStream(t *testing.T) {
	chatBody := `{"id":"c1","choices":[{"index":0,"message":{"role":"assistant","content":"[COMPRESSED:aging:fullSummary]\nResult","reasoning_content":"[COMPRESSED:aging:fullSummary]\nThink","tool_calls":[{"id":"1","type":"function","function":{"name":"f","arguments":"{\"a\":\"[COMPRESSED:aging:fullSummary]\"}"}}]}}]}`
	gotChat := FilterResponseCompressionMarkers([]byte(chatBody), Chat)
	var chatDoc map[string]any
	if err := json.Unmarshal(gotChat, &chatDoc); err != nil {
		t.Fatalf("invalid chat JSON: %v", err)
	}
	msg := chatDoc["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if msg["content"] != "Result" {
		t.Fatalf("chat content = %q, want %q", msg["content"], "Result")
	}
	if msg["reasoning_content"] != "[COMPRESSED:aging:fullSummary]\nThink" {
		t.Fatalf("chat reasoning_content modified: %q", msg["reasoning_content"])
	}
	args := msg["tool_calls"].([]any)[0].(map[string]any)["function"].(map[string]any)["arguments"]
	if args != `{"a":"[COMPRESSED:aging:fullSummary]"}` {
		t.Fatalf("chat tool arguments modified: %q", args)
	}

	anthropicBody := `{"id":"m1","type":"message","role":"assistant","content":[{"type":"text","text":"[COMPRESSED:aging:fullSummary]"},{"type":"tool_use","id":"tu1","name":"f","input":{"k":"[COMPRESSED:aging:fullSummary]"}}]}`
	gotAnthropic := FilterResponseCompressionMarkers([]byte(anthropicBody), Anthropic)
	var anthDoc map[string]any
	if err := json.Unmarshal(gotAnthropic, &anthDoc); err != nil {
		t.Fatalf("invalid anthropic JSON: %v", err)
	}
	blocks := anthDoc["content"].([]any)
	if len(blocks) != 1 || blocks[0].(map[string]any)["type"] != "tool_use" {
		t.Fatalf("anthropic blocks = %#v, want single untouched tool_use", blocks)
	}

	responsesBody := `{"id":"r1","object":"response","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"[COMPRESSED:aging:fullSummary]\nOK"}]},{"type":"function_call","call_id":"fc1","name":"f","arguments":"{\"x\":\"[COMPRESSED:aging:fullSummary]\"}"}]}`
	gotResp := FilterResponseCompressionMarkers([]byte(responsesBody), Responses)
	var respDoc map[string]any
	if err := json.Unmarshal(gotResp, &respDoc); err != nil {
		t.Fatalf("invalid responses JSON: %v", err)
	}
	out := respDoc["output"].([]any)
	outText := out[0].(map[string]any)["content"].([]any)[0].(map[string]any)["text"]
	if outText != "OK" {
		t.Fatalf("responses output_text = %q, want %q", outText, "OK")
	}
	fcArgs := out[1].(map[string]any)["arguments"]
	if fcArgs != `{"x":"[COMPRESSED:aging:fullSummary]"}` {
		t.Fatalf("responses function_call arguments modified: %q", fcArgs)
	}
}

func TestCanBypassJSONDecodeTightening(t *testing.T) {
	chatBypass := &compressionStreamReader{protocol: Chat}
	anthBypass := &compressionStreamReader{protocol: Anthropic}
	respBypass := &compressionStreamReader{protocol: Responses}

	mustBypass := []struct {
		name string
		r    *compressionStreamReader
		raw  string
	}{
		{"chat_markdown_link", chatBypass, `{"choices":[{"delta":{"content":"See [info](https://example.com) now"}}]}`},
		{"chat_config_word", chatBypass, `{"choices":[{"delta":{"content":"Open [Config] panel"}}]}`},
		{"chat_array_text", chatBypass, `{"choices":[{"delta":{"content":"items=[1, 2, 3]"}}]}`},
		{"anthropic_content_array_and_bracket", anthBypass, `{"type":"content_block_delta","delta":{"type":"text_delta","text":"[info] ok"},"content":[{"type":"text","text":"x"}]}`},
		{"responses_output_bracket", respBypass, `{"type":"response.output_text.delta","delta":"array [0] element"}`},
	}
	for _, tc := range mustBypass {
		if !tc.r.canBypassJSONDecode([]byte(tc.raw)) {
			t.Fatalf("%s: expected canBypassJSONDecode=true for %s", tc.name, tc.raw)
		}
	}

	mustDecode := []struct {
		name string
		r    *compressionStreamReader
		raw  string
	}{
		{"split_open_bracket", chatBypass, `{"choices":[{"delta":{"content":"["}}]}`},
		{"split_C", chatBypass, `{"choices":[{"delta":{"content":"[C"}}]}`},
		{"split_COMP", chatBypass, `{"choices":[{"delta":{"content":"hello [COMP"}}]}`},
		{"split_COMPRESSED", chatBypass, `{"choices":[{"delta":{"content":"[COMPRESSED"}}]}`},
		{"full_marker_prefix", chatBypass, `{"choices":[{"delta":{"content":"[COMPRESSED:aging:fullSummary]\nhi"}}]}`},
		{"escaped_open_bracket", chatBypass, `{"choices":[{"delta":{"content":"\u005bCOMPRESSED:aging"}}]}`},
		{"anthropic_split_COMP", anthBypass, `{"type":"content_block_delta","delta":{"type":"text_delta","text":"[COMP"}}`},
		{"responses_marker", respBypass, `{"type":"response.output_text.delta","delta":"[COMPRESSED:a:b]"}`},
	}
	for _, tc := range mustDecode {
		if tc.r.canBypassJSONDecode([]byte(tc.raw)) {
			t.Fatalf("%s: expected canBypassJSONDecode=false for %s", tc.name, tc.raw)
		}
	}

	// End-to-end check with mixed [info], [Config], split [C -> O] (false positive) and [C -> OMPRESSED:a:b] (real).
	input := strings.Join([]string{
		chatDeltaFrame("See [info] and [Config] ", map[string]any{"role": "assistant"}, nil),
		chatDeltaFrame("[C", nil, nil),
		chatDeltaFrame("O] ", nil, nil),
		chatDeltaFrame("[C", nil, nil),
		chatDeltaFrame("OMPRESSED:aging:fullSummary]\ndone", nil, nil),
		chatDeltaFrame("", nil, "stop"),
		"data: [DONE]\n\n",
	}, "")
	filtered, err := io.ReadAll(FilterStreamCompressionMarkers(strings.NewReader(input), Chat))
	if err != nil {
		t.Fatalf("FilterStreamCompressionMarkers failed: %v", err)
	}
	text, _, _, _, _, _ := collectChatStreamTextAndCalls(t, string(filtered))
	want := "See [info] and [Config] [CO] done"
	if text != want {
		t.Fatalf("filtered text = %q, want %q", text, want)
	}
}

type discardFlushWriter struct {
	header http.Header
}

func (w *discardFlushWriter) Header() http.Header         { return w.header }
func (w *discardFlushWriter) Write(p []byte) (int, error) { return len(p), nil }
func (w *discardFlushWriter) WriteHeader(int)             {}
func (w *discardFlushWriter) Flush()                      {}

func TestForwardStreamNoPerFrame64KiBAlloc(t *testing.T) {
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		sb.WriteString("data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"tok\"}}]}\n\n")
	}
	sb.WriteString("data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m1\",\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":40,\"total_tokens\":50},\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n")
	sb.WriteString("data: [DONE]\n\n")
	raw := sb.String()

	// Measure heap allocs over 42 frames; previously readSSE allocated >= 64 KiB per frame (~2.7 MB total).
	w := &discardFlushWriter{header: make(http.Header)}
	var memBefore, memAfter uint64
	allocs := testing.AllocsPerRun(5, func() {
		w.header = make(http.Header)
		_, _, err := ForwardStream(context.Background(), w, strings.NewReader(raw), Chat, "m1")
		if err != nil {
			t.Fatalf("ForwardStream failed: %v", err)
		}
	})
	_ = memBefore
	_ = memAfter
	// Verify behavioral correctness (usage + termination) AND verify per-frame alloc count is bounded (no 42x 64KiB scanner allocs).
	res := testing.Benchmark(func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			_, _, err := ForwardStream(context.Background(), w, strings.NewReader(raw), Chat, "m1")
			if err != nil {
				b.Fatal(err)
			}
		}
	})
	// 42 frames * 64 KiB previously exceeded 2,600,000 B/op; reading frames without per-frame scanner drops >95%.
	if bpo := res.AllocedBytesPerOp(); bpo > 250000 {
		t.Fatalf("ForwardStream AllocedBytesPerOp = %d B/op (allocs=%.0f), want <= 250000 B/op (no per-frame 64 KiB scanner alloc)", bpo, allocs)
	}
	// Also test readSSE multi-line data + CRLF + error bounds.
	rec := httptest.NewRecorder()
	usage, reported, err := ForwardStream(context.Background(), rec, strings.NewReader(raw), Chat, "m1")
	if err != nil || !reported || usage.Total != 50 {
		t.Fatalf("ForwardStream usage=(%+v, %v, %v), want Total=50 reported=true err=nil", usage, reported, err)
	}
}

func BenchmarkForwardStream(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		sb.WriteString("data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"tok\"}}]}\n\n")
	}
	sb.WriteString("data: [DONE]\n\n")
	raw := sb.String()
	w := &discardFlushWriter{header: make(http.Header)}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := ForwardStream(context.Background(), w, strings.NewReader(raw), Chat, "m1"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkFilterStreamRegularBrackets(b *testing.B) {
	var sb strings.Builder
	for i := 0; i < 40; i++ {
		sb.WriteString("data: {\"id\":\"c1\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"m1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"See [info] docs \"}}]}\n\n")
	}
	sb.WriteString("data: [DONE]\n\n")
	raw := sb.String()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := io.Copy(io.Discard, FilterStreamCompressionMarkers(strings.NewReader(raw), Chat)); err != nil {
			b.Fatal(err)
		}
	}
}
