package freekit

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// ProtocolError represents a client-facing malformed/invalid request error.
type ProtocolError struct {
	StatusCode int    `json:"status_code"`
	Type       string `json:"type"`
	Code       string `json:"code,omitempty"`
	Message    string `json:"message"`
}

func (e *ProtocolError) Error() string {
	return e.Message
}

// AsProtocolError unwraps err into *ProtocolError when present.
func AsProtocolError(err error) (*ProtocolError, bool) {
	var pe *ProtocolError
	if errors.As(err, &pe) {
		return pe, true
	}
	return nil, false
}

// ChatRequest is the neutral OpenAI-superset request IR decoded from Chat,
// Responses, or Anthropic payloads and consumed by upstream executors.
type ChatRequest struct {
	Model               string                     `json:"model"`
	Messages            []ChatMessage              `json:"messages"`
	Stream              bool                       `json:"stream,omitempty"`
	MaxTokens           int                        `json:"max_tokens,omitempty"`
	MaxCompletionTokens int                        `json:"max_completion_tokens,omitempty"`
	Temperature         *float64                   `json:"temperature,omitempty"`
	TopP                *float64                   `json:"top_p,omitempty"`
	N                   *int                       `json:"n,omitempty"`
	Stop                []string                   `json:"stop,omitempty"`
	Tools               []ToolDef                  `json:"tools,omitempty"`
	ToolChoice          json.RawMessage            `json:"tool_choice,omitempty"`
	StreamOptions       *StreamOptions             `json:"stream_options,omitempty"`
	ReasoningEffort     string                     `json:"reasoning_effort,omitempty"`
	ReasoningBudget     int                        `json:"reasoning_budget,omitempty"`
	EnableThinking      *bool                      `json:"enable_thinking,omitempty"`
	ResponseFormat      json.RawMessage            `json:"response_format,omitempty"`
	PromptCacheKey      string                     `json:"prompt_cache_key,omitempty"`
	Extra               map[string]json.RawMessage `json:"-"`
}

// OutputTokenBudget returns the caller's requested completion-token limit or 0.
func (r *ChatRequest) OutputTokenBudget() int {
	if r == nil {
		return 0
	}
	if r.MaxCompletionTokens > 0 {
		return r.MaxCompletionTokens
	}
	if r.MaxTokens > 0 {
		return r.MaxTokens
	}
	return 0
}

type chatRequestWire struct {
	Model               string          `json:"model"`
	Messages            []ChatMessage   `json:"messages"`
	Stream              bool            `json:"stream,omitempty"`
	MaxTokens           int             `json:"max_tokens,omitempty"`
	MaxCompletionTokens int             `json:"max_completion_tokens,omitempty"`
	Temperature         *float64        `json:"temperature,omitempty"`
	TopP                *float64        `json:"top_p,omitempty"`
	N                   *int            `json:"n,omitempty"`
	Stop                json.RawMessage `json:"stop,omitempty"`
	Tools               []ToolDef       `json:"tools,omitempty"`
	ToolChoice          json.RawMessage `json:"tool_choice,omitempty"`
	StreamOptions       *StreamOptions  `json:"stream_options,omitempty"`
	ReasoningEffort     string          `json:"reasoning_effort,omitempty"`
	ReasoningBudget     int             `json:"reasoning_budget,omitempty"`
	EnableThinking      *bool           `json:"enable_thinking,omitempty"`
	ResponseFormat      json.RawMessage `json:"response_format,omitempty"`
	PromptCacheKey      string          `json:"prompt_cache_key,omitempty"`
}

var knownChatRequestFields = map[string]struct{}{
	"model": {}, "messages": {}, "stream": {}, "max_tokens": {},
	"max_completion_tokens": {}, "temperature": {}, "top_p": {}, "n": {},
	"stop": {}, "tools": {}, "tool_choice": {}, "stream_options": {},
	"reasoning_effort": {}, "reasoning_budget": {}, "enable_thinking": {},
	"response_format": {}, "prompt_cache_key": {},
}

// UnmarshalJSON decodes ChatRequest while capturing unknown superset fields in Extra.
func (r *ChatRequest) UnmarshalJSON(data []byte) error {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return err
	}
	var w chatRequestWire
	if err := json.Unmarshal(data, &w); err != nil {
		return err
	}
	stopList, err := parseStopField(w.Stop)
	if err != nil {
		return err
	}
	var extra map[string]json.RawMessage
	for k, v := range rawMap {
		if _, known := knownChatRequestFields[k]; !known {
			if extra == nil {
				extra = make(map[string]json.RawMessage)
			}
			extra[k] = v
		}
	}
	*r = ChatRequest{
		Model:               w.Model,
		Messages:            w.Messages,
		Stream:              w.Stream,
		MaxTokens:           w.MaxTokens,
		MaxCompletionTokens: w.MaxCompletionTokens,
		Temperature:         w.Temperature,
		TopP:                w.TopP,
		N:                   w.N,
		Stop:                stopList,
		Tools:               w.Tools,
		ToolChoice:          w.ToolChoice,
		StreamOptions:       w.StreamOptions,
		ReasoningEffort:     w.ReasoningEffort,
		ReasoningBudget:     w.ReasoningBudget,
		EnableThinking:      w.EnableThinking,
		ResponseFormat:      w.ResponseFormat,
		PromptCacheKey:      w.PromptCacheKey,
		Extra:               extra,
	}
	return nil
}

// MarshalJSON encodes ChatRequest together with any preserved Extra superset fields.
func (r ChatRequest) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, len(r.Extra)+12)
	for k, v := range r.Extra {
		if _, known := knownChatRequestFields[k]; !known && len(v) > 0 {
			out[k] = v
		}
	}
	out["model"] = r.Model
	out["messages"] = r.Messages
	if r.Stream {
		out["stream"] = true
	}
	if r.MaxTokens > 0 {
		out["max_tokens"] = r.MaxTokens
	}
	if r.MaxCompletionTokens > 0 {
		out["max_completion_tokens"] = r.MaxCompletionTokens
	}
	if r.Temperature != nil {
		out["temperature"] = r.Temperature
	}
	if r.TopP != nil {
		out["top_p"] = r.TopP
	}
	if r.N != nil {
		out["n"] = r.N
	}
	if len(r.Stop) > 0 {
		out["stop"] = r.Stop
	}
	if len(r.Tools) > 0 {
		out["tools"] = r.Tools
	}
	if len(r.ToolChoice) > 0 {
		out["tool_choice"] = r.ToolChoice
	}
	if r.StreamOptions != nil {
		out["stream_options"] = r.StreamOptions
	}
	if r.ReasoningEffort != "" {
		out["reasoning_effort"] = r.ReasoningEffort
	}
	if r.ReasoningBudget > 0 {
		out["reasoning_budget"] = r.ReasoningBudget
	}
	if r.EnableThinking != nil {
		out["enable_thinking"] = *r.EnableThinking
	}
	if len(r.ResponseFormat) > 0 {
		out["response_format"] = r.ResponseFormat
	}
	if r.PromptCacheKey != "" {
		out["prompt_cache_key"] = r.PromptCacheKey
	}
	return json.Marshal(out)
}

func parseStopField(raw json.RawMessage) ([]string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, nil
	}
	var single string
	if err := json.Unmarshal(trimmed, &single); err == nil {
		return []string{single}, nil
	}
	var multi []string
	if err := json.Unmarshal(trimmed, &multi); err == nil {
		return multi, nil
	}
	return nil, errors.New("stop must be a string or array of strings")
}

// StreamOptions configures OpenAI streaming options.
type StreamOptions struct {
	IncludeUsage bool `json:"include_usage,omitempty"`
}

// ChatMessage represents a single message in the neutral IR.
type ChatMessage struct {
	Role             string                     `json:"role"`
	Content          MessageContent             `json:"content"`
	ReasoningContent string                     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall                 `json:"tool_calls,omitempty"`
	ToolCallID       string                     `json:"tool_call_id,omitempty"`
	Name             string                     `json:"name,omitempty"`
	Extra            map[string]json.RawMessage `json:"-"`
}

// MessageContent holds either a plain string or structured ContentPart slice.
type MessageContent struct {
	text  *string
	parts []ContentPart
}

func TextContent(text string) MessageContent {
	return MessageContent{text: &text}
}

func PartsContent(parts ...ContentPart) MessageContent {
	return MessageContent{parts: append([]ContentPart(nil), parts...)}
}

func (c MessageContent) TextValue() (string, bool) {
	if c.text == nil {
		return "", false
	}
	return *c.text, true
}

func (c MessageContent) PartsValue() []ContentPart {
	return append([]ContentPart(nil), c.parts...)
}

func (c MessageContent) PlainText() string {
	if c.text != nil {
		return *c.text
	}
	var out strings.Builder
	for _, part := range c.parts {
		if part.Type == "text" {
			out.WriteString(part.Text)
		}
	}
	return out.String()
}

func (c MessageContent) IsEmpty() bool {
	return c.PlainText() == "" && len(c.parts) == 0
}

func (c *MessageContent) UnmarshalJSON(data []byte) error {
	*c = MessageContent{}
	data = bytes.TrimSpace(data)
	if len(data) == 0 || bytes.Equal(data, []byte("null")) {
		return nil
	}
	var text string
	if err := json.Unmarshal(data, &text); err == nil {
		c.text = &text
		return nil
	}
	var parts []ContentPart
	if err := json.Unmarshal(data, &parts); err == nil {
		c.parts = parts
		return nil
	}
	return errors.New("message content must be a string, an array of content parts, or null")
}

func (c MessageContent) MarshalJSON() ([]byte, error) {
	if c.text != nil {
		return json.Marshal(*c.text)
	}
	if c.parts != nil {
		return json.Marshal(c.parts)
	}
	return []byte("null"), nil
}

// ContentPart represents a text or image part within a message.
type ContentPart struct {
	Type     string    `json:"type"` // "text" | "image_url"
	Text     string    `json:"text,omitempty"`
	ImageURL *ImageURL `json:"image_url,omitempty"`
}

// ImageURL describes an image reference or data URI.
type ImageURL struct {
	URL    string `json:"url"`
	Detail string `json:"detail,omitempty"`
}

type rawContentPartWire struct {
	Type     string          `json:"type"`
	Text     string          `json:"text"`
	ImageURL json.RawMessage `json:"image_url"`
	Source   json.RawMessage `json:"source"`
}

func (p *ContentPart) UnmarshalJSON(data []byte) error {
	var raw rawContentPartWire
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	p.Type = raw.Type
	p.Text = raw.Text
	if raw.Type == "text" || raw.Type == "input_text" || raw.Type == "output_text" {
		p.Type = "text"
		return nil
	}
	switch raw.Type {
	case "image_url", "input_image":
		imgURL, detail, err := parseRawImageURL(raw.ImageURL)
		if err != nil {
			return err
		}
		p.Type = "image_url"
		p.ImageURL = &ImageURL{URL: imgURL, Detail: detail}
	case "image":
		if imgURL, err := parseAnthropicSourceURI(raw.Source); err != nil {
			return err
		} else if imgURL != "" {
			p.Type = "image_url"
			p.ImageURL = &ImageURL{URL: imgURL}
			return nil
		}
		imgURL, detail, err := parseRawImageURL(raw.ImageURL)
		if err != nil {
			return err
		}
		p.Type = "image_url"
		p.ImageURL = &ImageURL{URL: imgURL, Detail: detail}
	default:
		return fmt.Errorf("unsupported content part type %q", raw.Type)
	}
	return nil
}

func parseRawImageURL(raw json.RawMessage) (string, string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", "", nil
	}
	var asString string
	if err := json.Unmarshal(trimmed, &asString); err == nil {
		return asString, "", nil
	}
	var obj ImageURL
	if err := json.Unmarshal(trimmed, &obj); err != nil {
		return "", "", errors.New("image_url must be a string or an object with url")
	}
	return obj.URL, obj.Detail, nil
}

func parseAnthropicSourceURI(raw json.RawMessage) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	var src struct {
		Type      string `json:"type"`
		MediaType string `json:"media_type"`
		Data      string `json:"data"`
		URL       string `json:"url"`
	}
	if err := json.Unmarshal(trimmed, &src); err != nil {
		return "", errors.New("image source must be an object")
	}
	if src.URL != "" {
		return src.URL, nil
	}
	if src.Data == "" {
		return "", nil
	}
	mt := src.MediaType
	if mt == "" {
		mt = "image/png"
	}
	return "data:" + mt + ";base64," + src.Data, nil
}

// ToolDef declares a callable function tool in the neutral IR.
type ToolDef struct {
	Type     string       `json:"type"`
	Function ToolFunction `json:"function"`
}

// ToolFunction describes a function name, description, and JSON schema parameters.
type ToolFunction struct {
	Name        string         `json:"name"`
	Description string         `json:"description,omitempty"`
	Parameters  map[string]any `json:"parameters,omitempty"`
	Strict      *bool          `json:"strict,omitempty"`
}

// ToolCall represents an emitted assistant function call.
type ToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function ToolCallFunc `json:"function"`
}

// ToolCallFunc holds the called function name and JSON arguments string.
type ToolCallFunc struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

// UsageInfo normalizes token counts across protocols.
type UsageInfo struct {
	PromptTokens        int `json:"prompt_tokens"`
	CompletionTokens    int `json:"completion_tokens"`
	TotalTokens         int `json:"total_tokens"`
	CachedTokens        int `json:"cached_tokens,omitempty"`
	CacheCreationTokens int `json:"cache_creation_tokens,omitempty"`
	ReasoningTokens     int `json:"reasoning_tokens,omitempty"`
}

// ChatResponse is the neutral non-streaming response.
type ChatResponse struct {
	ID               string     `json:"id"`
	Model            string     `json:"model"`
	Created          int64      `json:"created"`
	Content          string     `json:"content,omitempty"`
	ReasoningContent string     `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCall `json:"tool_calls,omitempty"`
	FinishReason     string     `json:"finish_reason"`
	Usage            UsageInfo  `json:"usage"`
}

// ToolCallDelta captures an incremental streamed tool call chunk.
type ToolCallDelta struct {
	Index     int    `json:"index"`
	ID        string `json:"id,omitempty"`
	Type      string `json:"type,omitempty"`
	Name      string `json:"name,omitempty"`
	Arguments string `json:"arguments,omitempty"`
}

// StreamDelta represents one normalized streaming event from an upstream executor.
type StreamDelta struct {
	ID               string          `json:"id,omitempty"`
	Model            string          `json:"model,omitempty"`
	Role             string          `json:"role,omitempty"`
	Content          string          `json:"content,omitempty"`
	ReasoningContent string          `json:"reasoning_content,omitempty"`
	ToolCalls        []ToolCallDelta `json:"tool_calls,omitempty"`
	FinishReason     string          `json:"finish_reason,omitempty"`
	Usage            *UsageInfo      `json:"usage,omitempty"`
	Error            *SanitizedError `json:"error,omitempty"`
}

// DecodeOpenAIChatRequest decodes and validates an OpenAI Chat Completions JSON body.
func DecodeOpenAIChatRequest(data []byte) (*ChatRequest, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "request body must be a JSON object"}
	}
	var req ChatRequest
	if err := json.Unmarshal(trimmed, &req); err != nil {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "malformed JSON request: " + err.Error()}
	}
	if strings.TrimSpace(req.Model) == "" {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "model is required"}
	}
	if len(req.Messages) == 0 {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Message: "messages must be non-empty"}
	}
	return &req, nil
}

// EncodeOpenAIChatResponse renders ChatResponse in OpenAI Chat Completions JSON format.
func EncodeOpenAIChatResponse(resp *ChatResponse, model string) map[string]any {
	if resp == nil {
		resp = &ChatResponse{}
	}
	if model == "" {
		model = resp.Model
	}
	id := resp.ID
	if id == "" {
		id = GenPrefixedID("chatcmpl-")
	}
	created := resp.Created
	if created == 0 {
		created = time.Now().Unix()
	}
	finish := resolveFinishReason(resp.FinishReason, len(resp.ToolCalls) > 0)

	msg := map[string]any{
		"role":    "assistant",
		"content": resp.Content,
	}
	if resp.Content == "" && len(resp.ToolCalls) > 0 {
		msg["content"] = nil
	}
	if resp.ReasoningContent != "" {
		msg["reasoning_content"] = resp.ReasoningContent
	}
	if len(resp.ToolCalls) > 0 {
		msg["tool_calls"] = resp.ToolCalls
	}

	usage := map[string]any{
		"prompt_tokens":     resp.Usage.PromptTokens,
		"completion_tokens": resp.Usage.CompletionTokens,
		"total_tokens":      max(resp.Usage.TotalTokens, resp.Usage.PromptTokens+resp.Usage.CompletionTokens),
	}
	if resp.Usage.CachedTokens > 0 {
		usage["prompt_tokens_details"] = map[string]any{"cached_tokens": resp.Usage.CachedTokens}
	}
	if resp.Usage.ReasoningTokens > 0 {
		usage["completion_tokens_details"] = map[string]any{"reasoning_tokens": resp.Usage.ReasoningTokens}
	}

	return map[string]any{
		"id":      id,
		"object":  "chat.completion",
		"created": created,
		"model":   model,
		"choices": []map[string]any{{
			"index":         0,
			"message":       msg,
			"finish_reason": finish,
		}},
		"usage": usage,
	}
}

// WriteOpenAIChatResponse writes a non-streaming OpenAI Chat response.
func WriteOpenAIChatResponse(w http.ResponseWriter, resp *ChatResponse, model string) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(EncodeOpenAIChatResponse(resp, model))
}

// WriteOpenAIChatStream streams UpstreamStream deltas as OpenAI Chat Completions SSE.
func WriteOpenAIChatStream(w http.ResponseWriter, stream UpstreamStream, model string) (*UsageInfo, error) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return nil, &ProtocolError{StatusCode: http.StatusInternalServerError, Type: "api_error", Message: "streaming not supported"}
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	id := GenPrefixedID("chatcmpl-")
	created := time.Now().Unix()
	var usage UsageInfo
	sentRole := false
	emitData := func(payload any) {
		b, _ := json.Marshal(payload)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		flusher.Flush()
	}

	for {
		delta, err := stream.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			se := &SanitizedError{StatusCode: http.StatusBadGateway, Class: ErrClassUnavailable, Code: "stream_error", Message: err.Error()}
			emitOpenAISSEError(w, flusher, se)
			return &usage, se
		}
		if delta.Error != nil {
			emitOpenAISSEError(w, flusher, delta.Error)
			return &usage, delta.Error
		}
		if delta.ID != "" {
			id = delta.ID
		}
		if delta.Usage != nil {
			mergeUsageInfo(&usage, *delta.Usage)
		}

		dMap := map[string]any{}
		if !sentRole {
			role := delta.Role
			if role == "" {
				role = "assistant"
			}
			dMap["role"] = role
			sentRole = true
		}
		if delta.ReasoningContent != "" {
			dMap["reasoning_content"] = delta.ReasoningContent
		}
		if delta.Content != "" {
			dMap["content"] = delta.Content
		}
		if len(delta.ToolCalls) > 0 {
			tcList := make([]map[string]any, 0, len(delta.ToolCalls))
			for _, tc := range delta.ToolCalls {
				item := map[string]any{"index": tc.Index}
				if tc.ID != "" {
					item["id"] = tc.ID
				}
				if tc.Type != "" || tc.ID != "" {
					typ := tc.Type
					if typ == "" {
						typ = "function"
					}
					item["type"] = typ
				}
				fn := map[string]any{}
				if tc.Name != "" {
					fn["name"] = tc.Name
				}
				if tc.Arguments != "" {
					fn["arguments"] = tc.Arguments
				}
				if len(fn) > 0 {
					item["function"] = fn
				}
				tcList = append(tcList, item)
			}
			dMap["tool_calls"] = tcList
		}

		var finish any
		if delta.FinishReason != "" {
			finish = delta.FinishReason
		}
		if len(dMap) > 0 || finish != nil {
			chunk := map[string]any{
				"id":      id,
				"object":  "chat.completion.chunk",
				"created": created,
				"model":   model,
				"choices": []map[string]any{{
					"index":         0,
					"delta":         dMap,
					"finish_reason": finish,
				}},
			}
			if delta.Usage != nil {
				usagePayload := map[string]any{
					"prompt_tokens":     usage.PromptTokens,
					"completion_tokens": usage.CompletionTokens,
					"total_tokens":      max(usage.TotalTokens, usage.PromptTokens+usage.CompletionTokens),
				}
				if usage.CachedTokens > 0 {
					usagePayload["prompt_tokens_details"] = map[string]any{
						"cached_tokens": usage.CachedTokens,
					}
				}
				chunk["usage"] = usagePayload
			}
			emitData(chunk)
		}
	}

	_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	flusher.Flush()
	return &usage, nil
}

func emitOpenAISSEError(w http.ResponseWriter, flusher http.Flusher, se *SanitizedError) {
	if se == nil {
		return
	}
	payload := map[string]any{
		"error": map[string]any{
			"code":    se.Code,
			"message": se.Message,
			"type":    string(se.Class),
		},
	}
	b, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(w, "event: error\ndata: %s\n\n", b)
	flusher.Flush()
}

// CollectStreamToResponse consumes an UpstreamStream into a unified ChatResponse.
func CollectStreamToResponse(stream UpstreamStream, model string) (*ChatResponse, error) {
	var textBuf strings.Builder
	var reasoningBuf strings.Builder
	var tools toolCallAccumulator
	var usage UsageInfo
	var id string
	var finish string

	for {
		delta, err := stream.Next()
		if err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		if delta.Error != nil {
			return nil, delta.Error
		}
		if delta.ID != "" && id == "" {
			id = delta.ID
		}
		if delta.Model != "" && model == "" {
			model = delta.Model
		}
		if delta.Content != "" {
			textBuf.WriteString(delta.Content)
		}
		if delta.ReasoningContent != "" {
			reasoningBuf.WriteString(delta.ReasoningContent)
		}
		for _, tc := range delta.ToolCalls {
			tools.AddDelta(tc)
		}
		if delta.FinishReason != "" {
			finish = delta.FinishReason
		}
		if delta.Usage != nil {
			mergeUsageInfo(&usage, *delta.Usage)
		}
	}

	keptTools := tools.Finalize()
	return &ChatResponse{
		ID:               id,
		Model:            model,
		Created:          time.Now().Unix(),
		Content:          textBuf.String(),
		ReasoningContent: reasoningBuf.String(),
		ToolCalls:        keptTools,
		FinishReason:     resolveFinishReason(finish, len(keptTools) > 0),
		Usage:            usage,
	}, nil
}

type toolCallAccumulator struct {
	byIndex map[int]*ToolCall
}

func (a *toolCallAccumulator) AddDelta(d ToolCallDelta) {
	if a.byIndex == nil {
		a.byIndex = make(map[int]*ToolCall)
	}
	tc, ok := a.byIndex[d.Index]
	if !ok {
		typ := d.Type
		if typ == "" {
			typ = "function"
		}
		tc = &ToolCall{
			ID:   d.ID,
			Type: typ,
		}
		a.byIndex[d.Index] = tc
	}
	if d.ID != "" {
		tc.ID = d.ID
	}
	if d.Type != "" {
		tc.Type = d.Type
	}
	if d.Name != "" {
		tc.Function.Name += d.Name
	}
	if d.Arguments != "" {
		tc.Function.Arguments += d.Arguments
	}
}

func (a *toolCallAccumulator) Finalize() []ToolCall {
	if len(a.byIndex) == 0 {
		return nil
	}
	indices := make([]int, 0, len(a.byIndex))
	for idx := range a.byIndex {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	out := make([]ToolCall, 0, len(indices))
	for _, idx := range indices {
		tc := *a.byIndex[idx]
		if tc.ID == "" {
			tc.ID = "call_" + strconv.Itoa(idx)
		}
		if tc.Type == "" {
			tc.Type = "function"
		}
		if strings.TrimSpace(tc.Function.Arguments) == "" {
			tc.Function.Arguments = "{}"
		}
		out = append(out, tc)
	}
	return out
}

func mergeUsageInfo(dst *UsageInfo, src UsageInfo) {
	if src.PromptTokens > 0 {
		dst.PromptTokens = src.PromptTokens
	}
	if src.CompletionTokens > 0 {
		dst.CompletionTokens = src.CompletionTokens
	}
	if src.TotalTokens > 0 {
		dst.TotalTokens = src.TotalTokens
	}
	if src.CachedTokens > 0 {
		dst.CachedTokens = src.CachedTokens
	}
	if src.CacheCreationTokens > 0 {
		dst.CacheCreationTokens = src.CacheCreationTokens
	}
	if src.ReasoningTokens > 0 {
		dst.ReasoningTokens = src.ReasoningTokens
	}
	if dst.TotalTokens == 0 && (dst.PromptTokens > 0 || dst.CompletionTokens > 0) {
		dst.TotalTokens = dst.PromptTokens + dst.CompletionTokens
	}
}

func resolveFinishReason(finishReason string, hasToolCalls bool) string {
	switch strings.ToLower(strings.TrimSpace(finishReason)) {
	case "tool_calls", "function_call":
		return "tool_calls"
	case "length", "max_tokens":
		return "length"
	case "content_filter":
		return "content_filter"
	case "":
		if hasToolCalls {
			return "tool_calls"
		}
		return "stop"
	default:
		return finishReason
	}
}

// GenPrefixedID returns a unique opaque identifier with prefix.
func GenPrefixedID(prefix string) string {
	return prefix + strings.ReplaceAll(uuid.NewString(), "-", "")[:16]
}
