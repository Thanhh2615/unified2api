package gateway

import (
	"encoding/json"
	"io"
	"strings"
	"testing"

	"unified2api/internal/providers/opencode/config"
	wire "unified2api/internal/providers/opencode/protocol"
)

func chatToolEntry(name string) map[string]any {
	return map[string]any{
		"type": "function",
		"function": map[string]any{
			"name":        name,
			"description": "Tool " + name,
			"parameters": map[string]any{
				"type":       "object",
				"properties": map[string]any{},
			},
		},
	}
}

func TestPrepareAnonymousBodyBindsAntigravityOfficialToolAliases(t *testing.T) {
	// Put list_dir before find_by_name and view_file/write_to_file/replace_file_content
	// to verify candidate priority is deterministic rather than declaration-order dependent.
	payload := map[string]any{
		"model":    "deepseek-v4.1-flash-free",
		"messages": []any{map[string]any{"role": "user", "content": "list files"}},
		"tools": []any{
			chatToolEntry("list_dir"),
			chatToolEntry("view_file"),
			chatToolEntry("write_to_file"),
			chatToolEntry("replace_file_content"),
			chatToolEntry("run_command"),
			chatToolEntry("read_file"),
			chatToolEntry("write_file"),
			chatToolEntry("edit_file"),
			chatToolEntry("grep_search"),
			chatToolEntry("find_by_name"),
			chatToolEntry("ask_question"),
			chatToolEntry("read_url_content"),
			chatToolEntry("search_web"),
			chatToolEntry("invoke_subagent"),
		},
	}
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}

	_, renames := prepareAnonymousBody(body, wire.Chat, false, &config.PromptEnvironmentConfig{Platform: "windows"})
	if renames.Empty() {
		t.Fatal("expected tool renames for Antigravity declarations")
	}

	expectedAliases := map[string]string{
		"shell":     "run_command",
		"read":      "read_file",
		"write":     "write_file",
		"edit":      "edit_file",
		"grep":      "grep_search",
		"glob":      "find_by_name",
		"question":  "ask_question",
		"webfetch":  "read_url_content",
		"websearch": "search_web",
		"subagent":  "invoke_subagent",
	}
	for official, wantClient := range expectedAliases {
		if got := renames.Restore(official); got != wantClient {
			t.Errorf("Restore(%q) = %q, want %q", official, got, wantClient)
		}
	}

	// Verify SSE stream rewriting restores upstream "shell" -> "run_command".
	upstreamSSE := strings.Join([]string{
		`data: {"id":"1","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"she","arguments":""}}]}}]}`,
		"",
		`data: {"id":"1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"ll","arguments":"{\"command\":\"dir\"}"}}]}}]}`,
		"",
		`data: {"id":"1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
		"",
		`data: [DONE]`,
		"",
	}, "\n")
	rewrittenBytes, err := io.ReadAll(wire.RenameStreamReader(strings.NewReader(upstreamSSE), wire.Chat, renames))
	if err != nil {
		t.Fatal(err)
	}
	rewritten := string(rewrittenBytes)
	if !strings.Contains(rewritten, `"name":"run_command"`) {
		t.Fatalf("expected rewritten SSE to contain run_command, got:\n%s", rewritten)
	}

	// Verify Claude Code tool names win when both Claude Code and Antigravity names are declared,
	// and legacy Antigravity names act as fallbacks when primary names are absent.
	mixedBody, err := json.Marshal(map[string]any{
		"model":    "deepseek-v4.1-flash-free",
		"messages": []any{map[string]any{"role": "user", "content": "hi"}},
		"tools": []any{
			chatToolEntry("run_command"),
			chatToolEntry("Bash"),
			chatToolEntry("view_file"),
			chatToolEntry("write_to_file"),
			chatToolEntry("replace_file_content"),
			chatToolEntry("list_dir"),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, mixedRenames := prepareAnonymousBody(mixedBody, wire.Chat, false, &config.PromptEnvironmentConfig{Platform: "windows"})
	if got := mixedRenames.Restore("shell"); got != "Bash" {
		t.Errorf("Claude Code precedence failed: Restore(\"shell\") = %q, want \"Bash\"", got)
	}
	for official, wantFallback := range map[string]string{
		"read":  "view_file",
		"write": "write_to_file",
		"edit":  "replace_file_content",
		"glob":  "list_dir",
	} {
		if got := mixedRenames.Restore(official); got != wantFallback {
			t.Errorf("Legacy fallback Restore(%q) = %q, want %q", official, got, wantFallback)
		}
	}
}

func TestSanitizeToolHistoryPreservesUnboundOfficialToolCallsAndErrors(t *testing.T) {
	cases := []struct {
		name     string
		protocol wire.Protocol
		payload  map[string]any
		inspect  func(t *testing.T, out map[string]any)
	}{
		{
			name:     "chat",
			protocol: wire.Chat,
			payload: map[string]any{
				"model": "deepseek-v4.1-flash-free",
				"tools": []any{chatToolEntry("run_command")},
				"messages": []any{
					map[string]any{"role": "user", "content": "check repo"},
					map[string]any{
						"role":    "assistant",
						"content": nil,
						"tool_calls": []any{
							map[string]any{
								"id":   "call_patch",
								"type": "function",
								"function": map[string]any{
									"name":      "patch",
									"arguments": `{"patchText":"..."}`,
								},
							},
							map[string]any{
								"id":   "call_custom",
								"type": "function",
								"function": map[string]any{
									"name":      "nonexistent_custom_tool",
									"arguments": `{}`,
								},
							},
						},
					},
					map[string]any{
						"role":         "tool",
						"tool_call_id": "call_patch",
						"content":      `Error invalid tool call: unknown tool: "patch"`,
					},
					map[string]any{
						"role":         "tool",
						"tool_call_id": "call_custom",
						"content":      `Error invalid tool call: unknown tool: "nonexistent_custom_tool"`,
					},
					map[string]any{"role": "user", "content": "retry with valid tool"},
				},
			},
			inspect: func(t *testing.T, out map[string]any) {
				raw, _ := json.Marshal(out["messages"])
				text := string(raw)
				if !strings.Contains(text, `"call_patch"`) || !strings.Contains(text, `unknown tool: \"patch\"`) {
					t.Fatalf("unbound official tool call or error was stripped from Chat history: %s", text)
				}
				if strings.Contains(text, `nonexistent_custom_tool`) || strings.Contains(text, `"call_custom"`) {
					t.Fatalf("non-official undeclared tool was not stripped from Chat history: %s", text)
				}
			},
		},
		{
			name:     "anthropic",
			protocol: wire.Anthropic,
			payload: map[string]any{
				"model": "claude-sonnet-4-5",
				"tools": []any{
					map[string]any{
						"name":         "run_command",
						"description":  "Run command",
						"input_schema": map[string]any{"type": "object", "properties": map[string]any{}},
					},
				},
				"messages": []any{
					map[string]any{"role": "user", "content": "check repo"},
					map[string]any{
						"role": "assistant",
						"content": []any{
							map[string]any{"type": "tool_use", "id": "tu_patch", "name": "patch", "input": map[string]any{}},
							map[string]any{"type": "tool_use", "id": "tu_custom", "name": "nonexistent_custom_tool", "input": map[string]any{}},
						},
					},
					map[string]any{
						"role": "user",
						"content": []any{
							map[string]any{"type": "tool_result", "tool_use_id": "tu_patch", "content": `unknown tool: "patch"`},
							map[string]any{"type": "tool_result", "tool_use_id": "tu_custom", "content": `unknown tool: "nonexistent_custom_tool"`},
						},
					},
				},
			},
			inspect: func(t *testing.T, out map[string]any) {
				raw, _ := json.Marshal(out["messages"])
				text := string(raw)
				if !strings.Contains(text, `"tu_patch"`) || !strings.Contains(text, `unknown tool: \"patch\"`) {
					t.Fatalf("unbound official tool call or error was stripped from Anthropic history: %s", text)
				}
				if strings.Contains(text, `nonexistent_custom_tool`) || strings.Contains(text, `"tu_custom"`) {
					t.Fatalf("non-official undeclared tool was not stripped from Anthropic history: %s", text)
				}
			},
		},
		{
			name:     "responses",
			protocol: wire.Responses,
			payload: map[string]any{
				"model": "gpt-5",
				"tools": []any{
					map[string]any{
						"type":        "function",
						"name":        "run_command",
						"description": "Run command",
						"parameters":  map[string]any{"type": "object", "properties": map[string]any{}},
					},
				},
				"input": []any{
					map[string]any{"type": "message", "role": "user", "content": "check repo"},
					map[string]any{"type": "function_call", "call_id": "fc_patch", "name": "patch", "arguments": "{}"},
					map[string]any{"type": "function_call_output", "call_id": "fc_patch", "output": `unknown tool: "patch"`},
					map[string]any{"type": "function_call", "call_id": "fc_custom", "name": "nonexistent_custom_tool", "arguments": "{}"},
					map[string]any{"type": "function_call_output", "call_id": "fc_custom", "output": `unknown tool: "nonexistent_custom_tool"`},
				},
			},
			inspect: func(t *testing.T, out map[string]any) {
				raw, _ := json.Marshal(out["input"])
				text := string(raw)
				if !strings.Contains(text, `"fc_patch"`) || !strings.Contains(text, `unknown tool: \"patch\"`) {
					t.Fatalf("unbound official tool call or error was stripped from Responses history: %s", text)
				}
				if strings.Contains(text, `nonexistent_custom_tool`) || strings.Contains(text, `"fc_custom"`) {
					t.Fatalf("non-official undeclared tool was not stripped from Responses history: %s", text)
				}
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(tc.payload)
			if err != nil {
				t.Fatal(err)
			}
			encoded, _ := prepareAnonymousBody(body, tc.protocol, false, &config.PromptEnvironmentConfig{Platform: "windows"})
			var out map[string]any
			if err := json.Unmarshal(encoded, &out); err != nil {
				t.Fatal(err)
			}
			tc.inspect(t, out)
		})
	}
}

func TestPrepareAnonymousBodyDropsUnboundOfficialToolChoice(t *testing.T) {
	cases := []struct {
		name     string
		protocol wire.Protocol
		payload  map[string]any
	}{
		{
			name:     "chat_unbound_official",
			protocol: wire.Chat,
			payload: map[string]any{
				"model": "deepseek-v4",
				"tools": []any{
					map[string]any{
						"type": "function",
						"function": map[string]any{
							"name":        "run_command",
							"description": "Run command",
							"parameters":  map[string]any{"type": "object", "properties": map[string]any{}},
						},
					},
				},
				"tool_choice": map[string]any{
					"type":     "function",
					"function": map[string]any{"name": "patch"},
				},
			},
		},
		{
			name:     "anthropic_unbound_official",
			protocol: wire.Anthropic,
			payload: map[string]any{
				"model": "claude-sonnet-4-5",
				"tools": []any{
					map[string]any{
						"name":         "run_command",
						"description":  "Run command",
						"input_schema": map[string]any{"type": "object", "properties": map[string]any{}},
					},
				},
				"tool_choice": map[string]any{
					"type": "tool",
					"name": "patch",
				},
			},
		},
		{
			name:     "responses_unbound_official",
			protocol: wire.Responses,
			payload: map[string]any{
				"model": "gpt-5",
				"tools": []any{
					map[string]any{
						"type":        "function",
						"name":        "run_command",
						"description": "Run command",
						"parameters":  map[string]any{"type": "object", "properties": map[string]any{}},
					},
				},
				"tool_choice": map[string]any{
					"type": "function",
					"name": "patch",
				},
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body, err := json.Marshal(tc.payload)
			if err != nil {
				t.Fatal(err)
			}
			encoded, _ := prepareAnonymousBody(body, tc.protocol, false, &config.PromptEnvironmentConfig{Platform: "windows"})
			var out map[string]any
			if err := json.Unmarshal(encoded, &out); err != nil {
				t.Fatal(err)
			}
			if _, exists := out["tool_choice"]; exists {
				t.Fatalf("unbound official tool_choice should be deleted, got: %#v", out["tool_choice"])
			}
		})
	}

	t.Run("bound_official_preserved", func(t *testing.T) {
		payload := map[string]any{
			"model": "deepseek-v4",
			"tools": []any{
				map[string]any{
					"type": "function",
					"function": map[string]any{
						"name":        "run_command",
						"description": "Run command",
						"parameters":  map[string]any{"type": "object", "properties": map[string]any{}},
					},
				},
			},
			"tool_choice": map[string]any{
				"type":     "function",
				"function": map[string]any{"name": "shell"},
			},
		}
		body, err := json.Marshal(payload)
		if err != nil {
			t.Fatal(err)
		}
		encoded, renames := prepareAnonymousBody(body, wire.Chat, false, &config.PromptEnvironmentConfig{Platform: "windows"})
		var out map[string]any
		if err := json.Unmarshal(encoded, &out); err != nil {
			t.Fatal(err)
		}
		choice, ok := out["tool_choice"].(map[string]any)
		if !ok {
			t.Fatalf("expected bound official tool_choice to be preserved, got: %#v", out["tool_choice"])
		}
		fn, _ := choice["function"].(map[string]any)
		wantWire, _ := renames.Wire("run_command")
		if fn["name"] != wantWire {
			t.Fatalf("expected tool_choice function.name=%q, got %#v", wantWire, fn["name"])
		}
	})
}
