package freekit

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestTruncateToolOutputLeavesSmallInputUntouched(t *testing.T) {
	in := "small tool result"
	if got := TruncateToolOutput(in, 1024); got != in {
		t.Fatalf("TruncateToolOutput changed a small input: %q", got)
	}
}

func TestTruncateToolOutputKeepsHeadAndTail(t *testing.T) {
	const marker = "MIDDLE_UNIQUE_TOKEN"
	in := strings.Repeat("H", 10_000) + marker + strings.Repeat("T", 10_000)
	out := TruncateToolOutput(in, 8192)

	if len(out) > 8192 {
		t.Fatalf("len(out) = %d, want <= 8192", len(out))
	}
	if !strings.HasPrefix(out, "HHHH") {
		t.Fatal("head was not preserved")
	}
	if !strings.HasSuffix(out, "TTTT") {
		t.Fatal("tail was not preserved")
	}
	if !strings.Contains(out, "truncated") {
		t.Fatal("truncation marker missing")
	}
	if strings.Contains(out, marker) {
		t.Fatal("the middle of the payload should have been dropped")
	}
	if !utf8.ValidString(out) {
		t.Fatal("truncation produced invalid UTF-8")
	}
}

func TestTruncateToolOutputDoesNotSplitRunes(t *testing.T) {
	in := strings.Repeat("日本語テキスト", 20_000)
	out := TruncateToolOutput(in, 4096)
	if !utf8.ValidString(out) {
		t.Fatal("multibyte rune split by truncation")
	}
	if len(out) > 4096 {
		t.Fatalf("len(out) = %d, want <= 4096", len(out))
	}
}

func TestTruncateToolMessagesOnlyTouchesToolRole(t *testing.T) {
	huge := strings.Repeat("x", 200<<10)
	messages := []ChatMessage{
		{Role: "user", Content: TextContent(huge)},
		{Role: "tool", Content: TextContent(huge), ToolCallID: "call_1"},
		{Role: "assistant", Content: TextContent(huge)},
	}
	TruncateToolMessages(messages, 4096)

	if got, _ := messages[0].Content.TextValue(); len(got) != len(huge) {
		t.Fatalf("user message was truncated to %d bytes", len(got))
	}
	if got, _ := messages[2].Content.TextValue(); len(got) != len(huge) {
		t.Fatalf("assistant message was truncated to %d bytes", len(got))
	}
	toolText, _ := messages[1].Content.TextValue()
	if len(toolText) > 4096 {
		t.Fatalf("tool message = %d bytes, want <= 4096", len(toolText))
	}
	if !strings.Contains(toolText, "truncated") {
		t.Fatal("tool message lost its truncation marker")
	}
}

func TestTruncateToolMessagesHandlesPartsContent(t *testing.T) {
	huge := strings.Repeat("y", 200<<10)
	messages := []ChatMessage{{
		Role: "tool",
		Content: PartsContent(
			ContentPart{Type: "text", Text: huge},
			ContentPart{Type: "image_url", Text: "keep-me"},
		),
	}}
	TruncateToolMessages(messages, 4096)
	parts := messages[0].Content.PartsValue()
	if len(parts) != 2 {
		t.Fatalf("parts = %d, want 2", len(parts))
	}
	if len(parts[0].Text) > 4096 {
		t.Fatalf("text part = %d bytes, want <= 4096", len(parts[0].Text))
	}
	if parts[1].Text != "keep-me" {
		t.Fatalf("non-text part mutated: %q", parts[1].Text)
	}
}
