package compression

import (
	"context"
	"encoding/json"
	"io/fs"
	"regexp"
	"slices"
	"strings"
	"testing"
	"unicode"
	"unicode/utf8"
)

type stubTestEngine struct {
	id       EngineID
	priority int
}

func (s stubTestEngine) ID() EngineID { return s.id }
func (s stubTestEngine) Meta() EngineMeta {
	return EngineMeta{
		ID:            s.id,
		Label:         string(s.id),
		StackPriority: s.priority,
		CacheImpact:   CacheImpactNone,
	}
}
func (s stubTestEngine) Apply(_ context.Context, _ *AdaptedPayload, _ ApplyOptions) (StepStats, error) {
	return StepStats{}, nil
}

func containsCJKOrEmoji(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			return true
		}
		if (r >= 0x1F300 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x27BF) {
			return true
		}
	}
	return false
}

func TestCavemanRules_AllEmbeddedRulesCompileWithStdlibRE2(t *testing.T) {
	expectedCategories := []string{"context", "dedup", "filler", "structural", "ultra"}
	expectedAnchoredEN := map[string]bool{
		"filler_phrases":     true,
		"redundant_openers":  true,
		"self_reference":     true,
		"meta_commentary":    true,
		"transition_removal": true,
		"leader_phrases":     true,
		"assistant_fillers":  true,
	}

	packs := ListCavemanLanguagePacks()
	if len(packs) != 2 {
		t.Fatalf("expected 2 language packs (en, vi), got %d: %+v", len(packs), packs)
	}
	if packs[0].Language != "en" || packs[1].Language != "vi" {
		t.Fatalf("expected sorted packs [en, vi], got [%s, %s]", packs[0].Language, packs[1].Language)
	}

	for _, pack := range packs {
		if !slices.Equal(pack.Categories, expectedCategories) {
			t.Fatalf("pack %q categories = %v, want %v", pack.Language, pack.Categories, expectedCategories)
		}
	}

	enRules := ListCavemanRules("en")
	if len(enRules) != 49 {
		t.Fatalf("expected exact 49 EN rules, got %d", len(enRules))
	}
	viRules := ListCavemanRules("vi")
	if len(viRules) < 25 || len(viRules) > 35 {
		t.Fatalf("expected 25-35 VI rules, got %d", len(viRules))
	}

	// Verify every raw embedded JSON file parses cleanly, compiles with Go stdlib RE2,
	// has zero lookarounds/backreferences, zero CJK/emojis, and proper flags.
	totalEN, totalVI := 0, 0
	err := fs.WalkDir(embeddedRuleFS, "rules", func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.IsDir() || !strings.HasSuffix(path, ".json") {
			return nil
		}
		raw, err := embeddedRuleFS.ReadFile(path)
		if err != nil {
			t.Fatalf("read %s: %v", path, err)
		}
		var file cavemanRuleFile
		if err := json.Unmarshal(raw, &file); err != nil {
			t.Fatalf("unmarshal %s: %v", path, err)
		}
		if file.Language != "en" && file.Language != "vi" {
			t.Fatalf("unexpected language %q in %s", file.Language, path)
		}
		for _, rule := range file.Rules {
			if rule.Name == "" || rule.Pattern == "" {
				t.Fatalf("empty rule name or pattern in %s", path)
			}
			if containsCJKOrEmoji(rule.Pattern) || containsCJKOrEmoji(rule.Replacement) || containsCJKOrEmoji(rule.Description) {
				t.Fatalf("CJK or emoji found in %s:%s", path, rule.Name)
			}
			// Compile strictly with Go stdlib regexp.Compile (RE2).
			flags := ""
			if !rule.CaseSensitive {
				flags += "i"
			}
			if rule.Multiline {
				flags += "m"
			}
			expr := rule.Pattern
			if flags != "" {
				expr = "(?" + flags + ")" + expr
			}
			if _, err := regexp.Compile(expr); err != nil {
				t.Fatalf("rule %s:%s failed Go RE2 compile (%q): %v", path, rule.Name, expr, err)
			}
			if file.Language == "en" {
				totalEN++
				if expectedAnchoredEN[rule.Name] && !rule.Multiline {
					t.Errorf("EN anchored rule %q must set multiline: true", rule.Name)
				}
			}
			if file.Language == "vi" {
				totalVI++
				if strings.Contains(rule.Pattern, `\b`) {
					t.Errorf("VI rule %q must not use ASCII \\b word boundary", rule.Name)
				}
				if !rule.WordBoundary {
					t.Errorf("VI rule %q must set word_boundary: true for UTF-8 safety", rule.Name)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk embeddedRuleFS: %v", err)
	}
	if totalEN != 49 {
		t.Fatalf("embedded EN rule count = %d, want 49", totalEN)
	}
	if totalVI != len(viRules) {
		t.Fatalf("embedded VI rule count = %d, ListCavemanRules(vi) = %d", totalVI, len(viRules))
	}

	// Verify Registry sorting and lookup with multiple engines registered out of order.
	reg := NewRegistry()
	caveman := NewCavemanEngine()
	reg.Register(stubTestEngine{id: EngineAggressive, priority: 50})
	reg.Register(caveman)
	reg.Register(stubTestEngine{id: EngineSessionDedup, priority: 5})
	got, ok := reg.Get(EngineCaveman)
	if !ok || got.ID() != EngineCaveman {
		t.Fatalf("registry lookup failed for %s", EngineCaveman)
	}
	metas := reg.ListMeta()
	if len(metas) != 3 {
		t.Fatalf("expected 3 registered engines, got %d", len(metas))
	}
	if metas[0].ID != EngineSessionDedup || metas[1].ID != EngineCaveman || metas[2].ID != EngineAggressive {
		t.Fatalf("expected ascending StackPriority order [session-dedup, caveman, aggressive], got: %+v", metas)
	}
	if metas[1].StackPriority != 20 || !metas[1].Lossy || metas[1].CacheImpact != CacheImpactModerate {
		t.Fatalf("unexpected Caveman metadata: %+v", metas[1])
	}
}

func TestCaveman_EnglishIntensitiesAndLatestTurnProtection(t *testing.T) {
	baseCfg := DefaultConfig().Caveman
	baseCfg.Enabled = true
	baseCfg.MinMessageLength = 10
	baseCfg.AutoDetectLanguage = false
	baseCfg.Language = "en"

	sample := "Hello! Please make sure to check the very really slow database configuration and dependencies. Thank you so much!\nI want to fix a the bug in the API handler."

	liteCfg := baseCfg
	liteCfg.Intensity = CavemanIntensityLite
	liteRes := CompressText(sample, "user", liteCfg)
	if strings.Contains(strings.ToLower(liteRes.Text), "hello!") || strings.Contains(strings.ToLower(liteRes.Text), "thank you") || strings.Contains(strings.ToLower(liteRes.Text), "so much") {
		t.Errorf("lite should strip pleasantries/openers/excessive_gratitude without orphaned fragments, got: %q", liteRes.Text)
	}
	if !strings.Contains(strings.ToLower(liteRes.Text), "make sure to") {
		t.Errorf("lite must NOT delete 'sure' after 'make' (exclude_preceding), got: %q", liteRes.Text)
	}
	if strings.Contains(strings.ToLower(liteRes.Text), "very") || strings.Contains(strings.ToLower(liteRes.Text), "really") {
		t.Errorf("lite should remove adjacent emphasis intensifiers ('very really'), got: %q", liteRes.Text)
	}
	if strings.Contains(strings.ToLower(liteRes.Text), "i want to") {
		t.Errorf("multiline ^-anchored filler_phrases should fire on line 2, got: %q", liteRes.Text)
	}
	if !strings.Contains(liteRes.Text, "database") {
		t.Errorf("lite must not apply ultra abbreviations, got: %q", liteRes.Text)
	}

	fullCfg := baseCfg
	fullCfg.Intensity = CavemanIntensityFull
	fullRes := CompressText(sample, "user", fullCfg)
	if !strings.Contains(strings.ToLower(fullRes.Text), "ensure") {
		t.Errorf("full should rewrite 'make sure to' -> 'ensure', got: %q", fullRes.Text)
	}
	if !strings.Contains(fullRes.Text, "the API") {
		t.Errorf("case-sensitive articles must preserve 'the API' (uppercase following), got: %q", fullRes.Text)
	}
	if strings.Contains(fullRes.Text, "a the bug") || strings.Contains(fullRes.Text, "the bug") {
		t.Errorf("full should strip adjacent articles 'a the bug' -> 'bug', got: %q", fullRes.Text)
	}

	ultraCfg := baseCfg
	ultraCfg.Intensity = CavemanIntensityUltra
	ultraRes := CompressText(sample, "user", ultraCfg)
	if !strings.Contains(ultraRes.Text, "DB") || !strings.Contains(ultraRes.Text, "config") || !strings.Contains(ultraRes.Text, "deps") {
		t.Errorf("ultra should abbreviate database/configuration/dependencies, got: %q", ultraRes.Text)
	}
	if ultraRes.CompressedTokens > fullRes.CompressedTokens || fullRes.CompressedTokens > liteRes.CompressedTokens {
		t.Errorf("expected non-increasing tokens lite(%d) >= full(%d) >= ultra(%d)", liteRes.CompressedTokens, fullRes.CompressedTokens, ultraRes.CompressedTokens)
	}

	// Preserve code blocks, URLs, inline code, and CONST_CASE verbatim.
	codeSample := "Hello! Please explain in detail why `processRequest()` at https://example.com/api/v1 and MAX_RETRY_COUNT failed:\n```go\nfunc foo() {\n    // very really keep this\n    return\n}\n```"
	codeRes := CompressText(codeSample, "user", ultraCfg)
	for _, mustKeep := range []string{"`processRequest()`", "https://example.com/api/v1", "MAX_RETRY_COUNT", "// very really keep this"} {
		if !strings.Contains(codeRes.Text, mustKeep) {
			t.Errorf("preserved token %q lost in output: %q", mustKeep, codeRes.Text)
		}
	}
	if codeRes.PreservedBlockCount == 0 {
		t.Errorf("expected PreservedBlockCount > 0")
	}

	// Multi-turn latest-user-turn protection + LiveStartIndex + system prompt protection + tool result skip.
	rawPayload := `{
		"model": "gpt-4o",
		"messages": [
			{"role": "system", "content": "Hello! Please make sure to always be very really thorough in your analysis."},
			{"role": "user", "content": "Hello! Basically I was wondering if you could please explain why this very slow query failed. Thank you so much!"},
			{"role": "assistant", "content": "Sure, here is a quick summary of what happened in the database query."},
			{"role": "tool", "tool_call_id": "call_1", "content": "Hello! Basically please do not touch tool result output even if very really verbose."},
			{"role": "user", "content": "Hello! Basically I was wondering if you could please check the latest error message too. Thank you so much!"}
		]
	}`
	p, ok, err := AdaptBody([]byte(rawPayload), ProtocolOpenAIChat)
	if err != nil || !ok {
		t.Fatalf("AdaptBody failed: ok=%v err=%v", ok, err)
	}

	cfg := DefaultConfig()
	cfg.Caveman.Enabled = true
	cfg.Caveman.CompressRoles = []string{"system", "user", "assistant"}
	cfg.Caveman.MinMessageLength = 10
	cfg.Caveman.Intensity = CavemanIntensityFull

	origSystem := p.Messages[0].Slots[0].Text
	origTurn1 := p.Messages[1].Slots[0].Text
	origTool := p.Messages[3].Slots[0].Text
	origLatestUser := p.Messages[4].Slots[0].Text

	eng := NewCavemanEngine()
	stats, err := eng.Apply(context.Background(), p, ApplyOptions{
		Config:               cfg,
		Intensity:            string(CavemanIntensityFull),
		LiveStartIndex:       0,
		PreserveSystemPrompt: true,
	})
	if err != nil {
		t.Fatalf("CavemanEngine.Apply error: %v", err)
	}
	if p.Messages[0].Slots[0].Text != origSystem {
		t.Errorf("PreserveSystemPrompt=true must protect system message, got: %q", p.Messages[0].Slots[0].Text)
	}
	if p.Messages[1].Slots[0].Text == origTurn1 {
		t.Errorf("earlier user turn should be compressed, remained unchanged")
	}
	if p.Messages[3].Slots[0].Text != origTool {
		t.Errorf("tool result slot must be skipped by Caveman, got: %q", p.Messages[3].Slots[0].Text)
	}
	if p.Messages[4].Slots[0].Text != origLatestUser {
		t.Errorf("latest user turn must stay verbatim in multi-turn conversation, got: %q", p.Messages[4].Slots[0].Text)
	}
	if len(stats.RulesApplied) == 0 || !slices.Contains(stats.TechniquesUsed, "caveman-rules") {
		t.Errorf("expected rules applied and caveman-rules technique, got: %+v", stats)
	}

	// Verify LiveStartIndex freezes messages with Index < LiveStartIndex.
	p2, ok, err := AdaptBody([]byte(rawPayload), ProtocolOpenAIChat)
	if err != nil || !ok {
		t.Fatalf("AdaptBody failed: %v", err)
	}
	origTurn1Again := p2.Messages[1].Slots[0].Text
	_, err = eng.Apply(context.Background(), p2, ApplyOptions{
		Config:               cfg,
		LiveStartIndex:       2,
		PreserveSystemPrompt: true,
	})
	if err != nil {
		t.Fatalf("CavemanEngine.Apply with LiveStartIndex error: %v", err)
	}
	if p2.Messages[1].Slots[0].Text != origTurn1Again {
		t.Errorf("message index 1 (< LiveStartIndex 2) was mutated: %q", p2.Messages[1].Slots[0].Text)
	}

	// Verify empty-output rollback when the entire text is stripped to empty.
	allFiller := "Thank you so much! Certainly, no problem! Thanks in advance!"
	emptyFallback := CompressText(allFiller, "user", liteCfg)
	if !emptyFallback.FallbackApplied || emptyFallback.Text != allFiller {
		t.Errorf("expected empty-output rollback to original text, got FallbackApplied=%v Text=%q", emptyFallback.FallbackApplied, emptyFallback.Text)
	}

	// Verify exclude_preceding also protects "be sure to" at lite and rewrites to "Ensure" at full.
	beSureSample := "Please be sure to verify all logs before restarting."
	beSureLite := CompressText(beSureSample, "user", liteCfg)
	if !strings.Contains(strings.ToLower(beSureLite.Text), "be sure to") {
		t.Errorf("lite must preserve 'be sure to' via exclude_preceding, got: %q", beSureLite.Text)
	}
	beSureFull := CompressText(beSureSample, "user", fullCfg)
	if !strings.Contains(strings.ToLower(beSureFull.Text), "ensure") {
		t.Errorf("full should rewrite 'be sure to' -> 'ensure', got: %q", beSureFull.Text)
	}

	// Verify token-inflation rollback when a rule replacement expands real cl100k_base token count
	// ("authorization" is 1 BPE token while "authz" splits into 2 BPE tokens).
	inflating := "Check authorization for authorization checks."
	inflRes := CompressText(inflating, "user", ultraCfg)
	if !inflRes.FallbackApplied || inflRes.Text != inflating || inflRes.CompressedTokens != inflRes.OriginalTokens {
		t.Errorf("expected token-inflation rollback to original text, got FallbackApplied=%v orig=%d comp=%d text=%q",
			inflRes.FallbackApplied, inflRes.OriginalTokens, inflRes.CompressedTokens, inflRes.Text)
	}

	// Verify Anthropic multi-turn conversation ending with tool_result still protects
	// the latest human user turn while compressing earlier user turns.
	anthToolTail := `{
		"model": "claude-3-7-sonnet",
		"messages": [
			{"role": "user", "content": "Hello! Basically please explain why this very slow query failed. Thank you so much!"},
			{"role": "assistant", "content": [{"type": "text", "text": "Checking now."}, {"type": "tool_use", "id": "tu_1", "name": "bash", "input": {"command": "ls"}}]},
			{"role": "user", "content": "Hello! Basically please also inspect the latest migration script carefully. Thank you so much!"},
			{"role": "assistant", "content": [{"type": "tool_use", "id": "tu_2", "name": "bash", "input": {"command": "cat m.sql"}}]},
			{"role": "user", "content": [{"type": "tool_result", "tool_use_id": "tu_2", "content": "Hello! Basically please do not mutate tool output."}]}
		]
	}`
	pat, ok, err := AdaptBody([]byte(anthToolTail), ProtocolAnthropic)
	if err != nil || !ok {
		t.Fatalf("AdaptBody(Anthropic tool_result tail) failed: %v", err)
	}
	origFirstHuman := pat.Messages[0].Slots[0].Text
	origLatestHuman := pat.Messages[2].Slots[0].Text
	origToolRes := pat.Messages[4].Slots[0].Text
	_, err = eng.Apply(context.Background(), pat, ApplyOptions{
		Config:               cfg,
		Intensity:            string(CavemanIntensityFull),
		LiveStartIndex:       0,
		PreserveSystemPrompt: true,
	})
	if err != nil {
		t.Fatalf("CavemanEngine.Apply(Anthropic tool_result tail) error: %v", err)
	}
	if pat.Messages[0].Slots[0].Text == origFirstHuman {
		t.Errorf("earlier human user turn should be compressed")
	}
	if pat.Messages[2].Slots[0].Text != origLatestHuman {
		t.Errorf("latest human user turn before trailing tool_result must remain verbatim, got: %q", pat.Messages[2].Slots[0].Text)
	}
	if pat.Messages[4].Slots[0].Text != origToolRes {
		t.Errorf("trailing Anthropic tool_result must remain untouched, got: %q", pat.Messages[4].Slots[0].Text)
	}

	// Verify Anthropic top-level system slot honors PreserveSystemPrompt and HasCacheControl.
	anthBody := `{
		"model": "claude-3-7-sonnet",
		"system": [
			{"type": "text", "text": "Hello! Basically please make sure to check very really carefully.", "cache_control": {"type": "ephemeral"}},
			{"type": "text", "text": "Hello! Basically please make sure to check very really carefully."}
		],
		"messages": [
			{"role": "user", "content": "Hello! Basically please explain why this very slow query failed."}
		]
	}`
	pa, ok, err := AdaptBody([]byte(anthBody), ProtocolAnthropic)
	if err != nil || !ok {
		t.Fatalf("AdaptBody(Anthropic) failed: %v", err)
	}
	origCachedSys := pa.SystemSlots[0].Text
	origUncachedSys := pa.SystemSlots[1].Text
	_, err = eng.Apply(context.Background(), pa, ApplyOptions{
		Config:               cfg,
		Intensity:            string(CavemanIntensityFull),
		LiveStartIndex:       0,
		PreserveSystemPrompt: false,
	})
	if err != nil {
		t.Fatalf("CavemanEngine.Apply(Anthropic) error: %v", err)
	}
	if pa.SystemSlots[0].Text != origCachedSys {
		t.Errorf("cached Anthropic system block must never be mutated, got: %q", pa.SystemSlots[0].Text)
	}
	if pa.SystemSlots[1].Text == origUncachedSys {
		t.Errorf("uncached Anthropic system block should compress when PreserveSystemPrompt=false")
	}
}

func TestCaveman_VietnameseUnicodeSafety(t *testing.T) {
	if !slices.Equal(SupportedCompressionLanguages(), []string{"en", "vi"}) {
		t.Fatalf("SupportedCompressionLanguages() = %v, want [en vi]", SupportedCompressionLanguages())
	}

	if lang := DetectLanguage("Xin chào bạn, vui lòng kiểm tra lỗi truy vấn cơ sở dữ liệu."); lang != "vi" {
		t.Errorf("DetectLanguage(VI) = %q, want vi", lang)
	}
	if lang := DetectLanguage("Please inspect this database query failure in the production cluster."); lang != "en" {
		t.Errorf("DetectLanguage(EN) = %q, want en", lang)
	}
	if lang := DetectLanguage("Please review my résumé before we send the final application email."); lang != "en" {
		t.Errorf("DetectLanguage(EN with 1 loanword) = %q, want en", lang)
	}
	if lang := DetectLanguage("Fix the café bug"); lang != "en" {
		t.Errorf("DetectLanguage(short EN with café loanword) = %q, want en", lang)
	}
	if lang := DetectLanguage("Fix the cafe\u0301 bug"); lang != "en" {
		t.Errorf("DetectLanguage(NFD café loanword) = %q, want en", lang)
	}
	if lang := DetectLanguage("Fix bug ở đây"); lang != "vi" {
		t.Errorf("DetectLanguage(mixed VI with exclusive diacritic) = %q, want vi", lang)
	}
	if lang := DetectLanguage("Chào các em"); lang != "vi" {
		t.Errorf("DetectLanguage(short VI shared diacritics) = %q, want vi", lang)
	}
	if lang := DetectLanguage("xin chao giup minh kiem tra loi trong phan code nay khong duoc"); lang != "vi" {
		t.Errorf("DetectLanguage(unaccented VI) = %q, want vi", lang)
	}

	// NFD combining marks must count as word runes so word_boundary never splits mid-character.
	nfdWord := "ba\u0323n" // b + a + combining dot below + n
	if hasUnicodeWordBoundaries(nfdWord, 0, 2) {
		t.Errorf("hasUnicodeWordBoundaries must reject splitting base letter from combining mark in %q", nfdWord)
	}

	// Test Vietnamese compression + UTF-8 word boundary safety + Unicode recapitalization.
	viCfg := DefaultConfig().Caveman
	viCfg.Enabled = true
	viCfg.AutoDetectLanguage = true
	viCfg.MinMessageLength = 10
	viCfg.Intensity = CavemanIntensityUltra

	viInput := "Xin chào bạn, vui lòng hãy đảm bảo rằng bạn bè của bạn không bị mất dữ liệu vì lý do là cơ sở dữ liệu thực sự chậm. cảm ơn bạn rất nhiều!\nđược phép giữ nguyên kết quả của hệ thống. ở bước tiếp theo, ưu tiên sửa lỗi."
	res := CompressText(viInput, "user", viCfg)
	if res.Language != "vi" {
		t.Fatalf("expected detected language vi, got %q", res.Language)
	}
	if len(res.RulesApplied) == 0 {
		t.Fatalf("expected Vietnamese rules to apply, got none; out=%q", res.Text)
	}
	// Core Vietnamese words MUST NEVER be corrupted mid-word.
	for _, intact := range []string{"bạn bè", "của bạn", "không", "được phép", "của hệ thống"} {
		if !strings.Contains(strings.ToLower(res.Text), intact) {
			t.Errorf("Vietnamese phrase %q was corrupted in output: %q", intact, res.Text)
		}
	}
	// Verify filler/redundancy stripped and ultra abbreviation applied.
	if strings.Contains(strings.ToLower(res.Text), "xin chào") || strings.Contains(strings.ToLower(res.Text), "cảm ơn bạn rất nhiều") {
		t.Errorf("expected polite opening/gratitude stripped, got: %q", res.Text)
	}
	if !strings.Contains(res.Text, "DB") {
		t.Errorf("expected ultra VI rule 'cơ sở dữ liệu' -> 'DB', got: %q", res.Text)
	}
	// Verify Unicode sentence recapitalization on đ, ở, ư.
	if !strings.Contains(res.Text, "Đảm bảo") {
		t.Errorf("expected Unicode recapitalization 'đảm bảo' -> 'Đảm bảo', got: %q", res.Text)
	}
	if !strings.Contains(res.Text, "Được phép") {
		t.Errorf("expected Unicode recapitalization 'được phép' -> 'Được phép', got: %q", res.Text)
	}
	if !strings.Contains(res.Text, "Ở bước") {
		t.Errorf("expected Unicode recapitalization after period 'ở bước' -> 'Ở bước', got: %q", res.Text)
	}

	// Trailing whitespace in VI rules (context/dedup/structural/ultra) must never swallow '\n' before code fences.
	viFenceInput := "Dưới đây là đoạn code:\n```go\nfunc main() {}\n```"
	viFenceRes := CompressText(viFenceInput, "user", viCfg)
	if !strings.Contains(viFenceRes.Text, "Code:\n```go\nfunc main() {}\n```") {
		t.Errorf("vi_code_intro must preserve newline before opening code fence, got: %q", viFenceRes.Text)
	}

	// Uppercase Vietnamese case-folding under Go RE2 (?i).
	upperVI := "XIN CHÀO BẠN, VUI LÒNG HÃY ĐẢM BẢO RẰNG CƠ SỞ DỮ LIỆU HOẠT ĐỘNG ỔN ĐỊNH."
	upperRes := CompressText(upperVI, "user", viCfg)
	if strings.Contains(strings.ToUpper(upperRes.Text), "XIN CHÀO") || !strings.Contains(upperRes.Text, "DB") {
		t.Errorf("expected uppercase Vietnamese rules to match cleanly, got: %q", upperRes.Text)
	}

	// MinMessageLength MUST be measured in runes, NOT bytes!
	// 46 runes, 60 UTF-8 bytes due to multi-byte Vietnamese diacritics.
	shortVI := "Xin chào bạn, vui lòng kiểm tra dữ liệu ở đây!"
	runeCount := utf8.RuneCountInString(shortVI)
	byteCount := len(shortVI)
	if !(runeCount < 50 && byteCount >= 50) {
		t.Fatalf("test fixture invariant broken: runes=%d bytes=%d", runeCount, byteCount)
	}
	minLenCfg := viCfg
	minLenCfg.MinMessageLength = 50
	skipped := CompressText(shortVI, "user", minLenCfg)
	if skipped.Text != shortVI {
		t.Errorf("MinMessageLength=50 (runes=%d, bytes=%d) should skip text, got: %q", runeCount, byteCount, skipped.Text)
	}
}

func TestCaveman_CodeDominantSkipsProseCleanup(t *testing.T) {
	cfg := DefaultConfig().Caveman
	cfg.Enabled = true
	cfg.MinMessageLength = 10
	cfg.Intensity = CavemanIntensityLite
	cfg.AutoDetectLanguage = false
	cfg.Language = "en"

	samples := []struct {
		name string
		code string
	}{
		{
			name: "Go",
			code: "package main\n\nimport \"fmt\"\n\nfunc main() {\n    msg := fmt.Sprintf(\"hello   world\")\n    fmt.Println(msg)\n}",
		},
		{
			name: "Python",
			code: "def compute_sum(items):\n    total = 0\n    for item in items:\n        total += item\n    return total",
		},
		{
			name: "Rust",
			code: "pub fn validate(input: &str) -> bool {\n    let mut ok = true;\n    if input.is_empty() {\n        ok = false;\n    }\n    ok\n}",
		},
		{
			name: "JavaScript",
			code: "import { readFile } from \"node:fs\";\nexport function loadConfig() {\n    const target = \"/etc/app/config.json\";\n    return readFile(target);\n}",
		},
		{
			name: "SQL",
			code: "SELECT id, email\nFROM users\nWHERE active = true\nORDER BY created_at DESC;",
		},
		{
			name: "Shell",
			code: "#!/usr/bin/env bash\nset -euo pipefail\nexport APP_ENV=prod\necho \"deploying\"",
		},
		{
			name: "JSON",
			code: "{\n    \"service\": \"unified2api\",\n    \"enabled\": true,\n    \"retries\": 3\n}",
		},
		{
			name: "YAML",
			code: "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: app-config\n  namespace: default",
		},
	}

	for _, tc := range samples {
		t.Run(tc.name, func(t *testing.T) {
			if !isCodeDominantText(tc.code) {
				t.Fatalf("expected isCodeDominantText(%s) = true", tc.name)
			}
			res := CompressText(tc.code, "user", cfg)
			if res.Text != tc.code {
				t.Errorf("%s unfenced code was mutated:\ngot:\n%s\nwant:\n%s", tc.name, res.Text, tc.code)
			}
		})
	}

	// Non-code multi-line prose MUST NOT be classified as code-dominant.
	prose := "Hello there! Please help me review this.\nBasically the system is very slow right now.\nThank you so much for looking into it."
	if isCodeDominantText(prose) {
		t.Fatalf("regular prose was misclassified as code-dominant")
	}
}

func TestOutputStyles_AllStylesAndBilingualAutoClarity(t *testing.T) {
	expectedIDs := []string{"terse-prose", "less-code", "ponytail", "i-have-adhd", "antislop-ui", "antislop-copy"}
	catalog := ListOutputStyles()
	if len(catalog) != len(expectedIDs) {
		t.Fatalf("ListOutputStyles() len = %d, want %d", len(catalog), len(expectedIDs))
	}
	for i, wantID := range expectedIDs {
		if catalog[i].ID != wantID {
			t.Fatalf("catalog[%d].ID = %q, want %q", i, catalog[i].ID, wantID)
		}
	}

	// Verify all 6 styles x 3 levels x 2 languages are non-empty, static, zero CJK/emoji,
	// and antislop texts never include an em-dash.
	for _, id := range expectedIDs {
		for _, level := range []OutputStyleLevel{OutputStyleLevelLite, OutputStyleLevelFull, OutputStyleLevelUltra} {
			for _, lang := range []string{"en", "vi"} {
				s1 := BuildOutputStylesInstruction([]OutputStyleSelection{{ID: id, Level: level}}, lang)
				s2 := BuildOutputStylesInstruction([]OutputStyleSelection{{ID: id, Level: level}}, lang)
				if s1 == "" {
					t.Fatalf("empty instruction for (%s, %s, %s)", id, level, lang)
				}
				if s1 != s2 {
					t.Fatalf("non-deterministic instruction for (%s, %s, %s)", id, level, lang)
				}
				if !strings.HasPrefix(s1, OutputStyleMarker) {
					t.Fatalf("instruction for (%s, %s, %s) missing marker prefix", id, level, lang)
				}
				if containsCJKOrEmoji(s1) {
					t.Fatalf("CJK or emoji found in output style (%s, %s, %s)", id, level, lang)
				}
				if (id == "antislop-ui" || id == "antislop-copy") && strings.ContainsRune(s1, '\u2014') {
					t.Fatalf("em-dash found in antislop style (%s, %s, %s)", id, level, lang)
				}
			}
		}
	}

	// Verify deterministic catalog ordering, unknown ID drop, and boundary deduplication.
	combined := BuildOutputStylesInstruction([]OutputStyleSelection{
		{ID: "unknown-style", Level: OutputStyleLevelFull},
		{ID: "ponytail", Level: OutputStyleLevelLite},
		{ID: "less-code", Level: OutputStyleLevelLite},
		{ID: "antislop-copy", Level: OutputStyleLevelLite},
		{ID: "antislop-ui", Level: OutputStyleLevelLite},
	}, "en")
	if strings.Count(combined, SharedBoundaries) != 1 {
		t.Errorf("SharedBoundaries should appear once, count=%d", strings.Count(combined, SharedBoundaries))
	}
	if strings.Count(combined, SafetyBoundaries) != 1 {
		t.Errorf("SafetyBoundaries should be deduplicated across less-code + ponytail, count=%d", strings.Count(combined, SafetyBoundaries))
	}
	if strings.Count(combined, AntislopBoundaries) != 1 {
		t.Errorf("AntislopBoundaries should be deduplicated across antislop-ui + antislop-copy, count=%d", strings.Count(combined, AntislopBoundaries))
	}
	if strings.Index(combined, "Write the smallest change") > strings.Index(combined, "# Ponytail (lite)") {
		t.Errorf("expected deterministic catalog order (less-code before ponytail)")
	}

	styleCfg := OutputStylesConfig{
		Enabled:     true,
		AutoClarity: true,
		Styles:      []OutputStyleSelection{{ID: "terse-prose", Level: OutputStyleLevelFull}},
	}
	langCfg := DefaultConfig().Caveman
	langCfg.AutoDetectLanguage = true

	// Wire-safe injection + idempotency BEFORE autoClarity across all 3 protocols.
	protocolPayloads := []struct {
		name     string
		protocol Protocol
		body     string
	}{
		{
			name:     "OpenAIChat",
			protocol: ProtocolOpenAIChat,
			body:     `{"model":"gpt-4o","messages":[{"role":"user","content":"Summarize this architecture cleanly."}]}`,
		},
		{
			name:     "Anthropic",
			protocol: ProtocolAnthropic,
			body:     `{"model":"claude-3-7-sonnet","system":"Be accurate.","messages":[{"role":"user","content":"Summarize this architecture cleanly."}]}`,
		},
		{
			name:     "OpenAIResponses",
			protocol: ProtocolOpenAIResponses,
			body:     `{"model":"gpt-5","instructions":"Be accurate.","input":[{"type":"message","role":"user","content":[{"type":"input_text","text":"Summarize this architecture cleanly."}]}]}`,
		},
	}

	for _, tc := range protocolPayloads {
		t.Run("InjectAndIdempotency_"+tc.name, func(t *testing.T) {
			p, ok, err := AdaptBody([]byte(tc.body), tc.protocol)
			if err != nil || !ok {
				t.Fatalf("AdaptBody(%s) failed: %v", tc.name, err)
			}
			r1 := ApplyOutputStyles(p, styleCfg, langCfg)
			if !r1.Applied || len(r1.AppliedStyles) != 1 || r1.Language != "en" {
				t.Fatalf("first ApplyOutputStyles(%s) = %+v, want Applied=true", tc.name, r1)
			}
			// Second application MUST return already_applied (NOT security_warning from SHARED_BOUNDARIES!).
			r2 := ApplyOutputStyles(p, styleCfg, langCfg)
			if r2.Applied || r2.BypassReason != "already_applied" {
				t.Fatalf("second ApplyOutputStyles(%s) = %+v, want already_applied", tc.name, r2)
			}
			// Verify Anthropic never received a role:"system" entry inside messages[].
			if tc.protocol == ProtocolAnthropic {
				for _, m := range p.Messages {
					if m.Role == "system" {
						t.Fatalf("Anthropic messages[] must never contain role:system")
					}
				}
			}
		})
	}

	// Media bypass (always active even when AutoClarity is false).
	mediaBody := `{"model":"gpt-4o","messages":[{"role":"user","content":[{"type":"text","text":"Describe this."},{"type":"image_url","image_url":{"url":"https://example.com/a.png"}}]}]}`
	pm, ok, err := AdaptBody([]byte(mediaBody), ProtocolOpenAIChat)
	if err != nil || !ok {
		t.Fatalf("AdaptBody media failed: %v", err)
	}
	noClarityCfg := styleCfg
	noClarityCfg.AutoClarity = false
	rm := ApplyOutputStyles(pm, noClarityCfg, langCfg)
	if rm.Applied || rm.BypassReason != "media_content" {
		t.Fatalf("expected media_content bypass, got %+v", rm)
	}

	// Bilingual EN + VI autoClarity triggers across Chat, Anthropic, AND Responses API!
	triggers := []struct {
		name   string
		prompt string
		want   string
	}{
		{"EN_security", "Check this endpoint for a credential leak or vulnerability.", "security_warning"},
		{"VI_security", "Kiểm tra giúp mình xem API này có lỗ hổng bảo mật hay rò rỉ mật khẩu không.", "security_warning"},
		{"EN_irreversible", "Run DROP TABLE sessions to wipe old data permanently.", "irreversible_action"},
		{"VI_irreversible", "Thao tác này sẽ xóa vĩnh viễn dữ liệu và không thể hoàn tác.", "irreversible_action"},
		{"EN_clarify", "Can you explain in detail step by step how this scheduler works?", "clarification_requested"},
		{"VI_clarify", "Bạn giải thích chi tiết từng bước cơ chế hoạt động này nhé.", "clarification_requested"},
		{"EN_order", "First backup the cluster, then migrate the schema to production.", "order_sensitive_sequence"},
		{"VI_order", "Trước tiên hãy sao lưu dữ liệu, sau đó triển khai bản cập nhật.", "order_sensitive_sequence"},
	}

	for _, tr := range triggers {
		// Verify on Responses API (fixes OmniRoute's bug where Responses skipped autoClarity!) and OpenAI Chat.
		for _, proto := range []Protocol{ProtocolOpenAIChat, ProtocolAnthropic, ProtocolOpenAIResponses} {
			var body string
			switch proto {
			case ProtocolOpenAIChat:
				b, _ := json.Marshal(map[string]any{
					"model":    "gpt-4o",
					"messages": []any{map[string]any{"role": "user", "content": tr.prompt}},
				})
				body = string(b)
			case ProtocolAnthropic:
				b, _ := json.Marshal(map[string]any{
					"model":    "claude-3-7-sonnet",
					"system":   "Base system.",
					"messages": []any{map[string]any{"role": "user", "content": tr.prompt}},
				})
				body = string(b)
			case ProtocolOpenAIResponses:
				b, _ := json.Marshal(map[string]any{
					"model":        "gpt-5",
					"instructions": "Base instructions.",
					"input": []any{map[string]any{
						"type":    "message",
						"role":    "user",
						"content": []any{map[string]any{"type": "input_text", "text": tr.prompt}},
					}},
				})
				body = string(b)
			}
			p, ok, err := AdaptBody([]byte(body), proto)
			if err != nil || !ok {
				t.Fatalf("AdaptBody(%s,%s) failed: %v", tr.name, proto, err)
			}
			res := ApplyOutputStyles(p, styleCfg, langCfg)
			if res.Applied || res.BypassReason != tr.want {
				t.Errorf("trigger %s on %s: got Applied=%v BypassReason=%q, want %q", tr.name, proto, res.Applied, res.BypassReason, tr.want)
			}
		}
	}

	// Auto-detected Vietnamese prompt injects Vietnamese output styles.
	viStyleBody, _ := json.Marshal(map[string]any{
		"model":    "gpt-4o",
		"messages": []any{map[string]any{"role": "user", "content": "Tóm tắt kiến trúc hệ thống định tuyến này giúp mình."}},
	})
	pvi, ok, err := AdaptBody(viStyleBody, ProtocolOpenAIChat)
	if err != nil || !ok {
		t.Fatalf("AdaptBody VI failed: %v", err)
	}
	rvi := ApplyOutputStyles(pvi, styleCfg, langCfg)
	if !rvi.Applied || rvi.Language != "vi" {
		t.Fatalf("expected VI output style applied, got %+v", rvi)
	}
	if !strings.Contains(pvi.Messages[0].Slots[0].Text, "Trả lời cộc lốc") {
		t.Errorf("expected Vietnamese terse-prose instruction injected, got: %q", pvi.Messages[0].Slots[0].Text)
	}

	// OpenAI Chat system prompt containing policy keywords (e.g. "security") must NOT
	// false-trigger autoClarity on a benign user turn (uniform with Anthropic/Responses).
	chatSysBody, _ := json.Marshal(map[string]any{
		"model": "gpt-4o",
		"messages": []any{
			map[string]any{"role": "system", "content": "Follow strict security and delete confirmation policies."},
			map[string]any{"role": "user", "content": "List the exported functions in this package."},
		},
	})
	pcs, ok, err := AdaptBody(chatSysBody, ProtocolOpenAIChat)
	if err != nil || !ok {
		t.Fatalf("AdaptBody Chat system failed: %v", err)
	}
	rcs := ApplyOutputStyles(pcs, styleCfg, langCfg)
	if !rcs.Applied || rcs.BypassReason != "" {
		t.Errorf("system prompt keywords must not false-trigger autoClarity, got: %+v", rcs)
	}

	// Window-boundary regression: an inflected word ("deleted") straddling the 240-rune
	// window boundary after "first" must NOT falsely match "delete".
	// "First" ends at index 5; " " (1) + 232 'a's + " " (1) + "delete" (6) = 240 runes,
	// putting the trailing 'd' of "deleted" at rune 241 just past the window end.
	boundaryPrompt := "First " + strings.Repeat("a", 232) + " deleted old cache notes."
	pbBody, _ := json.Marshal(map[string]any{
		"model":    "gpt-4o",
		"messages": []any{map[string]any{"role": "user", "content": boundaryPrompt}},
	})
	ppb, ok, err := AdaptBody(pbBody, ProtocolOpenAIChat)
	if err != nil || !ok {
		t.Fatalf("AdaptBody window boundary failed: %v", err)
	}
	rpb := ApplyOutputStyles(ppb, styleCfg, langCfg)
	if !rpb.Applied || rpb.BypassReason != "" {
		t.Errorf("straddling inflected word 'deleted' at 240-rune boundary must not trigger order_sensitive_sequence, got: %+v", rpb)
	}
}
