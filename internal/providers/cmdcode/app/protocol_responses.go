package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

type responsesRequest struct {
	Model           string          `json:"model"`
	Instructions    string          `json:"instructions,omitempty"`
	Input           json.RawMessage `json:"input"`
	Tools           []responsesTool `json:"tools,omitempty"`
	ToolChoice      json.RawMessage `json:"tool_choice,omitempty"`
	MaxOutputTokens int             `json:"max_output_tokens,omitempty"`
	Temperature     *float64        `json:"temperature,omitempty"`
	Stream          bool            `json:"stream,omitempty"`
	PromptCacheKey  string          `json:"prompt_cache_key,omitempty"`
	Reasoning       *struct {
		Effort string `json:"effort,omitempty"`
	} `json:"reasoning,omitempty"`
}

type responsesTool struct {
	Type        string         `json:"type"`
	Name        string         `json:"name,omitempty"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
	Function    *ToolFunction  `json:"function,omitempty"`
}

type responsesUsage struct {
	InputTokens        int `json:"input_tokens"`
	OutputTokens       int `json:"output_tokens"`
	TotalTokens        int `json:"total_tokens"`
	InputTokensDetails struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"input_tokens_details"`
}

func (rt *Runtime) HandleResponses(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxChatRequestBytes)

	var req responsesRequest
	dec := json.NewDecoder(r.Body)
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		rt.writeError(w, http.StatusBadRequest, "invalid_request_error", "bad request body: "+err.Error())
		return
	}
	if strings.TrimSpace(req.Model) == "" {
		rt.writeError(w, http.StatusBadRequest, "invalid_request_error", "model is required")
		return
	}
	resolvedModel, ok := rt.resolveAndValidateModel(req.Model)
	if !ok {
		rt.writeError(w, http.StatusNotFound, "invalid_request_error", fmt.Sprintf("model %q is not available", req.Model))
		return
	}
	req.Model = resolvedModel

	chatReq, err := responsesToChatRequest(&req)
	if err != nil {
		rt.writeError(w, http.StatusBadRequest, "invalid_request_error", err.Error())
		return
	}

	ctx := enrichRequestContext(r)
	resp, acct, err := rt.cc.Send(ctx, chatReq, scope)
	if err != nil {
		rt.writeSendError(w, err)
		return
	}

	rec := rt.usage.RecorderFor(acct, clientKeyIDFrom(r.Context()))
	if req.Stream {
		rt.handleResponsesStream(w, resp, req.Model, rec)
	} else {
		rt.handleResponsesNonStream(w, resp, req.Model, rec)
	}
	if err := rt.usage.Save(); err != nil {
		rt.logf("[CmdCode] Save usage failed: %v", err)
	}
}

func responsesToChatRequest(req *responsesRequest) (*ChatRequest, error) {
	msgs := make([]Message, 0, 4)
	if strings.TrimSpace(req.Instructions) != "" {
		msgs = append(msgs, Message{Role: "system", Content: TextContent(req.Instructions)})
	}

	rawInput := bytes.TrimSpace(req.Input)
	if len(rawInput) == 0 || bytes.Equal(rawInput, []byte("null")) {
		return nil, fmt.Errorf("input is required")
	}

	var inputStr string
	if err := json.Unmarshal(rawInput, &inputStr); err == nil {
		msgs = append(msgs, Message{Role: "user", Content: TextContent(inputStr)})
	} else {
		var items []json.RawMessage
		if err := json.Unmarshal(rawInput, &items); err != nil {
			return nil, fmt.Errorf("input must be a string or an array of input items")
		}
		for _, rawItem := range items {
			converted, err := convertResponsesInputItem(rawItem)
			if err != nil {
				return nil, err
			}
			msgs = append(msgs, converted...)
		}
	}
	msgs = mergeConsecutiveAssistantMessages(msgs)

	hasNonSystem := false
	for _, m := range msgs {
		if m.Role != "system" && m.Role != "developer" {
			hasNonSystem = true
			break
		}
	}
	if !hasNonSystem {
		return nil, fmt.Errorf("input must contain at least one non-system item")
	}

	tools := make([]Tool, 0, len(req.Tools))
	for _, t := range req.Tools {
		if t.Type != "" && t.Type != "function" {
			continue
		}
		fn := ToolFunction{
			Name:        t.Name,
			Description: t.Description,
			Parameters:  t.Parameters,
		}
		if t.Function != nil {
			if fn.Name == "" {
				fn.Name = t.Function.Name
			}
			if fn.Description == "" {
				fn.Description = t.Function.Description
			}
			if len(fn.Parameters) == 0 {
				fn.Parameters = t.Function.Parameters
			}
		}
		if strings.TrimSpace(fn.Name) == "" {
			continue
		}
		tools = append(tools, Tool{Type: "function", Function: fn})
	}

	effort := ""
	if req.Reasoning != nil {
		effort = strings.TrimSpace(req.Reasoning.Effort)
	}

	return &ChatRequest{
		Model:               req.Model,
		Messages:            msgs,
		Stream:              req.Stream,
		MaxCompletionTokens: req.MaxOutputTokens,
		Tools:               tools,
		ToolChoice:          req.ToolChoice,
		Temperature:         req.Temperature,
		ReasoningEffort:     effort,
		PromptCacheKey:      req.PromptCacheKey,
	}, nil
}

func convertResponsesInputItem(raw json.RawMessage) ([]Message, error) {
	var item struct {
		Type      string          `json:"type"`
		Role      string          `json:"role"`
		Content   json.RawMessage `json:"content"`
		CallID    string          `json:"call_id"`
		ID        string          `json:"id"`
		Name      string          `json:"name"`
		Arguments string          `json:"arguments"`
		Output    json.RawMessage `json:"output"`
		Summary   []struct {
			Text string `json:"text"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(raw, &item); err != nil {
		return nil, fmt.Errorf("invalid input item: %w", err)
	}

	switch item.Type {
	case "function_call":
		callID := strings.TrimSpace(item.CallID)
		if callID == "" {
			callID = strings.TrimSpace(item.ID)
		}
		args := strings.TrimSpace(item.Arguments)
		if args == "" {
			args = "{}"
		}
		return []Message{{
			Role: "assistant",
			ToolCalls: []ToolCall{{
				ID:   callID,
				Type: "function",
				Function: CallFunc{
					Name:      strings.TrimSpace(item.Name),
					Arguments: args,
				},
			}},
		}}, nil

	case "function_call_output":
		callID := strings.TrimSpace(item.CallID)
		content, err := decodeResponsesContent(item.Output)
		if err != nil {
			return nil, fmt.Errorf("function_call_output %q: %w", callID, err)
		}
		return []Message{{
			Role:       "tool",
			ToolCallID: callID,
			Name:       strings.TrimSpace(item.Name),
			Content:    content,
		}}, nil

	case "reasoning":
		var b strings.Builder
		for _, s := range item.Summary {
			b.WriteString(s.Text)
		}
		if b.Len() == 0 {
			return nil, nil
		}
		return []Message{{Role: "assistant", ReasoningContent: b.String()}}, nil

	case "", "message":
		role := strings.TrimSpace(item.Role)
		if role == "" {
			role = "user"
		}
		content, err := decodeResponsesContent(item.Content)
		if err != nil {
			return nil, err
		}
		return []Message{{Role: role, Content: content}}, nil

	default:
		if item.Role != "" {
			content, err := decodeResponsesContent(item.Content)
			if err != nil {
				return nil, err
			}
			return []Message{{Role: item.Role, Content: content}}, nil
		}
		return nil, fmt.Errorf("unsupported input item type %q", item.Type)
	}
}

func decodeResponsesContent(raw json.RawMessage) (MessageContent, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return TextContent(""), nil
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		return TextContent(text), nil
	}
	var rawParts []json.RawMessage
	if err := json.Unmarshal(trimmed, &rawParts); err != nil {
		return MessageContent{}, fmt.Errorf("content must be a string or an array of parts")
	}
	parts := make([]ContentPart, 0, len(rawParts))
	for _, rp := range rawParts {
		var p struct {
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			Refusal  string          `json:"refusal"`
			ImageURL json.RawMessage `json:"image_url"`
			Source   json.RawMessage `json:"source"`
		}
		if err := json.Unmarshal(rp, &p); err != nil {
			return MessageContent{}, fmt.Errorf("invalid content part: %w", err)
		}
		switch p.Type {
		case "input_text", "output_text", "text":
			parts = append(parts, ContentPart{Type: "text", Text: p.Text})
		case "refusal":
			refusalText := p.Refusal
			if refusalText == "" {
				refusalText = p.Text
			}
			parts = append(parts, ContentPart{Type: "text", Text: refusalText})
		case "input_image", "image_url", "image":
			var cp ContentPart
			if err := json.Unmarshal(rp, &cp); err != nil {
				return MessageContent{}, err
			}
			parts = append(parts, cp)
		default:
			return MessageContent{}, fmt.Errorf("unsupported responses content part type %q", p.Type)
		}
	}
	return PartsContent(parts...), nil
}

func mergeConsecutiveAssistantMessages(msgs []Message) []Message {
	if len(msgs) <= 1 {
		return msgs
	}
	out := make([]Message, 0, len(msgs))
	for _, cur := range msgs {
		n := len(out)
		if n == 0 || cur.Role != "assistant" || out[n-1].Role != "assistant" {
			out = append(out, cur)
			continue
		}
		prev := &out[n-1]
		prev.Content = mergeMessageContent(prev.Content, cur.Content)
		if cur.ReasoningContent != "" {
			if prev.ReasoningContent != "" {
				prev.ReasoningContent += "\n" + cur.ReasoningContent
			} else {
				prev.ReasoningContent = cur.ReasoningContent
			}
		}
		if len(cur.ToolCalls) > 0 {
			prev.ToolCalls = append(prev.ToolCalls, cur.ToolCalls...)
		}
	}
	return out
}

func mergeMessageContent(a, b MessageContent) MessageContent {
	aParts := contentToParts(a)
	bParts := contentToParts(b)
	if len(aParts) == 0 {
		return b
	}
	if len(bParts) == 0 {
		return a
	}
	combined := make([]ContentPart, 0, len(aParts)+len(bParts))
	combined = append(combined, aParts...)
	combined = append(combined, bParts...)
	return PartsContent(combined...)
}

func contentToParts(c MessageContent) []ContentPart {
	if parts := c.PartsValue(); len(parts) > 0 {
		return parts
	}
	if txt, ok := c.TextValue(); ok && txt != "" {
		return []ContentPart{{Type: "text", Text: txt}}
	}
	return nil
}

func responsesIncompleteStatus(finishReason string, truncated bool) (status, reason string) {
	resolved := resolveFinishReason(finishReason, false, truncated)
	switch {
	case truncated || resolved == "length":
		return "incomplete", "max_output_tokens"
	case resolved == "content_filter":
		return "incomplete", "content_filter"
	default:
		return "completed", ""
	}
}

func buildResponsesUsage(n *ccEventNormalizer) responsesUsage {
	prompt, completion, cacheRead, _ := n.Usage()
	u := responsesUsage{
		InputTokens:  prompt,
		OutputTokens: completion,
		TotalTokens:  prompt + completion,
	}
	u.InputTokensDetails.CachedTokens = cacheRead
	return u
}

func (rt *Runtime) handleResponsesNonStream(w http.ResponseWriter, resp *http.Response, model string, usage usageRecorder) {
	normalizer := newCCEventNormalizer()
	defer func() {
		prompt, completion, cacheRead, cacheWrite := normalizer.Usage()
		usage.Record(prompt, completion, cacheRead, cacheWrite)
	}()

	var textBuf strings.Builder
	var reasoningBuf strings.Builder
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
				if textBuf.Len()+reasoningBuf.Len()+len(event.text) > maxBufferedResponseBytes {
					return fmt.Errorf("non-stream response exceeds %d bytes", maxBufferedResponseBytes)
				}
				textBuf.WriteString(event.text)
			case normalizedReasoning:
				if textBuf.Len()+reasoningBuf.Len()+len(event.text) > maxBufferedResponseBytes {
					return fmt.Errorf("non-stream response exceeds %d bytes", maxBufferedResponseBytes)
				}
				reasoningBuf.WriteString(event.text)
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
		rt.logf("[CmdCode] Responses non-stream parse failed: %v", err)
		rt.writeErrorWithCode(w, http.StatusBadGateway, "server_error", "upstream_stream_error", "upstream stream error: "+err.Error())
		return
	}
	if !normalizer.finished {
		msg := "upstream connection closed before a finish event"
		if endKind == streamEndDone {
			msg = "upstream sent [DONE] before a finish event"
		}
		rt.logf("[CmdCode] %s", msg)
		rt.writeErrorWithCode(w, http.StatusBadGateway, "server_error", "upstream_stream_incomplete", msg)
		return
	}
	if finishReason == "tool_calls" && len(toolCalls.kept) == 0 {
		rt.writeErrorWithCode(w, http.StatusBadGateway, "server_error", "invalid_tool_call", "finish reason tool_calls contained no valid tool calls")
		return
	}

	output := make([]map[string]any, 0, 2+len(toolCalls.kept))
	if reasoningBuf.Len() > 0 {
		output = append(output, map[string]any{
			"id":     genPrefixedID("rs_"),
			"type":   "reasoning",
			"status": "completed",
			"summary": []map[string]any{{
				"type": "summary_text",
				"text": reasoningBuf.String(),
			}},
		})
	}
	if textBuf.Len() > 0 || len(toolCalls.kept) == 0 {
		output = append(output, map[string]any{
			"id":     genPrefixedID("msg_"),
			"type":   "message",
			"status": "completed",
			"role":   "assistant",
			"content": []map[string]any{{
				"type":        "output_text",
				"text":        textBuf.String(),
				"annotations": []any{},
			}},
		})
	}
	for _, tc := range toolCalls.kept {
		output = append(output, map[string]any{
			"id":        genPrefixedID("fc_"),
			"type":      "function_call",
			"status":    "completed",
			"call_id":   tc.ID,
			"name":      tc.Function.Name,
			"arguments": tc.Function.Arguments,
		})
	}

	status, reason := responsesIncompleteStatus(finishReason, truncated)
	var incompleteDetails any
	if status == "incomplete" {
		incompleteDetails = map[string]any{"reason": reason}
	}

	payload := map[string]any{
		"id":                 genPrefixedID("resp_"),
		"object":             "response",
		"created_at":         time.Now().Unix(),
		"status":             status,
		"model":              model,
		"output":             output,
		"output_text":        textBuf.String(),
		"usage":              buildResponsesUsage(normalizer),
		"incomplete_details": incompleteDetails,
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(payload)
}

func (rt *Runtime) handleResponsesStream(w http.ResponseWriter, resp *http.Response, model string, usage usageRecorder) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		rt.writeError(w, http.StatusInternalServerError, "server_error", "streaming not supported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	respID := genPrefixedID("resp_")
	createdAt := time.Now().Unix()
	seq := 0
	emit := func(eventType string, body map[string]any) {
		body["type"] = eventType
		body["sequence_number"] = seq
		seq++
		raw, _ := json.Marshal(body)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventType, raw)
		flusher.Flush()
	}

	normalizer := newCCEventNormalizer()
	defer func() {
		prompt, completion, cacheRead, cacheWrite := normalizer.Usage()
		usage.Record(prompt, completion, cacheRead, cacheWrite)
	}()

	baseResp := func(status string, output []map[string]any, u *responsesUsage, errObj any) map[string]any {
		m := map[string]any{
			"id":         respID,
			"object":     "response",
			"created_at": createdAt,
			"status":     status,
			"model":      model,
			"output":     output,
		}
		if u != nil {
			m["usage"] = u
		}
		if errObj != nil {
			m["error"] = errObj
		}
		return m
	}

	emit("response.created", map[string]any{"response": baseResp("in_progress", []map[string]any{}, nil, nil)})
	emit("response.in_progress", map[string]any{"response": baseResp("in_progress", []map[string]any{}, nil, nil)})

	var (
		nextOutputIdx   int
		completedOutput []map[string]any

		reasoningOpen bool
		reasoningID   string
		reasoningIdx  int
		reasoningBuf  strings.Builder

		msgOpen       bool
		msgID         string
		msgIdx        int
		textBuf       strings.Builder
		allOutputText strings.Builder

		collectedToolCalls toolCallDeduper
		done               bool
	)

	closeReasoning := func() {
		if !reasoningOpen {
			return
		}
		text := reasoningBuf.String()
		reasoningBuf.Reset()
		emit("response.reasoning_summary_text.done", map[string]any{
			"item_id":       reasoningID,
			"output_index":  reasoningIdx,
			"summary_index": 0,
			"text":          text,
		})
		item := map[string]any{
			"id":     reasoningID,
			"type":   "reasoning",
			"status": "completed",
			"summary": []map[string]any{{
				"type": "summary_text",
				"text": text,
			}},
		}
		emit("response.output_item.done", map[string]any{
			"output_index": reasoningIdx,
			"item":         item,
		})
		completedOutput = append(completedOutput, item)
		reasoningOpen = false
	}

	closeMessage := func() {
		if !msgOpen {
			return
		}
		text := textBuf.String()
		textBuf.Reset()
		emit("response.output_text.done", map[string]any{
			"item_id":       msgID,
			"output_index":  msgIdx,
			"content_index": 0,
			"text":          text,
		})
		part := map[string]any{
			"type":        "output_text",
			"text":        text,
			"annotations": []any{},
		}
		emit("response.content_part.done", map[string]any{
			"item_id":       msgID,
			"output_index":  msgIdx,
			"content_index": 0,
			"part":          part,
		})
		item := map[string]any{
			"id":      msgID,
			"type":    "message",
			"status":  "completed",
			"role":    "assistant",
			"content": []map[string]any{part},
		}
		emit("response.output_item.done", map[string]any{
			"output_index": msgIdx,
			"item":         item,
		})
		completedOutput = append(completedOutput, item)
		msgOpen = false
	}

	failStream := func(code, message string) {
		if done {
			return
		}
		done = true
		errObj := map[string]any{"code": code, "message": message}
		emit("response.failed", map[string]any{
			"response": baseResp("failed", completedOutput, nil, errObj),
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
				closeMessage()
				if !reasoningOpen {
					reasoningOpen = true
					reasoningID = genPrefixedID("rs_")
					reasoningIdx = nextOutputIdx
					nextOutputIdx++
					emit("response.output_item.added", map[string]any{
						"output_index": reasoningIdx,
						"item": map[string]any{
							"id":      reasoningID,
							"type":    "reasoning",
							"status":  "in_progress",
							"summary": []any{},
						},
					})
				}
				reasoningBuf.WriteString(event.text)
				emit("response.reasoning_summary_text.delta", map[string]any{
					"item_id":       reasoningID,
					"output_index":  reasoningIdx,
					"summary_index": 0,
					"delta":         event.text,
				})

			case normalizedReasoningEnd:
				closeReasoning()

			case normalizedText:
				if event.text == "" || done {
					continue
				}
				closeReasoning()
				if !msgOpen {
					msgOpen = true
					msgID = genPrefixedID("msg_")
					msgIdx = nextOutputIdx
					nextOutputIdx++
					emit("response.output_item.added", map[string]any{
						"output_index": msgIdx,
						"item": map[string]any{
							"id":      msgID,
							"type":    "message",
							"status":  "in_progress",
							"role":    "assistant",
							"content": []any{},
						},
					})
					emit("response.content_part.added", map[string]any{
						"item_id":       msgID,
						"output_index":  msgIdx,
						"content_index": 0,
						"part": map[string]any{
							"type":        "output_text",
							"text":        "",
							"annotations": []any{},
						},
					})
				}
				textBuf.WriteString(event.text)
				allOutputText.WriteString(event.text)
				emit("response.output_text.delta", map[string]any{
					"item_id":       msgID,
					"output_index":  msgIdx,
					"content_index": 0,
					"delta":         event.text,
				})

			case normalizedTextEnd:
				closeMessage()

			case normalizedToolCall:
				if event.toolCall != nil {
					if err := validateToolCall(*event.toolCall); err != nil {
						return err
					}
					collectedToolCalls.Add(*event.toolCall)
				}

			case normalizedFinish:
				if done {
					continue
				}
				if event.finishReason == "tool_calls" && len(collectedToolCalls.kept) == 0 {
					return fmt.Errorf("finish reason tool_calls contained no valid tool calls")
				}
				closeReasoning()
				closeMessage()

				for _, tc := range collectedToolCalls.kept {
					fcID := genPrefixedID("fc_")
					fcIdx := nextOutputIdx
					nextOutputIdx++
					emit("response.output_item.added", map[string]any{
						"output_index": fcIdx,
						"item": map[string]any{
							"id":        fcID,
							"type":      "function_call",
							"status":    "in_progress",
							"call_id":   tc.ID,
							"name":      tc.Function.Name,
							"arguments": "",
						},
					})
					emit("response.function_call_arguments.delta", map[string]any{
						"item_id":      fcID,
						"output_index": fcIdx,
						"delta":        tc.Function.Arguments,
					})
					emit("response.function_call_arguments.done", map[string]any{
						"item_id":      fcID,
						"output_index": fcIdx,
						"arguments":    tc.Function.Arguments,
					})
					doneItem := map[string]any{
						"id":        fcID,
						"type":      "function_call",
						"status":    "completed",
						"call_id":   tc.ID,
						"name":      tc.Function.Name,
						"arguments": tc.Function.Arguments,
					}
					emit("response.output_item.done", map[string]any{
						"output_index": fcIdx,
						"item":         doneItem,
					})
					completedOutput = append(completedOutput, doneItem)
				}

				u := buildResponsesUsage(normalizer)
				finalStatus, incompleteReason := responsesIncompleteStatus(event.finishReason, event.truncated)
				finalEvent := "response.completed"
				var incompleteDetails any
				if finalStatus == "incomplete" {
					finalEvent = "response.incomplete"
					incompleteDetails = map[string]any{"reason": incompleteReason}
				}
				finalObj := baseResp(finalStatus, completedOutput, &u, nil)
				finalObj["incomplete_details"] = incompleteDetails
				finalObj["output_text"] = allOutputText.String()
				emit(finalEvent, map[string]any{"response": finalObj})
				done = true
			}
		}
		return nil
	})

	if err != nil {
		rt.logf("[CmdCode] Responses stream parse failed: %v", err)
		failStream("upstream_stream_error", "upstream stream error: "+err.Error())
	} else if !done {
		msg := "upstream connection closed before a finish event"
		if endKind == streamEndDone {
			msg = "upstream sent [DONE] before a finish event"
		}
		rt.logf("[CmdCode] %s", msg)
		failStream("upstream_stream_incomplete", msg)
	}
}

func genPrefixedID(prefix string) string {
	id, err := randomHex(12)
	if err != nil {
		return fmt.Sprintf("%s%d", prefix, time.Now().UnixNano())
	}
	return prefix + id
}
