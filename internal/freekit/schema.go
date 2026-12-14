package freekit

import (
	"encoding/json"
	"regexp"
)

// NormalizeToolSchema sanitizes a JSON Schema so that strict upstreams accept
// it. It drops unknown-but-rejected meta keys, forces "type":"object" when the
// schema declares properties, removes "required" names that no longer exist,
// and deletes any "pattern" that does not compile. Schemas that already parse
// cleanly are returned unchanged byte-for-byte only when no rewrite is needed.
func NormalizeToolSchema(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return raw
	}
	obj, ok := decoded.(map[string]any)
	if !ok {
		return raw
	}
	if !normalizeSchemaObject(obj) {
		return raw
	}
	out, err := json.Marshal(obj)
	if err != nil {
		return raw
	}
	return out
}

// normalizeSchemaObject mutates obj in place and reports whether it changed.
func normalizeSchemaObject(obj map[string]any) bool {
	changed := false
	for _, key := range []string{"$schema", "$id", "$comment", "additionalItems"} {
		if _, exists := obj[key]; exists {
			delete(obj, key)
			changed = true
		}
	}

	if props, hasProps := obj["properties"].(map[string]any); hasProps {
		if _, hasType := obj["type"]; !hasType {
			obj["type"] = "object"
			changed = true
		}
		for _, child := range props {
			if childObj, isObj := child.(map[string]any); isObj {
				if normalizeSchemaObject(childObj) {
					changed = true
				}
			}
		}
		if required, hasRequired := obj["required"].([]any); hasRequired {
			kept := make([]any, 0, len(required))
			for _, item := range required {
				name, isString := item.(string)
				if !isString {
					changed = true
					continue
				}
				if _, exists := props[name]; !exists {
					changed = true
					continue
				}
				kept = append(kept, item)
			}
			if len(kept) == 0 {
				delete(obj, "required")
				changed = true
			} else {
				obj["required"] = kept
			}
		}
	}

	switch items := obj["items"].(type) {
	case map[string]any:
		if normalizeSchemaObject(items) {
			changed = true
		}
	case []any:
		for _, item := range items {
			if childObj, isObj := item.(map[string]any); isObj {
				if normalizeSchemaObject(childObj) {
					changed = true
				}
			}
		}
	}

	for _, key := range []string{"anyOf", "oneOf", "allOf"} {
		branches, isArray := obj[key].([]any)
		if !isArray {
			continue
		}
		for _, branch := range branches {
			if childObj, isObj := branch.(map[string]any); isObj {
				if normalizeSchemaObject(childObj) {
					changed = true
				}
			}
		}
	}

	if pattern, isString := obj["pattern"].(string); isString {
		if _, err := regexp.Compile(pattern); err != nil {
			delete(obj, "pattern")
			changed = true
		}
	}
	return changed
}
