package app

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

const (
	MaxChatRequestBytes      = 50 * 1024 * 1024
	maxBufferedResponseBytes = 32 * 1024 * 1024
)

func (rt *Runtime) HandleChatCompletions(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	r.Body = http.MaxBytesReader(w, r.Body, MaxChatRequestBytes)
	debug := rt.cfg.DebugEnabled()

	var req ChatRequest
	if debug {
		bodyBytes, err := io.ReadAll(r.Body)
		if err != nil {
			rt.writeError(w, http.StatusBadRequest, "invalid_request_error", "bad request body: "+err.Error())
			return
		}
		rt.logf("[CmdCode] Debug chat request body bytes=%d", len(bodyBytes))
		r.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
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
	if len(req.Messages) == 0 {
		rt.writeError(w, http.StatusBadRequest, "invalid_request_error", "messages is required")
		return
	}

	ctx := enrichRequestContext(r)

	resp, acct, err := rt.cc.Send(ctx, &req, scope)
	if err != nil {
		rt.writeSendError(w, err)
		return
	}

	rec := rt.usage.RecorderFor(acct, clientKeyIDFrom(r.Context()))
	if req.Stream {
		includeUsage := req.StreamOptions != nil && req.StreamOptions.IncludeUsage
		rt.handleStreamWithOptions(w, resp, req.Model, rec, includeUsage)
	} else {
		rt.handleNonStream(w, resp, req.Model, rec)
	}
	if err := rt.usage.Save(); err != nil {
		rt.logf("[CmdCode] Save usage failed: %v", err)
	}
}

func enrichRequestContext(r *http.Request) (ctx interface {
	Deadline() (time.Time, bool)
	Done() <-chan struct{}
	Err() error
	Value(any) any
}) {
	c := r.Context()
	if zdr := strings.TrimSpace(r.Header.Get("X-Cmd-Zdr")); zdr != "" {
		c = withCmdZdr(c, zdr)
	}
	if moat := strings.TrimSpace(r.Header.Get("X-Cmd-Moat-Credits")); moat != "" {
		c = withCmdMoatCredits(c, moat)
	}
	if sid := strings.TrimSpace(r.Header.Get("X-Session-Id")); sid != "" {
		c = withSessionID(c, sid)
	}
	return c
}

func (rt *Runtime) writeSendError(w http.ResponseWriter, err error) {
	var invalid *invalidRequestError
	if errors.As(err, &invalid) {
		rt.writeError(w, http.StatusBadRequest, "invalid_request_error", invalid.Error())
		return
	}
	var upstreamErr *upstreamAPIError
	if errors.As(err, &upstreamErr) {
		if !isUpgradeRequiredError(upstreamErr) {
			rt.logf("[CmdCode] Upstream request failed: %s", formatUpstreamErrorForLog(upstreamErr))
		}
		if upstreamErr.RetryAfter != "" {
			w.Header().Set("Retry-After", upstreamErr.RetryAfter)
		}
		if upstreamErr.RequestID != "" {
			w.Header().Set("x-request-id", upstreamErr.RequestID)
		}
		rt.writeErrorWithCode(w, upstreamErr.Status, upstreamErr.Type, upstreamErr.Code, upstreamErr.Message)
		return
	}
	rt.logf("[CmdCode] Upstream request failed: %s", sanitizeLogField(err.Error()))
	rt.writeError(w, http.StatusBadGateway, "server_error", "upstream error: "+err.Error())
}

func (rt *Runtime) handleStreamWithOptions(w http.ResponseWriter, resp *http.Response, model string, usage usageRecorder, includeUsage bool) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		rt.writeError(w, http.StatusInternalServerError, "server_error", "streaming not supported")
		return
	}

	streamID, err := genStreamID()
	if err != nil {
		rt.logf("[CmdCode] Failed to generate stream ID: %v", err)
		rt.writeError(w, http.StatusInternalServerError, "server_error", "failed to generate stream id")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")

	created := time.Now().Unix()
	firstText := true
	var done bool
	var finishing bool
	debug := rt.cfg.DebugEnabled()

	normalizer := newCCEventNormalizer()
	// Record usage exactly once on exit (fixing upstream's duplicate usage.Record bug).
	defer func() {
		promptTokens, completionTokens, cacheRead, cacheWrite := normalizer.Usage()
		usage.Record(promptTokens, completionTokens, cacheRead, cacheWrite)
	}()
	var collectedToolCalls toolCallDeduper

	emitContent := func(content string, reasoning bool) {
		if content == "" || done {
			return
		}
		delta := StreamDelta{}
		if reasoning {
			delta.ReasoningContent = content
		} else {
			delta.Content = content
		}
		if firstText {
			delta.Role = "assistant"
			firstText = false
		}
		rt.writeSSE(w, flusher, ChatStreamChunk{
			ID:      streamID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   model,
			Choices: []StreamChoice{{
				Index: 0,
				Delta: delta,
			}},
		})
	}

	collectToolCall := func(tc ToolCall) error {
		if err := validateToolCall(tc); err != nil {
			return err
		}
		collectedToolCalls.Add(tc)
		return nil
	}

	emitCollectedToolCalls := func() {
		for index := range collectedToolCalls.kept {
			tc := &collectedToolCalls.kept[index]
			delta := StreamDelta{ToolCalls: []StreamToolCall{{
				Index:    index,
				ID:       tc.ID,
				Type:     tc.Type,
				Function: &tc.Function,
			}}}
			if firstText {
				delta.Role = "assistant"
				firstText = false
			}
			rt.writeSSE(w, flusher, ChatStreamChunk{
				ID:      streamID,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   model,
				Choices: []StreamChoice{{Index: 0, Delta: delta}},
			})
		}
	}

	finishStream := func(reason string, usageInfo Usage, truncated bool) error {
		if done || finishing {
			return nil
		}
		finishing = true

		hasToolCalls := len(collectedToolCalls.kept) > 0
		if reason == "tool_calls" && !hasToolCalls {
			return fmt.Errorf("finish reason tool_calls contained no valid tool calls")
		}
		emitCollectedToolCalls()
		finish := resolveFinishReason(reason, hasToolCalls, truncated)
		rt.writeSSE(w, flusher, ChatStreamChunk{
			ID:      streamID,
			Object:  "chat.completion.chunk",
			Created: created,
			Model:   model,
			Choices: []StreamChoice{{
				Index:        0,
				Delta:        StreamDelta{},
				FinishReason: &finish,
			}},
		})
		if includeUsage {
			rt.writeSSE(w, flusher, ChatStreamChunk{
				ID:      streamID,
				Object:  "chat.completion.chunk",
				Created: created,
				Model:   model,
				Choices: []StreamChoice{},
				Usage:   &usageInfo,
			})
		}
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		done = true
		if debug {
			rt.logf("[CmdCode] Debug SSE [DONE]")
		}
		flusher.Flush()
		return nil
	}

	failStream := func(code, message string) {
		if done {
			return
		}
		rt.writeSSEError(w, flusher, code, message)
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		done = true
		flusher.Flush()
	}

	endKind, err := parseStreamEvents(resp, func(ev CCStreamEvent) error {
		if debug {
			rt.logf("[CmdCode] Debug upstream event type=%s", sanitizeLogField(ev.Type))
		}
		events, err := normalizer.Consume(ev)
		if err != nil {
			return err
		}
		for _, event := range events {
			switch event.kind {
			case normalizedText:
				emitContent(event.text, false)
			case normalizedReasoning:
				emitContent(event.text, true)
			case normalizedToolCall:
				if event.toolCall != nil {
					if err := collectToolCall(*event.toolCall); err != nil {
						return err
					}
				}
			case normalizedReasoningEnd, normalizedTextEnd:
			case normalizedFinish:
				if err := finishStream(event.finishReason, event.usage, event.truncated); err != nil {
					return err
				}
			}
		}
		return nil
	})

	if err != nil {
		rt.logf("[CmdCode] Stream parse failed: %v", err)
		failStream("upstream_stream_error", "upstream stream error: "+err.Error())
	} else if !done {
		message := "upstream connection closed before a finish event"
		if endKind == streamEndDone {
			message = "upstream sent [DONE] before a finish event"
		}
		rt.logf("[CmdCode] %s", message)
		failStream("upstream_stream_incomplete", message)
	}
}

func (rt *Runtime) handleNonStream(w http.ResponseWriter, resp *http.Response, model string, usage usageRecorder) {
	msg := Message{Role: "assistant"}
	var toolCalls toolCallDeduper
	normalizer := newCCEventNormalizer()
	defer func() {
		promptTokens, completionTokens, cacheRead, cacheWrite := normalizer.Usage()
		usage.Record(promptTokens, completionTokens, cacheRead, cacheWrite)
	}()
	var textContent strings.Builder
	var reasoningContent strings.Builder
	var finishReason string
	var truncated bool
	debug := rt.cfg.DebugEnabled()

	addToolCall := func(call ToolCall) error {
		if err := validateToolCall(call); err != nil {
			return err
		}
		toolCalls.Add(call)
		return nil
	}

	endKind, err := parseStreamEvents(resp, func(ev CCStreamEvent) error {
		if debug {
			rt.logf("[CmdCode] Debug upstream event type=%s", sanitizeLogField(ev.Type))
		}
		events, err := normalizer.Consume(ev)
		if err != nil {
			return err
		}
		for _, event := range events {
			switch event.kind {
			case normalizedText:
				if textContent.Len()+reasoningContent.Len()+len(event.text) > maxBufferedResponseBytes {
					return fmt.Errorf("non-stream response exceeds %d bytes", maxBufferedResponseBytes)
				}
				textContent.WriteString(event.text)
			case normalizedReasoning:
				if textContent.Len()+reasoningContent.Len()+len(event.text) > maxBufferedResponseBytes {
					return fmt.Errorf("non-stream response exceeds %d bytes", maxBufferedResponseBytes)
				}
				reasoningContent.WriteString(event.text)
			case normalizedToolCall:
				if event.toolCall != nil {
					if err := addToolCall(*event.toolCall); err != nil {
						return err
					}
				}
			case normalizedFinish:
				finishReason = event.finishReason
				truncated = event.truncated
			}
		}
		return nil
	})

	if err != nil {
		rt.logf("[CmdCode] Non-stream parse failed: %v", err)
		rt.writeErrorWithCode(w, http.StatusBadGateway, "server_error", "upstream_stream_error", "upstream stream error: "+err.Error())
		return
	}
	if !normalizer.finished {
		message := "upstream connection closed before a finish event"
		if endKind == streamEndDone {
			message = "upstream sent [DONE] before a finish event"
		}
		rt.logf("[CmdCode] %s", message)
		rt.writeErrorWithCode(w, http.StatusBadGateway, "server_error", "upstream_stream_incomplete", message)
		return
	}

	visibleText := textContent.String()
	reasoningText := reasoningContent.String()

	msg.Content = TextContent(visibleText)
	msg.ToolCalls = toolCalls.kept
	if finishReason == "tool_calls" && len(msg.ToolCalls) == 0 {
		rt.writeErrorWithCode(w, http.StatusBadGateway, "server_error", "invalid_tool_call", "finish reason tool_calls contained no valid tool calls")
		return
	}
	finishReason = resolveFinishReason(finishReason, len(msg.ToolCalls) > 0, truncated)
	if reasoningText != "" {
		msg.ReasoningContent = reasoningText
	}

	streamID, err := genStreamID()
	if err != nil {
		rt.logf("[CmdCode] Failed to generate stream ID: %v", err)
		rt.writeError(w, http.StatusInternalServerError, "server_error", "failed to generate stream id")
		return
	}

	res := ChatResponse{
		ID:      streamID,
		Object:  "chat.completion",
		Created: time.Now().Unix(),
		Model:   model,
		Choices: []Choice{{
			Index:        0,
			Message:      msg,
			FinishReason: finishReason,
		}},
		Usage: normalizer.FinalUsageInfo(),
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

func (rt *Runtime) HandleModels(w http.ResponseWriter, _ *http.Request, scope AccountScope) {
	w.Header().Set("Content-Type", "application/json")
	models := rt.Models(scope)
	if models == nil {
		models = []ModelInfo{}
	}
	_ = json.NewEncoder(w).Encode(ModelList{Object: "list", Data: models})
}

func (rt *Runtime) writeError(w http.ResponseWriter, status int, typ, msg string) {
	rt.writeErrorWithCode(w, status, typ, "", msg)
}

func (rt *Runtime) writeErrorWithCode(w http.ResponseWriter, status int, typ, code, msg string) {
	if rt != nil && rt.cfg != nil && rt.cfg.DebugEnabled() {
		rt.logf("[CmdCode] Debug error status=%d type=%s code=%s message=%s", status, typ, code, msg)
	}
	errorBody := map[string]any{
		"message": msg,
		"type":    typ,
		"param":   nil,
	}
	if code != "" {
		errorBody["code"] = code
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": errorBody})
}

func (rt *Runtime) writeSSE(w http.ResponseWriter, flusher http.Flusher, chunk ChatStreamChunk) {
	data, _ := json.Marshal(chunk)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}

func (rt *Runtime) writeSSEError(w http.ResponseWriter, flusher http.Flusher, code, message string) {
	payload := map[string]any{"error": map[string]any{
		"message": message,
		"type":    "server_error",
		"code":    code,
		"param":   nil,
	}}
	data, _ := json.Marshal(payload)
	_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}

func streamEventText(ev CCStreamEvent) string {
	if ev.Text != "" {
		return ev.Text
	}
	return ev.Delta
}

func resolveFinishReason(upstream string, hasToolCalls, truncated bool) string {
	if truncated {
		return "length"
	}
	if upstream == "content_filter" {
		return "content_filter"
	}
	if hasToolCalls {
		return "tool_calls"
	}
	return upstream
}

func normalizeFinishReason(reason string) (string, error) {
	switch strings.TrimSpace(reason) {
	case "stop", "end", "end_turn", "pause_turn":
		return "stop", nil
	case "tool-calls", "tool_calls", "tool_use", "function_call":
		return "tool_calls", nil
	case "max_tokens", "max_output_tokens", "length":
		return "length", nil
	case "content_filter", "content-filter", "refusal":
		return "content_filter", nil
	case "":
		return "", fmt.Errorf("finish event missing finish reason")
	default:
		return "", fmt.Errorf("unsupported finish reason %q", reason)
	}
}

var streamIDRandomHex = randomHex

func genStreamID() (string, error) {
	id, err := streamIDRandomHex(18)
	if err != nil {
		return "", fmt.Errorf("generate stream id: %w", err)
	}
	return "chatcmpl-" + id, nil
}
