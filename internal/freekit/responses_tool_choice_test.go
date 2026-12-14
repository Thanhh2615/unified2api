package freekit

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestDecodeResponsesRequestNormalizesForcedFunction(t *testing.T) {
	req, err := DecodeResponsesRequest([]byte(`{
		"model": "m",
		"input": "hi",
		"tools": [{"type":"function","name":"read","parameters":{"type":"object"}}],
		"tool_choice": {"type":"function","name":"read"}
	}`))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	var payload struct {
		ToolChoice json.RawMessage `json:"tool_choice"`
	}
	if err := json.Unmarshal(encoded, &payload); err != nil {
		t.Fatal(err)
	}
	var choice struct {
		Type     string          `json:"type"`
		Name     string          `json:"name"`
		Function json.RawMessage `json:"function"`
	}
	if err := json.Unmarshal(payload.ToolChoice, &choice); err != nil {
		t.Fatal(err)
	}
	var fn struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(choice.Function, &fn); err != nil || choice.Type != "function" || fn.Name != "read" || choice.Name != "" {
		t.Errorf("tool_choice was not converted to chat shape: %s", payload.ToolChoice)
	}
}

func TestDecodeResponsesRequestPreservesToolChoiceMode(t *testing.T) {
	req, err := DecodeResponsesRequest([]byte(`{
		"model": "m",
		"input": "hi",
		"tools": [{"type":"function","name":"read","parameters":{"type":"object"}}],
		"tool_choice": "required"
	}`))
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(req)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(encoded), `"tool_choice":"required"`) {
		t.Errorf("tool_choice mode changed: %s", encoded)
	}
}
