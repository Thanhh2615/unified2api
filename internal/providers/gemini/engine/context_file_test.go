package engine

import (
	"strings"
	"testing"
	"unicode/utf8"
)

func TestPrepareContextFileKeepsToolAnchorAndLatestInline(t *testing.T) {
	origUpload := uploadBytesFn
	var uploaded []byte
	var uploadedName string
	uploadBytesFn = func(_ string, _ int, _ string, data []byte, name string, _ ...string) (string, error) {
		uploaded = append([]byte(nil), data...)
		uploadedName = name
		return "ref-123", nil
	}
	t.Cleanup(func() { uploadBytesFn = origUpload })

	tools := []map[string]interface{}{
		{
			"type": "function",
			"function": map[string]interface{}{
				"name":        "read_file",
				"description": "Read a file from disk",
				"parameters":  map[string]interface{}{"type": "object", "properties": map[string]interface{}{"path": map[string]interface{}{"type": "string"}}},
			},
		},
		{
			"type": "function",
			"function": map[string]interface{}{
				"name":        "run_command",
				"description": "Execute a shell command",
				"parameters":  map[string]interface{}{"type": "object", "properties": map[string]interface{}{"command": map[string]interface{}{"type": "string"}}},
			},
		},
	}

	msgs := []map[string]interface{}{
		{"role": "system", "content": "You are a coding agent working in D:\\repo."},
	}
	for i := 0; i < 600; i++ {
		msgs = append(msgs, map[string]interface{}{
			"role":    "user",
			"content": strings.Repeat("History filler line for context overflow test.\n", 20),
		})
	}
	msgs = append(msgs, map[string]interface{}{"role": "user", "content": "check rotation"})

	prompt, latest := messagesToPrompt(msgs, tools, nil)
	if len(prompt) <= 400000 {
		t.Fatalf("expected test prompt > 400KB, got %d", len(prompt))
	}

	inline, files, used, err := prepareContextFile(prompt, latest, 128000, "SID=abc", 0, "")
	if err != nil {
		t.Fatalf("prepareContextFile returned error: %v", err)
	}
	if !used || len(files) != 1 || uploadedName != contextFileName {
		t.Fatalf("expected single attachment %s, got used=%v files=%v name=%q", contextFileName, used, files, uploadedName)
	}
	if len(uploaded) > maxReadableContextFileBytes {
		t.Fatalf("uploaded %s size = %d, must be <= %d", contextFileName, len(uploaded), maxReadableContextFileBytes)
	}
	if !utf8.Valid(uploaded) {
		t.Fatal("uploaded attachment is not valid UTF-8")
	}
	uploadedText := string(uploaded)
	if !strings.Contains(uploadedText, "omitted") {
		t.Fatal("expected truncation marker in oversized attachment")
	}
	if !strings.Contains(uploadedText, "read_file") || !strings.Contains(uploadedText, "check rotation") {
		t.Fatal("expected head tool schema and tail latest message preserved in attachment")
	}
	if len(inline) > 128000 {
		t.Fatalf("inline prompt exceeds budget: %d > 128000", len(inline))
	}
	for _, want := range []string{"```tool_call", "read_file", "run_command", "check rotation", "message.txt"} {
		if !strings.Contains(inline, want) {
			t.Errorf("inline prompt missing %q:\n%s", want, inline)
		}
	}
}

func TestPrepareContextFileWithoutToolsTrimsToReadableLimit(t *testing.T) {
	origUpload := uploadBytesFn
	var uploaded []byte
	uploadBytesFn = func(_ string, _ int, _ string, data []byte, _ string, _ ...string) (string, error) {
		uploaded = append([]byte(nil), data...)
		return "ref-456", nil
	}
	t.Cleanup(func() { uploadBytesFn = origUpload })

	msgs := []map[string]interface{}{
		{"role": "system", "content": "System preamble here."},
		{"role": "user", "content": strings.Repeat("历史填充内容。\n", 20000)},
		{"role": "user", "content": "final question"},
	}
	prompt, latest := messagesToPrompt(msgs, nil, nil)
	inline, files, used, err := prepareContextFile(prompt, latest, 128000, "SID=abc", 0, "")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !used || len(files) != 1 {
		t.Fatalf("expected attachment used, got used=%v files=%v", used, files)
	}
	if len(uploaded) > maxReadableContextFileBytes {
		t.Fatalf("uploaded size %d > %d", len(uploaded), maxReadableContextFileBytes)
	}
	if !utf8.Valid(uploaded) {
		t.Fatal("trimmed UTF-8 attachment is invalid")
	}
	if !strings.Contains(inline, "final question") {
		t.Fatalf("inline prompt missing latest request: %s", inline)
	}
	if strings.Contains(inline, "```tool_call") {
		t.Fatalf("unexpected tool_call anchor when no tools were provided: %s", inline)
	}
}
