package protocol

import (
	"regexp"
	"strings"

	"unified2api/internal/providers/opencode/jsonutil"
)

const compressionMarkerPrefix = "[COMPRESSED:"

var (
	compressionMarkerExactRe   = regexp.MustCompile(`^\[COMPRESSED:[A-Za-z0-9_-]+(?::[A-Za-z0-9_-]+)+\]$`)
	compressionMarkerInlineRe  = regexp.MustCompile(`\[COMPRESSED:[A-Za-z0-9_-]+(?::[A-Za-z0-9_-]+)+\][ \t]*(?:\r?\n)?`)
	leadingCompressionMarkerRe = regexp.MustCompile(`^(?:[ \t\r\n]*\[COMPRESSED:[A-Za-z0-9_-]+(?::[A-Za-z0-9_-]+)+\][ \t]*(?:\r?\n)?)+`)
)

// StripCompressionMarkers removes synthetic context-compression markers such as
// "[COMPRESSED:aging:fullSummary]" anywhere in text.
func StripCompressionMarkers(text string) string {
	if !strings.Contains(text, compressionMarkerPrefix) {
		return text
	}
	return compressionMarkerInlineRe.ReplaceAllString(text, "")
}

// StripLeadingCompressionMarkers removes synthetic context-compression markers
// only when they appear at the beginning of text, preserving mid-text mentions
// in tool outputs or historical user messages.
func StripLeadingCompressionMarkers(text string) string {
	if !strings.Contains(text, compressionMarkerPrefix) {
		return text
	}
	return leadingCompressionMarkerRe.ReplaceAllString(text, "")
}

func sanitizeCompressionMarkers(proto Protocol, payload map[string]any) {
	if payload == nil {
		return
	}
	switch proto {
	case Chat:
		sanitizeChatCompressionMarkers(payload)
	case Anthropic:
		sanitizeAnthropicCompressionMarkers(payload)
	case Responses:
		sanitizeResponsesCompressionMarkers(payload)
	}
}

func sanitizeChatCompressionMarkers(payload map[string]any) {
	messages, ok := payload["messages"].([]any)
	if !ok || len(messages) == 0 {
		return
	}
	lastUserIdx := -1
	for i, raw := range messages {
		if msg, ok := raw.(map[string]any); ok && jsonutil.StringAt(msg, "role") == "user" {
			lastUserIdx = i
		}
	}
	for i, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		switch jsonutil.StringAt(msg, "role") {
		case "assistant":
			hasTools := len(jsonutil.SliceAt(msg, "tool_calls")) > 0
			sanitizeChatContentField(msg, "content", StripCompressionMarkers, hasTools)
			if s, ok := msg["reasoning_content"].(string); ok {
				if cleaned := StripCompressionMarkers(s); cleaned != s {
					msg["reasoning_content"] = cleaned
				}
			}
			if s, ok := msg["reasoning"].(string); ok {
				if cleaned := StripCompressionMarkers(s); cleaned != s {
					msg["reasoning"] = cleaned
				}
			}
		case "tool":
			sanitizeChatContentField(msg, "content", StripLeadingCompressionMarkers, false)
		case "user":
			if i == lastUserIdx {
				continue
			}
			sanitizeChatContentField(msg, "content", StripLeadingCompressionMarkers, false)
		}
	}
}

func sanitizeChatContentField(container map[string]any, field string, strip func(string) string, dropEmptyParts bool) {
	val, exists := container[field]
	if !exists || val == nil {
		return
	}
	switch typed := val.(type) {
	case string:
		if cleaned := strip(typed); cleaned != typed {
			container[field] = cleaned
		}
	case []any:
		cleaned, changed := sanitizeTextPartSlice(typed, strip, dropEmptyParts)
		if changed {
			if dropEmptyParts && len(cleaned) == 0 {
				container[field] = ""
			} else {
				container[field] = cleaned
			}
		}
	}
}

func sanitizeAnthropicCompressionMarkers(payload map[string]any) {
	messages, ok := payload["messages"].([]any)
	if !ok || len(messages) == 0 {
		return
	}
	lastUserTextIdx := -1
	for i, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok || jsonutil.StringAt(msg, "role") != "user" {
			continue
		}
		if anthropicMessageHasUserContent(msg["content"]) {
			lastUserTextIdx = i
		}
	}
	keptMessages := make([]any, 0, len(messages))
	droppedAssistant := false
	for i, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok {
			keptMessages = append(keptMessages, raw)
			continue
		}
		switch jsonutil.StringAt(msg, "role") {
		case "assistant":
			if emptied := sanitizeAnthropicAssistantContent(msg); emptied && len(messages) > 1 {
				droppedAssistant = true
				continue
			}
		case "user":
			sanitizeAnthropicUserContent(msg, i == lastUserTextIdx)
		}
		keptMessages = append(keptMessages, msg)
	}
	if droppedAssistant && len(keptMessages) > 0 {
		payload["messages"] = keptMessages
	}
}

func anthropicMessageHasUserContent(content any) bool {
	switch typed := content.(type) {
	case string:
		return true
	case []any:
		for _, raw := range typed {
			block, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			if jsonutil.StringAt(block, "type") != "tool_result" {
				return true
			}
		}
	}
	return false
}

func sanitizeAnthropicAssistantContent(msg map[string]any) bool {
	switch typed := msg["content"].(type) {
	case string:
		if cleaned := StripCompressionMarkers(typed); cleaned != typed {
			msg["content"] = cleaned
			return cleaned == ""
		}
	case []any:
		kept := make([]any, 0, len(typed))
		changed := false
		for _, raw := range typed {
			block, ok := raw.(map[string]any)
			if !ok {
				kept = append(kept, raw)
				continue
			}
			switch jsonutil.StringAt(block, "type") {
			case "text":
				orig, ok := block["text"].(string)
				if !ok {
					kept = append(kept, block)
					continue
				}
				cleaned := StripCompressionMarkers(orig)
				if cleaned != orig {
					changed = true
					block["text"] = cleaned
					if cleaned == "" {
						continue
					}
				}
				kept = append(kept, block)
			case "thinking":
				if orig, ok := block["thinking"].(string); ok {
					if cleaned := StripCompressionMarkers(orig); cleaned != orig {
						changed = true
						block["thinking"] = cleaned
					}
				}
				kept = append(kept, block)
			default:
				kept = append(kept, block)
			}
		}
		if changed {
			msg["content"] = kept
			return len(kept) == 0
		}
	}
	return false
}

func sanitizeAnthropicUserContent(msg map[string]any, preserveUserText bool) {
	switch typed := msg["content"].(type) {
	case string:
		if preserveUserText {
			return
		}
		if cleaned := StripLeadingCompressionMarkers(typed); cleaned != typed {
			msg["content"] = cleaned
		}
	case []any:
		for _, raw := range typed {
			block, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			switch jsonutil.StringAt(block, "type") {
			case "tool_result":
				sanitizeChatContentField(block, "content", StripLeadingCompressionMarkers, false)
			case "text":
				if preserveUserText {
					continue
				}
				if orig, ok := block["text"].(string); ok {
					if cleaned := StripLeadingCompressionMarkers(orig); cleaned != orig {
						block["text"] = cleaned
					}
				}
			}
		}
	}
}

func sanitizeResponsesCompressionMarkers(payload map[string]any) {
	items, ok := payload["input"].([]any)
	if !ok || len(items) == 0 {
		return
	}
	lastUserIdx := -1
	for i, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		itemType := jsonutil.StringAt(item, "type")
		if (itemType == "message" || itemType == "") && jsonutil.StringAt(item, "role") == "user" {
			lastUserIdx = i
		}
	}
	keptItems := make([]any, 0, len(items))
	droppedAssistant := false
	for i, raw := range items {
		item, ok := raw.(map[string]any)
		if !ok {
			keptItems = append(keptItems, raw)
			continue
		}
		switch jsonutil.StringAt(item, "type") {
		case "function_call_output":
			sanitizeChatContentField(item, "output", StripLeadingCompressionMarkers, false)
			keptItems = append(keptItems, item)
		case "reasoning":
			if summary, ok := item["summary"].([]any); ok {
				for _, rawSum := range summary {
					sumMap, ok := rawSum.(map[string]any)
					if !ok {
						continue
					}
					if orig, ok := sumMap["text"].(string); ok {
						if cleaned := StripCompressionMarkers(orig); cleaned != orig {
							sumMap["text"] = cleaned
						}
					}
				}
			}
			keptItems = append(keptItems, item)
		case "message", "":
			role := jsonutil.StringAt(item, "role")
			if role == "assistant" {
				if emptied := sanitizeResponsesAssistantMessage(item); emptied && len(items) > 1 {
					droppedAssistant = true
					continue
				}
			} else if role == "user" && i != lastUserIdx {
				sanitizeChatContentField(item, "content", StripLeadingCompressionMarkers, false)
			}
			keptItems = append(keptItems, item)
		default:
			keptItems = append(keptItems, item)
		}
	}
	if droppedAssistant && len(keptItems) > 0 {
		payload["input"] = keptItems
	}
}

func sanitizeResponsesAssistantMessage(item map[string]any) bool {
	switch typed := item["content"].(type) {
	case string:
		cleaned := StripCompressionMarkers(typed)
		if cleaned != typed {
			item["content"] = cleaned
			return cleaned == ""
		}
	case []any:
		cleaned, changed := sanitizeTextPartSlice(typed, StripCompressionMarkers, true)
		if changed {
			item["content"] = cleaned
			return len(cleaned) == 0
		}
	}
	return false
}

func sanitizeTextPartSlice(parts []any, strip func(string) string, dropEmpty bool) ([]any, bool) {
	kept := make([]any, 0, len(parts))
	changed := false
	for _, raw := range parts {
		part, ok := raw.(map[string]any)
		if !ok {
			kept = append(kept, raw)
			continue
		}
		partType := jsonutil.StringAt(part, "type")
		if partType != "text" && partType != "output_text" && partType != "input_text" {
			kept = append(kept, part)
			continue
		}
		orig, ok := part["text"].(string)
		if !ok {
			kept = append(kept, part)
			continue
		}
		cleaned := strip(orig)
		if cleaned != orig {
			changed = true
			part["text"] = cleaned
			if cleaned == "" && dropEmpty {
				continue
			}
		}
		kept = append(kept, part)
	}
	if !changed {
		return parts, false
	}
	return kept, true
}
