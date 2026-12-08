package protocol

import (
	"testing"
)

func TestPrepareRequestNormalizesProtobufSchemaTypes(t *testing.T) {
	input := map[string]any{
		"model": "deepseek-v4.1-flash-free",
		"messages": []any{
			map[string]any{"role": "user", "content": "hi"},
		},
		"tools": []any{
			map[string]any{
				"type": "function",
				"function": map[string]any{
					"name":        "run_command",
					"description": "Execute command",
					"parameters": map[string]any{
						"type": float64(6),
						"properties": map[string]any{
							"CommandLine": map[string]any{"type": float64(1)},
							"TimeoutSec":  map[string]any{"type": float64(2)},
							"WaitMs":      map[string]any{"type": float64(3)},
							"IsDaemon":    map[string]any{"type": float64(4)},
							"Items": map[string]any{
								"type":  float64(5),
								"items": map[string]any{"type": float64(1)},
							},
							"Unspecified": map[string]any{"type": float64(0)},
							"Nested": map[string]any{
								"anyOf": []any{
									map[string]any{"type": "OBJECT"},
									map[string]any{"type": []any{float64(3), "NULL"}},
								},
								"additionalProperties": map[string]any{"type": float64(4)},
							},
						},
					},
				},
			},
		},
	}

	assertNormalizedSchema := func(t *testing.T, schema map[string]any) {
		t.Helper()
		if got := schema["type"]; got != "object" {
			t.Fatalf("root schema type = %#v, want \"object\"", got)
		}
		props, _ := schema["properties"].(map[string]any)
		cases := map[string]string{
			"CommandLine": "string",
			"TimeoutSec":  "number",
			"WaitMs":      "integer",
			"IsDaemon":    "boolean",
		}
		for prop, want := range cases {
			node, _ := props[prop].(map[string]any)
			if got := node["type"]; got != want {
				t.Fatalf("property %s type = %#v, want %q", prop, got, want)
			}
		}
		itemsNode, _ := props["Items"].(map[string]any)
		if itemsNode["type"] != "array" {
			t.Fatalf("Items.type = %#v, want \"array\"", itemsNode["type"])
		}
		itemChild, _ := itemsNode["items"].(map[string]any)
		if itemChild["type"] != "string" {
			t.Fatalf("Items.items.type = %#v, want \"string\"", itemChild["type"])
		}
		unspec, _ := props["Unspecified"].(map[string]any)
		if _, exists := unspec["type"]; exists {
			t.Fatalf("Unspecified.type should be deleted, got %#v", unspec["type"])
		}
		nested, _ := props["Nested"].(map[string]any)
		anyOf, _ := nested["anyOf"].([]any)
		first, _ := anyOf[0].(map[string]any)
		if first["type"] != "object" {
			t.Fatalf("Nested.anyOf[0].type = %#v, want \"object\"", first["type"])
		}
		second, _ := anyOf[1].(map[string]any)
		pair, _ := second["type"].([]any)
		if len(pair) != 2 || pair[0] != "integer" || pair[1] != "null" {
			t.Fatalf("Nested.anyOf[1].type = %#v, want [integer null]", pair)
		}
		addProps, _ := nested["additionalProperties"].(map[string]any)
		if addProps["type"] != "boolean" {
			t.Fatalf("Nested.additionalProperties.type = %#v, want \"boolean\"", addProps["type"])
		}
	}

	t.Run("same protocol Chat", func(t *testing.T) {
		out, err := PrepareRequest(Chat, Chat, input, "https://opencode.ai/inference")
		if err != nil {
			t.Fatalf("PrepareRequest failed: %v", err)
		}
		tools := out["tools"].([]any)
		fn := tools[0].(map[string]any)["function"].(map[string]any)
		assertNormalizedSchema(t, fn["parameters"].(map[string]any))
		// Verify original input map was not mutated in place.
		origFn := input["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)
		if got := origFn["parameters"].(map[string]any)["type"]; got != float64(6) {
			t.Fatalf("input map mutated: got %#v, want 6", got)
		}
	})

	t.Run("cross protocol Responses", func(t *testing.T) {
		out, err := PrepareRequest(Chat, Responses, input, "https://opencode.ai/inference")
		if err != nil {
			t.Fatalf("PrepareRequest failed: %v", err)
		}
		tools := out["tools"].([]any)
		assertNormalizedSchema(t, tools[0].(map[string]any)["parameters"].(map[string]any))
	})

	t.Run("cross protocol Anthropic", func(t *testing.T) {
		out, err := PrepareRequest(Chat, Anthropic, input, "https://opencode.ai/zen")
		if err != nil {
			t.Fatalf("PrepareRequest failed: %v", err)
		}
		tools := out["tools"].([]any)
		assertNormalizedSchema(t, tools[0].(map[string]any)["input_schema"].(map[string]any))
	})
}
