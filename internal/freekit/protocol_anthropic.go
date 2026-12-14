package freekit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

type anthropicMessagesRequest struct {
	Model         string          `json:"model"`
	System        json.RawMessage `json:"system,omitempty"`
	Messages      []anthropicMsg  `json:"messages"`
	MaxTokens     int             `json:"max_tokens,omitempty"`
	Temperature   *float64        `json:"temperature,omitempty"`
	TopP          *float64        `json:"top_p,omitempty"`
	StopSequences []string        `json:"stop_sequences,omitempty"`
	Stream        bool            `json:"stream,omitempty"`
	Tools         []anthropicTool `json:"tools,omitempty"`
	ToolChoice    json.RawMessage `json:"tool_choice,omitempty"`
	Thinking      *struct {
		Type         string `json:"type"`
		BudgetTokens int    `json:"budget_tokens,omitempty"`
	} `json:"thinking,omitempty"`
}

type anthropicMsg struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	InputSchema map[string]any `json:"input_schema,omitempty"`
}

type anthropicBlock struct {
	Type      string          `json:"type"`
	Text      string          `json:"text,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	Source    json.RawMessage `json:"source,omitempty"`
}

// DecodeAnthropicRequest decodes an Anthropic /v1/messages JSON payload into ChatRequest IR.
func DecodeAnthropicRequest(data []byte) (*ChatRequest, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "request body must be a JSON object"}
	}
	var req anthropicMessagesRequest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "malformed JSON request: " + err.Error()}
	}
	if strings.TrimSpace(req.Model) == "" {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "model is required"}
	}
	if len(req.Messages) == 0 {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "messages is required"}
	}

	msgs := make([]ChatMessage, 0, len(req.Messages)+1)
	sysText, err := parseAnthropicSystem(req.System)
	if err != nil {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: err.Error()}
	}
	if sysText != "" {
		msgs = append(msgs, ChatMessage{Role: "system", Content: TextContent(sysText)})
	}
	for _, m := range req.Messages {
		converted, err := convertAnthropicMessage(m)
		if err != nil {
			return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: err.Error()}
		}
		msgs = append(msgs, converted...)
	}

	tools := make([]ToolDef, 0, len(req.Tools))
	for _, t := range req.Tools {
		if strings.TrimSpace(t.Name) == "" {
			continue
		}
		tools = append(tools, ToolDef{
			Type: "function",
			Function: ToolFunction{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  t.InputSchema,
			},
		})
	}

	toolChoice, err := convertAnthropicToolChoice(req.ToolChoice)
	if err != nil {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: err.Error()}
	}

	var effort string
	var budget int
	var enableThinking *bool
	if req.Thinking != nil {
		switch strings.ToLower(strings.TrimSpace(req.Thinking.Type)) {
		case "enabled":
			v := true
			enableThinking = &v
			budget = req.Thinking.BudgetTokens
			switch {
			case budget > 0 && budget <= 4096:
				effort = "low"
			case budget > 4096 && budget <= 16384:
				effort = "medium"
			default:
				effort = "high"
			}
		case "adaptive":
			v := true
			enableThinking = &v
			effort = "medium"
		case "disabled":
			v := false
			enableThinking = &v
			effort = "none"
		}
	}

	return &ChatRequest{
		Model:               strings.TrimSpace(req.Model),
		Messages:            msgs,
		Stream:              req.Stream,
		MaxCompletionTokens: req.MaxTokens,
		Temperature:         req.Temperature,
		TopP:                req.TopP,
		Stop:                req.StopSequences,
		Tools:               tools,
		ToolChoice:          toolChoice,
		ReasoningEffort:     effort,
		ReasoningBudget:     budget,
		EnableThinking:      enableThinking,
	}, nil
}

// EncodeAnthropicResponse converts a ChatResponse IR into an Anthropic /v1/messages JSON map.
func EncodeAnthropicResponse(resp *ChatResponse, model string) map[string]any {
	if resp == nil {
		resp = &ChatResponse{}
	}
	if model == "" {
		model = resp.Model
	}
	id := resp.ID
	if id == "" || !strings.HasPrefix(id, "msg_") {
		id = GenPrefixedID("msg_")
	}
	content := make([]map[string]any, 0, 2+len(resp.ToolCalls))
	if resp.ReasoningContent != "" {
		content = append(content, map[string]any{
			"type":     "thinking",
			"thinking": resp.ReasoningContent,
		})
	}
	if resp.Content != "" || (resp.ReasoningContent == "" && len(resp.ToolCalls) == 0) {
		content = append(content, map[string]any{
			"type": "text",
			"text": resp.Content,
		})
	}
	for _, tc := range resp.ToolCalls {
		inputObj := map[string]any{}
		if strings.TrimSpace(tc.Function.Arguments) != "" {
			_ = json.Unmarshal([]byte(tc.Function.Arguments), &inputObj)
		}
		content = append(content, map[string]any{
			"type":  "tool_use",
			"id":    tc.ID,
			"name":  tc.Function.Name,
			"input": inputObj,
		})
	}

	return map[string]any{
		"id":            id,
		"type":          "message",
		"role":          "assistant",
		"model":         model,
		"content":       content,
		"stop_reason":   anthropicStopReason(resp.FinishReason, len(resp.ToolCalls) > 0),
		"stop_sequence": nil,
		"usage":         buildAnthropicUsageMap(resp.Usage),
	}
}

// WriteAnthropicResponse writes a non-streaming Anthropic Messages JSON response.
func WriteAnthropicResponse(w http.ResponseWriter, resp *ChatResponse, model string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(EncodeAnthropicResponse(resp, model))
}

// WriteAnthropicStream writes ordered Anthropic SSE events (message_start -> message_stop)
// and emits an in-band SSE error event on mid-stream failure.
func WriteAnthropicStream(w http.ResponseWriter, stream UpstreamStream, model string) (*UsageInfo, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteAnthropicError(w, http.StatusInternalServerError, "api_error", "streaming not supported")
		return nil, errors.New("streaming not supported")
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	msgID := GenPrefixedID("msg_")
	emit := func(eventType string, payload map[string]any) {
		raw, _ := json.Marshal(payload)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, raw)
		flusher.Flush()
	}

	emit("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            msgID,
			"type":          "message",
			"role":          "assistant",
			"model":         model,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":  0,
				"output_tokens": 0,
			},
		},
	})

	var (
		nextBlockIdx  int
		openBlockType string
		openBlockIdx  int
		tools         toolCallAccumulator
		usage         UsageInfo
		finishReason  string
		done          bool
	)

	closeOpenBlock := func() {
		if openBlockType == "" {
			return
		}
		emit("content_block_stop", map[string]any{
			"type":  "content_block_stop",
			"index": openBlockIdx,
		})
		openBlockType = ""
	}

	ensureBlock := func(kind string) {
		if openBlockType == kind {
			return
		}
		closeOpenBlock()
		openBlockIdx = nextBlockIdx
		nextBlockIdx++
		openBlockType = kind
		block := map[string]any{"type": "text", "text": ""}
		if kind == "thinking" {
			block = map[string]any{"type": "thinking", "thinking": ""}
		}
		emit("content_block_start", map[string]any{
			"type":          "content_block_start",
			"index":         openBlockIdx,
			"content_block": block,
		})
	}

	emitInBandError := func(errType, message string) {
		if done {
			return
		}
		done = true
		closeOpenBlock()
		emit("error", map[string]any{
			"type": "error",
			"error": map[string]any{
				"type":    errType,
				"message": message,
			},
		})
	}

	for {
		delta, err := stream.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			emitInBandError("api_error", err.Error())
			return &usage, err
		}
		if delta.Error != nil {
			emitInBandError(mapAnthropicErrorType(delta.Error.StatusCode), delta.Error.Message)
			return &usage, delta.Error
		}
		if delta.Usage != nil {
			mergeUsageInfo(&usage, *delta.Usage)
		}
		if delta.ReasoningContent != "" {
			ensureBlock("thinking")
			emit("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": openBlockIdx,
				"delta": map[string]any{
					"type":     "thinking_delta",
					"thinking": delta.ReasoningContent,
				},
			})
		}
		if delta.Content != "" {
			ensureBlock("text")
			emit("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": openBlockIdx,
				"delta": map[string]any{
					"type": "text_delta",
					"text": delta.Content,
				},
			})
		}
		for _, tc := range delta.ToolCalls {
			tools.AddDelta(tc)
		}
		if delta.FinishReason != "" {
			finishReason = delta.FinishReason
		}
	}

	if !done {
		closeOpenBlock()
		kept := tools.Finalize()
		for _, tc := range kept {
			idx := nextBlockIdx
			nextBlockIdx++
			emit("content_block_start", map[string]any{
				"type":  "content_block_start",
				"index": idx,
				"content_block": map[string]any{
					"type":  "tool_use",
					"id":    tc.ID,
					"name":  tc.Function.Name,
					"input": map[string]any{},
				},
			})
			emit("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": idx,
				"delta": map[string]any{
					"type":         "input_json_delta",
					"partial_json": tc.Function.Arguments,
				},
			})
			emit("content_block_stop", map[string]any{
				"type":  "content_block_stop",
				"index": idx,
			})
		}
		emit("message_delta", map[string]any{
			"type": "message_delta",
			"delta": map[string]any{
				"stop_reason":   anthropicStopReason(finishReason, len(kept) > 0),
				"stop_sequence": nil,
			},
			"usage": buildAnthropicUsageMap(usage),
		})
		emit("message_stop", map[string]any{"type": "message_stop"})
	}
	return &usage, nil
}

// WriteAnthropicError writes an Anthropic-formatted JSON error payload.
func WriteAnthropicError(w http.ResponseWriter, status int, errType, message string) {
	if errType == "" {
		errType = mapAnthropicErrorType(status)
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    errType,
			"message": message,
		},
	})
}

func mapAnthropicErrorType(status int) string {
	switch status {
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	case http.StatusServiceUnavailable:
		return "overloaded_error"
	default:
		return "api_error"
	}
}

func anthropicStopReason(finishReason string, hasToolCalls bool) string {
	switch resolveFinishReason(finishReason, hasToolCalls) {
	case "tool_calls":
		return "tool_use"
	case "length":
		return "max_tokens"
	case "content_filter":
		return "refusal"
	default:
		return "end_turn"
	}
}

func buildAnthropicUsageMap(u UsageInfo) map[string]any {
	return map[string]any{
		"input_tokens":                u.PromptTokens,
		"output_tokens":               u.CompletionTokens,
		"cache_read_input_tokens":     u.CachedTokens,
		"cache_creation_input_tokens": u.CacheCreationTokens,
	}
}

func parseAnthropicSystem(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return s, nil
	}
	var blocks []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(trimmed, &blocks); err != nil {
		return "", errors.New("system must be a string or an array of text blocks")
	}
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		if b.Text != "" {
			parts = append(parts, b.Text)
		}
	}
	return strings.Join(parts, "\n"), nil
}

func convertAnthropicToolChoice(raw json.RawMessage) (json.RawMessage, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var tc struct {
		Type string `json:"type"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(trimmed, &tc); err != nil {
		return nil, fmt.Errorf("invalid tool_choice: %w", err)
	}
	switch strings.ToLower(strings.TrimSpace(tc.Type)) {
	case "", "auto":
		return json.RawMessage(`"auto"`), nil
	case "any":
		return json.RawMessage(`"required"`), nil
	case "none":
		return json.RawMessage(`"none"`), nil
	case "tool":
		if strings.TrimSpace(tc.Name) == "" {
			return nil, errors.New("tool_choice type 'tool' requires a name")
		}
		b, _ := json.Marshal(map[string]any{
			"type":     "function",
			"function": map[string]string{"name": strings.TrimSpace(tc.Name)},
		})
		return b, nil
	default:
		return nil, fmt.Errorf("unsupported tool_choice type %q", tc.Type)
	}
}

func convertAnthropicMessage(m anthropicMsg) ([]ChatMessage, error) {
	role := strings.TrimSpace(m.Role)
	if role != "user" && role != "assistant" {
		return nil, fmt.Errorf("unsupported message role %q", m.Role)
	}
	trimmed := bytes.TrimSpace(m.Content)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []ChatMessage{{Role: role, Content: TextContent("")}}, nil
	}
	var str string
	if err := json.Unmarshal(trimmed, &str); err == nil {
		return []ChatMessage{{Role: role, Content: TextContent(str)}}, nil
	}

	var blocks []anthropicBlock
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&blocks); err != nil {
		return nil, errors.New("message content must be a string or an array of content blocks")
	}

	if role == "assistant" {
		var parts []ContentPart
		var thinking strings.Builder
		var toolCalls []ToolCall
		for _, b := range blocks {
			switch b.Type {
			case "text":
				if b.Text != "" {
					parts = append(parts, ContentPart{Type: "text", Text: b.Text})
				}
			case "thinking":
				thinking.WriteString(b.Thinking)
			case "tool_use":
				args := "{}"
				if trimmedIn := bytes.TrimSpace(b.Input); len(trimmedIn) > 0 && !bytes.Equal(trimmedIn, []byte("null")) {
					args = string(trimmedIn)
				}
				toolCalls = append(toolCalls, ToolCall{
					ID:   strings.TrimSpace(b.ID),
					Type: "function",
					Function: ToolCallFunc{
						Name:      strings.TrimSpace(b.Name),
						Arguments: args,
					},
				})
			}
		}
		msg := ChatMessage{
			Role:             "assistant",
			ReasoningContent: thinking.String(),
			ToolCalls:        toolCalls,
		}
		if len(parts) == 1 && parts[0].Type == "text" {
			msg.Content = TextContent(parts[0].Text)
		} else if len(parts) > 0 {
			msg.Content = PartsContent(parts...)
		}
		return []ChatMessage{msg}, nil
	}

	var out []ChatMessage
	var userParts []ContentPart
	for _, b := range blocks {
		switch b.Type {
		case "tool_result":
			content, err := parseAnthropicToolResultContent(b.Content)
			if err != nil {
				return nil, fmt.Errorf("tool_result %q: %w", b.ToolUseID, err)
			}
			out = append(out, ChatMessage{
				Role:       "tool",
				ToolCallID: strings.TrimSpace(b.ToolUseID),
				Content:    content,
			})
		case "text":
			userParts = append(userParts, ContentPart{Type: "text", Text: b.Text})
		case "image":
			imgURL, err := parseAnthropicSourceURI(b.Source)
			if err != nil {
				return nil, err
			}
			userParts = append(userParts, ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: imgURL}})
		default:
			return nil, fmt.Errorf("unsupported anthropic content block type %q", b.Type)
		}
	}
	if len(userParts) > 0 {
		out = append(out, ChatMessage{Role: "user", Content: PartsContent(userParts...)})
	}
	return out, nil
}

func parseAnthropicToolResultContent(raw json.RawMessage) (MessageContent, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return TextContent(""), nil
	}
	var s string
	if err := json.Unmarshal(trimmed, &s); err == nil {
		return TextContent(s), nil
	}
	var blocks []anthropicBlock
	if err := json.Unmarshal(trimmed, &blocks); err != nil {
		return MessageContent{}, errors.New("tool_result content must be string or block array")
	}
	parts := make([]ContentPart, 0, len(blocks))
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, ContentPart{Type: "text", Text: b.Text})
		case "image":
			imgURL, err := parseAnthropicSourceURI(b.Source)
			if err != nil {
				return MessageContent{}, err
			}
			parts = append(parts, ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: imgURL}})
		default:
			return MessageContent{}, fmt.Errorf("unsupported tool_result block type %q", b.Type)
		}
	}
	return PartsContent(parts...), nil
}
