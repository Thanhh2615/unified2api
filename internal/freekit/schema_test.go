package freekit

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestNormalizeToolSchemaDropsBrokenPattern(t *testing.T) {
	in := json.RawMessage(`{"type":"string","pattern":"(","description":"x"}`)
	out := string(NormalizeToolSchema(in))
	if strings.Contains(out, `"pattern"`) {
		t.Fatalf("broken pattern survived: %s", out)
	}
	if !strings.Contains(out, `"description":"x"`) {
		t.Fatalf("unrelated field lost: %s", out)
	}
}

func TestNormalizeToolSchemaAddsObjectType(t *testing.T) {
	in := json.RawMessage(`{"properties":{"q":{"type":"string"}}}`)
	out := string(NormalizeToolSchema(in))
	if !strings.Contains(out, `"type":"object"`) {
		t.Fatalf("missing type:object: %s", out)
	}
}

func TestNormalizeToolSchemaDropsMetaKeys(t *testing.T) {
	in := json.RawMessage(`{"$schema":"http://json-schema.org/draft-07/schema#","type":"object","properties":{}}`)
	out := string(NormalizeToolSchema(in))
	if strings.Contains(out, "$schema") {
		t.Fatalf("$schema survived: %s", out)
	}
}

func TestNormalizeToolSchemaPrunesDanglingRequired(t *testing.T) {
	in := json.RawMessage(`{"type":"object","properties":{"a":{"type":"string"}},"required":["a","gone"]}`)
	out := string(NormalizeToolSchema(in))
	if strings.Contains(out, "gone") {
		t.Fatalf("dangling required survived: %s", out)
	}
	if !strings.Contains(out, `"a"`) {
		t.Fatalf("valid required removed: %s", out)
	}
}

func TestNormalizeToolSchemaLeavesCleanSchemaUntouched(t *testing.T) {
	in := json.RawMessage(`{"type":"object","properties":{"q":{"type":"string"}},"required":["q"]}`)
	got := NormalizeToolSchema(in)
	if string(got) != string(in) {
		t.Fatalf("clean schema rewritten:\n got %s\nwant %s", got, in)
	}
}

func TestNormalizeToolSchemaPassesThroughInvalidJSON(t *testing.T) {
	in := json.RawMessage(`{"type":`)
	if string(NormalizeToolSchema(in)) != string(in) {
		t.Fatal("invalid JSON should be returned as-is")
	}
}
