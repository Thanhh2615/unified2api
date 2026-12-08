package protocol

import (
	"encoding/json"
	"strings"
)

var protobufSchemaTypeNames = map[int]string{
	1: "string",
	2: "number",
	3: "integer",
	4: "boolean",
	5: "array",
	6: "object",
}

var (
	schemaMapKeywords    = []string{"properties", "patternProperties", "$defs", "definitions", "dependentSchemas", "dependencies"}
	schemaArrayKeywords  = []string{"allOf", "anyOf", "oneOf", "prefixItems"}
	schemaSingleKeywords = []string{
		"additionalProperties",
		"additionalItems",
		"unevaluatedProperties",
		"unevaluatedItems",
		"propertyNames",
		"contains",
		"not",
		"if",
		"then",
		"else",
		"contentSchema",
	}
)

// NormalizeToolSchema converts Gemini/Antigravity Protobuf Schema.Type enums
// (0..6) and uppercase schema types inside a JSON Schema object into lowercase
// standard JSON Schema type strings, mutating node in place and reporting
// whether any change occurred.
func NormalizeToolSchema(node any) bool {
	schema, ok := node.(map[string]any)
	if !ok {
		return false
	}
	changed := false
	if rawType, exists := schema["type"]; exists {
		normalized, drop, typeChanged := normalizeSchemaTypeValue(rawType)
		if drop {
			delete(schema, "type")
			changed = true
		} else if typeChanged {
			schema["type"] = normalized
			changed = true
		}
	}
	for _, keyword := range schemaMapKeywords {
		children, ok := schema[keyword].(map[string]any)
		if !ok {
			continue
		}
		for _, child := range children {
			if NormalizeToolSchema(child) {
				changed = true
			}
		}
	}
	for _, keyword := range schemaArrayKeywords {
		children, ok := schema[keyword].([]any)
		if !ok {
			continue
		}
		for _, child := range children {
			if NormalizeToolSchema(child) {
				changed = true
			}
		}
	}
	switch items := schema["items"].(type) {
	case []any:
		for _, item := range items {
			if NormalizeToolSchema(item) {
				changed = true
			}
		}
	case map[string]any:
		if NormalizeToolSchema(items) {
			changed = true
		}
	}
	for _, keyword := range schemaSingleKeywords {
		if NormalizeToolSchema(schema[keyword]) {
			changed = true
		}
	}
	return changed
}

func normalizeSchemaTypeValue(value any) (normalized any, drop bool, changed bool) {
	switch typed := value.(type) {
	case string:
		lower := strings.ToLower(strings.TrimSpace(typed))
		if lower == "" || lower == "type_unspecified" {
			return nil, true, true
		}
		return lower, false, lower != typed
	case []any:
		out := make([]any, 0, len(typed))
		sliceChanged := false
		for _, item := range typed {
			norm, dropItem, itemChanged := normalizeSchemaTypeValue(item)
			if dropItem {
				sliceChanged = true
				continue
			}
			if itemChanged {
				sliceChanged = true
			}
			out = append(out, norm)
		}
		if len(out) == 0 {
			return nil, true, true
		}
		if sliceChanged {
			return out, false, true
		}
		return typed, false, false
	default:
		code, isNum := schemaTypeInt(value)
		if !isNum {
			return value, false, false
		}
		if code == 0 {
			return nil, true, true
		}
		if name, ok := protobufSchemaTypeNames[code]; ok {
			return name, false, true
		}
		return value, false, false
	}
}

func schemaTypeInt(value any) (int, bool) {
	switch num := value.(type) {
	case int:
		return num, true
	case int64:
		return int(num), true
	case float64:
		n := int(num)
		return n, float64(n) == num
	case json.Number:
		if i, err := num.Int64(); err == nil {
			return int(i), true
		}
	}
	return 0, false
}

func normalizeRequestTools(protocol Protocol, body map[string]any) {
	for _, raw := range jsonutilSlice(body, "tools") {
		entry, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch protocol {
		case Chat:
			if fn, ok := entry["function"].(map[string]any); ok {
				NormalizeToolSchema(fn["parameters"])
			}
		case Responses:
			NormalizeToolSchema(entry["parameters"])
		case Anthropic:
			NormalizeToolSchema(entry["input_schema"])
		}
	}
	if protocol == Chat || protocol == Responses {
		for _, raw := range jsonutilSlice(body, "functions") {
			if fn, ok := raw.(map[string]any); ok {
				NormalizeToolSchema(fn["parameters"])
			}
		}
	}
}

func jsonutilSlice(container map[string]any, key string) []any {
	if container == nil {
		return nil
	}
	list, _ := container[key].([]any)
	return list
}
