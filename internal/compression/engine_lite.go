package compression

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"unified2api/internal/hub/tokencount"
)

const (
	liteDefaultMaxToolLength = 2000
	liteSystemDedupPrefixLen = 200
	liteWordBoundaryWindow   = 80
	liteMinLinesForTail      = 10
	liteElisionReserve       = 32
	liteTailShare            = 0.30
	liteSingleLineMarker     = " ... [truncated] ... "
)

var reLiteMultiCRLF = regexp.MustCompile(`(?:\r\n){3,}`)

// LiteEngine implements 5 fast deterministic passes: whitespace normalization, duplicate
// system-prompt removal, optional lossy 70/30 tool-result truncation, consecutive duplicate
// message removal, and non-vision base64 image placeholder replacement.
type LiteEngine struct{}

// NewLiteEngine creates a Lite compression engine instance.
func NewLiteEngine() *LiteEngine {
	return &LiteEngine{}
}

// ID returns the canonical engine identifier for Lite.
func (e *LiteEngine) ID() EngineID {
	return EngineLite
}

// Meta returns static registry metadata for Lite.
func (e *LiteEngine) Meta() EngineMeta {
	return EngineMeta{
		ID:            EngineLite,
		Label:         "Lite",
		StackPriority: 5,
		Lossy:         false,
		CacheImpact:   CacheImpactNone,
		Description:   "Fast deterministic passes for whitespace cleanup, duplicate prompt removal, optional 70/30 tool truncation, and non-vision image placeholders.",
	}
}

// Apply runs the 5 deterministic Lite passes while preserving LiveStartIndex, cache_control,
// tool errors, current-turn tool results, and lossless tool whitespace boundaries.
func (e *LiteEngine) Apply(ctx context.Context, p *AdaptedPayload, opts ApplyOptions) (StepStats, error) {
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

	var techniques []string

	// Pass 1: collapseWhitespace
	if liteCollapseWhitespace(p, opts) {
		techniques = append(techniques, "whitespace")
	}

	// Pass 2: dedupSystemPrompt
	if liteDedupSystemPrompt(p, opts) {
		techniques = append(techniques, "system-dedup")
	}

	// Pass 3: compressToolResults (lossy opt-in only)
	if opts.Config.Lite.CompressToolResults && opts.AllowLossy {
		if liteCompressToolResults(p, opts) {
			techniques = append(techniques, "tool-compress")
		}
	}

	// Pass 4: removeRedundantContent
	if liteRemoveRedundantContent(p, opts) {
		techniques = append(techniques, "redundant-remove")
	}

	// Pass 5: replaceNonVisionImages
	if opts.Config.Lite.ReplaceNonVisionImages && opts.SupportsVision != nil && !*opts.SupportsVision {
		if liteReplaceNonVisionImages(p, opts) {
			techniques = append(techniques, "image-placeholder")
		}
	}

	stats.CompressedTokens = p.EstimateTokens()
	stats.TechniquesUsed = techniques
	return stats, nil
}

func liteCollapseWhitespace(p *AdaptedPayload, opts ApplyOptions) bool {
	applied := false

	if opts.LiveStartIndex <= 0 && !opts.PreserveSystemPrompt {
		for _, slot := range p.SystemSlots {
			if slot == nil || slot.HasCacheControl || slot.Text == "" {
				continue
			}
			next := normalizeLiteWhitespace(slot.Text)
			if next != slot.Text && len(next) <= len(slot.Text) {
				slot.Text = next
				applied = true
			}
		}
	}

	for i := range p.Messages {
		msg := &p.Messages[i]
		if msg.Dropped || msg.Index < opts.LiveStartIndex || msg.HasCacheControl {
			continue
		}
		for _, slot := range msg.Slots {
			if slot == nil || slot.HasCacheControl || slot.IsToolError || slot.Text == "" {
				continue
			}
			if opts.PreserveSystemPrompt && (slot.IsSystem || msg.Role == "system") {
				continue
			}
			// Lossless mode preserves tool whitespace verbatim.
			if !opts.AllowLossy && (slot.IsToolResult || msg.Role == "tool") {
				continue
			}
			next := normalizeLiteWhitespace(slot.Text)
			if next != slot.Text && len(next) <= len(slot.Text) {
				slot.Text = next
				applied = true
			}
		}
	}
	return applied
}

func normalizeLiteWhitespace(text string) string {
	if text == "" {
		return ""
	}

	var fenced []PreservedBlock
	work := text
	if strings.Contains(text, "```") || strings.Contains(text, "~~~") {
		seed := generateSentinelSeed()
		work = extractFencedCodeBlocks(text, func(block string) string {
			trailingNL := ""
			if strings.HasSuffix(block, "\r\n") {
				trailingNL = "\r\n"
				block = block[:len(block)-2]
			} else if strings.HasSuffix(block, "\n") {
				trailingNL = "\n"
				block = block[:len(block)-1]
			}
			sentinel := preserveSentinelPrefix + seed + "_F_" + strconv.Itoa(len(fenced)) + "\x00"
			fenced = append(fenced, PreservedBlock{
				Sentinel: sentinel,
				Kind:     "fenced_code",
				Original: block,
			})
			return sentinel + trailingNL
		})
	}

	lines := strings.Split(work, "\n")
	changed := false
	for i, line := range lines {
		hasCR := strings.HasSuffix(line, "\r")
		trimmed := line
		if hasCR {
			trimmed = line[:len(line)-1]
		}
		cleaned := strings.TrimRight(trimmed, " \t")
		if hasCR {
			cleaned += "\r"
		}
		if cleaned != line {
			lines[i] = cleaned
			changed = true
		}
	}
	out := work
	if changed {
		out = strings.Join(lines, "\n")
	}
	if strings.Contains(out, "\r\n\r\n\r\n") {
		out = reLiteMultiCRLF.ReplaceAllString(out, "\r\n\r\n")
	}
	if strings.Contains(out, "\n\n\n") {
		out = reMultiNewline.ReplaceAllString(out, "\n\n")
	}
	if len(fenced) > 0 {
		out = RestorePreserved(out, fenced)
	}
	return out
}

func liteDedupSystemPrompt(p *AdaptedPayload, opts ApplyOptions) bool {
	if opts.PreserveSystemPrompt {
		return false
	}

	seen := make(map[string]struct{})
	for _, slot := range p.SystemSlots {
		if slot == nil {
			continue
		}
		if key := systemDedupKey(slot.Text); key != "" {
			seen[key] = struct{}{}
		}
	}

	applied := false
	for i := range p.Messages {
		msg := &p.Messages[i]
		if msg.Dropped || msg.Role != "system" {
			continue
		}
		if msg.HasMedia || msg.HasThinking || msg.HasToolUse || msg.HasToolResult || len(msg.Slots) == 0 || !msgHasOnlyTextSlots(msg) {
			continue
		}
		key := systemDedupKey(joinSlotTexts(msg.Slots))
		if key == "" {
			continue
		}

		// Frozen prefix and cached system messages seed the seen set without ever being dropped.
		if msg.Index < opts.LiveStartIndex || msg.HasCacheControl || msgHasCachedSlot(msg) {
			seen[key] = struct{}{}
			continue
		}

		if _, dup := seen[key]; dup {
			p.DropMessage(i)
			applied = true
			continue
		}
		seen[key] = struct{}{}
	}

	return applied
}

func systemDedupKey(text string) string {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return ""
	}
	return firstNRunes(trimmed, liteSystemDedupPrefixLen)
}

func liteCompressToolResults(p *AdaptedPayload, opts ApplyOptions) bool {
	maxLen := opts.Config.Lite.MaxToolLength
	if maxLen <= 0 {
		maxLen = liteDefaultMaxToolLength
	}

	currentTurnStart := computeCurrentTurnStart(p)
	applied := false

	for i := range p.Messages {
		msg := &p.Messages[i]
		if msg.Dropped || msg.Index < opts.LiveStartIndex || msg.Index >= currentTurnStart || msg.HasCacheControl {
			continue
		}
		for _, slot := range msg.Slots {
			if slot == nil || slot.HasCacheControl || slot.IsToolError {
				continue
			}
			if !slot.IsToolResult && msg.Role != "tool" {
				continue
			}
			if containsOpaqueSentinel(slot.Text) {
				continue
			}
			origRunes := utf8.RuneCountInString(slot.Text)
			if origRunes <= maxLen {
				continue
			}
			truncated := truncateLiteToolText(slot.Text, maxLen)
			if truncated == slot.Text {
				continue
			}
			if utf8.RuneCountInString(truncated) >= origRunes {
				continue
			}
			if tokencount.Estimate(truncated) >= tokencount.Estimate(slot.Text) {
				continue
			}
			slot.Text = truncated
			applied = true
		}
	}

	return applied
}

func truncateLiteToolText(text string, maxLen int) string {
	runes := []rune(text)
	n := len(runes)
	if n <= maxLen || maxLen <= 0 {
		return text
	}

	// Multi-line (>10 lines): 70% head (word/line boundary backoff +/-80 runes)
	// + "\n... [N lines elided] ...\n" + 30% tail on line boundary.
	if hasMoreLinesThanRunes(runes, liteMinLinesForTail) {
		budget := maxLen - liteElisionReserve
		if budget > 20 {
			headTarget := int(math.Ceil(float64(budget) * (1.0 - liteTailShare)))
			headCut := backOffToWordBoundaryRunes(runes, headTarget, liteWordBoundaryWindow)
			if headCut > 0 && headCut < n {
				tailBudget := budget - headCut
				if tailBudget > 0 {
					tailStart := findTailLineStartRunes(runes, tailBudget)
					if tailStart > headCut && tailStart < n {
						elided := countNewlinesRunes(runes[headCut:tailStart]) + 1
						return string(runes[:headCut]) + fmt.Sprintf("\n... [%d lines elided] ...\n", elided) + string(runes[tailStart:])
					}
				}
			}
		}
	}

	// Single-line (or fallback when tail line exceeds tail budget): 70/30 head+tail.
	markerRunes := utf8.RuneCountInString(liteSingleLineMarker)
	budget := maxLen - markerRunes
	if budget > 20 {
		headTarget := int(math.Ceil(float64(budget) * (1.0 - liteTailShare)))
		headCut := backOffToWordBoundaryRunes(runes, headTarget, liteWordBoundaryWindow)
		if headCut > 0 && headCut < n {
			tailBudget := budget - headCut
			if tailBudget > 0 && tailBudget < n-headCut {
				tailTarget := n - tailBudget
				tailStart := advanceToWordBoundaryRunes(runes, tailTarget, liteWordBoundaryWindow)
				if tailStart > headCut && tailStart < n {
					return string(runes[:headCut]) + liteSingleLineMarker + string(runes[tailStart:])
				}
			}
		}
	}

	cut := backOffToWordBoundaryRunes(runes, maxLen, liteWordBoundaryWindow)
	if cut <= 0 || cut >= n {
		cut = min(maxLen, n-1)
	}
	return string(runes[:cut]) + "\n...[truncated]"
}

func hasMoreLinesThanRunes(runes []rune, lineCount int) bool {
	found := 0
	for _, r := range runes {
		if r == '\n' {
			found++
			if found >= lineCount {
				return true
			}
		}
	}
	return false
}

func countNewlinesRunes(runes []rune) int {
	count := 0
	for _, r := range runes {
		if r == '\n' {
			count++
		}
	}
	return count
}

func backOffToWordBoundaryRunes(runes []rune, cutIdx, window int) int {
	n := len(runes)
	if cutIdx <= 0 {
		return 0
	}
	if cutIdx >= n {
		return n
	}
	if unicode.IsSpace(runes[cutIdx-1]) || unicode.IsSpace(runes[cutIdx]) {
		return cutIdx
	}

	start := max(0, cutIdx-window)
	for i := cutIdx; i > start; i-- {
		if unicode.IsSpace(runes[i-1]) {
			return i - 1
		}
	}

	end := min(n, cutIdx+window)
	for i := cutIdx; i < end; i++ {
		if unicode.IsSpace(runes[i]) {
			return i
		}
	}
	return cutIdx
}

func advanceToWordBoundaryRunes(runes []rune, cutIdx, window int) int {
	n := len(runes)
	if cutIdx <= 0 {
		return 0
	}
	if cutIdx >= n {
		return n
	}
	if unicode.IsSpace(runes[cutIdx-1]) {
		return cutIdx
	}
	end := min(n, cutIdx+window)
	for i := cutIdx; i < end; i++ {
		if unicode.IsSpace(runes[i]) && i+1 < n {
			return i + 1
		}
	}
	return cutIdx
}

func findTailLineStartRunes(runes []rune, tailBudget int) int {
	n := len(runes)
	if tailBudget <= 0 || tailBudget >= n {
		return -1
	}
	start := n - tailBudget
	for i := start; i < n; i++ {
		if runes[i] == '\n' {
			if i+1 < n {
				return i + 1
			}
			return -1
		}
	}
	return -1
}

func liteRemoveRedundantContent(p *AdaptedPayload, opts ApplyOptions) bool {
	currentTurnStart := computeCurrentTurnStart(p)
	applied := false
	prevIdx := -1
	prevRespIdx := -1

	for i := range p.Messages {
		msg := &p.Messages[i]
		if msg.Dropped {
			continue
		}

		canDrop := msg.Index >= opts.LiveStartIndex &&
			msg.Index < currentTurnStart &&
			msg.Role != "tool" &&
			msg.Role != "system" &&
			!msg.HasCacheControl &&
			!msgHasCachedSlot(msg) &&
			!msg.HasToolUse &&
			!msg.HasToolResult &&
			!msg.HasThinking &&
			!msg.HasMedia &&
			msgHasOnlyTextSlots(msg)

		if canDrop && prevIdx >= 0 {
			prev := &p.Messages[prevIdx]
			adjacentWire := p.Protocol != ProtocolOpenAIResponses || msg.responsesIdx == prevRespIdx+1
			if adjacentWire &&
				prev.Role == msg.Role &&
				prev.OrigRole == msg.OrigRole &&
				!prev.HasToolUse &&
				!prev.HasToolResult &&
				!prev.HasThinking &&
				!prev.HasMedia &&
				msgHasOnlyTextSlots(prev) &&
				canonicalSlotsEqual(prev.Slots, msg.Slots) {
				p.DropMessage(i)
				prevRespIdx = msg.responsesIdx
				applied = true
				continue
			}
		}

		prevIdx = i
		prevRespIdx = msg.responsesIdx
	}

	return applied
}

func liteReplaceNonVisionImages(p *AdaptedPayload, opts ApplyOptions) bool {
	applied := false
	for i := range p.Messages {
		msg := &p.Messages[i]
		if msg.Dropped || msg.Index < opts.LiveStartIndex || msg.HasCacheControl || msg.rawMsg == nil {
			continue
		}
		if opts.PreserveSystemPrompt && msg.Role == "system" {
			continue
		}

		msgChanged := false
		stillHasMedia := false

		if parts, ok := msg.rawMsg["content"].([]any); ok && len(parts) > 0 {
			changed, hasMedia := replaceNonVisionImageSlice(parts, p.Protocol, msg.Role)
			if changed {
				msgChanged = true
				applied = true
			}
			if hasMedia {
				stillHasMedia = true
			}
		}

		// Also inspect OpenAI Responses array tool outputs (output: []any) unless marked error.
		if p.Protocol == ProtocolOpenAIResponses && msg.Role == "tool" {
			if outParts, ok := msg.rawMsg["output"].([]any); ok && len(outParts) > 0 {
				isErr := boolField(msg.rawMsg, "is_error") || strings.EqualFold(stringField(msg.rawMsg, "status"), "error")
				if isErr {
					if sliceHasMediaBlock(outParts) {
						stillHasMedia = true
					}
				} else {
					changed, hasMedia := replaceNonVisionImageSlice(outParts, p.Protocol, msg.Role)
					if changed {
						msgChanged = true
						applied = true
					}
					if hasMedia {
						stillHasMedia = true
					}
				}
			}
		}

		if msgChanged {
			msg.HasMedia = stillHasMedia
		}
	}
	return applied
}

func replaceNonVisionImageSlice(parts []any, protocol Protocol, role string) (changed bool, stillHasMedia bool) {
	for j, rawPart := range parts {
		part, ok := rawPart.(map[string]any)
		if !ok {
			continue
		}
		if hasCacheControl(part) {
			if isMediaBlock(part) || toolResultSubPartsHaveMedia(part) {
				stillHasMedia = true
			}
			continue
		}
		if format, isImg := extractBase64ImageFormat(part); isImg {
			parts[j] = makeImagePlaceholderBlock(protocol, role, format)
			changed = true
			continue
		}
		if stringField(part, "type") == "tool_result" {
			subParts, ok := part["content"].([]any)
			if !ok {
				continue
			}
			if boolField(part, "is_error") {
				if sliceHasMediaBlock(subParts) {
					stillHasMedia = true
				}
				continue
			}
			for k, rawSub := range subParts {
				sub, ok := rawSub.(map[string]any)
				if !ok {
					continue
				}
				if hasCacheControl(sub) {
					if isMediaBlock(sub) {
						stillHasMedia = true
					}
					continue
				}
				if format, isImg := extractBase64ImageFormat(sub); isImg {
					subParts[k] = map[string]any{
						"type": "text",
						"text": "[image: " + format + "]",
					}
					changed = true
				} else if isMediaBlock(sub) {
					stillHasMedia = true
				}
			}
			continue
		}
		if isMediaBlock(part) {
			stillHasMedia = true
		}
	}
	return changed, stillHasMedia
}

func sliceHasMediaBlock(parts []any) bool {
	for _, raw := range parts {
		if m, ok := raw.(map[string]any); ok && isMediaBlock(m) {
			return true
		}
	}
	return false
}

func toolResultSubPartsHaveMedia(part map[string]any) bool {
	if stringField(part, "type") != "tool_result" {
		return false
	}
	subParts, ok := part["content"].([]any)
	return ok && sliceHasMediaBlock(subParts)
}

func extractBase64ImageFormat(part map[string]any) (string, bool) {
	partType := stringField(part, "type")

	switch partType {
	case "image_url", "input_image":
		var rawURL string
		switch v := part["image_url"].(type) {
		case string:
			rawURL = v
		case map[string]any:
			rawURL = stringField(v, "url")
		}
		if rawURL == "" {
			rawURL = stringField(part, "url")
		}
		return parseDataImageFormat(rawURL)

	case "image":
		if src, ok := part["source"].(map[string]any); ok {
			if strings.EqualFold(stringField(src, "type"), "base64") {
				mt := strings.ToLower(strings.TrimSpace(stringField(src, "media_type")))
				if strings.HasPrefix(mt, "image/") {
					return sanitizeImageFormat(strings.TrimPrefix(mt, "image/")), true
				}
				return "unknown", true
			}
		}
		if rawURL := stringField(part, "url"); rawURL != "" {
			return parseDataImageFormat(rawURL)
		}
	}

	return "", false
}

func parseDataImageFormat(rawURL string) (string, bool) {
	trimmed := strings.TrimSpace(rawURL)
	lower := strings.ToLower(trimmed)
	if !strings.HasPrefix(lower, "data:image/") {
		return "", false
	}
	rest := lower[len("data:image/"):]
	commaIdx := strings.IndexByte(rest, ',')
	header := rest
	if commaIdx != -1 {
		header = rest[:commaIdx]
	}
	if !strings.Contains(header, ";base64") {
		return "", false
	}
	semiIdx := strings.IndexByte(header, ';')
	fmtPart := header
	if semiIdx != -1 {
		fmtPart = header[:semiIdx]
	}
	return sanitizeImageFormat(fmtPart), true
}

func sanitizeImageFormat(raw string) string {
	cleaned := strings.TrimSpace(strings.ToLower(raw))
	if cleaned == "" || len(cleaned) > 16 {
		return "unknown"
	}
	for i := 0; i < len(cleaned); i++ {
		c := cleaned[i]
		if !((c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '+' || c == '-' || c == '.') {
			return "unknown"
		}
	}
	return cleaned
}

func makeImagePlaceholderBlock(protocol Protocol, role, format string) map[string]any {
	blockType := "text"
	if protocol == ProtocolOpenAIResponses {
		if role == "assistant" {
			blockType = "output_text"
		} else {
			blockType = "input_text"
		}
	}
	return map[string]any{
		"type": blockType,
		"text": "[image: " + format + "]",
	}
}

// computeCurrentTurnStart returns the message slice index where the active current turn begins.
// Messages strictly before this index belong to completed historical turns; messages at or after
// this index are protected from destructive history compaction.
func computeCurrentTurnStart(p *AdaptedPayload) int {
	if p == nil || len(p.Messages) == 0 {
		return 0
	}

	if p.Protocol == ProtocolOpenAIResponses && len(p.responsesOrigItems) > 0 {
		if start, ok := computeResponsesCurrentTurnStart(p); ok {
			return start
		}
	}

	messages := p.Messages
	n := len(messages)

	lastAssistant := -1
	for i := n - 1; i >= 0; i-- {
		if !messages[i].Dropped && messages[i].Role == "assistant" {
			lastAssistant = i
			break
		}
	}

	trailingToolStart := n
	for i := n - 1; i >= 0; i-- {
		if messages[i].Dropped {
			continue
		}
		if isPureToolOutputMessage(messages[i]) {
			trailingToolStart = i
			continue
		}
		break
	}

	if lastAssistant >= 0 {
		return min(lastAssistant+1, trailingToolStart)
	}
	if trailingToolStart < n {
		return trailingToolStart
	}

	for i := n - 1; i >= 0; i-- {
		if !messages[i].Dropped && messages[i].Role == "user" {
			return i
		}
	}
	return n
}

func computeResponsesCurrentTurnStart(p *AdaptedPayload) (int, bool) {
	lastModelRawIdx := -1
	for idx := len(p.responsesOrigItems) - 1; idx >= 0; idx-- {
		item, ok := p.responsesOrigItems[idx].(map[string]any)
		if !ok {
			continue
		}
		itemType := stringField(item, "type")
		if itemType == "" && item["role"] != nil {
			itemType = "message"
		}
		if isResponsesModelTurnBoundary(itemType, item) {
			lastModelRawIdx = idx
			break
		}
	}
	if lastModelRawIdx < 0 {
		return 0, false
	}
	for i := range p.Messages {
		if !p.Messages[i].Dropped && p.Messages[i].responsesIdx > lastModelRawIdx {
			return i, true
		}
	}
	return len(p.Messages), true
}

func isResponsesModelTurnBoundary(itemType string, item map[string]any) bool {
	if _, isCall := responsesCallToOutputType[itemType]; isCall {
		return true
	}
	if itemType == "reasoning" {
		return true
	}
	if itemType == "message" && normalizeRole(stringField(item, "role")) == "assistant" {
		return true
	}
	return false
}

func isPureToolOutputMessage(msg AdaptedMessage) bool {
	if msg.Role == "tool" {
		return true
	}
	if msg.ResponseItemType != "" && msg.ResponseItemType != "message" {
		return true
	}
	return msg.HasToolResult && !hasNonToolResultSlot(msg)
}

func msgHasCachedSlot(msg *AdaptedMessage) bool {
	if msg == nil {
		return false
	}
	for _, s := range msg.Slots {
		if s != nil && s.HasCacheControl {
			return true
		}
	}
	return false
}

func msgHasOnlyTextSlots(msg *AdaptedMessage) bool {
	if msg == nil || len(msg.Slots) == 0 {
		return false
	}
	if msg.rawMsg == nil {
		return true
	}
	if hasNonEmptySlice(msg.rawMsg, "tool_calls") {
		return false
	}
	switch content := msg.rawMsg["content"].(type) {
	case string:
		return len(msg.Slots) == 1
	case []any:
		if len(content) == 0 || len(content) != len(msg.Slots) {
			return false
		}
		for _, rawPart := range content {
			part, ok := rawPart.(map[string]any)
			if !ok {
				return false
			}
			partType := stringField(part, "type")
			if partType != "text" && partType != "input_text" && partType != "output_text" {
				return false
			}
			if _, ok := part["text"].(string); !ok {
				return false
			}
			if hasProtectedSignatureOrThought(part) || isMediaBlock(part) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func canonicalSlotsEqual(a, b []*TextSlot) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] == nil || b[i] == nil || a[i].Text != b[i].Text {
			return false
		}
	}
	return true
}

func firstNRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || s == "" {
		return ""
	}
	count := 0
	for i := range s {
		if count == maxRunes {
			return s[:i]
		}
		count++
	}
	return s
}
