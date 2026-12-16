package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"
)

const (
	playgroundRateWindow              = 1 * time.Minute
	playgroundMaxRequests             = 12
	maxPlaygroundPeers                = 4096
	maxPlaygroundBodyBytes            = 12 << 20
	maxPlaygroundMemoryBodyBytes      = 12 << 20
	maxStreamErrorBytes               = 1 << 20
	maxPlaygroundCompressionModeBytes = 128
	playgroundExecuteTimeout          = 120 * time.Second
)

var errPlaygroundResponseTooLarge = errors.New("playground response exceeded maximum buffer size")

type PlaygroundRequest struct {
	Provider        string   `json:"provider"`
	AccountID       string   `json:"account_id,omitempty"`
	Endpoint        string   `json:"endpoint"`
	Model           string   `json:"model"`
	System          string   `json:"system"`
	Prompt          string   `json:"prompt"`
	Messages        []any    `json:"messages,omitempty"`
	Temperature     *float64 `json:"temperature"`
	MaxTokens       int      `json:"max_tokens"`
	Stream          bool     `json:"stream"`
	CompressionMode string   `json:"compression_mode,omitempty"`
}

type PlaygroundResponse struct {
	OK             bool                  `json:"ok"`
	HTTPStatus     int                   `json:"http_status"`
	DurationMS     int64                 `json:"duration_ms"`
	RoutedProvider string                `json:"routed_provider"`
	RequestID      string                `json:"request_id,omitempty"`
	Compression    string                `json:"compression,omitempty"`
	ToolCalls      []PlaygroundToolTrace `json:"tool_calls,omitempty"`
	Response       any                   `json:"response"`
}

type PlaygroundHandler struct {
	registry  *Registry
	gateway   http.Handler
	extras    GatewayExtras
	mu        sync.Mutex
	attempts  map[string][]time.Time
	nextPrune time.Time
	now       func() time.Time
}

func NewPlaygroundHandler(registry *Registry, gateway http.Handler) *PlaygroundHandler {
	var extras GatewayExtras
	if gr, ok := gateway.(*gatewayRouter); ok && gr != nil {
		extras = gr.extras
	}
	return NewPlaygroundHandlerWithExtras(registry, gateway, extras)
}

// NewPlaygroundHandlerWithExtras constructs a PlaygroundHandler with explicit hosted web tools wiring.
func NewPlaygroundHandlerWithExtras(registry *Registry, gateway http.Handler, extras GatewayExtras) *PlaygroundHandler {
	return &PlaygroundHandler{
		registry: registry,
		gateway:  gateway,
		extras:   extras,
		attempts: make(map[string][]time.Time),
		now:      time.Now,
	}
}

func (p *PlaygroundHandler) HandleInference(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		writeAuthError(w, http.StatusMethodNotAllowed, "method_not_allowed", "Use POST for playground inference.")
		return
	}
	if p.gateway == nil {
		writeAuthError(w, http.StatusServiceUnavailable, "gateway_unavailable", "Gateway router is not configured.")
		return
	}
	if !p.allowRequest(directPeerIP(r.RemoteAddr)) {
		writeAuthError(w, http.StatusTooManyRequests, "rate_limited", "Playground rate limit exceeded (max 12 requests per minute).")
		return
	}

	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, maxPlaygroundBodyBytes))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeAuthError(w, http.StatusRequestEntityTooLarge, "body_too_large", "Playground payload exceeds 12 MiB.")
			return
		}
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read playground request body.")
		return
	}

	var input PlaygroundRequest
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	model := strings.TrimSpace(input.Model)
	prompt := strings.TrimSpace(input.Prompt)
	if model == "" || (prompt == "" && len(input.Messages) == 0) {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Model and prompt or messages are required.")
		return
	}

	subPath, payloadMap, upstreamBody, err := buildPlaygroundUpstreamPayloadMap(input, model, prompt)
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	targetPath := subPath
	provider := strings.TrimSpace(input.Provider)
	pin := strings.TrimSpace(input.AccountID)
	if pin != "" && provider != "chatgpt" && provider != "codebuddy" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Account selection is not supported for this provider.")
		return
	}
	if provider != "" && provider != "auto" {
		if !validProviderID(ProviderID(provider)) {
			writeAuthError(w, http.StatusBadRequest, "invalid_provider", "Invalid provider identifier.")
			return
		}
		if p.registry != nil {
			if _, ok := p.registry.Get(ProviderID(provider)); !ok {
				writeAuthError(w, http.StatusNotFound, "provider_not_found", "Requested provider does not exist.")
				return
			}
		}
		targetPath = "/" + provider + subPath
	}

	ctx := withInternalPlaygroundBypass(r.Context())
	if pin != "" {
		ctx = context.WithValue(ctx, playgroundAccountPinKey{}, pin)
	}
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		ctx, cancel = context.WithTimeout(ctx, playgroundExecuteTimeout)
		defer cancel()
	}

	compressionMode := strings.TrimSpace(input.CompressionMode)
	if len(compressionMode) > maxPlaygroundCompressionModeBytes || hasASCIIControlChar(compressionMode) {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Invalid compression_mode value.")
		return
	}

	endpoint := normalizePlaygroundEndpoint(input.Endpoint)
	if input.Stream {
		p.serveStreamingPlayground(ctx, w, provider, endpoint, targetPath, compressionMode, payloadMap, upstreamBody)
		return
	}
	p.serveNonStreamPlayground(ctx, w, provider, endpoint, targetPath, compressionMode, payloadMap, upstreamBody)
}

func (p *PlaygroundHandler) serveStreamingPlayground(
	ctx context.Context,
	w http.ResponseWriter,
	provider, endpoint, targetPath, compressionMode string,
	payloadMap map[string]any,
	upstreamBody []byte,
) {
	bodyBytes := upstreamBody
	for round := 0; round <= maxPlaygroundToolRounds; round++ {
		outReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetPath, bytes.NewReader(bodyBytes))
		if err != nil {
			if round == 0 {
				writeAuthError(w, http.StatusInternalServerError, "request_build_failed", "Failed to build internal inference request.")
			} else {
				emitPlaygroundStreamErrorEvent(w, http.StatusInternalServerError, []byte("Failed to build continuation request."))
			}
			return
		}
		outReq.Header.Set("Content-Type", "application/json")
		outReq.Header.Set("Accept", "text/event-stream")
		if compressionMode != "" {
			outReq.Header.Set(CompressionHeaderName, compressionMode)
		}

		relay := newPlaygroundSSERelay(w, endpoint, provider, round > 0)
		p.gateway.ServeHTTP(relay, outReq)
		if !relay.streaming {
			if !relay.wroteHeader {
				writeAuthError(w, http.StatusBadGateway, "upstream_error", "Empty response from gateway.")
				return
			}
			if routed := strings.TrimSpace(relay.header.Get("X-Unified2API-Provider")); routed != "" {
				w.Header().Set("X-Unified2API-Provider", routed)
			} else if provider != "" && provider != "auto" {
				w.Header().Set("X-Unified2API-Provider", provider)
			}
			if reqID := strings.TrimSpace(relay.header.Get("X-Request-Id")); reqID != "" {
				w.Header().Set("X-Request-Id", reqID)
			}
			if comp := strings.TrimSpace(relay.header.Get(CompressionHeaderName)); comp != "" {
				w.Header().Set(CompressionHeaderName, comp)
			}
			code, message := extractPlaygroundStreamError(relay.status, relay.errBuf.Bytes())
			writeAuthError(w, relay.status, code, message)
			return
		}
		if relay.committedError {
			emitPlaygroundStreamErrorEvent(w, relay.status, relay.errBuf.Bytes())
			return
		}
		if relay.bufferOverflow {
			emitPlaygroundStreamErrorEvent(w, http.StatusBadGateway, []byte("Upstream stream frame exceeded maximum buffer size."))
			return
		}
		if round > 0 && !relay.wroteHeader {
			emitPlaygroundStreamErrorEvent(w, http.StatusBadGateway, []byte("Empty response from gateway."))
			return
		}
		if err := relay.FinalizeInput(); err != nil {
			emitPlaygroundStreamErrorEvent(w, http.StatusBadGateway, []byte(err.Error()))
			return
		}

		calls := relay.PendingToolCalls()
		if len(calls) == 0 || round == maxPlaygroundToolRounds {
			_ = relay.FlushTerminal()
			return
		}

		results := make([]playgroundToolExecResult, len(calls))
		for i, tc := range calls {
			res := p.executePlaygroundTool(ctx, tc)
			results[i] = res
			emitPlaygroundToolEvent(w, res.Trace)
		}
		if txt := relay.assistantText.String(); txt != "" && !strings.HasSuffix(txt, "\n") {
			emitPlaygroundSeparatorDelta(w, endpoint)
		}
		appendToolTurn(endpoint, payloadMap, relay.assistantText.String(), calls, results)
		encoded, err := json.Marshal(payloadMap)
		if err != nil {
			emitPlaygroundStreamErrorEvent(w, http.StatusInternalServerError, []byte(err.Error()))
			return
		}
		bodyBytes = encoded
	}
}

func (p *PlaygroundHandler) serveNonStreamPlayground(
	ctx context.Context,
	w http.ResponseWriter,
	provider, endpoint, targetPath, compressionMode string,
	payloadMap map[string]any,
	upstreamBody []byte,
) {
	started := time.Now()
	bodyBytes := upstreamBody
	var capture *memoryWriter
	var rawResp []byte
	var toolTrace []PlaygroundToolTrace
	var compressionHeader string

	for round := 0; round <= maxPlaygroundToolRounds; round++ {
		outReq, err := http.NewRequestWithContext(ctx, http.MethodPost, targetPath, bytes.NewReader(bodyBytes))
		if err != nil {
			writeAuthError(w, http.StatusInternalServerError, "request_build_failed", "Failed to build internal inference request.")
			return
		}
		outReq.Header.Set("Content-Type", "application/json")
		outReq.Header.Set("Accept", "application/json")
		if compressionMode != "" {
			outReq.Header.Set(CompressionHeaderName, compressionMode)
		}

		capture = newMemoryWriter()
		p.gateway.ServeHTTP(capture, outReq)
		if comp := strings.TrimSpace(capture.header.Get(CompressionHeaderName)); comp != "" {
			compressionHeader = comp
		}
		if capture.overflowed {
			capture.status = http.StatusBadGateway
			rawResp = []byte(`{"error":{"code":"response_too_large","message":"Upstream response exceeded maximum buffer size."}}`)
			break
		}
		rawResp = bytes.TrimSpace(capture.buf.Bytes())

		if capture.status < 200 || capture.status >= 300 || round == maxPlaygroundToolRounds {
			break
		}
		assistantText, calls := extractNonStreamToolCalls(endpoint, rawResp)
		if len(calls) == 0 {
			break
		}
		results := make([]playgroundToolExecResult, len(calls))
		for i, tc := range calls {
			res := p.executePlaygroundTool(ctx, tc)
			results[i] = res
			toolTrace = append(toolTrace, res.Trace)
		}
		appendToolTurn(endpoint, payloadMap, assistantText, calls, results)
		encoded, err := json.Marshal(payloadMap)
		if err != nil {
			break
		}
		bodyBytes = encoded
	}

	elapsedMS := max(int64(0), time.Since(started).Milliseconds())
	var responsePayload any = map[string]any{}
	if len(rawResp) > 0 {
		if json.Valid(rawResp) {
			responsePayload = json.RawMessage(slices.Clone(rawResp))
		} else {
			responsePayload = string(rawResp)
		}
	}

	requestID := strings.TrimSpace(capture.header.Get("X-Request-Id"))
	if requestID == "" && len(rawResp) > 0 {
		requestID = strings.TrimSpace(gjson.GetBytes(rawResp, "id").String())
	}

	routed := strings.TrimSpace(capture.header.Get("X-Unified2API-Provider"))
	if routed == "" && provider != "" && provider != "auto" && capture.status < 400 {
		routed = provider
	}

	writeAuthJSON(w, http.StatusOK, PlaygroundResponse{
		OK:             capture.status >= 200 && capture.status < 300,
		HTTPStatus:     capture.status,
		DurationMS:     elapsedMS,
		RoutedProvider: routed,
		RequestID:      requestID,
		Compression:    compressionHeader,
		ToolCalls:      toolTrace,
		Response:       responsePayload,
	})
}

func (p *PlaygroundHandler) allowRequest(peer string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	now := p.now()
	cutoff := now.Add(-playgroundRateWindow)
	if !now.Before(p.nextPrune) {
		for key, hits := range p.attempts {
			if len(hits) == 0 || !hits[len(hits)-1].After(cutoff) {
				delete(p.attempts, key)
			}
		}
		p.nextPrune = now.Add(time.Minute)
	}
	hits := p.attempts[peer]
	for len(hits) > 0 && !hits[0].After(cutoff) {
		hits = hits[1:]
	}
	if len(hits) >= playgroundMaxRequests || (len(hits) == 0 && len(p.attempts) >= maxPlaygroundPeers) {
		return false
	}
	p.attempts[peer] = append(hits, now)
	return true
}

func buildPlaygroundUpstreamPayload(in PlaygroundRequest, model, prompt string) (string, []byte, error) {
	subPath, _, encoded, err := buildPlaygroundUpstreamPayloadMap(in, model, prompt)
	return subPath, encoded, err
}

func buildPlaygroundUpstreamPayloadMap(in PlaygroundRequest, model, prompt string) (string, map[string]any, []byte, error) {
	endpoint := strings.TrimSpace(in.Endpoint)
	if endpoint == "" {
		endpoint = "chat"
	}

	payload := map[string]any{
		"model":  model,
		"stream": in.Stream,
	}
	if in.Temperature != nil {
		payload["temperature"] = *in.Temperature
	}

	var subPath string
	switch endpoint {
	case "chat":
		subPath = "/v1/chat/completions"
		msgs := make([]any, 0, len(in.Messages)+2)
		if sys := strings.TrimSpace(in.System); sys != "" {
			msgs = append(msgs, map[string]any{"role": "system", "content": sys})
		}
		if len(in.Messages) > 0 {
			msgs = append(msgs, in.Messages...)
		}
		if prompt != "" {
			msgs = append(msgs, map[string]any{"role": "user", "content": prompt})
		}
		payload["messages"] = msgs
		if in.MaxTokens > 0 {
			payload["max_tokens"] = in.MaxTokens
		}
	case "responses":
		subPath = "/v1/responses"
		var sysParts []string
		if sys := strings.TrimSpace(in.System); sys != "" {
			sysParts = append(sysParts, sys)
		}
		if len(in.Messages) > 0 {
			items, hoisted := convertMessagesForResponses(in.Messages)
			sysParts = append(sysParts, hoisted...)
			if prompt != "" {
				items = append(items, map[string]any{"role": "user", "content": prompt})
			}
			payload["input"] = items
		} else {
			payload["input"] = prompt
		}
		if len(sysParts) > 0 {
			payload["instructions"] = strings.Join(sysParts, "\n\n")
		}
		if in.MaxTokens > 0 {
			payload["max_output_tokens"] = in.MaxTokens
		}
	case "messages":
		subPath = "/v1/messages"
		var sysParts []string
		if sys := strings.TrimSpace(in.System); sys != "" {
			sysParts = append(sysParts, sys)
		}
		if len(in.Messages) > 0 {
			msgs, hoisted := convertMessagesForAnthropic(in.Messages)
			sysParts = append(sysParts, hoisted...)
			if prompt != "" {
				msgs = append(msgs, map[string]any{"role": "user", "content": prompt})
			}
			payload["messages"] = msgs
		} else {
			payload["messages"] = []any{map[string]any{"role": "user", "content": prompt}}
		}
		if len(sysParts) > 0 {
			payload["system"] = strings.Join(sysParts, "\n\n")
		}
		maxTokens := in.MaxTokens
		if maxTokens <= 0 {
			maxTokens = 1024
		}
		payload["max_tokens"] = maxTokens
	default:
		return "", nil, nil, errors.New("endpoint must be chat, responses, or messages")
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", nil, nil, err
	}
	return subPath, payload, encoded, nil
}

func convertMessagesForAnthropic(messages []any) ([]any, []string) {
	out := make([]any, 0, len(messages))
	var systemParts []string
	for _, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok {
			out = append(out, raw)
			continue
		}
		role, _ := msg["role"].(string)
		if strings.EqualFold(strings.TrimSpace(role), "system") {
			if text := extractMessageText(msg["content"]); text != "" {
				systemParts = append(systemParts, text)
			}
			continue
		}
		cloned := maps.Clone(msg)
		if parts, ok := cloned["content"].([]any); ok {
			converted := make([]any, 0, len(parts))
			for _, part := range parts {
				converted = append(converted, convertPartForAnthropic(part))
			}
			cloned["content"] = converted
		}
		out = append(out, cloned)
	}
	return out, systemParts
}

func convertPartForAnthropic(raw any) any {
	part, ok := raw.(map[string]any)
	if !ok {
		return raw
	}
	partType, _ := part["type"].(string)
	switch partType {
	case "input_text", "output_text":
		return map[string]any{"type": "text", "text": part["text"]}
	case "image_url", "input_image":
		rawURL := extractImageURL(part)
		if rawURL == "" {
			return part
		}
		lower := strings.ToLower(rawURL)
		if strings.HasPrefix(lower, "data:") {
			if header, data, ok := strings.Cut(rawURL[len("data:"):], ","); ok {
				metaParts := strings.Split(header, ";")
				mediaType := strings.TrimSpace(metaParts[0])
				isBase64 := false
				for _, seg := range metaParts[1:] {
					if strings.EqualFold(strings.TrimSpace(seg), "base64") {
						isBase64 = true
						break
					}
				}
				if isBase64 && strings.TrimSpace(data) != "" {
					if mediaType == "" {
						mediaType = "application/octet-stream"
					}
					return map[string]any{
						"type": "image",
						"source": map[string]any{
							"type":       "base64",
							"media_type": mediaType,
							"data":       strings.TrimSpace(data),
						},
					}
				}
			}
		}
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
			return map[string]any{
				"type": "image",
				"source": map[string]any{
					"type": "url",
					"url":  rawURL,
				},
			}
		}
		return part
	default:
		return part
	}
}

func convertMessagesForResponses(messages []any) ([]any, []string) {
	out := make([]any, 0, len(messages))
	var systemParts []string
	for _, raw := range messages {
		msg, ok := raw.(map[string]any)
		if !ok {
			out = append(out, raw)
			continue
		}
		role := strings.TrimSpace(stringField(msg, "role"))
		if strings.EqualFold(role, "system") {
			if text := extractMessageText(msg["content"]); text != "" {
				systemParts = append(systemParts, text)
			}
			continue
		}
		cloned := maps.Clone(msg)
		if parts, ok := cloned["content"].([]any); ok {
			converted := make([]any, 0, len(parts))
			for _, part := range parts {
				converted = append(converted, convertPartForResponses(role, part))
			}
			cloned["content"] = converted
		}
		out = append(out, cloned)
	}
	return out, systemParts
}

func convertPartForResponses(role string, raw any) any {
	part, ok := raw.(map[string]any)
	if !ok {
		return raw
	}
	partType, _ := part["type"].(string)
	switch partType {
	case "text":
		target := "input_text"
		if strings.EqualFold(role, "assistant") {
			target = "output_text"
		}
		return map[string]any{"type": target, "text": part["text"]}
	case "image_url":
		if rawURL := extractImageURL(part); rawURL != "" {
			return map[string]any{"type": "input_image", "image_url": rawURL}
		}
		return part
	default:
		return part
	}
}

func extractImageURL(part map[string]any) string {
	switch img := part["image_url"].(type) {
	case string:
		return strings.TrimSpace(img)
	case map[string]any:
		return strings.TrimSpace(stringField(img, "url"))
	default:
		return ""
	}
}

func extractMessageText(content any) string {
	switch v := content.(type) {
	case string:
		return strings.TrimSpace(v)
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			if text := strings.TrimSpace(stringField(m, "text")); text != "" {
				parts = append(parts, text)
			}
		}
		return strings.Join(parts, "\n")
	default:
		return ""
	}
}

func hasASCIIControlChar(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == 0x7f {
			return true
		}
	}
	return false
}

func stringField(m map[string]any, key string) string {
	v, _ := m[key].(string)
	return v
}

func extractPlaygroundStreamError(status int, raw []byte) (string, string) {
	trimmed := bytes.TrimSpace(raw)
	code := ""
	message := ""
	if len(trimmed) > 0 && json.Valid(trimmed) {
		code = strings.TrimSpace(gjson.GetBytes(trimmed, "error.code").String())
		if code == "" {
			code = strings.TrimSpace(gjson.GetBytes(trimmed, "error.type").String())
		}
		message = strings.TrimSpace(gjson.GetBytes(trimmed, "error.message").String())
		if message == "" {
			if errVal := gjson.GetBytes(trimmed, "error"); errVal.Type == gjson.String {
				message = strings.TrimSpace(errVal.String())
			}
		}
		if message == "" {
			message = strings.TrimSpace(gjson.GetBytes(trimmed, "message").String())
		}
	}
	if code == "" {
		code = fmt.Sprintf("http_%d", status)
	}
	if message == "" {
		if len(trimmed) > 0 {
			message = string(trimmed)
		} else {
			message = http.StatusText(status)
		}
	}
	return code, message
}

type playgroundStreamWriter struct {
	target      http.ResponseWriter
	fallbackPrv string
	header      http.Header
	status      int
	wroteHeader bool
	streaming   bool
	buf         bytes.Buffer
}

func newPlaygroundStreamWriter(w http.ResponseWriter, fallbackProvider string) *playgroundStreamWriter {
	return &playgroundStreamWriter{
		target:      w,
		fallbackPrv: fallbackProvider,
		header:      make(http.Header),
		status:      http.StatusOK,
	}
}

func (s *playgroundStreamWriter) Header() http.Header {
	if s.streaming {
		return s.target.Header()
	}
	return s.header
}

func (s *playgroundStreamWriter) WriteHeader(code int) {
	if s.wroteHeader {
		return
	}
	s.wroteHeader = true
	s.status = code
	if code < 200 || code >= 300 {
		return
	}
	s.streaming = true
	dst := s.target.Header()
	for k, vals := range s.header {
		dst[k] = slices.Clone(vals)
	}
	if strings.TrimSpace(dst.Get("Content-Type")) == "" {
		dst.Set("Content-Type", "text/event-stream; charset=utf-8")
	}
	if strings.TrimSpace(dst.Get("Cache-Control")) == "" {
		dst.Set("Cache-Control", "no-cache")
	}
	dst.Set("X-Accel-Buffering", "no")
	if strings.TrimSpace(dst.Get("X-Unified2API-Provider")) == "" && s.fallbackPrv != "" && s.fallbackPrv != "auto" {
		dst.Set("X-Unified2API-Provider", s.fallbackPrv)
	}
	s.target.WriteHeader(code)
}

func (s *playgroundStreamWriter) Write(p []byte) (int, error) {
	if !s.wroteHeader {
		s.WriteHeader(http.StatusOK)
	}
	if s.streaming {
		return s.target.Write(p)
	}
	if rem := maxStreamErrorBytes - s.buf.Len(); rem > 0 {
		if len(p) > rem {
			_, _ = s.buf.Write(p[:rem])
		} else {
			_, _ = s.buf.Write(p)
		}
	}
	return len(p), nil
}

func (s *playgroundStreamWriter) Flush() {
	if !s.wroteHeader {
		s.WriteHeader(http.StatusOK)
	}
	if s.streaming {
		if flusher, ok := s.target.(http.Flusher); ok {
			flusher.Flush()
		}
	}
}

type memoryWriter struct {
	header      http.Header
	status      int
	wroteHeader bool
	buf         bytes.Buffer
	maxBytes    int
	overflowed  bool
}

func newMemoryWriter() *memoryWriter {
	return newMemoryWriterWithLimit(maxPlaygroundMemoryBodyBytes)
}

func newMemoryWriterWithLimit(limit int) *memoryWriter {
	if limit <= 0 {
		limit = maxPlaygroundMemoryBodyBytes
	}
	return &memoryWriter{
		header:   make(http.Header),
		status:   http.StatusOK,
		maxBytes: limit,
	}
}

func (m *memoryWriter) Header() http.Header { return m.header }

func (m *memoryWriter) WriteHeader(code int) {
	if m.wroteHeader {
		return
	}
	m.status = code
	m.wroteHeader = true
}

func (m *memoryWriter) Write(p []byte) (int, error) {
	if !m.wroteHeader {
		m.WriteHeader(http.StatusOK)
	}
	if m.maxBytes > 0 {
		rem := m.maxBytes - m.buf.Len()
		if rem <= 0 {
			m.overflowed = true
			return 0, errPlaygroundResponseTooLarge
		}
		if len(p) > rem {
			_, _ = m.buf.Write(p[:rem])
			m.overflowed = true
			return rem, errPlaygroundResponseTooLarge
		}
	}
	return m.buf.Write(p)
}

func (m *memoryWriter) Flush() {}
