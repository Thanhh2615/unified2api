package compression

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"

	"unified2api/internal/hub/tokencount"
)

const (
	aggressiveDefaultVerbatimTurns    = 2
	aggressiveDefaultLightTurns       = 4
	aggressiveDefaultModerateTurns    = 7
	aggressiveDefaultFullSummaryTurns = 10
	aggressiveDefaultMaxTokensPerMsg  = 2048
	aggressiveMinJSONBytes            = 2048
	aggressiveFileHeadLines           = 20
	aggressiveFileTailLines           = 5
	aggressiveGrepMaxLines            = 30
	aggressiveShellTailLines          = 50
	aggressiveErrorHeadFrames         = 10
	aggressiveErrorTailFrames         = 3
)

var (
	reAggressiveANSI          = regexp.MustCompile(`\x1b\[[0-9;]*[a-zA-Z]`)
	reAggressiveIntentTrigger = regexp.MustCompile(`(?i)^(?:request|fix|implement|add|remove|update|refactor|create|delete|change|build)\s*:`)
	reAggressiveErrorTS       = regexp.MustCompile(`(?i)error ts`)
)

var aggressiveKnownFileExts = map[string]struct{}{
	"ts": {}, "tsx": {}, "js": {}, "jsx": {}, "py": {}, "md": {},
	"json": {}, "sql": {}, "css": {}, "html": {}, "yaml": {}, "yml": {},
	"sh": {}, "rb": {}, "go": {}, "rs": {}, "java": {}, "c": {},
	"cpp": {}, "h": {}, "hpp": {}, "toml": {}, "conf": {},
}

// AggressiveEngine implements opt-in heavy session compression combining shape-aware
// historical tool-result compaction, progressive turn aging (fixing OmniRoute's disabled-Caveman
// moderate aging and Anthropic thinking-block ordering bugs), and deterministic summarization.
type AggressiveEngine struct{}

// NewAggressiveEngine creates an Aggressive compression engine instance.
func NewAggressiveEngine() *AggressiveEngine {
	return &AggressiveEngine{}
}

// ID returns the canonical engine identifier for Aggressive.
func (e *AggressiveEngine) ID() EngineID {
	return EngineAggressive
}

// Meta returns static registry metadata for Aggressive.
func (e *AggressiveEngine) Meta() EngineMeta {
	return EngineMeta{
		ID:            EngineAggressive,
		Label:         "Aggressive",
		StackPriority: 30,
		Lossy:         true,
		CacheImpact:   CacheImpactHigh,
		Description:   "Heavy compression for long sessions with shape-aware tool-result compaction, progressive aging, and rule-based summarization.",
	}
}

// Apply runs shape-aware tool-result compression, progressive aging by distance from end,
// and optional fallback summarization while preserving system prompts, cached blocks,
// frozen LiveZone prefixes, latest user prompt, valid JSON, and Anthropic thinking order.
func (e *AggressiveEngine) Apply(ctx context.Context, p *AdaptedPayload, opts ApplyOptions) (StepStats, error) {
	if ctx != nil && ctx.Err() != nil {
		return StepStats{}, ctx.Err()
	}
	if p == nil {
		return StepStats{}, nil
	}

	origTokens := p.EstimateTokens()
	stats := StepStats{
		OriginalTokens:   origTokens,
		CompressedTokens: origTokens,
	}

	cfg := resolveEffectiveAggressiveConfig(opts.Config.Aggressive)
	var (
		techniques []string
		rules      []string
	)

	// Step 1: Shape-aware tool-result compressor for historical tool results (< currentTurnStart).
	toolRules := aggressiveCompressToolResults(ctx, p, opts)
	if len(toolRules) > 0 {
		techniques = append(techniques, "aggressive-tool-result")
		rules = append(rules, toolRules...)
	}

	if ctx != nil && ctx.Err() != nil {
		return stats, ctx.Err()
	}

	// Step 2: Progressive aging by distance from end.
	agingRules := aggressiveApplyProgressiveAging(ctx, p, opts, cfg)
	if len(agingRules) > 0 {
		techniques = append(techniques, "aggressive-aging")
		rules = append(rules, agingRules...)
	}

	if ctx != nil && ctx.Err() != nil {
		return stats, ctx.Err()
	}

	// Step 3: Optional fallback rule-based summarizer for remaining oversized messages.
	if cfg.SummarizerEnabled {
		if aggressiveFallbackSummarize(ctx, p, opts, cfg) {
			techniques = append(techniques, "aggressive-summarizer")
			rules = append(rules, "summarizer")
		}
	}

	stats.CompressedTokens = p.EstimateTokens()
	stats.TechniquesUsed = uniqueStrings(techniques)
	stats.RulesApplied = uniqueStrings(rules)
	return stats, nil
}

func resolveEffectiveAggressiveConfig(c AggressiveConfig) AggressiveConfig {
	out := c
	if out.VerbatimTurns <= 0 {
		out.VerbatimTurns = aggressiveDefaultVerbatimTurns
	}
	if out.LightTurns <= 0 {
		out.LightTurns = aggressiveDefaultLightTurns
	}
	if out.ModerateTurns <= 0 {
		out.ModerateTurns = aggressiveDefaultModerateTurns
	}
	if out.FullSummaryTurns <= 0 {
		out.FullSummaryTurns = aggressiveDefaultFullSummaryTurns
	}
	if out.MaxTokensPerMessage <= 0 {
		out.MaxTokensPerMessage = aggressiveDefaultMaxTokensPerMsg
	}
	return out
}

// --- Step 1: Shape-aware tool-result compressor ---

func aggressiveCompressToolResults(ctx context.Context, p *AdaptedPayload, opts ApplyOptions) []string {
	currentTurnStart := computeCurrentTurnStart(p)
	var applied []string

	for i := range p.Messages {
		if ctx != nil && ctx.Err() != nil {
			return applied
		}
		msg := &p.Messages[i]
		if msg.Dropped || msg.HasCacheControl || msg.Index < opts.LiveStartIndex || msg.Index >= currentTurnStart {
			continue
		}
		for _, slot := range msg.Slots {
			if slot == nil || slot.HasCacheControl || slot.IsToolError {
				continue
			}
			if !slot.IsToolResult && msg.Role != "tool" {
				continue
			}
			if opts.PreserveSystemPrompt && slot.IsSystem {
				continue
			}
			text := slot.Text
			if strings.TrimSpace(text) == "" || hasCompressedMarker(text) || containsOpaqueSentinel(text) {
				continue
			}
			isShell := slot.ToolMeta != nil && slot.ToolMeta.IsShell
			compressed, strategy := compressToolResultByShape(text, isShell)
			if strategy == "" || compressed == text {
				continue
			}
			if tokencount.Estimate(compressed) >= tokencount.Estimate(text) {
				continue
			}
			slot.Text = compressed
			applied = append(applied, "tool:"+strategy)
		}
	}

	return applied
}

func compressToolResultByShape(content string, isShell bool) (string, string) {
	if out, ok := compressAggressiveJSON(content); ok {
		return out, "json"
	}
	if out, ok := compressAggressiveGrepSearch(content); ok {
		return out, "grepSearch"
	}
	if out, ok := compressAggressiveShellOutput(content, isShell); ok {
		return out, "shellOutput"
	}
	if out, ok := compressAggressiveFileContent(content); ok {
		return out, "fileContent"
	}
	if out, ok := compressAggressiveErrorMessage(content); ok {
		return out, "errorMessage"
	}
	return content, ""
}

func compressAggressiveFileContent(content string) (string, bool) {
	if looksLikeLeadingErrorTraceback(content) {
		return "", false
	}
	lines := strings.Split(content, "\n")
	if len(lines) <= aggressiveFileHeadLines+aggressiveFileTailLines {
		return "", false
	}
	hasCode := false
	for _, line := range lines {
		if isCodeLikeLine(line) {
			hasCode = true
			break
		}
	}
	if !hasCode {
		return "", false
	}
	elided := len(lines) - aggressiveFileHeadLines - aggressiveFileTailLines
	head := strings.Join(lines[:aggressiveFileHeadLines], "\n")
	tail := strings.Join(lines[len(lines)-aggressiveFileTailLines:], "\n")
	out := fmt.Sprintf("%s\n... [%d lines elided] ...\n%s", head, elided, tail)
	return out, tokencount.Estimate(out) < tokencount.Estimate(content)
}

func compressAggressiveGrepSearch(content string) (string, bool) {
	lines := strings.Split(content, "\n")
	var grepLines []string
	seenFiles := make(map[string]struct{})
	var uniqueFiles []string
	nonEmpty := 0

	for _, line := range lines {
		if strings.TrimSpace(line) != "" {
			nonEmpty++
		}
		filePath := parseAggressiveGrepPath(line)
		if filePath == "" {
			continue
		}
		grepLines = append(grepLines, line)
		if _, dup := seenFiles[filePath]; !dup {
			seenFiles[filePath] = struct{}{}
			uniqueFiles = append(uniqueFiles, filePath)
		}
	}
	if len(grepLines) < 2 || len(grepLines)*2 < nonEmpty {
		return "", false
	}

	top := grepLines
	remaining := 0
	if len(grepLines) > aggressiveGrepMaxLines {
		top = grepLines[:aggressiveGrepMaxLines]
		remaining = len(grepLines) - aggressiveGrepMaxLines
	}

	var b strings.Builder
	b.WriteString(strings.Join(top, "\n"))
	if remaining > 0 {
		fmt.Fprintf(&b, "\n... [%d more matches]", remaining)
	}
	fmt.Fprintf(&b, "\nFiles: %s", strings.Join(uniqueFiles, ", "))
	out := b.String()
	return out, tokencount.Estimate(out) < tokencount.Estimate(content)
}

func parseAggressiveGrepPath(line string) string {
	searchFrom := 0
	// Allow Windows drive prefix such as C:\path\file.go:42:text
	if len(line) > 2 && isASCIIAlpha(line[0]) && line[1] == ':' && (line[2] == '\\' || line[2] == '/') {
		searchFrom = 2
	}
	relFirst := strings.IndexByte(line[searchFrom:], ':')
	if relFirst <= 0 && searchFrom == 0 {
		return ""
	}
	if relFirst < 0 {
		return ""
	}
	firstColon := searchFrom + relFirst
	if firstColon <= 0 {
		return ""
	}
	relSecond := strings.IndexByte(line[firstColon+1:], ':')
	if relSecond <= 0 {
		return ""
	}
	lineNum := line[firstColon+1 : firstColon+1+relSecond]
	for i := 0; i < len(lineNum); i++ {
		if lineNum[i] < '0' || lineNum[i] > '9' {
			return ""
		}
	}
	filePath := line[:firstColon]
	if filePath == "" || strings.ContainsAny(filePath, " \t\r") {
		return ""
	}
	return filePath
}

func compressAggressiveShellOutput(content string, isShell bool) (string, bool) {
	hasANSI := reAggressiveANSI.MatchString(content)
	hasPrompt := strings.Contains(content, "$ ")
	if !hasANSI && !hasPrompt && !isShell {
		return "", false
	}

	cleaned := content
	if hasANSI {
		cleaned = reAggressiveANSI.ReplaceAllString(content, "")
	}
	// Do not intercept outputs beginning with an error/traceback header; let errorMessage
	// preserve the error headline + head 10 / tail 3 stack frames instead of tail-slicing.
	if looksLikeLeadingErrorTraceback(cleaned) {
		return "", false
	}

	lines := strings.Split(cleaned, "\n")
	// Deduplicate consecutive identical lines BEFORE taking the last 50 lines so early
	// diagnostics survive long runs of repeated progress lines.
	deduped := make([]string, 0, len(lines))
	for _, line := range lines {
		if len(deduped) == 0 || line != deduped[len(deduped)-1] {
			deduped = append(deduped, line)
		}
	}
	if len(deduped) > aggressiveShellTailLines {
		deduped = deduped[len(deduped)-aggressiveShellTailLines:]
	}
	out := strings.Join(deduped, "\n")
	return out, tokencount.Estimate(out) < tokencount.Estimate(content)
}

func looksLikeLeadingErrorTraceback(content string) bool {
	lines := strings.Split(content, "\n")
	if len(lines) <= 1+aggressiveErrorHeadFrames+aggressiveErrorTailFrames {
		return false
	}
	checked := 0
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if hasAggressiveErrorMarker(t) {
			return true
		}
		checked++
		if checked >= 3 {
			break
		}
	}
	return false
}

func compressAggressiveJSON(content string) (string, bool) {
	trimmed := strings.TrimSpace(content)
	if len(trimmed) <= aggressiveMinJSONBytes {
		return "", false
	}
	if trimmed[0] != '{' && trimmed[0] != '[' {
		return "", false
	}

	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var parsed any
	if err := dec.Decode(&parsed); err != nil {
		return "", false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return "", false
	}

	switch val := parsed.(type) {
	case []any:
		if len(val) <= 7 {
			return "", false
		}
		summary := map[string]any{
			"type":   "array",
			"total":  len(val),
			"first5": val[:5],
			"last2":  val[len(val)-2:],
		}
		encoded, err := marshalJSONDeterministic(summary)
		if err != nil {
			return "", false
		}
		out := string(encoded)
		return out, tokencount.Estimate(out) < tokencount.Estimate(content)

	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)

		limit := min(20, len(keys))
		summary := make(map[string]any, limit+1)
		for _, k := range keys[:limit] {
			switch nested := val[k].(type) {
			case map[string]any:
				summary[k] = fmt.Sprintf("{...%d keys}", len(nested))
			case []any:
				summary[k] = fmt.Sprintf("[...%d items]", len(nested))
			default:
				summary[k] = nested
			}
		}
		if len(keys) > limit {
			summary[fmt.Sprintf("_remaining_%d_keys", len(keys)-limit)] = true
		}
		encoded, err := marshalJSONDeterministic(summary)
		if err != nil {
			return "", false
		}
		out := string(encoded)
		return out, tokencount.Estimate(out) < tokencount.Estimate(content)
	}

	return "", false
}

func compressAggressiveErrorMessage(content string) (string, bool) {
	if !hasAggressiveErrorMarker(content) {
		return "", false
	}
	lines := strings.Split(content, "\n")
	if len(lines) <= 1+aggressiveErrorHeadFrames+aggressiveErrorTailFrames {
		return "", false
	}
	errorLine := lines[0]
	stackLines := lines[1:]
	elided := len(stackLines) - aggressiveErrorHeadFrames - aggressiveErrorTailFrames

	outLines := make([]string, 0, 2+aggressiveErrorHeadFrames+aggressiveErrorTailFrames)
	outLines = append(outLines, errorLine)
	outLines = append(outLines, stackLines[:aggressiveErrorHeadFrames]...)
	outLines = append(outLines, fmt.Sprintf("... [%d frames elided] ...", elided))
	outLines = append(outLines, stackLines[len(stackLines)-aggressiveErrorTailFrames:]...)

	out := strings.Join(outLines, "\n")
	return out, tokencount.Estimate(out) < tokencount.Estimate(content)
}

func hasAggressiveErrorMarker(content string) bool {
	lower := strings.ToLower(content)
	for _, marker := range []string{
		"error:", "error ", "[error]",
		"exception:", "exception ", "[exception]",
		"traceback", "panic:",
	} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// --- Step 2: Progressive aging by distance from end ---

func aggressiveApplyProgressiveAging(
	ctx context.Context,
	p *AdaptedPayload,
	opts ApplyOptions,
	cfg AggressiveConfig,
) []string {
	totalMessages := len(p.Messages)
	if totalMessages == 0 {
		return nil
	}

	lastUserIdx := findLastProtectedUserMessageIdx(p.Messages)
	moderateCavemanCfg := CavemanConfig{
		Enabled:              true,
		Intensity:            CavemanIntensityFull,
		CompressRoles:        []string{"user", "assistant"},
		MinMessageLength:     0,
		AutoDetectLanguage:   true,
		Language:             "en",
		EnabledLanguagePacks: []string{"en", "vi"},
		PreservePatterns:     opts.Config.Caveman.PreservePatterns,
		SkipRules:            opts.Config.Caveman.SkipRules,
	}

	var applied []string

	for i := range p.Messages {
		if ctx != nil && ctx.Err() != nil {
			return applied
		}
		msg := &p.Messages[i]
		if msg.Dropped || msg.HasCacheControl || msg.Index < opts.LiveStartIndex || i == lastUserIdx {
			continue
		}
		if opts.PreserveSystemPrompt && (msg.Role == "system" || msg.OrigRole == "developer") {
			continue
		}
		if msg.Role == "tool" || (msg.HasToolResult && !hasNonToolResultSlot(*msg)) {
			continue
		}

		editable := collectEditableMessageSlots(msg)
		if len(editable) == 0 {
			// Protects thinking+tool_use messages with no text blocks (fixes OmniRoute bug #2).
			continue
		}
		origText := joinSlotTexts(editable)
		if strings.TrimSpace(origText) == "" || hasCompressedMarker(origText) || containsOpaqueSentinel(origText) {
			continue
		}
		// Leave pure valid JSON untagged and untouched so structured payloads remain valid JSON.
		if isValidJSONPayload(origText) {
			continue
		}

		distanceFromEnd := totalMessages - 1 - i
		if distanceFromEnd <= cfg.VerbatimTurns {
			continue
		}

		origTok := tokencount.Estimate(origText)

		if distanceFromEnd <= cfg.LightTurns {
			candidate := normalizeLiteWhitespace(origText)
			if candidate != origText && tokencount.Estimate(candidate) < origTok {
				if p.ReplaceMessageTextSafely(i, candidate) {
					applied = append(applied, "aging:light")
				}
			}
			continue
		}

		if distanceFromEnd <= cfg.ModerateTurns {
			if msg.Role != "user" && msg.Role != "assistant" {
				continue
			}
			// Fix OmniRoute bug #1: explicitly pass Enabled=true, Intensity=full, CompressRoles=[user, assistant],
			// and write back ONLY when strictly shorter in tokens.
			res := CompressText(origText, msg.Role, moderateCavemanCfg)
			if !res.FallbackApplied && res.Text != origText && tokencount.Estimate(res.Text) < origTok {
				if p.ReplaceMessageTextSafely(i, res.Text) {
					applied = append(applied, "aging:moderate")
				}
			}
			continue
		}

		// FullSummary tier (distanceFromEnd > ModerateTurns).
		if msg.Role != "user" && msg.Role != "assistant" {
			continue
		}
		summary := summarizeAggressiveMessage(msg.Role, origText, cfg.MaxTokensPerMessage*4)
		if summary != "" && summary != origText && tokencount.Estimate(summary) < origTok {
			if p.ReplaceMessageTextSafely(i, summary) {
				applied = append(applied, "aging:fullSummary")
			}
		}
	}

	return applied
}

// --- Step 3: Optional fallback summarizer ---

func aggressiveFallbackSummarize(
	ctx context.Context,
	p *AdaptedPayload,
	opts ApplyOptions,
	cfg AggressiveConfig,
) bool {
	lastUserIdx := findLastProtectedUserMessageIdx(p.Messages)
	currentTurnStart := computeCurrentTurnStart(p)
	applied := false

	for i := range p.Messages {
		if ctx != nil && ctx.Err() != nil {
			return applied
		}
		msg := &p.Messages[i]
		if msg.Dropped || msg.HasCacheControl || msg.Index < opts.LiveStartIndex || msg.Index >= currentTurnStart || i == lastUserIdx {
			continue
		}
		if opts.PreserveSystemPrompt && (msg.Role == "system" || msg.OrigRole == "developer") {
			continue
		}
		editable := collectEditableMessageSlots(msg)
		if len(editable) == 0 {
			continue
		}
		origText := joinSlotTexts(editable)
		if strings.TrimSpace(origText) == "" || hasCompressedMarker(origText) || containsOpaqueSentinel(origText) {
			continue
		}
		if isValidJSONPayload(origText) {
			continue
		}
		origTok := tokencount.Estimate(origText)
		if origTok <= cfg.MaxTokensPerMessage {
			continue
		}
		summary := summarizeAggressiveMessage(msg.Role, origText, cfg.MaxTokensPerMessage*4)
		if summary != "" && tokencount.Estimate(summary) < origTok {
			if p.ReplaceMessageTextSafely(i, summary) {
				applied = true
			}
		}
	}

	return applied
}

// --- Deterministic rule-based summarizer ---

func summarizeAggressiveMessage(role, text string, maxRunes int) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" || isValidJSONPayload(trimmed) {
		return ""
	}
	if maxRunes <= 0 {
		maxRunes = 2000
	}

	files := extractAggressiveFilePaths(trimmed)
	errorsFound := extractAggressiveErrorSnippets(trimmed)

	parts := []string{"[COMPRESSED:summary]"}

	switch role {
	case "user":
		intent := extractAggressiveUserIntent(trimmed)
		if intent != "" {
			parts = append(parts, "Intent: "+intent)
		}
		if missingFiles := filterMissingSubstrings(files, intent); len(missingFiles) > 0 {
			parts = append(parts, "Files: "+strings.Join(missingFiles, ", "))
		}
		if missingErrs := filterMissingSubstrings(errorsFound, intent); len(missingErrs) > 0 {
			parts = append(parts, "Errors: "+strings.Join(missingErrs, "; "))
		}

	default:
		decision := extractAggressiveFinalDecision(trimmed)
		if len(files) > 0 {
			parts = append(parts, "Files: "+strings.Join(files, ", "))
		}
		if len(errorsFound) > 0 {
			parts = append(parts, "Errors: "+strings.Join(errorsFound, "; "))
		}
		if decision != "" {
			parts = append(parts, "Decision: "+decision)
		}
	}

	if len(parts) == 1 {
		return ""
	}
	out := strings.Join(parts, " | ")
	if utf8.RuneCountInString(out) > maxRunes && maxRunes > 3 {
		out = firstNRunes(out, maxRunes-3) + "..."
	}
	return out
}

func extractAggressiveUserIntent(text string) string {
	lines := strings.Split(text, "\n")
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t == "" {
			continue
		}
		if reAggressiveIntentTrigger.MatchString(t) {
			return firstNRunes(t, 100)
		}
	}
	for _, line := range lines {
		t := strings.TrimSpace(line)
		if t != "" {
			return firstNRunes(t, 100)
		}
	}
	return ""
}

func extractAggressiveFinalDecision(text string) string {
	// Strip fenced code blocks (both ``` and ~~~) so prose decisions are chosen over closing fences.
	proseOnly := extractFencedCodeBlocks(text, func(string) string {
		return "\n"
	})
	if decision := lastMeaningfulSentenceLine(proseOnly); decision != "" {
		return decision
	}

	trimmedCode := trimAggressiveCodeFences(text)
	return lastMeaningfulSentenceLine(trimmedCode)
}

func isFenceDelimiterLine(trimmed string) bool {
	return strings.HasPrefix(trimmed, "```") || strings.HasPrefix(trimmed, "~~~")
}

func lastMeaningfulSentenceLine(text string) string {
	lines := strings.Split(text, "\n")
	lastNonEmpty := ""
	for i := len(lines) - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if t == "" || isFenceDelimiterLine(t) {
			continue
		}
		lastNonEmpty = t
		break
	}
	if lastNonEmpty == "" {
		return ""
	}
	// If the last line has multiple sentences, keep the final sentence.
	if idx := strings.LastIndex(lastNonEmpty, ". "); idx != -1 && idx+2 < len(lastNonEmpty) {
		cand := strings.TrimSpace(lastNonEmpty[idx+2:])
		if len(cand) >= 12 {
			return firstNRunes(cand, 140)
		}
	}
	return firstNRunes(lastNonEmpty, 140)
}

func extractAggressiveFilePaths(text string) []string {
	var paths []string
	seen := make(map[string]struct{})
	for _, rawTok := range strings.Fields(text) {
		clean := strings.TrimLeft(rawTok, "'\"`([{")
		clean = strings.TrimRight(clean, "'\"`)]},;:.")
		lastDot := strings.LastIndexByte(clean, '.')
		if lastDot <= 0 || lastDot == len(clean)-1 {
			continue
		}
		ext := strings.ToLower(clean[lastDot+1:])
		if _, ok := aggressiveKnownFileExts[ext]; !ok {
			continue
		}
		if !strings.ContainsAny(clean, "/\\") {
			continue
		}
		if _, dup := seen[clean]; dup {
			continue
		}
		seen[clean] = struct{}{}
		paths = append(paths, clean)
		if len(paths) >= 12 {
			break
		}
	}
	return paths
}

func extractAggressiveErrorSnippets(text string) []string {
	var out []string
	seen := make(map[string]struct{})
	for _, seg := range strings.FieldsFunc(text, func(r rune) bool { return r == '\n' || r == '.' }) {
		t := strings.TrimSpace(seg)
		if t == "" {
			continue
		}
		errIdx := findAggressiveErrorTokenIndex(t)
		if errIdx == -1 {
			continue
		}
		snippet := firstNRunes(strings.TrimSpace(t[errIdx:]), 80)
		if _, dup := seen[snippet]; dup {
			continue
		}
		seen[snippet] = struct{}{}
		out = append(out, snippet)
		if len(out) >= 5 {
			break
		}
	}
	return out
}

func findAggressiveErrorTokenIndex(s string) int {
	for _, tok := range []string{
		"TypeError:", "ReferenceError:", "SyntaxError:",
		"RangeError:", "URIError:", "EvalError:",
		"Error:", "Exception:", "panic:",
	} {
		if idx := strings.Index(s, tok); idx != -1 {
			return idx
		}
	}
	if loc := reAggressiveErrorTS.FindStringIndex(s); loc != nil {
		return loc[0]
	}
	return -1
}

func trimAggressiveCodeFences(text string) string {
	if !strings.Contains(text, "```") {
		return text
	}
	var out strings.Builder
	out.Grow(len(text))
	cursor := 0
	for cursor < len(text) {
		relStart := strings.Index(text[cursor:], "```")
		if relStart == -1 {
			out.WriteString(text[cursor:])
			break
		}
		start := cursor + relStart
		relNL := strings.IndexByte(text[start+3:], '\n')
		if relNL == -1 {
			out.WriteString(text[cursor:])
			break
		}
		openLineEnd := start + 3 + relNL
		relClose := strings.Index(text[openLineEnd+1:], "\n```")
		if relClose == -1 {
			out.WriteString(text[cursor:])
			break
		}
		closeStart := openLineEnd + 1 + relClose
		closeEnd := closeStart + 4

		out.WriteString(text[cursor:start])
		opening := text[start:openLineEnd]
		body := text[openLineEnd+1 : closeStart]
		lines := strings.Split(body, "\n")
		if len(lines) <= 4 {
			out.WriteString(text[start:closeEnd])
		} else {
			head := strings.Join(lines[:3], "\n")
			tail := lines[len(lines)-1]
			fmt.Fprintf(&out, "%s\n%s\n...\n%s\n```", opening, head, tail)
		}
		cursor = closeEnd
	}
	return out.String()
}

func filterMissingSubstrings(items []string, existing string) []string {
	var out []string
	for _, it := range items {
		if it != "" && !strings.Contains(existing, it) {
			out = append(out, it)
		}
	}
	return out
}

func collectEditableMessageSlots(msg *AdaptedMessage) []*TextSlot {
	if msg == nil {
		return nil
	}
	var editable []*TextSlot
	for _, s := range msg.Slots {
		if s == nil || s.HasCacheControl || s.IsToolError {
			continue
		}
		if msg.Role != "tool" && s.IsToolResult {
			continue
		}
		editable = append(editable, s)
	}
	return editable
}

func findLastProtectedUserMessageIdx(messages []AdaptedMessage) int {
	for i := len(messages) - 1; i >= 0; i-- {
		if !messages[i].Dropped && messages[i].Role == "user" && hasNonToolResultSlot(messages[i]) {
			return i
		}
	}
	for i := len(messages) - 1; i >= 0; i-- {
		if !messages[i].Dropped && messages[i].Role == "user" {
			return i
		}
	}
	return -1
}

func hasCompressedMarker(text string) bool {
	return strings.HasPrefix(strings.TrimSpace(text), "[COMPRESSED:")
}

func isValidJSONPayload(text string) bool {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) < 2 {
		return false
	}
	if trimmed[0] != '{' && trimmed[0] != '[' {
		return false
	}
	return json.Valid([]byte(trimmed))
}

func isASCIIAlpha(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z')
}
