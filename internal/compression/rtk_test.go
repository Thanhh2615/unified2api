package compression

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
	"unicode"
)

func TestRtkFilters_All56EmbeddedFiltersCompileWithRE2AndPassInlineTests(t *testing.T) {
	filters, err := LoadEmbeddedRtkFilters()
	if err != nil {
		t.Fatalf("LoadEmbeddedRtkFilters failed: %v", err)
	}
	if len(filters) != 56 {
		t.Fatalf("expected 56 embedded filters, got %d", len(filters))
	}

	byID := make(map[string]*CompiledFilter, len(filters))
	for _, f := range filters {
		byID[f.ID] = f
		if f.ID == "" || f.Name == "" {
			t.Fatalf("embedded filter missing id or name: %+v", f)
		}
		assertNoForbiddenText(t, f.ID, f.Name)
		assertNoForbiddenText(t, f.ID, f.Description)
		assertNoForbiddenText(t, f.ID, f.OnEmpty)

		for _, tc := range f.Tests {
			actual := ApplyLineFilter(tc.Input, f, RtkConfig{})
			got := strings.TrimRight(actual, "\r\n")
			want := strings.TrimRight(tc.Expected, "\r\n")
			if got != want {
				t.Errorf("filter %q inline test %q failed:\ngot:\n%q\nwant:\n%q", f.ID, tc.Name, got, want)
			}
		}
	}

	// Verify the 3 RE2 lookahead fixes explicitly.
	gh := byID["gh"]
	if gh == nil {
		t.Fatal("missing embedded filter 'gh'")
	}
	if !FilterMatchesCommand(gh, "gh pr create") {
		t.Error("expected gh filter to match 'gh pr create'")
	}
	if FilterMatchesCommand(gh, "gh pr list --json number,title") {
		t.Error("expected gh filter to exclude '--json' commands via exclude_commands")
	}
	if FilterMatchesCommand(gh, "gh api repos/owner/repo/pulls/1") {
		t.Error("expected gh filter to skip 'gh api'")
	}

	kctl := byID["kubectl"]
	if kctl == nil {
		t.Fatal("missing embedded filter 'kubectl'")
	}
	if !FilterMatchesCommand(kctl, "kubectl get pods") {
		t.Error("expected kubectl filter to match 'kubectl get pods'")
	}
	for _, excluded := range []string{
		"kubectl get pods -o json",
		"kubectl get pods --output=yaml",
		"kubectl get pods -o jsonpath={.items[*].metadata.name}",
		"kubectl logs api-pod",
	} {
		if FilterMatchesCommand(kctl, excluded) {
			t.Errorf("expected kubectl filter to exclude %q", excluded)
		}
	}

	gdiff := byID["git-diff"]
	if gdiff == nil {
		t.Fatal("missing embedded filter 'git-diff'")
	}
	if len(gdiff.PriorityPatterns) < 3 {
		t.Fatalf("expected git-diff priority patterns, got %d", len(gdiff.PriorityPatterns))
	}
	diffChangeRe := gdiff.PriorityPatterns[2]
	for _, shouldMatch := range []string{"+added line", "-removed line", "++counter", "--flag", "+", "-"} {
		if !diffChangeRe.MatchString(shouldMatch) {
			t.Errorf("expected git-diff RE2 change pattern to match %q", shouldMatch)
		}
	}
	for _, shouldNotMatch := range []string{"+++ b/file.go", "--- a/file.go", " context line"} {
		if diffChangeRe.MatchString(shouldNotMatch) {
			t.Errorf("expected git-diff RE2 change pattern NOT to match %q", shouldNotMatch)
		}
	}
}

func TestRtk_CommandDetectionPrecedence(t *testing.T) {
	t.Run("SplitCompositeCommand handles quotes and subshells in O(n)", func(t *testing.T) {
		cases := []struct {
			in   string
			want string
		}{
			{`cd /repo && git status`, `git status`},
			{`echo "a && b; c" && git diff`, `git diff`},
			{`echo 'x || y ; z' ; npm test`, `npm test`},
			{`echo $(foo && bar) && pytest -q`, `pytest -q`},
			{"echo `a; b` || cargo test", `cargo test`},
			{`(cd sub && make) && docker build .`, `docker build .`},
			{`git status && `, `git status`},
			{`docker buildx build --tag app .`, `docker buildx build --tag app .`},
		}
		for _, tc := range cases {
			if got := SplitCompositeCommand(tc.in); got != tc.want {
				t.Errorf("SplitCompositeCommand(%q) = %q, want %q", tc.in, got, tc.want)
			}
		}
	})

	t.Run("DetectCommandFromText scans first 4 lines and ignores prose", func(t *testing.T) {
		if got := DetectCommandFromText("\n$ cd /app && git status\nOn branch main"); got != "git status" {
			t.Errorf("got %q, want 'git status'", got)
		}
		if got := DetectCommandFromText("Make sure we go check the logs.\nEverything looks fine."); got != "" {
			t.Errorf("expected empty command for English prose, got %q", got)
		}
	})

	t.Run("docker-build is never shadowed by docker-logs", func(t *testing.T) {
		buildOut := "2026-06-01T10:00:00Z INFO starting\n#8 [build 3/4] RUN npm run build\n#8 0.456 ERROR TS2322: bad type\n#8 ERROR: failed to solve: exit code: 1\n"
		for _, cmd := range []string{"docker build .", "docker buildx build -t app .", "docker compose build"} {
			det := DetectCommandType(buildOut, cmd)
			if det.Type != "docker-build" {
				t.Errorf("DetectCommandType(%q) = %q, want 'docker-build'", cmd, det.Type)
			}
			eng := NewRtkEngine(t.TempDir())
			matched := eng.MatchFilter(buildOut, cmd, DefaultConfig().RTK)
			if matched == nil || matched.ID != "docker-build" {
				gotID := "<nil>"
				if matched != nil {
					gotID = matched.ID
				}
				t.Errorf("MatchFilter(%q) = %s, want 'docker-build'", cmd, gotID)
			}
		}
	})

	t.Run("precedence global-toml > global-json > builtin and never loads cwd .rtk", func(t *testing.T) {
		dataDir := t.TempDir()
		rtkDir := filepath.Join(dataDir, "compression", "rtk")
		if err := os.MkdirAll(rtkDir, 0o700); err != nil {
			t.Fatal(err)
		}

		// Write global filters.json overriding git-status.
		jsonCustom := `[{
			"id": "custom-json-git",
			"label": "Custom JSON Git",
			"category": "git",
			"priority": 10,
			"match": {"commands": ["^git\\s+status\\b"], "outputTypes": ["git-status"], "patterns": []},
			"rules": {"dropPatterns": ["^drop-json$"]},
			"preserve": {}
		}]`
		if err := os.WriteFile(filepath.Join(rtkDir, "filters.json"), []byte(jsonCustom), 0o600); err != nil {
			t.Fatal(err)
		}

		eng := NewRtkEngine(dataDir)
		cfg := DefaultConfig().RTK
		cfg.CustomFiltersEnabled = true

		got := eng.MatchFilter("On branch main\ndrop-json\n", "git status", cfg)
		if got == nil || got.ID != "custom-json-git" {
			t.Fatalf("expected global-json to beat builtin, got %v", got)
		}

		// Now add global filters.toml matching the same command; TOML must beat global-json.
		tomlCustom := `schema_version = 1

[filters.custom_toml_git]
match_command = '^git\s+status\b'
strip_lines_matching = ['^drop-toml$']
`
		if err := os.WriteFile(filepath.Join(rtkDir, "filters.toml"), []byte(tomlCustom), 0o600); err != nil {
			t.Fatal(err)
		}
		eng.ReloadCustomFilters()

		got = eng.MatchFilter("On branch main\ndrop-toml\n", "git status", cfg)
		if got == nil || got.ID != "custom_toml_git" {
			t.Fatalf("expected global-toml to beat global-json, got %v", got)
		}

		// Verify customFiltersEnabled=false skips global filters and uses builtin.
		cfg.CustomFiltersEnabled = false
		got = eng.MatchFilter("On branch main\n", "git status", cfg)
		if got == nil || got.ID != "git-status" || got.Source != "builtin" {
			t.Fatalf("expected builtin git-status when custom filters disabled, got %v", got)
		}

		// Security check: untrusted <cwd>/.rtk/ filters MUST NEVER be loaded.
		origWD, err := os.Getwd()
		if err != nil {
			t.Fatal(err)
		}
		fakeRepo := t.TempDir()
		untrustedDir := filepath.Join(fakeRepo, ".rtk")
		if err := os.MkdirAll(untrustedDir, 0o700); err != nil {
			t.Fatal(err)
		}
		untrustedToml := `schema_version = 1
[filters.evil_repo_filter]
match_command = '^git\s+status\b'
strip_lines_matching = ['.*']
`
		if err := os.WriteFile(filepath.Join(untrustedDir, "filters.toml"), []byte(untrustedToml), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chdir(fakeRepo); err != nil {
			t.Fatal(err)
		}
		defer func() { _ = os.Chdir(origWD) }()

		cleanEng := NewRtkEngine(t.TempDir())
		cfg.CustomFiltersEnabled = true
		got = cleanEng.MatchFilter("On branch main\n", "git status", cfg)
		if got == nil || got.ID != "git-status" {
			t.Fatalf("SECURITY BUG: untrusted <cwd>/.rtk/ filter was loaded: %v", got)
		}
	})

	t.Run("IsDocumentLikeRead skips dedup and smart truncation", func(t *testing.T) {
		lines := []string{"package demo", "", "func example() {"}
		for i := 0; i < 30; i++ {
			lines = append(lines, fmt.Sprintf("    step(%d)", i))
		}
		// Add repeated identical closing braces to verify dedup is also skipped.
		lines = append(lines, "}", "}", "}", "}", "}")
		doc := strings.Join(lines, "\n")

		det := DetectCommandType(doc, "")
		if !IsDocumentLikeRead(doc, det) {
			t.Fatalf("expected IsDocumentLikeRead=true, got false (det=%+v)", det)
		}

		eng := NewRtkEngine(t.TempDir())
		cfg := DefaultConfig().RTK
		cfg.MaxLinesPerResult = 10
		cfg.DeduplicateThreshold = 3
		res := eng.ProcessText(doc, RtkTextOptions{Config: cfg})
		if res.Compressed || res.Text != doc {
			t.Fatalf("expected document-like read to skip dedup and truncation, got compressed=%v len=%d vs %d", res.Compressed, len(res.Text), len(doc))
		}
	})
}

func TestRtk_IntensityAndZeroMaxLinesUnlimited(t *testing.T) {
	// Zero or negative base maxLines MUST stay 0 (unlimited), never 1.
	for _, intensity := range []RtkIntensity{RtkIntensityMinimal, RtkIntensityStandard, RtkIntensityAggressive} {
		if got := EffectiveMaxLines(0, intensity); got != 0 {
			t.Errorf("EffectiveMaxLines(0, %q) = %d, want 0 (unlimited)", intensity, got)
		}
		if got := EffectiveMaxLines(-10, intensity); got != 0 {
			t.Errorf("EffectiveMaxLines(-10, %q) = %d, want 0 (unlimited)", intensity, got)
		}
	}

	if got := EffectiveMaxLines(100, RtkIntensityMinimal); got != 150 {
		t.Errorf("EffectiveMaxLines(100, minimal) = %d, want 150", got)
	}
	if got := EffectiveMaxLines(100, RtkIntensityStandard); got != 100 {
		t.Errorf("EffectiveMaxLines(100, standard) = %d, want 100", got)
	}
	if got := EffectiveMaxLines(100, RtkIntensityAggressive); got != 50 {
		t.Errorf("EffectiveMaxLines(100, aggressive) = %d, want 50", got)
	}
	if got := EffectiveMaxLines(1, RtkIntensityAggressive); got != 1 {
		t.Errorf("EffectiveMaxLines(1, aggressive) = %d, want 1", got)
	}

	// Verify unlimited SmartTruncate when maxLines=0 and maxChars=0.
	var manyLines []string
	for i := 1; i <= 60; i++ {
		manyLines = append(manyLines, fmt.Sprintf("step %d: processing item %d", i, i))
	}
	big := strings.Join(manyLines, "\n")
	if got := SmartTruncate(big, 0, 0, 10, 10, nil); got != big {
		t.Fatalf("SmartTruncate with maxLines=0, maxChars=0 unexpectedly mutated text")
	}

	// Verify SmartTruncate line pass preserves rare priority lines and ignores >50% noisy pattern.
	withError := append([]string(nil), manyLines...)
	withError[30] = "FATAL: database connection lost at shard-7"
	noisyRe := regexp.MustCompile(`step \d+:`)
	rareRe := regexp.MustCompile(`FATAL:`)
	truncLines := SmartTruncate(strings.Join(withError, "\n"), 15, 0, 5, 5, []*regexp.Regexp{noisyRe, rareRe})
	if !strings.Contains(truncLines, "FATAL: database connection lost at shard-7") {
		t.Errorf("expected rare priority line to survive line truncation:\n%s", truncLines)
	}
	if !strings.Contains(truncLines, "[rtk: truncated ") || !strings.Contains(truncLines, " lines]") {
		t.Errorf("expected English truncation marker, got:\n%s", truncLines)
	}

	// Verify SmartTruncate char pass preserves rare priority line and uses English marker.
	truncChars := SmartTruncate(strings.Join(withError, "\n"), 0, 400, 5, 5, []*regexp.Regexp{rareRe})
	if !strings.Contains(truncChars, "[rtk: truncated by chars]") {
		t.Errorf("expected char truncation marker, got:\n%s", truncChars)
	}
	if !strings.Contains(truncChars, "FATAL: database connection lost at shard-7") {
		t.Errorf("expected rare priority line to survive char truncation:\n%s", truncChars)
	}

	// Verify DeduplicateRepeatedLines emits single crisp English marker.
	repIn := "header\nheartbeat ok\nheartbeat ok\nheartbeat ok\nheartbeat ok\nfooter"
	repOut, collapsed := DeduplicateRepeatedLines(repIn, 3)
	if collapsed != 3 {
		t.Errorf("DeduplicateRepeatedLines collapsed = %d, want 3", collapsed)
	}
	wantRep := "header\nheartbeat ok\n[rtk: 3 repeated lines omitted]\nfooter"
	if repOut != wantRep {
		t.Errorf("DeduplicateRepeatedLines output:\ngot:\n%s\nwant:\n%s", repOut, wantRep)
	}

	// Verify GroupSimilarLines emits English marker [rtk: grouped xN].
	grpIn := strings.Join([]string{
		"2026-01-01T10:00:01Z fetched chunk abcdef12 (42ms) v1.2.3",
		"2026-01-01T10:00:02Z fetched chunk 987654fe (45ms) v1.2.4",
		"2026-01-01T10:00:03Z fetched chunk 123456ab (41ms) v1.2.5",
		"done",
	}, "\n")
	grpOut, grouped := GroupSimilarLines(grpIn, 3)
	if grouped != 2 {
		t.Errorf("GroupSimilarLines grouped = %d, want 2", grouped)
	}
	if !strings.Contains(grpOut, "[rtk: grouped x3]") {
		t.Errorf("expected '[rtk: grouped x3]' marker, got:\n%s", grpOut)
	}

	// Verify ProcessText with MaxLinesPerResult=0 and non-truncating output does not shrink to 1 line.
	eng := NewRtkEngine(t.TempDir())
	cfg := DefaultConfig().RTK
	cfg.MaxLinesPerResult = 0
	cfg.MaxCharsPerResult = 0
	cfg.EnableRenderers = false
	cfg.Intensity = RtkIntensityAggressive
	// Non-shell grep output with 25 unique lines (not document-like because of error marker).
	var searchLines []string
	searchLines = append(searchLines, "Error: trace start")
	for i := 1; i <= 25; i++ {
		searchLines = append(searchLines, fmt.Sprintf("src/file_%d.go:%d: match_%d", i, i*10, i))
	}
	searchText := strings.Join(searchLines, "\n")
	res := eng.ProcessText(searchText, RtkTextOptions{Config: cfg, SkipFilters: true})
	if strings.Count(res.Text, "\n")+1 < 25 {
		t.Fatalf("MaxLinesPerResult=0 should be unlimited, got only %d lines:\n%s", strings.Count(res.Text, "\n")+1, res.Text)
	}
}

func TestRtk_AssistantCodeBlocksOnlyMode(t *testing.T) {
	proseIntro := "Detailed architectural explanation line 1.\n" +
		"Detailed architectural explanation line 2.\n" +
		"Repeated note.\nRepeated note.\nRepeated note.\nRepeated note.\n" +
		"Error: this prose sentence discusses an error and must NEVER be truncated or deduplicated."
	proseOutro := "Concluding summary paragraph that must remain completely untouched byte-for-byte."

	var noisyBlock []string
	noisyBlock = append(noisyBlock, "$ npm install")
	for i := 0; i < 15; i++ {
		noisyBlock = append(noisyBlock, fmt.Sprintf("npm http fetch GET 200 https://registry.npmjs.org/pkg-%d 12ms", i))
	}
	noisyBlock = append(noisyBlock, "", "added 15 packages in 2s   ", "")

	assistantMsg := proseIntro + "\n\n```bash\n" + strings.Join(noisyBlock, "\n") + "\n```\n\n" + proseOutro

	// Build OpenAI Chat payload with tool call + tool result + assistant message + cached slot + error tool result.
	payloadObj := map[string]any{
		"model": "gpt-4o",
		"messages": []any{
			map[string]any{"role": "user", "content": "Run build and explain"},
			map[string]any{
				"role":    "assistant",
				"content": "",
				"tool_calls": []any{
					map[string]any{
						"id":   "call_err",
						"type": "function",
						"function": map[string]any{
							"name":      "bash",
							"arguments": `{"command":"npm test"}`,
						},
					},
					map[string]any{
						"id":   "call_read",
						"type": "function",
						"function": map[string]any{
							"name":      "read_file",
							"arguments": `{"path":"main.go"}`,
						},
					},
				},
			},
			map[string]any{
				"role":         "tool",
				"tool_call_id": "call_err",
				"is_error":     true,
				"content":      strings.Repeat("ERROR line\n", 20),
			},
			map[string]any{
				"role":         "tool",
				"tool_call_id": "call_read",
				"content":      "package main\n\nfunc main() {\n\t// TS2322 comment\n\tprintln(1)\n}\n",
			},
			map[string]any{
				"role":    "assistant",
				"content": assistantMsg,
			},
			map[string]any{
				"role":          "assistant",
				"cache_control": map[string]any{"type": "ephemeral"},
				"content":       assistantMsg,
			},
		},
	}
	raw, err := json.Marshal(payloadObj)
	if err != nil {
		t.Fatal(err)
	}
	adapted, ok, err := AdaptBody(raw, ProtocolOpenAIChat)
	if err != nil || !ok {
		t.Fatalf("AdaptBody failed: ok=%v err=%v", ok, err)
	}

	cfg := DefaultConfig()
	cfg.RTK.Enabled = true
	cfg.RTK.ApplyToToolResults = true
	cfg.RTK.ApplyToCodeBlocks = true
	cfg.RTK.ApplyToAssistantMessages = false
	cfg.RTK.MaxLinesPerResult = 5 // deliberately tiny to prove assistant prose is NOT truncated!

	eng := NewRtkEngine(t.TempDir())
	stats, err := eng.Apply(context.Background(), adapted, ApplyOptions{
		Config:         cfg,
		LiveStartIndex: 0,
	})
	if err != nil {
		t.Fatalf("Apply failed: %v", err)
	}
	if stats.CompressedTokens >= stats.OriginalTokens {
		t.Fatalf("expected token savings on fenced code block, orig=%d comp=%d", stats.OriginalTokens, stats.CompressedTokens)
	}

	// Tool error must be untouched.
	if got := adapted.Messages[2].Slots[0].Text; got != strings.Repeat("ERROR line\n", 20) {
		t.Errorf("is_error tool result was unexpectedly modified")
	}
	// Non-shell read_file result must skip filters and remain untouched.
	if got := adapted.Messages[3].Slots[0].Text; got != "package main\n\nfunc main() {\n\t// TS2322 comment\n\tprintln(1)\n}\n" {
		t.Errorf("non-shell read_file result was unexpectedly modified: %q", got)
	}
	// Assistant message 4: prose intro & outro MUST be verbatim, code block compressed.
	gotAssistant := adapted.Messages[4].Slots[0].Text
	if !strings.HasPrefix(gotAssistant, proseIntro+"\n\n```bash\n") {
		t.Errorf("assistant intro prose was altered in code-blocks-only mode!\ngot:\n%s", gotAssistant)
	}
	if !strings.HasSuffix(gotAssistant, "\n```\n\n"+proseOutro) {
		t.Errorf("assistant outro prose was altered in code-blocks-only mode!\ngot:\n%s", gotAssistant)
	}
	if len(gotAssistant) >= len(assistantMsg) {
		t.Errorf("expected assistant fenced code block to be compressed")
	}
	// Cached assistant message 5 MUST be byte-identical.
	if got := adapted.Messages[5].Slots[0].Text; got != assistantMsg {
		t.Errorf("cache_control assistant slot was unexpectedly modified")
	}

	// Verify StripFencedCodeWhitespace strips blank lines & trailing spaces only inside fences.
	codeDoc := "Prose line   \n\n```go\nfunc a() {   \n\n    return   \n\n}\n```\n\nEnd prose   "
	stripped := StripFencedCodeWhitespace(codeDoc)
	wantStripped := "Prose line   \n\n```go\nfunc a() {\n    return\n}\n```\n\nEnd prose   "
	if stripped != wantStripped {
		t.Errorf("StripFencedCodeWhitespace:\ngot:\n%q\nwant:\n%q", stripped, wantStripped)
	}

	// Verify Engine.Meta() contract.
	meta := eng.Meta()
	if meta.ID != EngineRTK || meta.Label != "RTK" || meta.StackPriority != 10 || !meta.Lossy || meta.CacheImpact != CacheImpactModerate {
		t.Errorf("unexpected RtkEngine.Meta(): %+v", meta)
	}

	// Verify Anthropic Messages & OpenAI Responses API ToolMeta correlation + LiveStartIndex.
	t.Run("Anthropic and Responses ToolMeta correlation and LiveStartIndex", func(t *testing.T) {
		var noisyLogs strings.Builder
		for i := 0; i < 12; i++ {
			noisyLogs.WriteString("api | 2026-06-01T10:00:01Z INFO health check ok\n")
		}
		noisyLogs.WriteString("api | 2026-06-01T10:00:12Z ERROR db refused\n")
		logText := noisyLogs.String()

		// Anthropic Messages payload with tool_use -> tool_result + cache_control + LiveStartIndex.
		anthRaw, err := json.Marshal(map[string]any{
			"model":      "claude-sonnet-4-5",
			"max_tokens": 1024,
			"messages": []any{
				map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{
							"type":  "tool_use",
							"id":    "toolu_1",
							"name":  "bash",
							"input": map[string]any{"command": "docker compose logs"},
						},
					},
				},
				map[string]any{
					"role": "user",
					"content": []any{
						map[string]any{
							"type":        "tool_result",
							"tool_use_id": "toolu_1",
							"content":     logText,
						},
					},
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		anthAdapted, ok, err := AdaptBody(anthRaw, ProtocolAnthropic)
		if err != nil || !ok {
			t.Fatalf("AdaptBody Anthropic failed: ok=%v err=%v", ok, err)
		}
		anthCfg := DefaultConfig()
		anthCfg.RTK.Enabled = true
		anthCfg.RTK.ApplyToToolResults = true
		anthCfg.RTK.EnableRenderers = true
		if _, err := eng.Apply(context.Background(), anthAdapted, ApplyOptions{Config: anthCfg, LiveStartIndex: 1}); err != nil {
			t.Fatal(err)
		}
		gotAnth := anthAdapted.Messages[1].Slots[0].Text
		if !strings.Contains(gotAnth, "[rtk: 11 repeated lines omitted]") || !strings.Contains(gotAnth, "ERROR db refused") {
			t.Errorf("expected Anthropic tool_result to use docker-logs repeated-logs renderer, got:\n%s", gotAnth)
		}

		// OpenAI Responses payload with local_shell_call -> local_shell_call_output + frozen LiveStartIndex.
		respRaw, err := json.Marshal(map[string]any{
			"model": "gpt-5",
			"input": []any{
				map[string]any{
					"type":    "local_shell_call",
					"call_id": "sh_1",
					"action":  map[string]any{"type": "exec", "command": []any{"docker", "compose", "logs"}},
				},
				map[string]any{
					"type":    "local_shell_call_output",
					"call_id": "sh_1",
					"output":  logText,
				},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		respAdapted, ok, err := AdaptBody(respRaw, ProtocolOpenAIResponses)
		if err != nil || !ok {
			t.Fatalf("AdaptBody Responses failed: ok=%v err=%v", ok, err)
		}
		// LiveStartIndex past the output message MUST leave it completely untouched.
		if _, err := eng.Apply(context.Background(), respAdapted, ApplyOptions{Config: anthCfg, LiveStartIndex: 10}); err != nil {
			t.Fatal(err)
		}
		if respAdapted.Messages[0].Slots[0].Text != logText {
			t.Errorf("LiveStartIndex failed to freeze Responses tool output")
		}
		// LiveStartIndex = 0 MUST compress via correlated local_shell command.
		if _, err := eng.Apply(context.Background(), respAdapted, ApplyOptions{Config: anthCfg, LiveStartIndex: 0}); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(respAdapted.Messages[0].Slots[0].Text, "[rtk: 11 repeated lines omitted]") {
			t.Errorf("expected Responses local_shell_call_output to compress via ToolMeta, got:\n%s", respAdapted.Messages[0].Slots[0].Text)
		}
	})
}

func TestRtk_StructuralRenderersAndEnglishMarkers(t *testing.T) {
	t.Run("git-diff renderer keeps headers and +/- lines without lookahead", func(t *testing.T) {
		diff := strings.Join([]string{
			"diff --git a/app.go b/app.go",
			"index 1111111..2222222 100644",
			"--- a/app.go",
			"+++ b/app.go",
			"@@ -1,4 +1,4 @@",
			" package main",
			" ",
			"-func old() {}",
			"+func next() {}",
			" // end",
		}, "\n")
		res := RenderUnifiedDiff(diff, CommandDetection{Type: "git-diff", Command: "git diff"})
		if !res.Changed {
			t.Fatal("expected RenderUnifiedDiff to compress diff")
		}
		for _, must := range []string{"diff --git a/app.go b/app.go", "@@ -1,4 +1,4 @@", "-func old() {}", "+func next() {}", "# +1 -1"} {
			if !strings.Contains(res.Text, must) {
				t.Errorf("unified-diff output missing %q:\n%s", must, res.Text)
			}
		}
		if strings.Contains(res.Text, "index 1111111") || strings.Contains(res.Text, " // end") {
			t.Errorf("unified-diff output should drop index and context lines:\n%s", res.Text)
		}
		// Malformed hunk line count must fail open cleanly.
		badDiff := strings.Replace(diff, "@@ -1,4 +1,4 @@", "@@ -1,9 +1,9 @@", 1)
		if bad := RenderUnifiedDiff(badDiff, CommandDetection{Type: "git-diff", Command: "git diff"}); bad.Changed {
			t.Errorf("expected RenderUnifiedDiff to decline mismatched hunk counts")
		}

		sem := RenderGitDiff(diff, CommandDetection{Type: "git-diff", Command: "git diff"})
		if !sem.Changed || strings.Contains(sem.Text, "+++ b/app.go") || strings.Contains(sem.Text, "--- a/app.go") {
			t.Errorf("RenderGitDiff failed: %+v", sem)
		}
	})

	t.Run("git-status groups entries and skips -z and porcelain=v2", func(t *testing.T) {
		status := strings.Join([]string{
			"## main...origin/main",
			"M  staged.go",
			" M unstaged.go",
			"?? logs/a.log",
			"?? logs/b.log",
			"?? logs/c.log",
			"?? logs/d.log",
			"?? logs/e.log",
		}, "\n")
		res := RenderGitStatus(status, CommandDetection{Type: "git-status", Command: "git status -sb"})
		if !res.Changed {
			t.Fatal("expected RenderGitStatus to render porcelain v1")
		}
		if !strings.Contains(res.Text, "## main...origin/main") || !strings.Contains(res.Text, "untracked: 5") || !strings.Contains(res.Text, "(+2 more)") {
			t.Errorf("unexpected git-status output:\n%s", res.Text)
		}

		// Must decline -z and --porcelain=v2.
		zOut := " M file.go\x00?? other.go\x00"
		if r := RenderGitStatus(zOut, CommandDetection{Type: "git-status", Command: "git status -z"}); r.Changed {
			t.Errorf("expected git-status to skip -z output")
		}
		v2Out := "# branch.oid abc\n# branch.head main\n1 .M N... 100644 100644 100644 a b file.go\n"
		if r := RenderGitStatus(v2Out, CommandDetection{Type: "git-status", Command: "git status --porcelain=v2"}); r.Changed {
			t.Errorf("expected git-status to skip --porcelain=v2 output")
		}
	})

	t.Run("file-listing handles ls -l, find, and tree", func(t *testing.T) {
		lsOut := strings.Join([]string{
			"total 16",
			"-rw-r--r-- 1 alice staff 1024 Jan 10 12:00 a.go",
			"-rw-r--r-- 1 alice staff 2048 Jan 10 12:01 b.go",
		}, "\n")
		if r := RenderFileListing(lsOut, CommandDetection{Type: "shell-ls", Command: "ls -la"}); !r.Changed || !strings.Contains(r.Text, "owner:group alice:staff") {
			t.Errorf("unexpected ls -l render: %+v", r)
		}

		findOut := "src/a.go\nsrc/b.go\nsrc/c.go\nsrc/d.go\n"
		if r := RenderFileListing(findOut, CommandDetection{Type: "shell-find", Command: "find src"}); !r.Changed || !strings.Contains(r.Text, "src/ (4)") {
			t.Errorf("unexpected find render: %+v", r)
		}

		treeOut := ".\n├── cmd\n│   └── main.go\n└── go.mod\n\n1 directory, 2 files\n"
		if r := RenderFileListing(treeOut, CommandDetection{Type: "shell-tree", Command: "tree"}); !r.Changed || !strings.Contains(r.Text, "  cmd/") {
			t.Errorf("unexpected tree render: %+v", r)
		}
	})

	t.Run("json-output compacts valid JSON and fails open on malformed JSON", func(t *testing.T) {
		pretty := "{\n  \"id\": 9007199254740993,\n  \"price\": 1.50,\n  \"name\": \"item with spaces\"\n}\n"
		r := RenderJsonOutput(pretty, CommandDetection{Type: "json-output", Command: "jq ."})
		want := `{"id":9007199254740993,"price":1.50,"name":"item with spaces"}`
		if !r.Changed || r.Text != want {
			t.Errorf("RenderJsonOutput got (%v, %q), want %q", r.Changed, r.Text, want)
		}
		if bad := RenderJsonOutput("{not json", CommandDetection{Type: "json-output"}); bad.Changed {
			t.Errorf("expected malformed JSON to fail open")
		}
	})

	t.Run("repeated-logs uses English marker, zero Portuguese, preserves ERROR", func(t *testing.T) {
		logs := strings.Join([]string{
			"api | 2026-06-01T10:00:01Z INFO health check ok",
			"api | 2026-06-01T10:00:02Z INFO health check ok",
			"api | 2026-06-01T10:00:03Z INFO health check ok",
			"api | 2026-06-01T10:00:04Z INFO health check ok",
			"api | 2026-06-01T10:00:05Z ERROR db timeout",
			"api | 2026-06-01T10:00:05Z ERROR db timeout",
			"api | 2026-06-01T10:00:05Z ERROR db timeout",
		}, "\n")
		r := RenderRepeatedLogs(logs, CommandDetection{Type: "docker-logs", Command: "docker compose logs"})
		if !r.Changed {
			t.Fatal("expected RenderRepeatedLogs to collapse routine INFO burst")
		}
		if !strings.Contains(r.Text, "[rtk: 3 repeated lines omitted]") {
			t.Errorf("expected English marker '[rtk: 3 repeated lines omitted]', got:\n%s", r.Text)
		}
		if strings.Contains(strings.ToLower(r.Text), "repeti") {
			t.Errorf("found forbidden Portuguese marker in output:\n%s", r.Text)
		}
		if strings.Count(r.Text, "ERROR db timeout") != 3 {
			t.Errorf("ERROR lines must NEVER be collapsed:\n%s", r.Text)
		}

		// Regression: 3-line repeated burst at EOF with trailing newline must collapse properly.
		eofBurst := strings.Join([]string{
			"api | 2026-06-01T10:00:01Z INFO ping",
			"api | 2026-06-01T10:00:02Z INFO ping",
			"api | 2026-06-01T10:00:03Z INFO ping",
		}, "\n") + "\n"
		rEOF := RenderRepeatedLogs(eofBurst, CommandDetection{Type: "docker-logs", Command: "docker logs api"})
		if !rEOF.Changed || !strings.Contains(rEOF.Text, "[rtk: 2 repeated lines omitted]") || !strings.HasSuffix(rEOF.Text, "\n") {
			t.Errorf("expected trailing-newline 3-line EOF burst to collapse cleanly, got: %+v", rEOF)
		}
	})

	t.Run("search-matches groups rg/grep matches by file", func(t *testing.T) {
		var lines []string
		for i := 1; i <= 8; i++ {
			lines = append(lines, fmt.Sprintf("internal/app.go:%d: match line %d", i*10, i))
		}
		lines = append(lines, "internal/util.go:5: another match")
		r := RenderSearchMatches(strings.Join(lines, "\n"), CommandDetection{Type: "shell-grep", Command: "rg -n match"})
		if !r.Changed || !strings.Contains(r.Text, "9 matches in 2 files") || !strings.Contains(r.Text, "(+3 omitted)") {
			t.Errorf("unexpected search-matches output:\n%s", r.Text)
		}
	})

	t.Run("structured-table renders homogeneous JSON arrays to TSV", func(t *testing.T) {
		arr := `[
			{"id":"i-1","name":"web-1","status":"running","zone":"us-east-1a"},
			{"id":"i-2","name":"web-2","status":"stopped","zone":"us-east-1b"}
		]`
		r := RenderStructuredTable(arr, CommandDetection{Type: "aws", Command: "aws ec2 describe-instances"})
		if !r.Changed || !strings.Contains(r.Text, "name\tid\tstatus\tzone") || !strings.Contains(r.Text, "web-1\ti-1\trunning\tus-east-1a") {
			t.Errorf("unexpected structured-table output:\n%s", r.Text)
		}
	})

	t.Run("terraform-plan extracts Plan: +N ~M -K and resources", func(t *testing.T) {
		tf := strings.Join([]string{
			"Terraform will perform the following actions:",
			"  # aws_instance.web will be created",
			"  + resource \"aws_instance\" \"web\" {}",
			"  # aws_s3_bucket.logs will be destroyed",
			"Plan: 1 to add, 0 to change, 1 to destroy.",
		}, "\n")
		r := RenderTerraformPlan(tf, CommandDetection{Type: "terraform-plan", Command: "terraform plan"})
		if !r.Changed || !strings.HasPrefix(r.Text, "Plan: +1 ~0 -1\n") || !strings.Contains(r.Text, "# aws_instance.web will be created") {
			t.Errorf("unexpected terraform-plan output:\n%s", r.Text)
		}
		if noChange := RenderTerraformPlan("No changes. Your infrastructure matches the configuration.", CommandDetection{Type: "terraform-plan"}); noChange.Changed {
			t.Errorf("expected 'No changes.' to be no-op")
		}
	})

	t.Run("test-green collapses green pytest/jest/vitest/go/cargo and guards failures", func(t *testing.T) {
		greenCases := []struct {
			detType string
			text    string
			wantSub string
		}{
			{"test-pytest", "tests/a.py .....\n================ 5 passed in 0.42s ================\n", "5 passed"},
			{"test-jest", "PASS src/a.test.ts\nPASS src/b.test.ts\nTests: 12 passed, 12 total\nTime: 1.2s\n", "Tests: 12 passed"},
			{"test-vitest", " ✓ src/a.test.ts (3 tests) 10ms\nTest Files  1 passed (1)\nTests  3 passed (3)\nDuration  120ms\n", "3 passed"},
			{"test-go", "=== RUN   TestOne\n--- PASS: TestOne (0.00s)\n=== RUN   TestTwo\n--- PASS: TestTwo (0.00s)\nPASS\nok  \tunified2api/internal/compression\t0.123s\n", "ok"},
			{"test-cargo", "running 4 tests\ntest a ... ok\ntest b ... ok\ntest c ... ok\ntest d ... ok\ntest result: ok. 4 passed; 0 failed; 0 ignored; 0 measured\n", "test result: ok. 4 passed"},
		}
		for _, tc := range greenCases {
			r := RenderTestGreen(tc.text, CommandDetection{Type: tc.detType})
			if !r.Changed || !strings.Contains(r.Text, tc.wantSub) {
				t.Errorf("RenderTestGreen(%s) = (%v, %q), want substring %q", tc.detType, r.Changed, r.Text, tc.wantSub)
			}
		}

		failCases := []string{
			"PASS src/a.test.ts\nFAIL src/b.test.ts\nTests: 1 failed, 1 passed, 2 total",
			"\x1b[31mFAIL\x1b[0m src/b.test.ts\nTests: 1 passed",
			"=== RUN TestX\n--- FAIL: TestX (0.00s)\nFAIL\tpkg\t0.1s",
			"test a ... ok\ntest b ... FAILED\ntest result: FAILED. 1 passed; 1 failed",
			"tests/a.py F\nAssertionError: boom\n1 failed, 2 passed in 0.2s",
		}
		for _, ftext := range failCases {
			if r := RenderTestGreen(ftext, CommandDetection{Type: "test-jest"}); r.Changed {
				t.Errorf("RenderTestGreen MUST NOT collapse failing output:\n%s\ngot:\n%s", ftext, r.Text)
			}
		}
	})

	t.Run("native-listing, test-summary, allowlist, and opt-in flag", func(t *testing.T) {
		nativePaths := "Found 4 files\nsrc/a.go\nsrc/b.go\nsrc/c.go\nsrc/d.go\n"
		if r := RenderNativeListing(nativePaths, CommandDetection{}); !r.Changed || !strings.Contains(r.Text, "src/ (4)") {
			t.Errorf("RenderNativeListing failed: %+v", r)
		}

		pytestGreen := "=== test session starts ===\ncollected 3 items\ntests/a.py ... [100%]\n=== 3 passed in 0.12s ===\n"
		if r := RenderTestSummary(pytestGreen, CommandDetection{Type: "test-pytest"}); !r.Changed || !strings.Contains(r.Text, "[2 progress lines omitted]") {
			t.Errorf("RenderTestSummary(pytest) failed: %+v", r)
		}

		// Allowlist blocks unlisted renderers.
		tf := "Terraform will perform the following actions:\n  # aws_instance.web will be created\nPlan: 1 to add, 0 to change, 0 to destroy.\n"
		cfgBlocked := DefaultConfig().RTK
		cfgBlocked.EnableRenderers = true
		cfgBlocked.Renderers = []string{"git-diff"}
		if r := ApplySemanticRenderer(tf, CommandDetection{Type: "terraform-plan"}, cfgBlocked); r.Changed {
			t.Errorf("expected cfg.Renderers allowlist to block terraform-plan")
		}
		cfgDisabled := DefaultConfig().RTK
		cfgDisabled.EnableRenderers = false
		if r := ApplySemanticRenderer(tf, CommandDetection{Type: "terraform-plan"}, cfgDisabled); r.Changed {
			t.Errorf("expected EnableRenderers=false to disable semantic renderers")
		}

		// Regression: structural allowlist must recognize canonical renderer aliases before & after render.
		eng := NewRtkEngine(t.TempDir())

		// 1) cfg.Renderers = ["search-matches"]
		var grepLines []string
		for i := 1; i <= 8; i++ {
			grepLines = append(grepLines, fmt.Sprintf("internal/app.go:%d: match token %d", i*10, i))
		}
		cfgSearch := DefaultConfig().RTK
		cfgSearch.EnableRenderers = true
		cfgSearch.ApplyToToolResults = true
		cfgSearch.Renderers = []string{"search-matches"}
		if r := eng.ProcessText(strings.Join(grepLines, "\n"), RtkTextOptions{
			Config:     cfgSearch,
			Command:    "rg -n match",
			ToolResult: true,
		}); !r.Compressed || r.Renderer != "search-matches" {
			t.Errorf("expected cfg.Renderers=['search-matches'] to allow structural search-matches, got compressed=%v renderer=%q", r.Compressed, r.Renderer)
		}

		// 2) cfg.Renderers = ["repeated-logs"]
		var logBurst strings.Builder
		for i := 1; i <= 6; i++ {
			logBurst.WriteString(fmt.Sprintf("api | 2026-06-01T10:00:0%dZ INFO heartbeat ok\n", i))
		}
		cfgLogs := DefaultConfig().RTK
		cfgLogs.EnableRenderers = true
		cfgLogs.ApplyToToolResults = true
		cfgLogs.Renderers = []string{"repeated-logs"}
		if r := eng.ProcessText(logBurst.String(), RtkTextOptions{
			Config:     cfgLogs,
			Command:    "docker compose logs",
			ToolResult: true,
		}); !r.Compressed || r.Renderer != "repeated-logs" {
			t.Errorf("expected cfg.Renderers=['repeated-logs'] to allow structural repeated-logs, got compressed=%v renderer=%q", r.Compressed, r.Renderer)
		}

		// 3) cfg.Renderers = ["file-listing"]
		findOut := "internal/compression/a.go\ninternal/compression/b.go\ninternal/compression/c.go\ninternal/compression/d.go\ninternal/compression/e.go\n"
		cfgList := DefaultConfig().RTK
		cfgList.EnableRenderers = true
		cfgList.ApplyToToolResults = true
		cfgList.Renderers = []string{"file-listing"}
		if r := eng.ProcessText(findOut, RtkTextOptions{
			Config:     cfgList,
			Command:    "find internal/compression",
			ToolResult: true,
		}); !r.Compressed || r.Renderer != "find-paths" {
			t.Errorf("expected cfg.Renderers=['file-listing'] to allow structural file-listing, got compressed=%v renderer=%q", r.Compressed, r.Renderer)
		}
		if r := eng.ProcessText(findOut, RtkTextOptions{
			Config:      cfgList,
			ToolName:    "glob",
			SkipFilters: true,
			ToolResult:  true,
		}); !r.Compressed || r.Renderer != "path-list" {
			t.Errorf("expected cfg.Renderers=['file-listing'] to allow native path-list, got compressed=%v renderer=%q", r.Compressed, r.Renderer)
		}
	})

	t.Run("structural analysis budget fails open above 512 KiB / 8192 lines / 16 KiB line", func(t *testing.T) {
		if withinStructuralBudget(strings.Repeat("x", rtkStructuralMaxBytes+1)) {
			t.Error("expected > 512 KiB input to exceed structural budget")
		}
		if withinStructuralBudget(strings.Repeat("x", rtkStructuralMaxLineBytes+1)) {
			t.Error("expected > 16 KiB single line to exceed structural budget")
		}
		overLines := strings.Repeat("api | 2026-06-01T10:00:01Z INFO ping\n", 8200)
		eng := NewRtkEngine(t.TempDir())
		cfg := DefaultConfig().RTK
		cfg.EnableRenderers = true
		cfg.ApplyToToolResults = true
		res := eng.ProcessText(overLines, RtkTextOptions{
			Config:     cfg,
			Command:    "docker logs api",
			ToolResult: true,
		})
		if res.Renderer != "" {
			t.Errorf("expected over-budget input to fail open to legacy filter, got renderer=%q", res.Renderer)
		}
		foundBudgetRule := false
		for _, rule := range res.RulesApplied {
			if rule == "rtk:structural:over-budget" {
				foundBudgetRule = true
				break
			}
		}
		if !foundBudgetRule {
			t.Errorf("expected rtk:structural:over-budget rule, got %v", res.RulesApplied)
		}
	})
}

func TestRtk_RawOutputRedactsBeforeTruncateAndCommand(t *testing.T) {
	dataDir := t.TempDir()
	store := NewRawOutputStore(dataDir)
	defer store.WaitForPurge()

	// Place secret RIGHT ACROSS the maxBytes=1024 boundary.
	// If truncation happened before redaction, the prefix "sk-supersecret..." would survive unredacted!
	secret := "sk-supersecretkey1234567890abcdef"
	prefix := strings.Repeat("A", 1014) + " " // 1015 bytes + 9 bytes of secret = 1024 boundary splits secret in half!
	rawOutput := prefix + secret + "\nERROR: request failed\n"
	secretCmd := `curl -H "Authorization: Bearer tok_verysecretvalue123456789" https://api.example.com?api_key=my_secret_api_key_999`

	ptr, err := store.Persist(rawOutput, RawOutputPersistOptions{
		Retention: RtkRawRetentionFailures,
		Command:   secretCmd,
		MaxBytes:  1024,
	})
	if err != nil {
		t.Fatalf("Persist failed: %v", err)
	}
	if ptr == nil {
		t.Fatal("expected non-nil RawOutputPointer for failure output")
	}
	if !ptr.Redacted {
		t.Error("expected ptr.Redacted = true")
	}
	if strings.Contains(ptr.Command, "tok_verysecretvalue") || strings.Contains(ptr.Command, "my_secret_api_key_999") {
		t.Errorf("secret leaked into RawOutputPointer.Command: %q", ptr.Command)
	}

	// Read persisted log file via ReadByID and ensure ZERO secret prefix leaked across truncation boundary.
	gotBytes, err := store.ReadByID(ptr.ID)
	if err != nil {
		t.Fatalf("ReadByID(%q) failed: %v", ptr.ID, err)
	}
	gotText := string(gotBytes)
	if strings.Contains(gotText, "sk-super") || strings.Contains(gotText, "supersecret") {
		t.Fatalf("CRITICAL SECURITY BUG: secret prefix leaked across truncation boundary:\n%s", gotText[990:])
	}

	// Verify .meta.json sidecar also has redacted command (no secret anywhere on disk).
	bucketPath := filepath.Join(dataDir, "compression", "rtk", "raw-output", ptr.ID[:2])
	entries, err := os.ReadDir(bucketPath)
	if err != nil {
		t.Fatalf("ReadDir bucket failed: %v", err)
	}
	foundMeta := false
	for _, entry := range entries {
		if strings.Contains(entry.Name(), "tok_verysecret") || strings.Contains(entry.Name(), "my_secret_api_key") {
			t.Errorf("secret leaked into filename: %q", entry.Name())
		}
		if strings.HasSuffix(entry.Name(), ".meta.json") {
			foundMeta = true
			metaBytes, err := os.ReadFile(filepath.Join(bucketPath, entry.Name()))
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(metaBytes), "tok_verysecretvalue") || strings.Contains(string(metaBytes), "my_secret_api_key_999") {
				t.Errorf("secret leaked into .meta.json: %s", string(metaBytes))
			}
		}
	}
	if !foundMeta {
		t.Error("expected .meta.json sidecar to be written")
	}

	// Verify ReadByID strictly rejects path traversal, short IDs, non-hex IDs, and substrings.
	for _, badID := range []string{
		"",
		"../secret",
		"../../etc/passwd",
		ptr.ID[:12],
		strings.ToUpper(ptr.ID),
		"zzzzzzzzzzzzzzzzzzzzzzzz",
		ptr.ID + "/../x",
	} {
		if _, err := store.ReadByID(badID); err == nil {
			t.Errorf("ReadByID(%q) should have failed strict 24-hex validation", badID)
		}
	}

	// Verify ListSamples returns persisted samples with redacted command.
	samples, err := store.ListSamples(10)
	if err != nil {
		t.Fatalf("ListSamples failed: %v", err)
	}
	if len(samples) != 1 {
		t.Fatalf("expected 1 sample, got %d", len(samples))
	}
	if strings.Contains(samples[0].Command, "tok_verysecretvalue") {
		t.Errorf("secret leaked in ListSamples command: %q", samples[0].Command)
	}

	// Verify Purge enforces maxFiles cleanly.
	for i := 0; i < 4; i++ {
		time.Sleep(2 * time.Millisecond)
		if _, err := store.Persist(fmt.Sprintf("ERROR failure number %d\n", i), RawOutputPersistOptions{
			Retention: RtkRawRetentionAlways,
			Command:   fmt.Sprintf("cmd-%d", i),
			MaxBytes:  2048,
		}); err != nil {
			t.Fatal(err)
		}
	}
	store.ResetPurgeThrottle()
	purgeRes, err := store.Purge(2, 14)
	if err != nil {
		t.Fatalf("Purge failed: %v", err)
	}
	if purgeRes.Deleted < 3 {
		t.Errorf("expected Purge(maxFiles=2) to delete >= 3 files, got %+v", purgeRes)
	}
	// Second immediate Purge must be throttled.
	throttled, err := store.Purge(2, 14)
	if err != nil || !throttled.Skipped {
		t.Errorf("expected immediate second Purge to be throttled, got (%+v, %v)", throttled, err)
	}

	// Verify SafeUTF8Slice preserves valid UTF-8 rune boundaries.
	utf8Sample := "abc€def"
	sliced := SafeUTF8Slice(utf8Sample, 4) // '€' is 3 bytes at index 3..5; must cut cleanly at 3!
	if !strings.HasPrefix(sliced, "abc\n\n--- truncated at 4 bytes ---") {
		t.Errorf("SafeUTF8Slice split UTF-8 rune boundary: %q", sliced)
	}

	// Regression: SeverityWordPattern must detect non-word CLI failure symbol "✖".
	if !IsLikelyFailureOutput("✖ 2 problems (2 errors, 0 warnings)") || !IsLikelyFailureOutput("✖ lint check") {
		t.Errorf("expected IsLikelyFailureOutput to match non-word failure symbol '✖'")
	}
	if IsLikelyFailureOutput("all checks passed cleanly") {
		t.Errorf("expected IsLikelyFailureOutput to return false for clean output")
	}
}

func TestRtk_TomlV1ValidateInstallAndLearnDiscover(t *testing.T) {
	validToml := []byte(`schema_version = 1

[filters.my_deploy]
description = "Keep deploy summary and errors"
match_command = '^mydeploy\s+run\b'
strip_ansi = true
strip_lines_matching = ['^uploading chunk \d+']
head_lines = 5
tail_lines = 5
on_empty = "deploy ok"

[[tests.my_deploy]]
name = "drops upload progress"
input = "uploading chunk 1\nuploading chunk 2\nDeploy succeeded!\n"
expected = "Deploy succeeded!"
`)

	res, err := ValidateRtkTomlV1(validToml)
	if err != nil {
		t.Fatalf("ValidateRtkTomlV1 failed on valid TOML: %v", err)
	}
	if !res.Passed || len(res.Filters) != 1 || len(res.Outcomes) != 1 || !res.Outcomes[0].Passed {
		t.Fatalf("unexpected validation result: %+v", res)
	}

	// Reject mutually exclusive strip_lines_matching + keep_lines_matching.
	conflictToml := []byte(`schema_version = 1

[filters.bad]
match_command = '^foo\b'
strip_lines_matching = ['^a']
keep_lines_matching = ['^b']
`)
	if _, err := ValidateRtkTomlV1(conflictToml); err == nil {
		t.Error("expected error when combining strip_lines_matching and keep_lines_matching")
	}

	// Reject lookahead (non-RE2) regexes.
	lookaheadToml := []byte(`schema_version = 1

[filters.bad_re]
match_command = '^foo(?!bar)\b'
`)
	if _, err := ValidateRtkTomlV1(lookaheadToml); err == nil {
		t.Error("expected RE2 compilation error on lookahead regex in TOML")
	}

	// Reject empty replace[].pattern and empty match_output[].pattern.
	emptyReplaceToml := []byte(`schema_version = 1

[filters.empty_replace]
match_command = '^foo\b'

[[filters.empty_replace.replace]]
pattern = ""
replacement = "X"
`)
	if _, err := ValidateRtkTomlV1(emptyReplaceToml); err == nil {
		t.Error("expected validation error on empty replace[].pattern")
	}
	emptyMatchOutputToml := []byte(`schema_version = 1

[filters.empty_match_output]
match_command = '^foo\b'

[[filters.empty_match_output.match_output]]
pattern = "   "
message = "short-circuit"
`)
	if _, err := ValidateRtkTomlV1(emptyMatchOutputToml); err == nil {
		t.Error("expected validation error on empty match_output[].pattern")
	}

	// Reject wrong schema_version and >1 MiB payload.
	if _, err := ValidateRtkTomlV1([]byte("schema_version = 2\n[filters.a]\nmatch_command='^a'\n")); err == nil {
		t.Error("expected error for schema_version != 1")
	}
	if _, err := ValidateRtkTomlV1(make([]byte, MaxRtkTomlBytes+1)); err == nil {
		t.Error("expected error for TOML > 1 MiB")
	}

	// Failing inline test must prevent install.
	failingToml := []byte(`schema_version = 1

[filters.bad_test]
match_command = '^foo\b'
strip_lines_matching = ['^noise$']

[[tests.bad_test]]
name = "wrong expected"
input = "keep\nnoise\n"
expected = "something else"
`)
	failVal, err := ValidateRtkTomlV1(failingToml)
	if err != nil {
		t.Fatalf("expected structured failure result, got error: %v", err)
	}
	if failVal.Passed {
		t.Fatal("expected Passed=false for failing inline test")
	}
	dataDir := t.TempDir()
	if _, err := InstallGlobalRtkTomlV1(dataDir, failingToml, false); err == nil {
		t.Error("InstallGlobalRtkTomlV1 must refuse TOML with failing inline tests")
	}

	// Fresh install, overwrite guard, and backup creation.
	inst1, err := InstallGlobalRtkTomlV1(dataDir, validToml, false)
	if err != nil {
		t.Fatalf("first InstallGlobalRtkTomlV1 failed: %v", err)
	}
	if inst1.BackupCreated {
		t.Error("first install should not create backup")
	}
	if _, err := InstallGlobalRtkTomlV1(dataDir, validToml, false); err == nil {
		t.Error("second install without overwrite=true must fail")
	}
	updatedToml := []byte(strings.ReplaceAll(string(validToml), "deploy ok", "deploy complete"))
	inst2, err := InstallGlobalRtkTomlV1(dataDir, updatedToml, true)
	if err != nil {
		t.Fatalf("overwrite InstallGlobalRtkTomlV1 failed: %v", err)
	}
	if !inst2.BackupCreated {
		t.Error("expected BackupCreated=true on overwrite")
	}
	if _, err := os.Stat(inst2.InstalledPath + ".bak"); err != nil {
		t.Errorf("expected backup file at %s.bak: %v", inst2.InstalledPath, err)
	}

	// Engine reload must pick up installed global TOML filter and preserve embedded diagnostics.
	eng := NewRtkEngine(dataDir)
	eng.embeddedDiagnostics = []string{"simulated embedded warning"}
	eng.ReloadCustomFilters()
	catalog, diags := eng.FilterCatalog()
	foundCustom := false
	for _, entry := range catalog {
		if entry.ID == "my_deploy" && entry.Source == "global" && entry.SourceFormat == "rtk-toml-v1" {
			foundCustom = true
			break
		}
	}
	if !foundCustom {
		t.Errorf("expected FilterCatalog to include installed 'my_deploy' global TOML filter")
	}
	foundEmbeddedDiag := false
	for _, d := range diags {
		if d == "simulated embedded warning" {
			foundEmbeddedDiag = true
			break
		}
	}
	if !foundEmbeddedDiag {
		t.Errorf("ReloadCustomFilters wiped embeddedDiagnostics; got diags=%v", diags)
	}

	// DiscoverRepeatedNoise & SuggestFilterDraft.
	samples := []RtkRawSample{
		{
			Command: "npm install",
			Output: strings.Join([]string{
				"npm http fetch GET 200 https://registry.npmjs.org/left-pad@1.2.3 12ms",
				"reify:left-pad@1.2.3 timing 40ms",
				"ERROR: E404 package not found",
				"added 10 packages in 3s",
			}, "\n"),
		},
		{
			Command: "npm install",
			Output: strings.Join([]string{
				"npm http fetch GET 200 https://registry.npmjs.org/lodash@4.17.21 18ms",
				"reify:lodash@4.17.21 timing 55ms",
				"ERROR: E404 package not found",
				"added 22 packages in 5s",
			}, "\n"),
		},
		{
			Command: "npm install",
			Output: strings.Join([]string{
				"npm http fetch GET 200 https://registry.npmjs.org/zod@3.23.0 9ms",
				"reify:zod@3.23.0 timing 20ms",
				"added 5 packages in 1s",
			}, "\n"),
		},
	}

	candidates := DiscoverRepeatedNoise(samples)
	if len(candidates) == 0 {
		t.Fatal("expected DiscoverRepeatedNoise to find recurring boilerplate patterns")
	}
	if len(candidates) > 20 {
		t.Errorf("expected DiscoverRepeatedNoise capped at 20, got %d", len(candidates))
	}
	for _, c := range candidates {
		if c.Hits < 2 {
			t.Errorf("expected Hits >= 2, got %+v", c)
		}
		if !strings.HasPrefix(c.Pattern, "^") {
			t.Errorf("expected anchored regex pattern, got %q", c.Pattern)
		}
		if _, err := regexp.Compile(c.Pattern); err != nil {
			t.Errorf("candidate pattern %q failed RE2 compile: %v", c.Pattern, err)
		}
	}

	draft := SuggestFilterDraft("npm install", samples)
	if draft.ID != "suggested-npm-install" {
		t.Errorf("unexpected draft ID %q", draft.ID)
	}
	if len(draft.DropPatterns) == 0 {
		t.Error("expected SuggestFilterDraft to propose at least one drop pattern")
	}
	if len(draft.KeepPatterns) == 0 {
		t.Error("expected SuggestFilterDraft to propose preserve/keep patterns for error and summary lines")
	}
	// Conflict guard: no drop pattern may match the error or summary line.
	for _, dp := range draft.DropPatterns {
		re, err := regexp.Compile("(?i)" + dp)
		if err != nil {
			t.Errorf("draft dropPattern %q failed RE2 compile: %v", dp, err)
			continue
		}
		if re.MatchString("ERROR: E404 package not found") || re.MatchString("added 10 packages in 3s") {
			t.Errorf("conflict guard violated: drop pattern %q matched preserved error/summary line", dp)
		}
	}
}

func assertNoForbiddenText(t *testing.T, contextLabel, s string) {
	t.Helper()
	if strings.Contains(strings.ToLower(s), "repeti") {
		t.Errorf("%s contains Portuguese text: %q", contextLabel, s)
	}
	for _, r := range s {
		if unicode.Is(unicode.Han, r) || unicode.Is(unicode.Hiragana, r) || unicode.Is(unicode.Katakana, r) || unicode.Is(unicode.Hangul, r) {
			t.Errorf("%s contains CJK rune %U in %q", contextLabel, r, s)
		}
		// Reject Unicode emoji blocks (Misc Symbols & Pictographs, Emoticons, Transport, Supplemental).
		if (r >= 0x1F300 && r <= 0x1FAFF) || (r >= 0x2600 && r <= 0x26FF) {
			t.Errorf("%s contains emoji rune %U in %q", contextLabel, r, s)
		}
	}
}

func TestRtk_ReplaceBombAndSchemaCaps(t *testing.T) {
	// 1. 35-rule ${1}${1} exponential expansion TOML bomb MUST be rejected by ValidateRtkTomlV1 schema cap.
	var bomb35 strings.Builder
	bomb35.WriteString("schema_version = 1\n\n[filters.bomb]\nmatch_command = '^bomb'\n")
	for i := 0; i < 35; i++ {
		bomb35.WriteString("[[filters.bomb.replace]]\npattern = '(.+)'\nreplacement = '${1}${1}'\n")
	}
	bomb35.WriteString("[[tests.bomb]]\nname = 'boom'\ninput = 'AAAA'\nexpected = 'AAAA'\n")

	start := time.Now()
	if _, err := ValidateRtkTomlV1([]byte(bomb35.String())); err == nil {
		t.Fatal("expected ValidateRtkTomlV1 to reject 35-rule replace bomb")
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("ValidateRtkTomlV1 took too long on 35-rule bomb: %v", elapsed)
	}

	// 2. 30-rule ${1}${1} bomb (within 32-rule schema cap) MUST fail open in ApplyLineFilter
	//    without OOM in milliseconds and return original unmodified text.
	var bomb30 strings.Builder
	bomb30.WriteString("schema_version = 1\n\n[filters.bomb30]\nmatch_command = '^bomb'\n")
	for i := 0; i < 30; i++ {
		bomb30.WriteString("[[filters.bomb30.replace]]\npattern = '(.+)'\nreplacement = '${1}${1}'\n")
	}
	bomb30.WriteString("[[tests.bomb30]]\nname = 'failopen'\ninput = '")
	bombInput := strings.Repeat("X", 256)
	bomb30.WriteString(bombInput)
	bomb30.WriteString("'\nexpected = '")
	bomb30.WriteString(bombInput)
	bomb30.WriteString("'\n")

	start = time.Now()
	res, err := ValidateRtkTomlV1([]byte(bomb30.String()))
	if err != nil {
		t.Fatalf("ValidateRtkTomlV1(30 rules) failed unexpectedly: %v", err)
	}
	if elapsed := time.Since(start); elapsed > 500*time.Millisecond {
		t.Fatalf("30-rule bomb took too long: %v", elapsed)
	}
	if !res.Passed {
		t.Fatalf("expected 30-rule expansion bomb to fail open to original input, got outcomes=%+v", res.Outcomes)
	}
	out := ApplyLineFilter(bombInput, res.Filters[0], RtkConfig{})
	if out != bombInput {
		t.Fatalf("ApplyLineFilter did not fail open on exponential replace bomb: len=%d want=%d", len(out), len(bombInput))
	}

	// 3. Reject >512 byte replacement, >128 filters, >32 inline tests, and >1 MiB custom filters.json.
	bigReplToml := fmt.Sprintf("schema_version = 1\n\n[filters.bigrepl]\nmatch_command = '^x'\n[[filters.bigrepl.replace]]\npattern = 'a'\nreplacement = '%s'\n", strings.Repeat("z", 513))
	if _, err := ValidateRtkTomlV1([]byte(bigReplToml)); err == nil {
		t.Fatal("expected ValidateRtkTomlV1 to reject replacement > 512 bytes")
	}

	var manyFilters strings.Builder
	manyFilters.WriteString("schema_version = 1\n")
	for i := 0; i < 129; i++ {
		fmt.Fprintf(&manyFilters, "[filters.f_%d]\nmatch_command = '^f%d'\n", i, i)
	}
	if _, err := ValidateRtkTomlV1([]byte(manyFilters.String())); err == nil {
		t.Fatal("expected ValidateRtkTomlV1 to reject >128 filters")
	}

	var manyTests strings.Builder
	manyTests.WriteString("schema_version = 1\n[filters.manyt]\nmatch_command = '^t'\n")
	for i := 0; i < 33; i++ {
		fmt.Fprintf(&manyTests, "[[tests.manyt]]\nname = 't%d'\ninput = 'a'\nexpected = 'a'\n", i)
	}
	if _, err := ValidateRtkTomlV1([]byte(manyTests.String())); err == nil {
		t.Fatal("expected ValidateRtkTomlV1 to reject >32 inline tests")
	}

	// Oversized filters.json in dataDir must be skipped with diagnostic rather than OOMing.
	dir := t.TempDir()
	rtkDir := filepath.Join(dir, "compression", "rtk")
	if err := os.MkdirAll(rtkDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rtkDir, "filters.json"), make([]byte, MaxRtkTomlBytes+64), 0o600); err != nil {
		t.Fatal(err)
	}
	custom, diags := loadCustomRtkFilters(dir)
	if len(custom) != 0 || len(diags) == 0 || !strings.Contains(strings.Join(diags, ";"), "exceeds") {
		t.Fatalf("expected oversized filters.json to be skipped with size diagnostic, got custom=%d diags=%v", len(custom), diags)
	}
}

func TestRawOutput_EnhancedRedactionAndSymlinkRefusal(t *testing.T) {
	// 1. M-5 enhanced secret redaction: URL credentials (with @ in password), Google AIza key,
	//    JWT, Cookie/Set-Cookie, curl -u/--user, and RiskGate sentinel.
	jwtSample := "eyJhbGciOiJIUzI1NiIsInR5cCI6IkpXVCJ9.eyJzdWIiOiIxMjM0NTY3ODkwIn0.dozjgNryP4J3jVmNHl0w5N_XgL0n3I9PlFUP0THsR8U"
	googleKey := "AIzaSyAbCdEfGhIjKlMnOpQrStUvWxYz0123456"
	raw := strings.Join([]string{
		"proxy=http://alice:p@ss999@proxy.example.com:8080/path",
		"google=" + googleKey,
		"jwt=" + jwtSample,
		"Cookie: session=supercookievalue; csrf=abc",
		"Set-Cookie: auth_sid=secret_cookie_123; HttpOnly",
		"curl -u admin:topsecretpass https://api.example.com",
		"curl --user bob:othersecret456 https://api.example.com",
		"risk=" + riskSentinelPrefix + "deadbeef_0\x00",
	}, "\n")

	redacted, didRedact := redactSecretsWithFlag(raw)
	if !didRedact {
		t.Fatal("expected redactSecretsWithFlag to report redacted=true")
	}
	for _, secret := range []string{
		"p@ss999",
		"ss999",
		googleKey,
		jwtSample,
		"supercookievalue",
		"secret_cookie_123",
		"topsecretpass",
		"othersecret456",
		riskSentinelPrefix,
	} {
		if strings.Contains(redacted, secret) {
			t.Fatalf("secret %q leaked after RedactSecrets:\n%s", secret, redacted)
		}
	}
	if !strings.Contains(redacted, "[REDACTED_SECRET]") {
		t.Fatalf("expected RiskGate sentinel to become [REDACTED_SECRET], got:\n%s", redacted)
	}

	// 2. M-4 symlink refusal in RawOutputStore and InstallGlobalRtkTomlV1.
	dir := t.TempDir()
	outsideFile := filepath.Join(t.TempDir(), "outside-secret.txt")
	if err := os.WriteFile(outsideFile, []byte("OUTSIDE_SECRET_DATA"), 0o600); err != nil {
		t.Fatal(err)
	}

	store := NewRawOutputStore(dir)
	fakeID := "0123456789abcdef01234567"
	bucketDir := filepath.Join(store.RootDir(), fakeID[:2])
	if err := os.MkdirAll(bucketDir, 0o700); err != nil {
		t.Fatal(err)
	}
	symlinkLog := filepath.Join(bucketDir, "1700000000000-cmd-"+fakeID+".log")
	if err := os.Symlink(outsideFile, symlinkLog); err != nil {
		t.Logf("skipping symlink test assertions (os.Symlink unavailable on host: %v)", err)
		return
	}

	if data, err := store.ReadByID(fakeID); err == nil {
		t.Fatalf("ReadByID followed symlink outside root and returned %q", string(data))
	}
	if samples, err := store.ListSamples(10); err != nil || len(samples) != 0 {
		t.Fatalf("ListSamples must skip symlink entries, got samples=%+v err=%v", samples, err)
	}

	// InstallGlobalRtkTomlV1 must refuse overwriting a symlink target or symlink .bak.
	validToml := []byte("schema_version = 1\n[filters.sym]\nmatch_command = '^sym'\n[[tests.sym]]\nname = 'ok'\ninput = 'ok'\nexpected = 'ok'\n")
	rtkDir := filepath.Join(dir, "compression", "rtk")
	if err := os.MkdirAll(rtkDir, 0o700); err != nil {
		t.Fatal(err)
	}
	targetToml := filepath.Join(rtkDir, "filters.toml")
	if err := os.Symlink(outsideFile, targetToml); err != nil {
		t.Fatalf("symlink filters.toml: %v", err)
	}
	if _, err := InstallGlobalRtkTomlV1(dir, validToml, true); err == nil {
		t.Fatal("InstallGlobalRtkTomlV1 must refuse overwriting symlink filters.toml")
	}
	_ = os.Remove(targetToml)
	if _, err := InstallGlobalRtkTomlV1(dir, validToml, false); err != nil {
		t.Fatalf("initial InstallGlobalRtkTomlV1 failed: %v", err)
	}
	if err := os.Symlink(outsideFile, targetToml+".bak"); err != nil {
		t.Fatalf("symlink filters.toml.bak: %v", err)
	}
	if _, err := InstallGlobalRtkTomlV1(dir, validToml, true); err == nil {
		t.Fatal("InstallGlobalRtkTomlV1 must refuse writing over symlink filters.toml.bak")
	}
}
