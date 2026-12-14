package freekit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
	TopP            *float64        `json:"top_p,omitempty"`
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

// normalizeResponsesToolChoice converts the Responses forced-function shape
// {"type":"function","name":"read"} to the Chat shape
// {"type":"function","function":{"name":"read"}} carried by the IR.
func normalizeResponsesToolChoice(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 {
		return raw
	}
	var choice map[string]any
	if err := json.Unmarshal(raw, &choice); err != nil {
		return raw
	}
	kind, _ := choice["type"].(string)
	name, _ := choice["name"].(string)
	name = strings.TrimSpace(name)
	if !strings.EqualFold(strings.TrimSpace(kind), "function") || name == "" {
		return raw
	}
	if _, nested := choice["function"]; nested {
		return raw
	}
	normalized, err := json.Marshal(map[string]any{
		"type":     "function",
		"function": map[string]any{"name": name},
	})
	if err != nil {
		return raw
	}
	return normalized
}

// DecodeResponsesRequest decodes an OpenAI /v1/responses JSON payload into ChatRequest IR.
func DecodeResponsesRequest(data []byte) (*ChatRequest, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "request body must be a JSON object"}
	}
	var req responsesRequest
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	if err := dec.Decode(&req); err != nil {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "malformed JSON request: " + err.Error()}
	}
	if strings.TrimSpace(req.Model) == "" {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "model is required"}
	}

	msgs := make([]ChatMessage, 0, 4)
	if strings.TrimSpace(req.Instructions) != "" {
		msgs = append(msgs, ChatMessage{Role: "system", Content: TextContent(req.Instructions)})
	}

	rawInput := bytes.TrimSpace(req.Input)
	if len(rawInput) == 0 || bytes.Equal(rawInput, []byte("null")) {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "input is required"}
	}

	var inputStr string
	if err := json.Unmarshal(rawInput, &inputStr); err == nil {
		msgs = append(msgs, ChatMessage{Role: "user", Content: TextContent(inputStr)})
	} else {
		var items []json.RawMessage
		if err := json.Unmarshal(rawInput, &items); err != nil {
			return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "input must be a string or an array of input items"}
		}
		items = ProjectResponsesInput(items, defaultResponsesToolItemWindow)
		for _, rawItem := range items {
			converted, err := convertResponsesInputItem(rawItem)
			if err != nil {
				return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: err.Error()}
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
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "input must contain at least one non-system item"}
	}

	tools := make([]ToolDef, 0, len(req.Tools))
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
		tools = append(tools, ToolDef{Type: "function", Function: fn})
	}

	var effort string
	if req.Reasoning != nil {
		effort = strings.TrimSpace(req.Reasoning.Effort)
	}

	return &ChatRequest{
		Model:               strings.TrimSpace(req.Model),
		Messages:            msgs,
		Stream:              req.Stream,
		MaxCompletionTokens: req.MaxOutputTokens,
		Tools:               tools,
		ToolChoice:          normalizeResponsesToolChoice(req.ToolChoice),
		Temperature:         req.Temperature,
		TopP:                req.TopP,
		ReasoningEffort:     effort,
		PromptCacheKey:      req.PromptCacheKey,
	}, nil
}

// EncodeResponsesResponse converts a ChatResponse IR into an OpenAI /v1/responses JSON map.
func EncodeResponsesResponse(resp *ChatResponse, model string) map[string]any {
	if resp == nil {
		resp = &ChatResponse{}
	}
	if model == "" {
		model = resp.Model
	}
	id := resp.ID
	if id == "" || !strings.HasPrefix(id, "resp_") {
		id = GenPrefixedID("resp_")
	}
	createdAt := resp.Created
	if createdAt == 0 {
		createdAt = time.Now().Unix()
	}

	output := make([]map[string]any, 0, 2+len(resp.ToolCalls))
	if resp.ReasoningContent != "" {
		output = append(output, map[string]any{
			"id":     GenPrefixedID("rs_"),
			"type":   "reasoning",
			"status": "completed",
			"summary": []map[string]any{{
				"type": "summary_text",
				"text": resp.ReasoningContent,
			}},
		})
	}
	if resp.Content != "" || len(resp.ToolCalls) == 0 {
		output = append(output, map[string]any{
			"id":     GenPrefixedID("msg_"),
			"type":   "message",
			"status": "completed",
			"role":   "assistant",
			"content": []map[string]any{{
				"type":        "output_text",
				"text":        resp.Content,
				"annotations": []any{},
			}},
		})
	}
	for _, tc := range resp.ToolCalls {
		output = append(output, map[string]any{
			"id":        GenPrefixedID("fc_"),
			"type":      "function_call",
			"status":    "completed",
			"call_id":   tc.ID,
			"name":      tc.Function.Name,
			"arguments": tc.Function.Arguments,
		})
	}

	status, reason := responsesStatusForFinish(resp.FinishReason)
	var incompleteDetails any
	if status == "incomplete" {
		incompleteDetails = map[string]any{"reason": reason}
	}

	return map[string]any{
		"id":                 id,
		"object":             "response",
		"created_at":         createdAt,
		"status":             status,
		"model":              model,
		"output":             output,
		"output_text":        resp.Content,
		"usage":              buildResponsesUsage(resp.Usage),
		"incomplete_details": incompleteDetails,
	}
}

// WriteResponsesResponse writes a non-streaming OpenAI Responses JSON payload.
func WriteResponsesResponse(w http.ResponseWriter, resp *ChatResponse, model string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(EncodeResponsesResponse(resp, model))
}

// WriteResponsesStream emits ordered Responses SSE events (response.created -> response.completed)
// and emits in-band failure events when an error occurs after 200 OK commit.
func WriteResponsesStream(w http.ResponseWriter, stream UpstreamStream, model string) (*UsageInfo, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		WriteResponsesError(w, http.StatusInternalServerError, "server_error", "streaming_unsupported", "streaming not supported")
		return nil, errors.New("streaming not supported")
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	respID := GenPrefixedID("resp_")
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

		tools        toolCallAccumulator
		usage        UsageInfo
		finishReason string
		done         bool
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
		closeReasoning()
		closeMessage()
		errObj := map[string]any{"code": code, "message": message}
		emit("response.failed", map[string]any{
			"response": baseResp("failed", completedOutput, nil, errObj),
		})
		emit("error", map[string]any{
			"code":    code,
			"message": message,
		})
	}

	for {
		delta, err := stream.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			failStream("upstream_stream_error", err.Error())
			return &usage, err
		}
		if delta.Error != nil {
			code := delta.Error.Code
			if code == "" {
				code = string(delta.Error.Class)
			}
			failStream(code, delta.Error.Message)
			return &usage, delta.Error
		}
		if delta.Usage != nil {
			mergeUsageInfo(&usage, *delta.Usage)
		}
		if delta.ReasoningContent != "" {
			closeMessage()
			if !reasoningOpen {
				reasoningOpen = true
				reasoningID = GenPrefixedID("rs_")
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
			reasoningBuf.WriteString(delta.ReasoningContent)
			emit("response.reasoning_summary_text.delta", map[string]any{
				"item_id":       reasoningID,
				"output_index":  reasoningIdx,
				"summary_index": 0,
				"delta":         delta.ReasoningContent,
			})
		}
		if delta.Content != "" {
			closeReasoning()
			if !msgOpen {
				msgOpen = true
				msgID = GenPrefixedID("msg_")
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
			textBuf.WriteString(delta.Content)
			allOutputText.WriteString(delta.Content)
			emit("response.output_text.delta", map[string]any{
				"item_id":       msgID,
				"output_index":  msgIdx,
				"content_index": 0,
				"delta":         delta.Content,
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
		closeReasoning()
		closeMessage()
		for _, tc := range tools.Finalize() {
			fcID := GenPrefixedID("fc_")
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

		u := buildResponsesUsage(usage)
		finalStatus, incompleteReason := responsesStatusForFinish(finishReason)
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
	}
	return &usage, nil
}

// WriteResponsesError writes an OpenAI-style JSON error response.
func WriteResponsesError(w http.ResponseWriter, status int, errType, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"type":    errType,
			"code":    code,
			"message": message,
		},
	})
}

func convertResponsesInputItem(raw json.RawMessage) ([]ChatMessage, error) {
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
		return []ChatMessage{{
			Role: "assistant",
			ToolCalls: []ToolCall{{
				ID:   callID,
				Type: "function",
				Function: ToolCallFunc{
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
		return []ChatMessage{{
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
		return []ChatMessage{{Role: "assistant", ReasoningContent: b.String()}}, nil

	case "", "message":
		role := strings.TrimSpace(item.Role)
		if role == "" {
			role = "user"
		}
		content, err := decodeResponsesContent(item.Content)
		if err != nil {
			return nil, err
		}
		return []ChatMessage{{Role: role, Content: content}}, nil

	default:
		if item.Role != "" {
			content, err := decodeResponsesContent(item.Content)
			if err != nil {
				return nil, err
			}
			return []ChatMessage{{Role: item.Role, Content: content}}, nil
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
		return MessageContent{}, errors.New("content must be a string or an array of parts")
	}
	parts := make([]ContentPart, 0, len(rawParts))
	for _, rp := range rawParts {
		var p struct {
			Type    string `json:"type"`
			Text    string `json:"text"`
			Refusal string `json:"refusal"`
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

func mergeConsecutiveAssistantMessages(msgs []ChatMessage) []ChatMessage {
	if len(msgs) <= 1 {
		return msgs
	}
	out := make([]ChatMessage, 0, len(msgs))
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

func responsesStatusForFinish(finishReason string) (status, reason string) {
	switch resolveFinishReason(finishReason, false) {
	case "length":
		return "incomplete", "max_output_tokens"
	case "content_filter":
		return "incomplete", "content_filter"
	default:
		return "completed", ""
	}
}

func buildResponsesUsage(u UsageInfo) responsesUsage {
	out := responsesUsage{
		InputTokens:  u.PromptTokens,
		OutputTokens: u.CompletionTokens,
		TotalTokens:  max(u.TotalTokens, u.PromptTokens+u.CompletionTokens),
	}
	out.InputTokensDetails.CachedTokens = u.CachedTokens
	return out
}
