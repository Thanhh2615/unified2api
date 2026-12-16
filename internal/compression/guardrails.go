package compression

import (
	"encoding/json"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const (
	riskSentinelPrefix       = "\x00U2A_RISK_"
	maxPEMBodyBytes          = 8192
	maxSQLDDLTailSearchBytes = 4096
)

var (
	rePEMBegin = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]{0,40}PRIVATE KEY-----`)
	rePEMEnd   = regexp.MustCompile(`-----END [A-Z0-9 ]{0,40}PRIVATE KEY-----`)

	reK8sSecretKind = regexp.MustCompile(`(?m)^[ \t]*kind:[ \t]*Secret\b`)
	reK8sSecretData = regexp.MustCompile(`(?m)^[ \t]*(?:data|stringData):`)

	reSQLDDL = regexp.MustCompile(`(?i)\b(?:CREATE[ \t]+TABLE|ALTER[ \t]+TABLE|DROP[ \t]+TABLE|DROP[ \t]+DATABASE|TRUNCATE[ \t]+TABLE)\b`)

	reSecretAssignment = regexp.MustCompile(
		`(?i)(?:["']?\b(?:api[_-]?key|api[_-]?token|secret[_-]?key|private[_-]?key|password|auth[_-]?token|access[_-]?token)\b["']?)[ \t]{0,16}[:=][ \t]{0,16}(?:"[^"\r\n]{4,256}"|'[^'\r\n]{4,256}'|[^\s,;'"` + "`" + `]{6,256})`,
	)

	reKnownTokenPrefix = regexp.MustCompile(
		`\b(?:sk-[A-Za-z0-9_-]{16,}|AKIA[0-9A-Z]{16}\b|xox[baprs]-[A-Za-z0-9-]{16,}|ghp_[A-Za-z0-9]{20,}|Bearer[ \t]+[A-Za-z0-9._-]{20,})`,
	)

	reDiffHunkHeader = regexp.MustCompile(`@@ -\d+(?:,\d+)? \+\d+(?:,\d+)? @@`)
	reNumericLiteral = regexp.MustCompile(`(?i)\b(?:v\d+\.\d+(?:\.\d+)*|\d{1,3}(?:,\d{3})+(?:\.\d+)?|\d+(?:\.\d+)*)\b`)
)

// RiskGateStats summarizes how many sensitive spans were masked by RiskGate.
type RiskGateStats struct {
	MaskedCount int
	Categories  map[string]int
}

// RiskMaskState holds masked sensitive spans for deterministic restoration after compression.
type RiskMaskState struct {
	blocks []PreservedBlock
}

type riskSpan struct {
	start    int
	end      int
	category string
}

// ApplyRiskMask scans all editable slots across messages, tool_result blocks, Anthropic
// top-level system, and OpenAI Responses instructions, replacing sensitive regions with
// opaque sentinels so compression engines never see or alter secrets.
func ApplyRiskMask(p *AdaptedPayload, cfg RiskGateConfig) (*RiskMaskState, RiskGateStats) {
	stats := RiskGateStats{
		Categories: make(map[string]int),
	}
	state := &RiskMaskState{}
	if p == nil || !cfg.Enabled {
		return state, stats
	}

	seed := generateSentinelSeed()
	counter := 0

	p.MapTextSlots(true, func(slot *TextSlot) {
		if slot == nil || slot.Text == "" {
			return
		}
		spans := detectRiskSpans(slot.Text)
		if len(spans) == 0 {
			return
		}

		var out strings.Builder
		out.Grow(len(slot.Text))
		cursor := 0
		for _, sp := range spans {
			if sp.start < cursor || sp.end > len(slot.Text) || sp.start >= sp.end {
				continue
			}
			orig := slot.Text[sp.start:sp.end]
			if containsOpaqueSentinel(orig) {
				continue
			}
			sentinel := riskSentinelPrefix + seed + "_" + strconv.Itoa(counter) + "\x00"
			counter++

			state.blocks = append(state.blocks, PreservedBlock{
				Sentinel: sentinel,
				Kind:     sp.category,
				Original: orig,
			})
			stats.MaskedCount++
			stats.Categories[sp.category]++

			out.WriteString(slot.Text[cursor:sp.start])
			out.WriteString(sentinel)
			cursor = sp.end
		}
		out.WriteString(slot.Text[cursor:])
		slot.Text = out.String()
	})

	return state, stats
}

// Restore unwinds every RiskGate sentinel across all payload slots byte-identically.
func (s *RiskMaskState) Restore(p *AdaptedPayload) {
	if s == nil || p == nil || len(s.blocks) == 0 {
		return
	}
	for _, slot := range p.AllTextSlots(true) {
		if slot == nil || !strings.Contains(slot.Text, riskSentinelPrefix) {
			continue
		}
		text := slot.Text
		for i := len(s.blocks) - 1; i >= 0; i-- {
			text = strings.ReplaceAll(text, s.blocks[i].Sentinel, s.blocks[i].Original)
		}
		slot.Text = text
	}
}

func detectRiskSpans(text string) []riskSpan {
	var spans []riskSpan
	spans = append(spans, detectPEMPrivateKeys(text)...)
	spans = append(spans, detectK8sSecretBlocks(text)...)
	spans = append(spans, detectSQLDDLMigrations(text)...)

	for _, loc := range reSecretAssignment.FindAllStringIndex(text, -1) {
		spans = append(spans, riskSpan{start: loc[0], end: loc[1], category: "secret_assignment"})
	}
	for _, loc := range reKnownTokenPrefix.FindAllStringIndex(text, -1) {
		spans = append(spans, riskSpan{start: loc[0], end: loc[1], category: "token_prefix"})
	}

	return mergeRiskSpans(spans)
}

func detectPEMPrivateKeys(text string) []riskSpan {
	if !strings.Contains(text, "-----BEGIN ") {
		return nil
	}
	var spans []riskSpan
	offset := 0
	for offset < len(text) {
		beginLoc := rePEMBegin.FindStringIndex(text[offset:])
		if beginLoc == nil {
			break
		}
		start := offset + beginLoc[0]
		bodyStart := offset + beginLoc[1]
		searchLimit := min(len(text), bodyStart+maxPEMBodyBytes+64)
		endLoc := rePEMEnd.FindStringIndex(text[bodyStart:searchLimit])
		if endLoc == nil {
			offset = bodyStart
			continue
		}
		end := bodyStart + endLoc[1]
		spans = append(spans, riskSpan{start: start, end: end, category: "private_key"})
		offset = end
	}
	return spans
}

func detectK8sSecretBlocks(text string) []riskSpan {
	if !strings.Contains(text, "Secret") {
		return nil
	}
	matches := reK8sSecretKind.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return nil
	}
	var spans []riskSpan
	for _, loc := range matches {
		idx := loc[0]
		docStart := 0
		if prevSep := strings.LastIndex(text[:idx], "\n---"); prevSep != -1 {
			docStart = prevSep + 1
		}
		docEnd := len(text)
		if nextSep := strings.Index(text[idx:], "\n---"); nextSep != -1 {
			docEnd = idx + nextSep + 1
		}
		if reK8sSecretData.MatchString(text[docStart:docEnd]) {
			spans = append(spans, riskSpan{start: docStart, end: docEnd, category: "k8s_secret"})
		}
	}
	return spans
}

func detectSQLDDLMigrations(text string) []riskSpan {
	matches := reSQLDDL.FindAllStringIndex(text, -1)
	if len(matches) < 2 {
		return nil
	}
	start := matches[0][0]
	lastEnd := matches[len(matches)-1][1]

	// Extend through the terminating semicolon (bounded across multi-line statements),
	// falling back to end-of-line when the final DDL statement omits a semicolon.
	limit := min(len(text), lastEnd+maxSQLDDLTailSearchBytes)
	end := -1
	firstNewline := -1
	for i := lastEnd; i < limit; i++ {
		if text[i] == ';' {
			end = i + 1
			break
		}
		if text[i] == '\n' && firstNewline == -1 {
			firstNewline = i
		}
	}
	if end == -1 {
		if firstNewline != -1 {
			end = firstNewline
		} else {
			end = limit
		}
	}
	return []riskSpan{{start: start, end: end, category: "db_migration"}}
}

func mergeRiskSpans(spans []riskSpan) []riskSpan {
	if len(spans) <= 1 {
		return spans
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start != spans[j].start {
			return spans[i].start < spans[j].start
		}
		return spans[i].end > spans[j].end
	})

	merged := []riskSpan{spans[0]}
	for _, cur := range spans[1:] {
		last := &merged[len(merged)-1]
		if cur.start <= last.end {
			if cur.end > last.end {
				last.end = cur.end
			}
			continue
		}
		merged = append(merged, cur)
	}
	return merged
}

// FidelityResult reports deterministic fidelity verification outcomes between before/after payloads.
type FidelityResult struct {
	Passed         bool
	Reason         string
	PreservedRatio float64
	JSONKeyRatio   float64
}

// VerifyFidelity enforces 4 deterministic invariants in cheap-to-expensive order:
// 1. Unified diff @@ hunk headers (100% retention)
// 2. Numeric literals (100% distinct token retention)
// 3. Preserved tokens (URLs, paths, CONST_CASE, fenced code blocks >= MinPreservedRatio)
// 4. JSON object keys for valid JSON object/array slots (>= MinJSONKeyRatio)
func VerifyFidelity(before, after *AdaptedPayload, cfg FidelityGateConfig) FidelityResult {
	if !cfg.Enabled || before == nil || after == nil {
		return FidelityResult{Passed: true, PreservedRatio: 1.0, JSONKeyRatio: 1.0}
	}

	minPreserved := cfg.MinPreservedRatio
	if minPreserved <= 0 {
		minPreserved = 0.95
	}
	minJSONKey := cfg.MinJSONKeyRatio
	if minJSONKey <= 0 {
		minJSONKey = 0.90
	}

	beforeSlots := before.AllTextSlots(true)
	afterSlots := after.AllTextSlots(true)
	beforeText := joinSlotTexts(beforeSlots)
	afterText := joinSlotTexts(afterSlots)

	// 1. Unified diff @@ hunk headers: 100% retention.
	for _, hunk := range uniqueStrings(reDiffHunkHeader.FindAllString(beforeText, -1)) {
		if !strings.Contains(afterText, hunk) {
			return FidelityResult{
				Passed:         false,
				Reason:         fmt.Sprintf("missing unified diff hunk header: %s", hunk),
				PreservedRatio: 1.0,
				JSONKeyRatio:   1.0,
			}
		}
	}

	// 2. Numeric literals: 100% distinct token retention.
	beforeNums := uniqueStrings(reNumericLiteral.FindAllString(beforeText, -1))
	if len(beforeNums) > 0 {
		afterNumSet := makeStringSet(reNumericLiteral.FindAllString(afterText, -1))
		for _, num := range beforeNums {
			if _, ok := afterNumSet[num]; !ok {
				return FidelityResult{
					Passed:         false,
					Reason:         fmt.Sprintf("missing numeric literal: %s", num),
					PreservedRatio: 1.0,
					JSONKeyRatio:   1.0,
				}
			}
		}
	}

	// 3. Preserved tokens (URLs, paths, CONST_CASE, fenced code blocks).
	preservedTokens := collectFidelityPreservedTokens(beforeText)
	preservedRatio := 1.0
	if len(preservedTokens) > 0 {
		survived := 0
		for _, tok := range preservedTokens {
			if strings.Contains(afterText, tok) {
				survived++
			}
		}
		preservedRatio = float64(survived) / float64(len(preservedTokens))
		if preservedRatio < minPreserved {
			return FidelityResult{
				Passed:         false,
				Reason:         fmt.Sprintf("preserved token retention %.2f below threshold %.2f", preservedRatio, minPreserved),
				PreservedRatio: preservedRatio,
				JSONKeyRatio:   1.0,
			}
		}
	}

	// 4. JSON object keys (when a slot is a valid JSON object or array).
	beforeJSONKeys := collectJSONSlotKeys(beforeSlots)
	jsonKeyRatio := 1.0
	if len(beforeJSONKeys) > 0 {
		afterJSONKeySet := makeStringSet(collectJSONSlotKeys(afterSlots))
		survived := 0
		for _, k := range beforeJSONKeys {
			if _, ok := afterJSONKeySet[k]; ok {
				survived++
			}
		}
		jsonKeyRatio = float64(survived) / float64(len(beforeJSONKeys))
		if jsonKeyRatio < minJSONKey {
			return FidelityResult{
				Passed:         false,
				Reason:         fmt.Sprintf("JSON key retention %.2f below threshold %.2f", jsonKeyRatio, minJSONKey),
				PreservedRatio: preservedRatio,
				JSONKeyRatio:   jsonKeyRatio,
			}
		}
	}

	return FidelityResult{
		Passed:         true,
		PreservedRatio: preservedRatio,
		JSONKeyRatio:   jsonKeyRatio,
	}
}

func joinSlotTexts(slots []*TextSlot) string {
	if len(slots) == 0 {
		return ""
	}
	var b strings.Builder
	for i, s := range slots {
		if s == nil {
			continue
		}
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString(s.Text)
	}
	return b.String()
}

func collectFidelityPreservedTokens(text string) []string {
	if text == "" {
		return nil
	}
	var tokens []string

	// Extract fenced code blocks first so inner text is checked as part of the fence block.
	unmasked := extractFencedCodeBlocks(text, func(block string) string {
		trimmed := strings.TrimSpace(block)
		if trimmed != "" {
			tokens = append(tokens, trimmed)
		}
		return " "
	})

	// Extract URLs before paths so URL path segments are not double-counted as file paths.
	urlRanges := reURL.FindAllStringIndex(unmasked, -1)
	var maskedURLs strings.Builder
	cursor := 0
	for _, loc := range urlRanges {
		s, e := trimURLSpan(unmasked, loc[0], loc[1])
		if s < e {
			tokens = append(tokens, unmasked[s:e])
			maskedURLs.WriteString(unmasked[cursor:s])
			maskedURLs.WriteByte(' ')
			cursor = e
		}
	}
	maskedURLs.WriteString(unmasked[cursor:])
	rest := maskedURLs.String()

	for _, loc := range reFilePath.FindAllStringIndex(rest, -1) {
		s, e := trimFilePathSpan(rest, loc[0], loc[1])
		if s < e {
			tokens = append(tokens, rest[s:e])
		}
	}
	for _, m := range reConstCase.FindAllString(rest, -1) {
		tokens = append(tokens, m)
	}

	return uniqueStrings(tokens)
}

func collectJSONSlotKeys(slots []*TextSlot) []string {
	seen := make(map[string]struct{})
	var keys []string
	for _, s := range slots {
		if s == nil {
			continue
		}
		trimmed := strings.TrimSpace(s.Text)
		if len(trimmed) < 2 || (trimmed[0] != '{' && trimmed[0] != '[') {
			continue
		}
		raw := []byte(trimmed)
		if !json.Valid(raw) {
			continue
		}
		var parsed any
		if err := json.Unmarshal(raw, &parsed); err != nil {
			continue
		}
		walkJSONObjectKeys(parsed, seen, &keys)
	}
	return keys
}

func walkJSONObjectKeys(v any, seen map[string]struct{}, keys *[]string) {
	switch node := v.(type) {
	case map[string]any:
		for k, child := range node {
			if _, exists := seen[k]; !exists {
				seen[k] = struct{}{}
				*keys = append(*keys, k)
			}
			walkJSONObjectKeys(child, seen, keys)
		}
	case []any:
		for _, elem := range node {
			walkJSONObjectKeys(elem, seen, keys)
		}
	}
}

func uniqueStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(in))
	out := make([]string, 0, len(in))
	for _, v := range in {
		if v == "" {
			continue
		}
		if _, dup := seen[v]; dup {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}

func makeStringSet(in []string) map[string]struct{} {
	set := make(map[string]struct{}, len(in))
	for _, v := range in {
		set[v] = struct{}{}
	}
	return set
}

// IsExcluded performs case-insensitive *-only glob matching against both bare model and
// provider+"/"+model. All non-* characters are matched literally (no regex metacharacters).
func IsExcluded(provider, model string, patterns []string) bool {
	if len(patterns) == 0 {
		return false
	}
	normModel := strings.ToLower(strings.TrimSpace(model))
	normProvider := strings.ToLower(strings.TrimSpace(provider))
	if normModel == "" && normProvider == "" {
		return false
	}

	composite := ""
	if normProvider != "" && normModel != "" {
		composite = normProvider + "/" + normModel
	}

	for _, rawPat := range patterns {
		pat := strings.ToLower(strings.TrimSpace(rawPat))
		if pat == "" {
			continue
		}
		if normModel != "" && matchStarGlob(pat, normModel) {
			return true
		}
		if composite != "" && matchStarGlob(pat, composite) {
			return true
		}
	}
	return false
}

func matchStarGlob(pattern, s string) bool {
	pi, si := 0, 0
	starIdx, matchIdx := -1, 0
	for si < len(s) {
		if pi < len(pattern) && pattern[pi] == s[si] {
			pi++
			si++
		} else if pi < len(pattern) && pattern[pi] == '*' {
			starIdx = pi
			matchIdx = si
			pi++
		} else if starIdx != -1 {
			pi = starIdx + 1
			matchIdx++
			si = matchIdx
		} else {
			return false
		}
	}
	for pi < len(pattern) && pattern[pi] == '*' {
		pi++
	}
	return pi == len(pattern)
}

// ProviderSupportsAutomaticCache reports whether an upstream provider caches prefixes
// automatically even without explicit cache_control markers.
func ProviderSupportsAutomaticCache(providerID string) bool {
	switch strings.ToLower(strings.TrimSpace(providerID)) {
	case "claude", "opencode", "chatgpt", "openrouter":
		return true
	default:
		return false
	}
}

// HasEffectiveCache reports whether prefix caching is active for this payload via explicit
// cache_control markers OR an automatic-prefix-caching provider.
func HasEffectiveCache(p *AdaptedPayload, providerID string) bool {
	return (p != nil && p.HasCacheControl) || ProviderSupportsAutomaticCache(providerID)
}

// ResolveSystemPromptProtected resolves PreserveSystemPromptMode to a boolean indicating
// whether system prompts must be protected from mutation.
func ResolveSystemPromptProtected(mode PreserveSystemPromptMode, hasCache bool) bool {
	switch strings.ToLower(strings.TrimSpace(string(mode))) {
	case "always":
		return true
	case "never":
		return false
	case "whennocache":
		return hasCache
	default:
		return true
	}
}

// CheckInflation returns true when compressed tokens strictly exceed original tokens,
// signaling the caller to roll back the compression pass.
func CheckInflation(origTokens, compTokens int) bool {
	return compTokens > origTokens
}
