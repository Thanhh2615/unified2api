package freekit

import (
	"fmt"
	"unicode/utf8"
)

// DefaultToolOutputLimit is the maximum size of one tool result kept in the
// request history. Larger payloads make strict upstreams reject the request and
// make every provider pay for tokens the model cannot use.
const DefaultToolOutputLimit = 64 << 10

// TruncateToolOutput shortens s to at most limit bytes, keeping the head and
// the tail and replacing the middle with a marker that reports the original
// size. The marker is part of the budget, so the result never exceeds limit.
func TruncateToolOutput(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	marker := fmt.Sprintf("\n\n[...truncated: original %d bytes, middle omitted...]\n\n", len(s))
	budget := limit - len(marker)
	if budget < 2 {
		// Degenerate limit: keep a head slice that cannot split a rune.
		end := limit
		for end > 0 && !utf8.RuneStart(s[end]) {
			end--
		}
		return s[:end]
	}
	headLen := budget * 6 / 10
	for headLen > 0 && !utf8.RuneStart(s[headLen]) {
		headLen--
	}
	tailStart := len(s) - (budget - headLen)
	for tailStart < len(s) && !utf8.RuneStart(s[tailStart]) {
		tailStart++
	}
	return s[:headLen] + marker + s[tailStart:]
}

// TruncateToolMessages applies TruncateToolOutput to every tool-role message.
// Only tool output is bounded: user and assistant text is the prompt itself and
// must reach the model intact.
func TruncateToolMessages(messages []ChatMessage, limit int) {
	if limit <= 0 {
		limit = DefaultToolOutputLimit
	}
	for i := range messages {
		if messages[i].Role != "tool" {
			continue
		}
		messages[i].Content = truncateMessageContent(messages[i].Content, limit)
	}
}

func truncateMessageContent(content MessageContent, limit int) MessageContent {
	if text, ok := content.TextValue(); ok {
		trimmed := TruncateToolOutput(text, limit)
		if trimmed == text {
			return content
		}
		return TextContent(trimmed)
	}
	parts := content.PartsValue()
	changed := false
	for i := range parts {
		if parts[i].Type != "text" {
			continue
		}
		trimmed := TruncateToolOutput(parts[i].Text, limit)
		if trimmed != parts[i].Text {
			parts[i].Text = trimmed
			changed = true
		}
	}
	if !changed {
		return content
	}
	return PartsContent(parts...)
}
