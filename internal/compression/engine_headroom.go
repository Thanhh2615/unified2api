package compression

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"

	"unified2api/internal/hub/tokencount"
)

const headroomDefaultMinRows = 8

var reHeadroomJSONFence = regexp.MustCompile("(?s)```[jJ][sS][oO][nN][ \t]*\r?\n(.*?)\r?\n```")

// HeadroomEngine implements pure-Go lossless columnar tabular compaction (SmartCrusher)
// of homogeneous flat JSON object arrays inside raw JSON text or ```json fenced blocks.
type HeadroomEngine struct{}

// NewHeadroomEngine creates a Headroom tabular compaction engine instance.
func NewHeadroomEngine() *HeadroomEngine {
	return &HeadroomEngine{}
}

// ID returns the canonical engine identifier for Headroom.
func (e *HeadroomEngine) ID() EngineID {
	return EngineHeadroom
}

// Meta returns static registry metadata for Headroom.
func (e *HeadroomEngine) Meta() EngineMeta {
	return EngineMeta{
		ID:            EngineHeadroom,
		Label:         "Headroom",
		StackPriority: 15,
		Lossy:         false,
		CacheImpact:   CacheImpactLow,
		Description:   "Lossless columnar tabular compaction converting homogeneous JSON object arrays into compact tab-separated tables.",
	}
}

// Apply compacts eligible homogeneous JSON object arrays across non-system, non-developer,
// uncached, non-error message slots at or after LiveStartIndex when strictly shorter in tokens.
func (e *HeadroomEngine) Apply(ctx context.Context, p *AdaptedPayload, opts ApplyOptions) (StepStats, error) {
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

	minRows := opts.Config.Headroom.MinRows
	if minRows <= 0 {
		minRows = headroomDefaultMinRows
	}

	compactedTables := 0
	for i := range p.Messages {
		if ctx != nil && ctx.Err() != nil {
			return stats, ctx.Err()
		}
		msg := &p.Messages[i]
		if msg.Dropped || msg.HasCacheControl || msg.Index < opts.LiveStartIndex {
			continue
		}
		// Never mutate system or developer messages (9router#2132).
		if msg.Role == "system" || msg.OrigRole == "developer" {
			continue
		}
		for _, slot := range msg.Slots {
			if slot == nil || slot.IsSystem || slot.OrigRole == "developer" || slot.HasCacheControl || slot.IsToolError {
				continue
			}
			if slot.Text == "" || containsOpaqueSentinel(slot.Text) {
				continue
			}
			next, count := crushHeadroomText(slot.Text, minRows)
			if count > 0 && next != slot.Text && tokencount.Estimate(next) < tokencount.Estimate(slot.Text) {
				slot.Text = next
				compactedTables += count
			}
		}
	}

	stats.CompressedTokens = p.EstimateTokens()
	if compactedTables > 0 {
		stats.TechniquesUsed = []string{"headroom-tabular"}
		stats.RulesApplied = []string{fmt.Sprintf("compacted-%d-tables", compactedTables)}
	}
	return stats, nil
}

func crushHeadroomText(text string, minRows int) (string, int) {
	// 1. Try whole slot as a raw JSON array first.
	trimmed := strings.TrimSpace(text)
	if strings.HasPrefix(trimmed, "[") && strings.HasSuffix(trimmed, "]") {
		if tabular, ok := compactJSONArrayToTabular(trimmed, minRows); ok {
			if tokencount.Estimate(tabular) < tokencount.Estimate(text) {
				return tabular, 1
			}
		}
	}

	// 2. Scan ```json fenced blocks inside surrounding prose.
	if !strings.Contains(strings.ToLower(text), "```json") {
		return text, 0
	}

	matches := reHeadroomJSONFence.FindAllStringSubmatchIndex(text, -1)
	if len(matches) == 0 {
		return text, 0
	}

	var out strings.Builder
	out.Grow(len(text))
	cursor := 0
	count := 0

	for _, loc := range matches {
		fullStart, fullEnd := loc[0], loc[1]
		innerStart, innerEnd := loc[2], loc[3]
		if fullStart < cursor {
			continue
		}
		fullMatch := text[fullStart:fullEnd]
		inner := strings.TrimSpace(text[innerStart:innerEnd])

		tabular, ok := compactJSONArrayToTabular(inner, minRows)
		if !ok {
			continue
		}
		fenced := "```tsv\n" + tabular + "\n```"
		if tokencount.Estimate(fenced) >= tokencount.Estimate(fullMatch) {
			continue
		}

		out.WriteString(text[cursor:fullStart])
		out.WriteString(fenced)
		cursor = fullEnd
		count++
	}

	if count == 0 {
		return text, 0
	}
	out.WriteString(text[cursor:])
	return out.String(), count
}

func compactJSONArrayToTabular(jsonStr string, minRows int) (string, bool) {
	if minRows <= 0 {
		minRows = headroomDefaultMinRows
	}
	trimmed := strings.TrimSpace(jsonStr)
	if len(trimmed) < 2 || trimmed[0] != '[' || trimmed[len(trimmed)-1] != ']' {
		return "", false
	}

	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.UseNumber()
	var arr []any
	if err := dec.Decode(&arr); err != nil {
		return "", false
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return "", false
	}
	if len(arr) < minRows {
		return "", false
	}

	rows := make([]map[string]any, len(arr))
	for i, elem := range arr {
		obj, ok := elem.(map[string]any)
		if !ok || len(obj) == 0 {
			return "", false
		}
		rows[i] = obj
	}

	// Verify consistent key set across all rows and flat/scalar-compatible values.
	keys := make([]string, 0, len(rows[0]))
	for k := range rows[0] {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, row := range rows {
		if len(row) != len(keys) {
			return "", false
		}
		for _, k := range keys {
			val, exists := row[k]
			if !exists {
				return "", false
			}
			if !isHeadroomScalarValue(val) {
				return "", false
			}
		}
	}

	var b strings.Builder
	b.Grow(len(trimmed) / 2)
	fmt.Fprintf(&b, "[%d rows]\n", len(rows))

	for idx, k := range keys {
		if idx > 0 {
			b.WriteByte('\t')
		}
		b.WriteString(escapeHeadroomCell(k))
	}

	for _, row := range rows {
		b.WriteByte('\n')
		for idx, k := range keys {
			if idx > 0 {
				b.WriteByte('\t')
			}
			b.WriteString(formatHeadroomScalar(row[k]))
		}
	}

	out := b.String()
	if tokencount.Estimate(out) >= tokencount.Estimate(trimmed) {
		return "", false
	}
	return out, true
}

func isHeadroomScalarValue(v any) bool {
	switch v.(type) {
	case nil, bool, json.Number, string:
		return true
	default:
		return false
	}
}

func formatHeadroomScalar(v any) string {
	switch val := v.(type) {
	case nil:
		return "null"
	case bool:
		if val {
			return "true"
		}
		return "false"
	case json.Number:
		return val.String()
	case string:
		return escapeHeadroomCell(val)
	default:
		return ""
	}
}

func escapeHeadroomCell(s string) string {
	if !strings.ContainsAny(s, "\t\n\r") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\t':
			b.WriteString(`\t`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		default:
			b.WriteByte(s[i])
		}
	}
	return b.String()
}
