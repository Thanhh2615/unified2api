package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const chatCompletionsPath = "/v2/chat/completions"

// CollectedToolCall holds one accumulated function tool call from an SSE stream.
type CollectedToolCall struct {
	ID        string
	Name      string
	Arguments string
}

// CollectedCompletion holds one fully collected assistant completion from upstream SSE.
type CollectedCompletion struct {
	ID               string
	Model            string
	Created          int64
	Content          string
	Reasoning        string
	ToolCalls        []CollectedToolCall
	FinishReason     string
	PromptTokens     int64
	CompletionTokens int64
}

type upstreamAttempt struct {
	resp        *http.Response
	account     Account
	toolAliases map[string]string
	model       string
}

func writeGatewayError(w http.ResponseWriter, status int, errType, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]any{
			"type":    errType,
			"message": msg,
		},
	})
}

func writeAnthropicError(w http.ResponseWriter, status int, errType, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type": "error",
		"error": map[string]any{
			"type":    errType,
			"message": msg,
		},
	})
}

// HandleModels serves GET /v1/models scoped to the caller's API key.
func (rt *Runtime) HandleModels(w http.ResponseWriter, _ *http.Request, scope AccountScope) {
	models := rt.Models(scope)
	data := make([]map[string]any, 0, len(models))
	for _, m := range models {
		data = append(data, map[string]any{
			"id":       m.ID,
			"object":   "model",
			"created":  0,
			"owned_by": "codebuddy",
		})
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"data":   data,
	})
}

// executeUpstreamStream selects an eligible account, ensures fresh OAuth token,
// sanitizes the request, sends stream:true to CodeBuddy /v2/chat/completions,
// performs one-shot retry on sensitive-content/11133 rejections, and fails over
// across accounts on 401/429/5xx.
func (rt *Runtime) executeUpstreamStream(
	ctx context.Context,
	rawBody map[string]any,
	clientHeaders http.Header,
	scope AccountScope,
) (*upstreamAttempt, int, string) {
	cfg := rt.ConfigSnapshot()
	reqModel := strings.TrimSpace(stringVal(rawBody["model"]))
	modelInfo, suffixEffort := rt.catalog.Lookup(reqModel)
	preferredRegion := ""
	baseModel := reqModel
	if modelInfo != nil {
		baseModel = modelInfo.ID
		if modelInfo.Region == RegionIntl || modelInfo.Region == RegionCN {
			preferredRegion = modelInfo.Region
		}
	} else {
		preferredRegion = cfg.DefaultRegion
	}

	if baseModel == "" {
		exposed := rt.Models(scope)
		if len(exposed) > 0 {
			baseModel = exposed[0].ID
			modelInfo, _ = rt.catalog.Lookup(baseModel)
		} else {
			baseModel = "claude-sonnet-4-6"
		}
	}

	candidates := rt.pool.PickCandidates(preferredRegion, scope)
	if len(candidates) == 0 {
		return nil, http.StatusServiceUnavailable, "no active CodeBuddy accounts available"
	}

	bodyForSanitize := deepCopyMap(rawBody)
	bodyForSanitize["model"] = baseModel

	sanitized := SanitizeChatBody(bodyForSanitize, SanitizeOptions{
		ModelInfo:      modelInfo,
		SuffixEffort:   suffixEffort,
		SanitizeAgent:  cfg.SanitizeAgentPromptActive(),
		ThinkingLadder: cfg.ThinkingLadderActive(),
		PromptCache:    cfg.PromptCacheActive(),
	})

	var lastStatus = http.StatusBadGateway
	var lastMsg = "upstream request failed"

	for _, acct := range candidates {
		// Refresh OAuth token proactively if expiring soon.
		if NeedsRefresh(acct, time.Now().UTC()) {
			if refreshed, err := rt.oauth.RefreshAccount(ctx, acct); err == nil {
				applied, ok := rt.pool.ApplyRefreshedAccount(acct, refreshed)
				if !ok {
					lastStatus = http.StatusConflict
					lastMsg = "account credentials changed during refresh"
					continue
				}
				acct = applied
				_ = rt.PersistConfig()
				rt.notifySecretsChanged()
			}
		}

		resp, status, errBody, retryAfter, err := rt.sendChatRequest(ctx, acct, sanitized.Body, clientHeaders)
		if err != nil {
			rt.pool.RecordFailure(acct.ID, http.StatusBadGateway, err.Error(), 0)
			lastStatus = http.StatusBadGateway
			lastMsg = err.Error()
			continue
		}

		// Reactive OAuth refresh once on 401.
		if status == http.StatusUnauthorized && acct.AuthKind == AuthKindOAuth && acct.RefreshToken != "" {
			if refreshed, rerr := rt.oauth.RefreshAccount(ctx, acct); rerr == nil {
				applied, ok := rt.pool.ApplyRefreshedAccount(acct, refreshed)
				if !ok {
					lastStatus = http.StatusConflict
					lastMsg = "account credentials changed during refresh"
					continue
				}
				acct = applied
				_ = rt.PersistConfig()
				rt.notifySecretsChanged()
				resp, status, errBody, retryAfter, err = rt.sendChatRequest(ctx, acct, sanitized.Body, clientHeaders)
				if err != nil {
					rt.pool.RecordFailure(acct.ID, http.StatusBadGateway, err.Error(), 0)
					lastStatus = http.StatusBadGateway
					lastMsg = err.Error()
					continue
				}
			}
		}

		// One-shot retry on sensitive-content or 11133 schema rejection with neutral system prompt + compacted tools.
		if resp == nil && IsSensitiveOrSchemaRejection(status, errBody) {
			rt.logf("[CodeBuddy] Upstream 400 sensitive/schema rejection for %s; retrying once with neutral prompt and compacted tools", acct.Name)
			retrySanitized := SanitizeChatBody(bodyForSanitize, SanitizeOptions{
				ModelInfo:          modelInfo,
				SuffixEffort:       suffixEffort,
				SanitizeAgent:      true,
				ThinkingLadder:     cfg.ThinkingLadderActive(),
				PromptCache:        cfg.PromptCacheActive(),
				ForceNeutralSystem: true,
				CompactTools:       true,
			})
			resp, status, errBody, retryAfter, err = rt.sendChatRequest(ctx, acct, retrySanitized.Body, clientHeaders)
			if err == nil && resp != nil {
				sanitized = retrySanitized
			}
		}

		if resp != nil {
			return &upstreamAttempt{
				resp:        resp,
				account:     acct,
				toolAliases: sanitized.ToolAliases,
				model:       firstNonEmpty(reqModel, baseModel),
			}, http.StatusOK, ""
		}

		lastStatus = status
		lastMsg = errBody
		if status == http.StatusUnauthorized || status == http.StatusTooManyRequests || status >= 500 || retryAfter > 0 {
			rt.pool.RecordFailure(acct.ID, status, errBody, retryAfter)
			if status == http.StatusUnauthorized || status == http.StatusTooManyRequests || status >= 500 {
				continue
			}
		}
		// Non-retryable 4xx (e.g. invalid request payload): return directly.
		return nil, status, errBody
	}

	return nil, lastStatus, lastMsg
}

func (rt *Runtime) sendChatRequest(
	ctx context.Context,
	acct Account,
	payload map[string]any,
	clientHeaders http.Header,
) (*http.Response, int, string, time.Duration, error) {
	rawBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, http.StatusBadRequest, err.Error(), 0, err
	}
	endpoint := ChatBaseURL(acct) + chatCompletionsPath
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(rawBytes))
	if err != nil {
		return nil, http.StatusInternalServerError, err.Error(), 0, err
	}
	req.Header = BuildUpstreamHeaders(acct, clientHeaders, payload)

	resp, err := rt.httpClientForAccount(acct, 10*time.Minute).Do(req)
	if err != nil {
		return nil, http.StatusBadGateway, err.Error(), 0, err
	}
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return resp, resp.StatusCode, "", 0, nil
	}
	defer resp.Body.Close()
	errBytes, _ := io.ReadAll(io.LimitReader(resp.Body, 16*1024))
	retryAfter := ParseRetryAfter(resp.Header)
	errText := strings.TrimSpace(string(errBytes))
	if errText == "" {
		errText = fmt.Sprintf("upstream returned HTTP %d", resp.StatusCode)
	}
	return nil, resp.StatusCode, errText, retryAfter, nil
}

// collectSSEResponse reads an upstream OpenAI SSE stream into a single CollectedCompletion.
func collectSSEResponse(body io.Reader, fallbackModel string, toolAliases map[string]string) (*CollectedCompletion, error) {
	res := &CollectedCompletion{
		ID:      "chatcmpl-" + randomHex(12),
		Model:   fallbackModel,
		Created: time.Now().UTC().Unix(),
	}
	var contentBuf strings.Builder
	var reasoningBuf strings.Builder
	toolByIdx := map[int]*CollectedToolCall{}
	var toolOrder []int

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" || data == "[DONE]" {
			continue
		}
		var chunk map[string]any
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if id := stringVal(chunk["id"]); id != "" {
			res.ID = id
		}
		if m := stringVal(chunk["model"]); m != "" && fallbackModel == "" {
			res.Model = m
		}
		if c, ok := floatVal(chunk["created"]); ok && c > 0 {
			res.Created = int64(c)
		}
		if usage, ok := chunk["usage"].(map[string]any); ok {
			if pt, ok := floatVal(usage["prompt_tokens"]); ok {
				res.PromptTokens = int64(pt)
			}
			if ct, ok := floatVal(usage["completion_tokens"]); ok {
				res.CompletionTokens = int64(ct)
			}
		}
		choices, _ := chunk["choices"].([]any)
		if len(choices) == 0 {
			continue
		}
		choice, _ := choices[0].(map[string]any)
		if choice == nil {
			continue
		}
		if fr := strings.TrimSpace(stringVal(choice["finish_reason"])); fr != "" {
			res.FinishReason = fr
		}
		delta, _ := choice["delta"].(map[string]any)
		if delta == nil {
			// Handle non-streaming fallback JSON body cleanly.
			if msg, ok := choice["message"].(map[string]any); ok {
				if c := stringVal(msg["content"]); c != "" {
					contentBuf.WriteString(c)
				}
				if r := firstNonEmpty(stringVal(msg["reasoning_content"]), stringVal(msg["reasoning"])); r != "" {
					reasoningBuf.WriteString(r)
				}
				if tcs, ok := msg["tool_calls"].([]any); ok {
					for i, rawTC := range tcs {
						tcm, _ := rawTC.(map[string]any)
						fn, _ := tcm["function"].(map[string]any)
						name := restoreToolAlias(stringVal(fn["name"]), toolAliases)
						tc := &CollectedToolCall{
							ID:        firstNonEmpty(stringVal(tcm["id"]), fmt.Sprintf("call_%d", i+1)),
							Name:      name,
							Arguments: stringVal(fn["arguments"]),
						}
						toolByIdx[i] = tc
						toolOrder = append(toolOrder, i)
					}
				}
			}
			continue
		}
		if c := stringVal(delta["content"]); c != "" {
			contentBuf.WriteString(c)
		}
		if r := firstNonEmpty(stringVal(delta["reasoning_content"]), stringVal(delta["reasoning"])); r != "" {
			reasoningBuf.WriteString(r)
		}
		if tcs, ok := delta["tool_calls"].([]any); ok {
			for _, rawTC := range tcs {
				tcm, ok := rawTC.(map[string]any)
				if !ok {
					continue
				}
				idx := 0
				if iv, ok := intVal(tcm["index"]); ok && iv >= 0 {
					idx = iv
				}
				tc, exists := toolByIdx[idx]
				if !exists {
					tc = &CollectedToolCall{ID: fmt.Sprintf("call_%s", randomHex(6))}
					toolByIdx[idx] = tc
					toolOrder = append(toolOrder, idx)
				}
				if id := stringVal(tcm["id"]); id != "" {
					tc.ID = id
				}
				if fn, ok := tcm["function"].(map[string]any); ok {
					if name := stringVal(fn["name"]); name != "" {
						tc.Name = restoreToolAlias(name, toolAliases)
					}
					if args := stringVal(fn["arguments"]); args != "" {
						tc.Arguments += args
					}
				}
			}
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}

	res.Content = contentBuf.String()
	res.Reasoning = reasoningBuf.String()
	for _, idx := range toolOrder {
		tc := toolByIdx[idx]
		if tc.Name == "" && tc.Arguments == "" {
			continue
		}
		res.ToolCalls = append(res.ToolCalls, *tc)
	}
	if res.FinishReason == "" {
		if len(res.ToolCalls) > 0 {
			res.FinishReason = "tool_calls"
		} else {
			res.FinishReason = "stop"
		}
	}
	return res, nil
}

func restoreToolAlias(name string, aliases map[string]string) string {
	if len(aliases) == 0 {
		return name
	}
	if orig, ok := aliases[name]; ok {
		return orig
	}
	return name
}

func (rt *Runtime) collectUpstreamCompletion(
	ctx context.Context,
	body map[string]any,
	clientHeaders http.Header,
	scope AccountScope,
) (*CollectedCompletion, int, string) {
	attempt, status, errMsg := rt.executeUpstreamStream(ctx, body, clientHeaders, scope)
	if attempt == nil {
		return nil, status, errMsg
	}
	defer attempt.resp.Body.Close()
	collected, err := collectSSEResponse(attempt.resp.Body, attempt.model, attempt.toolAliases)
	if err != nil {
		rt.pool.RecordFailure(attempt.account.ID, http.StatusBadGateway, err.Error(), 0)
		return nil, http.StatusBadGateway, "upstream stream read failed: " + err.Error()
	}
	rt.pool.RecordSuccess(attempt.account.ID, collected.PromptTokens, collected.CompletionTokens)
	return collected, http.StatusOK, ""
}

// HandleChatCompletions serves POST /v1/chat/completions (streaming & non-streaming,
// including optional server-side web_search/web_fetch loop).
func (rt *Runtime) HandleChatCompletions(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, MaxChatRequestBytes)).Decode(&body); err != nil {
		writeGatewayError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON body: "+err.Error())
		return
	}
	wantStream, _ := body["stream"].(bool)
	cfg := rt.ConfigSnapshot()

	// Check for server-side web_search / web_fetch tool declarations.
	var activeSpec map[string]ServerToolConfig
	if cfg.ServerToolsActive() {
		rawTools, _ := body["tools"].([]any)
		plainTools, spec := SplitServerTools(rawTools, true)
		if opts, hasOpts := body["web_search_options"]; hasOpts && opts != nil {
			if _, exists := spec[InjectedSearchToolName]; !exists {
				spec[InjectedSearchToolName] = ParseWebSearchOptions(opts)
			}
			delete(body, "web_search_options")
		}
		if len(spec) > 0 {
			mergedTools, injected := MergeInjectedTools(plainTools, spec)
			body["tools"] = mergedTools
			activeSpec = injected
		}
	}

	// If server tools are active, run the multi-round tool loop.
	if len(activeSpec) > 0 {
		var lastStatus = http.StatusBadGateway
		var lastErr = ""
		cb := rt.WebTools()
		collected, _, err := RunServerToolLoop(r.Context(), body, activeSpec, cb, func(ctx context.Context, roundBody map[string]any) (*CollectedCompletion, error) {
			c, st, em := rt.collectUpstreamCompletion(ctx, roundBody, r.Header, scope)
			if c == nil {
				lastStatus = st
				lastErr = em
				return nil, errors.New(em)
			}
			return c, nil
		})
		if err != nil {
			writeGatewayError(w, lastStatus, "upstream_error", firstNonEmpty(lastErr, err.Error()))
			return
		}
		if wantStream {
			writeCollectedAsOpenAISSE(w, collected)
			return
		}
		writeCollectedAsOpenAIJSON(w, collected)
		return
	}

	// Standard direct path: non-streaming collects forced upstream SSE; streaming passes through normalized SSE.
	if !wantStream {
		collected, status, errMsg := rt.collectUpstreamCompletion(r.Context(), body, r.Header, scope)
		if collected == nil {
			writeGatewayError(w, status, "upstream_error", errMsg)
			return
		}
		writeCollectedAsOpenAIJSON(w, collected)
		return
	}

	attempt, status, errMsg := rt.executeUpstreamStream(r.Context(), body, r.Header, scope)
	if attempt == nil {
		writeGatewayError(w, status, "upstream_error", errMsg)
		return
	}
	defer attempt.resp.Body.Close()

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	var promptTok, compTok int64
	scanner := bufio.NewScanner(attempt.resp.Body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	sawDone := false
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
		if data == "[DONE]" {
			sawDone = true
			_, _ = io.WriteString(w, "data: [DONE]\n\n")
			if flusher != nil {
				flusher.Flush()
			}
			continue
		}
		var chunk map[string]any
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if usage, ok := chunk["usage"].(map[string]any); ok {
			if pt, ok := floatVal(usage["prompt_tokens"]); ok {
				promptTok = int64(pt)
			}
			if ct, ok := floatVal(usage["completion_tokens"]); ok {
				compTok = int64(ct)
			}
		}
		normalizeStreamChunk(chunk, attempt.model, attempt.toolAliases)
		outBytes, err := json.Marshal(chunk)
		if err != nil {
			continue
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", outBytes)
		if flusher != nil {
			flusher.Flush()
		}
	}
	if !sawDone {
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
		if flusher != nil {
			flusher.Flush()
		}
	}
	rt.pool.RecordSuccess(attempt.account.ID, promptTok, compTok)
}

func normalizeStreamChunk(chunk map[string]any, model string, toolAliases map[string]string) {
	if model != "" {
		chunk["model"] = model
	}
	choices, _ := chunk["choices"].([]any)
	for _, rawChoice := range choices {
		choice, ok := rawChoice.(map[string]any)
		if !ok {
			continue
		}
		if fr, ok := choice["finish_reason"].(string); ok && strings.TrimSpace(fr) == "" {
			choice["finish_reason"] = nil
		}
		delta, _ := choice["delta"].(map[string]any)
		if delta == nil {
			continue
		}
		if len(toolAliases) > 0 {
			if tcs, ok := delta["tool_calls"].([]any); ok {
				for _, rawTC := range tcs {
					if tcm, ok := rawTC.(map[string]any); ok {
						if fn, ok := tcm["function"].(map[string]any); ok {
							if name := stringVal(fn["name"]); name != "" {
								fn["name"] = restoreToolAlias(name, toolAliases)
							}
						}
					}
				}
			}
		}
	}
}

func writeCollectedAsOpenAIJSON(w http.ResponseWriter, c *CollectedCompletion) {
	msg := map[string]any{
		"role":    "assistant",
		"content": c.Content,
	}
	if c.Content == "" && len(c.ToolCalls) > 0 {
		msg["content"] = nil
	}
	if c.Reasoning != "" {
		msg["reasoning_content"] = c.Reasoning
	}
	if len(c.ToolCalls) > 0 {
		tcs := make([]map[string]any, 0, len(c.ToolCalls))
		for _, tc := range c.ToolCalls {
			tcs = append(tcs, map[string]any{
				"id":   tc.ID,
				"type": "function",
				"function": map[string]any{
					"name":      tc.Name,
					"arguments": tc.Arguments,
				},
			})
		}
		msg["tool_calls"] = tcs
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"id":      c.ID,
		"object":  "chat.completion",
		"created": c.Created,
		"model":   c.Model,
		"choices": []map[string]any{{
			"index":         0,
			"message":       msg,
			"finish_reason": c.FinishReason,
		}},
		"usage": map[string]any{
			"prompt_tokens":     c.PromptTokens,
			"completion_tokens": c.CompletionTokens,
			"total_tokens":      c.PromptTokens + c.CompletionTokens,
		},
	})
}

func writeCollectedAsOpenAISSE(w http.ResponseWriter, c *CollectedCompletion) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	emit := func(choice map[string]any, usage map[string]any) {
		payload := map[string]any{
			"id":      c.ID,
			"object":  "chat.completion.chunk",
			"created": c.Created,
			"model":   c.Model,
		}
		if choice != nil {
			payload["choices"] = []map[string]any{choice}
		} else {
			payload["choices"] = []any{}
		}
		if usage != nil {
			payload["usage"] = usage
		}
		b, _ := json.Marshal(payload)
		_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
		if flusher != nil {
			flusher.Flush()
		}
	}

	if c.Reasoning != "" {
		emit(map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "reasoning_content": c.Reasoning}}, nil)
	}
	if c.Content != "" {
		emit(map[string]any{"index": 0, "delta": map[string]any{"role": "assistant", "content": c.Content}}, nil)
	}
	for i, tc := range c.ToolCalls {
		emit(map[string]any{
			"index": 0,
			"delta": map[string]any{
				"tool_calls": []map[string]any{{
					"index": i,
					"id":    tc.ID,
					"type":  "function",
					"function": map[string]any{
						"name":      tc.Name,
						"arguments": tc.Arguments,
					},
				}},
			},
		}, nil)
	}
	emit(map[string]any{"index": 0, "delta": map[string]any{}, "finish_reason": c.FinishReason}, nil)
	emit(nil, map[string]any{
		"prompt_tokens":     c.PromptTokens,
		"completion_tokens": c.CompletionTokens,
		"total_tokens":      c.PromptTokens + c.CompletionTokens,
	})
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
}

// HandleResponses serves POST /v1/responses by translating OpenAI Responses API
// requests to/from CodeBuddy's Chat Completions backend.
func (rt *Runtime) HandleResponses(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, MaxChatRequestBytes)).Decode(&body); err != nil {
		writeGatewayError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON body: "+err.Error())
		return
	}
	wantStream, _ := body["stream"].(bool)
	chatBody, activeSpec := translateResponsesToChat(body, rt.ConfigSnapshot().ServerToolsActive())

	var collected *CollectedCompletion
	var records []ServerToolRecord
	if len(activeSpec) > 0 {
		var lastStatus = http.StatusBadGateway
		var lastErr = ""
		var err error
		collected, records, err = RunServerToolLoop(r.Context(), chatBody, activeSpec, rt.WebTools(), func(ctx context.Context, roundBody map[string]any) (*CollectedCompletion, error) {
			c, st, em := rt.collectUpstreamCompletion(ctx, roundBody, r.Header, scope)
			if c == nil {
				lastStatus = st
				lastErr = em
				return nil, errors.New(em)
			}
			return c, nil
		})
		if err != nil {
			writeGatewayError(w, lastStatus, "upstream_error", firstNonEmpty(lastErr, err.Error()))
			return
		}
	} else {
		var status int
		var errMsg string
		collected, status, errMsg = rt.collectUpstreamCompletion(r.Context(), chatBody, r.Header, scope)
		if collected == nil {
			writeGatewayError(w, status, "upstream_error", errMsg)
			return
		}
	}

	respObj := buildResponsesObject(collected, records)
	if !wantStream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(respObj)
		return
	}
	writeResponsesSSE(w, collected, respObj)
}

func translateResponsesToChat(body map[string]any, allowServerTools bool) (map[string]any, map[string]ServerToolConfig) {
	chat := map[string]any{
		"model":  stringVal(body["model"]),
		"stream": true,
	}
	var msgs []any
	if inst := strings.TrimSpace(stringVal(body["instructions"])); inst != "" {
		msgs = append(msgs, map[string]any{"role": "system", "content": inst})
	}
	switch inp := body["input"].(type) {
	case string:
		if strings.TrimSpace(inp) != "" {
			msgs = append(msgs, map[string]any{"role": "user", "content": inp})
		}
	case []any:
		for _, raw := range inp {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			switch stringVal(item["type"]) {
			case "function_call":
				msgs = append(msgs, map[string]any{
					"role":    "assistant",
					"content": nil,
					"tool_calls": []any{map[string]any{
						"id":   firstNonEmpty(stringVal(item["call_id"]), stringVal(item["id"]), "call_"+randomHex(4)),
						"type": "function",
						"function": map[string]any{
							"name":      stringVal(item["name"]),
							"arguments": stringVal(item["arguments"]),
						},
					}},
				})
			case "function_call_output":
				msgs = append(msgs, map[string]any{
					"role":         "tool",
					"tool_call_id": stringVal(item["call_id"]),
					"content":      stringifyAnyContent(item["output"]),
				})
			default:
				role := firstNonEmpty(stringVal(item["role"]), "user")
				msgs = append(msgs, map[string]any{
					"role":    role,
					"content": convertResponsesInputContent(item["content"]),
				})
			}
		}
	}
	if len(msgs) == 0 {
		if rawMsgs, ok := body["messages"].([]any); ok {
			msgs = rawMsgs
		}
	}
	chat["messages"] = msgs

	for _, k := range []string{"temperature", "top_p", "parallel_tool_calls"} {
		if v, ok := body[k]; ok {
			chat[k] = v
		}
	}
	if v, ok := body["max_output_tokens"]; ok {
		chat["max_tokens"] = v
	}
	if reasoning, ok := body["reasoning"].(map[string]any); ok {
		chat["reasoning"] = reasoning
		if eff := stringVal(reasoning["effort"]); eff != "" {
			chat["reasoning_effort"] = eff
		}
	}

	var activeSpec map[string]ServerToolConfig
	if rawTools, ok := body["tools"].([]any); ok && len(rawTools) > 0 {
		plain, spec := SplitServerTools(rawTools, allowServerTools)
		converted := make([]any, 0, len(plain))
		for _, rt := range plain {
			tm, ok := rt.(map[string]any)
			if !ok {
				continue
			}
			if stringVal(tm["type"]) == "function" {
				if fn, ok := tm["function"].(map[string]any); ok {
					converted = append(converted, tm)
					_ = fn
				} else if name := stringVal(tm["name"]); name != "" {
					fnObj := map[string]any{"name": name}
					if desc := stringVal(tm["description"]); desc != "" {
						fnObj["description"] = desc
					}
					if params, ok := tm["parameters"]; ok {
						fnObj["parameters"] = params
					} else {
						fnObj["parameters"] = map[string]any{"type": "object", "properties": map[string]any{}}
					}
					converted = append(converted, map[string]any{"type": "function", "function": fnObj})
				}
			}
		}
		if allowServerTools && len(spec) > 0 {
			converted, activeSpec = MergeInjectedTools(converted, spec)
		}
		if len(converted) > 0 {
			chat["tools"] = converted
		}
	}
	if tc, ok := body["tool_choice"]; ok {
		chat["tool_choice"] = tc
	}
	return chat, activeSpec
}

func convertResponsesInputContent(content any) any {
	arr, ok := content.([]any)
	if !ok {
		return content
	}
	out := make([]any, 0, len(arr))
	for _, raw := range arr {
		m, ok := raw.(map[string]any)
		if !ok {
			if s, ok := raw.(string); ok {
				out = append(out, map[string]any{"type": "text", "text": s})
			}
			continue
		}
		switch stringVal(m["type"]) {
		case "input_text", "output_text", "text":
			out = append(out, map[string]any{"type": "text", "text": stringVal(m["text"])})
		case "input_image":
			if imgURL := stringVal(m["image_url"]); imgURL != "" {
				out = append(out, map[string]any{"type": "image_url", "image_url": map[string]any{"url": imgURL}})
			}
		default:
			out = append(out, m)
		}
	}
	return out
}

func buildResponsesObject(c *CollectedCompletion, records []ServerToolRecord) map[string]any {
	respID := "resp_" + randomHex(12)
	output := make([]map[string]any, 0, 3+len(c.ToolCalls)+len(records))
	for _, rec := range records {
		if rec.Kind == "search" {
			output = append(output, map[string]any{
				"id":     rec.PublicID,
				"type":   "web_search_call",
				"status": "completed",
				"action": map[string]any{"type": "search", "query": rec.Query},
			})
		}
	}
	if c.Reasoning != "" {
		output = append(output, map[string]any{
			"id":      "rs_" + randomHex(8),
			"type":    "reasoning",
			"summary": []map[string]any{{"type": "summary_text", "text": c.Reasoning}},
		})
	}
	if c.Content != "" || len(c.ToolCalls) == 0 {
		output = append(output, map[string]any{
			"id":     "msg_" + randomHex(8),
			"type":   "message",
			"status": "completed",
			"role":   "assistant",
			"content": []map[string]any{{
				"type":        "output_text",
				"text":        c.Content,
				"annotations": []any{},
			}},
		})
	}
	for _, tc := range c.ToolCalls {
		output = append(output, map[string]any{
			"id":        "fc_" + randomHex(8),
			"type":      "function_call",
			"status":    "completed",
			"call_id":   tc.ID,
			"name":      tc.Name,
			"arguments": tc.Arguments,
		})
	}
	return map[string]any{
		"id":          respID,
		"object":      "response",
		"created_at":  c.Created,
		"status":      "completed",
		"model":       c.Model,
		"output":      output,
		"output_text": c.Content,
		"usage": map[string]any{
			"input_tokens":  c.PromptTokens,
			"output_tokens": c.CompletionTokens,
			"total_tokens":  c.PromptTokens + c.CompletionTokens,
		},
	}
}

func writeResponsesSSE(w http.ResponseWriter, c *CollectedCompletion, respObj map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	emit := func(event string, data map[string]any) {
		data["type"] = event
		b, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		if flusher != nil {
			flusher.Flush()
		}
	}

	emit("response.created", map[string]any{
		"response": map[string]any{
			"id":     respObj["id"],
			"object": "response",
			"status": "in_progress",
			"model":  c.Model,
		},
	})
	if c.Reasoning != "" {
		emit("response.reasoning_summary_text.delta", map[string]any{"delta": c.Reasoning})
	}
	if c.Content != "" {
		emit("response.output_text.delta", map[string]any{"delta": c.Content})
		emit("response.output_text.done", map[string]any{"text": c.Content})
	}
	for i, tc := range c.ToolCalls {
		itemID := fmt.Sprintf("fc_%d", i)
		emit("response.output_item.added", map[string]any{
			"output_index": i,
			"item": map[string]any{
				"id":        itemID,
				"type":      "function_call",
				"call_id":   tc.ID,
				"name":      tc.Name,
				"arguments": "",
			},
		})
		if tc.Arguments != "" {
			emit("response.function_call_arguments.delta", map[string]any{
				"item_id":      itemID,
				"output_index": i,
				"delta":        tc.Arguments,
			})
		}
		emit("response.function_call_arguments.done", map[string]any{
			"item_id":      itemID,
			"output_index": i,
			"arguments":    tc.Arguments,
		})
	}
	emit("response.completed", map[string]any{"response": respObj})
}

// HandleAnthropicMessages serves POST /v1/messages (Claude Code & Anthropic SDK bridge).
func (rt *Runtime) HandleAnthropicMessages(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, MaxChatRequestBytes)).Decode(&body); err != nil {
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON body: "+err.Error())
		return
	}
	wantStream, _ := body["stream"].(bool)
	chatBody, activeSpec := translateAnthropicToChat(body, rt.ConfigSnapshot().ServerToolsActive())

	var collected *CollectedCompletion
	var records []ServerToolRecord
	if len(activeSpec) > 0 {
		var lastStatus = http.StatusBadGateway
		var lastErr = ""
		var err error
		collected, records, err = RunServerToolLoop(r.Context(), chatBody, activeSpec, rt.WebTools(), func(ctx context.Context, roundBody map[string]any) (*CollectedCompletion, error) {
			c, st, em := rt.collectUpstreamCompletion(ctx, roundBody, r.Header, scope)
			if c == nil {
				lastStatus = st
				lastErr = em
				return nil, errors.New(em)
			}
			return c, nil
		})
		if err != nil {
			writeAnthropicError(w, lastStatus, "api_error", firstNonEmpty(lastErr, err.Error()))
			return
		}
	} else {
		var status int
		var errMsg string
		collected, status, errMsg = rt.collectUpstreamCompletion(r.Context(), chatBody, r.Header, scope)
		if collected == nil {
			writeAnthropicError(w, status, "api_error", errMsg)
			return
		}
	}

	msgObj := buildAnthropicMessage(collected, records)
	if !wantStream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(msgObj)
		return
	}
	writeAnthropicSSE(w, collected, msgObj)
}

func translateAnthropicToChat(body map[string]any, allowServerTools bool) (map[string]any, map[string]ServerToolConfig) {
	chat := map[string]any{
		"model":  stringVal(body["model"]),
		"stream": true,
	}
	var msgs []any
	if sys := body["system"]; sys != nil {
		sysText := stringifyAnyContent(sys)
		if strings.TrimSpace(sysText) != "" {
			msgs = append(msgs, map[string]any{"role": "system", "content": sysText})
		}
	}
	if rawMsgs, ok := body["messages"].([]any); ok {
		for _, raw := range rawMsgs {
			m, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			role := stringVal(m["role"])
			switch c := m["content"].(type) {
			case string:
				msgs = append(msgs, map[string]any{"role": role, "content": c})
			case []any:
				var textParts []any
				var toolCalls []any
				var toolResults []map[string]any
				var thinkingText strings.Builder
				for _, rawBlock := range c {
					block, ok := rawBlock.(map[string]any)
					if !ok {
						continue
					}
					switch stringVal(block["type"]) {
					case "text":
						textParts = append(textParts, map[string]any{"type": "text", "text": stringVal(block["text"])})
					case "thinking":
						thinkingText.WriteString(stringVal(block["thinking"]))
					case "image":
						if src, ok := block["source"].(map[string]any); ok {
							if stringVal(src["type"]) == "base64" {
								media := firstNonEmpty(stringVal(src["media_type"]), "image/png")
								dataURL := fmt.Sprintf("data:%s;base64,%s", media, stringVal(src["data"]))
								textParts = append(textParts, map[string]any{
									"type":      "image_url",
									"image_url": map[string]any{"url": dataURL},
								})
							} else if u := stringVal(src["url"]); u != "" {
								textParts = append(textParts, map[string]any{
									"type":      "image_url",
									"image_url": map[string]any{"url": u},
								})
							}
						}
					case "tool_use":
						argsBytes, _ := json.Marshal(block["input"])
						toolCalls = append(toolCalls, map[string]any{
							"id":   firstNonEmpty(stringVal(block["id"]), "call_"+randomHex(4)),
							"type": "function",
							"function": map[string]any{
								"name":      stringVal(block["name"]),
								"arguments": string(argsBytes),
							},
						})
					case "tool_result":
						toolResults = append(toolResults, map[string]any{
							"role":         "tool",
							"tool_call_id": stringVal(block["tool_use_id"]),
							"content":      stringifyAnyContent(block["content"]),
						})
					}
				}
				for _, tr := range toolResults {
					msgs = append(msgs, tr)
				}
				if len(textParts) > 0 || len(toolCalls) > 0 {
					entry := map[string]any{"role": role}
					if len(textParts) == 1 {
						if pm, ok := textParts[0].(map[string]any); ok && stringVal(pm["type"]) == "text" {
							entry["content"] = stringVal(pm["text"])
						} else {
							entry["content"] = textParts
						}
					} else if len(textParts) > 1 {
						entry["content"] = textParts
					} else {
						entry["content"] = nil
					}
					if len(toolCalls) > 0 {
						entry["tool_calls"] = toolCalls
					}
					if thinkingText.Len() > 0 && role == "assistant" {
						entry["reasoning_content"] = thinkingText.String()
					}
					msgs = append(msgs, entry)
				}
			}
		}
	}
	chat["messages"] = msgs

	if v, ok := body["max_tokens"]; ok {
		chat["max_tokens"] = v
	}
	if v, ok := body["temperature"]; ok {
		chat["temperature"] = v
	}
	if v, ok := body["top_p"]; ok {
		chat["top_p"] = v
	}
	if v, ok := body["stop_sequences"]; ok {
		chat["stop"] = v
	}
	if v, ok := body["thinking"]; ok {
		chat["thinking"] = v
	}
	if v, ok := body["metadata"]; ok {
		chat["metadata"] = v
	}

	var activeSpec map[string]ServerToolConfig
	if rawTools, ok := body["tools"].([]any); ok && len(rawTools) > 0 {
		plain, spec := SplitServerTools(rawTools, false)
		converted := make([]any, 0, len(plain))
		for _, raw := range plain {
			tm, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			name := stringVal(tm["name"])
			if name == "" {
				continue
			}
			fn := map[string]any{
				"name":        name,
				"description": stringVal(tm["description"]),
				"parameters":  tm["input_schema"],
			}
			if fn["parameters"] == nil {
				fn["parameters"] = map[string]any{"type": "object", "properties": map[string]any{}}
			}
			converted = append(converted, map[string]any{
				"type":     "function",
				"function": fn,
			})
		}
		if allowServerTools && len(spec) > 0 {
			converted, activeSpec = MergeInjectedTools(converted, spec)
		}
		if len(converted) > 0 {
			chat["tools"] = converted
		}
	}
	if tc, ok := body["tool_choice"].(map[string]any); ok {
		switch stringVal(tc["type"]) {
		case "auto":
			chat["tool_choice"] = "auto"
		case "any":
			chat["tool_choice"] = "required"
		case "none":
			chat["tool_choice"] = "none"
		case "tool":
			if name := stringVal(tc["name"]); name != "" {
				chat["tool_choice"] = map[string]any{
					"type":     "function",
					"function": map[string]any{"name": name},
				}
			}
		}
	}
	return chat, activeSpec
}

func buildAnthropicMessage(c *CollectedCompletion, records []ServerToolRecord) map[string]any {
	blocks := make([]map[string]any, 0, 2+len(c.ToolCalls)+len(records)*2)
	for _, rec := range records {
		input := map[string]any{}
		if rec.Kind == "search" {
			input["query"] = rec.Query
		} else {
			input["url"] = rec.URL
		}
		blocks = append(blocks, map[string]any{
			"type":  "server_tool_use",
			"id":    rec.PublicID,
			"name":  rec.Name,
			"input": input,
		})
		if rec.Kind == "search" {
			resItems := make([]map[string]any, 0, len(rec.Results))
			for _, r := range rec.Results {
				resItems = append(resItems, map[string]any{
					"type":    "web_search_result",
					"url":     r.URL,
					"title":   r.Title,
					"snippet": r.Snippet,
				})
			}
			blocks = append(blocks, map[string]any{
				"type":        "web_search_tool_result",
				"tool_use_id": rec.PublicID,
				"content":     resItems,
			})
		} else {
			blocks = append(blocks, map[string]any{
				"type":        "web_fetch_tool_result",
				"tool_use_id": rec.PublicID,
				"content": map[string]any{
					"type":  "web_fetch_result",
					"url":   rec.URL,
					"title": rec.Title,
					"text":  rec.Text,
				},
			})
		}
	}
	if c.Reasoning != "" {
		blocks = append(blocks, map[string]any{
			"type":     "thinking",
			"thinking": c.Reasoning,
		})
	}
	if c.Content != "" || len(c.ToolCalls) == 0 {
		blocks = append(blocks, map[string]any{
			"type": "text",
			"text": c.Content,
		})
	}
	for _, tc := range c.ToolCalls {
		var inp map[string]any
		if err := json.Unmarshal([]byte(tc.Arguments), &inp); err != nil || inp == nil {
			inp = map[string]any{}
		}
		blocks = append(blocks, map[string]any{
			"type":  "tool_use",
			"id":    tc.ID,
			"name":  tc.Name,
			"input": inp,
		})
	}
	stopReason := "end_turn"
	if c.FinishReason == "tool_calls" || len(c.ToolCalls) > 0 {
		stopReason = "tool_use"
	} else if c.FinishReason == "length" {
		stopReason = "max_tokens"
	}
	return map[string]any{
		"id":            "msg_" + randomHex(12),
		"type":          "message",
		"role":          "assistant",
		"model":         c.Model,
		"content":       blocks,
		"stop_reason":   stopReason,
		"stop_sequence": nil,
		"usage": map[string]any{
			"input_tokens":  c.PromptTokens,
			"output_tokens": c.CompletionTokens,
		},
	}
}

func writeAnthropicSSE(w http.ResponseWriter, c *CollectedCompletion, msgObj map[string]any) {
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)

	emit := func(event string, data map[string]any) {
		data["type"] = event
		b, _ := json.Marshal(data)
		_, _ = fmt.Fprintf(w, "event: %s\ndata: %s\n\n", event, b)
		if flusher != nil {
			flusher.Flush()
		}
	}

	emit("message_start", map[string]any{
		"message": map[string]any{
			"id":            msgObj["id"],
			"type":          "message",
			"role":          "assistant",
			"model":         c.Model,
			"content":       []any{},
			"stop_reason":   nil,
			"stop_sequence": nil,
			"usage": map[string]any{
				"input_tokens":  c.PromptTokens,
				"output_tokens": 0,
			},
		},
	})

	blocks, _ := msgObj["content"].([]map[string]any)
	for i, block := range blocks {
		bType := stringVal(block["type"])
		switch bType {
		case "thinking":
			emit("content_block_start", map[string]any{
				"index":         i,
				"content_block": map[string]any{"type": "thinking", "thinking": ""},
			})
			emit("content_block_delta", map[string]any{
				"index": i,
				"delta": map[string]any{"type": "thinking_delta", "thinking": stringVal(block["thinking"])},
			})
			emit("content_block_stop", map[string]any{"index": i})
		case "text":
			emit("content_block_start", map[string]any{
				"index":         i,
				"content_block": map[string]any{"type": "text", "text": ""},
			})
			if txt := stringVal(block["text"]); txt != "" {
				emit("content_block_delta", map[string]any{
					"index": i,
					"delta": map[string]any{"type": "text_delta", "text": txt},
				})
			}
			emit("content_block_stop", map[string]any{"index": i})
		case "tool_use":
			emit("content_block_start", map[string]any{
				"index": i,
				"content_block": map[string]any{
					"type":  "tool_use",
					"id":    block["id"],
					"name":  block["name"],
					"input": map[string]any{},
				},
			})
			argsBytes, _ := json.Marshal(block["input"])
			emit("content_block_delta", map[string]any{
				"index": i,
				"delta": map[string]any{"type": "input_json_delta", "partial_json": string(argsBytes)},
			})
			emit("content_block_stop", map[string]any{"index": i})
		default:
			emit("content_block_start", map[string]any{"index": i, "content_block": block})
			emit("content_block_stop", map[string]any{"index": i})
		}
	}

	emit("message_delta", map[string]any{
		"delta": map[string]any{
			"stop_reason":   msgObj["stop_reason"],
			"stop_sequence": nil,
		},
		"usage": map[string]any{
			"output_tokens": c.CompletionTokens,
		},
	})
	emit("message_stop", map[string]any{})
}

func stringifyAnyContent(v any) string {
	switch c := v.(type) {
	case string:
		return c
	case []any:
		var parts []string
		for _, item := range c {
			if s, ok := item.(string); ok {
				parts = append(parts, s)
			} else if m, ok := item.(map[string]any); ok {
				if txt := stringVal(m["text"]); txt != "" {
					parts = append(parts, txt)
				}
			}
		}
		return strings.Join(parts, "\n")
	default:
		b, _ := json.Marshal(v)
		return string(b)
	}
}
