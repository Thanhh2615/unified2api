package compression

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"reflect"
	"regexp"
	"strings"

	"unified2api/internal/hub/tokencount"
)

var shellToolNameRe = regexp.MustCompile(`(?i)(?:^|[^a-z0-9])(bash|shell|terminal|run_command|execute_command|exec|command)(?:[^a-z0-9]|$)`)

var responsesCallToOutputType = map[string]string{
	"function_call":    "function_call_output",
	"custom_tool_call": "custom_tool_call_output",
	"local_shell_call": "local_shell_call_output",
	"apply_patch_call": "apply_patch_call_output",
}

var responsesOutputTypes = map[string]struct{}{
	"function_call_output":    {},
	"custom_tool_call_output": {},
	"local_shell_call_output": {},
	"apply_patch_call_output": {},
}

var mediaBlockTypes = map[string]struct{}{
	"image":       {},
	"document":    {},
	"image_url":   {},
	"input_audio": {},
	"audio_url":   {},
	"file":        {},
	"input_image": {},
	"input_file":  {},
}

var mediaBlockKeys = []string{
	"image",
	"document",
	"image_url",
	"input_audio",
	"audio_url",
	"file",
	"input_image",
	"input_file",
	"inlineData",
	"inline_data",
	"fileData",
	"file_data",
}

// ToolMeta captures normalized tool-call metadata correlated by call ID across protocols.
type ToolMeta struct {
	CallID   string `json:"call_id,omitempty"`
	ToolName string `json:"tool_name,omitempty"`
	Command  string `json:"command,omitempty"`
	IsShell  bool   `json:"is_shell,omitempty"`
}

type slotKind int

const (
	slotMessageString slotKind = iota
	slotMessageBlockText
	slotAnthropicToolResultString
	slotAnthropicToolResultSubText
	slotAnthropicSystemString
	slotAnthropicSystemBlockText
	slotResponsesInstructions
	slotResponsesInputString
	slotResponsesOutputString
	slotResponsesOutputObjectString
	slotResponsesOutputObjectMap
	slotResponsesOutputSerializedObj
	slotResponsesOutputBlockText
)

// TextSlot points to a single editable text location inside a multi-protocol payload
// without disturbing sibling blocks (thinking, signature, media, tool_use).
type TextSlot struct {
	MessageIndex     int
	Role             string
	OrigRole         string
	IsSystem         bool
	IsTopLevelSystem bool
	IsToolResult     bool
	IsToolError      bool
	HasCacheControl  bool
	CallID           string
	ToolMeta         *ToolMeta
	ResponseItemType string
	Text             string

	kind          slotKind
	writtenText   string
	containerMap  map[string]any
	fieldKey      string
	customWrapper map[string]any
}

// AdaptedMessage represents one normalized conversation turn or Responses output item.
type AdaptedMessage struct {
	Index            int
	Role             string
	OrigRole         string
	HasCacheControl  bool
	HasThinking      bool
	HasToolUse       bool
	HasToolResult    bool
	HasMedia         bool
	ResponseItemType string
	CallID           string
	Slots            []*TextSlot
	Dropped          bool

	rawMsg       map[string]any
	responsesIdx int
}

// AdaptedPayload holds a wire-faithful decoded request alongside normalized text slots.
type AdaptedPayload struct {
	Protocol         Protocol
	Raw              map[string]any
	HasCacheControl  bool
	HasMedia         bool
	ToolMetaByCallID map[string]ToolMeta
	Messages         []AdaptedMessage
	SystemSlots      []*TextSlot

	responsesInputWasString bool
	responsesOrigItems      []any
	responsesHadOutputCalls map[string]struct{}
}

// AdaptBody parses an OpenAI Chat, Anthropic Messages, or OpenAI Responses JSON payload
// into an AdaptedPayload while preserving all unknown fields and protocol invariants.
// Payloads without chat messages or Responses input (such as SystemOne, embeddings, or
// rerank requests) return (nil, false, nil) as a safe no-op.
func AdaptBody(body []byte, protocol Protocol) (*AdaptedPayload, bool, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return nil, false, errors.New("empty JSON payload")
	}
	if !json.Valid(trimmed) {
		return nil, false, errors.New("invalid JSON payload")
	}
	if trimmed[0] != '{' {
		return nil, false, nil
	}

	raw, err := decodeJSONObjectUseNumber(trimmed)
	if err != nil {
		return nil, false, err
	}

	resolvedProtocol, ok := resolveAdaptProtocol(raw, protocol)
	if !ok {
		return nil, false, nil
	}

	p := &AdaptedPayload{
		Protocol:         resolvedProtocol,
		Raw:              raw,
		ToolMetaByCallID: make(map[string]ToolMeta),
	}
	if hasCacheControl(raw) || toolsHaveCacheControl(raw) {
		p.HasCacheControl = true
	}

	switch resolvedProtocol {
	case ProtocolAnthropic:
		p.adaptAnthropic()
	case ProtocolOpenAIResponses:
		if !p.adaptResponses() {
			return nil, false, nil
		}
	default:
		p.adaptOpenAIChat()
	}

	return p, true, nil
}

func resolveAdaptProtocol(raw map[string]any, requested Protocol) (Protocol, bool) {
	rawMsgs, hasMessages := raw["messages"].([]any)
	inputVal, hasInputKey := raw["input"]
	_, inputIsStr := inputVal.(string)
	inputArr, inputIsArr := inputVal.([]any)

	switch requested {
	case ProtocolOpenAIChat:
		if !hasMessages {
			return "", false
		}
		return ProtocolOpenAIChat, true
	case ProtocolAnthropic:
		if !hasMessages {
			return "", false
		}
		return ProtocolAnthropic, true
	case ProtocolOpenAIResponses:
		if !hasInputKey || isEmbeddingPayload(raw, inputArr, inputIsArr) {
			return "", false
		}
		if inputIsStr || inputIsArr {
			return ProtocolOpenAIResponses, true
		}
		return "", false
	default:
		if hasMessages {
			if looksLikeAnthropicPayload(raw, rawMsgs) {
				return ProtocolAnthropic, true
			}
			return ProtocolOpenAIChat, true
		}
		if !hasInputKey || isEmbeddingPayload(raw, inputArr, inputIsArr) {
			return "", false
		}
		if inputIsArr {
			if hasResponsesObjectItem(inputArr) {
				return ProtocolOpenAIResponses, true
			}
			return "", false
		}
		if inputIsStr && hasResponsesHints(raw) {
			return ProtocolOpenAIResponses, true
		}
		return "", false
	}
}

func looksLikeAnthropicPayload(raw map[string]any, rawMsgs []any) bool {
	if _, hasSys := raw["system"]; hasSys {
		return true
	}
	if _, hasVer := raw["anthropic_version"]; hasVer {
		return true
	}
	for _, entry := range rawMsgs {
		msg, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		blocks, ok := msg["content"].([]any)
		if !ok {
			continue
		}
		for _, rawBlk := range blocks {
			blk, ok := rawBlk.(map[string]any)
			if !ok {
				continue
			}
			switch stringField(blk, "type") {
			case "tool_use", "tool_result", "thinking", "redacted_thinking", "document":
				return true
			}
		}
	}
	return false
}

func isEmbeddingPayload(raw map[string]any, inputArr []any, inputIsArr bool) bool {
	if _, ok := raw["encoding_format"]; ok {
		return true
	}
	if _, ok := raw["dimensions"]; ok {
		return true
	}
	if inputIsArr && len(inputArr) > 0 && !hasResponsesObjectItem(inputArr) {
		return true
	}
	return false
}

func hasResponsesObjectItem(items []any) bool {
	for _, it := range items {
		if _, ok := it.(map[string]any); ok {
			return true
		}
	}
	return false
}

func hasResponsesHints(raw map[string]any) bool {
	for _, key := range []string{"instructions", "previous_response_id", "max_output_tokens", "tools", "reasoning"} {
		if _, ok := raw[key]; ok {
			return true
		}
	}
	return false
}

func (p *AdaptedPayload) adaptOpenAIChat() {
	rawMsgs, _ := p.Raw["messages"].([]any)

	// Pass 1: collect all tool_calls metadata so every tool message links cleanly.
	for _, entry := range rawMsgs {
		msgMap, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		p.collectChatToolCalls(msgMap)
	}

	// Pass 2: project normalized messages and text slots.
	p.Messages = make([]AdaptedMessage, 0, len(rawMsgs))
	for _, entry := range rawMsgs {
		msgMap, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		msgIdx := len(p.Messages)
		origRole := stringField(msgMap, "role")
		role := normalizeRole(origRole)
		msgCache := hasCacheControl(msgMap)
		if msgCache {
			p.HasCacheControl = true
		}

		callID := stringField(msgMap, "tool_call_id")
		isTool := role == "tool"
		isToolErr := boolField(msgMap, "is_error")
		tm := p.lookupToolMeta(callID)

		am := AdaptedMessage{
			Index:           msgIdx,
			Role:            role,
			OrigRole:        origRole,
			HasCacheControl: msgCache,
			HasToolUse:      hasNonEmptySlice(msgMap, "tool_calls"),
			HasToolResult:   isTool,
			CallID:          callID,
			rawMsg:          msgMap,
			responsesIdx:    -1,
		}

		switch content := msgMap["content"].(type) {
		case string:
			am.Slots = append(am.Slots, newSlot(TextSlot{
				MessageIndex:    msgIdx,
				Role:            role,
				OrigRole:        origRole,
				IsSystem:        role == "system",
				IsToolResult:    isTool,
				IsToolError:     isToolErr,
				HasCacheControl: msgCache,
				CallID:          callID,
				ToolMeta:        tm,
				Text:            content,
				kind:            slotMessageString,
				containerMap:    msgMap,
				fieldKey:        "content",
			}))
		case []any:
			for _, rawPart := range content {
				part, ok := rawPart.(map[string]any)
				if !ok {
					continue
				}
				partCache := msgCache || hasCacheControl(part)
				if hasCacheControl(part) {
					p.HasCacheControl = true
					am.HasCacheControl = true
				}
				partType := stringField(part, "type")
				if partType == "thinking" || partType == "redacted_thinking" || partType == "reasoning" || hasProtectedSignatureOrThought(part) {
					am.HasThinking = true
					continue
				}
				if isMediaBlock(part) {
					am.HasMedia = true
					p.HasMedia = true
					continue
				}
				if partType == "text" || partType == "input_text" || partType == "output_text" {
					if txt, ok := part["text"].(string); ok {
						am.Slots = append(am.Slots, newSlot(TextSlot{
							MessageIndex:    msgIdx,
							Role:            role,
							OrigRole:        origRole,
							IsSystem:        role == "system",
							IsToolResult:    isTool,
							IsToolError:     isToolErr || boolField(part, "is_error"),
							HasCacheControl: partCache,
							CallID:          callID,
							ToolMeta:        tm,
							Text:            txt,
							kind:            slotMessageBlockText,
							containerMap:    part,
							fieldKey:        "text",
						}))
					}
				}
			}
		}

		p.Messages = append(p.Messages, am)
	}
}

func (p *AdaptedPayload) collectChatToolCalls(msgMap map[string]any) {
	toolCalls, ok := msgMap["tool_calls"].([]any)
	if !ok {
		return
	}
	for _, rawTC := range toolCalls {
		tc, ok := rawTC.(map[string]any)
		if !ok {
			continue
		}
		callID := stringField(tc, "id")
		if callID == "" {
			continue
		}
		fnMap, _ := tc["function"].(map[string]any)
		toolName := stringField(fnMap, "name")
		if toolName == "" {
			toolName = stringField(tc, "name")
		}
		cmd := extractCommandFromArgs(fnMap["arguments"])
		if cmd == "" {
			cmd = extractCommandFromArgs(tc["arguments"])
		}
		p.ToolMetaByCallID[callID] = ToolMeta{
			CallID:   callID,
			ToolName: toolName,
			Command:  cmd,
			IsShell:  isShellToolName(toolName),
		}
	}
}

func (p *AdaptedPayload) adaptAnthropic() {
	// Top-level system field (string or array of content blocks).
	switch sys := p.Raw["system"].(type) {
	case string:
		p.SystemSlots = append(p.SystemSlots, newSlot(TextSlot{
			MessageIndex:     -1,
			Role:             "system",
			OrigRole:         "system",
			IsSystem:         true,
			IsTopLevelSystem: true,
			Text:             sys,
			kind:             slotAnthropicSystemString,
			containerMap:     p.Raw,
			fieldKey:         "system",
		}))
	case []any:
		for _, rawBlk := range sys {
			blk, ok := rawBlk.(map[string]any)
			if !ok {
				continue
			}
			blkCache := hasCacheControl(blk)
			if blkCache {
				p.HasCacheControl = true
			}
			if hasProtectedSignatureOrThought(blk) {
				continue
			}
			blkType := stringField(blk, "type")
			if blkType == "text" || blkType == "" {
				if txt, ok := blk["text"].(string); ok {
					p.SystemSlots = append(p.SystemSlots, newSlot(TextSlot{
						MessageIndex:     -1,
						Role:             "system",
						OrigRole:         "system",
						IsSystem:         true,
						IsTopLevelSystem: true,
						HasCacheControl:  blkCache,
						Text:             txt,
						kind:             slotAnthropicSystemBlockText,
						containerMap:     blk,
						fieldKey:         "text",
					}))
				}
			}
		}
	}

	rawMsgs, _ := p.Raw["messages"].([]any)

	// Pass 1: collect Anthropic tool_use blocks into ToolMetaByCallID.
	for _, entry := range rawMsgs {
		msgMap, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		blocks, ok := msgMap["content"].([]any)
		if !ok {
			continue
		}
		for _, rawBlk := range blocks {
			blk, ok := rawBlk.(map[string]any)
			if !ok || stringField(blk, "type") != "tool_use" {
				continue
			}
			callID := stringField(blk, "id")
			if callID == "" {
				continue
			}
			toolName := stringField(blk, "name")
			cmd := extractCommandFromArgs(blk["input"])
			p.ToolMetaByCallID[callID] = ToolMeta{
				CallID:   callID,
				ToolName: toolName,
				Command:  cmd,
				IsShell:  isShellToolName(toolName),
			}
		}
	}

	// Pass 2: project Anthropic messages while skipping thinking/redacted_thinking/signed/tool_use/media.
	p.Messages = make([]AdaptedMessage, 0, len(rawMsgs))
	for _, entry := range rawMsgs {
		msgMap, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		msgIdx := len(p.Messages)
		origRole := stringField(msgMap, "role")
		role := normalizeRole(origRole)
		msgCache := hasCacheControl(msgMap)
		if msgCache {
			p.HasCacheControl = true
		}

		am := AdaptedMessage{
			Index:           msgIdx,
			Role:            role,
			OrigRole:        origRole,
			HasCacheControl: msgCache,
			rawMsg:          msgMap,
			responsesIdx:    -1,
		}

		switch content := msgMap["content"].(type) {
		case string:
			am.Slots = append(am.Slots, newSlot(TextSlot{
				MessageIndex:    msgIdx,
				Role:            role,
				OrigRole:        origRole,
				IsSystem:        role == "system",
				HasCacheControl: msgCache,
				Text:            content,
				kind:            slotMessageString,
				containerMap:    msgMap,
				fieldKey:        "content",
			}))
		case []any:
			for _, rawBlk := range content {
				blk, ok := rawBlk.(map[string]any)
				if !ok {
					continue
				}
				blkCache := msgCache || hasCacheControl(blk)
				if hasCacheControl(blk) {
					p.HasCacheControl = true
					am.HasCacheControl = true
				}
				blkType := stringField(blk, "type")
				if blkType == "thinking" || blkType == "redacted_thinking" || blkType == "reasoning" || hasProtectedSignatureOrThought(blk) {
					am.HasThinking = true
					continue
				}
				switch blkType {
				case "tool_use":
					am.HasToolUse = true
				case "tool_result":
					am.HasToolResult = true
					p.appendAnthropicToolResultSlots(&am, blk, blkCache)
				case "text", "input_text", "output_text":
					if txt, ok := blk["text"].(string); ok {
						am.Slots = append(am.Slots, newSlot(TextSlot{
							MessageIndex:    msgIdx,
							Role:            role,
							OrigRole:        origRole,
							IsSystem:        role == "system",
							HasCacheControl: blkCache,
							Text:            txt,
							kind:            slotMessageBlockText,
							containerMap:    blk,
							fieldKey:        "text",
						}))
					}
				default:
					if isMediaBlock(blk) {
						am.HasMedia = true
						p.HasMedia = true
					}
				}
			}
		}

		p.Messages = append(p.Messages, am)
	}
}

func (p *AdaptedPayload) appendAnthropicToolResultSlots(am *AdaptedMessage, blk map[string]any, blkCache bool) {
	isErr := boolField(blk, "is_error")
	callID := stringField(blk, "tool_use_id")
	tm := p.lookupToolMeta(callID)

	switch inner := blk["content"].(type) {
	case string:
		am.Slots = append(am.Slots, newSlot(TextSlot{
			MessageIndex:    am.Index,
			Role:            am.Role,
			OrigRole:        am.OrigRole,
			IsToolResult:    true,
			IsToolError:     isErr,
			HasCacheControl: blkCache,
			CallID:          callID,
			ToolMeta:        tm,
			Text:            inner,
			kind:            slotAnthropicToolResultString,
			containerMap:    blk,
			fieldKey:        "content",
		}))
	case []any:
		for _, rawSub := range inner {
			sub, ok := rawSub.(map[string]any)
			if !ok {
				continue
			}
			subCache := blkCache || hasCacheControl(sub)
			if hasCacheControl(sub) {
				p.HasCacheControl = true
				am.HasCacheControl = true
			}
			if hasProtectedSignatureOrThought(sub) {
				am.HasThinking = true
				continue
			}
			if isMediaBlock(sub) {
				am.HasMedia = true
				p.HasMedia = true
				continue
			}
			subType := stringField(sub, "type")
			if subType == "text" || subType == "" {
				if txt, ok := sub["text"].(string); ok {
					am.Slots = append(am.Slots, newSlot(TextSlot{
						MessageIndex:    am.Index,
						Role:            am.Role,
						OrigRole:        am.OrigRole,
						IsToolResult:    true,
						IsToolError:     isErr,
						HasCacheControl: subCache,
						CallID:          callID,
						ToolMeta:        tm,
						Text:            txt,
						kind:            slotAnthropicToolResultSubText,
						containerMap:    sub,
						fieldKey:        "text",
					}))
				}
			}
		}
	}
}

func (p *AdaptedPayload) adaptResponses() bool {
	if inst, ok := p.Raw["instructions"].(string); ok {
		p.SystemSlots = append(p.SystemSlots, newSlot(TextSlot{
			MessageIndex:     -1,
			Role:             "system",
			OrigRole:         "system",
			IsSystem:         true,
			IsTopLevelSystem: true,
			Text:             inst,
			kind:             slotResponsesInstructions,
			containerMap:     p.Raw,
			fieldKey:         "instructions",
		}))
	}

	if inputStr, ok := p.Raw["input"].(string); ok {
		p.responsesInputWasString = true
		slot := newSlot(TextSlot{
			MessageIndex:     0,
			Role:             "user",
			OrigRole:         "user",
			ResponseItemType: "message",
			Text:             inputStr,
			kind:             slotResponsesInputString,
			containerMap:     p.Raw,
			fieldKey:         "input",
		})
		p.Messages = []AdaptedMessage{
			{
				Index:            0,
				Role:             "user",
				OrigRole:         "user",
				ResponseItemType: "message",
				Slots:            []*TextSlot{slot},
				responsesIdx:     0,
			},
		}
		return true
	}

	items, ok := p.Raw["input"].([]any)
	if !ok {
		return false
	}
	p.responsesOrigItems = items
	p.responsesHadOutputCalls = make(map[string]struct{})

	// Pass 1: correlate all call items into ToolMetaByCallID and record output keys.
	for _, rawItem := range items {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		if hasCacheControl(item) {
			p.HasCacheControl = true
		}
		itemType := stringField(item, "type")
		callID := stringField(item, "call_id")

		switch itemType {
		case "function_call":
			if callID != "" {
				toolName := stringField(item, "name")
				cmd := extractCommandFromArgs(item["arguments"])
				p.ToolMetaByCallID[callID] = ToolMeta{
					CallID:   callID,
					ToolName: toolName,
					Command:  cmd,
					IsShell:  isShellToolName(toolName),
				}
			}
		case "custom_tool_call":
			if callID != "" {
				toolName := stringField(item, "name")
				cmd := extractCommandFromArgs(item["input"])
				p.ToolMetaByCallID[callID] = ToolMeta{
					CallID:   callID,
					ToolName: toolName,
					Command:  cmd,
					IsShell:  isShellToolName(toolName),
				}
			}
		case "local_shell_call":
			if callID != "" {
				cmd := ""
				if action, ok := item["action"].(map[string]any); ok {
					cmd = formatCommandField(action["command"])
				}
				if cmd == "" {
					cmd = formatCommandField(item["command"])
				}
				p.ToolMetaByCallID[callID] = ToolMeta{
					CallID:   callID,
					ToolName: "local_shell",
					Command:  cmd,
					IsShell:  true,
				}
			}
		case "apply_patch_call":
			if callID != "" {
				p.ToolMetaByCallID[callID] = ToolMeta{
					CallID:   callID,
					ToolName: "apply_patch",
					IsShell:  false,
				}
			}
		default:
			if _, isOut := responsesOutputTypes[itemType]; isOut && callID != "" {
				p.responsesHadOutputCalls[itemType+":"+callID] = struct{}{}
			}
		}
	}

	// Pass 2: project messages and tool output items in chronological order.
	p.Messages = make([]AdaptedMessage, 0, len(items))
	for idx, rawItem := range items {
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		itemType := stringField(item, "type")
		if itemType == "" && item["role"] != nil {
			itemType = "message"
		}
		itemCache := hasCacheControl(item)

		if itemType == "message" {
			p.appendResponsesMessage(item, idx, itemCache)
			continue
		}
		if _, isOut := responsesOutputTypes[itemType]; isOut {
			p.appendResponsesToolOutput(item, itemType, idx, itemCache)
		}
	}

	return true
}

func (p *AdaptedPayload) appendResponsesMessage(item map[string]any, idx int, itemCache bool) {
	msgIdx := len(p.Messages)
	origRole := stringField(item, "role")
	if origRole == "" {
		origRole = "user"
	}
	role := normalizeRole(origRole)
	am := AdaptedMessage{
		Index:            msgIdx,
		Role:             role,
		OrigRole:         origRole,
		HasCacheControl:  itemCache,
		ResponseItemType: "message",
		rawMsg:           item,
		responsesIdx:     idx,
	}

	switch content := item["content"].(type) {
	case string:
		am.Slots = append(am.Slots, newSlot(TextSlot{
			MessageIndex:     msgIdx,
			Role:             role,
			OrigRole:         origRole,
			IsSystem:         role == "system",
			HasCacheControl:  itemCache,
			ResponseItemType: "message",
			Text:             content,
			kind:             slotMessageString,
			containerMap:     item,
			fieldKey:         "content",
		}))
	case []any:
		for _, rawPart := range content {
			part, ok := rawPart.(map[string]any)
			if !ok {
				continue
			}
			partCache := itemCache || hasCacheControl(part)
			if hasCacheControl(part) {
				p.HasCacheControl = true
				am.HasCacheControl = true
			}
			partType := stringField(part, "type")
			if partType == "reasoning" || partType == "thinking" || partType == "redacted_thinking" || hasProtectedSignatureOrThought(part) {
				am.HasThinking = true
				continue
			}
			if isMediaBlock(part) {
				am.HasMedia = true
				p.HasMedia = true
				continue
			}
			if partType == "input_text" || partType == "output_text" || partType == "text" {
				if txt, ok := part["text"].(string); ok {
					am.Slots = append(am.Slots, newSlot(TextSlot{
						MessageIndex:     msgIdx,
						Role:             role,
						OrigRole:         origRole,
						IsSystem:         role == "system",
						HasCacheControl:  partCache,
						ResponseItemType: "message",
						Text:             txt,
						kind:             slotMessageBlockText,
						containerMap:     part,
						fieldKey:         "text",
					}))
				}
			}
		}
	}

	p.Messages = append(p.Messages, am)
}

func (p *AdaptedPayload) appendResponsesToolOutput(item map[string]any, itemType string, idx int, itemCache bool) {
	msgIdx := len(p.Messages)
	callID := stringField(item, "call_id")
	tm := p.lookupToolMeta(callID)
	isErr := boolField(item, "is_error") || strings.EqualFold(stringField(item, "status"), "error")

	outField := "output"
	if item["output"] == nil && item["content"] != nil {
		outField = "content"
	}

	am := AdaptedMessage{
		Index:            msgIdx,
		Role:             "tool",
		OrigRole:         "tool",
		HasCacheControl:  itemCache,
		HasToolResult:    true,
		ResponseItemType: itemType,
		CallID:           callID,
		rawMsg:           item,
		responsesIdx:     idx,
	}

	val := item[outField]
	switch v := val.(type) {
	case string:
		if itemType == "custom_tool_call_output" {
			if wrapper, err := decodeJSONObjectUseNumber([]byte(v)); err == nil {
				if inner, ok := wrapper["output"].(string); ok {
					am.Slots = append(am.Slots, newSlot(TextSlot{
						MessageIndex:     msgIdx,
						Role:             "tool",
						OrigRole:         "tool",
						IsToolResult:     true,
						IsToolError:      isErr,
						HasCacheControl:  itemCache,
						CallID:           callID,
						ToolMeta:         tm,
						ResponseItemType: itemType,
						Text:             inner,
						kind:             slotResponsesOutputObjectString,
						containerMap:     item,
						fieldKey:         outField,
						customWrapper:    wrapper,
					}))
					p.Messages = append(p.Messages, am)
					return
				}
			}
		}
		am.Slots = append(am.Slots, newSlot(TextSlot{
			MessageIndex:     msgIdx,
			Role:             "tool",
			OrigRole:         "tool",
			IsToolResult:     true,
			IsToolError:      isErr,
			HasCacheControl:  itemCache,
			CallID:           callID,
			ToolMeta:         tm,
			ResponseItemType: itemType,
			Text:             v,
			kind:             slotResponsesOutputString,
			containerMap:     item,
			fieldKey:         outField,
		}))
	case map[string]any:
		if itemType == "custom_tool_call_output" {
			if inner, ok := v["output"].(string); ok {
				am.Slots = append(am.Slots, newSlot(TextSlot{
					MessageIndex:     msgIdx,
					Role:             "tool",
					OrigRole:         "tool",
					IsToolResult:     true,
					IsToolError:      isErr,
					HasCacheControl:  itemCache,
					CallID:           callID,
					ToolMeta:         tm,
					ResponseItemType: itemType,
					Text:             inner,
					kind:             slotResponsesOutputObjectMap,
					containerMap:     v,
					fieldKey:         "output",
				}))
				p.Messages = append(p.Messages, am)
				return
			}
		}
		if encoded, err := marshalJSONDeterministic(v); err == nil {
			am.Slots = append(am.Slots, newSlot(TextSlot{
				MessageIndex:     msgIdx,
				Role:             "tool",
				OrigRole:         "tool",
				IsToolResult:     true,
				IsToolError:      isErr,
				HasCacheControl:  itemCache,
				CallID:           callID,
				ToolMeta:         tm,
				ResponseItemType: itemType,
				Text:             string(encoded),
				kind:             slotResponsesOutputSerializedObj,
				containerMap:     item,
				fieldKey:         outField,
			}))
		}
	case []any:
		for _, rawPart := range v {
			part, ok := rawPart.(map[string]any)
			if !ok {
				continue
			}
			partCache := itemCache || hasCacheControl(part)
			if hasCacheControl(part) {
				p.HasCacheControl = true
				am.HasCacheControl = true
			}
			if hasProtectedSignatureOrThought(part) {
				am.HasThinking = true
				continue
			}
			if isMediaBlock(part) {
				am.HasMedia = true
				p.HasMedia = true
				continue
			}
			partType := stringField(part, "type")
			if partType == "text" || partType == "input_text" || partType == "output_text" || partType == "" {
				if txt, ok := part["text"].(string); ok {
					am.Slots = append(am.Slots, newSlot(TextSlot{
						MessageIndex:     msgIdx,
						Role:             "tool",
						OrigRole:         "tool",
						IsToolResult:     true,
						IsToolError:      isErr,
						HasCacheControl:  partCache,
						CallID:           callID,
						ToolMeta:         tm,
						ResponseItemType: itemType,
						Text:             txt,
						kind:             slotResponsesOutputBlockText,
						containerMap:     part,
						fieldKey:         "text",
					}))
				}
			}
		}
	}

	p.Messages = append(p.Messages, am)
}

// MapTextSlots invokes fn on every editable text slot in the payload, skipping
// dropped messages, cache_control blocks, and error tool results.
func (p *AdaptedPayload) MapTextSlots(includeSystem bool, fn func(slot *TextSlot)) {
	if p == nil || fn == nil {
		return
	}
	if includeSystem {
		for _, s := range p.SystemSlots {
			if s.HasCacheControl {
				continue
			}
			fn(s)
		}
	}
	for i := range p.Messages {
		msg := &p.Messages[i]
		if msg.Dropped {
			continue
		}
		for _, s := range msg.Slots {
			if !includeSystem && s.IsSystem {
				continue
			}
			if s.HasCacheControl || s.IsToolError {
				continue
			}
			fn(s)
		}
	}
}

// AllTextSlots returns all text slots across non-dropped messages (and optionally
// top-level and message-level system slots), including cached and error slots,
// for read-only inspection.
func (p *AdaptedPayload) AllTextSlots(includeSystem bool) []*TextSlot {
	if p == nil {
		return nil
	}
	var out []*TextSlot
	if includeSystem {
		out = append(out, p.SystemSlots...)
	}
	for i := range p.Messages {
		if p.Messages[i].Dropped {
			continue
		}
		for _, s := range p.Messages[i].Slots {
			if !includeSystem && s.IsSystem {
				continue
			}
			out = append(out, s)
		}
	}
	return out
}

// EstimateTokens estimates tokens across all non-dropped text slots, system slots,
// and per-message framing (4 tokens per active message), skipping base64 binary strings.
func (p *AdaptedPayload) EstimateTokens() int {
	if p == nil {
		return 0
	}
	total := 0
	for _, s := range p.SystemSlots {
		if !isBase64BinaryString(s.Text) {
			total += tokencount.Estimate(s.Text)
		}
	}
	activeMsgs := 0
	for i := range p.Messages {
		if p.Messages[i].Dropped {
			continue
		}
		activeMsgs++
		for _, s := range p.Messages[i].Slots {
			if !isBase64BinaryString(s.Text) {
				total += tokencount.Estimate(s.Text)
			}
		}
	}
	return total + 4*activeMsgs
}

// AppendSystemInstruction idempotently places a system instruction in the protocol-native
// system container without violating wire constraints (never inserts role:"system" into Anthropic messages).
func (p *AdaptedPayload) AppendSystemInstruction(marker, instruction string) bool {
	if p == nil || instruction == "" {
		return false
	}
	if p.hasSystemInstruction(marker, instruction) {
		return false
	}

	switch p.Protocol {
	case ProtocolOpenAIResponses:
		for _, s := range p.SystemSlots {
			if s.kind == slotResponsesInstructions {
				s.Text = appendParagraph(s.Text, instruction)
				return true
			}
		}
		p.Raw["instructions"] = instruction
		p.SystemSlots = append(p.SystemSlots, newSlot(TextSlot{
			MessageIndex:     -1,
			Role:             "system",
			OrigRole:         "system",
			IsSystem:         true,
			IsTopLevelSystem: true,
			Text:             instruction,
			kind:             slotResponsesInstructions,
			containerMap:     p.Raw,
			fieldKey:         "instructions",
		}))
		return true

	case ProtocolAnthropic:
		switch sys := p.Raw["system"].(type) {
		case nil:
			p.Raw["system"] = instruction
			p.SystemSlots = append(p.SystemSlots, newSlot(TextSlot{
				MessageIndex:     -1,
				Role:             "system",
				OrigRole:         "system",
				IsSystem:         true,
				IsTopLevelSystem: true,
				Text:             instruction,
				kind:             slotAnthropicSystemString,
				containerMap:     p.Raw,
				fieldKey:         "system",
			}))
			return true
		case string:
			for _, s := range p.SystemSlots {
				if s.kind == slotAnthropicSystemString {
					s.Text = appendParagraph(s.Text, instruction)
					return true
				}
			}
			next := appendParagraph(sys, instruction)
			p.Raw["system"] = next
			p.SystemSlots = append(p.SystemSlots, newSlot(TextSlot{
				MessageIndex:     -1,
				Role:             "system",
				OrigRole:         "system",
				IsSystem:         true,
				IsTopLevelSystem: true,
				Text:             next,
				kind:             slotAnthropicSystemString,
				containerMap:     p.Raw,
				fieldKey:         "system",
			}))
			return true
		case []any:
			blk := map[string]any{"type": "text", "text": instruction}
			p.Raw["system"] = append(sys, blk)
			p.SystemSlots = append(p.SystemSlots, newSlot(TextSlot{
				MessageIndex:     -1,
				Role:             "system",
				OrigRole:         "system",
				IsSystem:         true,
				IsTopLevelSystem: true,
				Text:             instruction,
				kind:             slotAnthropicSystemBlockText,
				containerMap:     blk,
				fieldKey:         "text",
			}))
			return true
		default:
			return false
		}

	default: // ProtocolOpenAIChat
		lastLeadingSystemIdx := -1
		for i := range p.Messages {
			msg := &p.Messages[i]
			if msg.Dropped {
				continue
			}
			if msg.Role == "system" {
				if lastLeadingSystemIdx == i-1 || (lastLeadingSystemIdx == -1 && i == 0) {
					lastLeadingSystemIdx = i
				}
				if !hasCacheControl(msg.rawMsg) {
					for _, s := range msg.Slots {
						if s.kind == slotMessageString && !s.HasCacheControl {
							s.Text = appendParagraph(s.Text, instruction)
							return true
						}
					}
					if parts, ok := msg.rawMsg["content"].([]any); ok {
						blk := map[string]any{"type": "text", "text": instruction}
						msg.rawMsg["content"] = append(parts, blk)
						msg.Slots = append(msg.Slots, newSlot(TextSlot{
							MessageIndex: msg.Index,
							Role:         "system",
							OrigRole:     msg.OrigRole,
							IsSystem:     true,
							Text:         instruction,
							kind:         slotMessageBlockText,
							containerMap: blk,
							fieldKey:     "text",
						}))
						return true
					}
				}
			}
		}

		// Insert at index 0 when no system message exists, or right after any cached
		// leading system message so prompt-cache prefixes are never invalidated.
		insertAt := 0
		if lastLeadingSystemIdx >= 0 {
			insertAt = lastLeadingSystemIdx + 1
		}

		newRawMsg := map[string]any{"role": "system", "content": instruction}
		rawMsgs, _ := p.Raw["messages"].([]any)
		rawInsertAt := min(insertAt, len(rawMsgs))
		nextRawMsgs := make([]any, 0, len(rawMsgs)+1)
		nextRawMsgs = append(nextRawMsgs, rawMsgs[:rawInsertAt]...)
		nextRawMsgs = append(nextRawMsgs, newRawMsg)
		nextRawMsgs = append(nextRawMsgs, rawMsgs[rawInsertAt:]...)
		p.Raw["messages"] = nextRawMsgs

		slot := newSlot(TextSlot{
			MessageIndex: insertAt,
			Role:         "system",
			OrigRole:     "system",
			IsSystem:     true,
			Text:         instruction,
			kind:         slotMessageString,
			containerMap: newRawMsg,
			fieldKey:     "content",
		})
		newAM := AdaptedMessage{
			Index:        insertAt,
			Role:         "system",
			OrigRole:     "system",
			Slots:        []*TextSlot{slot},
			rawMsg:       newRawMsg,
			responsesIdx: -1,
		}
		nextMessages := make([]AdaptedMessage, 0, len(p.Messages)+1)
		nextMessages = append(nextMessages, p.Messages[:insertAt]...)
		nextMessages = append(nextMessages, newAM)
		nextMessages = append(nextMessages, p.Messages[insertAt:]...)
		for i := range nextMessages {
			nextMessages[i].Index = i
			for _, s := range nextMessages[i].Slots {
				s.MessageIndex = i
			}
		}
		p.Messages = nextMessages
		return true
	}
}

func (p *AdaptedPayload) hasSystemInstruction(marker, instruction string) bool {
	contains := func(text string) bool {
		if marker != "" && strings.Contains(text, marker) {
			return true
		}
		return strings.Contains(text, instruction)
	}
	for _, s := range p.SystemSlots {
		if contains(s.Text) {
			return true
		}
	}
	for i := range p.Messages {
		if p.Messages[i].Dropped || p.Messages[i].Role != "system" {
			continue
		}
		for _, s := range p.Messages[i].Slots {
			if contains(s.Text) {
				return true
			}
		}
	}
	return false
}

// ReplaceMessageTextSafely updates editable text slots inside message msgIdx without
// ever prepending a text block ahead of Anthropic thinking/redacted_thinking or tool_result blocks,
// and without leaving empty {"type":"text","text":""} blocks in array content.
func (p *AdaptedPayload) ReplaceMessageTextSafely(msgIdx int, newText string) bool {
	if p == nil || msgIdx < 0 || msgIdx >= len(p.Messages) {
		return false
	}
	msg := &p.Messages[msgIdx]
	if msg.Dropped {
		return false
	}

	var editable []*TextSlot
	for _, s := range msg.Slots {
		if s.HasCacheControl || s.IsToolError {
			continue
		}
		if msg.Role != "tool" && s.IsToolResult {
			continue
		}
		editable = append(editable, s)
	}
	if len(editable) == 0 {
		return false
	}

	if newText == "" && isArrayBlockTextKind(editable[0].kind) {
		return removeArrayTextSlots(msg, editable)
	}

	editable[0].Text = newText
	if len(editable) > 1 {
		var arrayExtras []*TextSlot
		for _, extra := range editable[1:] {
			if isArrayBlockTextKind(extra.kind) {
				arrayExtras = append(arrayExtras, extra)
			} else {
				extra.Text = ""
			}
		}
		if len(arrayExtras) > 0 {
			removeArrayTextSlots(msg, arrayExtras)
		}
	}
	return true
}

func isArrayBlockTextKind(k slotKind) bool {
	return k == slotMessageBlockText || k == slotResponsesOutputBlockText
}

// removeArrayTextSlots omits the given array-backed text slots from msg.rawMsg and msg.Slots
// while keeping all remaining blocks in exact wire order. Returns false without mutating
// if removing those blocks would leave the content array empty.
func removeArrayTextSlots(msg *AdaptedMessage, toRemove []*TextSlot) bool {
	if msg == nil || msg.rawMsg == nil || len(toRemove) == 0 {
		return false
	}
	sliceKey := "content"
	if toRemove[0].kind == slotResponsesOutputBlockText && msg.rawMsg["output"] != nil {
		sliceKey = "output"
	}
	parts, ok := msg.rawMsg[sliceKey].([]any)
	if !ok {
		return false
	}

	removePtrs := make(map[uintptr]struct{}, len(toRemove))
	removeSlots := make(map[*TextSlot]struct{}, len(toRemove))
	for _, s := range toRemove {
		removeSlots[s] = struct{}{}
		if s.containerMap != nil {
			removePtrs[reflect.ValueOf(s.containerMap).Pointer()] = struct{}{}
		}
	}

	keptParts := make([]any, 0, len(parts))
	for _, rawPart := range parts {
		if pm, ok := rawPart.(map[string]any); ok && pm != nil {
			if _, drop := removePtrs[reflect.ValueOf(pm).Pointer()]; drop {
				continue
			}
		}
		keptParts = append(keptParts, rawPart)
	}
	if len(keptParts) == 0 {
		return false
	}

	msg.rawMsg[sliceKey] = keptParts
	keptSlots := make([]*TextSlot, 0, len(msg.Slots))
	for _, s := range msg.Slots {
		if _, drop := removeSlots[s]; drop {
			continue
		}
		keptSlots = append(keptSlots, s)
	}
	msg.Slots = keptSlots
	return true
}

// DropMessage marks message msgIdx for omission on Restore(). For Responses payloads,
// Restore() automatically prunes any paired call item whose output was dropped while
// preserving all surviving call/output pairs 1-to-1.
func (p *AdaptedPayload) DropMessage(msgIdx int) {
	if p == nil || msgIdx < 0 || msgIdx >= len(p.Messages) {
		return
	}
	p.Messages[msgIdx].Dropped = true
}

// Clone creates an independent deep copy of the payload via JSON round-trip and re-adaptation.
func (p *AdaptedPayload) Clone() (*AdaptedPayload, error) {
	if p == nil {
		return nil, nil
	}
	data, err := p.Restore()
	if err != nil {
		return nil, err
	}
	cloned, adapted, err := AdaptBody(data, p.Protocol)
	if err != nil {
		return nil, err
	}
	if !adapted || cloned == nil {
		return nil, errors.New("failed to re-adapt cloned payload")
	}
	return cloned, nil
}

// Restore writes all mutated text slots and dropped messages back into the original
// wire format, restores OrigRole (such as "developer"), re-wraps custom_tool_call_output,
// maintains 1-to-1 Responses call/output pairs, and returns deterministic JSON bytes.
func (p *AdaptedPayload) Restore() ([]byte, error) {
	if p == nil {
		return nil, errors.New("nil adapted payload")
	}

	for _, s := range p.SystemSlots {
		if err := applySlotWriteback(s); err != nil {
			return nil, err
		}
	}

	anyDropped := false
	for i := range p.Messages {
		msg := &p.Messages[i]
		if msg.Dropped {
			anyDropped = true
			continue
		}
		if msg.rawMsg != nil && msg.OrigRole != "" && (msg.ResponseItemType == "" || msg.ResponseItemType == "message") {
			msg.rawMsg["role"] = msg.OrigRole
		}
		for _, s := range msg.Slots {
			if err := applySlotWriteback(s); err != nil {
				return nil, err
			}
		}
	}

	out := maps.Clone(p.Raw)

	switch p.Protocol {
	case ProtocolOpenAIChat, ProtocolAnthropic:
		if anyDropped {
			kept := make([]any, 0, len(p.Messages))
			for i := range p.Messages {
				if p.Messages[i].Dropped || p.Messages[i].rawMsg == nil {
					continue
				}
				kept = append(kept, p.Messages[i].rawMsg)
			}
			out["messages"] = kept
		}

	case ProtocolOpenAIResponses:
		if p.responsesInputWasString {
			if len(p.Messages) > 0 && p.Messages[0].Dropped {
				out["input"] = ""
			}
		} else if anyDropped {
			out["input"] = p.buildCleanedResponsesInput()
		}
	}

	return marshalJSONDeterministic(out)
}

func (p *AdaptedPayload) buildCleanedResponsesInput() []any {
	droppedIndices := make(map[int]struct{})
	for i := range p.Messages {
		if p.Messages[i].Dropped && p.Messages[i].responsesIdx >= 0 {
			droppedIndices[p.Messages[i].responsesIdx] = struct{}{}
		}
	}

	survivingOutputs := make(map[string]struct{})
	intermediate := make([]any, 0, len(p.responsesOrigItems))
	for idx, rawItem := range p.responsesOrigItems {
		if _, isDropped := droppedIndices[idx]; isDropped {
			continue
		}
		intermediate = append(intermediate, rawItem)
		item, ok := rawItem.(map[string]any)
		if !ok {
			continue
		}
		itemType := stringField(item, "type")
		callID := stringField(item, "call_id")
		if _, isOut := responsesOutputTypes[itemType]; isOut && callID != "" {
			survivingOutputs[itemType+":"+callID] = struct{}{}
		}
	}

	cleaned := make([]any, 0, len(intermediate))
	for _, rawItem := range intermediate {
		item, ok := rawItem.(map[string]any)
		if !ok {
			cleaned = append(cleaned, rawItem)
			continue
		}
		itemType := stringField(item, "type")
		expectedOutType, isCall := responsesCallToOutputType[itemType]
		callID := stringField(item, "call_id")
		if isCall && callID != "" {
			key := expectedOutType + ":" + callID
			if _, hadOutput := p.responsesHadOutputCalls[key]; hadOutput {
				if _, survives := survivingOutputs[key]; !survives {
					continue
				}
			}
		}
		cleaned = append(cleaned, rawItem)
	}
	return cleaned
}

func applySlotWriteback(s *TextSlot) error {
	if s == nil || s.Text == s.writtenText || s.containerMap == nil {
		return nil
	}
	switch s.kind {
	case slotResponsesOutputObjectString:
		updated := maps.Clone(s.customWrapper)
		updated["output"] = s.Text
		encoded, err := marshalJSONDeterministic(updated)
		if err != nil {
			return err
		}
		s.containerMap[s.fieldKey] = string(encoded)
		s.customWrapper = updated
	case slotResponsesOutputSerializedObj:
		obj, err := decodeJSONObjectUseNumber([]byte(s.Text))
		if err != nil {
			// Preserve original JSON object wire type if rewritten text is not a valid JSON object.
			return nil
		}
		s.containerMap[s.fieldKey] = obj
	default:
		s.containerMap[s.fieldKey] = s.Text
	}
	s.writtenText = s.Text
	return nil
}

func newSlot(s TextSlot) *TextSlot {
	s.writtenText = s.Text
	return &s
}

func (p *AdaptedPayload) lookupToolMeta(callID string) *ToolMeta {
	if callID == "" {
		return nil
	}
	tm, ok := p.ToolMetaByCallID[callID]
	if !ok {
		return nil
	}
	copyTM := tm
	return &copyTM
}

func decodeJSONObjectUseNumber(data []byte) (map[string]any, error) {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, errors.New("JSON payload must be an object")
	}
	var trailing any
	if err := dec.Decode(&trailing); err != io.EOF {
		return nil, errors.New("unexpected trailing data after JSON object")
	}
	return obj, nil
}

func marshalJSONDeterministic(v any) ([]byte, error) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return bytes.TrimSuffix(buf.Bytes(), []byte("\n")), nil
}

func normalizeRole(role string) string {
	if role == "developer" {
		return "system"
	}
	return role
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	s, _ := m[key].(string)
	return s
}

func boolField(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	b, _ := m[key].(bool)
	return b
}

func hasNonEmptySlice(m map[string]any, key string) bool {
	if m == nil {
		return false
	}
	s, ok := m[key].([]any)
	return ok && len(s) > 0
}

func hasCacheControl(m map[string]any) bool {
	if m == nil {
		return false
	}
	v, ok := m["cache_control"]
	return ok && v != nil
}

func hasProtectedSignatureOrThought(blk map[string]any) bool {
	if blk == nil {
		return false
	}
	if boolField(blk, "thought") {
		return true
	}
	for _, key := range []string{"signature", "thoughtSignature", "thought_signature", "encrypted_content"} {
		v, exists := blk[key]
		if !exists || v == nil {
			continue
		}
		if s, ok := v.(string); ok {
			if s != "" {
				return true
			}
			continue
		}
		return true
	}
	return false
}

func toolsHaveCacheControl(raw map[string]any) bool {
	tools, ok := raw["tools"].([]any)
	if !ok {
		return false
	}
	for _, rawTool := range tools {
		if tm, ok := rawTool.(map[string]any); ok && hasCacheControl(tm) {
			return true
		}
	}
	return false
}

func isMediaBlock(m map[string]any) bool {
	if m == nil {
		return false
	}
	if _, ok := mediaBlockTypes[stringField(m, "type")]; ok {
		return true
	}
	for _, key := range mediaBlockKeys {
		if v, exists := m[key]; exists && v != nil {
			return true
		}
	}
	return false
}

func isShellToolName(name string) bool {
	return name != "" && shellToolNameRe.MatchString(name)
}

func extractCommandFromArgs(args any) string {
	switch v := args.(type) {
	case string:
		trimmed := strings.TrimSpace(v)
		if trimmed == "" || trimmed[0] != '{' {
			return ""
		}
		obj, err := decodeJSONObjectUseNumber([]byte(trimmed))
		if err != nil {
			return ""
		}
		return extractCommandFromMap(obj)
	case map[string]any:
		return extractCommandFromMap(v)
	default:
		return ""
	}
}

func extractCommandFromMap(m map[string]any) string {
	if m == nil {
		return ""
	}
	if cmd := formatCommandField(m["command"]); cmd != "" {
		return cmd
	}
	return formatCommandField(m["cmd"])
}

func formatCommandField(v any) string {
	switch c := v.(type) {
	case string:
		return strings.TrimSpace(c)
	case []any:
		parts := make([]string, 0, len(c))
		for _, elem := range c {
			if s, ok := elem.(string); ok && s != "" {
				parts = append(parts, s)
			}
		}
		return strings.TrimSpace(strings.Join(parts, " "))
	default:
		return ""
	}
}

func appendParagraph(existing, addition string) string {
	if strings.TrimSpace(existing) == "" {
		return addition
	}
	return existing + "\n\n" + addition
}

func isBase64BinaryString(s string) bool {
	if len(s) < 16 {
		return false
	}
	trimmed := strings.TrimSpace(s)
	lowerPrefix := strings.ToLower(trimmed[:min(len(trimmed), 128)])
	if strings.HasPrefix(lowerPrefix, "data:") {
		if comma := strings.IndexByte(lowerPrefix, ','); comma > len("data:") {
			if strings.Contains(lowerPrefix[len("data:"):comma], ";base64") {
				return true
			}
		}
	}
	if len(trimmed) < 256 {
		return false
	}
	for i := range 256 {
		b := trimmed[i]
		if !((b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '+' || b == '/' || b == '=' || b == '-' || b == '_') {
			return false
		}
	}
	return true
}
