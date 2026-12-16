package compression

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"
)

func TestPreservation_ProtectsCodeFencesSystemReminderMathAndPaths(t *testing.T) {
	input := strings.Join([]string{
		"---",
		"title: Compression Spec",
		"version: 1.0",
		"---",
		"",
		"# Overview Section",
		"",
		"<system-reminder>NEVER drop constraints or invert negations.</system-reminder>",
		"<instructions>Keep all XML envelopes verbatim.</instructions>",
		"<project-instructions>Follow repository style rules.</project-instructions>",
		"",
		"Please inspect the code fence below:",
		"```go",
		"package main",
		"func main() { println(\"hello\") }",
		"```",
		"",
		"And an unclosed fence stays literal:",
		"~~~txt",
		"not closed here",
		"",
		"Math block:",
		"$$E = mc^2$$",
		`\[a^2 + b^2 = c^2\]`,
		`\begin{equation}\sum_{i=1}^n i = \frac{n(n+1)}{2}\end{equation}`,
		"",
		"Inline math $x+1$ and $a_i + b_i$ must be preserved, while currency $5 and $10 must NOT be treated as math.",
		"",
		"| Name | Value |",
		"| --- | --- |",
		"| API | ok |",
		"",
		"Check `inline_code()`, [Docs](https://docs.example.com/guide \"Guide\"), and https://api.example.com/v2/status.",
		"Constants MAX_RETRY_COUNT, env process.env.API_BASE_URL and $DATABASE_URL and $HOME/$USER, version v2.4.1-rc.1.",
		"Identifiers client.http.send() and computeHash(payload).",
		"Paths: /usr/local/bin/unified2api ./internal/compression/preservation.go and C:\\Users\\dev\\project\\main.go",
		"TypeError: cannot read property of undefined",
		"    at handleRequest (/srv/app/handler.js:42:11)",
	}, "\n")

	// Must run preservation scan even when customPatterns is nil/empty.
	masked, blocks, warnings := ExtractPreserved(input, nil)
	if len(warnings) != 0 {
		t.Fatalf("expected no warnings for built-in extraction, got %v", warnings)
	}
	if len(blocks) == 0 {
		t.Fatalf("expected preserved blocks to be extracted even with empty customPatterns")
	}

	kinds := make(map[string][]string)
	for _, b := range blocks {
		if !strings.HasPrefix(b.Sentinel, "\x00U2A_PRESERVE_") || !strings.HasSuffix(b.Sentinel, "\x00") {
			t.Fatalf("unexpected sentinel format: %q", b.Sentinel)
		}
		if !strings.Contains(masked, b.Sentinel) {
			t.Fatalf("expected masked text to contain sentinel %q for kind %s", b.Sentinel, b.Kind)
		}
		kinds[b.Kind] = append(kinds[b.Kind], b.Original)
	}

	requiredKinds := []string{
		"frontmatter",
		"system_instruction",
		"fenced_code",
		"math_block",
		"latex_block",
		"math_inline",
		"markdown_heading",
		"markdown_table",
		"inline_code",
		"markdown_link",
		"url",
		"const_case",
		"env_var",
		"version",
		"dotted_identifier",
		"function_call",
		"file_path",
		"error_message",
	}
	for _, k := range requiredKinds {
		if len(kinds[k]) == 0 {
			t.Errorf("expected at least one preserved block of kind %q, got none (all kinds: %v)", k, kinds)
		}
	}

	// Verify all three XML envelopes were extracted.
	if len(kinds["system_instruction"]) != 3 {
		t.Errorf("expected 3 system_instruction envelopes, got %d: %v", len(kinds["system_instruction"]), kinds["system_instruction"])
	}

	// Verify currency "$5 and $10" was NOT masked as math_inline.
	if !strings.Contains(masked, "$5 and $10") {
		t.Errorf("expected currency \"$5 and $10\" to remain unmasked, got masked text:\n%s", masked)
	}
	for _, m := range kinds["math_inline"] {
		if strings.Contains(m, "$5") || strings.Contains(m, "$10") || strings.Contains(m, "$HOME") {
			t.Errorf("non-math token matched as math_inline: %q", m)
		}
	}
	allEnv := strings.Join(kinds["env_var"], " ")
	for _, wantEnv := range []string{"process.env.API_BASE_URL", "$DATABASE_URL", "$HOME", "$USER"} {
		if !strings.Contains(allEnv, wantEnv) {
			t.Errorf("expected env var %q in env_var blocks, got %v", wantEnv, kinds["env_var"])
		}
	}

	// Verify unclosed fence stayed literal.
	if !strings.Contains(masked, "~~~txt\nnot closed here") {
		t.Errorf("expected unclosed fence to remain literal in masked text")
	}

	// Verify Unix and Windows paths were both captured.
	allPaths := strings.Join(kinds["file_path"], " ")
	for _, wantPath := range []string{"/usr/local/bin/unified2api", "./internal/compression/preservation.go", `C:\Users\dev\project\main.go`} {
		if !strings.Contains(allPaths, wantPath) {
			t.Errorf("expected path %q to be preserved in file_path blocks, got %v", wantPath, kinds["file_path"])
		}
	}

	// Restore must reproduce original byte-identically.
	restored := RestorePreserved(masked, blocks)
	if restored != input {
		t.Fatalf("RestorePreserved did not match original byte-identically.\nwant:\n%s\ngot:\n%s", input, restored)
	}

	// ValidatePreservation passes on identical restored text.
	validRes := ValidatePreservation(input, restored, blocks)
	if !validRes.Valid || len(validRes.Errors) != 0 {
		t.Fatalf("expected valid preservation, got %+v", validRes)
	}

	// ValidatePreservation fails if a critical preserved block is corrupted.
	corrupted := strings.Replace(restored, "https://api.example.com/v2/status", "https://broken.invalid", 1)
	badRes := ValidatePreservation(input, corrupted, blocks)
	if badRes.Valid || len(badRes.Errors) == 0 {
		t.Fatalf("expected ValidatePreservation to reject corrupted URL, got %+v", badRes)
	}

	// ValidatePreservation MUST reject empty output even when len(blocks) == 0.
	emptyRes := ValidatePreservation("just plain prose with no special tokens", "   \n\t ", nil)
	if emptyRes.Valid || len(emptyRes.Errors) == 0 {
		t.Fatalf("expected ValidatePreservation to reject empty output with 0 blocks, got %+v", emptyRes)
	}
	if !strings.Contains(strings.Join(emptyRes.Errors, "; "), "compressed output is empty") {
		t.Fatalf("expected 'compressed output is empty' error, got %v", emptyRes.Errors)
	}

	// ValidatePreservation warns when compressed text is longer than original.
	longerRes := ValidatePreservation("short text", "short text that became much longer", nil)
	if !longerRes.Valid {
		t.Fatalf("expected longer text without missing blocks to stay Valid=true, got %+v", longerRes)
	}
	if !strings.Contains(strings.Join(longerRes.Warnings, "; "), "compressed text is longer than original") {
		t.Fatalf("expected length warning, got %v", longerRes.Warnings)
	}
}

func TestPreservation_CustomRegexTimeoutSafety(t *testing.T) {
	// Catastrophic backtracking pattern on adversarial input must time out quickly and fail-open.
	adversarial := strings.Repeat("a", 40) + "!" + " KEEP_TAG_123"
	patterns := []string{
		`[unclosed-invalid-regex(`,
		`(a+)+$`,
		`KEEP_TAG_\d+`,
	}

	start := time.Now()
	masked, blocks, warnings := ExtractPreserved(adversarial, patterns)
	elapsed := time.Since(start)

	if elapsed > 2*time.Second {
		t.Fatalf("ExtractPreserved took too long on catastrophic regex: %v", elapsed)
	}
	if len(warnings) < 2 {
		t.Fatalf("expected at least 2 warnings (invalid regex + timeout), got %d: %v", len(warnings), warnings)
	}

	foundCustom := false
	for _, b := range blocks {
		if b.Kind == "custom" && b.Original == "KEEP_TAG_123" {
			foundCustom = true
		}
	}
	if !foundCustom {
		t.Fatalf("expected valid custom pattern KEEP_TAG_123 to still be preserved after invalid/timeout patterns, blocks=%+v", blocks)
	}
	if restored := RestorePreserved(masked, blocks); restored != adversarial {
		t.Fatalf("RestorePreserved failed after custom patterns: want %q, got %q", adversarial, restored)
	}
}

func TestRiskGate_MasksSecretsAcrossMessagesToolResultsAndInstructions(t *testing.T) {
	pemKey := "-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEAtestkeymaterial1234567890\n-----END RSA PRIVATE KEY-----"
	k8sSecret := "apiVersion: v1\nkind: Secret\nmetadata:\n  name: prod-db\ndata:\n  password: c2VjcmV0\n"
	ddlMigration := "CREATE TABLE accounts (id INT PRIMARY KEY);\nALTER TABLE accounts ADD COLUMN balance BIGINT;"

	// 1. Anthropic payload: system + tool_result + user message.
	anthropicBody := fmt.Sprintf(`{
		"model": "claude-sonnet-4",
		"system": "System config api_key=super_secret_sys_key_999 and %s",
		"messages": [
			{
				"role": "user",
				"content": [
					{"type": "text", "text": "Deploy this manifest:\n%s"},
					{"type": "tool_result", "tool_use_id": "tu_1", "content": "Token sk-proj-abcdefghijklmnop123456 and AKIAIOSFODNN7EXAMPLE and xoxb-123456789012-abcdefghij and ghp_abcdefghijklmnopqrstuvwxyz1234 and Bearer eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9"}
				]
			},
			{
				"role": "assistant",
				"content": [
					{"type": "text", "text": "Migration:\n%s"}
				]
			}
		]
	}`, strings.ReplaceAll(pemKey, "\n", `\n`), strings.ReplaceAll(k8sSecret, "\n", `\n`), strings.ReplaceAll(ddlMigration, "\n", `\n`))

	pAnthropic, ok, err := AdaptBody([]byte(anthropicBody), ProtocolAnthropic)
	if err != nil || !ok {
		t.Fatalf("AdaptBody anthropic failed: ok=%v err=%v", ok, err)
	}

	origAnthropicBytes, err := pAnthropic.Restore()
	if err != nil {
		t.Fatalf("original anthropic Restore failed: %v", err)
	}

	state, stats := ApplyRiskMask(pAnthropic, RiskGateConfig{Enabled: true})
	if stats.MaskedCount < 6 {
		t.Fatalf("expected at least 6 masked risk spans across system/messages/tool_result, got %+v", stats)
	}

	// Verify secrets are masked across system, user message, tool_result, and assistant message.
	for _, slot := range pAnthropic.AllTextSlots(true) {
		for _, leaked := range []string{
			"super_secret_sys_key_999",
			"BEGIN RSA PRIVATE KEY",
			"kind: Secret",
			"sk-proj-abcdefghijklmnop123456",
			"AKIAIOSFODNN7EXAMPLE",
			"xoxb-123456789012-abcdefghij",
			"ghp_abcdefghijklmnopqrstuvwxyz1234",
			"eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9",
			"CREATE TABLE accounts",
		} {
			if strings.Contains(slot.Text, leaked) {
				t.Errorf("risk secret %q leaked unmasked in slot %+v", leaked, slot)
			}
		}
	}

	// Restore must return byte-identical content.
	state.Restore(pAnthropic)
	restoredAnthropicBytes, err := pAnthropic.Restore()
	if err != nil {
		t.Fatalf("restored anthropic Restore failed: %v", err)
	}
	if string(restoredAnthropicBytes) != string(origAnthropicBytes) {
		t.Fatalf("Anthropic RiskGate Restore did not reproduce original payload byte-identically.\nwant: %s\ngot:  %s", origAnthropicBytes, restoredAnthropicBytes)
	}

	// 2. OpenAI Responses payload: top-level instructions + input message + function_call_output.
	responsesBody := `{
		"model": "gpt-5.4",
		"instructions": "Use access_token=resp_secret_token_987654 for auth",
		"input": [
			{"type": "message", "role": "user", "content": [{"type": "input_text", "text": "Check password: my_top_secret_pass"}]},
			{"type": "function_call", "call_id": "fc_1", "name": "bash", "arguments": "{\"command\":\"env\"}"},
			{"type": "function_call_output", "call_id": "fc_1", "output": "auth_token=tool_out_secret_555555"}
		]
	}`

	pResp, ok, err := AdaptBody([]byte(responsesBody), ProtocolOpenAIResponses)
	if err != nil || !ok {
		t.Fatalf("AdaptBody responses failed: ok=%v err=%v", ok, err)
	}
	origRespBytes, err := pResp.Restore()
	if err != nil {
		t.Fatalf("original responses Restore failed: %v", err)
	}

	respState, respStats := ApplyRiskMask(pResp, RiskGateConfig{Enabled: true})
	if respStats.MaskedCount < 3 {
		t.Fatalf("expected >= 3 masked spans in Responses payload, got %+v", respStats)
	}
	for _, slot := range pResp.AllTextSlots(true) {
		for _, leaked := range []string{"resp_secret_token_987654", "my_top_secret_pass", "tool_out_secret_555555"} {
			if strings.Contains(slot.Text, leaked) {
				t.Errorf("Responses secret %q leaked unmasked in slot %+v", leaked, slot)
			}
		}
	}

	respState.Restore(pResp)
	restoredRespBytes, err := pResp.Restore()
	if err != nil {
		t.Fatalf("restored responses Restore failed: %v", err)
	}
	if string(restoredRespBytes) != string(origRespBytes) {
		t.Fatalf("Responses RiskGate Restore mismatch.\nwant: %s\ngot:  %s", origRespBytes, restoredRespBytes)
	}

	// Disabled RiskGate must be a no-op.
	disabledState, disabledStats := ApplyRiskMask(pResp, RiskGateConfig{Enabled: false})
	if disabledStats.MaskedCount != 0 {
		t.Fatalf("expected disabled RiskGate to mask 0 spans, got %+v", disabledStats)
	}
	disabledState.Restore(pResp)

	// Single SQL DDL statement must NOT trigger db_migration (>= 2 required).
	singleDDLPayload, ok, err := AdaptBody([]byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"Explain CREATE TABLE users (id INT)"}]}`), ProtocolOpenAIChat)
	if err != nil || !ok {
		t.Fatalf("AdaptBody single DDL failed: ok=%v err=%v", ok, err)
	}
	_, singleDDLStats := ApplyRiskMask(singleDDLPayload, RiskGateConfig{Enabled: true})
	if singleDDLStats.Categories["db_migration"] != 0 {
		t.Fatalf("expected single DDL statement not to trigger db_migration, got %+v", singleDDLStats)
	}
}

func TestFidelityGate_RejectsDroppedNumbersDiffHunksOrJSONKeys(t *testing.T) {
	cfg := FidelityGateConfig{
		Enabled:           true,
		MinPreservedRatio: 0.95,
		MinJSONKeyRatio:   0.90,
	}

	makePayload := func(userText, toolText string) *AdaptedPayload {
		body := fmt.Sprintf(`{"model":"gpt-5.4","messages":[{"role":"user","content":%q},{"role":"tool","tool_call_id":"c1","content":%q}]}`, userText, toolText)
		p, ok, err := AdaptBody([]byte(body), ProtocolOpenAIChat)
		if err != nil || !ok {
			t.Fatalf("AdaptBody failed: ok=%v err=%v", ok, err)
		}
		return p
	}

	t.Run("passes when all invariants hold", func(t *testing.T) {
		before := makePayload(
			"Please check https://api.example.com/v1 and MAX_WORKERS at port 8080\n@@ -12,4 +12,6 @@\n+added line",
			`{"status":"ok","port":8080,"workers":12,"region":"us-east-1"}`,
		)
		after := makePayload(
			"Check https://api.example.com/v1 MAX_WORKERS port 8080\n@@ -12,4 +12,6 @@\n+added",
			`{"status":"ok","port":8080,"workers":12,"region":"us-east-1"}`,
		)
		res := VerifyFidelity(before, after, cfg)
		if !res.Passed {
			t.Fatalf("expected fidelity pass, got %+v", res)
		}
		if res.PreservedRatio < 0.95 || res.JSONKeyRatio < 0.90 {
			t.Fatalf("unexpected ratios on passing check: %+v", res)
		}
	})

	t.Run("rejects dropped diff hunk header", func(t *testing.T) {
		before := makePayload("Patch:\n@@ -10,3 +10,5 @@\n+fmt.Println(1)", "ok")
		after := makePayload("Patch:\n+fmt.Println(1)", "ok")
		res := VerifyFidelity(before, after, cfg)
		if res.Passed {
			t.Fatalf("expected rejection for dropped diff hunk header, got %+v", res)
		}
		if res.Reason == "" {
			t.Fatalf("expected non-empty failure reason")
		}
	})

	t.Run("rejects dropped numeric literal", func(t *testing.T) {
		before := makePayload("Service failed with HTTP 503 on port 8443 after 30 retries", "ok")
		after := makePayload("Service failed on port 8443 after 30 retries", "ok")
		res := VerifyFidelity(before, after, cfg)
		if res.Passed {
			t.Fatalf("expected rejection for dropped number 503, got %+v", res)
		}
	})

	t.Run("rejects dropped preserved tokens", func(t *testing.T) {
		before := makePayload("Inspect https://service.internal/metrics and /etc/unified2api/config.yaml and MAX_CONN_LIMIT", "ok")
		after := makePayload("Inspect metrics and config", "ok")
		res := VerifyFidelity(before, after, cfg)
		if res.Passed {
			t.Fatalf("expected rejection for dropped preserved tokens, got %+v", res)
		}
		if res.PreservedRatio >= cfg.MinPreservedRatio {
			t.Fatalf("expected PreservedRatio < %.2f, got %.2f", cfg.MinPreservedRatio, res.PreservedRatio)
		}
	})

	t.Run("rejects dropped JSON object keys", func(t *testing.T) {
		before := makePayload("check json", `{"id":1,"name":"alpha","role":"admin","active":true,"region":"eu-west"}`)
		after := makePayload("check json", `{"id":1,"name":"alpha"}`)
		res := VerifyFidelity(before, after, cfg)
		if res.Passed {
			t.Fatalf("expected rejection for dropped JSON keys, got %+v", res)
		}
		if res.JSONKeyRatio >= cfg.MinJSONKeyRatio {
			t.Fatalf("expected JSONKeyRatio < %.2f, got %.2f", cfg.MinJSONKeyRatio, res.JSONKeyRatio)
		}
	})

	t.Run("fail-open when disabled", func(t *testing.T) {
		before := makePayload("HTTP 503 @@ -1,2 +1,3 @@", `{"a":1,"b":2}`)
		after := makePayload("gone", "gone")
		res := VerifyFidelity(before, after, FidelityGateConfig{Enabled: false})
		if !res.Passed {
			t.Fatalf("expected fail-open when FidelityGate disabled, got %+v", res)
		}
	})
}

func TestExclusions_CaseInsensitiveGlob(t *testing.T) {
	patterns := []string{
		"claude/*",
		"*-mini",
		"gemini/gemini-2.5-pro",
		"openai/gpt-5.6",
	}

	cases := []struct {
		provider string
		model    string
		want     bool
	}{
		{"claude", "claude-sonnet-4", true},
		{"CLAUDE", "Claude-Opus-4", true},
		{"openai", "gpt-4o-mini", true},
		{"OPENAI", "GPT-4O-MINI", true},
		{"gemini", "gemini-2.5-pro", true},
		{"GEMINI", "Gemini-2.5-Pro", true},
		{"openai", "gpt-5.6", true},
		{"openai", "gpt-5x6", false}, // dot must be literal, not regex wildcard
		{"gemini", "gemini-2.5-flash", false},
		{"openai", "gpt-5.4", false},
	}

	for _, tc := range cases {
		got := IsExcluded(tc.provider, tc.model, patterns)
		if got != tc.want {
			t.Errorf("IsExcluded(%q, %q) = %v, want %v", tc.provider, tc.model, got, tc.want)
		}
	}

	if IsExcluded("claude", "claude-sonnet-4", nil) {
		t.Errorf("expected nil patterns to return false")
	}
}

func TestCachePolicyAndInflationGuard(t *testing.T) {
	for _, prov := range []string{"claude", "CLAUDE", "opencode", "chatgpt", "openrouter"} {
		if !ProviderSupportsAutomaticCache(prov) {
			t.Errorf("expected ProviderSupportsAutomaticCache(%q) = true", prov)
		}
	}
	for _, prov := range []string{"", "ollama", "lmstudio", "custom"} {
		if ProviderSupportsAutomaticCache(prov) {
			t.Errorf("expected ProviderSupportsAutomaticCache(%q) = false", prov)
		}
	}

	noCachePayload := &AdaptedPayload{HasCacheControl: false}
	cachedPayload := &AdaptedPayload{HasCacheControl: true}

	if !HasEffectiveCache(noCachePayload, "chatgpt") {
		t.Errorf("expected HasEffectiveCache true for automatic-cache provider even without cache_control")
	}
	if !HasEffectiveCache(cachedPayload, "custom") {
		t.Errorf("expected HasEffectiveCache true when payload has cache_control")
	}
	if HasEffectiveCache(noCachePayload, "custom") {
		t.Errorf("expected HasEffectiveCache false when neither cache_control nor auto-cache provider")
	}

	if !ResolveSystemPromptProtected(PreserveSystemAlways, false) {
		t.Errorf("always must protect system prompt regardless of cache")
	}
	if ResolveSystemPromptProtected(PreserveSystemNever, true) {
		t.Errorf("never must not protect system prompt even with cache")
	}
	if !ResolveSystemPromptProtected(PreserveSystemWhenNoCache, true) {
		t.Errorf("whenNoCache must protect system prompt when cache is active")
	}
	if ResolveSystemPromptProtected(PreserveSystemWhenNoCache, false) {
		t.Errorf("whenNoCache must allow compressing system prompt when no cache is active")
	}

	if !CheckInflation(100, 101) {
		t.Errorf("expected CheckInflation(100, 101) = true")
	}
	if CheckInflation(100, 100) {
		t.Errorf("expected CheckInflation(100, 100) = false")
	}
	if CheckInflation(100, 80) {
		t.Errorf("expected CheckInflation(100, 80) = false")
	}
}

func TestLiveZone_FreezesPrefixAndDetectsMutation(t *testing.T) {
	cache := NewLiveZoneCache(4, 1<<20)
	key := LiveZoneKey{
		PrincipalID: "key_1",
		SessionID:   "sess_1",
		ProviderID:  "claude",
		Protocol:    string(ProtocolAnthropic),
		VariantHash: "v1",
	}

	adaptAnthropic := func(sys string, msgs []string) *AdaptedPayload {
		var parts []string
		for i, m := range msgs {
			role := "user"
			if i%2 == 1 {
				role = "assistant"
			}
			parts = append(parts, fmt.Sprintf(`{"role":%q,"content":%q}`, role, m))
		}
		raw := fmt.Sprintf(`{"model":"claude-sonnet-4","system":%q,"messages":[%s]}`, sys, strings.Join(parts, ","))
		p, ok, err := AdaptBody([]byte(raw), ProtocolAnthropic)
		if err != nil || !ok {
			t.Fatalf("AdaptBody failed: ok=%v err=%v", ok, err)
		}
		return p
	}

	// Turn 1: cold miss -> compute hashes -> compress -> store prefix.
	turn1 := adaptAnthropic("Be precise.", []string{
		"Please kindly explain in great detail how Go slices work.",
		"Slices are lightweight headers referencing an underlying array.",
	})
	if res := cache.TryFreezePrefix(key, turn1, 5*time.Minute); res.Hit {
		t.Fatalf("expected cold miss on turn 1, got %+v", res)
	}
	sysHash1, rawHashes1 := ComputeMessageHashes(turn1)
	compressedSlots1 := [][]string{
		{"Explain Go slices."},
		{"Slices are headers over arrays."},
	}
	cache.StorePrefix(key, rawHashes1, sysHash1, compressedSlots1, 5*time.Minute)

	// Turn 2: same system + same prefix 0..1 + new user message 2 -> HIT!
	turn2 := adaptAnthropic("Be precise.", []string{
		"Please kindly explain in great detail how Go slices work.",
		"Slices are lightweight headers referencing an underlying array.",
		"Now show an append example.",
	})
	res2 := cache.TryFreezePrefix(key, turn2, 5*time.Minute)
	if !res2.Hit || res2.FrozenCount != 2 || res2.LiveStartIndex != 2 {
		t.Fatalf("expected prefix hit with FrozenCount=2 LiveStartIndex=2, got %+v", res2)
	}
	if turn2.Messages[0].Slots[0].Text != "Explain Go slices." || turn2.Messages[1].Slots[0].Text != "Slices are headers over arrays." {
		t.Fatalf("expected frozen prefix slots to be applied byte-identically, got %q / %q",
			turn2.Messages[0].Slots[0].Text, turn2.Messages[1].Slots[0].Text)
	}
	if turn2.Messages[2].Slots[0].Text != "Now show an append example." {
		t.Fatalf("live suffix message should remain untouched by TryFreezePrefix")
	}

	// Mutation in an earlier message MUST cause a cache miss.
	turnMutatedMsg := adaptAnthropic("Be precise.", []string{
		"Please kindly explain in great detail how Go maps work.", // mutated!
		"Slices are lightweight headers referencing an underlying array.",
		"Now show an append example.",
	})
	if res := cache.TryFreezePrefix(key, turnMutatedMsg, 5*time.Minute); res.Hit {
		t.Fatalf("expected cache miss when earlier message mutated, got %+v", res)
	}

	// Mutation in system prompt MUST cause a cache miss.
	turnMutatedSys := adaptAnthropic("Be extremely brief.", []string{
		"Please kindly explain in great detail how Go slices work.",
		"Slices are lightweight headers referencing an underlying array.",
		"Now show an append example.",
	})
	if res := cache.TryFreezePrefix(key, turnMutatedSys, 5*time.Minute); res.Hit {
		t.Fatalf("expected cache miss when system prompt mutated, got %+v", res)
	}

	// TTL expiry MUST cause a cache miss.
	shortKey := key
	shortKey.SessionID = "sess_short_ttl"
	cache.StorePrefix(shortKey, rawHashes1, sysHash1, compressedSlots1, 15*time.Millisecond)
	time.Sleep(30 * time.Millisecond)
	turnExpired := adaptAnthropic("Be precise.", []string{
		"Please kindly explain in great detail how Go slices work.",
		"Slices are lightweight headers referencing an underlying array.",
		"After TTL.",
	})
	if res := cache.TryFreezePrefix(shortKey, turnExpired, 15*time.Millisecond); res.Hit {
		t.Fatalf("expected cache miss after TTL expiry, got %+v", res)
	}

	// Entries exceeding 2 MiB must be skipped without panicking or evicting valid entries.
	hugeKey := key
	hugeKey.SessionID = "sess_huge"
	hugeSlot := strings.Repeat("x", (2<<20)+1024)
	cache.StorePrefix(hugeKey, []string{"h0"}, "sys", [][]string{{hugeSlot}}, 5*time.Minute)
	hugeProbe := adaptAnthropic("Be precise.", []string{"a", "b"})
	if res := cache.TryFreezePrefix(hugeKey, hugeProbe, 5*time.Minute); res.Hit {
		t.Fatalf("expected >2MiB entry to be skipped")
	}

	// LRU maxEntries eviction check.
	lruCache := NewLiveZoneCache(2, 32<<20)
	kA := LiveZoneKey{SessionID: "A"}
	kB := LiveZoneKey{SessionID: "B"}
	kC := LiveZoneKey{SessionID: "C"}
	lruCache.StorePrefix(kA, rawHashes1, sysHash1, compressedSlots1, 5*time.Minute)
	lruCache.StorePrefix(kB, rawHashes1, sysHash1, compressedSlots1, 5*time.Minute)
	// Touch kA so kB becomes LRU.
	probeA := adaptAnthropic("Be precise.", []string{
		"Please kindly explain in great detail how Go slices work.",
		"Slices are lightweight headers referencing an underlying array.",
		"Next",
	})
	if !lruCache.TryFreezePrefix(kA, probeA, 5*time.Minute).Hit {
		t.Fatalf("expected kA hit before eviction")
	}
	lruCache.StorePrefix(kC, rawHashes1, sysHash1, compressedSlots1, 5*time.Minute)
	probeB := adaptAnthropic("Be precise.", []string{
		"Please kindly explain in great detail how Go slices work.",
		"Slices are lightweight headers referencing an underlying array.",
		"Next",
	})
	if lruCache.TryFreezePrefix(kB, probeB, 5*time.Minute).Hit {
		t.Fatalf("expected least-recently-used kB to be evicted")
	}

	// Byte budget eviction check.
	byteCache := NewLiveZoneCache(10, 1200)
	bigText := strings.Repeat("a", 500)
	byteCache.StorePrefix(LiveZoneKey{SessionID: "b1"}, rawHashes1, sysHash1, [][]string{{bigText}, {"y"}}, 5*time.Minute)
	byteCache.StorePrefix(LiveZoneKey{SessionID: "b2"}, rawHashes1, sysHash1, [][]string{{bigText}, {"y"}}, 5*time.Minute)
	if byteCache.TryFreezePrefix(LiveZoneKey{SessionID: "b1"}, probeB, 5*time.Minute).Hit {
		t.Fatalf("expected b1 to be evicted when maxTotalBytes budget is exceeded")
	}
	if !byteCache.TryFreezePrefix(LiveZoneKey{SessionID: "b2"}, probeB, 5*time.Minute).Hit {
		t.Fatalf("expected newer b2 to remain cached within maxTotalBytes budget")
	}

	// Concurrent goroutine stress test for LiveZoneCache thread safety.
	stressCache := NewLiveZoneCache(32, 4<<20)
	var wg sync.WaitGroup
	const workers = 16
	const iters = 60
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < iters; i++ {
				k := LiveZoneKey{
					PrincipalID: "stress",
					SessionID:   fmt.Sprintf("sess_%d", (id+i)%24),
					ProviderID:  "claude",
					Protocol:    string(ProtocolAnthropic),
					VariantHash: "v1",
				}
				p1 := adaptAnthropic("sys", []string{"msg0", "msg1"})
				sh, mh := ComputeMessageHashes(p1)
				stressCache.StorePrefix(k, mh, sh, [][]string{{"c0"}, {"c1"}}, time.Minute)

				p2 := adaptAnthropic("sys", []string{"msg0", "msg1", fmt.Sprintf("msg2_%d_%d", id, i)})
				res := stressCache.TryFreezePrefix(k, p2, time.Minute)
				if res.Hit {
					if res.FrozenCount != 2 || p2.Messages[0].Slots[0].Text != "c0" || p2.Messages[1].Slots[0].Text != "c1" {
						t.Errorf("concurrent corruption on worker %d iter %d: %+v", id, i, res)
						return
					}
				}
			}
		}(w)
	}
	wg.Wait()
}

func TestPreservation_InlineMathEnvVarAndNoCrossDollar(t *testing.T) {
	cases := []struct {
		name     string
		input    string
		wantMath []string
		wantEnv  []string
	}{
		{
			name:     "env var followed by inline math",
			input:    "Set $HOME to $x+1$",
			wantMath: []string{"$x+1$"},
			wantEnv:  []string{"$HOME"},
		},
		{
			name:     "env var slash inline math",
			input:    "$HOME/$a$",
			wantMath: []string{"$a$"},
			wantEnv:  []string{"$HOME"},
		},
		{
			name:     "uppercase math identifier closed by dollar",
			input:    "Compute $ABC$ quickly",
			wantMath: []string{"$ABC$"},
		},
		{
			name:     "unmatched dollar never crosses into valid inline math",
			input:    "foo $a and $b$",
			wantMath: []string{"$b$"},
		},
		{
			name:     "unmatched dollar never crosses display math delimiter",
			input:    "prefix $a $$y+1$$ suffix",
			wantMath: nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			masked, blocks, warnings := ExtractPreserved(tc.input, nil)
			if len(warnings) != 0 {
				t.Fatalf("unexpected warnings: %v", warnings)
			}
			var gotMath, gotEnv []string
			for _, b := range blocks {
				switch b.Kind {
				case "math_inline":
					gotMath = append(gotMath, b.Original)
				case "env_var":
					gotEnv = append(gotEnv, b.Original)
				}
			}
			if strings.Join(gotMath, "|") != strings.Join(tc.wantMath, "|") {
				t.Errorf("math_inline mismatch: got %v, want %v (blocks=%+v)", gotMath, tc.wantMath, blocks)
			}
			if strings.Join(gotEnv, "|") != strings.Join(tc.wantEnv, "|") {
				t.Errorf("env_var mismatch: got %v, want %v (blocks=%+v)", gotEnv, tc.wantEnv, blocks)
			}
			if restored := RestorePreserved(masked, blocks); restored != tc.input {
				t.Errorf("RestorePreserved mismatch: got %q, want %q", restored, tc.input)
			}
		})
	}
}

func TestPreservation_CRLFHeadingsTablesAndUTF8PreviewClip(t *testing.T) {
	input := "# CRLF Heading\r\n| ColA | ColB |\r\n| --- | --- |\r\n| 1 | 2 |\r\nError: boom\r\n    at fn (/app/main.go:1)\r\n"
	masked, blocks, warnings := ExtractPreserved(input, nil)
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}

	var headings, tables, errs []string
	for _, b := range blocks {
		if strings.HasSuffix(b.Original, "\r") {
			t.Errorf("preserved block %q (%s) unexpectedly captured trailing CR", b.Original, b.Kind)
		}
		switch b.Kind {
		case "markdown_heading":
			headings = append(headings, b.Original)
		case "markdown_table":
			tables = append(tables, b.Original)
		case "error_message":
			errs = append(errs, b.Original)
		}
	}
	if len(headings) != 1 || headings[0] != "# CRLF Heading" {
		t.Errorf("expected CRLF heading preserved without CR, got %v", headings)
	}
	if len(tables) != 3 {
		t.Errorf("expected 3 CRLF table rows preserved, got %d: %v", len(tables), tables)
	}
	if len(errs) != 2 {
		t.Errorf("expected 2 CRLF error/stack lines preserved, got %d: %v", len(errs), errs)
	}
	if restored := RestorePreserved(masked, blocks); restored != input {
		t.Fatalf("CRLF RestorePreserved mismatch:\nwant %q\ngot  %q", input, restored)
	}

	// previewClip must truncate on UTF-8 rune boundaries without splitting multi-byte runes.
	multiByte := strings.Repeat("ệ", 25)
	clipped := previewClip(multiByte, 10)
	if !utf8.ValidString(clipped) {
		t.Fatalf("previewClip produced invalid UTF-8: %q", clipped)
	}
	if want := strings.Repeat("ệ", 10) + "..."; clipped != want {
		t.Fatalf("previewClip mismatch: got %q, want %q", clipped, want)
	}
}

func TestPreservation_RiskGateSentinelOpacity(t *testing.T) {
	// 1. Simulated all-digit hex RiskGate sentinel must remain completely opaque to both
	// reConstCase and aggressive custom patterns.
	riskSentinel := "\x00U2A_RISK_12345678_0\x00"
	input := "Keep " + riskSentinel + " and MAX_RETRIES intact."
	masked, blocks, warnings := ExtractPreserved(input, []string{`[A-Z0-9_]{4,}`})
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}
	if !strings.Contains(masked, riskSentinel) {
		t.Fatalf("RiskGate sentinel was mutated by ExtractPreserved: %q", masked)
	}
	for _, b := range blocks {
		if strings.Contains(b.Original, "U2A_RISK") {
			t.Fatalf("ExtractPreserved matched inside or across RiskGate sentinel: %+v", b)
		}
	}
	if restored := RestorePreserved(masked, blocks); restored != input {
		t.Fatalf("RestorePreserved failed with RiskGate sentinel: got %q, want %q", restored, input)
	}

	// 2. End-to-end ApplyRiskMask -> ExtractPreserved -> RestorePreserved -> RiskMaskState.Restore.
	raw := `{"model":"gpt-5.4","messages":[{"role":"user","content":"Use api_key=super_secret_value_123 with MAX_RETRIES and https://example.com/v1"}]}`
	p, ok, err := AdaptBody([]byte(raw), ProtocolOpenAIChat)
	if err != nil || !ok {
		t.Fatalf("AdaptBody failed: ok=%v err=%v", ok, err)
	}
	origText := p.Messages[0].Slots[0].Text

	riskState, stats := ApplyRiskMask(p, RiskGateConfig{Enabled: true})
	if stats.MaskedCount != 1 {
		t.Fatalf("expected 1 RiskGate mask, got %+v", stats)
	}
	afterRisk := p.Messages[0].Slots[0].Text

	maskedPres, presBlocks, _ := ExtractPreserved(afterRisk, []string{`[A-Z0-9_]{4,}`})
	if !strings.Contains(maskedPres, riskSentinelPrefix) {
		t.Fatalf("expected RiskGate sentinel to survive ExtractPreserved untouched, got %q", maskedPres)
	}
	p.Messages[0].Slots[0].Text = RestorePreserved(maskedPres, presBlocks)
	riskState.Restore(p)
	if p.Messages[0].Slots[0].Text != origText {
		t.Fatalf("round-trip mismatch:\nwant %q\ngot  %q", origText, p.Messages[0].Slots[0].Text)
	}
}

func TestPreservation_LinearAdversarialUnclosedFencesAndLatex(t *testing.T) {
	// 1. Many unclosed fences with distinct lengths and info strings + a valid closed fence at the end.
	var sb strings.Builder
	for i := 0; i < 400; i++ {
		sb.WriteString("````go\nunclosed line\n")
	}
	sb.WriteString("```txt\nvalid closed block\n```\n")
	// 2. Many unclosed repeated \begin{eq} + 1 inner matched \begin{eq}...\end{eq},
	// plus many distinct unclosed \begin{envN}.
	for i := 0; i < 400; i++ {
		sb.WriteString(`\begin{eq} `)
	}
	sb.WriteString(`inner\end{eq} `)
	for i := 0; i < 400; i++ {
		fmt.Fprintf(&sb, `\begin{env%c} `, 'a'+(i%26))
	}

	input := sb.String()
	start := time.Now()
	masked, blocks, warnings := ExtractPreserved(input, nil)
	if elapsed := time.Since(start); elapsed > 2*time.Second {
		t.Fatalf("adversarial unclosed fences/LaTeX took too long: %v", elapsed)
	}
	if len(warnings) != 0 {
		t.Fatalf("unexpected warnings: %v", warnings)
	}

	foundFence := false
	foundLatex := false
	for _, b := range blocks {
		if b.Kind == "fenced_code" && strings.Contains(b.Original, "valid closed block") {
			foundFence = true
		}
		if b.Kind == "latex_block" && b.Original == `\begin{eq} inner\end{eq}` {
			foundLatex = true
		}
	}
	if !foundFence {
		t.Errorf("expected shorter closed fence after unclosed 4-backtick fences to still be preserved")
	}
	if !foundLatex {
		t.Errorf("expected innermost balanced \\begin{eq} inner\\end{eq} to still be preserved")
	}
	if restored := RestorePreserved(masked, blocks); restored != input {
		t.Fatalf("adversarial RestorePreserved mismatch")
	}
}

func TestRiskGate_MultiLineSQLDDLMigration(t *testing.T) {
	sqlText := strings.Join([]string{
		"Migration script:",
		"DROP TABLE IF EXISTS legacy_sessions;",
		"CREATE TABLE sessions (",
		"    id BIGINT PRIMARY KEY,",
		"    secret_hash TEXT NOT NULL,",
		"    created_at TIMESTAMP",
		");",
		"After migration note.",
	}, "\n")
	raw := fmt.Sprintf(`{"model":"gpt-5.4","messages":[{"role":"user","content":%q}]}`, sqlText)
	p, ok, err := AdaptBody([]byte(raw), ProtocolOpenAIChat)
	if err != nil || !ok {
		t.Fatalf("AdaptBody failed: ok=%v err=%v", ok, err)
	}

	state, stats := ApplyRiskMask(p, RiskGateConfig{Enabled: true})
	if stats.Categories["db_migration"] != 1 {
		t.Fatalf("expected 1 db_migration span, got %+v", stats)
	}
	masked := p.Messages[0].Slots[0].Text
	for _, leaked := range []string{"DROP TABLE", "CREATE TABLE", "secret_hash", "created_at"} {
		if strings.Contains(masked, leaked) {
			t.Errorf("multi-line DDL token %q leaked unmasked in %q", leaked, masked)
		}
	}
	if !strings.Contains(masked, "After migration note.") {
		t.Errorf("unrelated trailing prose should remain unmasked: %q", masked)
	}

	state.Restore(p)
	if p.Messages[0].Slots[0].Text != sqlText {
		t.Fatalf("multi-line SQL DDL restore mismatch:\nwant %q\ngot  %q", sqlText, p.Messages[0].Slots[0].Text)
	}
}

func TestFidelityGate_JSONArraySpacingNumbers(t *testing.T) {
	cfg := FidelityGateConfig{Enabled: true, MinPreservedRatio: 0.95, MinJSONKeyRatio: 0.90}
	makePayload := func(content string) *AdaptedPayload {
		raw := fmt.Sprintf(`{"model":"gpt-5.4","messages":[{"role":"user","content":%q}]}`, content)
		p, ok, err := AdaptBody([]byte(raw), ProtocolOpenAIChat)
		if err != nil || !ok {
			t.Fatalf("AdaptBody failed: ok=%v err=%v", ok, err)
		}
		return p
	}

	before := makePayload(`{"nums": [1, 2, 3], "count": 10000, "label": "total 10,000"}`)
	afterMinified := makePayload(`{"nums":[1,2,3],"count":10000,"label":"total 10,000"}`)
	if res := VerifyFidelity(before, afterMinified, cfg); !res.Passed {
		t.Fatalf("expected minified JSON [1,2,3] to pass FidelityGate, got %+v", res)
	}

	afterDropped := makePayload(`{"nums":[1,3],"count":10000,"label":"total 10,000"}`)
	if res := VerifyFidelity(before, afterDropped, cfg); res.Passed {
		t.Fatalf("expected dropped element 2 in [1,3] to fail FidelityGate, got %+v", res)
	}
}

func TestLiveZone_MetadataMutationsAndCrossScopeIsolation(t *testing.T) {
	cache := NewLiveZoneCache(16, 1<<20)
	baseKey := LiveZoneKey{
		PrincipalID: "principal_a",
		SessionID:   "sess_shared",
		ProviderID:  "claude",
		Protocol:    string(ProtocolAnthropic),
		VariantHash: "variant_1",
	}

	adapt := func(raw string) *AdaptedPayload {
		p, ok, err := AdaptBody([]byte(raw), ProtocolAnthropic)
		if err != nil || !ok {
			t.Fatalf("AdaptBody failed: ok=%v err=%v", ok, err)
		}
		return p
	}

	turn1 := adapt(`{
		"model": "claude-sonnet-4",
		"system": [{"type": "text", "text": "System rules."}],
		"messages": [
			{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "tu_1", "content": "verbose tool output"}]},
			{"role": "assistant", "content": [{"type": "text", "text": "verbose reply"}]}
		]
	}`)
	sysHash, msgHashes := ComputeMessageHashes(turn1)
	cache.StorePrefix(baseKey, msgHashes, sysHash, [][]string{{"short tool"}, {"short reply"}}, 5*time.Minute)

	// 1. Adding cache_control on system slot MUST miss.
	turnSysCached := adapt(`{
		"model": "claude-sonnet-4",
		"system": [{"type": "text", "text": "System rules.", "cache_control": {"type": "ephemeral"}}],
		"messages": [
			{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "tu_1", "content": "verbose tool output"}]},
			{"role": "assistant", "content": [{"type": "text", "text": "verbose reply"}]},
			{"role": "user", "content": "next turn"}
		]
	}`)
	if res := cache.TryFreezePrefix(baseKey, turnSysCached, 5*time.Minute); res.Hit {
		t.Fatalf("expected miss when cache_control added to system slot, got %+v", res)
	}

	// 2. Adding cache_control on a prefix message block MUST miss (never overwrite cached slot).
	turnMsgCached := adapt(`{
		"model": "claude-sonnet-4",
		"system": [{"type": "text", "text": "System rules."}],
		"messages": [
			{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "tu_1", "content": "verbose tool output", "cache_control": {"type": "ephemeral"}}]},
			{"role": "assistant", "content": [{"type": "text", "text": "verbose reply"}]},
			{"role": "user", "content": "next turn"}
		]
	}`)
	if res := cache.TryFreezePrefix(baseKey, turnMsgCached, 5*time.Minute); res.Hit {
		t.Fatalf("expected miss when cache_control added to prefix message block, got %+v", res)
	}
	if turnMsgCached.Messages[0].Slots[0].Text != "verbose tool output" {
		t.Fatalf("protected cached slot should not have been overwritten")
	}

	// 3. Flipping is_error on tool_result MUST miss.
	turnErrTool := adapt(`{
		"model": "claude-sonnet-4",
		"system": [{"type": "text", "text": "System rules."}],
		"messages": [
			{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "tu_1", "is_error": true, "content": "verbose tool output"}]},
			{"role": "assistant", "content": [{"type": "text", "text": "verbose reply"}]},
			{"role": "user", "content": "next turn"}
		]
	}`)
	if res := cache.TryFreezePrefix(baseKey, turnErrTool, 5*time.Minute); res.Hit {
		t.Fatalf("expected miss when tool_result is_error changed, got %+v", res)
	}

	// 4. Changing Anthropic tool_use_id (CallID) MUST miss.
	turnCallIDChanged := adapt(`{
		"model": "claude-sonnet-4",
		"system": [{"type": "text", "text": "System rules."}],
		"messages": [
			{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "tu_999", "content": "verbose tool output"}]},
			{"role": "assistant", "content": [{"type": "text", "text": "verbose reply"}]},
			{"role": "user", "content": "next turn"}
		]
	}`)
	if res := cache.TryFreezePrefix(baseKey, turnCallIDChanged, 5*time.Minute); res.Hit {
		t.Fatalf("expected miss when Anthropic tool_use_id changed, got %+v", res)
	}

	// 5. Cross-PrincipalID and cross-VariantHash isolation MUST miss even with identical payload.
	matchingTurn2 := adapt(`{
		"model": "claude-sonnet-4",
		"system": [{"type": "text", "text": "System rules."}],
		"messages": [
			{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "tu_1", "content": "verbose tool output"}]},
			{"role": "assistant", "content": [{"type": "text", "text": "verbose reply"}]},
			{"role": "user", "content": "next turn"}
		]
	}`)
	otherPrincipal := baseKey
	otherPrincipal.PrincipalID = "principal_b"
	if res := cache.TryFreezePrefix(otherPrincipal, matchingTurn2, 5*time.Minute); res.Hit {
		t.Fatalf("expected cross-PrincipalID isolation miss, got %+v", res)
	}
	otherVariant := baseKey
	otherVariant.VariantHash = "variant_2"
	if res := cache.TryFreezePrefix(otherVariant, matchingTurn2, 5*time.Minute); res.Hit {
		t.Fatalf("expected cross-VariantHash isolation miss, got %+v", res)
	}

	// Sanity check: matching key still hits cleanly.
	if res := cache.TryFreezePrefix(baseKey, matchingTurn2, 5*time.Minute); !res.Hit || res.FrozenCount != 2 {
		t.Fatalf("expected hit for matching key and unchanged metadata, got %+v", res)
	}
}

func TestCavemanPreservePatterns_BoundsValidationAndSharedBudget(t *testing.T) {
	// 1. NormalizeConfig rejects >16 patterns, pattern >256 bytes, and invalid regexp2 syntax.
	cfgTooMany := DefaultConfig()
	for i := 0; i < 17; i++ {
		cfgTooMany.Caveman.PreservePatterns = append(cfgTooMany.Caveman.PreservePatterns, fmt.Sprintf(`TAG_%d_\w+`, i))
	}
	if _, err := NormalizeConfig(cfgTooMany); err == nil {
		t.Fatal("expected NormalizeConfig to reject >16 preserve_patterns")
	}

	cfgTooLong := DefaultConfig()
	cfgTooLong.Caveman.PreservePatterns = []string{strings.Repeat("a", 257)}
	if _, err := NormalizeConfig(cfgTooLong); err == nil {
		t.Fatal("expected NormalizeConfig to reject preserve_patterns entry >256 bytes")
	}

	cfgBadSyntax := DefaultConfig()
	cfgBadSyntax.Caveman.PreservePatterns = []string{`[unclosed(`}
	if _, err := NormalizeConfig(cfgBadSyntax); err == nil {
		t.Fatal("expected NormalizeConfig to reject invalid regexp2 syntax in preserve_patterns")
	}

	cfgValid := DefaultConfig()
	cfgValid.Caveman.PreservePatterns = []string{`KEEP_\d+`, `(?<=prefix_)\w+`}
	if _, err := NormalizeConfig(cfgValid); err != nil {
		t.Fatalf("expected valid regexp2 lookbehind pattern to pass NormalizeConfig, got %v", err)
	}

	// 2. Shared cumulative 50ms deadline bounds 16 catastrophic backtracking patterns quickly.
	evilPatterns := make([]string, 0, 16)
	for i := 0; i < 16; i++ {
		evilPatterns = append(evilPatterns, fmt.Sprintf(`(?:a+|a{%d,})+$`, i+1))
	}
	adversarial := strings.Repeat("a", 40) + "!"
	start := time.Now()
	_, _, warnings := ExtractPreserved(adversarial, evilPatterns)
	elapsed := time.Since(start)
	if elapsed > 300*time.Millisecond {
		t.Fatalf("shared cumulative deadline failed to bound 16 catastrophic patterns: elapsed=%v warnings=%v", elapsed, warnings)
	}
	if len(warnings) == 0 {
		t.Fatalf("expected budget/timeout warnings on 16 catastrophic patterns")
	}
}
