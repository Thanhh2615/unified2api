package freekit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/tidwall/gjson"

	"unified2api/internal/security"
)

const (
	maxErrorBodyReadBytes = 64 << 10
	peekInitialReadBytes  = 4096
	maxSSELineBytes       = 4 << 20
)

// UpstreamExecutor is implemented by each concrete free-tier provider package.
type UpstreamExecutor interface {
	Send(ctx context.Context, client *http.Client, baseURL string, key KeyConfig, req *ChatRequest) (*SendResult, error)
	FetchModels(ctx context.Context, client *http.Client, baseURL string, key KeyConfig) ([]ModelEntry, error)
}

// SendResult holds either a non-streaming ChatResponse or a streaming UpstreamStream.
type SendResult struct {
	StatusCode int
	Headers    http.Header
	RateLimit  *RateLimitInfo
	Response   *ChatResponse
	Stream     UpstreamStream
}

// UpstreamStream yields normalized StreamDelta items until io.EOF.
type UpstreamStream interface {
	Next() (StreamDelta, error)
	Close() error
}

// SanitizedError is a client-safe upstream failure carrying status, class,
// vendor code, and a secret-redacted truncated message (never raw bodies).
type SanitizedError struct {
	StatusCode     int               `json:"status_code"`
	Class          ErrorClass        `json:"error_class"`
	Code           string            `json:"code,omitempty"`
	Message        string            `json:"message"`
	RetryAfter     time.Duration     `json:"-"`
	Classification *ErrorDisposition `json:"-"`
}

// ErrorDisposition preserves key-pool routing flags across sanitization.
type ErrorDisposition struct {
	Retryable   bool
	PenalizeKey bool
	ModelScoped bool
	DailyQuota  bool
}

func (e *SanitizedError) Error() string {
	if e == nil {
		return ""
	}
	if e.Code != "" {
		return fmt.Sprintf("upstream %s (%s): %s", e.Class, e.Code, e.Message)
	}
	return fmt.Sprintf("upstream %s: %s", e.Class, e.Message)
}

// JSONMap returns a standardized OpenAI-compatible error envelope without raw bodies.
func (e *SanitizedError) JSONMap() map[string]any {
	return map[string]any{
		"status":      e.StatusCode,
		"error_class": string(e.Class),
		"error": map[string]any{
			"code":    e.Code,
			"message": e.Message,
			"type":    string(e.Class),
		},
	}
}

type multiReadCloser struct {
	io.Reader
	closer io.Closer
}

func (m *multiReadCloser) Close() error {
	if m.closer != nil {
		return m.closer.Close()
	}
	return nil
}

// PeekResponseForError inspects resp before committing HTTP 200 to the client:
//   - Status >= 400 reads bounded body, classifies it, and returns a sanitized/redacted error.
//   - Status 2xx inspects initial non-whitespace bytes; if JSON error payload appears before
//     SSE or valid completion data, surfaces a sanitized/redacted error.
//   - Otherwise reattaches all peeked bytes cleanly onto resp.Body.
func PeekResponseForError(resp *http.Response, providerID string, expectSSE bool, redactor *security.Redactor, maxCap time.Duration) (*http.Response, *ClassifiedError, *SanitizedError) {
	if resp == nil {
		ce := ClassifiedError{Class: ErrClassNetwork, StatusCode: http.StatusBadGateway, Retryable: true, PenalizeKey: true, Message: "empty upstream response"}
		return nil, &ce, &SanitizedError{StatusCode: http.StatusBadGateway, Class: ce.Class, Message: ce.Message}
	}

	now := time.Now().UTC()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyReadBytes))
		_ = resp.Body.Close()
		ce := ClassifyUpstreamError(providerID, resp.StatusCode, resp.Header, body, now, maxCap)
		se := sanitizeClassifiedError(ce, resp.StatusCode, redactor)
		return nil, &ce, se
	}

	peeked, readErr := readInitialPeek(resp.Body)
	trimmed := bytes.TrimSpace(peeked)

	isJSONError := false
	if len(trimmed) > 0 && trimmed[0] == '{' {
		if expectSSE {
			isJSONError = true
		} else if bytes.Contains(trimmed, []byte(`"error"`)) || bytes.Contains(trimmed, []byte(`"errors"`)) {
			isJSONError = true
		}
	}

	if isJSONError {
		rest, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyReadBytes-int64(len(peeked))))
		fullBody := append(peeked, rest...)
		if looksLikeErrorEnvelope(fullBody, expectSSE) {
			_ = resp.Body.Close()
			inferredStatus := inferErrorStatusFromBody(fullBody, resp.Header)
			ce := ClassifyUpstreamError(providerID, inferredStatus, resp.Header, fullBody, now, maxCap)
			se := sanitizeClassifiedError(ce, inferredStatus, redactor)
			return nil, &ce, se
		}
		// Valid non-stream JSON response that happened to mention "error" inside content.
		resp.Body = &multiReadCloser{
			Reader: io.MultiReader(bytes.NewReader(fullBody), resp.Body),
			closer: resp.Body,
		}
		return resp, nil, nil
	}

	if len(peeked) == 0 && readErr != nil && !errors.Is(readErr, io.EOF) {
		_ = resp.Body.Close()
		ce := ClassifyTransportError(readErr)
		se := sanitizeClassifiedError(ce, http.StatusBadGateway, redactor)
		return nil, &ce, se
	}

	resp.Body = &multiReadCloser{
		Reader: io.MultiReader(bytes.NewReader(peeked), resp.Body),
		closer: resp.Body,
	}
	return resp, nil, nil
}

func readInitialPeek(r io.Reader) ([]byte, error) {
	if r == nil {
		return nil, io.EOF
	}
	buf := make([]byte, peekInitialReadBytes)
	var out []byte
	for len(out) < peekInitialReadBytes {
		n, err := r.Read(buf[:peekInitialReadBytes-len(out)])
		if n > 0 {
			out = append(out, buf[:n]...)
			if len(bytes.TrimSpace(out)) > 0 {
				return out, err
			}
		}
		if err != nil {
			return out, err
		}
	}
	return out, nil
}

func looksLikeErrorEnvelope(body []byte, expectSSE bool) bool {
	if !gjson.ValidBytes(body) {
		return expectSSE
	}
	if gjson.GetBytes(body, "choices").Exists() || gjson.GetBytes(body, "candidates").Exists() || gjson.GetBytes(body, "output").Exists() {
		return false
	}
	if gjson.GetBytes(body, "error").Exists() {
		return true
	}
	if errs := gjson.GetBytes(body, "errors"); errs.Exists() && errs.IsArray() && len(errs.Array()) > 0 {
		return true
	}
	return expectSSE && strings.EqualFold(gjson.GetBytes(body, "type").String(), "error")
}

func inferErrorStatusFromBody(body []byte, headers http.Header) int {
	if code := int(gjson.GetBytes(body, "error.code").Int()); code >= 400 && code <= 599 {
		return code
	}
	if code := int(gjson.GetBytes(body, "status").Int()); code >= 400 && code <= 599 {
		return code
	}
	cfCode := int(gjson.GetBytes(body, "errors.0.code").Int())
	if cfCode == 4006 {
		return http.StatusTooManyRequests
	}
	errCode := strings.ToLower(gjson.GetBytes(body, "error.code").String())
	errMsg := strings.ToLower(gjson.GetBytes(body, "error.message").String())
	cfMsg := strings.ToLower(gjson.GetBytes(body, "errors.0.message").String())
	if strings.Contains(errCode, "rate_limit") || strings.Contains(errMsg, "rate limit") || strings.Contains(errMsg, "quota") ||
		strings.Contains(cfMsg, "neuron") || strings.Contains(cfMsg, "daily") || strings.Contains(cfMsg, "rate limit") {
		return http.StatusTooManyRequests
	}
	if strings.Contains(errCode, "auth") || strings.Contains(errCode, "invalid_api_key") || strings.Contains(errMsg, "unauthorized") {
		return http.StatusUnauthorized
	}
	if headers != nil && headers.Get("Retry-After") != "" {
		return http.StatusTooManyRequests
	}
	return http.StatusBadGateway
}

func sanitizeClassifiedError(ce ClassifiedError, status int, redactor *security.Redactor) *SanitizedError {
	if status < 400 {
		status = http.StatusBadGateway
	}
	code := SanitizeErrorMessage(ce.Code, redactor, 64)
	msg := SanitizeErrorMessage(ce.Message, redactor, 240)
	if msg == "" {
		msg = http.StatusText(status)
	}
	return &SanitizedError{
		StatusCode: status,
		Class:      ce.Class,
		Code:       code,
		Message:    msg,
		RetryAfter: ce.RetryAfter,
		Classification: &ErrorDisposition{
			Retryable:   ce.Retryable,
			PenalizeKey: ce.PenalizeKey,
			ModelScoped: ce.ModelScoped,
			DailyQuota:  ce.DailyQuota,
		},
	}
}

// SanitizeErrorMessage scrubs configured secrets and truncates to maxLen.
func SanitizeErrorMessage(raw string, redactor *security.Redactor, maxLen int) string {
	cleaned := strings.TrimSpace(raw)
	if redactor != nil && cleaned != "" {
		cleaned = redactor.Scrub(cleaned)
	}
	return truncateMessage(cleaned, maxLen)
}

// PostJSONAndDecode sends a non-streaming JSON POST through the failover HTTP
// client, converts upstream failures into sanitized errors, and decodes the
// success body into out. Every provider-specific task executor (embeddings,
// rerank) funnels through here so error classification stays identical.
func PostJSONAndDecode(
	ctx context.Context,
	client *http.Client,
	endpointURL string,
	headers http.Header,
	body []byte,
	providerID string,
	redactor *security.Redactor,
	out any,
) error {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json")
	for k, vals := range headers {
		for _, v := range vals {
			httpReq.Header.Set(k, v)
		}
	}

	resp, err := DoRequestAndPeek(ctx, client, httpReq, providerID, false, redactor, retryAfterMaxCapFromContext(ctx))
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32<<20))
	if err != nil {
		ce := ClassifyTransportError(err)
		return &UpstreamCallError{
			Classified: ce,
			Sanitized:  sanitizeClassifiedError(ce, http.StatusBadGateway, redactor),
			Cause:      err,
		}
	}
	if err := json.Unmarshal(raw, out); err != nil {
		ce := ClassifiedError{
			Class:       ErrClassUnavailable,
			StatusCode:  http.StatusBadGateway,
			Retryable:   true,
			PenalizeKey: true,
			Message:     "upstream returned invalid JSON response",
		}
		return &UpstreamCallError{
			Classified: ce,
			Sanitized:  sanitizeClassifiedError(ce, http.StatusBadGateway, redactor),
			Cause:      err,
		}
	}
	return nil
}

// DecodeOpenAIChatResponse parses a standard OpenAI Chat Completions JSON response into ChatResponse IR.
func DecodeOpenAIChatResponse(body []byte, model string) (*ChatResponse, error) {
	if !gjson.ValidBytes(body) {
		return nil, errors.New("upstream returned invalid JSON response")
	}
	id := gjson.GetBytes(body, "id").String()
	if m := gjson.GetBytes(body, "model").String(); m != "" {
		model = m
	}
	created := gjson.GetBytes(body, "created").Int()

	choice := gjson.GetBytes(body, "choices.0")
	content := choice.Get("message.content").String()
	reasoning := choice.Get("message.reasoning_content").String()
	if reasoning == "" {
		reasoning = choice.Get("message.reasoning").String()
	}
	finish := choice.Get("finish_reason").String()

	var toolCalls []ToolCall
	if tcArr := choice.Get("message.tool_calls"); tcArr.IsArray() {
		_ = json.Unmarshal([]byte(tcArr.Raw), &toolCalls)
	}

	usage := parseUsageFromGJSON(gjson.GetBytes(body, "usage"))
	return &ChatResponse{
		ID:               id,
		Model:            model,
		Created:          created,
		Content:          content,
		ReasoningContent: reasoning,
		ToolCalls:        toolCalls,
		FinishReason:     resolveFinishReason(finish, len(toolCalls) > 0),
		Usage:            usage,
	}, nil
}

type openAISSEStream struct {
	body       io.ReadCloser
	scanner    *bufio.Scanner
	providerID string
	redactor   *security.Redactor
	done       bool
}

var (
	sseCommentPrefix = []byte(":")
	sseEventPrefix   = []byte("event:")
	sseIDPrefix      = []byte("id:")
	sseDataPrefix    = []byte("data:")
	sseDonePayload   = []byte("[DONE]")
	jsonNullBytes    = []byte("null")
)

type openAISSEChunkWire struct {
	ID      string          `json:"id"`
	Model   string          `json:"model"`
	Error   json.RawMessage `json:"error"`
	Choices []struct {
		Delta struct {
			Role             string `json:"role"`
			Content          string `json:"content"`
			ReasoningContent string `json:"reasoning_content"`
			Reasoning        string `json:"reasoning"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id"`
				Type     string `json:"type"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens             int `json:"prompt_tokens"`
		CompletionTokens         int `json:"completion_tokens"`
		TotalTokens              int `json:"total_tokens"`
		CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
		PromptTokensDetails      *struct {
			CachedTokens int `json:"cached_tokens"`
		} `json:"prompt_tokens_details"`
		CompletionTokensDetails *struct {
			ReasoningTokens int `json:"reasoning_tokens"`
		} `json:"completion_tokens_details"`
	} `json:"usage"`
}

// NewOpenAISSEStream reads standard OpenAI SSE lines and emits normalized StreamDelta events.
func NewOpenAISSEStream(body io.ReadCloser, providerID string, redactor *security.Redactor) UpstreamStream {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 4<<10), maxSSELineBytes)
	return &openAISSEStream{
		body:       body,
		scanner:    scanner,
		providerID: providerID,
		redactor:   redactor,
	}
}

func (s *openAISSEStream) Next() (StreamDelta, error) {
	if s.done {
		return StreamDelta{}, io.EOF
	}
	for s.scanner.Scan() {
		line := bytes.TrimSpace(s.scanner.Bytes())
		if len(line) == 0 || bytes.HasPrefix(line, sseCommentPrefix) || bytes.HasPrefix(line, sseEventPrefix) || bytes.HasPrefix(line, sseIDPrefix) {
			continue
		}
		if !bytes.HasPrefix(line, sseDataPrefix) {
			continue
		}
		payloadBytes := bytes.TrimSpace(line[len(sseDataPrefix):])
		if len(payloadBytes) == 0 {
			continue
		}
		if bytes.Equal(payloadBytes, sseDonePayload) {
			s.done = true
			return StreamDelta{}, io.EOF
		}

		var chunk openAISSEChunkWire
		if err := json.Unmarshal(payloadBytes, &chunk); err != nil {
			continue
		}

		// In-band SSE error JSON after 200 OK commit.
		if errRaw := bytes.TrimSpace(chunk.Error); len(errRaw) > 0 && !bytes.Equal(errRaw, jsonNullBytes) {
			s.done = true
			status := inferErrorStatusFromBody(payloadBytes, nil)
			ce := ClassifyUpstreamError(s.providerID, status, nil, payloadBytes, time.Now().UTC(), 5*time.Minute)
			se := sanitizeClassifiedError(ce, status, s.redactor)
			return StreamDelta{Error: se}, nil
		}

		var delta StreamDelta
		delta.ID = chunk.ID
		delta.Model = chunk.Model

		if len(chunk.Choices) > 0 {
			choice := &chunk.Choices[0]
			d := &choice.Delta
			delta.Role = d.Role
			delta.Content = d.Content
			delta.ReasoningContent = d.ReasoningContent
			if delta.ReasoningContent == "" {
				delta.ReasoningContent = d.Reasoning
			}
			if len(d.ToolCalls) > 0 {
				delta.ToolCalls = make([]ToolCallDelta, len(d.ToolCalls))
				for i := range d.ToolCalls {
					tc := &d.ToolCalls[i]
					delta.ToolCalls[i] = ToolCallDelta{
						Index:     tc.Index,
						ID:        tc.ID,
						Type:      tc.Type,
						Name:      tc.Function.Name,
						Arguments: tc.Function.Arguments,
					}
				}
			}
			delta.FinishReason = choice.FinishReason
		}

		if chunk.Usage != nil {
			u := chunk.Usage
			parsed := UsageInfo{
				PromptTokens:        u.PromptTokens,
				CompletionTokens:    u.CompletionTokens,
				TotalTokens:         u.TotalTokens,
				CacheCreationTokens: u.CacheCreationInputTokens,
			}
			if u.PromptTokensDetails != nil {
				parsed.CachedTokens = u.PromptTokensDetails.CachedTokens
			}
			if u.CompletionTokensDetails != nil {
				parsed.ReasoningTokens = u.CompletionTokensDetails.ReasoningTokens
			}
			if parsed.TotalTokens == 0 && (parsed.PromptTokens > 0 || parsed.CompletionTokens > 0) {
				parsed.TotalTokens = parsed.PromptTokens + parsed.CompletionTokens
			}
			delta.Usage = &parsed
		}
		if delta.Content == "" && delta.ReasoningContent == "" && len(delta.ToolCalls) == 0 && delta.FinishReason == "" && delta.Usage == nil && delta.Role == "" {
			continue
		}
		return delta, nil
	}

	if err := s.scanner.Err(); err != nil {
		s.done = true
		return StreamDelta{}, err
	}
	s.done = true
	return StreamDelta{}, io.EOF
}

func (s *openAISSEStream) Close() error {
	s.done = true
	if s.body != nil {
		return s.body.Close()
	}
	return nil
}

func parseUsageFromGJSON(u gjson.Result) UsageInfo {
	if !u.Exists() {
		return UsageInfo{}
	}
	out := UsageInfo{
		PromptTokens:        int(u.Get("prompt_tokens").Int()),
		CompletionTokens:    int(u.Get("completion_tokens").Int()),
		TotalTokens:         int(u.Get("total_tokens").Int()),
		CachedTokens:        int(u.Get("prompt_tokens_details.cached_tokens").Int()),
		CacheCreationTokens: int(u.Get("cache_creation_input_tokens").Int()),
		ReasoningTokens:     int(u.Get("completion_tokens_details.reasoning_tokens").Int()),
	}
	if out.TotalTokens == 0 && (out.PromptTokens > 0 || out.CompletionTokens > 0) {
		out.TotalTokens = out.PromptTokens + out.CompletionTokens
	}
	return out
}

// ParseRateLimitHeaders extracts standard x-ratelimit-* and Retry-After headers.
func ParseRateLimitHeaders(headers http.Header, now time.Time) *RateLimitInfo {
	if headers == nil {
		return nil
	}
	if now.IsZero() {
		now = time.Now().UTC()
	}
	info := &RateLimitInfo{}
	hasAny := false

	parseIntHeader := func(name string, dst *int) {
		if raw := strings.TrimSpace(headers.Get(name)); raw != "" {
			if v, err := strconv.Atoi(raw); err == nil && v >= 0 {
				*dst = v
				hasAny = true
			}
		}
	}

	parseIntHeader("x-ratelimit-limit-requests", &info.RequestsLimit)
	parseIntHeader("x-ratelimit-remaining-requests", &info.RequestsRemaining)
	parseIntHeader("x-ratelimit-limit-tokens", &info.TokensLimit)
	parseIntHeader("x-ratelimit-remaining-tokens", &info.TokensRemaining)

	if info.RequestsLimit == 0 {
		parseIntHeader("x-ratelimit-limit", &info.RequestsLimit)
	}
	if info.RequestsRemaining == 0 {
		parseIntHeader("x-ratelimit-remaining", &info.RequestsRemaining)
	}

	if d, ok := parseResetHeaderValue(headers.Get("x-ratelimit-reset-requests"), now); ok && d >= 0 {
		info.RequestsReset = now.Add(d)
		hasAny = true
	} else if d, ok := parseResetHeaderValue(headers.Get("x-ratelimit-reset"), now); ok && d >= 0 {
		info.RequestsReset = now.Add(d)
		hasAny = true
	}
	if d, ok := parseResetHeaderValue(headers.Get("x-ratelimit-reset-tokens"), now); ok && d >= 0 {
		info.TokensReset = now.Add(d)
		hasAny = true
	}
	if d, ok := ParseRetryAfter(headers.Get("Retry-After"), nil, now, 24*time.Hour); ok && d > 0 {
		info.RetryAfter = d
		hasAny = true
	}

	if !hasAny {
		return nil
	}
	return info
}
