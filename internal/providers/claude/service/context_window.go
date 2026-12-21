package service

import (
	"fmt"
	"unicode/utf8"
)

const claudeContextAttachmentMaxBytes = 150_000

const claudeContextMarkerReserve = 128

// claudeContextWindow keeps a bounded head and tail for oversized Claude context attachments.
// latestLen lets the tail budget grow so the pending user turn stays intact when feasible.
func claudeContextWindow(text string, latestLen int) string {
	maxBytes := claudeContextAttachmentMaxBytes
	if len(text) <= maxBytes {
		return text
	}
	headBudget := (maxBytes - claudeContextMarkerReserve) * 40 / 100
	tailBudget := maxBytes - claudeContextMarkerReserve - headBudget
	if latestLen > tailBudget {
		if latestLen+claudeContextMarkerReserve <= maxBytes {
			tailBudget = latestLen
			headBudget = maxBytes - claudeContextMarkerReserve - tailBudget
		} else {
			tailBudget = maxBytes - claudeContextMarkerReserve
			headBudget = 0
		}
	}
	head := claudeContextUTF8Prefix(text, headBudget)
	tail := claudeContextUTF8Suffix(text, tailBudget)
	omitted := len(text) - len(head) - len(tail)
	if omitted <= 0 {
		return text
	}
	marker := fmt.Sprintf("\n\n[... %d bytes of earlier conversation omitted ...]\n\n", omitted)
	for len(head)+len(marker)+len(tail) > maxBytes && len(head) > 0 {
		overflow := len(head) + len(marker) + len(tail) - maxBytes
		head = claudeContextUTF8Prefix(head, len(head)-overflow)
	}
	for len(head)+len(marker)+len(tail) > maxBytes && len(tail) > 0 {
		overflow := len(head) + len(marker) + len(tail) - maxBytes
		tail = claudeContextUTF8Suffix(tail, len(tail)-overflow)
	}
	return head + marker + tail
}

func claudeContextUTF8Prefix(text string, max int) string {
	if max <= 0 {
		return ""
	}
	if max >= len(text) {
		return text
	}
	end := max
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end]
}

func claudeContextUTF8Suffix(text string, max int) string {
	if max <= 0 {
		return ""
	}
	if max >= len(text) {
		return text
	}
	start := len(text) - max
	for start < len(text) && !utf8.RuneStart(text[start]) {
		start++
	}
	return text[start:]
}
