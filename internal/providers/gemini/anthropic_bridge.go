package gemini

// Anthropic Messages bridge.
//
// The embedded gemini-web2api-go engine speaks OpenAI Chat Completions, Responses,
// Google GenAI and MCP, but not Anthropic's /v1/messages. Claude Code and the
// Anthropic SDKs only speak the latter, so this file translates in both
// directions over the embedded /v1/chat/completions handler:
//
//	POST /v1/messages            (Hub standard path, auto-routed by model)
//	POST /gemini/v1/messages     (explicit provider prefix)
//
// It supports streaming SSE (message_start / content_block_start /
// content_block_delta / content_block_stop / message_delta / message_stop) with
// text, thinking and tool_use blocks, and non-streaming JSON. No upstream call is
// made from here; everything goes through engine.GatewayHandler, which keeps
// cookie rotation, proxies, rate limits and request statistics in one place.

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"unified2api/internal/providers/gemini/engine"
)

// anthropicBridge translates Anthropic Messages calls onto the embedded engine.
type anthropicBridge struct {
	next func() http.Handler
}

func newAnthropicBridge(next func() http.Handler) *anthropicBridge {
	return &anthropicBridge{next: next}
}

func (b *anthropicBridge) serve(w http.ResponseWriter, r *http.Request, eng *engine.Engine) {
	if r.Method != http.MethodPost {
		writeAnthropicError(w, http.StatusMethodNotAllowed, "method not allowed", "invalid_request_error")
		return
	}

	body, err := readBridgeBody(w, r)
	if err != nil {
		return
	}
	var in anthropicRequest
	if err := json.Unmarshal(body, &in); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid JSON: "+err.Error(), "invalid_request_error")
		return
	}
	if len(in.Messages) == 0 {
		writeAnthropicError(w, http.StatusBadRequest, "messages must not be empty", "invalid_request_error")
		return
	}

	// Claude Code always sends its own model names. When the caller explicitly
	// routed to this provider (/gemini/v1/messages) and the name is not in the
	// catalog, fall back to the configured default instead of failing with
	// "unknown model"; the response reports the model that actually answered.
	model := strings.TrimSpace(in.Model)
	if !eng.HandlesModel(model) {
		model = eng.DefaultModel()
	}
	if model == "" {
		writeAnthropicError(w, http.StatusBadRequest, "no Gemini model available for this request", "invalid_request_error")
		return
	}

	payload, err := buildOpenAIChatRequest(&in, model)
	if err != nil {
		writeAnthropicError(w, http.StatusBadRequest, err.Error(), "invalid_request_error")
		return
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		writeAnthropicError(w, http.StatusInternalServerError, "failed to encode upstream request", "api_error")
		return
	}

	inner := r.Clone(r.Context())
	inner.Method = http.MethodPost
	inner.URL.Path = "/v1/chat/completions"
	inner.URL.RawPath = ""
	inner.URL.RawQuery = ""
	inner.Body = io.NopCloser(bytes.NewReader(raw))
	inner.ContentLength = int64(len(raw))
	inner.Header = r.Header.Clone()
	inner.Header.Set("Content-Type", "application/json")
	inner.Header.Set("Accept", "application/json")

	if in.Stream {
		relay := newStreamRelay(w, model)
		b.next().ServeHTTP(relay, inner)
		relay.finish()
		return
	}

	rec := newBufferedResponse()
	b.next().ServeHTTP(rec, inner)
	writeAnthropicFromOpenAI(w, rec.status, rec.body.Bytes(), model)
}

func readBridgeBody(w http.ResponseWriter, r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, errors.New("empty body")
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	if err != nil {
		writeAnthropicError(w, http.StatusRequestEntityTooLarge, "request body exceeds limit", "invalid_request_error")
		return nil, err
	}
	if len(body) == 0 {
		writeAnthropicError(w, http.StatusBadRequest, "empty body", "invalid_request_error")
		return nil, errors.New("empty body")
	}
	return body, nil
}

// ── Anthropic request model ──────────────────────────────────────────────────

type anthropicRequest struct {
	Model         string               `json:"model"`
	Messages      []anthropicMessage   `json:"messages"`
	System        json.RawMessage      `json:"system"`
	MaxTokens     int                  `json:"max_tokens"`
	Temperature   *float64             `json:"temperature"`
	TopP          *float64             `json:"top_p"`
	TopK          *int                 `json:"top_k"`
	StopSequences []string             `json:"stop_sequences"`
	Stream        bool                 `json:"stream"`
	Tools         []anthropicTool      `json:"tools"`
	ToolChoice    *anthropicToolChoice `json:"tool_choice"`
	Thinking      *anthropicThinking   `json:"thinking"`
	Metadata      map[string]any       `json:"metadata"`
}

type anthropicMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthropicToolChoice struct {
	Type                   string `json:"type"`
	Name                   string `json:"name,omitempty"`
	DisableParallelToolUse bool   `json:"disable_parallel_tool_use,omitempty"`
}

type anthropicThinking struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

type anthropicBlock struct {
	Type   string `json:"type"`
	Text   string `json:"text,omitempty"`
	Source *struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type,omitempty"`
		Data      string `json:"data,omitempty"`
		URL       string `json:"url,omitempty"`
	} `json:"source,omitempty"`
	ID        string          `json:"id,omitempty"`
	Name      string          `json:"name,omitempty"`
	Input     json.RawMessage `json:"input,omitempty"`
	ToolUseID string          `json:"tool_use_id,omitempty"`
	Content   json.RawMessage `json:"content,omitempty"`
	IsError   bool            `json:"is_error,omitempty"`
	Thinking  string          `json:"thinking,omitempty"`
}

// ── Anthropic → OpenAI ───────────────────────────────────────────────────────

type openAIToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
}

func buildOpenAIChatRequest(in *anthropicRequest, model string) (map[string]any, error) {
	messages := make([]map[string]any, 0, len(in.Messages)+1)
	if system := anthropicText(in.System); system != "" {
		messages = append(messages, map[string]any{"role": "system", "content": system})
	}
	for _, message := range in.Messages {
		converted, err := convertAnthropicMessage(message)
		if err != nil {
			return nil, err
		}
		messages = append(messages, converted...)
	}
	if len(messages) == 0 {
		return nil, errors.New("no usable messages in request")
	}

	req := map[string]any{
		"model":    model,
		"messages": messages,
		"stream":   in.Stream,
	}
	if in.MaxTokens > 0 {
		req["max_tokens"] = in.MaxTokens
	}
	if in.Temperature != nil {
		req["temperature"] = *in.Temperature
	}
	if in.TopP != nil {
		req["top_p"] = *in.TopP
	}
	if len(in.StopSequences) > 0 {
		req["stop"] = in.StopSequences
	}
	if tools := convertAnthropicTools(in.Tools); len(tools) > 0 {
		req["tools"] = tools
		if choice := convertAnthropicToolChoice(in.ToolChoice); choice != nil {
			req["tool_choice"] = choice
		}
	}
	if in.Stream {
		// Ask for the trailing usage chunk so message_delta can carry real counts.
		req["stream_options"] = map[string]any{"include_usage": true}
	}
	if user := metadataUser(in.Metadata); user != "" {
		req["user"] = user
	}
	if effort := anthropicThinkingEffort(in.Thinking); effort != "" {
		req["reasoning_effort"] = effort
	}
	return req, nil
}

func anthropicThinkingEffort(th *anthropicThinking) string {
	if th == nil {
		return ""
	}
	switch strings.ToLower(strings.TrimSpace(th.Type)) {
	case "disabled":
		return "none"
	case "enabled":
		if th.BudgetTokens > 0 {
			return "high"
		}
		return ""
	default:
		return ""
	}
}

func metadataUser(meta map[string]any) string {
	if meta == nil {
		return ""
	}
	if v, ok := meta["user_id"].(string); ok {
		return strings.TrimSpace(v)
	}
	return ""
}

// convertAnthropicMessage turns one Anthropic message into zero or more OpenAI
// messages. A user turn carrying tool_result blocks becomes tool messages (which
// must directly follow the assistant tool_calls message) plus an optional user
// message for any accompanying text or images.
func convertAnthropicMessage(message anthropicMessage) ([]map[string]any, error) {
	role := strings.TrimSpace(message.Role)
	if role == "" {
		role = "user"
	}
	// Plain string content.
	var text string
	if json.Unmarshal(message.Content, &text) == nil {
		if text == "" {
			return nil, nil
		}
		return []map[string]any{{"role": role, "content": text}}, nil
	}

	var blocks []anthropicBlock
	if err := json.Unmarshal(message.Content, &blocks); err != nil {
		return nil, fmt.Errorf("invalid content for %s message: %w", role, err)
	}

	var (
		parts     []map[string]any
		textParts []string
		toolCalls []openAIToolCall
		toolMsgs  []map[string]any
	)
	for _, block := range blocks {
		switch block.Type {
		case "text":
			if block.Text != "" {
				textParts = append(textParts, block.Text)
			}
		case "image":
			if part := anthropicImagePart(block); part != nil {
				parts = append(parts, part)
			}
		case "tool_use":
			call := openAIToolCall{ID: block.ID, Type: "function"}
			call.Function.Name = block.Name
			args := "{}"
			if len(block.Input) > 0 && string(block.Input) != "null" {
				args = string(block.Input)
			}
			call.Function.Arguments = args
			toolCalls = append(toolCalls, call)
		case "tool_result":
			content := anthropicText(block.Content)
			if content == "" {
				content = "(no output)"
			}
			toolMsgs = append(toolMsgs, map[string]any{
				"role":         "tool",
				"tool_call_id": block.ToolUseID,
				"content":      content,
			})
		case "thinking", "redacted_thinking", "server_tool_use", "web_search_tool_result":
			// Input-side thinking and Anthropic-side server tools are not replayable
			// through the Gemini engine; dropping them keeps the conversation valid.
		}
	}

	var out []map[string]any
	out = append(out, toolMsgs...)

	if role == "assistant" {
		msg := map[string]any{"role": "assistant"}
		switch {
		case len(parts) > 0 && len(textParts) > 0:
			msg["content"] = append(textPart(textParts...), parts...)
		case len(parts) > 0:
			msg["content"] = parts
		case len(textParts) > 0:
			msg["content"] = strings.Join(textParts, "\n")
		default:
			msg["content"] = nil
		}
		if len(toolCalls) > 0 {
			msg["tool_calls"] = toolCalls
		}
		if msg["content"] != nil || len(toolCalls) > 0 {
			out = append(out, msg)
		}
		return out, nil
	}

	// user role
	if len(parts) > 0 {
		out = append(out, map[string]any{"role": "user", "content": append(textPart(textParts...), parts...)})
		return out, nil
	}
	if len(textParts) > 0 {
		out = append(out, map[string]any{"role": "user", "content": strings.Join(textParts, "\n")})
	}
	return out, nil
}

func textPart(texts ...string) []map[string]any {
	joined := strings.Join(texts, "\n")
	if joined == "" {
		return nil
	}
	return []map[string]any{{"type": "text", "text": joined}}
}

func anthropicImagePart(block anthropicBlock) map[string]any {
	if block.Source == nil {
		return nil
	}
	url := strings.TrimSpace(block.Source.URL)
	if url == "" && block.Source.Data != "" {
		mediaType := block.Source.MediaType
		if mediaType == "" {
			mediaType = "image/png"
		}
		url = "data:" + mediaType + ";base64," + block.Source.Data
	}
	if url == "" {
		return nil
	}
	return map[string]any{"type": "image_url", "image_url": map[string]any{"url": url}}
}

// anthropicText flattens a system/tool_result/content payload that may be a plain
// string, a single block, or an array of blocks.
func anthropicText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var one anthropicBlock
	if json.Unmarshal(raw, &one) == nil && one.Type == "text" {
		return strings.TrimSpace(one.Text)
	}
	var blocks []anthropicBlock
	if json.Unmarshal(raw, &blocks) == nil {
		var parts []string
		for _, b := range blocks {
			if b.Type == "text" && b.Text != "" {
				parts = append(parts, b.Text)
			}
		}
		return strings.TrimSpace(strings.Join(parts, "\n"))
	}
	return ""
}

func convertAnthropicTools(tools []anthropicTool) []map[string]any {
	if len(tools) == 0 {
		return nil
	}
	out := make([]map[string]any, 0, len(tools))
	for _, tool := range tools {
		if strings.TrimSpace(tool.Name) == "" {
			continue
		}
		params := any(map[string]any{"type": "object", "properties": map[string]any{}})
		if len(tool.InputSchema) > 0 && string(tool.InputSchema) != "null" {
			var schema any
			if json.Unmarshal(tool.InputSchema, &schema) == nil {
				params = schema
			}
		}
		out = append(out, map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        tool.Name,
				"description": tool.Description,
				"parameters":  params,
			},
		})
	}
	return out
}

func convertAnthropicToolChoice(choice *anthropicToolChoice) any {
	if choice == nil {
		return nil
	}
	switch choice.Type {
	case "auto":
		return "auto"
	case "any":
		return "required"
	case "none":
		return "none"
	case "tool":
		if choice.Name == "" {
			return "auto"
		}
		return map[string]any{"type": "function", "function": map[string]any{"name": choice.Name}}
	default:
		return nil
	}
}

// ── OpenAI → Anthropic (non-streaming) ───────────────────────────────────────

type openAIChatResponse struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Message struct {
			Content          string           `json:"content"`
			ReasoningContent string           `json:"reasoning_content"`
			ToolCalls        []openAIToolCall `json:"tool_calls"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error"`
}

func writeAnthropicFromOpenAI(w http.ResponseWriter, status int, body []byte, model string) {
	if status != http.StatusOK {
		message, errType := openAIErrorMessage(body, status)
		writeAnthropicError(w, status, message, errType)
		return
	}
	var resp openAIChatResponse
	if err := json.Unmarshal(body, &resp); err != nil {
		writeAnthropicError(w, http.StatusBadGateway, "invalid upstream response", "api_error")
		return
	}
	if resp.Error != nil {
		writeAnthropicError(w, http.StatusBadGateway, resp.Error.Message, "api_error")
		return
	}

	answerModel := model
	if resp.Model != "" {
		answerModel = resp.Model
	}
	content := make([]map[string]any, 0, 4)
	stopReason := "end_turn"
	promptTokens, outputTokens := resp.Usage.PromptTokens, resp.Usage.CompletionTokens

	if len(resp.Choices) > 0 {
		choice := resp.Choices[0]
		if choice.Message.ReasoningContent != "" {
			content = append(content, map[string]any{
				"type":      "thinking",
				"thinking":  choice.Message.ReasoningContent,
				"signature": "",
			})
		}
		if choice.Message.Content != "" {
			content = append(content, map[string]any{"type": "text", "text": choice.Message.Content})
		}
		for _, call := range choice.Message.ToolCalls {
			content = append(content, map[string]any{
				"type":  "tool_use",
				"id":    toolUseID(call.ID),
				"name":  call.Function.Name,
				"input": parseToolInput(call.Function.Arguments),
			})
			stopReason = "tool_use"
		}
		if len(choice.Message.ToolCalls) == 0 {
			stopReason = mapFinishReason(choice.FinishReason)
		}
	}
	if len(content) == 0 {
		content = append(content, map[string]any{"type": "text", "text": ""})
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":            newMessageID(),
		"type":          "message",
		"role":          "assistant",
		"model":         answerModel,
		"content":       content,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": map[string]int{
			"input_tokens":  promptTokens,
			"output_tokens": outputTokens,
		},
	})
}

func openAIErrorMessage(body []byte, status int) (string, string) {
	var parsed struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &parsed) == nil && parsed.Error.Message != "" {
		return parsed.Error.Message, anthropicErrorType(status)
	}
	msg := strings.TrimSpace(string(body))
	if msg == "" {
		msg = http.StatusText(status)
	}
	if len(msg) > 512 {
		msg = msg[:512]
	}
	return msg, anthropicErrorType(status)
}

func anthropicErrorType(status int) string {
	switch status {
	case http.StatusBadRequest:
		return "invalid_request_error"
	case http.StatusUnauthorized:
		return "authentication_error"
	case http.StatusForbidden:
		return "permission_error"
	case http.StatusNotFound:
		return "not_found_error"
	case http.StatusRequestEntityTooLarge:
		return "request_too_large"
	case http.StatusTooManyRequests:
		return "rate_limit_error"
	default:
		if status >= 500 {
			return "api_error"
		}
		return "invalid_request_error"
	}
}

func writeAnthropicError(w http.ResponseWriter, status int, message, errType string) {
	if errType == "" {
		errType = anthropicErrorType(status)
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

func mapFinishReason(reason string) string {
	switch reason {
	case "tool_calls", "function_call":
		return "tool_use"
	case "length":
		return "max_tokens"
	default:
		return "end_turn"
	}
}

func parseToolInput(arguments string) any {
	trimmed := strings.TrimSpace(arguments)
	if trimmed == "" || trimmed == "null" {
		return map[string]any{}
	}
	var input any
	if err := json.Unmarshal([]byte(trimmed), &input); err != nil || input == nil {
		return map[string]any{"_raw": arguments}
	}
	return input
}

func toolUseID(id string) string {
	if strings.TrimSpace(id) == "" {
		return "toolu_" + shortID()
	}
	return id
}

func newMessageID() string { return "msg_" + shortID() }

func shortID() string {
	var b [12]byte
	if _, err := rand.Read(b[:]); err != nil {
		return fmt.Sprintf("%d", len(b))
	}
	return hex.EncodeToString(b[:])
}

// ── buffered response writer (non-streaming) ─────────────────────────────────

type bufferedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func newBufferedResponse() *bufferedResponse {
	return &bufferedResponse{header: make(http.Header), status: http.StatusOK}
}

func (b *bufferedResponse) Header() http.Header { return b.header }

func (b *bufferedResponse) WriteHeader(code int) {
	if code > 0 {
		b.status = code
	}
}

func (b *bufferedResponse) Write(p []byte) (int, error) { return b.body.Write(p) }

func (b *bufferedResponse) Flush() {}

// ── streaming relay ──────────────────────────────────────────────────────────

// streamRelay consumes the engine's OpenAI SSE stream and re-emits Anthropic
// events. Until the engine commits to a 200 stream, nothing is written to the
// real client, so a failure keeps its real HTTP status and Anthropic error body
// instead of leaving a half-open stream.
type streamRelay struct {
	real      http.ResponseWriter
	flusher   http.Flusher
	header    http.Header
	status    int
	committed bool
	sse       *anthropicSSE
	buf       bytes.Buffer
	failBody  bytes.Buffer
	model     string
}

func newStreamRelay(w http.ResponseWriter, model string) *streamRelay {
	flusher, _ := w.(http.Flusher)
	return &streamRelay{
		real:    w,
		flusher: flusher,
		header:  make(http.Header),
		status:  http.StatusOK,
		model:   model,
	}
}

func (s *streamRelay) Header() http.Header { return s.header }

func (s *streamRelay) WriteHeader(code int) {
	if code > 0 {
		s.status = code
	}
}

func (s *streamRelay) Write(p []byte) (int, error) {
	if s.status != http.StatusOK {
		return s.failBody.Write(p)
	}
	if !s.committed {
		s.commit()
	}
	s.buf.Write(p)
	for {
		idx := bytes.IndexByte(s.buf.Bytes(), '\n')
		if idx < 0 {
			break
		}
		line := string(s.buf.Next(idx + 1))
		s.handleLine(strings.TrimRight(line, "\r\n"))
	}
	return len(p), nil
}

func (s *streamRelay) Flush() {
	if s.committed && s.flusher != nil {
		s.flusher.Flush()
	}
}

func (s *streamRelay) commit() {
	s.committed = true
	h := s.real.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("Connection", "keep-alive")
	h.Set("X-Accel-Buffering", "no")
	s.real.WriteHeader(http.StatusOK)
	s.sse = newAnthropicSSE(s.real, s.flusher, s.model)
	s.sse.start()
}

func (s *streamRelay) handleLine(line string) {
	if line == "" || strings.HasPrefix(line, ":") {
		return
	}
	payload, ok := strings.CutPrefix(line, "data:")
	if !ok {
		return
	}
	payload = strings.TrimSpace(payload)
	if payload == "" {
		return
	}
	if payload == "[DONE]" {
		s.sse.done()
		return
	}
	var chunk openAIStreamChunk
	if err := json.Unmarshal([]byte(payload), &chunk); err != nil {
		return
	}
	if chunk.Error != nil && chunk.Error.Message != "" {
		s.sse.emitError(chunk.Error.Message)
		return
	}
	s.sse.consume(chunk)
}

// finish runs after the engine handler returned. It covers a failed request and
// the (unexpected) case of a 200 response with no body.
func (s *streamRelay) finish() {
	if !s.committed {
		if s.status != http.StatusOK {
			message, errType := openAIErrorMessage(s.failBody.Bytes(), s.status)
			writeAnthropicError(s.real, s.status, message, errType)
			return
		}
		// 200 without a stream body: answer with a well-formed empty message.
		s.commit()
	}
	s.sse.done()
}

type openAIStreamChunk struct {
	ID      string `json:"id"`
	Model   string `json:"model"`
	Choices []struct {
		Delta struct {
			Role             string           `json:"role"`
			Content          string           `json:"content"`
			ReasoningContent string           `json:"reasoning_content"`
			ToolCalls        []openAIToolCall `json:"tool_calls"`
		} `json:"delta"`
		FinishReason *string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// anthropicSSE emits Anthropic streaming events, tracking the single open content
// block because every delta must carry its index.
type anthropicSSE struct {
	w          http.ResponseWriter
	flusher    http.Flusher
	model      string
	index      int
	openKind   string
	openIndex  int
	started    bool
	promptTok  int
	outputTok  int
	stopReason string
	finished   bool
}

func newAnthropicSSE(w http.ResponseWriter, flusher http.Flusher, model string) *anthropicSSE {
	return &anthropicSSE{w: w, flusher: flusher, model: model, stopReason: "end_turn"}
}

func (s *anthropicSSE) start() {
	s.started = true
	s.event("message_start", map[string]any{
		"type": "message_start",
		"message": map[string]any{
			"id":            newMessageID(),
			"type":          "message",
			"role":          "assistant",
			"model":         s.model,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage":         map[string]int{"input_tokens": 0, "output_tokens": 0},
		},
	})
}

func (s *anthropicSSE) consume(chunk openAIStreamChunk) {
	if chunk.Model != "" {
		s.model = chunk.Model
	}
	if chunk.Usage != nil {
		s.promptTok = chunk.Usage.PromptTokens
		s.outputTok = chunk.Usage.CompletionTokens
	}
	for _, choice := range chunk.Choices {
		if choice.Delta.ReasoningContent != "" {
			s.openBlock("thinking")
			s.event("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": s.openIndex,
				"delta": map[string]any{"type": "thinking_delta", "thinking": choice.Delta.ReasoningContent},
			})
		}
		if choice.Delta.Content != "" {
			s.openBlock("text")
			s.event("content_block_delta", map[string]any{
				"type":  "content_block_delta",
				"index": s.openIndex,
				"delta": map[string]any{"type": "text_delta", "text": choice.Delta.Content},
			})
		}
		for _, call := range choice.Delta.ToolCalls {
			s.openToolUse(call)
		}
		if choice.FinishReason != nil && *choice.FinishReason != "" {
			s.stopReason = mapFinishReason(*choice.FinishReason)
		}
	}
}

// openBlock closes the current block when the requested kind differs and starts a
// new one. Thinking always precedes text, which is the order the engine emits.
func (s *anthropicSSE) openBlock(kind string) {
	if s.openKind == kind {
		return
	}
	s.closeBlock()
	s.openIndex = s.index
	s.index++
	s.openKind = kind
	var block map[string]any
	switch kind {
	case "thinking":
		block = map[string]any{"type": "thinking", "thinking": "", "signature": ""}
	default:
		block = map[string]any{"type": "text", "text": ""}
	}
	s.event("content_block_start", map[string]any{
		"type":          "content_block_start",
		"index":         s.openIndex,
		"content_block": block,
	})
}

func (s *anthropicSSE) openToolUse(call openAIToolCall) {
	s.closeBlock()
	s.openIndex = s.index
	s.index++
	s.openKind = "tool_use"
	s.stopReason = "tool_use"
	s.event("content_block_start", map[string]any{
		"type":  "content_block_start",
		"index": s.openIndex,
		"content_block": map[string]any{
			"type":  "tool_use",
			"id":    toolUseID(call.ID),
			"name":  call.Function.Name,
			"input": map[string]any{},
		},
	})
	if call.Function.Arguments != "" {
		s.event("content_block_delta", map[string]any{
			"type":  "content_block_delta",
			"index": s.openIndex,
			"delta": map[string]any{"type": "input_json_delta", "partial_json": call.Function.Arguments},
		})
	}
}

func (s *anthropicSSE) closeBlock() {
	if s.openKind == "" {
		return
	}
	s.event("content_block_stop", map[string]any{
		"type":  "content_block_stop",
		"index": s.openIndex,
	})
	s.openKind = ""
}

func (s *anthropicSSE) done() {
	if s.finished {
		return
	}
	s.finished = true
	s.closeBlock()
	s.event("message_delta", map[string]any{
		"type":  "message_delta",
		"delta": map[string]any{"stop_reason": s.stopReason, "stop_sequence": nil},
		"usage": map[string]int{
			"input_tokens":  s.promptTok,
			"output_tokens": s.outputTok,
		},
	})
	s.event("message_stop", map[string]any{"type": "message_stop"})
	s.flush()
}

func (s *anthropicSSE) emitError(message string) {
	if s.finished {
		return
	}
	s.finished = true
	s.closeBlock()
	s.event("error", map[string]any{
		"type":  "error",
		"error": map[string]any{"type": "api_error", "message": message},
	})
	s.flush()
}

func (s *anthropicSSE) event(name string, payload map[string]any) {
	data, err := json.Marshal(payload)
	if err != nil {
		return
	}
	fmt.Fprintf(s.w, "event: %s\ndata: %s\n\n", name, data)
	s.flush()
}

func (s *anthropicSSE) flush() {
	if s.flusher != nil {
		s.flusher.Flush()
	}
}
