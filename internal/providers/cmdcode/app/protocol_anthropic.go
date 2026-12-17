package app

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
)

type anthropicMessagesRequest struct {
	Model       string          `json:"model"`
	System      json.RawMessage `json:"system,omitempty"`
	Messages    []anthropicMsg  `json:"messages"`
	MaxTokens   int             `json:"max_tokens,omitempty"`
	Temperature *float64        `json:"temperature,omitempty"`
	Stream      bool            `json:"stream,omitempty"`
	Tools       []anthropicTool `json:"tools,omitempty"`
	ToolChoice  json.RawMessage `json:"tool_choice,omitempty"`
	Thinking    *struct {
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

func (rt *Runtime) HandleAnthropicMessages(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxChatRequestBytes)

	var req anthropicMessagesRequest
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "bad request body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Model) == "" {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	resolvedModel, ok := rt.resolveAndValidateModel(req.Model)
	if !ok {
		writeAnthropicError(w, http.StatusNotFound, "not_found_error", fmt.Sprintf("model %q is not available", req.Model))
		return
	}
	req.Model = resolvedModel
	if len(req.Messages) == 0 {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "messages is required")
		return
	}

	chatReq, err := anthropicToChatRequestWithCatalog(&req, rt.catalog)
	if err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}

	ctx := enrichRequestContext(r)
	resp, acct, err := rt.cc.Send(ctx, chatReq, scope)
	if err != nil {
		rt.writeAnthropicSendError(w, err)
		return
	}

	rec := rt.usage.RecorderFor(acct, clientKeyIDFrom(r.Context()))
	if req.Stream {
		rt.handleAnthropicStream(w, resp, req.Model, rec)
	} else {
		rt.handleAnthropicNonStream(w, resp, req.Model, rec)
	}
	if err := rt.usage.Save(); err != nil {
		rt.logf("[CmdCode] Save usage failed: %v", err)
	}
}

func (rt *Runtime) writeAnthropicSendError(w http.ResponseWriter, err error) {
	var invalid *invalidRequestError
	if errors.As(err, &invalid) {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", invalid.Error())
		return
	}
	var upstreamErr *upstreamAPIError
	if errors.As(err, &upstreamErr) {
		if !isUpgradeRequiredError(upstreamErr) {
			rt.logf("[CmdCode] Anthropic bridge upstream failed: %s", formatUpstreamErrorForLog(upstreamErr))
		}
		if upstreamErr.RetryAfter != "" {
			w.Header().Set("Retry-After", upstreamErr.RetryAfter)
		}
		if upstreamErr.RequestID != "" {
			w.Header().Set("x-request-id", upstreamErr.RequestID)
		}
		writeAnthropicError(w, upstreamErr.Status, mapAnthropicErrorType(upstreamErr.Status), upstreamErr.Message)
		return
	}
	rt.logf("[CmdCode] Anthropic bridge upstream failed: %s", sanitizeLogField(err.Error()))
	writeAnthropicError(w, http.StatusBadGateway, "api_error", "upstream error: "+err.Error())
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

func writeAnthropicError(w http.ResponseWriter, status int, errType, message string) {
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

func anthropicToChatRequest(req *anthropicMessagesRequest) (*ChatRequest, error) {
	return anthropicToChatRequestWithCatalog(req, nil)
}

func resolveAnthropicThinkingEffort(thinkingType string, budget int, model string, catalog *CatalogStore) string {
	normType := strings.ToLower(strings.TrimSpace(thinkingType))
	var supported []string
	if catalog != nil {
		if info, ok := catalog.Lookup(catalog.ResolveCanonical(model)); ok {
			supported = info.ReasoningEfforts
		}
	}
	hasSupported := func(candidate string) bool {
		for _, allowed := range supported {
			if strings.EqualFold(strings.TrimSpace(allowed), candidate) {
				return true
			}
		}
		return false
	}
	switch normType {
	case "disabled":
		if len(supported) == 0 || hasSupported("off") {
			return "off"
		}
		return ""
	case "adaptive":
		if len(supported) == 0 || hasSupported("medium") {
			return "medium"
		}
		for _, allowed := range supported {
			if trimmed := strings.TrimSpace(allowed); trimmed != "" && !strings.EqualFold(trimmed, "off") {
				return strings.ToLower(trimmed)
			}
		}
		return ""
	case "enabled":
		desired := "high"
		switch {
		case budget > 0 && budget <= 4096:
			desired = "low"
		case budget <= 16384:
			desired = "medium"
		}
		if len(supported) == 0 || hasSupported(desired) {
			return desired
		}
		for _, fallback := range []string{"medium", "low", "high", "xhigh", "max"} {
			if hasSupported(fallback) {
				return fallback
			}
		}
		for _, allowed := range supported {
			if trimmed := strings.TrimSpace(allowed); trimmed != "" && !strings.EqualFold(trimmed, "off") {
				return strings.ToLower(trimmed)
			}
		}
		return ""
	default:
		return ""
	}
}

func anthropicToChatRequestWithCatalog(req *anthropicMessagesRequest, catalog *CatalogStore) (*ChatRequest, error) {
	msgs := make([]Message, 0, len(req.Messages)+1)

	if sysText, err := parseAnthropicSystem(req.System); err != nil {
		return nil, err
	} else if sysText != "" {
		msgs = append(msgs, Message{Role: "system", Content: TextContent(sysText)})
	}

	for _, m := range req.Messages {
		converted, err := convertAnthropicMessage(m)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, converted...)
	}

	tools := make([]Tool, 0, len(req.Tools))
	for _, t := range req.Tools {
		if strings.TrimSpace(t.Name) == "" {
			continue
		}
		tools = append(tools, Tool{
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
		return nil, err
	}

	effort := ""
	if req.Thinking != nil {
		effort = resolveAnthropicThinkingEffort(req.Thinking.Type, req.Thinking.BudgetTokens, req.Model, catalog)
	}

	return &ChatRequest{
		Model:               req.Model,
		Messages:            msgs,
		Stream:              req.Stream,
		MaxCompletionTokens: req.MaxTokens,
		Tools:               tools,
		ToolChoice:          toolChoice,
		Temperature:         req.Temperature,
		ReasoningEffort:     effort,
	}, nil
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
		return "", fmt.Errorf("system must be a string or an array of text blocks")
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
			return nil, fmt.Errorf("tool_choice type 'tool' requires a name")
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

func convertAnthropicMessage(m anthropicMsg) ([]Message, error) {
	role := strings.TrimSpace(m.Role)
	if role != "user" && role != "assistant" {
		return nil, fmt.Errorf("unsupported message role %q", m.Role)
	}
	trimmed := bytes.TrimSpace(m.Content)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return []Message{{Role: role, Content: TextContent("")}}, nil
	}
	var str string
	if err := json.Unmarshal(trimmed, &str); err == nil {
		return []Message{{Role: role, Content: TextContent(str)}}, nil
	}

	var blocks []anthropicBlock
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&blocks); err != nil {
		return nil, fmt.Errorf("message content must be a string or an array of content blocks")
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
					Function: CallFunc{
						Name:      strings.TrimSpace(b.Name),
						Arguments: args,
					},
				})
			}
		}
		msg := Message{
			Role:             "assistant",
			ReasoningContent: thinking.String(),
			ToolCalls:        toolCalls,
		}
		if len(parts) == 1 && parts[0].Type == "text" {
			msg.Content = TextContent(parts[0].Text)
		} else if len(parts) > 0 {
			msg.Content = PartsContent(parts...)
		}
		return []Message{msg}, nil
	}

	// User role: separate tool_result blocks into tool messages and preserve remaining user parts.
	var out []Message
	var userParts []ContentPart
	for _, b := range blocks {
		switch b.Type {
		case "tool_result":
			content, err := parseAnthropicToolResultContent(b.Content)
			if err != nil {
				return nil, fmt.Errorf("tool_result %q: %w", b.ToolUseID, err)
			}
			out = append(out, Message{
				Role:       "tool",
				ToolCallID: strings.TrimSpace(b.ToolUseID),
				Content:    content,
			})
		case "text":
			userParts = append(userParts, ContentPart{Type: "text", Text: b.Text})
		case "image":
			imgURL, err := parseAnthropicImageSource(b.Source)
			if err != nil {
				return nil, err
			}
			userParts = append(userParts, ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: imgURL}})
		default:
			return nil, fmt.Errorf("unsupported anthropic content block type %q", b.Type)
		}
	}
	if len(userParts) > 0 {
		out = append(out, Message{Role: "user", Content: PartsContent(userParts...)})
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
		return MessageContent{}, fmt.Errorf("tool_result content must be string or block array")
	}
	parts := make([]ContentPart, 0, len(blocks))
	for _, b := range blocks {
		switch b.Type {
		case "text":
			parts = append(parts, ContentPart{Type: "text", Text: b.Text})
		case "image":
			imgURL, err := parseAnthropicImageSource(b.Source)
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

func parseAnthropicImageSource(raw json.RawMessage) (string, error) {
	var src struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
		URL       string `json:"url"`
	}
	if err := json.Unmarshal(raw, &src); err != nil {
		return "", fmt.Errorf("image source must be an object")
	}
	if src.URL != "" {
		return src.URL, nil
	}
	if src.Data == "" {
		return "", fmt.Errorf("image source requires data or url")
	}
	mt := src.MediaType
	if mt == "" {
		mt = "image/png"
	}
	return "data:" + mt + ";base64," + src.Data, nil
}

func anthropicStopReason(finishReason string, hasToolCalls, truncated bool) string {
	resolved := resolveFinishReason(finishReason, hasToolCalls, truncated)
	switch resolved {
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

func buildAnthropicUsage(n *ccEventNormalizer) map[string]any {
	prompt, completion, cacheRead, cacheWrite := n.Usage()
	return map[string]any{
		"input_tokens":                prompt,
		"output_tokens":               completion,
		"cache_read_input_tokens":     cacheRead,
		"cache_creation_input_tokens": cacheWrite,
	}
}

func (rt *Runtime) handleAnthropicNonStream(w http.ResponseWriter, resp *http.Response, model string, usage usageRecorder) {
	normalizer := newCCEventNormalizer()
	defer func() {
		prompt, completion, cacheRead, cacheWrite := normalizer.Usage()
		usage.Record(prompt, completion, cacheRead, cacheWrite)
	}()

	var textBuf strings.Builder
	var thinkingBuf strings.Builder
	var toolCalls toolCallDeduper
	var finishReason string
	var truncated bool

	endKind, err := parseStreamEvents(resp, func(ev CCStreamEvent) error {
		events, err := normalizer.Consume(ev)
		if err != nil {
			return err
		}
		for _, event := range events {
			switch event.kind {
			case normalizedText:
				if textBuf.Len()+thinkingBuf.Len()+len(event.text) > maxBufferedResponseBytes {
					return fmt.Errorf("non-stream response exceeds %d bytes", maxBufferedResponseBytes)
				}
				textBuf.WriteString(event.text)
			case normalizedReasoning:
				if textBuf.Len()+thinkingBuf.Len()+len(event.text) > maxBufferedResponseBytes {
					return fmt.Errorf("non-stream response exceeds %d bytes", maxBufferedResponseBytes)
				}
				thinkingBuf.WriteString(event.text)
			case normalizedToolCall:
				if event.toolCall != nil {
					if err := validateToolCall(*event.toolCall); err != nil {
						return err
					}
					toolCalls.Add(*event.toolCall)
				}
			case normalizedFinish:
				finishReason = event.finishReason
				truncated = event.truncated
			}
		}
		return nil
	})

	if err != nil {
		rt.logf("[CmdCode] Anthropic non-stream parse failed: %v", err)
		writeAnthropicError(w, http.StatusBadGateway, "api_error", "upstream stream error: "+err.Error())
		return
	}
	if !normalizer.finished {
		msg := "upstream connection closed before a finish event"
		if endKind == streamEndDone {
			msg = "upstream sent [DONE] before a finish event"
		}
		rt.logf("[CmdCode] %s", msg)
		writeAnthropicError(w, http.StatusBadGateway, "api_error", msg)
		return
	}
	if finishReason == "tool_calls" && len(toolCalls.kept) == 0 {
		writeAnthropicError(w, http.StatusBadGateway, "api_error", "finish reason tool_calls contained no valid tool calls")
		return
	}

	content := make([]map[string]any, 0, 2+len(toolCalls.kept))
	if thinkingBuf.Len() > 0 {
		content = append(content, map[string]any{
			"type":     "thinking",
			"thinking": thinkingBuf.String(),
		})
	}
	if textBuf.Len() > 0 || (thinkingBuf.Len() == 0 && len(toolCalls.kept) == 0) {
		content = append(content, map[string]any{
			"type": "text",
			"text": textBuf.String(),
		})
	}
	for _, tc := range toolCalls.kept {
		inputObj, ok := decodeToolInputObject(tc.Function.Arguments, 0)
		if !ok {
			writeAnthropicError(w, http.StatusBadGateway, "api_error", "invalid tool arguments")
			return
		}
		content = append(content, map[string]any{
			"type":  "tool_use",
			"id":    tc.ID,
			"name":  tc.Function.Name,
			"input": inputObj,
		})
	}

	res := map[string]any{
		"id":            genPrefixedID("msg_"),
		"type":          "message",
		"role":          "assistant",
		"model":         model,
		"content":       content,
		"stop_reason":   anthropicStopReason(finishReason, len(toolCalls.kept) > 0, truncated),
		"stop_sequence": nil,
		"usage":         buildAnthropicUsage(normalizer),
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

func (rt *Runtime) handleAnthropicStream(w http.ResponseWriter, resp *http.Response, model string, usage usageRecorder) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeAnthropicError(w, http.StatusInternalServerError, "api_error", "streaming not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	msgID := genPrefixedID("msg_")
	emit := func(eventType string, payload map[string]any) {
		raw, _ := json.Marshal(payload)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, raw)
		flusher.Flush()
	}

	normalizer := newCCEventNormalizer()
	defer func() {
		prompt, completion, cacheRead, cacheWrite := normalizer.Usage()
		usage.Record(prompt, completion, cacheRead, cacheWrite)
	}()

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
		toolCalls     toolCallDeduper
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
		var block map[string]any
		if kind == "thinking" {
			block = map[string]any{"type": "thinking", "thinking": ""}
		} else {
			block = map[string]any{"type": "text", "text": ""}
		}
		emit("content_block_start", map[string]any{
			"type":          "content_block_start",
			"index":         openBlockIdx,
			"content_block": block,
		})
	}

	failStream := func(errType, message string) {
		if done {
			return
		}
		done = true
		emit("error", map[string]any{
			"type": "error",
			"error": map[string]any{
				"type":    errType,
				"message": message,
			},
		})
	}

	endKind, err := parseStreamEvents(resp, func(ev CCStreamEvent) error {
		events, err := normalizer.Consume(ev)
		if err != nil {
			return err
		}
		for _, event := range events {
			switch event.kind {
			case normalizedReasoning:
				if event.text == "" || done {
					continue
				}
				ensureBlock("thinking")
				emit("content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": openBlockIdx,
					"delta": map[string]any{
						"type":     "thinking_delta",
						"thinking": event.text,
					},
				})

			case normalizedReasoningEnd:
				if openBlockType == "thinking" {
					closeOpenBlock()
				}

			case normalizedText:
				if event.text == "" || done {
					continue
				}
				ensureBlock("text")
				emit("content_block_delta", map[string]any{
					"type":  "content_block_delta",
					"index": openBlockIdx,
					"delta": map[string]any{
						"type": "text_delta",
						"text": event.text,
					},
				})

			case normalizedTextEnd:
				if openBlockType == "text" {
					closeOpenBlock()
				}

			case normalizedToolCall:
				if event.toolCall != nil {
					if err := validateToolCall(*event.toolCall); err != nil {
						return err
					}
					toolCalls.Add(*event.toolCall)
				}

			case normalizedFinish:
				if done {
					continue
				}
				if event.finishReason == "tool_calls" && len(toolCalls.kept) == 0 {
					return fmt.Errorf("finish reason tool_calls contained no valid tool calls")
				}
				closeOpenBlock()
				for _, tc := range toolCalls.kept {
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
						"stop_reason":   anthropicStopReason(event.finishReason, len(toolCalls.kept) > 0, event.truncated),
						"stop_sequence": nil,
					},
					"usage": buildAnthropicUsage(normalizer),
				})
				emit("message_stop", map[string]any{"type": "message_stop"})
				done = true
			}
		}
		return nil
	})

	if err != nil {
		rt.logf("[CmdCode] Anthropic stream parse failed: %v", err)
		failStream("api_error", "upstream stream error: "+err.Error())
	} else if !done {
		msg := "upstream connection closed before a finish event"
		if endKind == streamEndDone {
			msg = "upstream sent [DONE] before a finish event"
		}
		rt.logf("[CmdCode] %s", msg)
		failStream("api_error", msg)
	}
}
