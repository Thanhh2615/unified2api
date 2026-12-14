package freekit

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
)

func buildResponsesTranscript(pairs int) []json.RawMessage {
	items := make([]json.RawMessage, 0, pairs*2+1)
	items = append(items, json.RawMessage(`{"type":"message","role":"user","content":"start"}`))
	for i := 0; i < pairs; i++ {
		callID := fmt.Sprintf("call_%03d", i)
		items = append(items,
			json.RawMessage(fmt.Sprintf(`{"type":"function_call","call_id":%q,"name":"web_search","arguments":"{}"}`, callID)),
			json.RawMessage(fmt.Sprintf(`{"type":"function_call_output","call_id":%q,"output":"result-%03d"}`, callID, i)),
		)
	}
	return items
}

func TestProjectResponsesInputKeepsWindow(t *testing.T) {
	items := buildResponsesTranscript(25)
	got := ProjectResponsesInput(items, 20)
	if len(got) != 1+20*2 {
		t.Fatalf("len = %d, want %d", len(got), 1+20*2)
	}
	joined := ""
	for _, item := range got {
		joined += string(item)
	}
	if strings.Contains(joined, "call_000") {
		t.Fatal("oldest tool exchange survived")
	}
	if strings.Contains(joined, "call_004") {
		t.Fatal("an orphaned function_call survived")
	}
	if !strings.Contains(joined, "call_024") {
		t.Fatal("newest tool exchange was dropped")
	}
	if !strings.Contains(joined, `"role":"user"`) {
		t.Fatal("message item was dropped")
	}
}

func TestProjectResponsesInputLeavesSmallTranscriptUntouched(t *testing.T) {
	items := buildResponsesTranscript(3)
	got := ProjectResponsesInput(items, 20)
	if len(got) != len(items) {
		t.Fatalf("len = %d, want %d", len(got), len(items))
	}
	for i := range items {
		if string(got[i]) != string(items[i]) {
			t.Fatalf("item %d was rewritten", i)
		}
	}
}

func TestProjectResponsesInputDefaultWindow(t *testing.T) {
	items := buildResponsesTranscript(30)
	got := ProjectResponsesInput(items, 0)
	if len(got) != 1+defaultResponsesToolItemWindow*2 {
		t.Fatalf("len = %d, want %d", len(got), 1+defaultResponsesToolItemWindow*2)
	}
}

func TestDecodeResponsesRequestProjectsLargeTranscript(t *testing.T) {
	items := buildResponsesTranscript(25)
	body := map[string]any{
		"model": "gpt-5",
		"input": items,
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req, err := DecodeResponsesRequest(encoded)
	if err != nil {
		t.Fatalf("DecodeResponsesRequest: %v", err)
	}
	toolMessages := 0
	for _, m := range req.Messages {
		if m.Role == "tool" {
			toolMessages++
		}
	}
	if toolMessages != 20 {
		t.Fatalf("tool messages = %d, want 20", toolMessages)
	}
}
