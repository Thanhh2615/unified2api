package hub

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sort"
	"strconv"
	"strings"

	"unified2api/internal/search"
	"unified2api/internal/webtools"
)

const (
	maxPlaygroundToolRounds     = 2
	maxPlaygroundFetchTextBytes = 12 << 10
	maxPlaygroundSSEBlockBytes  = 4 << 20
)

var (
	errPlaygroundSSEBufferExceeded = errors.New("upstream SSE frame exceeded maximum buffer size")
	sseDoubleNewline               = []byte("\n\n")
	sseEventPrefix                 = []byte("event:")
	sseDataPrefix                  = []byte("data:")
	sseDoneToken                   = []byte("[DONE]")
)

type PlaygroundToolTrace struct {
	ID        string `json:"id,omitempty"`
	Name      string `json:"name"`
	Arguments string `json:"arguments,omitempty"`
	Status    string `json:"status"`
	Summary   string `json:"summary,omitempty"`
}

type playgroundToolCall struct {
	ID        string
	Name      string
	Arguments string
}

type playgroundToolExecResult struct {
	Trace  PlaygroundToolTrace
	Output string
	IsErr  bool
}

func normalizePlaygroundEndpoint(endpoint string) string {
	ep := strings.TrimSpace(endpoint)
	if ep == "" {
		return "chat"
	}
	return ep
}

func (p *PlaygroundHandler) executePlaygroundTool(ctx context.Context, call playgroundToolCall) playgroundToolExecResult {
	name := strings.TrimSpace(call.Name)
	norm := strings.ToLower(name)
	var args map[string]any
	if strings.TrimSpace(call.Arguments) != "" {
		_ = json.Unmarshal([]byte(call.Arguments), &args)
	}

	switch norm {
	case "websearch", "web_search":
		return p.runPlaygroundSearch(ctx, call, args)
	case "webfetch", "web_fetch":
		return p.runPlaygroundFetch(ctx, call, args)
	default:
		out := marshalToolMessage(map[string]any{
			"error":   "tool_unavailable",
			"tool":    name,
			"message": fmt.Sprintf("Tool %q is a local IDE tool and cannot run in Web Playground. Do not call tools; answer the user directly in plain text.", name),
		})
		return playgroundToolExecResult{
			Trace: PlaygroundToolTrace{
				ID:        call.ID,
				Name:      name,
				Arguments: call.Arguments,
				Status:    "error",
				Summary:   "Unavailable in Playground",
			},
			Output: out,
			IsErr:  true,
		}
	}
}

func (p *PlaygroundHandler) runPlaygroundSearch(ctx context.Context, call playgroundToolCall, args map[string]any) playgroundToolExecResult {
	query := firstStringArg(args, "query", "q")
	if query == "" {
		out := marshalToolMessage(map[string]any{
			"error":   "missing_query",
			"message": "Search query was empty. Do not call tools again; answer directly from your knowledge.",
		})
		return playgroundToolExecResult{
			Trace:  PlaygroundToolTrace{ID: call.ID, Name: call.Name, Arguments: call.Arguments, Status: "error", Summary: "Missing search query"},
			Output: out,
			IsErr:  true,
		}
	}

	if p.extras.Search == nil || !p.extras.Search.Enabled() {
		return searchUnavailableResult(call, query, "Live web search is unavailable because hosted search is disabled in Hub Settings.")
	}
	manager := p.extras.Search.Manager()
	if manager == nil {
		return searchUnavailableResult(call, query, "Live web search is unavailable because no active search backend is configured.")
	}

	results, err := manager.Search(ctx, search.Request{Query: query, MaxResults: 5})
	if err != nil {
		return searchUnavailableResult(call, query, "Live web search backend failed for this request.")
	}

	out := marshalToolMessage(map[string]any{
		"query":   query,
		"results": results,
	})
	return playgroundToolExecResult{
		Trace: PlaygroundToolTrace{
			ID:        call.ID,
			Name:      call.Name,
			Arguments: call.Arguments,
			Status:    "ok",
			Summary:   fmt.Sprintf("%d results", len(results)),
		},
		Output: out,
	}
}

func (p *PlaygroundHandler) runPlaygroundFetch(ctx context.Context, call playgroundToolCall, args map[string]any) playgroundToolExecResult {
	targetURL := firstStringArg(args, "url", "href")
	if p.extras.Fetch == nil || targetURL == "" {
		out := marshalToolMessage(map[string]any{
			"error":   "fetch_unavailable",
			"url":     targetURL,
			"message": "Web fetch is unavailable in Web Playground right now. Do not call tools; answer directly using your existing knowledge.",
		})
		return playgroundToolExecResult{
			Trace:  PlaygroundToolTrace{ID: call.ID, Name: call.Name, Arguments: call.Arguments, Status: "error", Summary: "Fetch unavailable"},
			Output: out,
			IsErr:  true,
		}
	}

	page, err := p.extras.Fetch.Fetch(ctx, targetURL)
	if err != nil {
		out := marshalToolMessage(map[string]any{
			"error":   "fetch_failed",
			"url":     targetURL,
			"message": "Fetching that URL failed. Do not retry tool calls; answer the user directly from existing knowledge.",
		})
		return playgroundToolExecResult{
			Trace:  PlaygroundToolTrace{ID: call.ID, Name: call.Name, Arguments: call.Arguments, Status: "error", Summary: "Fetch failed"},
			Output: out,
			IsErr:  true,
		}
	}

	text := page.Text
	if len(text) > maxPlaygroundFetchTextBytes {
		text = text[:maxPlaygroundFetchTextBytes] + "\n[truncated]"
	}
	out := marshalToolMessage(webtools.FetchedPage{
		URL:   page.URL,
		Title: page.Title,
		Text:  text,
		Bytes: len(text),
	})
	return playgroundToolExecResult{
		Trace:  PlaygroundToolTrace{ID: call.ID, Name: call.Name, Arguments: call.Arguments, Status: "ok", Summary: page.URL},
		Output: out,
	}
}

func searchUnavailableResult(call playgroundToolCall, query, reason string) playgroundToolExecResult {
	out := marshalToolMessage(map[string]any{
		"error":   "search_unavailable",
		"query":   query,
		"message": reason + " Do not call any more tools; answer the user directly using your existing knowledge and mention if real-time verification could not be checked.",
	})
	return playgroundToolExecResult{
		Trace: PlaygroundToolTrace{
			ID:        call.ID,
			Name:      call.Name,
			Arguments: call.Arguments,
			Status:    "error",
			Summary:   "Search unavailable",
		},
		Output: out,
		IsErr:  true,
	}
}

func firstStringArg(args map[string]any, keys ...string) string {
	for _, k := range keys {
		if raw, ok := args[k]; ok {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

func marshalToolMessage(v any) string {
	b, err := json.Marshal(v)
	if err != nil {
		return `{"error":"encode_failed"}`
	}
	return string(b)
}

func extractNonStreamToolCalls(endpoint string, raw []byte) (string, []playgroundToolCall) {
	if len(bytes.TrimSpace(raw)) == 0 {
		return "", nil
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", nil
	}
	switch normalizePlaygroundEndpoint(endpoint) {
	case "messages":
		blocks, _ := payload["content"].([]any)
		var textParts []string
		var calls []playgroundToolCall
		for idx, item := range blocks {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch stringField(m, "type") {
			case "text":
				if txt := stringField(m, "text"); txt != "" {
					textParts = append(textParts, txt)
				}
			case "tool_use":
				name := strings.TrimSpace(stringField(m, "name"))
				if name == "" {
					continue
				}
				id := strings.TrimSpace(stringField(m, "id"))
				if id == "" {
					id = fmt.Sprintf("toolu_%d", idx+1)
				}
				argsJSON := "{}"
				if inp, ok := m["input"]; ok {
					if b, err := json.Marshal(inp); err == nil {
						argsJSON = string(b)
					}
				}
				calls = append(calls, playgroundToolCall{ID: id, Name: name, Arguments: argsJSON})
			}
		}
		return strings.Join(textParts, "\n"), calls

	case "responses":
		items, _ := payload["output"].([]any)
		var textParts []string
		var calls []playgroundToolCall
		for idx, item := range items {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			switch stringField(m, "type") {
			case "message":
				if content, ok := m["content"].([]any); ok {
					for _, part := range content {
						pm, ok := part.(map[string]any)
						if ok {
							if txt := stringField(pm, "text"); txt != "" {
								textParts = append(textParts, txt)
							}
						}
					}
				}
			case "function_call":
				name := strings.TrimSpace(stringField(m, "name"))
				if name == "" {
					continue
				}
				callID := strings.TrimSpace(stringField(m, "call_id"))
				if callID == "" {
					callID = fmt.Sprintf("fc_%d", idx+1)
				}
				calls = append(calls, playgroundToolCall{
					ID:        callID,
					Name:      name,
					Arguments: stringField(m, "arguments"),
				})
			}
		}
		return strings.Join(textParts, "\n"), calls

	default:
		choices, _ := payload["choices"].([]any)
		if len(choices) == 0 {
			return "", nil
		}
		first, ok := choices[0].(map[string]any)
		if !ok {
			return "", nil
		}
		msg, ok := first["message"].(map[string]any)
		if !ok {
			return "", nil
		}
		text := extractMessageText(msg["content"])
		rawCalls, _ := msg["tool_calls"].([]any)
		var calls []playgroundToolCall
		for idx, rc := range rawCalls {
			cm, ok := rc.(map[string]any)
			if !ok {
				continue
			}
			fn, _ := cm["function"].(map[string]any)
			name := strings.TrimSpace(stringField(fn, "name"))
			if name == "" {
				continue
			}
			id := strings.TrimSpace(stringField(cm, "id"))
			if id == "" {
				id = fmt.Sprintf("call_%d", idx+1)
			}
			calls = append(calls, playgroundToolCall{
				ID:        id,
				Name:      name,
				Arguments: stringField(fn, "arguments"),
			})
		}
		return text, calls
	}
}

func extractAnySlice(raw any) []any {
	switch existing := raw.(type) {
	case []any:
		return slices.Clone(existing)
	case []map[string]any:
		out := make([]any, len(existing))
		for i, item := range existing {
			out[i] = item
		}
		return out
	case []string:
		out := make([]any, len(existing))
		for i, item := range existing {
			out[i] = item
		}
		return out
	default:
		return nil
	}
}

func appendToolTurn(endpoint string, payload map[string]any, assistantText string, calls []playgroundToolCall, results []playgroundToolExecResult) {
	switch normalizePlaygroundEndpoint(endpoint) {
	case "messages":
		msgs := extractAnySlice(payload["messages"])
		assistantBlocks := make([]any, 0, len(calls)+1)
		if strings.TrimSpace(assistantText) != "" {
			assistantBlocks = append(assistantBlocks, map[string]any{
				"type": "text",
				"text": assistantText,
			})
		}
		userBlocks := make([]any, 0, len(calls))
		for idx, tc := range calls {
			id := tc.ID
			if id == "" {
				id = fmt.Sprintf("toolu_%d", idx+1)
			}
			var inputObj any = map[string]any{}
			if strings.TrimSpace(tc.Arguments) != "" {
				_ = json.Unmarshal([]byte(tc.Arguments), &inputObj)
			}
			assistantBlocks = append(assistantBlocks, map[string]any{
				"type":  "tool_use",
				"id":    id,
				"name":  tc.Name,
				"input": inputObj,
			})
			res := results[idx]
			userBlocks = append(userBlocks, map[string]any{
				"type":        "tool_result",
				"tool_use_id": id,
				"content":     res.Output,
				"is_error":    res.IsErr,
			})
		}
		msgs = append(msgs,
			map[string]any{"role": "assistant", "content": assistantBlocks},
			map[string]any{"role": "user", "content": userBlocks},
		)
		payload["messages"] = msgs

	case "responses":
		var items []any
		switch existing := payload["input"].(type) {
		case []any, []map[string]any, []string:
			items = extractAnySlice(existing)
		case string:
			if strings.TrimSpace(existing) != "" {
				items = append(items, map[string]any{"role": "user", "content": existing})
			}
		}
		if strings.TrimSpace(assistantText) != "" {
			items = append(items, map[string]any{
				"role":    "assistant",
				"content": []any{map[string]any{"type": "output_text", "text": assistantText}},
			})
		}
		for idx, tc := range calls {
			id := tc.ID
			if id == "" {
				id = fmt.Sprintf("fc_%d", idx+1)
			}
			items = append(items,
				map[string]any{
					"type":      "function_call",
					"call_id":   id,
					"name":      tc.Name,
					"arguments": tc.Arguments,
				},
				map[string]any{
					"type":    "function_call_output",
					"call_id": id,
					"output":  results[idx].Output,
				},
			)
		}
		payload["input"] = items

	default:
		msgs := extractAnySlice(payload["messages"])
		assistantToolCalls := make([]any, 0, len(calls))
		toolMsgs := make([]any, 0, len(calls))
		for idx, tc := range calls {
			id := tc.ID
			if id == "" {
				id = fmt.Sprintf("call_%d", idx+1)
			}
			assistantToolCalls = append(assistantToolCalls, map[string]any{
				"id":   id,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": tc.Arguments,
				},
			})
			toolMsgs = append(toolMsgs, map[string]any{
				"role":         "tool",
				"tool_call_id": id,
				"name":         tc.Name,
				"content":      results[idx].Output,
			})
		}
		assistantMsg := map[string]any{
			"role":       "assistant",
			"content":    assistantText,
			"tool_calls": assistantToolCalls,
		}
		msgs = append(msgs, assistantMsg)
		msgs = append(msgs, toolMsgs...)
		payload["messages"] = msgs
	}
}

type playgroundSSERelay struct {
	target         http.ResponseWriter
	endpoint       string
	fallbackPrv    string
	continuing     bool
	header         http.Header
	status         int
	wroteHeader    bool
	streaming      bool
	errBuf         bytes.Buffer
	sseBuf         []byte
	sseScanPos     int
	pendingCR      bool
	maxSSEBufBytes int
	bufferOverflow bool
	outBuf         []byte
	assistantText  strings.Builder
	finishReason   string
	toolCalls      map[string]*streamToolAccum
	toolOrder      []string
	heldFinishRaw  string
	terminalRaw    string
	committedError bool
}

type streamToolAccum struct {
	id   string
	name string
	args strings.Builder
}

func newPlaygroundSSERelay(w http.ResponseWriter, endpoint, fallbackProvider string, continuing bool) *playgroundSSERelay {
	return &playgroundSSERelay{
		target:         w,
		endpoint:       normalizePlaygroundEndpoint(endpoint),
		fallbackPrv:    fallbackProvider,
		continuing:     continuing,
		header:         make(http.Header),
		status:         http.StatusOK,
		streaming:      continuing,
		maxSSEBufBytes: maxPlaygroundSSEBlockBytes,
		toolCalls:      make(map[string]*streamToolAccum),
	}
}

func (s *playgroundSSERelay) Header() http.Header {
	if s.streaming && !s.continuing {
		return s.target.Header()
	}
	return s.header
}

func (s *playgroundSSERelay) WriteHeader(code int) {
	if s.wroteHeader {
		return
	}
	s.wroteHeader = true
	s.status = code
	if code < 200 || code >= 300 {
		if s.continuing {
			s.committedError = true
		}
		return
	}
	s.streaming = true
	if s.continuing {
		return
	}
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

func (s *playgroundSSERelay) Write(p []byte) (int, error) {
	if !s.wroteHeader {
		s.WriteHeader(http.StatusOK)
	}
	if !s.streaming || s.committedError {
		if rem := maxStreamErrorBytes - s.errBuf.Len(); rem > 0 {
			if len(p) > rem {
				_, _ = s.errBuf.Write(p[:rem])
			} else {
				_, _ = s.errBuf.Write(p)
			}
		}
		return len(p), nil
	}
	if s.bufferOverflow {
		return 0, errPlaygroundSSEBufferExceeded
	}
	s.appendNormalizedSSEBytes(p)

	readPos := 0
	scanFrom := s.sseScanPos
	for {
		if scanFrom < readPos {
			scanFrom = readPos
		}
		rel := bytes.Index(s.sseBuf[scanFrom:], sseDoubleNewline)
		if rel < 0 {
			break
		}
		idx := scanFrom + rel
		block := s.sseBuf[readPos:idx]
		readPos = idx + len(sseDoubleNewline)
		scanFrom = readPos
		if err := s.processSSEBlock(block); err != nil {
			s.compactSSEBuf(readPos)
			return 0, err
		}
	}
	s.compactSSEBuf(readPos)
	if s.maxSSEBufBytes > 0 && len(s.sseBuf) > s.maxSSEBufBytes {
		s.sseBuf = s.sseBuf[:0]
		s.sseScanPos = 0
		s.bufferOverflow = true
		return 0, errPlaygroundSSEBufferExceeded
	}
	return len(p), nil
}

func (s *playgroundSSERelay) appendNormalizedSSEBytes(p []byte) {
	if len(p) == 0 {
		return
	}
	if s.pendingCR {
		s.pendingCR = false
		if p[0] == '\n' {
			p = p[1:]
			if len(p) == 0 {
				return
			}
		}
	}
	if bytes.IndexByte(p, '\r') < 0 {
		s.sseBuf = append(s.sseBuf, p...)
		return
	}
	for len(p) > 0 {
		cr := bytes.IndexByte(p, '\r')
		if cr < 0 {
			s.sseBuf = append(s.sseBuf, p...)
			return
		}
		s.sseBuf = append(s.sseBuf, p[:cr]...)
		s.sseBuf = append(s.sseBuf, '\n')
		p = p[cr+1:]
		if len(p) == 0 {
			s.pendingCR = true
			return
		}
		if p[0] == '\n' {
			p = p[1:]
		}
	}
}

func (s *playgroundSSERelay) compactSSEBuf(readPos int) {
	if readPos > 0 {
		rem := len(s.sseBuf) - readPos
		if rem > 0 {
			copy(s.sseBuf[:rem], s.sseBuf[readPos:])
		}
		s.sseBuf = s.sseBuf[:rem]
	}
	if len(s.sseBuf) > 1 {
		s.sseScanPos = len(s.sseBuf) - 1
	} else {
		s.sseScanPos = 0
	}
}

func (s *playgroundSSERelay) Flush() {
	if !s.wroteHeader {
		s.WriteHeader(http.StatusOK)
	}
	if s.streaming && !s.committedError {
		if flusher, ok := s.target.(http.Flusher); ok {
			flusher.Flush()
		}
	}
}

func (s *playgroundSSERelay) FinalizeInput() error {
	if s.bufferOverflow {
		return errPlaygroundSSEBufferExceeded
	}
	trimmed := bytes.TrimSpace(s.sseBuf)
	s.sseBuf = s.sseBuf[:0]
	s.sseScanPos = 0
	s.pendingCR = false
	if len(trimmed) > 0 {
		return s.processSSEBlock(trimmed)
	}
	return nil
}

func (s *playgroundSSERelay) ensureTool(key string) *streamToolAccum {
	if tc, ok := s.toolCalls[key]; ok {
		return tc
	}
	tc := &streamToolAccum{}
	s.toolCalls[key] = tc
	s.toolOrder = append(s.toolOrder, key)
	return tc
}

func (s *playgroundSSERelay) writeSSEFrame(trimmed []byte) error {
	s.outBuf = append(s.outBuf[:0], trimmed...)
	s.outBuf = append(s.outBuf, '\n', '\n')
	_, err := s.target.Write(s.outBuf)
	s.Flush()
	return err
}

func (s *playgroundSSERelay) processSSEBlock(block []byte) error {
	trimmed := bytes.TrimSpace(block)
	if len(trimmed) == 0 {
		return nil
	}
	eventName := "message"
	var firstData []byte
	var extraData [][]byte
	rest := trimmed
	for len(rest) > 0 {
		var line []byte
		if nl := bytes.IndexByte(rest, '\n'); nl >= 0 {
			line = rest[:nl]
			rest = rest[nl+1:]
		} else {
			line = rest
			rest = nil
		}
		if bytes.HasPrefix(line, sseEventPrefix) {
			eventName = string(bytes.TrimSpace(line[len(sseEventPrefix):]))
		} else if bytes.HasPrefix(line, sseDataPrefix) {
			val := bytes.TrimSpace(line[len(sseDataPrefix):])
			if firstData == nil && len(extraData) == 0 {
				firstData = val
			} else {
				if extraData == nil {
					extraData = [][]byte{firstData}
				}
				extraData = append(extraData, val)
			}
		}
	}
	if firstData == nil && len(extraData) == 0 {
		return s.writeSSEFrame(trimmed)
	}
	var rawData []byte
	if len(extraData) == 0 {
		rawData = firstData
	} else {
		rawData = bytes.Join(extraData, []byte{'\n'})
	}
	if bytes.Equal(rawData, sseDoneToken) {
		s.terminalRaw = string(trimmed) + "\n\n"
		return nil
	}
	var payload map[string]any
	if err := json.Unmarshal(rawData, &payload); err == nil {
		s.inspectPayload(eventName, payload)
		if eventName == "message_stop" || payload["type"] == "message_stop" || eventName == "response.completed" || payload["type"] == "response.completed" {
			s.terminalRaw = string(trimmed) + "\n\n"
			return nil
		}
		if s.shouldHoldFinishBlock(payload) {
			s.heldFinishRaw = string(trimmed) + "\n\n"
			return nil
		}
	}
	return s.writeSSEFrame(trimmed)
}

func (s *playgroundSSERelay) shouldHoldFinishBlock(payload map[string]any) bool {
	choices, _ := payload["choices"].([]any)
	if len(choices) > 0 {
		if ch, ok := choices[0].(map[string]any); ok {
			reason := stringField(ch, "finish_reason")
			if reason == "tool_calls" || reason == "function_call" {
				delta, _ := ch["delta"].(map[string]any)
				if stringField(delta, "content") == "" && stringField(delta, "reasoning_content") == "" && stringField(delta, "reasoning") == "" {
					return true
				}
			}
		}
	}
	if stringField(payload, "type") == "message_delta" {
		if d, ok := payload["delta"].(map[string]any); ok && stringField(d, "stop_reason") == "tool_use" {
			return true
		}
	}
	return false
}

func (s *playgroundSSERelay) inspectPayload(eventName string, payload map[string]any) {
	evType := stringField(payload, "type")
	if evType == "" {
		evType = eventName
	}

	if choices, ok := payload["choices"].([]any); ok && len(choices) > 0 {
		if ch, ok := choices[0].(map[string]any); ok {
			if fr := stringField(ch, "finish_reason"); fr != "" {
				s.finishReason = fr
			}
			if delta, ok := ch["delta"].(map[string]any); ok {
				if txt := stringField(delta, "content"); txt != "" {
					s.assistantText.WriteString(txt)
				}
				if rawTools, ok := delta["tool_calls"].([]any); ok {
					for pos, rt := range rawTools {
						tm, ok := rt.(map[string]any)
						if !ok {
							continue
						}
						idx := pos
						if f, ok := tm["index"].(float64); ok {
							idx = int(f)
						}
						acc := s.ensureTool("chat:" + strconv.Itoa(idx))
						if id := strings.TrimSpace(stringField(tm, "id")); id != "" {
							acc.id = id
						}
						if fn, ok := tm["function"].(map[string]any); ok {
							if name := strings.TrimSpace(stringField(fn, "name")); name != "" {
								acc.name = name
							}
							if arg := stringField(fn, "arguments"); arg != "" {
								acc.args.WriteString(arg)
							}
						}
					}
				}
			}
		}
	}

	switch evType {
	case "content_block_start":
		idx := 0
		if f, ok := payload["index"].(float64); ok {
			idx = int(f)
		}
		if cb, ok := payload["content_block"].(map[string]any); ok && stringField(cb, "type") == "tool_use" {
			acc := s.ensureTool("anth:" + strconv.Itoa(idx))
			acc.id = strings.TrimSpace(stringField(cb, "id"))
			acc.name = strings.TrimSpace(stringField(cb, "name"))
		}
	case "content_block_delta":
		idx := 0
		if f, ok := payload["index"].(float64); ok {
			idx = int(f)
		}
		if d, ok := payload["delta"].(map[string]any); ok {
			switch stringField(d, "type") {
			case "text_delta":
				s.assistantText.WriteString(stringField(d, "text"))
			case "input_json_delta":
				if pj := stringField(d, "partial_json"); pj != "" {
					s.ensureTool("anth:" + strconv.Itoa(idx)).args.WriteString(pj)
				}
			}
		}
	case "message_delta":
		if d, ok := payload["delta"].(map[string]any); ok {
			if sr := stringField(d, "stop_reason"); sr != "" {
				s.finishReason = sr
			}
		}
	case "response.output_text.delta":
		s.assistantText.WriteString(stringField(payload, "delta"))
	case "response.output_item.added":
		if item, ok := payload["item"].(map[string]any); ok && stringField(item, "type") == "function_call" {
			key := firstStringArg(item, "id", "call_id")
			if key == "" {
				key = "resp:" + strconv.Itoa(len(s.toolOrder))
			}
			acc := s.ensureTool(key)
			acc.id = firstStringArg(item, "call_id", "id")
			acc.name = strings.TrimSpace(stringField(item, "name"))
			if arg := stringField(item, "arguments"); arg != "" {
				acc.args.WriteString(arg)
			}
			s.finishReason = "function_call"
		}
	case "response.function_call_arguments.delta":
		key := stringField(payload, "item_id")
		if key == "" && len(s.toolOrder) > 0 {
			key = s.toolOrder[len(s.toolOrder)-1]
		}
		if key != "" {
			s.ensureTool(key).args.WriteString(stringField(payload, "delta"))
		}
	case "response.completed":
		if respObj, ok := payload["response"].(map[string]any); ok {
			if raw, err := json.Marshal(respObj); err == nil {
				_, parsedCalls := extractNonStreamToolCalls("responses", raw)
				if len(parsedCalls) > 0 && len(s.toolOrder) == 0 {
					for i, pc := range parsedCalls {
						acc := s.ensureTool("resp:" + strconv.Itoa(i))
						acc.id = pc.ID
						acc.name = pc.Name
						acc.args.WriteString(pc.Arguments)
					}
					s.finishReason = "function_call"
				}
			}
		}
	}
}

func (s *playgroundSSERelay) PendingToolCalls() []playgroundToolCall {
	if len(s.toolOrder) == 0 {
		return nil
	}
	if s.finishReason != "" && s.finishReason != "tool_calls" && s.finishReason != "tool_use" && s.finishReason != "function_call" {
		return nil
	}
	out := make([]playgroundToolCall, 0, len(s.toolOrder))
	keys := slices.Clone(s.toolOrder)
	// Preserve stable chat index numeric ordering if indexes arrived out of sequence.
	if strings.HasPrefix(keys[0], "chat:") {
		sort.SliceStable(keys, func(i, j int) bool {
			ai, aErr := parseChatToolKeyIndex(keys[i])
			bi, bErr := parseChatToolKeyIndex(keys[j])
			if aErr == nil && bErr == nil {
				return ai < bi
			}
			return keys[i] < keys[j]
		})
	}
	for i, k := range keys {
		acc := s.toolCalls[k]
		if acc == nil || strings.TrimSpace(acc.name) == "" {
			continue
		}
		id := acc.id
		if id == "" {
			id = fmt.Sprintf("call_%d", i+1)
		}
		out = append(out, playgroundToolCall{
			ID:        id,
			Name:      acc.name,
			Arguments: acc.args.String(),
		})
	}
	return out
}

func parseChatToolKeyIndex(key string) (int, error) {
	raw, ok := strings.CutPrefix(key, "chat:")
	if !ok {
		return 0, errors.New("not a chat tool key")
	}
	return strconv.Atoi(raw)
}

func (s *playgroundSSERelay) FlushTerminal() error {
	if s.heldFinishRaw != "" {
		if _, err := s.target.Write([]byte(s.heldFinishRaw)); err != nil {
			return err
		}
		s.heldFinishRaw = ""
	}
	if s.terminalRaw != "" {
		if _, err := s.target.Write([]byte(s.terminalRaw)); err != nil {
			return err
		}
		s.terminalRaw = ""
	}
	s.Flush()
	return nil
}

func emitPlaygroundToolEvent(w http.ResponseWriter, trace PlaygroundToolTrace) {
	b, err := json.Marshal(trace)
	if err != nil {
		return
	}
	_, _ = w.Write([]byte("event: playground_tool\ndata: " + string(b) + "\n\n"))
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func emitPlaygroundSeparatorDelta(w http.ResponseWriter, endpoint string) {
	var chunk string
	switch normalizePlaygroundEndpoint(endpoint) {
	case "messages":
		chunk = "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"\\n\\n\"}}\n\n"
	case "responses":
		chunk = "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"\\n\\n\"}\n\n"
	default:
		chunk = "data: {\"choices\":[{\"index\":0,\"delta\":{\"content\":\"\\n\\n\"}}]}\n\n"
	}
	_, _ = w.Write([]byte(chunk))
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}

func emitPlaygroundStreamErrorEvent(w http.ResponseWriter, status int, rawErr []byte) {
	code, msg := extractPlaygroundStreamError(status, rawErr)
	b, err := json.Marshal(map[string]any{
		"type":  "error",
		"error": map[string]any{"code": code, "message": msg},
	})
	if err != nil {
		return
	}
	_, _ = w.Write([]byte("event: error\ndata: " + string(b) + "\n\n"))
	if flusher, ok := w.(http.Flusher); ok {
		flusher.Flush()
	}
}
