package app

import "testing"

func sanitizeToolChoiceFixture(choice map[string]any) SanitizeResult {
	return SanitizeChatBody(map[string]any{
		"model":    "test",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
		"tools": []any{map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":       "mcp/read:v1",
				"parameters": map[string]any{"type": "object"},
			},
		}},
		"tool_choice": choice,
	}, SanitizeOptions{})
}

func TestSanitizeToolChoiceTracksRenamedTool(t *testing.T) {
	result := sanitizeToolChoiceFixture(map[string]any{
		"type":     "function",
		"function": map[string]any{"name": "mcp/read:v1"},
	})
	tools, ok := result.Body["tools"].([]any)
	if !ok || len(tools) != 1 {
		t.Fatalf("tools = %#v", result.Body["tools"])
	}
	safe := stringVal(extractToolFunction(tools[0])["name"])
	if safe == "mcp/read:v1" || !validToolNameRe.MatchString(safe) {
		t.Fatalf("tool was not renamed: %q", safe)
	}
	choice, ok := result.Body["tool_choice"].(map[string]any)
	if !ok {
		t.Fatalf("tool_choice = %#v", result.Body["tool_choice"])
	}
	fn, _ := choice["function"].(map[string]any)
	if stringVal(fn["name"]) != safe {
		t.Errorf("tool_choice still names %q while tools expose %q", stringVal(fn["name"]), safe)
	}
	if original := result.ToolAliases[safe]; original != "mcp/read:v1" {
		t.Errorf("alias map = %#v", result.ToolAliases)
	}
}

func TestSanitizeToolChoiceAcceptsFlatFunctionName(t *testing.T) {
	body := map[string]any{
		"model":    "test",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
		"tools": []any{map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":       "read",
				"parameters": map[string]any{"type": "object"},
			},
		}},
		"tool_choice": map[string]any{"type": "function", "name": "read"},
	}
	result := SanitizeChatBody(body, SanitizeOptions{})
	choice, ok := result.Body["tool_choice"].(map[string]any)
	if !ok {
		t.Fatalf("tool_choice = %#v, want forced function", result.Body["tool_choice"])
	}
	fn, _ := choice["function"].(map[string]any)
	if stringVal(fn["name"]) != "read" {
		t.Errorf("tool_choice = %#v", choice)
	}
	if result.Body["tools"] == nil {
		t.Error("tools were dropped")
	}
}

func TestSanitizeBackfillsAssistantReasoning(t *testing.T) {
	cases := []struct {
		name      string
		msg       map[string]any
		wantReas  any
		wantHasRC bool
	}{
		{
			name:      "moves reasoning_content when reasoning missing",
			msg:       map[string]any{"role": "assistant", "content": "ok", "reasoning_content": "step 1"},
			wantReas:  "step 1",
			wantHasRC: false,
		},
		{
			name:      "moves reasoning_content when reasoning empty string",
			msg:       map[string]any{"role": "assistant", "content": "ok", "reasoning": "", "reasoning_content": "step 2"},
			wantReas:  "step 2",
			wantHasRC: false,
		},
		{
			name:      "moves reasoning_content when reasoning null",
			msg:       map[string]any{"role": "assistant", "content": "ok", "reasoning": nil, "reasoning_content": "step 3"},
			wantReas:  "step 3",
			wantHasRC: false,
		},
		{
			name:      "preserves non-string non-null reasoning untouched",
			msg:       map[string]any{"role": "assistant", "content": "ok", "reasoning": 123, "reasoning_content": "step 4"},
			wantReas:  float64(123),
			wantHasRC: true,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			res := SanitizeChatBody(map[string]any{
				"model":    "claude-sonnet-4-6",
				"messages": []any{map[string]any{"role": "user", "content": "hi"}, tc.msg},
			}, SanitizeOptions{})
			msgs := res.Body["messages"].([]any)
			assistant := msgs[len(msgs)-1].(map[string]any)
			if got := assistant["reasoning"]; got != tc.wantReas {
				t.Fatalf("reasoning = %#v, want %#v", got, tc.wantReas)
			}
			_, hasRC := assistant["reasoning_content"]
			if hasRC != tc.wantHasRC {
				t.Fatalf("has reasoning_content = %v, want %v (msg=%#v)", hasRC, tc.wantHasRC, assistant)
			}
		})
	}
}

func TestSanitizeKimiEmptyHistoryCleanup(t *testing.T) {
	// Preserves tool_calls, function_call, and non-empty string reasoning; drops empty system/assistant and empty text blocks.
	res := SanitizeChatBody(map[string]any{
		"model": "kimi-k3.2-flash",
		"messages": []any{
			map[string]any{"role": "system", "content": ""},
			map[string]any{"role": "user", "content": []any{
				map[string]any{"type": "text", "text": ""},
				map[string]any{"type": "text", "text": "hello"},
			}},
			map[string]any{"role": "assistant", "content": ""},
			map[string]any{"role": "assistant", "content": "", "reasoning": 42},
			map[string]any{"role": "assistant", "content": "", "reasoning_content": "thinking"},
			map[string]any{"role": "assistant", "content": "", "function_call": map[string]any{"name": "ping", "arguments": "{}"}},
			map[string]any{"role": "assistant", "content": []any{}},
		},
	}, SanitizeOptions{})
	if res.EmptyHistory {
		t.Fatal("expected non-empty history")
	}
	msgs := res.Body["messages"].([]any)
	// Expected: injected system + user("hello") + assistant(reasoning:"thinking") + assistant(function_call) + assistant([])
	if len(msgs) != 5 {
		t.Fatalf("len(msgs) = %d, want 5; msgs=%#v", len(msgs), msgs)
	}
	userParts := msgs[1].(map[string]any)["content"].([]any)
	if len(userParts) != 1 || stringVal(userParts[0].(map[string]any)["text"]) != "hello" {
		t.Fatalf("expected empty text block stripped, got %#v", userParts)
	}
	if got := msgs[2].(map[string]any)["reasoning"]; got != "thinking" {
		t.Fatalf("expected reasoning-bearing assistant preserved & backfilled, got %#v", msgs[2])
	}

	// All-empty post-cleanup history must flag EmptyHistory instead of injecting blank prompt.
	emptyRes := SanitizeChatBody(map[string]any{
		"model": "kimi-k3.2-flash-preview",
		"messages": []any{
			map[string]any{"role": "system", "content": ""},
			map[string]any{"role": "assistant", "content": []any{map[string]any{"type": "text", "text": ""}}},
		},
	}, SanitizeOptions{})
	if !emptyRes.EmptyHistory {
		t.Fatalf("expected EmptyHistory=true for all-empty kimi history, got %#v", emptyRes.Body["messages"])
	}
}

func TestAdaptersOmitEmptyTextBlocksWithImages(t *testing.T) {
	respParts := convertResponsesInputContent([]any{
		map[string]any{"type": "input_text", "text": ""},
		"",
		map[string]any{"type": "input_image", "image_url": "https://example.com/a.png"},
		map[string]any{"type": "input_text", "text": "describe"},
	}).([]any)
	if len(respParts) != 2 {
		t.Fatalf("convertResponsesInputContent len = %d, want 2: %#v", len(respParts), respParts)
	}

	chat, _ := translateAnthropicToChat(map[string]any{
		"model": "claude-sonnet-4-6",
		"messages": []any{
			map[string]any{
				"role": "user",
				"content": []any{
					map[string]any{"type": "text", "text": ""},
					map[string]any{"type": "image", "source": map[string]any{"type": "url", "url": "https://example.com/b.png"}},
				},
			},
		},
	}, false)
	msgs := chat["messages"].([]any)
	contentParts, ok := msgs[0].(map[string]any)["content"].([]any)
	if !ok || len(contentParts) != 1 || stringVal(contentParts[0].(map[string]any)["type"]) != "image_url" {
		t.Fatalf("anthropic empty text block was not omitted: %#v", msgs[0])
	}
}

func TestQuotaRejectsNonFiniteAndMalformedNumbers(t *testing.T) {
	if n, ok := firstNumberField(map[string]any{"Remain": "NaN"}, []string{"Remain"}); ok {
		t.Fatalf("expected NaN rejected, got %v", n)
	}
	if n, ok := firstNumberField(map[string]any{"Remain": "Inf"}, []string{"Remain"}); ok {
		t.Fatalf("expected Inf rejected, got %v", n)
	}
	if _, valid, present := firstPresentNumberField(map[string]any{"Used": "bad"}, []string{"Used"}); !present || valid {
		t.Fatalf("expected present=true valid=false for malformed Used, got present=%v valid=%v", present, valid)
	}
	if _, valid, present := firstPresentNumberField(map[string]any{"Used": "12.5"}, []string{"Used"}); !present || !valid {
		t.Fatalf("expected present=true valid=true for valid Used, got present=%v valid=%v", present, valid)
	}
}
