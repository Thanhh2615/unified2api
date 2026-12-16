package compression

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestAdaptAndRestore_OpenAIChatDeveloperRole(t *testing.T) {
	body := `{
		"model": "gpt-5.4",
		"temperature": 0.2,
		"extra_provider_field": {"nested": 42},
		"messages": [
			{"role": "developer", "content": "You are a helpful coding assistant."},
			{"role": "user", "content": "Run tests please."},
			{
				"role": "assistant",
				"content": null,
				"tool_calls": [
					{
						"id": "call_bash_1",
						"type": "function",
						"function": {
							"name": "run_command",
							"arguments": "{\"command\":\"go test ./...\"}"
						}
					},
					{
						"id": "call_read_2",
						"type": "function",
						"function": {
							"name": "read_file",
							"arguments": "{\"path\":\"main.go\"}"
						}
					}
				]
			},
			{"role": "tool", "tool_call_id": "call_bash_1", "content": "PASS\nok  unified2api 0.42s"},
			{"role": "tool", "tool_call_id": "call_read_2", "content": "package main\nfunc main() {}"}
		]
	}`

	p, adapted, err := AdaptBody([]byte(body), ProtocolOpenAIChat)
	if err != nil {
		t.Fatalf("AdaptBody failed: %v", err)
	}
	if !adapted || p == nil {
		t.Fatalf("expected adapted=true and non-nil payload")
	}

	if len(p.Messages) != 5 {
		t.Fatalf("expected 5 messages, got %d", len(p.Messages))
	}

	// Verify developer role normalized to system while preserving OrigRole.
	devMsg := p.Messages[0]
	if devMsg.Role != "system" || devMsg.OrigRole != "developer" {
		t.Fatalf("expected Role=system OrigRole=developer, got Role=%q OrigRole=%q", devMsg.Role, devMsg.OrigRole)
	}
	if len(devMsg.Slots) != 1 || !devMsg.Slots[0].IsSystem || devMsg.Slots[0].OrigRole != "developer" {
		t.Fatalf("expected single system slot with OrigRole=developer, got %+v", devMsg.Slots)
	}

	// Verify tool_calls metadata extraction and linkage.
	bashMeta, ok := p.ToolMetaByCallID["call_bash_1"]
	if !ok {
		t.Fatalf("missing ToolMeta for call_bash_1")
	}
	if bashMeta.ToolName != "run_command" || bashMeta.Command != "go test ./..." || !bashMeta.IsShell {
		t.Fatalf("unexpected bash ToolMeta: %+v", bashMeta)
	}
	readMeta, ok := p.ToolMetaByCallID["call_read_2"]
	if !ok || readMeta.ToolName != "read_file" || readMeta.IsShell {
		t.Fatalf("unexpected read ToolMeta: %+v", readMeta)
	}

	toolSlot := p.Messages[3].Slots[0]
	if !toolSlot.IsToolResult || toolSlot.CallID != "call_bash_1" || toolSlot.ToolMeta == nil || !toolSlot.ToolMeta.IsShell {
		t.Fatalf("tool result slot missing linked shell ToolMeta: %+v", toolSlot)
	}

	// Mutate tool output and user message, append system instruction idempotently.
	toolSlot.Text = "PASS (0.42s)"
	p.Messages[1].Slots[0].Text = "Run tests."

	marker := "[Unified2API Output Styles]"
	if !p.AppendSystemInstruction(marker, marker+"\nBe concise.") {
		t.Fatalf("expected first AppendSystemInstruction to return true")
	}
	if p.AppendSystemInstruction(marker, marker+"\nBe concise.") {
		t.Fatalf("expected second AppendSystemInstruction with same marker to be idempotent (false)")
	}

	// Clone must be independent from original.
	cloned, err := p.Clone()
	if err != nil {
		t.Fatalf("Clone failed: %v", err)
	}
	cloned.Messages[1].Slots[0].Text = "MUTATED IN CLONE"
	if p.Messages[1].Slots[0].Text != "Run tests." {
		t.Fatalf("Clone mutation leaked into original payload")
	}

	// Token estimation works and is positive.
	if est := p.EstimateTokens(); est <= 0 {
		t.Fatalf("expected positive EstimateTokens, got %d", est)
	}

	restoredBytes, err := p.Restore()
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	var restored map[string]any
	if err := json.Unmarshal(restoredBytes, &restored); err != nil {
		t.Fatalf("restored JSON invalid: %v", err)
	}

	// Unknown provider fields preserved.
	extra, ok := restored["extra_provider_field"].(map[string]any)
	if !ok || extra["nested"] != float64(42) {
		t.Fatalf("extra_provider_field lost on restore: %#v", restored["extra_provider_field"])
	}

	msgs := restored["messages"].([]any)
	msg0 := msgs[0].(map[string]any)
	if msg0["role"] != "developer" {
		t.Fatalf("expected restored role to be developer, got %v", msg0["role"])
	}
	if !strings.Contains(msg0["content"].(string), marker) {
		t.Fatalf("expected appended system instruction in developer message, got %q", msg0["content"])
	}
	msg3 := msgs[3].(map[string]any)
	if msg3["content"] != "PASS (0.42s)" {
		t.Fatalf("expected mutated tool output, got %v", msg3["content"])
	}

	// Verify Chat payload with no system message prepends role:"system" at index 0,
	// and EstimateTokens skips base64 data URI strings.
	noSysBody := `{"model":"gpt-5.4","messages":[{"role":"user","content":"Hello"}]}`
	pNoSys, ok, err := AdaptBody([]byte(noSysBody), ProtocolOpenAIChat)
	if err != nil || !ok {
		t.Fatalf("AdaptBody no-system chat failed: ok=%v err=%v", ok, err)
	}
	if !pNoSys.AppendSystemInstruction("[M]", "[M] Short.") {
		t.Fatalf("expected AppendSystemInstruction to prepend system message")
	}
	if len(pNoSys.Messages) != 2 || pNoSys.Messages[0].Role != "system" || pNoSys.Messages[1].Index != 1 {
		t.Fatalf("expected prepended system message with updated indices, got %+v", pNoSys.Messages)
	}
	b64Body := `{"model":"gpt-5.4","messages":[{"role":"user","content":"data:image/png;base64,` + strings.Repeat("ABCD", 1000) + `"}]}`
	pB64, ok, err := AdaptBody([]byte(b64Body), ProtocolOpenAIChat)
	if err != nil || !ok {
		t.Fatalf("AdaptBody base64 failed: ok=%v err=%v", ok, err)
	}
	if est := pB64.EstimateTokens(); est > 16 {
		t.Fatalf("expected EstimateTokens to skip base64 payload (only framing), got %d", est)
	}
}

func TestAdaptAndRestore_AnthropicPreservesThinkingAndCache(t *testing.T) {
	base64Img := "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNk+M9QDwADhgGAWjR9awAAAABJRU5ErkJggg=="
	body := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 4096,
		"system": [
			{"type": "text", "text": "Cached system prefix.", "cache_control": {"type": "ephemeral"}},
			{"type": "text", "text": "Mutable system tail."}
		],
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "Inspect this image and run bash."},
					{"type": "image", "source": {"type": "base64", "media_type": "image/png", "data": "` + base64Img + `"}}
				]
			},
			{
				"role": "assistant",
				"content": [
					{"type": "thinking", "thinking": "Internal reasoning chain", "signature": "sig_abc123"},
					{"type": "redacted_thinking", "data": "opaque_blob_xyz"},
					{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": {"command": "ls -la"}}
				]
			},
			{
				"role": "user",
				"content": [
					{
						"type": "tool_result",
						"tool_use_id": "toolu_1",
						"cache_control": {"type": "ephemeral"},
						"content": "cached tool result do not mutate"
					},
					{
						"type": "tool_result",
						"tool_use_id": "toolu_2",
						"is_error": true,
						"content": [{"type": "text", "text": "exit status 1: fatal error"}]
					},
					{
						"type": "tool_result",
						"tool_use_id": "toolu_1",
						"content": [
							{"type": "text", "text": "sub-block cached", "cache_control": {"type": "ephemeral"}},
							{"type": "text", "text": "sub-block mutable output line 1\nline 2"}
						]
					}
				]
			},
			{
				"role": "assistant",
				"content": [
					{"type": "thinking", "thinking": "Second thought", "signature": "sig_def456"},
					{"type": "text", "text": "Original assistant reply."}
				]
			}
		]
	}`

	p, adapted, err := AdaptBody([]byte(body), ProtocolAnthropic)
	if err != nil {
		t.Fatalf("AdaptBody failed: %v", err)
	}
	if !adapted || p == nil {
		t.Fatalf("expected adapted=true")
	}
	if !p.HasCacheControl {
		t.Fatalf("expected HasCacheControl=true")
	}
	if !p.HasMedia {
		t.Fatalf("expected HasMedia=true for Anthropic image block")
	}

	// System slots: first is cached, second is uncached.
	if len(p.SystemSlots) != 2 {
		t.Fatalf("expected 2 system slots, got %d", len(p.SystemSlots))
	}
	if !p.SystemSlots[0].HasCacheControl || p.SystemSlots[1].HasCacheControl {
		t.Fatalf("unexpected cache flags on system slots: [0]=%v [1]=%v", p.SystemSlots[0].HasCacheControl, p.SystemSlots[1].HasCacheControl)
	}

	// ToolMeta from tool_use.
	tm, ok := p.ToolMetaByCallID["toolu_1"]
	if !ok || tm.ToolName != "Bash" || tm.Command != "ls -la" || !tm.IsShell {
		t.Fatalf("unexpected Anthropic ToolMeta: %+v", tm)
	}

	// Assistant message [1] has only thinking + redacted_thinking + tool_use -> zero text slots.
	if len(p.Messages[1].Slots) != 0 {
		t.Fatalf("expected 0 text slots in thinking+tool_use assistant message, got %d", len(p.Messages[1].Slots))
	}
	if !p.Messages[1].HasThinking || !p.Messages[1].HasToolUse {
		t.Fatalf("expected HasThinking and HasToolUse on message 1")
	}

	// ReplaceMessageTextSafely MUST refuse to prepend text ahead of thinking/redacted_thinking!
	if p.ReplaceMessageTextSafely(1, "should not be inserted") {
		t.Fatalf("ReplaceMessageTextSafely must return false for thinking-only message")
	}
	// ReplaceMessageTextSafely MUST refuse to prepend text ahead of tool_result-only user message!
	if p.ReplaceMessageTextSafely(2, "should not overwrite tool_results") {
		t.Fatalf("ReplaceMessageTextSafely must return false for tool_result-only message")
	}
	// ReplaceMessageTextSafely on message 3 (thinking + text) MUST update text in place after thinking!
	if !p.ReplaceMessageTextSafely(3, "Compressed reply.") {
		t.Fatalf("ReplaceMessageTextSafely should update existing text block after thinking")
	}

	// Check tool_result slot flags on message 2.
	if len(p.Messages[2].Slots) != 4 {
		t.Fatalf("expected 4 tool_result text slots in message 2, got %d", len(p.Messages[2].Slots))
	}
	if !p.Messages[2].Slots[0].HasCacheControl {
		t.Fatalf("expected slot 0 (outer cached tool_result) to have HasCacheControl=true")
	}
	if !p.Messages[2].Slots[1].IsToolError {
		t.Fatalf("expected slot 1 (is_error tool_result) to have IsToolError=true")
	}
	if !p.Messages[2].Slots[2].HasCacheControl {
		t.Fatalf("expected slot 2 (inner cached sub-block) to have HasCacheControl=true")
	}
	if p.Messages[2].Slots[3].HasCacheControl || p.Messages[2].Slots[3].IsToolError {
		t.Fatalf("expected slot 3 to be mutable non-error tool_result sub-block")
	}

	// MapTextSlots MUST skip cached blocks and is_error blocks.
	visited := 0
	p.MapTextSlots(false, func(s *TextSlot) {
		visited++
		if s.HasCacheControl {
			t.Errorf("MapTextSlots visited cached slot: %q", s.Text)
		}
		if s.IsToolError {
			t.Errorf("MapTextSlots visited error tool_result slot: %q", s.Text)
		}
		if s.Text == "sub-block mutable output line 1\nline 2" {
			s.Text = "compressed output"
		}
	})
	if visited == 0 {
		t.Fatalf("expected MapTextSlots to visit editable slots")
	}

	// AppendSystemInstruction MUST append to body.system array, NEVER insert role:"system" at messages[0].
	marker := "[Unified2API Output Styles]"
	if !p.AppendSystemInstruction(marker, marker+"\nConcise.") {
		t.Fatalf("expected AppendSystemInstruction to succeed on Anthropic payload")
	}
	if p.AppendSystemInstruction(marker, marker+"\nConcise.") {
		t.Fatalf("expected AppendSystemInstruction to be idempotent on Anthropic payload")
	}

	restoredBytes, err := p.Restore()
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	var restored map[string]any
	if err := json.Unmarshal(restoredBytes, &restored); err != nil {
		t.Fatalf("restored JSON invalid: %v", err)
	}

	// Verify body.system array preserved cached block + appended new instruction block.
	sysArr := restored["system"].([]any)
	if len(sysArr) != 3 {
		t.Fatalf("expected 3 system blocks after AppendSystemInstruction, got %d", len(sysArr))
	}
	sys0 := sysArr[0].(map[string]any)
	if sys0["text"] != "Cached system prefix." {
		t.Fatalf("cached system block was altered: %v", sys0)
	}
	if sysArr[2].(map[string]any)["text"] != marker+"\nConcise." {
		t.Fatalf("unexpected appended system block: %v", sysArr[2])
	}

	msgs := restored["messages"].([]any)
	if len(msgs) != 4 {
		t.Fatalf("expected 4 messages (no synthetic system message), got %d", len(msgs))
	}
	if msgs[0].(map[string]any)["role"] != "user" {
		t.Fatalf("messages[0] role must remain user, got %v", msgs[0].(map[string]any)["role"])
	}

	// Verify image block stayed intact.
	m0Content := msgs[0].(map[string]any)["content"].([]any)
	imgSource := m0Content[1].(map[string]any)["source"].(map[string]any)
	if imgSource["data"] != base64Img {
		t.Fatalf("image base64 data mutated")
	}

	// Verify thinking + signature + redacted_thinking + tool_use stayed byte-identical and first!
	m1Content := msgs[1].(map[string]any)["content"].([]any)
	if len(m1Content) != 3 {
		t.Fatalf("expected 3 blocks in assistant message 1, got %d", len(m1Content))
	}
	b0 := m1Content[0].(map[string]any)
	if b0["type"] != "thinking" || b0["thinking"] != "Internal reasoning chain" || b0["signature"] != "sig_abc123" {
		t.Fatalf("thinking block mutated: %#v", b0)
	}
	b1 := m1Content[1].(map[string]any)
	if b1["type"] != "redacted_thinking" || b1["data"] != "opaque_blob_xyz" {
		t.Fatalf("redacted_thinking block mutated: %#v", b1)
	}
	b2 := m1Content[2].(map[string]any)
	if b2["type"] != "tool_use" || b2["id"] != "toolu_1" {
		t.Fatalf("tool_use block mutated: %#v", b2)
	}

	// Verify message 2 tool_results preserved cached & error blocks while updating mutable sub-block.
	m2Content := msgs[2].(map[string]any)["content"].([]any)
	if m2Content[0].(map[string]any)["content"] != "cached tool result do not mutate" {
		t.Fatalf("cached tool_result mutated")
	}
	tr2Sub := m2Content[2].(map[string]any)["content"].([]any)
	if tr2Sub[0].(map[string]any)["text"] != "sub-block cached" {
		t.Fatalf("cached tool_result sub-block mutated")
	}
	if tr2Sub[1].(map[string]any)["text"] != "compressed output" {
		t.Fatalf("mutable tool_result sub-block not updated: %v", tr2Sub[1])
	}

	// Verify message 3 kept thinking FIRST and updated text SECOND.
	m3Content := msgs[3].(map[string]any)["content"].([]any)
	if m3Content[0].(map[string]any)["type"] != "thinking" || m3Content[0].(map[string]any)["signature"] != "sig_def456" {
		t.Fatalf("message 3 thinking block corrupted: %#v", m3Content[0])
	}
	if m3Content[1].(map[string]any)["text"] != "Compressed reply." {
		t.Fatalf("message 3 text block not updated: %#v", m3Content[1])
	}
}

func TestAdaptAndRestore_ResponsesCorrelatesCallIDAndRestores(t *testing.T) {
	body := `{
		"model": "gpt-5.4",
		"instructions": "Base instructions.",
		"input": [
			{"type": "message", "role": "developer", "content": [{"type": "input_text", "text": "Dev rule."}]},
			{"type": "message", "role": "user", "content": "Check repo state."},
			{"type": "reasoning", "id": "rs_1", "encrypted_content": "enc_secret_reasoning_payload"},
			{"type": "function_call", "call_id": "fc_1", "name": "exec_command", "arguments": "{\"cmd\":\"git status\"}"},
			{"type": "function_call_output", "call_id": "fc_1", "output": "On branch main\nnothing to commit"},
			{"type": "local_shell_call", "call_id": "ls_1", "action": {"type": "exec", "command": ["bash", "-lc", "npm test"]}},
			{"type": "local_shell_call_output", "call_id": "ls_1", "output": "PASS 12 tests"},
			{"type": "apply_patch_call", "call_id": "ap_1", "operation": {"type": "update_file", "path": "a.go"}},
			{"type": "apply_patch_call_output", "call_id": "ap_1", "output": "Updated a.go"},
			{"type": "custom_tool_call", "call_id": "ct_1", "name": "shell_runner", "input": "{\"command\":\"ls\"}"},
			{"type": "custom_tool_call_output", "call_id": "ct_1", "output": "{\"output\":\"file1.go\\nfile2.go\",\"metadata\":{\"exit_code\":0}}"},
			{"type": "function_call", "call_id": "fc_pending", "name": "read_file", "arguments": "{\"path\":\"README.md\"}"}
		]
	}`

	p, adapted, err := AdaptBody([]byte(body), ProtocolOpenAIResponses)
	if err != nil {
		t.Fatalf("AdaptBody failed: %v", err)
	}
	if !adapted || p == nil {
		t.Fatalf("expected adapted=true")
	}

	// Verify instructions captured as top-level system slot.
	if len(p.SystemSlots) != 1 || !p.SystemSlots[0].IsTopLevelSystem || p.SystemSlots[0].Text != "Base instructions." {
		t.Fatalf("unexpected SystemSlots: %+v", p.SystemSlots)
	}

	// Verify all 4 call types correlated into ToolMetaByCallID.
	fcMeta, ok := p.ToolMetaByCallID["fc_1"]
	if !ok || fcMeta.ToolName != "exec_command" || fcMeta.Command != "git status" || !fcMeta.IsShell {
		t.Fatalf("unexpected function_call ToolMeta: %+v", fcMeta)
	}
	lsMeta, ok := p.ToolMetaByCallID["ls_1"]
	if !ok || !lsMeta.IsShell || !strings.Contains(lsMeta.Command, "npm test") {
		t.Fatalf("unexpected local_shell_call ToolMeta: %+v", lsMeta)
	}
	apMeta, ok := p.ToolMetaByCallID["ap_1"]
	if !ok || apMeta.ToolName != "apply_patch" || apMeta.IsShell {
		t.Fatalf("unexpected apply_patch_call ToolMeta: %+v", apMeta)
	}
	ctMeta, ok := p.ToolMetaByCallID["ct_1"]
	if !ok || ctMeta.ToolName != "shell_runner" || !ctMeta.IsShell {
		t.Fatalf("unexpected custom_tool_call ToolMeta: %+v", ctMeta)
	}

	// Projected messages: dev, user, fc_1 output, ls_1 output, ap_1 output, ct_1 output = 6 messages.
	if len(p.Messages) != 6 {
		t.Fatalf("expected 6 projected messages, got %d", len(p.Messages))
	}
	if p.Messages[0].Role != "system" || p.Messages[0].OrigRole != "developer" {
		t.Fatalf("expected developer role normalized to system, got %+v", p.Messages[0])
	}

	// Verify custom_tool_call_output JSON wrapper was transparently unwrapped.
	ctSlot := p.Messages[5].Slots[0]
	if ctSlot.ResponseItemType != "custom_tool_call_output" || ctSlot.Text != "file1.go\nfile2.go" {
		t.Fatalf("expected unwrapped custom_tool_call_output text, got type=%q text=%q", ctSlot.ResponseItemType, ctSlot.Text)
	}
	if ctSlot.ToolMeta == nil || ctSlot.ToolMeta.CallID != "ct_1" {
		t.Fatalf("expected linked ToolMeta on custom_tool_call_output")
	}

	// Mutate custom_tool_call_output & local_shell_call_output; drop function_call_output (fc_1).
	ctSlot.Text = "file1.go, file2.go"
	p.Messages[3].Slots[0].Text = "PASS (12)"
	p.DropMessage(2) // drops fc_1 function_call_output

	// Append system instruction into Responses instructions.
	marker := "[Unified2API Output Styles]"
	if !p.AppendSystemInstruction(marker, marker+"\nShort.") {
		t.Fatalf("expected AppendSystemInstruction to succeed on Responses payload")
	}

	restoredBytes, err := p.Restore()
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}

	var restored map[string]any
	if err := json.Unmarshal(restoredBytes, &restored); err != nil {
		t.Fatalf("restored JSON invalid: %v", err)
	}

	if !strings.Contains(restored["instructions"].(string), marker) {
		t.Fatalf("expected appended instructions, got %q", restored["instructions"])
	}

	inputItems := restored["input"].([]any)
	// Original 12 items minus dropped fc_1 call + fc_1 output = 10 items!
	// Crucially, local_shell_call (ls_1), apply_patch_call (ap_1), custom_tool_call (ct_1),
	// reasoning (rs_1), and pending fc_pending MUST ALL SURVIVE (fixing OmniRoute bug #4).
	if len(inputItems) != 10 {
		t.Fatalf("expected 10 surviving input items, got %d: %s", len(inputItems), string(restoredBytes))
	}

	foundTypes := map[string]map[string]any{}
	for _, raw := range inputItems {
		item := raw.(map[string]any)
		key := item["type"].(string)
		if cid, ok := item["call_id"].(string); ok && cid != "" {
			key += ":" + cid
		}
		foundTypes[key] = item
	}

	if _, exists := foundTypes["function_call:fc_1"]; exists {
		t.Fatalf("expected dropped function_call:fc_1 to be pruned alongside its dropped output")
	}
	if _, exists := foundTypes["function_call_output:fc_1"]; exists {
		t.Fatalf("expected dropped function_call_output:fc_1 to be omitted")
	}
	for _, mustExist := range []string{
		"reasoning",
		"local_shell_call:ls_1",
		"local_shell_call_output:ls_1",
		"apply_patch_call:ap_1",
		"apply_patch_call_output:ap_1",
		"custom_tool_call:ct_1",
		"custom_tool_call_output:ct_1",
		"function_call:fc_pending",
	} {
		if _, ok := foundTypes[mustExist]; !ok {
			t.Fatalf("expected %q to survive restore, got keys %v", mustExist, foundTypes)
		}
	}

	// Verify reasoning encrypted_content intact.
	if foundTypes["reasoning"]["encrypted_content"] != "enc_secret_reasoning_payload" {
		t.Fatalf("reasoning encrypted_content mutated")
	}
	// Verify developer role preserved on first message item.
	if inputItems[0].(map[string]any)["role"] != "developer" {
		t.Fatalf("expected developer role restored on Responses message, got %v", inputItems[0])
	}
	// Verify local_shell_call_output updated.
	if foundTypes["local_shell_call_output:ls_1"]["output"] != "PASS (12)" {
		t.Fatalf("expected updated local_shell_call_output, got %v", foundTypes["local_shell_call_output:ls_1"]["output"])
	}
	// Verify custom_tool_call_output re-wrapped JSON string preserving metadata!
	ctOutStr, ok := foundTypes["custom_tool_call_output:ct_1"]["output"].(string)
	if !ok {
		t.Fatalf("expected custom_tool_call_output.output to remain JSON string, got %T", foundTypes["custom_tool_call_output:ct_1"]["output"])
	}
	var unwrapped map[string]any
	if err := json.Unmarshal([]byte(ctOutStr), &unwrapped); err != nil {
		t.Fatalf("expected valid re-wrapped JSON string, got %q: %v", ctOutStr, err)
	}
	if unwrapped["output"] != "file1.go, file2.go" {
		t.Fatalf("expected re-wrapped output field updated, got %v", unwrapped["output"])
	}
	meta, ok := unwrapped["metadata"].(map[string]any)
	if !ok || meta["exit_code"] != float64(0) {
		t.Fatalf("expected re-wrapped metadata.exit_code=0 preserved, got %#v", unwrapped["metadata"])
	}

	// Also verify string-form Responses input round-trip.
	strPayload, ok, err := AdaptBody([]byte(`{"model":"gpt-5.4","input":"hello world"}`), ProtocolOpenAIResponses)
	if err != nil || !ok {
		t.Fatalf("expected string Responses input to adapt, ok=%v err=%v", ok, err)
	}
	strPayload.Messages[0].Slots[0].Text = "hi"
	outStrBytes, err := strPayload.Restore()
	if err != nil {
		t.Fatalf("string Responses restore failed: %v", err)
	}
	var outStrObj map[string]any
	if err := json.Unmarshal(outStrBytes, &outStrObj); err != nil {
		t.Fatalf("invalid restored JSON: %v", err)
	}
	if outStrObj["input"] != "hi" {
		t.Fatalf("expected string input restored as string 'hi', got %#v", outStrObj["input"])
	}

	// Verify dropping local_shell_call_output, apply_patch_call_output, and map-wrapped custom_tool_call_output.
	pairBody := `{
		"model": "gpt-5.4",
		"input": [
			{"type": "local_shell_call", "call_id": "ls_drop", "action": {"command": ["ls"]}},
			{"type": "local_shell_call_output", "call_id": "ls_drop", "output": "a\nb"},
			{"type": "apply_patch_call", "call_id": "ap_drop", "operation": {"type": "update_file"}},
			{"type": "apply_patch_call_output", "call_id": "ap_drop", "output": "ok"},
			{"type": "custom_tool_call", "call_id": "ct_keep", "name": "my_tool", "input": "{}"},
			{"type": "custom_tool_call_output", "call_id": "ct_keep", "output": {"output": "raw map text", "status": "ok"}}
		]
	}`
	pPair, ok, err := AdaptBody([]byte(pairBody), ProtocolOpenAIResponses)
	if err != nil || !ok {
		t.Fatalf("AdaptBody pairBody failed: ok=%v err=%v", ok, err)
	}
	if pPair.Messages[2].Slots[0].Text != "raw map text" {
		t.Fatalf("expected map-wrapped custom_tool_call_output unwrapped, got %q", pPair.Messages[2].Slots[0].Text)
	}
	pPair.Messages[2].Slots[0].Text = "short map text"
	pPair.DropMessage(0) // drop ls_drop
	pPair.DropMessage(1) // drop ap_drop
	pairRestored, err := pPair.Restore()
	if err != nil {
		t.Fatalf("Restore pairBody failed: %v", err)
	}
	var pairObj map[string]any
	if err := json.Unmarshal(pairRestored, &pairObj); err != nil {
		t.Fatalf("invalid JSON from pairBody restore: %v", err)
	}
	pairInput := pairObj["input"].([]any)
	if len(pairInput) != 2 {
		t.Fatalf("expected only custom_tool_call + custom_tool_call_output (2 items) surviving, got %d: %s", len(pairInput), string(pairRestored))
	}
	ctOutMap := pairInput[1].(map[string]any)["output"].(map[string]any)
	if ctOutMap["output"] != "short map text" || ctOutMap["status"] != "ok" {
		t.Fatalf("expected map-wrapped custom_tool_call_output re-wrapped preserving sibling keys, got %#v", ctOutMap)
	}
}

func TestAdaptBody_NoOpForNonChatPayloads(t *testing.T) {
	cases := []struct {
		name     string
		body     string
		protocol Protocol
	}{
		{
			name:     "OpenCode SystemOne",
			body:     `{"state":{"session":"abc"},"questions":[{"id":"q1","text":"Continue?"}]}`,
			protocol: ProtocolOpenAIChat,
		},
		{
			name:     "OpenCode SystemOne Responses",
			body:     `{"state":{"session":"abc"},"questions":[{"id":"q1","text":"Continue?"}]}`,
			protocol: ProtocolOpenAIResponses,
		},
		{
			name:     "Embeddings string input under Chat protocol",
			body:     `{"model":"text-embedding-3-small","input":"hello embedding world"}`,
			protocol: ProtocolOpenAIChat,
		},
		{
			name:     "Embeddings array of strings under Responses protocol",
			body:     `{"model":"text-embedding-3-small","input":["first text","second text"]}`,
			protocol: ProtocolOpenAIResponses,
		},
		{
			name:     "Embeddings with encoding_format under auto protocol",
			body:     `{"model":"text-embedding-3-small","input":"hello","encoding_format":"float"}`,
			protocol: "",
		},
		{
			name:     "Rerank payload",
			body:     `{"model":"rerank-v3","query":"golang","documents":["doc1","doc2"]}`,
			protocol: ProtocolOpenAIChat,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p, adapted, err := AdaptBody([]byte(tc.body), tc.protocol)
			if err != nil {
				t.Fatalf("expected nil error for non-chat payload, got %v", err)
			}
			if adapted || p != nil {
				t.Fatalf("expected adapted=false and nil payload for non-chat payload, got adapted=%v p=%+v", adapted, p)
			}
		})
	}
}

func TestNormalizeConfig_DefaultsAndValidation(t *testing.T) {
	// DefaultConfig must pass NormalizeConfig cleanly and round-trip with DisallowUnknownFields.
	def := DefaultConfig()
	if def.Enabled {
		t.Fatalf("expected DefaultConfig().Enabled == false")
	}
	if def.DefaultMode != ModeStacked || def.ActiveComboID != "safe-lossless" || def.PreserveSystemPromptMode != PreserveSystemAlways {
		t.Fatalf("unexpected core defaults: %+v", def)
	}
	if len(AllEngineIDs()) != 8 {
		t.Fatalf("expected 8 canonical engine IDs, got %d", len(AllEngineIDs()))
	}

	normDef, err := NormalizeConfig(def)
	if err != nil {
		t.Fatalf("DefaultConfig failed NormalizeConfig: %v", err)
	}

	rawJSON, err := json.Marshal(normDef)
	if err != nil {
		t.Fatalf("Marshal DefaultConfig failed: %v", err)
	}
	dec := json.NewDecoder(bytes.NewReader(rawJSON))
	dec.DisallowUnknownFields()
	var decoded Config
	if err := dec.Decode(&decoded); err != nil {
		t.Fatalf("strict Decode(DisallowUnknownFields) failed: %v", err)
	}

	// Zero-value Config{} fills defaults cleanly while preserving 0 for unlimited max_lines/max_chars.
	zeroNorm, err := NormalizeConfig(Config{})
	if err != nil {
		t.Fatalf("NormalizeConfig(Config{}) failed: %v", err)
	}
	if zeroNorm.CacheMinutes != 5 || zeroNorm.Lite.MaxToolLength != 2000 || zeroNorm.Headroom.MinRows != 8 {
		t.Fatalf("expected zero-value defaults filled, got cache=%d maxTool=%d minRows=%d",
			zeroNorm.CacheMinutes, zeroNorm.Lite.MaxToolLength, zeroNorm.Headroom.MinRows)
	}
	if zeroNorm.RTK.MaxLinesPerResult != 0 || zeroNorm.RTK.MaxCharsPerResult != 0 {
		t.Fatalf("expected 0 max_lines/max_chars preserved as unlimited (0), got lines=%d chars=%d",
			zeroNorm.RTK.MaxLinesPerResult, zeroNorm.RTK.MaxCharsPerResult)
	}

	// Exclusions trim, lowercase, dedupe.
	excCfg := DefaultConfig()
	excCfg.Exclusions = []string{"  Claude/Opus* ", "claude/opus*", "", "GPT-5*"}
	excNorm, err := NormalizeConfig(excCfg)
	if err != nil {
		t.Fatalf("exclusions normalization failed: %v", err)
	}
	if len(excNorm.Exclusions) != 2 || excNorm.Exclusions[0] != "claude/opus*" || excNorm.Exclusions[1] != "gpt-5*" {
		t.Fatalf("unexpected normalized exclusions: %v", excNorm.Exclusions)
	}

	// Deep clone isolation.
	cloned := CloneConfig(&excNorm)
	cloned.Exclusions[0] = "mutated"
	cloned.Engines[EngineLite] = EngineToggle{Enabled: false}
	if excNorm.Exclusions[0] != "claude/opus*" {
		t.Fatalf("CloneConfig failed to deep-copy Exclusions")
	}

	// KeyOverride normalization and clone.
	enabledTrue := true
	ko, err := NormalizeKeyOverride(&KeyOverride{Mode: " COMBO ", ComboID: " coding-agent ", Enabled: &enabledTrue})
	if err != nil {
		t.Fatalf("NormalizeKeyOverride failed: %v", err)
	}
	if ko.Mode != "combo" || ko.ComboID != "coding-agent" || ko.Enabled == nil || !*ko.Enabled {
		t.Fatalf("unexpected normalized KeyOverride: %+v", ko)
	}
	koClone := CloneKeyOverride(ko)
	*koClone.Enabled = false
	if !*ko.Enabled {
		t.Fatalf("CloneKeyOverride failed to deep-copy Enabled pointer")
	}
	if _, err := NormalizeKeyOverride(&KeyOverride{Mode: "combo", ComboID: ""}); err == nil {
		t.Fatalf("expected error when key override mode=combo without combo_id")
	}

	// Nil-safe helpers.
	if CloneConfig(nil) != nil {
		t.Fatalf("expected CloneConfig(nil) == nil")
	}
	if CloneKeyOverride(nil) != nil {
		t.Fatalf("expected CloneKeyOverride(nil) == nil")
	}
	if koNil, err := NormalizeKeyOverride(nil); koNil != nil || err != nil {
		t.Fatalf("expected NormalizeKeyOverride(nil) == (nil, nil), got (%+v, %v)", koNil, err)
	}

	// Validation failure matrix.
	badCases := []struct {
		name   string
		mutate func(*Config)
	}{
		{"cache_minutes negative", func(c *Config) { c.CacheMinutes = -1 }},
		{"cache_minutes > 60", func(c *Config) { c.CacheMinutes = 61 }},
		{"max_lines negative", func(c *Config) { c.RTK.MaxLinesPerResult = -1 }},
		{"max_chars negative", func(c *Config) { c.RTK.MaxCharsPerResult = -5 }},
		{"min_message_length negative", func(c *Config) { c.Caveman.MinMessageLength = -1 }},
		{"absolute budget < 1024 when active", func(c *Config) {
			c.ContextBudget.Mode = "floor"
			c.ContextBudget.Policy = "absolute"
			c.ContextBudget.AbsoluteBudget = 512
		}},
		{"absolute budget == 0 when active", func(c *Config) {
			c.ContextBudget.Mode = "replace-autotrigger"
			c.ContextBudget.Policy = "absolute"
			c.ContextBudget.AbsoluteBudget = 0
		}},
		{"headroom min_rows == 1", func(c *Config) { c.Headroom.MinRows = 1 }},
		{"headroom min_rows > 10000", func(c *Config) { c.Headroom.MinRows = 10001 }},
		{"lite max_tool_length too small", func(c *Config) { c.Lite.MaxToolLength = 100 }},
		{"lite max_tool_length too large", func(c *Config) { c.Lite.MaxToolLength = 1000001 }},
		{"invalid default_mode", func(c *Config) { c.DefaultMode = Mode("turbo") }},
		{"invalid preserve_system_prompt_mode", func(c *Config) { c.PreserveSystemPromptMode = PreserveSystemPromptMode("sometimes") }},
		{"invalid engine ID in map", func(c *Config) { c.Engines[EngineID("bogus")] = EngineToggle{Enabled: true} }},
		{"invalid engine ID in pipeline", func(c *Config) { c.StackedPipeline = []PipelineStep{{Engine: EngineID("bogus")}} }},
		{"exclusions > 200 entries", func(c *Config) {
			c.Exclusions = make([]string, 201)
			for i := range c.Exclusions {
				c.Exclusions[i] = "model-" + string(rune('a'+(i%26))) + "-" + strings.Repeat("x", i%5+1) + "-" + string(rune('0'+(i/26)))
			}
		}},
		{"exclusion entry > 200 chars", func(c *Config) {
			c.Exclusions = []string{strings.Repeat("a", 201)}
		}},
		{"aggressive min_savings_threshold NaN", func(c *Config) { c.Aggressive.MinSavingsThreshold = math.NaN() }},
		{"aggressive min_savings_threshold +Inf", func(c *Config) { c.Aggressive.MinSavingsThreshold = math.Inf(1) }},
		{"context_budget percentage NaN", func(c *Config) { c.ContextBudget.Percentage = math.NaN() }},
		{"context_budget percentage -Inf", func(c *Config) { c.ContextBudget.Percentage = math.Inf(-1) }},
		{"fidelity min_preserved_ratio NaN", func(c *Config) { c.Guardrails.FidelityGate.MinPreservedRatio = math.NaN() }},
		{"fidelity min_json_key_ratio +Inf", func(c *Config) { c.Guardrails.FidelityGate.MinJSONKeyRatio = math.Inf(1) }},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			c := DefaultConfig()
			tc.mutate(&c)
			if _, err := NormalizeConfig(c); err == nil {
				t.Fatalf("expected validation error for case %q, got nil", tc.name)
			}
		})
	}
}

func TestReplaceMessageTextSafely_OmitsRedundantAndGuardsEmptyArrayBlocks(t *testing.T) {
	body := `{
		"model": "claude-sonnet-4-5",
		"messages": [
			{
				"role": "assistant",
				"content": [
					{"type": "thinking", "thinking": "chain", "signature": "sig_1"},
					{"type": "text", "text": "first part"},
					{"type": "tool_use", "id": "toolu_1", "name": "Bash", "input": {"command": "ls"}},
					{"type": "text", "text": "second part"}
				]
			},
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "cached block", "cache_control": {"type": "ephemeral"}},
					{"type": "text", "text": "mutable part 1"},
					{"type": "text", "text": "mutable part 2"}
				]
			},
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "only text block"}
				]
			},
			{
				"role": "assistant",
				"content": [
					{"type": "thinking", "thinking": "chain2", "signature": "sig_2"},
					{"type": "text", "text": "removable text"},
					{"type": "tool_use", "id": "toolu_2", "name": "Read", "input": {"path": "a.go"}}
				]
			}
		]
	}`

	p, adapted, err := AdaptBody([]byte(body), ProtocolAnthropic)
	if err != nil || !adapted {
		t.Fatalf("AdaptBody failed: adapted=%v err=%v", adapted, err)
	}

	// Finding 2: message 1 has child cache_control -> am.HasCacheControl must be true,
	// yet sibling uncached slots remain editable via MapTextSlots and ReplaceMessageTextSafely.
	if !p.Messages[1].HasCacheControl {
		t.Fatalf("expected Messages[1].HasCacheControl == true when child block has cache_control")
	}

	// Finding 1: multi-block replacement must omit redundant text blocks (no empty {"type":"text","text":""}).
	if !p.ReplaceMessageTextSafely(0, "merged reply") {
		t.Fatalf("expected ReplaceMessageTextSafely on message 0 to succeed")
	}
	if !p.ReplaceMessageTextSafely(1, "merged mutable") {
		t.Fatalf("expected ReplaceMessageTextSafely on message 1 with cached sibling to succeed")
	}
	// Guard against emptying the only block in an array message.
	if p.ReplaceMessageTextSafely(2, "") {
		t.Fatalf("expected ReplaceMessageTextSafely(2, \"\") to return false for text-only array message")
	}
	// Empty replacement when non-text blocks remain removes the text block cleanly.
	if !p.ReplaceMessageTextSafely(3, "") {
		t.Fatalf("expected ReplaceMessageTextSafely(3, \"\") to remove text block when thinking+tool_use remain")
	}

	restoredBytes, err := p.Restore()
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	var restored map[string]any
	if err := json.Unmarshal(restoredBytes, &restored); err != nil {
		t.Fatalf("invalid restored JSON: %v", err)
	}
	msgs := restored["messages"].([]any)

	// Message 0: [thinking, text("merged reply"), tool_use] (second text omitted, order intact).
	m0 := msgs[0].(map[string]any)["content"].([]any)
	if len(m0) != 3 {
		t.Fatalf("expected 3 blocks in message 0 (redundant text omitted), got %d: %#v", len(m0), m0)
	}
	if m0[0].(map[string]any)["type"] != "thinking" ||
		m0[1].(map[string]any)["text"] != "merged reply" ||
		m0[2].(map[string]any)["type"] != "tool_use" {
		t.Fatalf("unexpected message 0 block order/content: %#v", m0)
	}

	// Message 1: [cached block untouched, merged mutable] (third block omitted).
	m1 := msgs[1].(map[string]any)["content"].([]any)
	if len(m1) != 2 {
		t.Fatalf("expected 2 blocks in message 1, got %d: %#v", len(m1), m1)
	}
	if m1[0].(map[string]any)["text"] != "cached block" || m1[1].(map[string]any)["text"] != "merged mutable" {
		t.Fatalf("unexpected message 1 blocks: %#v", m1)
	}

	// Message 2: untouched single text block.
	m2 := msgs[2].(map[string]any)["content"].([]any)
	if len(m2) != 1 || m2[0].(map[string]any)["text"] != "only text block" {
		t.Fatalf("message 2 should remain untouched, got %#v", m2)
	}

	// Message 3: [thinking, tool_use] (no empty text block).
	m3 := msgs[3].(map[string]any)["content"].([]any)
	if len(m3) != 2 || m3[0].(map[string]any)["type"] != "thinking" || m3[1].(map[string]any)["type"] != "tool_use" {
		t.Fatalf("expected message 3 to contain only [thinking, tool_use], got %#v", m3)
	}
}

func TestAdaptBody_ProtectedSignaturesThoughtAndReasoningSkipped(t *testing.T) {
	// OpenAI Chat with reasoning, thought:true, thoughtSignature, thought_signature, signature, encrypted_content.
	chatBody := `{
		"model": "gemini-2.5-pro",
		"messages": [
			{"role": "system", "content": "System prompt."},
			{
				"role": "assistant",
				"content": [
					{"type": "reasoning", "text": "hidden reasoning"},
					{"type": "text", "text": "signed thought", "thought": true},
					{"type": "text", "text": "gemini sig", "thoughtSignature": "ts_camel_1"},
					{"type": "text", "text": "snake sig", "thought_signature": "ts_snake_2"},
					{"type": "text", "text": "signed block", "signature": "sig_3"},
					{"type": "text", "text": "encrypted block", "encrypted_content": "enc_4"},
					{"type": "text", "text": "visible editable text"}
				]
			}
		]
	}`

	p, adapted, err := AdaptBody([]byte(chatBody), ProtocolOpenAIChat)
	if err != nil || !adapted {
		t.Fatalf("AdaptBody failed: adapted=%v err=%v", adapted, err)
	}
	if !p.Messages[1].HasThinking {
		t.Fatalf("expected Messages[1].HasThinking == true")
	}
	if len(p.Messages[1].Slots) != 1 || p.Messages[1].Slots[0].Text != "visible editable text" {
		t.Fatalf("expected only 1 editable slot ('visible editable text'), got %+v", p.Messages[1].Slots)
	}

	// Minor 6: AllTextSlots(false) skips message-level system slots as well as top-level system slots.
	nonSysSlots := p.AllTextSlots(false)
	if len(nonSysSlots) != 1 || nonSysSlots[0].Text != "visible editable text" {
		t.Fatalf("expected AllTextSlots(false) to exclude system message slot, got %+v", nonSysSlots)
	}
	allSlots := p.AllTextSlots(true)
	if len(allSlots) != 2 {
		t.Fatalf("expected AllTextSlots(true) to return 2 slots, got %d", len(allSlots))
	}

	// Mutate editable slot and ensure all protected blocks restore byte-identically.
	p.Messages[1].Slots[0].Text = "short"
	out, err := p.Restore()
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	var restored map[string]any
	if err := json.Unmarshal(out, &restored); err != nil {
		t.Fatalf("invalid restored JSON: %v", err)
	}
	parts := restored["messages"].([]any)[1].(map[string]any)["content"].([]any)
	if parts[0].(map[string]any)["text"] != "hidden reasoning" ||
		parts[1].(map[string]any)["text"] != "signed thought" ||
		parts[2].(map[string]any)["thoughtSignature"] != "ts_camel_1" ||
		parts[3].(map[string]any)["thought_signature"] != "ts_snake_2" ||
		parts[4].(map[string]any)["signature"] != "sig_3" ||
		parts[5].(map[string]any)["encrypted_content"] != "enc_4" ||
		parts[6].(map[string]any)["text"] != "short" {
		t.Fatalf("protected blocks altered during restore: %#v", parts)
	}
}

func TestAdaptBody_NDJSONCustomOutputAndSerializedObjAndAutoAnthropic(t *testing.T) {
	// Finding 4: NDJSON custom_tool_call_output must NOT be parsed as single JSON wrapper or truncated.
	ndjson := "{\"output\":\"line1\"}\n{\"output\":\"line2\"}"
	respBody := `{
		"model": "gpt-5.4",
		"input": [
			{"type": "custom_tool_call", "call_id": "ct_nd", "name": "stream_tool", "input": "{}"},
			{"type": "custom_tool_call_output", "call_id": "ct_nd", "output": "{\"output\":\"line1\"}\n{\"output\":\"line2\"}"},
			{"type": "function_call", "call_id": "fc_obj", "name": "json_tool", "arguments": "{}"},
			{"type": "function_call_output", "call_id": "fc_obj", "output": {"count": 3, "ok": true}},
			{"type": "function_call", "call_id": "fc_obj2", "name": "json_tool", "arguments": "{}"},
			{"type": "function_call_output", "call_id": "fc_obj2", "output": {"keep": "object"}}
		]
	}`
	p, adapted, err := AdaptBody([]byte(respBody), ProtocolOpenAIResponses)
	if err != nil || !adapted {
		t.Fatalf("AdaptBody failed: adapted=%v err=%v", adapted, err)
	}
	if p.Messages[0].Slots[0].Text != ndjson {
		t.Fatalf("expected full NDJSON preserved as raw string, got %q", p.Messages[0].Slots[0].Text)
	}

	// Minor 5: serialized object preserves object wire type on valid JSON rewrite,
	// and leaves original object untouched when rewritten to non-JSON string.
	p.Messages[1].Slots[0].Text = `{"count":1,"ok":true}`
	p.Messages[2].Slots[0].Text = "plain text not json"

	out, err := p.Restore()
	if err != nil {
		t.Fatalf("Restore failed: %v", err)
	}
	var restored map[string]any
	if err := json.Unmarshal(out, &restored); err != nil {
		t.Fatalf("invalid restored JSON: %v", err)
	}
	items := restored["input"].([]any)
	if items[1].(map[string]any)["output"] != ndjson {
		t.Fatalf("NDJSON custom_tool_call_output corrupted on restore: %#v", items[1].(map[string]any)["output"])
	}
	obj1, ok := items[3].(map[string]any)["output"].(map[string]any)
	if !ok || obj1["count"] != float64(1) || obj1["ok"] != true {
		t.Fatalf("expected fc_obj output to preserve JSON object wire type with updated value, got %#v", items[3].(map[string]any)["output"])
	}
	obj2, ok := items[5].(map[string]any)["output"].(map[string]any)
	if !ok || obj2["keep"] != "object" {
		t.Fatalf("expected fc_obj2 output to remain original JSON object on non-JSON rewrite, got %#v", items[5].(map[string]any)["output"])
	}

	// Minor 7: auto-detect Anthropic payload without top-level "system".
	anthNoSys := `{
		"model": "claude-sonnet-4-5",
		"messages": [
			{"role": "assistant", "content": [{"type": "tool_use", "id": "toolu_a", "name": "Bash", "input": {"command": "pwd"}}]},
			{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "toolu_a", "content": [{"type": "text", "text": "/tmp", "cache_control": {"type": "ephemeral"}}]}]}
		]
	}`
	pAuto, ok, err := AdaptBody([]byte(anthNoSys), "")
	if err != nil || !ok {
		t.Fatalf("auto-detect Anthropic failed: ok=%v err=%v", ok, err)
	}
	if pAuto.Protocol != ProtocolAnthropic {
		t.Fatalf("expected auto-detected ProtocolAnthropic without top-level system, got %q", pAuto.Protocol)
	}
	if !pAuto.Messages[1].HasCacheControl {
		t.Fatalf("expected Messages[1].HasCacheControl == true from nested tool_result sub-block cache_control")
	}
}

func TestConfigUnmarshalJSONPreSeededDefaultsAndStrictValidation(t *testing.T) {
	// 1. Partial {"enabled": true} preserves default-true safety guardrails & ActiveComboID & default Engines.
	var partial Config
	if err := json.Unmarshal([]byte(`{"enabled":true}`), &partial); err != nil {
		t.Fatalf("unmarshal partial config failed: %v", err)
	}
	if !partial.Enabled {
		t.Fatal("expected Enabled=true")
	}
	if partial.ActiveComboID != "safe-lossless" {
		t.Fatalf("ActiveComboID = %q, want safe-lossless", partial.ActiveComboID)
	}
	if !partial.Guardrails.RiskGate.Enabled || !partial.Guardrails.FidelityGate.Enabled || !partial.Guardrails.CircuitBreaker.Enabled {
		t.Fatalf("expected all safety guardrails default-enabled, got %+v", partial.Guardrails)
	}
	if !partial.AllowRequestHeaderOverride {
		t.Fatal("expected AllowRequestHeaderOverride=true by default")
	}
	if len(partial.Engines) != len(AllEngineIDs()) {
		t.Fatalf("expected %d default engines, got %d", len(AllEngineIDs()), len(partial.Engines))
	}

	// 2. Explicit false overrides default-true guardrail without affecting sibling guardrails.
	var explicitFalse Config
	if err := json.Unmarshal([]byte(`{"enabled":true,"guardrails":{"risk_gate":{"enabled":false}}}`), &explicitFalse); err != nil {
		t.Fatalf("unmarshal explicit false failed: %v", err)
	}
	if explicitFalse.Guardrails.RiskGate.Enabled {
		t.Fatal("expected explicit risk_gate.enabled=false to be honored")
	}
	if !explicitFalse.Guardrails.FidelityGate.Enabled || !explicitFalse.Guardrails.CircuitBreaker.Enabled {
		t.Fatalf("sibling guardrails must remain default-enabled, got %+v", explicitFalse.Guardrails)
	}

	// 3. Explicit "engines" map replaces rather than merges into DefaultConfig().Engines.
	var customEngines Config
	if err := json.Unmarshal([]byte(`{"enabled":true,"engines":{"caveman":{"enabled":true,"level":"full"}}}`), &customEngines); err != nil {
		t.Fatalf("unmarshal custom engines failed: %v", err)
	}
	if len(customEngines.Engines) != 1 || !customEngines.Engines[EngineCaveman].Enabled {
		t.Fatalf("expected custom engines map to replace defaults (len=1), got %+v", customEngines.Engines)
	}
	var emptyEngines Config
	if err := json.Unmarshal([]byte(`{"enabled":true,"engines":{}}`), &emptyEngines); err != nil {
		t.Fatalf("unmarshal empty engines failed: %v", err)
	}
	if emptyEngines.Engines == nil || len(emptyEngines.Engines) != 0 {
		t.Fatalf("expected explicit empty engines {} to stay empty non-nil map, got %+v", emptyEngines.Engines)
	}

	// 4. Null is a safe no-op; unknown fields or non-object payloads fail strictly.
	var nullTarget Config
	nullTarget.Enabled = true
	if err := json.Unmarshal([]byte(`null`), &nullTarget); err != nil {
		t.Fatalf("unmarshal null failed: %v", err)
	}
	if !nullTarget.Enabled {
		t.Fatal("unmarshal null should be a no-op")
	}
	for _, bad := range []string{
		`{"enabled":true,"bogus":1}`,
		`{"guardrails":{"unknown_gate":true}}`,
		`[]`,
		`"string"`,
	} {
		var dst Config
		if err := json.Unmarshal([]byte(bad), &dst); err == nil {
			t.Fatalf("expected %s to fail UnmarshalJSON", bad)
		}
	}

	// 5. Service.IsEnabled() reflects live config closure without full normalization.
	var nilSvc *Service
	if nilSvc.IsEnabled() {
		t.Fatal("nil Service.IsEnabled() must be false")
	}
	var activeCfg *Config
	svc, err := NewService(t.TempDir(), func() *Config { return activeCfg }, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer svc.Close()
	if svc.IsEnabled() {
		t.Fatal("expected IsEnabled()=false when config is nil")
	}
	c := DefaultConfig()
	activeCfg = &c
	if svc.IsEnabled() {
		t.Fatal("expected IsEnabled()=false when Enabled=false")
	}
	c.Enabled = true
	if !svc.IsEnabled() {
		t.Fatal("expected IsEnabled()=true when Enabled=true")
	}
}
