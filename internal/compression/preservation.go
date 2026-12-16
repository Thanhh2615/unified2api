package compression

import (
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/dlclark/regexp2"
)

const (
	preserveSentinelPrefix       = "\x00U2A_PRESERVE_"
	customPatternTimeout         = 50 * time.Millisecond
	customPatternMatchTimeout    = 15 * time.Millisecond
	maxCustomPatternCacheEntries = 256
	maxInlineMathBytes           = 160
	maxLatexEnvNameBytes         = 50
)

var (
	sentinelSeedFallback atomic.Uint64

	customPatternCacheMu sync.RWMutex
	customPatternCache   = make(map[string]*regexp2.Regexp)
)

func init() {
	regexp2.SetTimeoutCheckPeriod(5 * time.Millisecond)
}

// PreservedBlock records one masked region and its original verbatim text.
type PreservedBlock struct {
	Sentinel string
	Kind     string
	Original string
}

// ValidationResult reports whether compressed output preserved all critical invariants.
type ValidationResult struct {
	Valid    bool
	Errors   []string
	Warnings []string
}

var (
	reSystemInstructionPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?is)<system-reminder>.*?</system-reminder>`),
		regexp.MustCompile(`(?is)<instructions>.*?</instructions>`),
		regexp.MustCompile(`(?is)<instruction>.*?</instruction>`),
		regexp.MustCompile(`(?is)<project-instructions>.*?</project-instructions>`),
		regexp.MustCompile(`(?is)<project-instruction>.*?</project-instruction>`),
		regexp.MustCompile(`(?is)<project instructions>.*?</project instructions>`),
		regexp.MustCompile(`(?is)<project instruction>.*?</project instruction>`),
	}

	reMathBlockDollar  = regexp.MustCompile(`(?s)\$\$[\s\S]*?\$\$`)
	reMathBlockBracket = regexp.MustCompile(`(?s)\\\[[\s\S]*?\\\]`)

	reMarkdownHeading  = regexp.MustCompile(`(?m)^#{1,6}[ \t]+[^\r\n]+\r?$`)
	reMarkdownTableRow = regexp.MustCompile(`(?m)^[ \t]*\|[^\r\n]*\|[ \t]*\r?$`)
	reMarkdownTableSep = regexp.MustCompile(`(?m)^[ \t]*\|?[ \t]*:?-{3,}:?[ \t]*(?:\|[ \t]*:?-{3,}:?[ \t]*)+\|?[ \t]*\r?$`)
	reInlineCode       = regexp.MustCompile("`[^`\\r\\n]+`")
	reMarkdownLink     = regexp.MustCompile(`\[[^\]\r\n]+\]\([^)\s\r\n]+(?:[ \t]+"[^"\r\n]*")?\)`)
	reURL              = regexp.MustCompile(`(?i)\bhttps?://[^\s<>()"']+`)
	reEnvVarProcess    = regexp.MustCompile(`\bprocess\.env\.[A-Za-z_][A-Za-z0-9_]*\b`)
	reEnvVarShell      = regexp.MustCompile(`\$[A-Z_][A-Z0-9_]{2,}\b`)
	reConstCase        = regexp.MustCompile(`\b[A-Z][A-Z0-9_]{3,}\b`)
	reSemver           = regexp.MustCompile(`\bv?\d+\.\d+\.\d+(?:-[0-9A-Za-z.-]+)?(?:\+[0-9A-Za-z.-]+)?\b`)
	reErrorLine        = regexp.MustCompile(`(?m)^[ \t]*(?:Error|TypeError|RangeError|SyntaxError|ReferenceError|URIError|EvalError|Exception|panic):[^\r\n]*\r?$`)
	reStackFrameLine   = regexp.MustCompile(`(?m)^[ \t]+at[ \t]+[^\r\n]*\r?$`)
	reFilePath         = regexp.MustCompile(`(?:^|[\s"'(\[])(?:\.{0,2}/[\w@./\-]+|[A-Za-z]:\\[\w@.\\\-/]+)`)
	reDottedIdentifier = regexp.MustCompile(`\b[A-Za-z_$][\w$]*(?:\.[A-Za-z_$][\w$]*)+(?:\(\))?`)
	reFunctionCall     = regexp.MustCompile(`\b[A-Za-z_$][\w$]*[ \t]*\([^()\r\n]*\)`)
)

var criticalPreservedKinds = map[string]struct{}{
	"fenced_code":        {},
	"inline_code":        {},
	"url":                {},
	"markdown_link":      {},
	"frontmatter":        {},
	"math_block":         {},
	"math_inline":        {},
	"latex_block":        {},
	"version":            {},
	"const_case":         {},
	"system_instruction": {},
	"env_var":            {},
	"custom":             {},
}

func generateSentinelSeed() string {
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err == nil {
		return hex.EncodeToString(raw[:])
	}
	v := sentinelSeedFallback.Add(1)
	return fmt.Sprintf("%08x", uint32(v))
}

// ExtractPreserved masks protected regions in text with opaque sentinels so downstream
// compression engines cannot corrupt code fences, XML envelopes, math, paths, URLs, or
// user-configured custom regex spans.
func ExtractPreserved(text string, customPatterns []string) (masked string, blocks []PreservedBlock, warnings []string) {
	if text == "" {
		return "", nil, nil
	}

	seed := generateSentinelSeed()
	counter := 0
	addBlock := func(original, kind string) string {
		sentinel := preserveSentinelPrefix + seed + "_" + strconv.Itoa(counter) + "\x00"
		counter++
		blocks = append(blocks, PreservedBlock{
			Sentinel: sentinel,
			Kind:     kind,
			Original: original,
		})
		return sentinel
	}

	result := text

	// 1. YAML frontmatter at index 0.
	result = extractFrontmatter(result, addBlock)

	// 2. User customPatterns via regexp2 with 50ms timeout (fail-open with warnings).
	result, warnings = extractCustomPatterns(result, customPatterns, addBlock, warnings)

	// 3. Agentic CLI XML envelopes (always active even when customPatterns is empty).
	for _, re := range reSystemInstructionPatterns {
		result = replaceRE2Pattern(result, re, "system_instruction", addBlock, nil)
	}

	// 4. Fenced code blocks via linear line-by-line parser.
	result = extractFencedCodeBlocks(result, func(block string) string {
		return addBlock(block, "fenced_code")
	})

	// 5. Built-in math blocks, LaTeX \begin{...}...\end{...}, and linear math_inline.
	result = replaceRE2Pattern(result, reMathBlockDollar, "math_block", addBlock, nil)
	result = replaceRE2Pattern(result, reMathBlockBracket, "math_block", addBlock, nil)
	result = extractLatexBlocks(result, addBlock)
	result = extractInlineMath(result, addBlock)

	// 6. Remaining linear RE2 patterns.
	result = replaceRE2Pattern(result, reMarkdownHeading, "markdown_heading", addBlock, trimTrailingCR)
	result = replaceRE2Pattern(result, reMarkdownTableRow, "markdown_table", addBlock, trimTrailingCR)
	result = replaceRE2Pattern(result, reMarkdownTableSep, "markdown_table", addBlock, trimTrailingCR)
	result = replaceRE2Pattern(result, reInlineCode, "inline_code", addBlock, nil)
	result = replaceRE2Pattern(result, reMarkdownLink, "markdown_link", addBlock, nil)
	result = replaceRE2Pattern(result, reURL, "url", addBlock, trimURLSpan)
	result = replaceRE2Pattern(result, reEnvVarProcess, "env_var", addBlock, nil)
	result = replaceRE2Pattern(result, reEnvVarShell, "env_var", addBlock, nil)
	result = replaceRE2Pattern(result, reConstCase, "const_case", addBlock, nil)
	result = replaceRE2Pattern(result, reSemver, "version", addBlock, nil)
	result = replaceRE2Pattern(result, reErrorLine, "error_message", addBlock, trimTrailingCR)
	result = replaceRE2Pattern(result, reStackFrameLine, "error_message", addBlock, trimTrailingCR)
	result = replaceRE2Pattern(result, reFilePath, "file_path", addBlock, trimFilePathSpan)
	result = replaceRE2Pattern(result, reDottedIdentifier, "dotted_identifier", addBlock, nil)
	result = replaceRE2Pattern(result, reFunctionCall, "function_call", addBlock, nil)

	return result, blocks, warnings
}

// RestorePreserved unwinds all preserved sentinels in reverse order so nested or
// adjacent sentinels restore cleanly back to original bytes.
func RestorePreserved(text string, blocks []PreservedBlock) string {
	if text == "" || len(blocks) == 0 {
		return text
	}
	out := text
	for i := len(blocks) - 1; i >= 0; i-- {
		if blocks[i].Sentinel == "" {
			continue
		}
		out = strings.ReplaceAll(out, blocks[i].Sentinel, blocks[i].Original)
	}
	return out
}

// ValidatePreservation verifies that compressed output is non-empty (when original was
// non-empty) and retains every critical preserved block verbatim.
func ValidatePreservation(original, compressed string, blocks []PreservedBlock) ValidationResult {
	res := ValidationResult{Valid: true}

	// Always check empty-output rollback even when len(blocks) == 0.
	if strings.TrimSpace(original) != "" && strings.TrimSpace(compressed) == "" {
		res.Errors = append(res.Errors, "compressed output is empty")
	}

	if strings.Contains(compressed, preserveSentinelPrefix) {
		res.Errors = append(res.Errors, "unrestored preservation sentinel found in compressed output")
	}

	for _, b := range blocks {
		if _, critical := criticalPreservedKinds[b.Kind]; !critical {
			continue
		}
		expected := b.Original
		if strings.Contains(expected, preserveSentinelPrefix) {
			expected = RestorePreserved(expected, blocks)
		}
		if expected == "" {
			continue
		}
		if !strings.Contains(compressed, expected) {
			res.Errors = append(res.Errors, fmt.Sprintf("%s changed or missing: %s", b.Kind, previewClip(expected, 80)))
		}
	}

	if len(compressed) > len(original) {
		res.Warnings = append(res.Warnings, "compressed text is longer than original")
	}

	res.Valid = len(res.Errors) == 0
	return res
}

func extractFrontmatter(text string, addBlock func(string, string) string) string {
	var afterOpen int
	switch {
	case strings.HasPrefix(text, "---\n"):
		afterOpen = 4
	case strings.HasPrefix(text, "---\r\n"):
		afterOpen = 5
	default:
		return text
	}

	searchFrom := afterOpen - 1 // include the '\n' right before content or closing ---
	for searchFrom < len(text) {
		rel := strings.Index(text[searchFrom:], "\n---")
		if rel == -1 {
			return text
		}
		closeIdx := searchFrom + rel
		lineEnd := strings.IndexByte(text[closeIdx+4:], '\n')
		var restOfLine string
		var end int
		if lineEnd == -1 {
			restOfLine = text[closeIdx+4:]
			end = len(text)
		} else {
			restOfLine = text[closeIdx+4 : closeIdx+4+lineEnd]
			end = closeIdx + 4 + lineEnd + 1
		}
		if strings.Trim(restOfLine, " \t\r") == "" {
			return addBlock(text[:end], "frontmatter") + text[end:]
		}
		searchFrom = closeIdx + 4
	}
	return text
}

func compileCachedCustomPattern(pat string) (*regexp2.Regexp, error) {
	customPatternCacheMu.RLock()
	if re, ok := customPatternCache[pat]; ok {
		customPatternCacheMu.RUnlock()
		return re, nil
	}
	customPatternCacheMu.RUnlock()

	re, err := regexp2.Compile(pat, regexp2.Multiline)
	if err != nil {
		return nil, err
	}
	re.MatchTimeout = customPatternMatchTimeout

	customPatternCacheMu.Lock()
	if existing, ok := customPatternCache[pat]; ok {
		customPatternCacheMu.Unlock()
		return existing, nil
	}
	if len(customPatternCache) >= maxCustomPatternCacheEntries {
		clear(customPatternCache)
	}
	customPatternCache[pat] = re
	customPatternCacheMu.Unlock()
	return re, nil
}

func extractCustomPatterns(
	text string,
	customPatterns []string,
	addBlock func(string, string) string,
	warnings []string,
) (string, []string) {
	if len(customPatterns) == 0 {
		return text, warnings
	}

	result := text
	deadline := time.Now().Add(customPatternTimeout)
	for _, pat := range customPatterns {
		if strings.TrimSpace(pat) == "" {
			continue
		}
		if time.Now().After(deadline) {
			warnings = append(warnings, fmt.Sprintf("custom preserve patterns exceeded shared %s budget", customPatternTimeout))
			break
		}
		re, err := compileCachedCustomPattern(pat)
		if err != nil {
			warnings = append(warnings, fmt.Sprintf("invalid custom preserve pattern %q: %v", pat, err))
			continue
		}

		runes := []rune(result)
		rSentinels := findRuneSentinelRanges(runes)

		type runeSpan struct{ start, end int }
		var spans []runeSpan

		m, matchErr := re.FindRunesMatch(runes)
		for matchErr == nil && m != nil {
			if time.Now().After(deadline) {
				matchErr = fmt.Errorf("pattern exceeded %s budget", customPatternTimeout)
				break
			}
			if m.Length > 0 {
				s, e := m.Index, m.Index+m.Length
				if !overlapsRangeList(s, e, rSentinels) {
					spans = append(spans, runeSpan{start: s, end: e})
				}
			}
			m, matchErr = re.FindNextMatch(m)
		}
		if matchErr != nil {
			warnings = append(warnings, fmt.Sprintf("custom preserve pattern %q timed out or failed: %v", pat, matchErr))
			continue
		}
		if len(spans) == 0 {
			continue
		}

		var b strings.Builder
		b.Grow(len(result))
		cursor := 0
		for _, sp := range spans {
			if sp.start < cursor {
				continue
			}
			b.WriteString(string(runes[cursor:sp.start]))
			b.WriteString(addBlock(string(runes[sp.start:sp.end]), "custom"))
			cursor = sp.end
		}
		b.WriteString(string(runes[cursor:]))
		result = b.String()
	}

	return result, warnings
}

func extractFencedCodeBlocks(text string, addBlock func(string) string) string {
	lines := splitLinesPreserveNewline(text)
	if len(lines) == 0 {
		return text
	}

	var out strings.Builder
	out.Grow(len(text))

	// Memoize minimum known-unclosed opening fence length per fence char to guarantee O(N)
	// worst-case time even on adversarial inputs with many unclosed fences.
	var minUnclosedBacktick, minUnclosedTilde int

	for i := 0; i < len(lines); {
		fenceChar, openLen, ok := parseOpeningFence(lines[i])
		if !ok {
			out.WriteString(lines[i])
			i++
			continue
		}

		minUnclosed := minUnclosedBacktick
		if fenceChar == '~' {
			minUnclosed = minUnclosedTilde
		}
		if minUnclosed > 0 && openLen >= minUnclosed {
			out.WriteString(lines[i])
			i++
			continue
		}

		j := i + 1
		closed := false
		for j < len(lines) {
			if isClosingFence(lines[j], fenceChar, openLen) {
				closed = true
				break
			}
			j++
		}

		if !closed {
			if fenceChar == '`' {
				if minUnclosedBacktick == 0 || openLen < minUnclosedBacktick {
					minUnclosedBacktick = openLen
				}
			} else {
				if minUnclosedTilde == 0 || openLen < minUnclosedTilde {
					minUnclosedTilde = openLen
				}
			}
			// Unclosed fence stays literal.
			out.WriteString(lines[i])
			i++
			continue
		}

		var block strings.Builder
		for k := i; k <= j; k++ {
			block.WriteString(lines[k])
		}
		out.WriteString(addBlock(block.String()))
		i = j + 1
	}

	return out.String()
}

func splitLinesPreserveNewline(text string) []string {
	if text == "" {
		return nil
	}
	var lines []string
	start := 0
	for i := 0; i < len(text); i++ {
		if text[i] == '\n' {
			lines = append(lines, text[start:i+1])
			start = i + 1
		}
	}
	if start < len(text) {
		lines = append(lines, text[start:])
	}
	return lines
}

func parseOpeningFence(line string) (fenceChar byte, fenceLen int, ok bool) {
	i := 0
	for i < len(line) && i < 3 && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0, false
	}
	ch := line[i]
	start := i
	for i < len(line) && line[i] == ch {
		i++
	}
	n := i - start
	if n < 3 {
		return 0, 0, false
	}
	// CommonMark: backtick fence info string cannot contain backticks.
	if ch == '`' && strings.IndexByte(line[i:], '`') != -1 {
		return 0, 0, false
	}
	return ch, n, true
}

func isClosingFence(line string, fenceChar byte, minLen int) bool {
	i := 0
	for i < len(line) && i < 3 && (line[i] == ' ' || line[i] == '\t') {
		i++
	}
	if i >= len(line) || line[i] != fenceChar {
		return false
	}
	start := i
	for i < len(line) && line[i] == fenceChar {
		i++
	}
	if i-start < minLen {
		return false
	}
	for i < len(line) {
		if line[i] != ' ' && line[i] != '\t' && line[i] != '\r' && line[i] != '\n' {
			return false
		}
		i++
	}
	return true
}

func extractLatexBlocks(text string, addBlock func(string, string) string) string {
	const beginPrefix = `\begin{`
	const endPrefix = `\end{`
	if !strings.Contains(text, beginPrefix) || !strings.Contains(text, endPrefix) {
		return text
	}

	// Single linear pass to discover which env names actually have any \end{env} token,
	// guaranteeing O(N) behavior even with thousands of distinct unclosed \begin{envN}.
	hasEndEnv := collectLatexEndEnvNames(text)
	if len(hasEndEnv) == 0 {
		return text
	}

	sentinels := findByteSentinelRanges(text)
	envPairs := make(map[string]map[int]int)
	var out strings.Builder
	out.Grow(len(text))

	cursor := 0
	i := 0
	for i < len(text) {
		rel := strings.Index(text[i:], beginPrefix)
		if rel == -1 {
			break
		}
		start := i + rel
		envStart := start + len(beginPrefix)
		if overlapsRangeList(start, envStart, sentinels) {
			i = envStart
			continue
		}
		envEndRel := strings.IndexByte(text[envStart:], '}')
		if envEndRel <= 0 || envEndRel > maxLatexEnvNameBytes {
			i = envStart
			continue
		}
		envEnd := envStart + envEndRel
		envName := text[envStart:envEnd]
		if !isValidLatexEnvName(envName) || !hasEndEnv[envName] {
			i = envStart
			continue
		}

		pairs, computed := envPairs[envName]
		if !computed {
			pairs = matchLatexEnvPairs(text, envName)
			envPairs[envName] = pairs
		}
		matchEnd, ok := pairs[start]
		if !ok || overlapsRangeList(start, matchEnd, sentinels) {
			i = envEnd + 1
			continue
		}

		out.WriteString(text[cursor:start])
		out.WriteString(addBlock(text[start:matchEnd], "latex_block"))
		cursor = matchEnd
		i = matchEnd
	}

	if cursor == 0 {
		return text
	}
	out.WriteString(text[cursor:])
	return out.String()
}

func collectLatexEndEnvNames(text string) map[string]bool {
	const endPrefix = `\end{`
	found := make(map[string]bool)
	i := 0
	for i < len(text) {
		rel := strings.Index(text[i:], endPrefix)
		if rel == -1 {
			break
		}
		nameStart := i + rel + len(endPrefix)
		nameEndRel := strings.IndexByte(text[nameStart:], '}')
		if nameEndRel <= 0 || nameEndRel > maxLatexEnvNameBytes {
			i = nameStart
			continue
		}
		name := text[nameStart : nameStart+nameEndRel]
		if isValidLatexEnvName(name) {
			found[name] = true
		}
		i = nameStart + nameEndRel + 1
	}
	return found
}

// matchLatexEnvPairs matches balanced \begin{env}...\end{env} pairs in one linear O(N) pass.
func matchLatexEnvPairs(text, envName string) map[int]int {
	openTok := `\begin{` + envName + `}`
	closeTok := `\end{` + envName + `}`
	pairs := make(map[int]int)
	var stack []int

	pos := 0
	for pos < len(text) {
		nextClose := strings.Index(text[pos:], closeTok)
		if nextClose == -1 {
			break
		}
		closeIdx := pos + nextClose
		nextOpen := strings.Index(text[pos:closeIdx], openTok)
		if nextOpen != -1 {
			openIdx := pos + nextOpen
			stack = append(stack, openIdx)
			pos = openIdx + len(openTok)
			continue
		}
		if len(stack) > 0 {
			openIdx := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			pairs[openIdx] = closeIdx + len(closeTok)
		}
		pos = closeIdx + len(closeTok)
	}
	return pairs
}

func isValidLatexEnvName(env string) bool {
	if env == "" {
		return false
	}
	for i := 0; i < len(env); i++ {
		c := env[i]
		if !((c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z') || c == '*') {
			return false
		}
	}
	return true
}

// extractInlineMath linearly scans $...$ inline math without lookarounds, rejecting
// currency expressions like "$5 and $10".
func extractInlineMath(text string, addBlock func(string, string) string) string {
	if strings.IndexByte(text, '$') == -1 {
		return text
	}

	sentinels := findByteSentinelRanges(text)
	var out strings.Builder
	out.Grow(len(text))

	cursor := 0
	for i := 0; i < len(text); i++ {
		if text[i] != '$' {
			continue
		}
		if overlapsRangeList(i, i+1, sentinels) {
			continue
		}
		// Reject $$ or escaped \$.
		if i > 0 && text[i-1] == '$' {
			continue
		}
		if isEscapedByBackslash(text, i) {
			continue
		}
		if i+1 >= len(text) {
			break
		}
		next := text[i+1]
		if isASCIIWhitespace(next) || next == '$' || isASCIIDigit(next) || next == '\x00' {
			continue
		}
		// Skip opening $ of an unclosed shell env var (e.g. "$HOME" in "Set $HOME to $x+1$" or "$HOME/$a$"),
		// while still permitting explicitly closed inline math like "$ABC$".
		if isUnclosedShellEnvVar(text, i) {
			continue
		}

		maxEnd := min(len(text), i+1+maxInlineMathBytes)
		closeIdx := -1
		for j := i + 1; j < maxEnd; j++ {
			ch := text[j]
			if ch == '\n' || ch == '\r' || ch == '\x00' {
				break
			}
			if ch == '\\' {
				if j+1 < maxEnd && text[j+1] != '\n' && text[j+1] != '\r' {
					j++
				}
				continue
			}
			if ch != '$' {
				continue
			}
			// Never cross an unescaped '$' inside a math_inline span.
			if j == i+1 || isASCIIWhitespace(text[j-1]) {
				break
			}
			if j+1 < len(text) && text[j+1] == '$' {
				break
			}
			if isShellEnvVarStart(text, j) {
				break
			}
			closeIdx = j
			break
		}

		if closeIdx == -1 || overlapsRangeList(i, closeIdx+1, sentinels) {
			continue
		}

		out.WriteString(text[cursor:i])
		out.WriteString(addBlock(text[i:closeIdx+1], "math_inline"))
		cursor = closeIdx + 1
		i = closeIdx
	}

	if cursor == 0 {
		return text
	}
	out.WriteString(text[cursor:])
	return out.String()
}

func isEscapedByBackslash(text string, pos int) bool {
	bs := 0
	for p := pos - 1; p >= 0 && text[p] == '\\'; p-- {
		bs++
	}
	return bs%2 == 1
}

type spanAdjuster func(text string, start, end int) (int, int)

func replaceRE2Pattern(
	text string,
	re *regexp.Regexp,
	kind string,
	addBlock func(string, string) string,
	adjust spanAdjuster,
) string {
	matches := re.FindAllStringIndex(text, -1)
	if len(matches) == 0 {
		return text
	}

	sentinels := findByteSentinelRanges(text)
	var out strings.Builder
	out.Grow(len(text))

	cursor := 0
	replaced := false
	for _, loc := range matches {
		start, end := loc[0], loc[1]
		if adjust != nil {
			start, end = adjust(text, start, end)
		}
		if start >= end || start < cursor {
			continue
		}
		if overlapsRangeList(start, end, sentinels) {
			continue
		}
		seg := text[start:end]
		if containsOpaqueSentinel(seg) {
			continue
		}
		out.WriteString(text[cursor:start])
		out.WriteString(addBlock(seg, kind))
		cursor = end
		replaced = true
	}

	if !replaced {
		return text
	}
	out.WriteString(text[cursor:])
	return out.String()
}

func trimTrailingCR(text string, start, end int) (int, int) {
	if end > start && text[end-1] == '\r' {
		end--
	}
	return start, end
}

func trimURLSpan(text string, start, end int) (int, int) {
	for end > start {
		last := text[end-1]
		if last == '.' || last == ',' || last == ';' || last == ':' || last == '!' || last == '?' {
			end--
			continue
		}
		if last == ']' && !strings.Contains(text[start:end-1], "[") {
			end--
			continue
		}
		break
	}
	return start, end
}

func trimFilePathSpan(text string, start, end int) (int, int) {
	if start < end {
		c := text[start]
		if isASCIIWhitespace(c) || c == '"' || c == '\'' || c == '(' || c == '[' {
			start++
		}
	}
	for end > start {
		last := text[end-1]
		if last == '.' || last == ',' || last == ';' || last == ':' {
			end--
			continue
		}
		break
	}
	return start, end
}

func containsOpaqueSentinel(s string) bool {
	return strings.Contains(s, preserveSentinelPrefix) || strings.Contains(s, riskSentinelPrefix)
}

func findByteSentinelRanges(text string) [][2]int {
	if strings.IndexByte(text, '\x00') == -1 {
		return nil
	}
	var ranges [][2]int
	i := 0
	for i < len(text) {
		rel := strings.IndexByte(text[i:], '\x00')
		if rel == -1 {
			break
		}
		start := i + rel
		prefixLen := 0
		switch {
		case strings.HasPrefix(text[start:], preserveSentinelPrefix):
			prefixLen = len(preserveSentinelPrefix)
		case strings.HasPrefix(text[start:], riskSentinelPrefix):
			prefixLen = len(riskSentinelPrefix)
		default:
			i = start + 1
			continue
		}
		endRel := strings.IndexByte(text[start+prefixLen:], '\x00')
		if endRel == -1 {
			break
		}
		end := start + prefixLen + endRel + 1
		ranges = append(ranges, [2]int{start, end})
		i = end
	}
	return ranges
}

func findRuneSentinelRanges(runes []rune) [][2]int {
	preservePrefix := []rune(preserveSentinelPrefix)
	riskPrefix := []rune(riskSentinelPrefix)
	minPrefixLen := min(len(preservePrefix), len(riskPrefix))
	if len(runes) < minPrefixLen+1 {
		return nil
	}
	var ranges [][2]int
	for i := 0; i <= len(runes)-minPrefixLen; i++ {
		if runes[i] != '\x00' {
			continue
		}
		prefixLen := 0
		switch {
		case hasRunePrefix(runes, i, preservePrefix):
			prefixLen = len(preservePrefix)
		case hasRunePrefix(runes, i, riskPrefix):
			prefixLen = len(riskPrefix)
		default:
			continue
		}
		end := -1
		for k := i + prefixLen; k < len(runes); k++ {
			if runes[k] == '\x00' {
				end = k + 1
				break
			}
		}
		if end == -1 {
			break
		}
		ranges = append(ranges, [2]int{i, end})
		i = end - 1
	}
	return ranges
}

func hasRunePrefix(runes []rune, offset int, prefix []rune) bool {
	if offset+len(prefix) > len(runes) {
		return false
	}
	for j := 0; j < len(prefix); j++ {
		if runes[offset+j] != prefix[j] {
			return false
		}
	}
	return true
}

func overlapsRangeList(start, end int, ranges [][2]int) bool {
	if len(ranges) == 0 {
		return false
	}
	lo, hi := 0, len(ranges)
	for lo < hi {
		mid := lo + (hi-lo)/2
		if ranges[mid][1] <= start {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	return lo < len(ranges) && ranges[lo][0] < end
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r' || b == '\f' || b == '\v'
}

func isASCIIDigit(b byte) bool {
	return b >= '0' && b <= '9'
}

func isShellEnvVarStart(text string, pos int) bool {
	if pos+3 >= len(text) || text[pos] != '$' {
		return false
	}
	first := text[pos+1]
	if !((first >= 'A' && first <= 'Z') || first == '_') {
		return false
	}
	for k := pos + 2; k <= pos+3; k++ {
		if !isShellEnvVarCont(text[k]) {
			return false
		}
	}
	return true
}

func isShellEnvVarCont(c byte) bool {
	return (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
}

func isUnclosedShellEnvVar(text string, pos int) bool {
	if !isShellEnvVarStart(text, pos) {
		return false
	}
	k := pos + 4
	for k < len(text) && isShellEnvVarCont(text[k]) {
		k++
	}
	return k >= len(text) || text[k] != '$'
}

func previewClip(s string, maxRunes int) string {
	collapsed := strings.Join(strings.Fields(s), " ")
	if maxRunes <= 0 {
		return ""
	}
	if utf8.RuneCountInString(collapsed) <= maxRunes {
		return collapsed
	}
	count := 0
	for idx := range collapsed {
		if count == maxRunes {
			return collapsed[:idx] + "..."
		}
		count++
	}
	return collapsed
}
