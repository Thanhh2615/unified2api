package compression

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"unified2api/internal/hub/tokencount"
)

func boolPtr(v bool) *bool { return &v }

func mustAdaptPayload(t *testing.T, body any, protocol Protocol) *AdaptedPayload {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}
	p, ok, err := AdaptBody(raw, protocol)
	if err != nil || !ok || p == nil {
		t.Fatalf("AdaptBody(%s) failed: ok=%v err=%v", protocol, ok, err)
	}
	return p
}

func mustRestoreMap(t *testing.T, p *AdaptedPayload) map[string]any {
	t.Helper()
	out, err := p.Restore()
	if err != nil {
		t.Fatalf("Restore() failed: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatalf("unmarshal restored JSON: %v", err)
	}
	return m
}

func TestCompanions_RegistryMetadataAndStackPriorityOrder(t *testing.T) {
	reg := NewRegistry()
	reg.Register(NewAggressiveEngine())
	reg.Register(NewToolDescEngine())
	reg.Register(NewHeadroomEngine())
	reg.Register(NewLiteEngine())
	reg.Register(NewReadLifecycleEngine())
	reg.Register(NewSessionDedupEngine())

	metas := reg.ListMeta()
	want := []struct {
		id       EngineID
		priority int
		lossy    bool
		cache    CacheImpact
	}{
		{EngineSessionDedup, 3, false, CacheImpactLow},
		{EngineReadLifecycle, 4, false, CacheImpactLow},
		{EngineLite, 5, false, CacheImpactNone},
		{EngineHeadroom, 15, false, CacheImpactLow},
		{EngineToolDesc, 18, true, CacheImpactLow},
		{EngineAggressive, 30, true, CacheImpactHigh},
	}

	if len(metas) != len(want) {
		t.Fatalf("ListMeta() count = %d, want %d", len(metas), len(want))
	}
	for i, w := range want {
		got := metas[i]
		if got.ID != w.id || got.StackPriority != w.priority || got.Lossy != w.lossy || got.CacheImpact != w.cache {
			t.Fatalf("meta[%d] = %+v, want id=%s priority=%d lossy=%v cache=%s", i, got, w.id, w.priority, w.lossy, w.cache)
		}
	}
}

func TestLite_CurrentTurnToolProtectedAnd7030Truncation(t *testing.T) {
	eng := NewLiteEngine()

	t.Run("current turn tool protected while earlier multiline and singleline tools truncate 70/30", func(t *testing.T) {
		var multiLines []string
		for i := 1; i <= 45; i++ {
			multiLines = append(multiLines, fmt.Sprintf("line %02d: payload content segment alpha beta gamma delta %02d", i, i))
		}
		earlierMulti := strings.Join(multiLines, "\n")
		earlierSingle := strings.Repeat("wordtoken ", 120) + "FINAL_SINGLE_ANCHOR_END"
		currentTurnTool := strings.Repeat("current turn fresh output line\n", 80) + "CURRENT_TURN_ANCHOR"
		errorTool := strings.Repeat("fatal traceback line\n", 80) + "ERROR_TOOL_ANCHOR"

		payload := map[string]any{
			"model": "gpt-4o",
			"messages": []any{
				map[string]any{"role": "system", "content": "System prompt   \n\n\n\nKeep clean"},
				map[string]any{"role": "user", "content": "Inspect logs   \n\n\n\nnow"},
				map[string]any{"role": "assistant", "content": "Checking files"},
				map[string]any{"role": "tool", "tool_call_id": "c1", "content": earlierMulti},
				map[string]any{"role": "tool", "tool_call_id": "c2", "content": earlierSingle},
				map[string]any{"role": "tool", "tool_call_id": "c3", "is_error": true, "content": errorTool},
				map[string]any{"role": "assistant", "content": "Running final command"},
				map[string]any{"role": "tool", "tool_call_id": "c4", "content": currentTurnTool},
			},
		}

		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		cfg := DefaultConfig()
		cfg.Lite.CompressToolResults = true
		cfg.Lite.MaxToolLength = 500

		stats, err := eng.Apply(context.Background(), p, ApplyOptions{
			Config:               cfg,
			PreserveSystemPrompt: true,
			AllowLossy:           true,
		})
		if err != nil {
			t.Fatalf("Lite Apply failed: %v", err)
		}
		if stats.CompressedTokens >= stats.OriginalTokens {
			t.Fatalf("expected token reduction, got orig=%d comp=%d", stats.OriginalTokens, stats.CompressedTokens)
		}

		// System prompt preserved when PreserveSystemPrompt=true.
		if p.Messages[0].Slots[0].Text != "System prompt   \n\n\n\nKeep clean" {
			t.Fatalf("system prompt should be untouched when PreserveSystemPrompt=true, got %q", p.Messages[0].Slots[0].Text)
		}
		// User whitespace collapsed.
		if p.Messages[1].Slots[0].Text != "Inspect logs\n\nnow" {
			t.Fatalf("expected user whitespace collapsed, got %q", p.Messages[1].Slots[0].Text)
		}
		// Earlier multi-line tool result truncated with 70/30 head + elision marker + tail on line boundary.
		gotMulti := p.Messages[3].Slots[0].Text
		if !strings.Contains(gotMulti, "... [") || !strings.Contains(gotMulti, "lines elided] ...") {
			t.Fatalf("expected multiline elision marker in earlier tool result, got %q", gotMulti)
		}
		if !strings.HasPrefix(gotMulti, "line 01:") || !strings.Contains(gotMulti, "line 45:") {
			t.Fatalf("expected 70/30 head and tail preserved in multiline tool result, got %q", gotMulti)
		}
		if utf8.RuneCountInString(gotMulti) >= utf8.RuneCountInString(earlierMulti) {
			t.Fatalf("multiline tool result did not shrink")
		}
		// Earlier single-line tool result truncated 70/30 preserving head and tail.
		gotSingle := p.Messages[4].Slots[0].Text
		if !strings.HasPrefix(gotSingle, "wordtoken ") || !strings.Contains(gotSingle, "FINAL_SINGLE_ANCHOR_END") {
			t.Fatalf("expected 70/30 head+tail in single-line tool result, got %q", gotSingle)
		}
		if utf8.RuneCountInString(gotSingle) >= utf8.RuneCountInString(earlierSingle) {
			t.Fatalf("single-line tool result did not shrink")
		}
		// Error tool result protected verbatim.
		if p.Messages[5].Slots[0].Text != errorTool {
			t.Fatalf("error tool result must remain verbatim")
		}
		// Current-turn tool result (after last assistant) MUST remain untouched.
		if p.Messages[7].Slots[0].Text != currentTurnTool {
			t.Fatalf("current-turn tool result was truncated; expected verbatim preservation")
		}
	})

	t.Run("lossless mode preserves tool whitespace and skips tool truncation", func(t *testing.T) {
		toolRaw := "col1   \n\n\n\n" + strings.Repeat("row data line\n", 40)
		payload := map[string]any{
			"model": "gpt-4o",
			"messages": []any{
				map[string]any{"role": "assistant", "content": "call"},
				map[string]any{"role": "tool", "tool_call_id": "c1", "content": toolRaw},
				map[string]any{"role": "assistant", "content": "done"},
				map[string]any{"role": "user", "content": "ok"},
			},
		}
		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		cfg := DefaultConfig()
		cfg.Lite.CompressToolResults = true
		cfg.Lite.MaxToolLength = 300

		_, err := eng.Apply(context.Background(), p, ApplyOptions{
			Config:     cfg,
			AllowLossy: false,
		})
		if err != nil {
			t.Fatalf("Lite Apply failed: %v", err)
		}
		if p.Messages[1].Slots[0].Text != toolRaw {
			t.Fatalf("lossless mode mutated tool slot: got len=%d want len=%d", len(p.Messages[1].Slots[0].Text), len(toolRaw))
		}
	})

	t.Run("dedupSystemPrompt, removeRedundantContent, and replaceNonVisionImages", func(t *testing.T) {
		longSys := strings.Repeat("You are a disciplined backend engineer. ", 8)
		payload := map[string]any{
			"model": "gpt-4o-mini",
			"messages": []any{
				map[string]any{"role": "system", "content": longSys + " tail-A"},
				map[string]any{"role": "system", "content": "  " + longSys + " tail-B"},
				map[string]any{"role": "user", "content": "same message"},
				map[string]any{"role": "user", "content": "same message"},
				map[string]any{"role": "assistant", "content": "acknowledged"},
				map[string]any{
					"role": "user",
					"content": []any{
						map[string]any{"type": "text", "text": "describe image"},
						map[string]any{
							"type": "image_url",
							"image_url": map[string]any{
								"url": "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAAB",
							},
						},
					},
				},
			},
		}

		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		cfg := DefaultConfig()
		cfg.Lite.ReplaceNonVisionImages = true

		_, err := eng.Apply(context.Background(), p, ApplyOptions{
			Config:               cfg,
			PreserveSystemPrompt: false,
			SupportsVision:       boolPtr(false),
			AllowLossy:           true,
		})
		if err != nil {
			t.Fatalf("Lite Apply failed: %v", err)
		}

		if !p.Messages[1].Dropped {
			t.Fatalf("expected duplicate system message at index 1 to be dropped")
		}
		if !p.Messages[3].Dropped {
			t.Fatalf("expected consecutive identical user message at index 3 to be dropped")
		}

		restored := mustRestoreMap(t, p)
		msgs := restored["messages"].([]any)
		if len(msgs) != 4 {
			t.Fatalf("expected 4 surviving messages after dedup+redundant removal, got %d", len(msgs))
		}
		lastMsg := msgs[3].(map[string]any)
		parts := lastMsg["content"].([]any)
		imgReplacement := parts[1].(map[string]any)
		if imgReplacement["type"] != "text" || imgReplacement["text"] != "[image: png]" {
			t.Fatalf("expected non-vision image placeholder [image: png], got %#v", imgReplacement)
		}

		// When SupportsVision is true, image must stay intact.
		pVision := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		_, err = eng.Apply(context.Background(), pVision, ApplyOptions{
			Config:               cfg,
			PreserveSystemPrompt: true,
			SupportsVision:       boolPtr(true),
		})
		if err != nil {
			t.Fatalf("Lite Apply (vision) failed: %v", err)
		}
		restoredVision := mustRestoreMap(t, pVision)
		visionMsgs := restoredVision["messages"].([]any)
		lastVision := visionMsgs[len(visionMsgs)-1].(map[string]any)
		visionParts := lastVision["content"].([]any)
		if visionParts[1].(map[string]any)["type"] != "image_url" {
			t.Fatalf("vision model should keep image_url block intact, got %#v", visionParts[1])
		}
	})
}

func TestSessionDedup_ExactSuffixBlockAndOOMCaps(t *testing.T) {
	eng := NewSessionDedupEngine()

	t.Run("exact suffix block dedup with 24-hex sha, longest block first, current turn and guards respected", func(t *testing.T) {
		sharedSuffix := strings.Join([]string{
			"func ProcessTransaction(ctx context.Context, id string) error {",
			"    if id == \"\" { return errors.New(\"missing transaction id\") }",
			"    return commitLedgerEntry(ctx, id)",
			"}",
		}, "\n")
		sum := sha256.Sum256([]byte(sharedSuffix))
		wantMarker := "[dedup:ref sha=" + hex.EncodeToString(sum[:12]) + "]"

		payload := map[string]any{
			"model": "claude-sonnet-4-5",
			"messages": []any{
				map[string]any{"role": "system", "content": "System policy:\n" + sharedSuffix},
				map[string]any{"role": "user", "content": "First occurrence:\n" + sharedSuffix},
				map[string]any{"role": "assistant", "content": "Reviewing first copy."},
				map[string]any{"role": "user", "content": "Second occurrence:\n" + sharedSuffix},
				map[string]any{
					"role":          "user",
					"content":       "Cached copy:\n" + sharedSuffix,
					"cache_control": map[string]any{"type": "ephemeral"},
				},
				map[string]any{"role": "assistant", "content": "Moving to current turn."},
				map[string]any{"role": "user", "content": "Current turn copy:\n" + sharedSuffix},
			},
		}

		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		stats, err := eng.Apply(context.Background(), p, ApplyOptions{
			Config: DefaultConfig(),
		})
		if err != nil {
			t.Fatalf("SessionDedup Apply failed: %v", err)
		}
		if stats.CompressedTokens >= stats.OriginalTokens {
			t.Fatalf("expected token reduction, got orig=%d comp=%d", stats.OriginalTokens, stats.CompressedTokens)
		}

		// System message untouched.
		if !strings.Contains(p.Messages[0].Slots[0].Text, sharedSuffix) {
			t.Fatalf("system message must never be deduplicated")
		}
		// First non-system occurrence stays verbatim.
		if p.Messages[1].Slots[0].Text != "First occurrence:\n"+sharedSuffix {
			t.Fatalf("first occurrence must stay verbatim, got %q", p.Messages[1].Slots[0].Text)
		}
		// Second occurrence replaces ONLY the duplicate suffix with the exact 24-hex marker.
		wantSecond := "Second occurrence:\n" + wantMarker
		if p.Messages[3].Slots[0].Text != wantSecond {
			t.Fatalf("second occurrence = %q, want %q", p.Messages[3].Slots[0].Text, wantSecond)
		}
		// Cached message untouched.
		if p.Messages[4].Slots[0].Text != "Cached copy:\n"+sharedSuffix {
			t.Fatalf("cached message must remain untouched")
		}
		// Current turn untouched.
		if p.Messages[6].Slots[0].Text != "Current turn copy:\n"+sharedSuffix {
			t.Fatalf("current turn message must remain untouched")
		}
	})

	t.Run("hard OOM caps bound suffix starts and total block bytes", func(t *testing.T) {
		lines := make([]string, 2600)
		for i := range lines {
			lines[i] = fmt.Sprintf("log-entry-%04d: service=gateway status=ok latency_ms=%d", i, i%97)
		}
		huge := strings.Join(lines, "\n")

		blocks := findSessionDedupSuffixBlocks(huge, 80, 3)
		if len(blocks) == 0 {
			t.Fatalf("expected non-empty suffix blocks")
		}
		if len(blocks) > sessionDedupMaxSuffixStarts {
			t.Fatalf("suffix blocks %d exceeded maxSuffixStarts %d", len(blocks), sessionDedupMaxSuffixStarts)
		}
		var totalBytes int
		for _, b := range blocks {
			totalBytes += len(b.block)
		}
		// Allow zero overshoot above the 8 MiB hard cap.
		if totalBytes > sessionDedupMaxTotalBlockBytes {
			t.Fatalf("total block bytes %d exceeded hard cap %d", totalBytes, sessionDedupMaxTotalBlockBytes)
		}
	})

	t.Run("skips sentinel and tool error slots", func(t *testing.T) {
		shared := "alpha line one with enough text to exceed threshold easily\nbeta line two with more text\ngamma line three closing"
		payload := map[string]any{
			"model": "gpt-4o",
			"messages": []any{
				map[string]any{"role": "user", "content": "first:\n" + shared},
				map[string]any{"role": "tool", "tool_call_id": "t_err", "is_error": true, "content": "err:\n" + shared},
				map[string]any{"role": "user", "content": "secret \x00U2A_RISK_deadbeef_0\x00\n" + shared},
				map[string]any{"role": "assistant", "content": "reply"},
				map[string]any{"role": "user", "content": "next"},
			},
		}
		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		_, err := eng.Apply(context.Background(), p, ApplyOptions{Config: DefaultConfig()})
		if err != nil {
			t.Fatalf("SessionDedup Apply failed: %v", err)
		}
		if p.Messages[1].Slots[0].Text != "err:\n"+shared {
			t.Fatalf("tool error slot must not be deduplicated")
		}
		if p.Messages[2].Slots[0].Text != "secret \x00U2A_RISK_deadbeef_0\x00\n"+shared {
			t.Fatalf("sentinel-bearing slot must not be deduplicated")
		}
	})

	t.Run("LiveStartIndex protects frozen prefix from mutation", func(t *testing.T) {
		block := "alpha line one with enough text to exceed threshold easily\nbeta line two with more text\ngamma line three closing"
		payload := map[string]any{
			"model": "gpt-4o",
			"messages": []any{
				map[string]any{"role": "user", "content": "m0:\n" + block},
				map[string]any{"role": "user", "content": "m1:\n" + block},
				map[string]any{"role": "user", "content": "m2:\n" + block},
				map[string]any{"role": "assistant", "content": "reply"},
				map[string]any{"role": "user", "content": "next"},
			},
		}
		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		_, err := eng.Apply(context.Background(), p, ApplyOptions{
			Config:         DefaultConfig(),
			LiveStartIndex: 2,
		})
		if err != nil {
			t.Fatalf("SessionDedup Apply failed: %v", err)
		}
		if !strings.Contains(p.Messages[1].Slots[0].Text, block) {
			t.Fatalf("frozen prefix msg 1 (< LiveStartIndex) must not be mutated")
		}
		if !strings.Contains(p.Messages[2].Slots[0].Text, "[dedup:ref sha=") {
			t.Fatalf("live msg 2 (>= LiveStartIndex) should be deduplicated, got %q", p.Messages[2].Slots[0].Text)
		}
	})
}

func TestReadLifecycle_SupersededReadsAcrossAllProtocols(t *testing.T) {
	eng := NewReadLifecycleEngine()
	largeFileBody := strings.Repeat("package main\nfunc handler() { return }\n", 20)

	t.Run("OpenAI Chat read superseded by later edit_file", func(t *testing.T) {
		payload := map[string]any{
			"model": "gpt-4o",
			"messages": []any{
				map[string]any{"role": "user", "content": "Check internal/app.go"},
				map[string]any{
					"role": "assistant",
					"tool_calls": []any{
						map[string]any{
							"id":   "call_read_1",
							"type": "function",
							"function": map[string]any{
								"name":      "read_file",
								"arguments": `{"file_path":"./internal/app.go"}`,
							},
						},
					},
				},
				map[string]any{"role": "tool", "tool_call_id": "call_read_1", "content": largeFileBody},
				map[string]any{
					"role": "assistant",
					"tool_calls": []any{
						map[string]any{
							"id":   "call_edit_1",
							"type": "function",
							"function": map[string]any{
								"name":      "edit_file",
								"arguments": `{"path":"internal\\app.go","old":"a","new":"b"}`,
							},
						},
					},
				},
				map[string]any{"role": "tool", "tool_call_id": "call_edit_1", "content": "ok"},
				map[string]any{"role": "assistant", "content": "Updated."},
				map[string]any{"role": "user", "content": "Continue"},
			},
		}

		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		stats, err := eng.Apply(context.Background(), p, ApplyOptions{Config: DefaultConfig()})
		if err != nil {
			t.Fatalf("ReadLifecycle OpenAI failed: %v", err)
		}
		if stats.CompressedTokens >= stats.OriginalTokens {
			t.Fatalf("expected token reduction, got orig=%d comp=%d", stats.OriginalTokens, stats.CompressedTokens)
		}
		wantStub := `[read superseded: "internal/app.go" was re-read or modified later]`
		if p.Messages[2].Slots[0].Text != wantStub {
			t.Fatalf("OpenAI superseded read = %q, want %q", p.Messages[2].Slots[0].Text, wantStub)
		}
	})

	t.Run("Anthropic tool_use/tool_result superseded read keeps latest turn intact and skips errors", func(t *testing.T) {
		payload := map[string]any{
			"model": "claude-sonnet-4-5",
			"messages": []any{
				map[string]any{"role": "user", "content": "Read config.json"},
				map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{"type": "tool_use", "id": "tu_r1", "name": "Read", "input": map[string]any{"file_path": "src/config.json"}},
						map[string]any{"type": "tool_use", "id": "tu_rerr", "name": "Read", "input": map[string]any{"file_path": "src/config.json"}},
					},
				},
				map[string]any{
					"role": "user",
					"content": []any{
						map[string]any{"type": "tool_result", "tool_use_id": "tu_r1", "content": largeFileBody},
						map[string]any{"type": "tool_result", "tool_use_id": "tu_rerr", "is_error": true, "content": largeFileBody},
					},
				},
				map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{"type": "tool_use", "id": "tu_r2", "name": "view_file", "input": map[string]any{"target_file": "src/config.json"}},
					},
				},
				map[string]any{
					"role": "user",
					"content": []any{
						map[string]any{"type": "tool_result", "tool_use_id": "tu_r2", "content": largeFileBody},
					},
				},
			},
		}

		p := mustAdaptPayload(t, payload, ProtocolAnthropic)
		_, err := eng.Apply(context.Background(), p, ApplyOptions{Config: DefaultConfig()})
		if err != nil {
			t.Fatalf("ReadLifecycle Anthropic failed: %v", err)
		}
		wantStub := `[read superseded: "src/config.json" was re-read or modified later]`
		if p.Messages[2].Slots[0].Text != wantStub {
			t.Fatalf("Anthropic superseded read = %q, want %q", p.Messages[2].Slots[0].Text, wantStub)
		}
		// Error tool_result must remain verbatim.
		if p.Messages[2].Slots[1].Text != largeFileBody {
			t.Fatalf("Anthropic error tool_result must remain untouched")
		}
		// Latest turn read must remain verbatim.
		if p.Messages[4].Slots[0].Text != largeFileBody {
			t.Fatalf("Anthropic latest read must remain verbatim")
		}
	})

	t.Run("OpenAI Responses function_call and apply_patch_call supersede earlier read", func(t *testing.T) {
		payload := map[string]any{
			"model": "gpt-5.3-codex",
			"input": []any{
				map[string]any{"type": "message", "role": "user", "content": "Patch server.go"},
				map[string]any{"type": "function_call", "call_id": "fc_r1", "name": "read_file", "arguments": `{"filename":"cmd/server.go"}`},
				map[string]any{"type": "function_call_output", "call_id": "fc_r1", "output": largeFileBody},
				map[string]any{
					"type":    "apply_patch_call",
					"call_id": "ap_1",
					"input":   "*** Begin Patch\n*** Update File: cmd/server.go\n@@\n-old\n+new\n*** End Patch",
				},
				map[string]any{"type": "apply_patch_call_output", "call_id": "ap_1", "output": "applied"},
			},
		}

		p := mustAdaptPayload(t, payload, ProtocolOpenAIResponses)
		_, err := eng.Apply(context.Background(), p, ApplyOptions{Config: DefaultConfig()})
		if err != nil {
			t.Fatalf("ReadLifecycle Responses failed: %v", err)
		}
		wantStub := `[read superseded: "cmd/server.go" was re-read or modified later]`
		if p.Messages[1].Slots[0].Text != wantStub {
			t.Fatalf("Responses superseded read = %q, want %q", p.Messages[1].Slots[0].Text, wantStub)
		}
	})

	t.Run("failed write does not falsely supersede earlier successful read", func(t *testing.T) {
		payload := map[string]any{
			"model": "gpt-4o",
			"messages": []any{
				map[string]any{"role": "user", "content": "Edit main.go"},
				map[string]any{
					"role": "assistant",
					"tool_calls": []any{
						map[string]any{"id": "c_r1", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"main.go"}`}},
					},
				},
				map[string]any{"role": "tool", "tool_call_id": "c_r1", "content": largeFileBody},
				map[string]any{
					"role": "assistant",
					"tool_calls": []any{
						map[string]any{"id": "c_w1", "type": "function", "function": map[string]any{"name": "edit_file", "arguments": `{"path":"main.go"}`}},
					},
				},
				map[string]any{"role": "tool", "tool_call_id": "c_w1", "is_error": true, "content": "patch failed"},
				map[string]any{"role": "assistant", "content": "Retrying."},
				map[string]any{"role": "user", "content": "Fix it"},
			},
		}
		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		_, err := eng.Apply(context.Background(), p, ApplyOptions{Config: DefaultConfig()})
		if err != nil {
			t.Fatalf("ReadLifecycle failed-write check error: %v", err)
		}
		if p.Messages[2].Slots[0].Text != largeFileBody {
			t.Fatalf("earlier successful read must NOT be collapsed when later edit failed")
		}
	})
}

func TestHeadroom_HomogeneousJSONArrayToTabular(t *testing.T) {
	eng := NewHeadroomEngine()

	makeRows := func(n int) string {
		rows := make([]map[string]any, 0, n)
		for i := 1; i <= n; i++ {
			rows = append(rows, map[string]any{
				"id":     i,
				"name":   fmt.Sprintf("service_%d", i),
				"status": "healthy",
				"note":   fmt.Sprintf("line1\tcol\nline%d", i),
			})
		}
		b, err := json.Marshal(rows)
		if err != nil {
			t.Fatalf("marshal rows: %v", err)
		}
		return string(b)
	}

	rawJSON := makeRows(10)
	fencedJSON := "Query results:\n```json\n" + makeRows(9) + "\n```\nEnd."
	heterogeneousJSON := `[{"id":1,"a":"x"},{"id":2,"b":"y"},{"id":3,"a":"x"},{"id":4,"a":"x"},{"id":5,"a":"x"},{"id":6,"a":"x"},{"id":7,"a":"x"},{"id":8,"a":"x"}]`
	nestedJSON := `[{"id":1,"meta":{"k":1}},{"id":2,"meta":{"k":2}},{"id":3,"meta":{"k":3}},{"id":4,"meta":{"k":4}},{"id":5,"meta":{"k":5}},{"id":6,"meta":{"k":6}},{"id":7,"meta":{"k":7}},{"id":8,"meta":{"k":8}}]`
	smallJSON := makeRows(4)

	payload := map[string]any{
		"model": "gpt-5",
		"messages": []any{
			map[string]any{"role": "developer", "content": rawJSON}, // 9router#2132 MUST be skipped
			map[string]any{"role": "system", "content": rawJSON},    // system MUST be skipped
			map[string]any{"role": "tool", "tool_call_id": "t1", "content": rawJSON},
			map[string]any{"role": "assistant", "content": fencedJSON},
			map[string]any{"role": "tool", "tool_call_id": "t2", "content": heterogeneousJSON},
			map[string]any{"role": "tool", "tool_call_id": "t3", "content": nestedJSON},
			map[string]any{"role": "tool", "tool_call_id": "t4", "content": smallJSON},
			map[string]any{"role": "tool", "tool_call_id": "t5", "is_error": true, "content": rawJSON},
		},
	}

	p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
	stats, err := eng.Apply(context.Background(), p, ApplyOptions{Config: DefaultConfig()})
	if err != nil {
		t.Fatalf("Headroom Apply failed: %v", err)
	}
	if stats.CompressedTokens >= stats.OriginalTokens {
		t.Fatalf("expected token reduction, got orig=%d comp=%d", stats.OriginalTokens, stats.CompressedTokens)
	}

	// developer & system MUST stay untouched.
	if p.Messages[0].Slots[0].Text != rawJSON {
		t.Fatalf("developer message must never be compacted by Headroom")
	}
	if p.Messages[1].Slots[0].Text != rawJSON {
		t.Fatalf("system message must never be compacted by Headroom")
	}

	// Raw homogeneous JSON array -> compact tabular output with escaped \t and \n.
	gotRaw := p.Messages[2].Slots[0].Text
	if !strings.HasPrefix(gotRaw, "[10 rows]\nid\tname\tnote\tstatus\n") {
		t.Fatalf("unexpected tabular header:\n%s", gotRaw)
	}
	if !strings.Contains(gotRaw, `line1\tcol\nline1`) {
		t.Fatalf("expected escaped tab/newline in tabular cell, got:\n%s", gotRaw)
	}
	if tokencount.Estimate(gotRaw) >= tokencount.Estimate(rawJSON) {
		t.Fatalf("expected strictly fewer tokens for raw JSON tabular output")
	}

	// Fenced ```json array compacted while surrounding prose remains intact.
	gotFenced := p.Messages[3].Slots[0].Text
	if !strings.HasPrefix(gotFenced, "Query results:\n") || !strings.HasSuffix(gotFenced, "\nEnd.") {
		t.Fatalf("surrounding prose altered in fenced compaction:\n%s", gotFenced)
	}
	if !strings.Contains(gotFenced, "[9 rows]\nid\tname\tnote\tstatus\n") {
		t.Fatalf("expected fenced JSON array to be compacted to tabular format:\n%s", gotFenced)
	}

	// Heterogeneous, nested, under-MinRows, and error tool results MUST remain untouched.
	if p.Messages[4].Slots[0].Text != heterogeneousJSON {
		t.Fatalf("heterogeneous JSON array must not be compacted")
	}
	if p.Messages[5].Slots[0].Text != nestedJSON {
		t.Fatalf("nested object JSON array must not be compacted")
	}
	if p.Messages[6].Slots[0].Text != smallJSON {
		t.Fatalf("array below MinRows must not be compacted")
	}
	if p.Messages[7].Slots[0].Text != rawJSON {
		t.Fatalf("error tool result must not be compacted")
	}
}

func TestToolDesc_CompressesToolDescriptionsOnly(t *testing.T) {
	eng := NewToolDescEngine()
	verboseDesc := "Please note that it is important to make sure to actually basically provide a detailed explanation of each and every file in order to inspect `/etc/hosts` and https://example.com/api cleanly, and also remember to verify `MAX_RETRIES`."

	t.Run("OpenAI Chat compresses function.description only and keeps name/parameters/enums intact", func(t *testing.T) {
		payload := map[string]any{
			"model": "gpt-4o",
			"messages": []any{
				map[string]any{"role": "user", "content": "Run check"},
			},
			"tools": []any{
				map[string]any{
					"type": "function",
					"function": map[string]any{
						"name":        "inspect_workspace_config",
						"description": verboseDesc,
						"parameters": map[string]any{
							"type": "object",
							"properties": map[string]any{
								"mode": map[string]any{
									"type":        "string",
									"description": "Please make sure to choose basically one mode",
									"enum":        []any{"strict", "relaxed"},
								},
							},
						},
					},
				},
				map[string]any{
					"type":          "function",
					"cache_control": map[string]any{"type": "ephemeral"},
					"function": map[string]any{
						"name":        "cached_tool",
						"description": verboseDesc,
					},
				},
			},
		}

		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		stats, err := eng.Apply(context.Background(), p, ApplyOptions{
			Config:               DefaultConfig(),
			PreserveSystemPrompt: false,
			ProviderID:           "openai",
		})
		if err != nil {
			t.Fatalf("ToolDesc Apply failed: %v", err)
		}
		if stats.CompressedTokens >= stats.OriginalTokens {
			t.Fatalf("expected tool description token savings, got orig=%d comp=%d", stats.OriginalTokens, stats.CompressedTokens)
		}

		restored := mustRestoreMap(t, p)
		tools := restored["tools"].([]any)
		t0 := tools[0].(map[string]any)["function"].(map[string]any)
		gotDesc := t0["description"].(string)
		if gotDesc == verboseDesc || tokencount.Estimate(gotDesc) >= tokencount.Estimate(verboseDesc) {
			t.Fatalf("expected compressed description strictly shorter in tokens, got %q", gotDesc)
		}
		// Preserved technical tokens MUST survive verbatim.
		for _, mustKeep := range []string{"`/etc/hosts`", "https://example.com/api", "`MAX_RETRIES`"} {
			if !strings.Contains(gotDesc, mustKeep) {
				t.Fatalf("preserved token %s missing from compressed description: %q", mustKeep, gotDesc)
			}
		}
		// Name, parameters, nested property description, and enums MUST be completely untouched.
		if t0["name"] != "inspect_workspace_config" {
			t.Fatalf("tool name mutated: %v", t0["name"])
		}
		modeProp := t0["parameters"].(map[string]any)["properties"].(map[string]any)["mode"].(map[string]any)
		if modeProp["description"] != "Please make sure to choose basically one mode" {
			t.Fatalf("parameter schema description must not be mutated: %v", modeProp["description"])
		}
		enums := modeProp["enum"].([]any)
		if len(enums) != 2 || enums[0] != "strict" || enums[1] != "relaxed" {
			t.Fatalf("enum values mutated: %#v", enums)
		}

		// Tool with cache_control MUST be skipped.
		t1 := tools[1].(map[string]any)["function"].(map[string]any)
		if t1["description"] != verboseDesc {
			t.Fatalf("cached tool description must not be compressed")
		}
	})

	t.Run("Anthropic and Responses compress top-level tools[i].description and respect PreserveSystemPrompt+HasEffectiveCache", func(t *testing.T) {
		payload := map[string]any{
			"model": "claude-sonnet-4-5",
			"messages": []any{
				map[string]any{"role": "user", "content": "Hello"},
			},
			"tools": []any{
				map[string]any{
					"name":         "read_metrics",
					"description":  verboseDesc,
					"input_schema": map[string]any{"type": "object"},
				},
			},
		}

		// Provider "claude" has automatic prefix caching -> MUST skip when PreserveSystemPrompt=true.
		pSkipped := mustAdaptPayload(t, payload, ProtocolAnthropic)
		_, err := eng.Apply(context.Background(), pSkipped, ApplyOptions{
			Config:               DefaultConfig(),
			PreserveSystemPrompt: true,
			ProviderID:           "claude",
		})
		if err != nil {
			t.Fatalf("ToolDesc Apply (cached skip) failed: %v", err)
		}
		restoredSkipped := mustRestoreMap(t, pSkipped)
		if restoredSkipped["tools"].([]any)[0].(map[string]any)["description"] != verboseDesc {
			t.Fatalf("expected ToolDesc to skip when PreserveSystemPrompt && HasEffectiveCache")
		}

		// Without effective cache (provider "custom"), Anthropic tool description compresses.
		pActive := mustAdaptPayload(t, payload, ProtocolAnthropic)
		_, err = eng.Apply(context.Background(), pActive, ApplyOptions{
			Config:               DefaultConfig(),
			PreserveSystemPrompt: true,
			ProviderID:           "custom",
		})
		if err != nil {
			t.Fatalf("ToolDesc Apply (uncached) failed: %v", err)
		}
		restoredActive := mustRestoreMap(t, pActive)
		gotDesc := restoredActive["tools"].([]any)[0].(map[string]any)["description"].(string)
		if tokencount.Estimate(gotDesc) >= tokencount.Estimate(verboseDesc) {
			t.Fatalf("expected Anthropic tool description to shrink, got %q", gotDesc)
		}

		// OpenAI Responses top-level tools[i].description compresses without touching name/parameters.
		respPayload := map[string]any{
			"model": "gpt-5",
			"input": []any{
				map[string]any{"type": "message", "role": "user", "content": "Inspect"},
			},
			"tools": []any{
				map[string]any{
					"type":        "function",
					"name":        "query_logs",
					"description": verboseDesc,
					"parameters":  map[string]any{"type": "object", "properties": map[string]any{"level": map[string]any{"enum": []any{"info", "error"}}}},
				},
			},
		}
		pResp := mustAdaptPayload(t, respPayload, ProtocolOpenAIResponses)
		_, err = eng.Apply(context.Background(), pResp, ApplyOptions{
			Config:               DefaultConfig(),
			PreserveSystemPrompt: false,
			ProviderID:           "custom",
		})
		if err != nil {
			t.Fatalf("ToolDesc Apply (Responses) failed: %v", err)
		}
		restoredResp := mustRestoreMap(t, pResp)
		respTool := restoredResp["tools"].([]any)[0].(map[string]any)
		if tokencount.Estimate(respTool["description"].(string)) >= tokencount.Estimate(verboseDesc) {
			t.Fatalf("expected Responses tool description to shrink, got %q", respTool["description"])
		}
		if respTool["name"] != "query_logs" {
			t.Fatalf("Responses tool name mutated: %v", respTool["name"])
		}
	})
}

func TestAggressive_FixesModerateAgingAndThinkingOrder(t *testing.T) {
	eng := NewAggressiveEngine()

	t.Run("fixes OmniRoute bug #1 moderate aging runs Caveman full without inflating and bug #2 preserves Anthropic thinking order", func(t *testing.T) {
		verboseOldUser := "Hello, I was wondering if you could please basically provide a detailed explanation of why src/auth/session.go fails with TypeError: cannot read token and remember to make sure to check each and every handler in order to fix the issue."
		verboseOldAssistant := "I would be happy to help! After reviewing src/auth/session.go and internal/router.go, we observed TypeError: cannot read token due to the fact that the session cookie expired. We decided to refresh the signing key before retrying validation and added regression coverage across all handlers."
		validJSONAssistant := `{"status":"ok","items":[{"id":1},{"id":2}],"summary":"keep valid json untagged"}`
		moderateVerboseAssistant := "Here's a detailed review: please make sure to basically check due to the fact that it is important to verify each and every single request in order to prevent failures, and also remember to update `config.yaml`."
		moderateVerboseUser := "Could you please basically make sure to actually provide a detailed explanation of each and every single retry setting in order to avoid timeouts, and also remember to check `/etc/app.conf`?"
		latestUserPrompt := "Could you please basically keep this latest user prompt completely verbatim?"

		payload := map[string]any{
			"model":  "claude-sonnet-4-5",
			"system": "You are a helpful assistant. Please make sure to keep this system prompt untouched.",
			"messages": []any{
				// idx 0 (dist 10 -> FullSummary)
				map[string]any{"role": "user", "content": verboseOldUser},
				// idx 1 (dist 9 -> FullSummary): assistant with thinking + text + tool_use
				map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{"type": "thinking", "thinking": "internal chain of thought", "signature": "sig_1"},
						map[string]any{"type": "text", "text": verboseOldAssistant},
						map[string]any{"type": "tool_use", "id": "tu_1", "name": "read_file", "input": map[string]any{"path": "src/auth/session.go"}},
					},
				},
				// idx 2 (dist 8 -> FullSummary): pure valid JSON must remain untagged & valid JSON
				map[string]any{"role": "assistant", "content": validJSONAssistant},
				// idx 3 (dist 7 -> Moderate): assistant with ONLY thinking + tool_use (NO text block!) -> MUST NOT prepend text before thinking!
				map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{"type": "thinking", "thinking": "plan next tool call", "signature": "sig_2"},
						map[string]any{"type": "tool_use", "id": "tu_2", "name": "grep", "input": map[string]any{"q": "session"}},
					},
				},
				// idx 4 (dist 6 -> Moderate): verbose assistant -> Caveman full MUST shrink it (Bug #1 fix!)
				map[string]any{"role": "assistant", "content": moderateVerboseAssistant},
				// idx 5 (dist 5 -> Moderate): verbose user -> Caveman full MUST shrink it (Bug #1 fix!)
				map[string]any{"role": "user", "content": moderateVerboseUser},
				// idx 6 (dist 4 -> Light): whitespace normalization
				map[string]any{"role": "assistant", "content": "Light turn   \n\n\n\nwith extra blank lines"},
				// idx 7 (dist 3 -> Light): short message that must NOT inflate
				map[string]any{"role": "user", "content": "ok"},
				// idx 8 (dist 2 -> Verbatim)
				map[string]any{"role": "assistant", "content": "Please make sure to keep verbatim turn intact."},
				// idx 9 (dist 1 -> Verbatim)
				map[string]any{"role": "assistant", "content": "Recent assistant turn verbatim."},
				// idx 10 (dist 0 -> latest user turn, spared)
				map[string]any{"role": "user", "content": latestUserPrompt},
			},
		}

		p := mustAdaptPayload(t, payload, ProtocolAnthropic)
		cfg := DefaultConfig()
		stats, err := eng.Apply(context.Background(), p, ApplyOptions{
			Config:               cfg,
			PreserveSystemPrompt: true,
			AllowLossy:           true,
		})
		if err != nil {
			t.Fatalf("Aggressive Apply failed: %v", err)
		}
		if stats.CompressedTokens >= stats.OriginalTokens {
			t.Fatalf("expected Aggressive token reduction, got orig=%d comp=%d", stats.OriginalTokens, stats.CompressedTokens)
		}

		// Bug #1 verification: ModerateTurns (idx 4 assistant, idx 5 user) ACTUALLY compressed and strictly shorter!
		gotModAsst := p.Messages[4].Slots[0].Text
		if gotModAsst == moderateVerboseAssistant || tokencount.Estimate(gotModAsst) >= tokencount.Estimate(moderateVerboseAssistant) {
			t.Fatalf("Bug #1 regression: moderate assistant was not compressed shorter: %q", gotModAsst)
		}
		if !strings.Contains(gotModAsst, "`config.yaml`") {
			t.Fatalf("moderate assistant lost preserved inline code: %q", gotModAsst)
		}
		gotModUser := p.Messages[5].Slots[0].Text
		if gotModUser == moderateVerboseUser || tokencount.Estimate(gotModUser) >= tokencount.Estimate(moderateVerboseUser) {
			t.Fatalf("Bug #1 regression: moderate user was not compressed shorter: %q", gotModUser)
		}
		if !strings.Contains(gotModUser, "`/etc/app.conf`") {
			t.Fatalf("moderate user lost preserved path: %q", gotModUser)
		}

		// Light short message "ok" MUST NOT inflate with any tag.
		if p.Messages[7].Slots[0].Text != "ok" {
			t.Fatalf("short message inflated: %q", p.Messages[7].Slots[0].Text)
		}

		// Pure valid JSON in FullSummary tier MUST remain untagged and valid JSON.
		if p.Messages[2].Slots[0].Text != validJSONAssistant || !json.Valid([]byte(p.Messages[2].Slots[0].Text)) {
			t.Fatalf("valid JSON message was corrupted: %q", p.Messages[2].Slots[0].Text)
		}

		// Latest user prompt & top-level system prompt spared.
		if p.Messages[10].Slots[0].Text != latestUserPrompt {
			t.Fatalf("latest user prompt must be spared verbatim, got %q", p.Messages[10].Slots[0].Text)
		}
		if !strings.Contains(p.SystemSlots[0].Text, "Please make sure to keep this system prompt untouched.") {
			t.Fatalf("top-level system prompt must be preserved")
		}

		// Bug #2 verification on restored Anthropic JSON: thinking MUST remain block[0] in idx 1 and idx 3!
		restored := mustRestoreMap(t, p)
		msgs := restored["messages"].([]any)

		msg1Blocks := msgs[1].(map[string]any)["content"].([]any)
		if msg1Blocks[0].(map[string]any)["type"] != "thinking" || msg1Blocks[0].(map[string]any)["signature"] != "sig_1" {
			t.Fatalf("Bug #2 regression: msg[1] thinking block displaced from index 0: %#v", msg1Blocks)
		}
		if msg1Blocks[2].(map[string]any)["type"] != "tool_use" {
			t.Fatalf("msg[1] tool_use block disturbed: %#v", msg1Blocks)
		}

		msg3Blocks := msgs[3].(map[string]any)["content"].([]any)
		if len(msg3Blocks) != 2 || msg3Blocks[0].(map[string]any)["type"] != "thinking" || msg3Blocks[1].(map[string]any)["type"] != "tool_use" {
			t.Fatalf("Bug #2 regression: thinking+tool_use message was altered or got text prepended: %#v", msg3Blocks)
		}
	})

	t.Run("shape-aware tool result compressor handles all 5 shapes and protects current turn", func(t *testing.T) {
		var fileLines []string
		fileLines = append(fileLines, "import fmt")
		for i := 1; i <= 40; i++ {
			fileLines = append(fileLines, fmt.Sprintf("const item%d = %d // source code line %d", i, i, i))
		}
		fileContent := strings.Join(fileLines, "\n")

		var grepLines []string
		for i := 1; i <= 45; i++ {
			grepLines = append(grepLines, fmt.Sprintf("src/file%d.go:%d: val := queryToken(%d)", i%5, i*3, i))
		}
		grepOutput := strings.Join(grepLines, "\n")

		var shellLines []string
		shellLines = append(shellLines, "$ go test ./...")
		for i := 1; i <= 70; i++ {
			shellLines = append(shellLines, "\x1b[32mPASS\x1b[0m repeated status line")
		}
		shellLines = append(shellLines, "\x1b[31mSUMMARY: 1 passed\x1b[0m")
		shellOutput := strings.Join(shellLines, "\n")

		var jsonArr []map[string]any
		for i := 0; i < 35; i++ {
			jsonArr = append(jsonArr, map[string]any{
				"id":          i,
				"description": strings.Repeat("verbose json payload ", 4),
			})
		}
		jsonBytes, _ := json.Marshal(jsonArr)
		jsonOutput := string(jsonBytes)

		largeObj := make(map[string]any, 26)
		for i := 0; i < 26; i++ {
			largeObj[fmt.Sprintf("field_%02d", i)] = map[string]any{
				"detail": strings.Repeat("nested config payload ", 4),
				"index":  i,
			}
		}
		prettyObjBytes, _ := json.MarshalIndent(largeObj, "", "  ")
		prettyObjOutput := string(prettyObjBytes)

		var errLines []string
		errLines = append(errLines, "Error: database connection pool exhausted")
		for i := 1; i <= 25; i++ {
			errLines = append(errLines, fmt.Sprintf("    at pool.acquire (db/pool.go:%d)", i*10))
		}
		errorOutput := strings.Join(errLines, "\n")

		payload := map[string]any{
			"model": "gpt-4o",
			"messages": []any{
				map[string]any{"role": "assistant", "content": "run tools"},
				map[string]any{"role": "tool", "tool_call_id": "t_file", "content": fileContent},
				map[string]any{"role": "tool", "tool_call_id": "t_grep", "content": grepOutput},
				map[string]any{"role": "tool", "tool_call_id": "t_shell", "content": shellOutput},
				map[string]any{"role": "tool", "tool_call_id": "t_json", "content": jsonOutput},
				map[string]any{"role": "tool", "tool_call_id": "t_json_obj", "content": prettyObjOutput},
				map[string]any{"role": "tool", "tool_call_id": "t_err", "content": errorOutput},
				map[string]any{"role": "assistant", "content": "latest call"},
				map[string]any{"role": "tool", "tool_call_id": "t_cur", "content": fileContent},
			},
		}

		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		_, err := eng.Apply(context.Background(), p, ApplyOptions{
			Config:     DefaultConfig(),
			AllowLossy: true,
		})
		if err != nil {
			t.Fatalf("Aggressive tool compressor failed: %v", err)
		}

		// fileContent: head 20 + elided + tail 5
		if !strings.Contains(p.Messages[1].Slots[0].Text, "lines elided") || !strings.Contains(p.Messages[1].Slots[0].Text, "item40") {
			t.Fatalf("fileContent not compressed as expected: %s", p.Messages[1].Slots[0].Text)
		}
		// grepSearch: top 30 + more matches + unique Files list (even when lines contain Go ":=")
		if !strings.Contains(p.Messages[2].Slots[0].Text, "15 more matches") || !strings.Contains(p.Messages[2].Slots[0].Text, "Files:") {
			t.Fatalf("grepSearch not compressed as expected: %s", p.Messages[2].Slots[0].Text)
		}
		// shellOutput: ANSI stripped + consecutive dedup
		gotShell := p.Messages[3].Slots[0].Text
		if strings.Contains(gotShell, "\x1b[") || strings.Count(gotShell, "PASS repeated status line") != 1 {
			t.Fatalf("shellOutput ANSI strip + consecutive dedup failed: %q", gotShell)
		}
		// json: >2KB array -> first5 + last2 summary
		gotJSON := p.Messages[4].Slots[0].Text
		if !json.Valid([]byte(gotJSON)) || !strings.Contains(gotJSON, `"first5"`) || !strings.Contains(gotJSON, `"last2"`) {
			t.Fatalf("json array tool compressor failed: %s", gotJSON)
		}
		// json: >2KB pretty-printed object -> top 20 keys + remaining marker, valid JSON (not hijacked by fileContent!)
		gotJSONObj := p.Messages[5].Slots[0].Text
		if !json.Valid([]byte(gotJSONObj)) || !strings.Contains(gotJSONObj, `"_remaining_6_keys"`) {
			t.Fatalf("json object tool compressor failed: %s", gotJSONObj)
		}
		// errorMessage: head 10 + frames elided + tail 3
		gotErr := p.Messages[6].Slots[0].Text
		if !strings.Contains(gotErr, "frames elided") || !strings.Contains(gotErr, "db/pool.go:250") {
			t.Fatalf("errorMessage tool compressor failed: %s", gotErr)
		}
		// Current turn tool result untouched.
		if p.Messages[8].Slots[0].Text != fileContent {
			t.Fatalf("current-turn tool result must remain untouched in Aggressive")
		}
	})
}

func TestLite_FencedDiffResponsesGapUnprojectedBlocksAndGuards(t *testing.T) {
	eng := NewLiteEngine()

	t.Run("fenced unified diff context lines preserved verbatim and passes VerifyFidelity", func(t *testing.T) {
		diffBlock := "```diff\n--- a/app.go\n+++ b/app.go\n@@ -1,4 +1,4 @@\n line1\n \n-oldLine   \n+newLine   \n\n\n\n line4\n```"
		content := "Review diff   \n\n\n\n" + diffBlock + "\n\n\n\nDone   "
		payload := map[string]any{
			"model": "gpt-4o",
			"messages": []any{
				map[string]any{"role": "user", "content": content},
			},
		}

		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		before, err := p.Clone()
		if err != nil {
			t.Fatalf("Clone failed: %v", err)
		}

		_, err = eng.Apply(context.Background(), p, ApplyOptions{Config: DefaultConfig()})
		if err != nil {
			t.Fatalf("Lite Apply failed: %v", err)
		}

		got := p.Messages[0].Slots[0].Text
		if !strings.Contains(got, diffBlock) {
			t.Fatalf("fenced unified diff block was mutated:\ngot:\n%q\nwant substring:\n%q", got, diffBlock)
		}
		if !strings.HasPrefix(got, "Review diff\n\n```diff") || !strings.HasSuffix(got, "\n\nDone") {
			t.Fatalf("prose outside fence was not normalized as expected: %q", got)
		}
		fid := VerifyFidelity(before, p, DefaultConfig().Guardrails.FidelityGate)
		if !fid.Passed {
			t.Fatalf("VerifyFidelity failed after Lite whitespace normalization: %+v", fid)
		}
	})

	t.Run("non-adjacent Responses messages and unprojected server_tool_use blocks are never dropped", func(t *testing.T) {
		respPayload := map[string]any{
			"model": "gpt-5",
			"input": []any{
				map[string]any{"type": "message", "role": "user", "content": "check status"},
				map[string]any{"type": "reasoning", "summary": []any{map[string]any{"type": "summary_text", "text": "thinking"}}},
				map[string]any{"type": "message", "role": "user", "content": "check status"},
				map[string]any{"type": "message", "role": "assistant", "content": "done"},
				map[string]any{"type": "message", "role": "user", "content": "next"},
			},
		}
		pResp := mustAdaptPayload(t, respPayload, ProtocolOpenAIResponses)
		_, err := eng.Apply(context.Background(), pResp, ApplyOptions{Config: DefaultConfig()})
		if err != nil {
			t.Fatalf("Lite Responses Apply failed: %v", err)
		}
		if pResp.Messages[1].Dropped {
			t.Fatalf("non-adjacent Responses user message separated by reasoning item must NOT be dropped")
		}

		// Anthropic message carrying unprojected server_tool_use block alongside identical text.
		anthPayload := map[string]any{
			"model": "claude-sonnet-4-5",
			"messages": []any{
				map[string]any{"role": "system", "content": "same sys"},
				map[string]any{
					"role": "system",
					"content": []any{
						map[string]any{"type": "text", "text": "same sys"},
						map[string]any{"type": "server_tool_use", "id": "stu_sys", "name": "web_search"},
					},
				},
				map[string]any{"role": "assistant", "content": "same text"},
				map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{"type": "text", "text": "same text"},
						map[string]any{"type": "server_tool_use", "id": "stu_1", "name": "web_search"},
					},
				},
				map[string]any{"role": "assistant", "content": "later"},
				map[string]any{"role": "user", "content": "current"},
			},
		}
		pAnth := mustAdaptPayload(t, anthPayload, ProtocolAnthropic)
		_, err = eng.Apply(context.Background(), pAnth, ApplyOptions{
			Config:               DefaultConfig(),
			PreserveSystemPrompt: false,
		})
		if err != nil {
			t.Fatalf("Lite Anthropic Apply failed: %v", err)
		}
		if pAnth.Messages[1].Dropped {
			t.Fatalf("system message containing unprojected server_tool_use block must NOT be dropped")
		}
		if pAnth.Messages[3].Dropped {
			t.Fatalf("assistant message containing unprojected server_tool_use block must NOT be dropped")
		}
	})

	t.Run("cached media inside Anthropic tool_result retains HasMedia and Responses array output replaces input_image", func(t *testing.T) {
		anthPayload := map[string]any{
			"model": "claude-sonnet-4-5",
			"messages": []any{
				map[string]any{
					"role": "user",
					"content": []any{
						map[string]any{
							"type":        "tool_result",
							"tool_use_id": "tu_img",
							"content": []any{
								map[string]any{
									"type": "image",
									"source": map[string]any{
										"type":       "base64",
										"media_type": "image/jpeg",
										"data":       "AAAA",
									},
								},
								map[string]any{
									"type":          "image",
									"cache_control": map[string]any{"type": "ephemeral"},
									"source": map[string]any{
										"type":       "base64",
										"media_type": "image/png",
										"data":       "BBBB",
									},
								},
							},
						},
					},
				},
			},
		}
		pAnth := mustAdaptPayload(t, anthPayload, ProtocolAnthropic)
		// Force message-level HasCacheControl=false to exercise sub-part cache guard directly.
		pAnth.Messages[0].HasCacheControl = false
		cfg := DefaultConfig()
		cfg.Lite.ReplaceNonVisionImages = true
		_, err := eng.Apply(context.Background(), pAnth, ApplyOptions{
			Config:         cfg,
			SupportsVision: boolPtr(false),
		})
		if err != nil {
			t.Fatalf("Lite Anthropic image Apply failed: %v", err)
		}
		if !pAnth.Messages[0].HasMedia {
			t.Fatalf("msg.HasMedia must remain true when a cached image sub-part survives inside tool_result")
		}

		// OpenAI Responses array tool output containing input_image.
		respPayload := map[string]any{
			"model": "gpt-5",
			"input": []any{
				map[string]any{"type": "message", "role": "user", "content": "screenshot"},
				map[string]any{"type": "function_call", "call_id": "fc_img", "name": "capture", "arguments": `{}`},
				map[string]any{
					"type":    "function_call_output",
					"call_id": "fc_img",
					"output": []any{
						map[string]any{"type": "input_text", "text": "captured"},
						map[string]any{"type": "input_image", "image_url": "data:image/webp;base64,UklGRh4="},
					},
				},
			},
		}
		pResp := mustAdaptPayload(t, respPayload, ProtocolOpenAIResponses)
		_, err = eng.Apply(context.Background(), pResp, ApplyOptions{
			Config:         cfg,
			SupportsVision: boolPtr(false),
		})
		if err != nil {
			t.Fatalf("Lite Responses tool output image Apply failed: %v", err)
		}
		restored := mustRestoreMap(t, pResp)
		outItem := restored["input"].([]any)[2].(map[string]any)
		outParts := outItem["output"].([]any)
		imgRepl := outParts[1].(map[string]any)
		if imgRepl["type"] != "input_text" || imgRepl["text"] != "[image: webp]" {
			t.Fatalf("expected Responses tool output input_image replaced with [image: webp], got %#v", imgRepl)
		}
	})

	t.Run("LiveStartIndex and cache_control guard Lite, Headroom, and Aggressive", func(t *testing.T) {
		rows := make([]map[string]any, 10)
		for i := range rows {
			rows[i] = map[string]any{"id": i + 1, "name": fmt.Sprintf("svc_%d", i+1), "status": "ok"}
		}
		rawTable, _ := json.Marshal(rows)
		tableStr := string(rawTable)
		verboseProse := "Please make sure to basically provide a detailed explanation of each and every single setting in order to avoid errors,   \n\n\n\nand remember to check `/etc/hosts`."

		makePayload := func() *AdaptedPayload {
			return mustAdaptPayload(t, map[string]any{
				"model": "gpt-4o",
				"messages": []any{
					map[string]any{"role": "user", "content": verboseProse},                                                                         // idx 0: < LiveStartIndex (2)
					map[string]any{"role": "tool", "tool_call_id": "t0", "content": tableStr},                                                       // idx 1: < LiveStartIndex (2)
					map[string]any{"role": "user", "content": verboseProse, "cache_control": map[string]any{"type": "ephemeral"}},                   // idx 2: cached
					map[string]any{"role": "tool", "tool_call_id": "t2", "content": tableStr, "cache_control": map[string]any{"type": "ephemeral"}}, // idx 3: cached
					map[string]any{"role": "assistant", "content": "ack"},
					map[string]any{"role": "user", "content": "final prompt"},
				},
			}, ProtocolOpenAIChat)
		}

		// Lite
		pLite := makePayload()
		_, err := NewLiteEngine().Apply(context.Background(), pLite, ApplyOptions{Config: DefaultConfig(), LiveStartIndex: 2, AllowLossy: true})
		if err != nil {
			t.Fatalf("Lite guard check failed: %v", err)
		}
		if pLite.Messages[0].Slots[0].Text != verboseProse || pLite.Messages[2].Slots[0].Text != verboseProse {
			t.Fatalf("Lite mutated frozen or cached message")
		}

		// Headroom
		pHead := makePayload()
		_, err = NewHeadroomEngine().Apply(context.Background(), pHead, ApplyOptions{Config: DefaultConfig(), LiveStartIndex: 2})
		if err != nil {
			t.Fatalf("Headroom guard check failed: %v", err)
		}
		if pHead.Messages[1].Slots[0].Text != tableStr || pHead.Messages[3].Slots[0].Text != tableStr {
			t.Fatalf("Headroom mutated frozen or cached JSON table")
		}

		// Aggressive
		pAgg := makePayload()
		cfg := DefaultConfig()
		cfg.Aggressive.VerbatimTurns = 1
		cfg.Aggressive.LightTurns = 1
		cfg.Aggressive.ModerateTurns = 2
		_, err = NewAggressiveEngine().Apply(context.Background(), pAgg, ApplyOptions{Config: cfg, LiveStartIndex: 2, AllowLossy: true})
		if err != nil {
			t.Fatalf("Aggressive guard check failed: %v", err)
		}
		if pAgg.Messages[0].Slots[0].Text != verboseProse || pAgg.Messages[2].Slots[0].Text != verboseProse {
			t.Fatalf("Aggressive mutated frozen or cached message")
		}
	})
}

func TestAggressive_ReviewRegressionFixes(t *testing.T) {
	eng := NewAggressiveEngine()

	t.Run("unicode U+0130 before error ts never panics and slices cleanly", func(t *testing.T) {
		// U+0130 (2 UTF-8 bytes) expands to 3 bytes under strings.ToLower; repeating it
		// forces strings.ToLower index past len(original) if lower-index is misused on original.
		prefix := strings.Repeat("\u0130", 40)
		text := prefix + " error TS2304: Cannot find name Foo"
		snippets := extractAggressiveErrorSnippets(text)
		if len(snippets) != 1 || !strings.HasPrefix(snippets[0], "error TS2304") {
			t.Fatalf("expected clean error TS2304 snippet without panic, got %#v", snippets)
		}

		// Also verify end-to-end through AggressiveEngine FullSummary aging.
		longOld := prefix + " Please inspect src/app.ts where we hit error TS2304: Cannot find name Foo across multiple modules and repeated verbose context " + strings.Repeat("extra context ", 25)
		payload := map[string]any{
			"model": "gpt-4o",
			"messages": []any{
				map[string]any{"role": "assistant", "content": longOld},
				map[string]any{"role": "user", "content": "turn 1"},
				map[string]any{"role": "assistant", "content": "turn 2"},
				map[string]any{"role": "user", "content": "latest"},
			},
		}
		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		cfg := DefaultConfig()
		cfg.Aggressive.VerbatimTurns = 1
		cfg.Aggressive.LightTurns = 1
		cfg.Aggressive.ModerateTurns = 2
		if _, err := eng.Apply(context.Background(), p, ApplyOptions{Config: cfg, AllowLossy: true}); err != nil {
			t.Fatalf("Aggressive Apply failed on U+0130 input: %v", err)
		}
		if !strings.Contains(p.Messages[0].Slots[0].Text, "error TS2304") {
			t.Fatalf("expected error TS2304 preserved in summary, got %q", p.Messages[0].Slots[0].Text)
		}
	})

	t.Run("shell dedup runs before tail slice and bash tracebacks route to errorMessage", func(t *testing.T) {
		var progressLines []string
		progressLines = append(progressLines, "$ ./build.sh")
		progressLines = append(progressLines, "DIAGNOSTIC_MARKER: compiling module auth")
		for i := 0; i < 70; i++ {
			progressLines = append(progressLines, "downloading artifact...")
		}
		progressLines = append(progressLines, "build finished")
		shellWithDiag := strings.Join(progressLines, "\n")

		var pyTrace []string
		pyTrace = append(pyTrace, "Traceback (most recent call last):")
		for i := 1; i <= 65; i++ {
			pyTrace = append(pyTrace, fmt.Sprintf("  File \"src/mod_%02d.py\", line %d, in step_%02d", i, i*2, i))
		}
		pyTrace = append(pyTrace, "ValueError: invalid auth payload")
		bashTraceback := strings.Join(pyTrace, "\n")

		payload := map[string]any{
			"model": "gpt-4o",
			"messages": []any{
				map[string]any{
					"role": "assistant",
					"tool_calls": []any{
						map[string]any{"id": "sh_1", "type": "function", "function": map[string]any{"name": "bash", "arguments": `{"command":"./build.sh"}`}},
						map[string]any{"id": "sh_2", "type": "function", "function": map[string]any{"name": "bash", "arguments": `{"command":"python app.py"}`}},
					},
				},
				map[string]any{"role": "tool", "tool_call_id": "sh_1", "content": shellWithDiag},
				map[string]any{"role": "tool", "tool_call_id": "sh_2", "content": bashTraceback},
				map[string]any{"role": "assistant", "content": "done"},
				map[string]any{"role": "user", "content": "next"},
			},
		}
		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		_, err := eng.Apply(context.Background(), p, ApplyOptions{Config: DefaultConfig(), AllowLossy: true})
		if err != nil {
			t.Fatalf("Aggressive Apply failed: %v", err)
		}

		gotShell := p.Messages[1].Slots[0].Text
		if !strings.Contains(gotShell, "DIAGNOSTIC_MARKER: compiling module auth") {
			t.Fatalf("shell dedup-before-tail lost early diagnostic: %q", gotShell)
		}
		if strings.Count(gotShell, "downloading artifact...") != 1 {
			t.Fatalf("expected consecutive progress lines collapsed to 1, got %q", gotShell)
		}

		gotTrace := p.Messages[2].Slots[0].Text
		if !strings.HasPrefix(gotTrace, "Traceback (most recent call last):") {
			t.Fatalf("bash traceback header was wiped by shell tail: %q", gotTrace)
		}
		if !strings.Contains(gotTrace, "frames elided") || !strings.Contains(gotTrace, "ValueError: invalid auth payload") {
			t.Fatalf("bash traceback was not routed to errorMessage strategy: %q", gotTrace)
		}
	})

	t.Run("final decision skips closing code fences and SummarizerEnabled compacts oversized message", func(t *testing.T) {
		endsWithFence := "Reviewed src/pool.go and resolved the connection leak by closing idle handles in cleanup.\n\n```go\nfunc cleanup() {\n\tcloseIdle()\n}\n```"
		decision := extractAggressiveFinalDecision(endsWithFence)
		if decision == "" || strings.HasPrefix(decision, "```") || strings.HasPrefix(decision, "~~~") {
			t.Fatalf("extractAggressiveFinalDecision picked fence delimiter: %q", decision)
		}
		if !strings.Contains(decision, "closing idle handles") {
			t.Fatalf("expected prose decision extracted outside code fence, got %q", decision)
		}

		oversized := "Reviewed internal/cache.go and found Error: cache eviction stalled. " +
			strings.Repeat("Verbose historical diagnostic narrative repeating background details. ", 60) +
			"Final decision: increased eviction batch size to 64."
		payload := map[string]any{
			"model": "gpt-4o",
			"messages": []any{
				map[string]any{"role": "assistant", "content": oversized}, // distance 2 -> verbatim tier, compressed by SummarizerEnabled!
				map[string]any{"role": "assistant", "content": "recent ack"},
				map[string]any{"role": "user", "content": "latest prompt"},
			},
		}
		p := mustAdaptPayload(t, payload, ProtocolOpenAIChat)
		cfg := DefaultConfig()
		cfg.Aggressive.SummarizerEnabled = true
		cfg.Aggressive.MaxTokensPerMessage = 80
		cfg.Aggressive.VerbatimTurns = 5

		stats, err := eng.Apply(context.Background(), p, ApplyOptions{Config: cfg, AllowLossy: true})
		if err != nil {
			t.Fatalf("Aggressive SummarizerEnabled Apply failed: %v", err)
		}
		got := p.Messages[0].Slots[0].Text
		if !strings.HasPrefix(got, "[COMPRESSED:summary]") || tokencount.Estimate(got) >= tokencount.Estimate(oversized) {
			t.Fatalf("expected SummarizerEnabled to summarize oversized message shorter, got %q", got)
		}
		if stats.CompressedTokens >= stats.OriginalTokens {
			t.Fatalf("expected token savings with SummarizerEnabled, got orig=%d comp=%d", stats.OriginalTokens, stats.CompressedTokens)
		}
	})
}

func TestCompanions_AllSixEnginesIdempotent(t *testing.T) {
	sharedBlock := strings.Join([]string{
		"func ValidateOrder(ctx context.Context, id string) error {",
		"    if id == \"\" { return errors.New(\"empty order id\") }",
		"    return verifyLedger(ctx, id)",
		"}",
	}, "\n")
	rows := make([]map[string]any, 10)
	for i := range rows {
		rows[i] = map[string]any{"id": i + 1, "name": fmt.Sprintf("worker_%d", i+1), "status": "ready"}
	}
	tableJSON, _ := json.Marshal(rows)

	cases := []struct {
		name    string
		engine  Engine
		payload map[string]any
		opts    ApplyOptions
	}{
		{
			name:   "lite",
			engine: NewLiteEngine(),
			payload: map[string]any{
				"model": "gpt-4o",
				"messages": []any{
					map[string]any{"role": "user", "content": "hello   \n\n\n\nworld"},
					map[string]any{"role": "assistant", "content": "call"},
					map[string]any{"role": "tool", "tool_call_id": "t1", "content": strings.Repeat("row item line\n", 40)},
					map[string]any{"role": "assistant", "content": "done"},
					map[string]any{"role": "user", "content": "next"},
				},
			},
			opts: func() ApplyOptions {
				cfg := DefaultConfig()
				cfg.Lite.MaxToolLength = 300
				return ApplyOptions{Config: cfg, AllowLossy: true}
			}(),
		},
		{
			name:   "session-dedup",
			engine: NewSessionDedupEngine(),
			payload: map[string]any{
				"model": "gpt-4o",
				"messages": []any{
					map[string]any{"role": "user", "content": "first:\n" + sharedBlock},
					map[string]any{"role": "user", "content": "second:\n" + sharedBlock},
					map[string]any{"role": "assistant", "content": "ack"},
					map[string]any{"role": "user", "content": "latest"},
				},
			},
			opts: ApplyOptions{Config: DefaultConfig()},
		},
		{
			name:   "read-lifecycle",
			engine: NewReadLifecycleEngine(),
			payload: map[string]any{
				"model": "gpt-4o",
				"messages": []any{
					map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "r1", "type": "function", "function": map[string]any{"name": "read_file", "arguments": `{"path":"a.go"}`}}}},
					map[string]any{"role": "tool", "tool_call_id": "r1", "content": strings.Repeat("package a\nfunc f() {}\n", 15)},
					map[string]any{"role": "assistant", "tool_calls": []any{map[string]any{"id": "w1", "type": "function", "function": map[string]any{"name": "edit_file", "arguments": `{"path":"a.go"}`}}}},
					map[string]any{"role": "tool", "tool_call_id": "w1", "content": "ok"},
					map[string]any{"role": "assistant", "content": "done"},
					map[string]any{"role": "user", "content": "next"},
				},
			},
			opts: ApplyOptions{Config: DefaultConfig()},
		},
		{
			name:   "headroom",
			engine: NewHeadroomEngine(),
			payload: map[string]any{
				"model": "gpt-4o",
				"messages": []any{
					map[string]any{"role": "tool", "tool_call_id": "h1", "content": string(tableJSON)},
					map[string]any{"role": "assistant", "content": "ok"},
				},
			},
			opts: ApplyOptions{Config: DefaultConfig()},
		},
		{
			name:   "tool-desc",
			engine: NewToolDescEngine(),
			payload: map[string]any{
				"model": "gpt-4o",
				"messages": []any{
					map[string]any{"role": "user", "content": "hi"},
				},
				"tools": []any{
					map[string]any{
						"type": "function",
						"function": map[string]any{
							"name":        "run_check",
							"description": "Please make sure to actually basically provide a detailed explanation of each and every check in order to verify status.",
						},
					},
				},
			},
			opts: ApplyOptions{Config: DefaultConfig(), PreserveSystemPrompt: false, ProviderID: "custom"},
		},
		{
			name:   "aggressive",
			engine: NewAggressiveEngine(),
			payload: map[string]any{
				"model": "gpt-4o",
				"messages": []any{
					map[string]any{"role": "assistant", "content": "I would be happy to help! After reviewing src/app.go we observed Error: timeout expired. We decided to increase timeout to 30s and add retries."},
					map[string]any{"role": "user", "content": "Could you please basically make sure to provide a detailed explanation of each and every retry option?"},
					map[string]any{"role": "assistant", "content": "Light   \n\n\n\ncontent"},
					map[string]any{"role": "assistant", "content": "recent"},
					map[string]any{"role": "user", "content": "latest"},
				},
			},
			opts: func() ApplyOptions {
				cfg := DefaultConfig()
				cfg.Aggressive.VerbatimTurns = 1
				cfg.Aggressive.LightTurns = 2
				cfg.Aggressive.ModerateTurns = 3
				return ApplyOptions{Config: cfg, AllowLossy: true}
			}(),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := mustAdaptPayload(t, tc.payload, ProtocolOpenAIChat)
			s1, err := tc.engine.Apply(context.Background(), p, tc.opts)
			if err != nil {
				t.Fatalf("first Apply failed: %v", err)
			}
			if s1.CompressedTokens >= s1.OriginalTokens {
				t.Fatalf("expected first Apply to compress: orig=%d comp=%d", s1.OriginalTokens, s1.CompressedTokens)
			}
			afterFirst, err := p.Restore()
			if err != nil {
				t.Fatalf("Restore after first Apply failed: %v", err)
			}

			s2, err := tc.engine.Apply(context.Background(), p, tc.opts)
			if err != nil {
				t.Fatalf("second Apply failed: %v", err)
			}
			if s2.CompressedTokens != s2.OriginalTokens {
				t.Fatalf("second Apply not idempotent: orig=%d comp=%d techniques=%v", s2.OriginalTokens, s2.CompressedTokens, s2.TechniquesUsed)
			}
			afterSecond, err := p.Restore()
			if err != nil {
				t.Fatalf("Restore after second Apply failed: %v", err)
			}
			if string(afterFirst) != string(afterSecond) {
				t.Fatalf("second Apply mutated payload:\nfirst:  %s\nsecond: %s", string(afterFirst), string(afterSecond))
			}
		})
	}
}
