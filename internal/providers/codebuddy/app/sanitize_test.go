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
