package protocol

import (
	"reflect"
	"testing"
)

func TestStripCompressionMarkers(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "plain text unchanged",
			in:   "Hello world [Note] [COMPRESSED] [COMPRESSED:single]",
			want: "Hello world [Note] [COMPRESSED] [COMPRESSED:single]",
		},
		{
			name: "standalone marker removed",
			in:   "[COMPRESSED:aging:fullSummary]",
			want: "",
		},
		{
			name: "marker with newline before text",
			in:   "[COMPRESSED:aging:fullSummary]\nChecking git status.",
			want: "Checking git status.",
		},
		{
			name: "multiple consecutive markers removed",
			in:   "[COMPRESSED:aging:fullSummary]\n[COMPRESSED:aging:prune_v2]\nReal answer",
			want: "Real answer",
		},
		{
			name: "marker inline between sentences",
			in:   "Before [COMPRESSED:aging:fullSummary] after",
			want: "Before after",
		},
		{
			name: "marker between lines",
			in:   "Line 1\n[COMPRESSED:aging:fullSummary]\nLine 2",
			want: "Line 1\nLine 2",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripCompressionMarkers(tc.in); got != tc.want {
				t.Fatalf("StripCompressionMarkers(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestStripLeadingCompressionMarkers(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "leading marker removed",
			in:   "[COMPRESSED:aging:fullSummary]\nTool output",
			want: "Tool output",
		},
		{
			name: "leading whitespace and multiple markers removed",
			in:   "  \n[COMPRESSED:aging:fullSummary]\n[COMPRESSED:tier:compact]\nBody",
			want: "Body",
		},
		{
			name: "mid-text marker preserved for tool or user history",
			in:   "User discussed [COMPRESSED:aging:fullSummary] in logs",
			want: "User discussed [COMPRESSED:aging:fullSummary] in logs",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := StripLeadingCompressionMarkers(tc.in); got != tc.want {
				t.Fatalf("StripLeadingCompressionMarkers(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestSanitizeCompressionMarkersChat(t *testing.T) {
	input := map[string]any{
		"model": "deepseek-v4.1-flash-free",
		"messages": []any{
			map[string]any{
				"role":    "user",
				"content": "[COMPRESSED:aging:fullSummary]\nOld user question",
			},
			map[string]any{
				"role":              "assistant",
				"content":           "[COMPRESSED:aging:fullSummary]\n",
				"reasoning_content": "[COMPRESSED:aging:fullSummary]\nThinking step",
				"tool_calls": []any{
					map[string]any{
						"id":   "call_1",
						"type": "function",
						"function": map[string]any{
							"name":      "read_file",
							"arguments": `{"path":"[COMPRESSED:aging:fullSummary]"}`,
						},
					},
				},
			},
			map[string]any{
				"role":         "tool",
				"tool_call_id": "call_1",
				"content":      "[COMPRESSED:aging:fullSummary]\nfile body",
			},
			map[string]any{
				"role":    "user",
				"content": "Why does the UI print [COMPRESSED:aging:fullSummary]?",
			},
		},
	}
	snapshot := deepCopyMapForTest(input)

	prepared, err := PrepareRequest(Chat, Chat, input, "https://opencode.ai/zen/v1/chat/completions")
	if err != nil {
		t.Fatalf("PrepareRequest failed: %v", err)
	}
	if !reflect.DeepEqual(input, snapshot) {
		t.Fatalf("PrepareRequest mutated caller input map")
	}

	msgs := prepared["messages"].([]any)
	if got := msgs[0].(map[string]any)["content"]; got != "Old user question" {
		t.Fatalf("historical user content = %q, want %q", got, "Old user question")
	}
	asst := msgs[1].(map[string]any)
	if got := asst["content"]; got != "" {
		t.Fatalf("assistant content = %q, want empty", got)
	}
	if got := asst["reasoning_content"]; got != "Thinking step" {
		t.Fatalf("assistant reasoning_content = %q, want %q", got, "Thinking step")
	}
	calls := asst["tool_calls"].([]any)
	if len(calls) != 1 {
		t.Fatalf("assistant tool_calls len = %d, want 1", len(calls))
	}
	args := calls[0].(map[string]any)["function"].(map[string]any)["arguments"]
	if args != `{"path":"[COMPRESSED:aging:fullSummary]"}` {
		t.Fatalf("tool_calls arguments modified: %q", args)
	}
	if got := msgs[2].(map[string]any)["content"]; got != "file body" {
		t.Fatalf("tool content = %q, want %q", got, "file body")
	}
	if got := msgs[3].(map[string]any)["content"]; got != "Why does the UI print [COMPRESSED:aging:fullSummary]?" {
		t.Fatalf("final user turn was modified: %q", got)
	}

	// Chat assistant message with array content containing only a compression marker + tool_calls
	// must normalize to empty string "" instead of empty array [] (which strict endpoints reject with 400).
	arrayInput := map[string]any{
		"model": "deepseek-v4.1-flash-free",
		"messages": []any{
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "text", "text": "[COMPRESSED:aging:fullSummary]"},
				},
				"tool_calls": []any{
					map[string]any{"id": "c1", "type": "function", "function": map[string]any{"name": "f", "arguments": "{}"}},
				},
			},
			map[string]any{"role": "tool", "tool_call_id": "c1", "content": "ok"},
			map[string]any{"role": "user", "content": "next"},
		},
	}
	arrayPrepared, err := PrepareRequest(Chat, Chat, arrayInput, "https://opencode.ai/zen/v1/chat/completions")
	if err != nil {
		t.Fatalf("PrepareRequest array failed: %v", err)
	}
	if got := arrayPrepared["messages"].([]any)[0].(map[string]any)["content"]; got != "" {
		t.Fatalf("emptied Chat assistant array content = %#v, want empty string", got)
	}
}

func TestSanitizeCompressionMarkersAnthropic(t *testing.T) {
	input := map[string]any{
		"model":      "deepseek-v4.1-flash-free",
		"max_tokens": 1024,
		"messages": []any{
			map[string]any{
				"role":    "user",
				"content": "[COMPRESSED:aging:fullSummary]\nEarlier prompt",
			},
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "thinking", "thinking": "keep thought"},
					map[string]any{"type": "text", "text": "[COMPRESSED:aging:fullSummary]"},
					map[string]any{"type": "tool_use", "id": "tu_1", "name": "bash", "input": map[string]any{"cmd": "ls"}},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "tool_result", "tool_use_id": "tu_1", "content": "[COMPRESSED:aging:fullSummary]\nok"},
				},
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": "[COMPRESSED:aging:fullSummary] in my screenshot"},
				},
			},
		},
	}

	prepared, err := PrepareRequest(Anthropic, Anthropic, input, "https://opencode.ai/zen/v1/messages")
	if err != nil {
		t.Fatalf("PrepareRequest failed: %v", err)
	}
	msgs := prepared["messages"].([]any)
	if got := msgs[0].(map[string]any)["content"]; got != "Earlier prompt" {
		t.Fatalf("historical user content = %q, want %q", got, "Earlier prompt")
	}
	asstBlocks := msgs[1].(map[string]any)["content"].([]any)
	if len(asstBlocks) != 2 {
		t.Fatalf("assistant blocks len = %d, want 2 (empty text block dropped): %#v", len(asstBlocks), asstBlocks)
	}
	if asstBlocks[0].(map[string]any)["type"] != "thinking" || asstBlocks[1].(map[string]any)["type"] != "tool_use" {
		t.Fatalf("unexpected remaining assistant blocks: %#v", asstBlocks)
	}
	toolRes := msgs[2].(map[string]any)["content"].([]any)[0].(map[string]any)["content"]
	if toolRes != "ok" {
		t.Fatalf("tool_result content = %q, want %q", toolRes, "ok")
	}
	finalText := msgs[3].(map[string]any)["content"].([]any)[0].(map[string]any)["text"]
	if finalText != "[COMPRESSED:aging:fullSummary] in my screenshot" {
		t.Fatalf("final user turn modified: %q", finalText)
	}
}

func TestSanitizeCompressionMarkersResponses(t *testing.T) {
	input := map[string]any{
		"model": "deepseek-v4.1-flash-free",
		"input": []any{
			map[string]any{
				"type":    "message",
				"role":    "user",
				"content": "[COMPRESSED:aging:fullSummary]\nFirst prompt",
			},
			map[string]any{
				"type": "message",
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "output_text", "text": "[COMPRESSED:aging:fullSummary]"},
				},
			},
			map[string]any{
				"type":      "function_call",
				"call_id":   "fc_1",
				"name":      "check",
				"arguments": `{}`,
			},
			map[string]any{
				"type":    "function_call_output",
				"call_id": "fc_1",
				"output":  "[COMPRESSED:aging:fullSummary]\ndone",
			},
			map[string]any{
				"type": "message",
				"role": "user",
				"content": []any{
					map[string]any{"type": "input_text", "text": "[COMPRESSED:aging:fullSummary] keep final"},
				},
			},
		},
	}

	prepared, err := PrepareRequest(Responses, Responses, input, "https://opencode.ai/zen/v1/responses")
	if err != nil {
		t.Fatalf("PrepareRequest failed: %v", err)
	}
	items := prepared["input"].([]any)
	// Empty assistant message stripped completely when sibling function_call exists.
	if len(items) != 4 {
		t.Fatalf("Responses input len = %d, want 4: %#v", len(items), items)
	}
	if got := items[0].(map[string]any)["content"]; got != "First prompt" {
		t.Fatalf("historical user content = %q, want %q", got, "First prompt")
	}
	if got := items[1].(map[string]any)["type"]; got != "function_call" {
		t.Fatalf("items[1].type = %q, want function_call", got)
	}
	if got := items[2].(map[string]any)["output"]; got != "done" {
		t.Fatalf("function_call_output = %q, want %q", got, "done")
	}
	finalText := items[3].(map[string]any)["content"].([]any)[0].(map[string]any)["text"]
	if finalText != "[COMPRESSED:aging:fullSummary] keep final" {
		t.Fatalf("final user input modified: %q", finalText)
	}
}

func deepCopyMapForTest(m map[string]any) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = deepCopyValueForTest(v)
	}
	return out
}

func deepCopyValueForTest(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return deepCopyMapForTest(typed)
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = deepCopyValueForTest(item)
		}
		return out
	default:
		return typed
	}
}

func TestSanitizeAnthropicDropsEmptiedAssistantAndOmitsEmptyTextBlocks(t *testing.T) {
	input := map[string]any{
		"model":      "deepseek-v4.1-flash-free",
		"max_tokens": 1024,
		"messages": []any{
			map[string]any{
				"role":    "user",
				"content": "First prompt",
			},
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "text", "text": "[COMPRESSED:aging:fullSummary]"},
				},
			},
			map[string]any{
				"role":    "assistant",
				"content": "[COMPRESSED:aging:fullSummary]\n",
			},
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": "Latest prompt"},
				},
			},
		},
	}

	prepared, err := PrepareRequest(Anthropic, Anthropic, input, "https://opencode.ai/zen/v1/messages")
	if err != nil {
		t.Fatalf("PrepareRequest failed: %v", err)
	}
	msgs, ok := prepared["messages"].([]any)
	if !ok {
		t.Fatalf("messages missing or wrong type: %T", prepared["messages"])
	}
	if len(msgs) != 2 {
		t.Fatalf("messages len = %d, want 2 (emptied assistant messages dropped): %#v", len(msgs), msgs)
	}
	if got := msgs[0].(map[string]any)["role"]; got != "user" {
		t.Fatalf("msgs[0].role = %v, want user", got)
	}
	if got := msgs[1].(map[string]any)["role"]; got != "user" {
		t.Fatalf("msgs[1].role = %v, want user", got)
	}

	// Single-message edge case: never re-append an empty text:"" block.
	single := map[string]any{
		"model":      "deepseek-v4.1-flash-free",
		"max_tokens": 1024,
		"messages": []any{
			map[string]any{
				"role": "assistant",
				"content": []any{
					map[string]any{"type": "text", "text": "[COMPRESSED:aging:fullSummary]"},
				},
			},
		},
	}
	preparedSingle, err := PrepareRequest(Anthropic, Anthropic, single, "https://opencode.ai/zen/v1/messages")
	if err != nil {
		t.Fatalf("PrepareRequest single failed: %v", err)
	}
	singleMsg := preparedSingle["messages"].([]any)[0].(map[string]any)
	if blocks, ok := singleMsg["content"].([]any); ok {
		for _, raw := range blocks {
			if b, _ := raw.(map[string]any); b != nil && b["type"] == "text" && b["text"] == "" {
				t.Fatalf("unexpected empty text block kept in assistant content: %#v", blocks)
			}
		}
	}
}
