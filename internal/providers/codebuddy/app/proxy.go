package app

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"unified2api/internal/security"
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
	accountName      string
}

type upstreamAttempt struct {
	resp        *http.Response
	account     Account
	toolAliases map[string]string
	model       string
}

func setRetryAfterHeader(w http.ResponseWriter, status int, retryAfter time.Duration) {
	if retryAfter <= 0 {
		return
	}
	if status != http.StatusTooManyRequests && status != http.StatusServiceUnavailable {
		return
	}
	secs := int(math.Ceil(retryAfter.Seconds()))
	if secs < 1 {
		secs = 1
	}
	w.Header().Set("Retry-After", strconv.Itoa(secs))
}

func writeGatewayError(w http.ResponseWriter, status int, errType, msg string) {
	writeGatewayErrorWithRetryAfter(w, status, errType, msg, 0)
}

func writeGatewayErrorWithRetryAfter(w http.ResponseWriter, status int, errType, msg string, retryAfter time.Duration) {
	msg = security.ScrubURLCredentials(msg)
	setRetryAfterHeader(w, status, retryAfter)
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
	writeAnthropicErrorWithRetryAfter(w, status, errType, msg, 0)
}

func writeAnthropicErrorWithRetryAfter(w http.ResponseWriter, status int, errType, msg string, retryAfter time.Duration) {
	msg = security.ScrubURLCredentials(msg)
	setRetryAfterHeader(w, status, retryAfter)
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

func isContextEnded(ctx context.Context, err error) bool {
	if errors.Is(err, context.Canceled) {
		return true
	}
	if ctx != nil && ctx.Err() != nil {
		return true
	}
	return false
}

// refreshCodeBuddyAccount reuses the pool's newest credentials when another
// request already rotated them, avoiding a second refresh with a stale token.
func (rt *Runtime) refreshCodeBuddyAccount(ctx context.Context, acct Account) (Account, error) {
	if current, ok := rt.pool.Get(acct.ID); ok && current.RefreshToken != "" && current.RefreshToken != acct.RefreshToken {
		return current, nil
	}
	return rt.oauth.RefreshAccount(ctx, acct)
}

func contextEndedStatus(ctx context.Context, err error) int {
	if errors.Is(err, context.DeadlineExceeded) || (ctx != nil && errors.Is(ctx.Err(), context.DeadlineExceeded)) {
		return http.StatusGatewayTimeout
	}
	return 499
}

func isTransientUpstreamStatus(status int) bool {
	switch status {
	case http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	default:
		return false
	}
}

func waitWithContext(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return ctx == nil || ctx.Err() == nil
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	if ctx == nil {
		<-timer.C
		return true
	}
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (rt *Runtime) transientRetryBackoff(round int) time.Duration {
	base := rt.retryBaseDelay
	if base <= 0 {
		base = 250 * time.Millisecond
	}
	switch round {
	case 0:
		return base
	case 1:
		return base*2 + base/2
	default:
		return base * 4
	}
}

// HandleModels serves GET /v1/models scoped to the caller's API key.
func (rt *Runtime) HandleModels(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	if r != nil {
		rt.EnsureCatalogLoaded(r.Context())
	}
	models := rt.Models(scope)
	data := make([]map[string]any, 0, len(models))
	for _, m := range models {
		entry := map[string]any{
			"id":       m.ID,
			"object":   "model",
			"created":  0,
			"owned_by": "codebuddy",
		}
		if m.Name != "" {
			entry["name"] = m.Name
		}
		if m.ContextWindow > 0 {
			entry["context_window"] = m.ContextWindow
		}
		if m.MaxOutputTokens > 0 && (m.ContextWindow == 0 || m.MaxOutputTokens < m.ContextWindow) {
			entry["max_output_tokens"] = m.MaxOutputTokens
		}
		data = append(data, entry)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"object": "list",
		"data":   data,
	})
}

// executeUpstreamStream selects an eligible account, ensures fresh OAuth token,
// sanitizes the request, sends stream:true to CodeBuddy /v2/chat/completions,
// performs one-shot retry on sensitive-content/11133 rejections, fails over
// across accounts on 401/429/5xx, and retries transient 5xx/transport errors
// with bounded context-aware backoff without penalizing accounts on client cancel.
func (rt *Runtime) executeUpstreamStream(
	ctx context.Context,
	rawBody map[string]any,
	clientHeaders http.Header,
	scope AccountScope,
) (*upstreamAttempt, int, string, time.Duration) {
	if ctx != nil && ctx.Err() != nil {
		return nil, contextEndedStatus(ctx, ctx.Err()), ctx.Err().Error(), 0
	}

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

	sessionKey := ExtractClientSessionKey(clientHeaders, rawBody)
	candidates := rt.pool.PickCandidatesForSession(preferredRegion, scope, sessionKey)
	if len(candidates) == 0 {
		wait := rt.pool.ShortestCooldownRemaining(scope)
		// If an account is only in a brief transient cooldown, wait for it once before returning 503.
		if wait > 0 && wait <= 3*time.Second {
			if !waitWithContext(ctx, wait) {
				return nil, contextEndedStatus(ctx, ctx.Err()), ctx.Err().Error(), 0
			}
			candidates = rt.pool.PickCandidatesForSession(preferredRegion, scope, sessionKey)
		}
		if len(candidates) == 0 {
			wait = rt.pool.ShortestCooldownRemaining(scope)
			if wait > 0 {
				rt.logErrf("[CodeBuddy] No active CodeBuddy accounts available | Model = %s | RetryAfter = %ds", firstNonEmpty(reqModel, baseModel), max(1, int(math.Ceil(wait.Seconds()))))
			} else {
				rt.logErrf("[CodeBuddy] No active CodeBuddy accounts available | Model = %s", firstNonEmpty(reqModel, baseModel))
			}
			return nil, http.StatusServiceUnavailable, "no active CodeBuddy accounts available", wait
		}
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
	if sanitized.EmptyHistory {
		return nil, http.StatusBadRequest, "request messages are empty after removing empty kimi-k3.2-flash turns", 0
	}

	var lastStatus = http.StatusBadGateway
	var lastMsg = "upstream request failed"
	var lastRetryAfter time.Duration

	maxRounds := 1 + max(0, rt.maxRetries)
	for round := 0; round < maxRounds; round++ {
		var transientCandidates []Account

		for _, acct := range candidates {
			if ctx != nil && ctx.Err() != nil {
				return nil, contextEndedStatus(ctx, ctx.Err()), ctx.Err().Error(), 0
			}
			acctName := codeBuddyAccountLabel(acct)
			// Refresh OAuth token proactively if expiring soon.
			if NeedsRefresh(acct, time.Now().UTC()) {
				if refreshed, err := rt.refreshCodeBuddyAccount(ctx, acct); err == nil {
					applied, ok := rt.pool.ApplyRefreshedAccount(acct, refreshed)
					if !ok {
						lastStatus = http.StatusConflict
						lastMsg = "account credentials changed during refresh"
						continue
					}
					acct = applied
					acctName = codeBuddyAccountLabel(acct)
					_ = rt.PersistConfig()
					rt.logf("[CodeBuddy] Proactive OAuth refresh succeeded | Account = %s", acctName)
					rt.notifySecretsChanged()
				} else if isContextEnded(ctx, err) {
					return nil, contextEndedStatus(ctx, err), err.Error(), 0
				} else {
					rt.logWarnf("[CodeBuddy] Proactive OAuth refresh failed | Account = %s | Error = %v", acctName, err)
				}
			}

			resp, status, errBody, retryAfter, err := rt.sendChatRequest(ctx, acct, sanitized.Body, clientHeaders)
			if err != nil {
				if isContextEnded(ctx, err) {
					return nil, contextEndedStatus(ctx, err), err.Error(), 0
				}
				rt.logErrf("[CodeBuddy] Upstream transport error | Account = %s | Model = %s | Error = %v", acctName, baseModel, err)
				rt.pool.RecordFailure(acct.ID, http.StatusBadGateway, err.Error(), 0)
				lastStatus = http.StatusBadGateway
				lastMsg = err.Error()
				lastRetryAfter = 0
				transientCandidates = append(transientCandidates, acct)
				continue
			}

			// Reactive OAuth refresh once on 401.
			if status == http.StatusUnauthorized && acct.AuthKind == AuthKindOAuth && acct.RefreshToken != "" {
				if refreshed, rerr := rt.refreshCodeBuddyAccount(ctx, acct); rerr == nil {
					applied, ok := rt.pool.ApplyRefreshedAccount(acct, refreshed)
					if !ok {
						lastStatus = http.StatusConflict
						lastMsg = "account credentials changed during refresh"
						continue
					}
					acct = applied
					acctName = codeBuddyAccountLabel(acct)
					_ = rt.PersistConfig()
					rt.logf("[CodeBuddy] Reactive OAuth refresh succeeded | Account = %s", acctName)
					rt.notifySecretsChanged()
					resp, status, errBody, retryAfter, err = rt.sendChatRequest(ctx, acct, sanitized.Body, clientHeaders)
					if err != nil {
						if isContextEnded(ctx, err) {
							return nil, contextEndedStatus(ctx, err), err.Error(), 0
						}
						rt.logErrf("[CodeBuddy] Upstream transport error after refresh | Account = %s | Model = %s | Error = %v", acctName, baseModel, err)
						rt.pool.RecordFailure(acct.ID, http.StatusBadGateway, err.Error(), 0)
						lastStatus = http.StatusBadGateway
						lastMsg = err.Error()
						lastRetryAfter = 0
						transientCandidates = append(transientCandidates, acct)
						continue
					}
				} else if isContextEnded(ctx, rerr) {
					return nil, contextEndedStatus(ctx, rerr), rerr.Error(), 0
				} else {
					rt.logWarnf("[CodeBuddy] Reactive OAuth refresh failed | Account = %s | Error = %v", acctName, rerr)
				}
			}

			// One-shot retry on sensitive-content or 11133 schema rejection with neutral system prompt + compacted tools.
			if resp == nil && IsSensitiveOrSchemaRejection(status, errBody) {
				rt.logWarnf("[CodeBuddy] Upstream 400 sensitive/schema rejection for %s; retrying once with neutral prompt and compacted tools", acctName)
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
				if err != nil && isContextEnded(ctx, err) {
					return nil, contextEndedStatus(ctx, err), err.Error(), 0
				}
				if err == nil && resp != nil {
					sanitized = retrySanitized
				}
			}

			if resp != nil {
				var peekOK bool
				resp, status, errBody, peekOK = peekCodeBuddyUpstream(resp)
				if !peekOK {
					resp = nil
					if status == 0 {
						status = http.StatusBadGateway
					}
					rt.logWarnf("[CodeBuddy] Upstream body error | Account = %s | Model = %s | Status = %d | Error = %s",
						acctName, baseModel, status, truncateStr(errBody, 160))
				} else {
					rt.pool.BindSession(sessionKey, acct.ID)
					return &upstreamAttempt{
						resp:        resp,
						account:     acct,
						toolAliases: sanitized.ToolAliases,
						model:       firstNonEmpty(reqModel, baseModel),
					}, http.StatusOK, "", 0
				}
			}

			if status == http.StatusTooManyRequests && retryAfter <= 0 {
				if parsedReset := ParseRateLimitReset(errBody, time.Now().UTC()); parsedReset > 0 {
					retryAfter = parsedReset
				}
			}

			restricted := IsAccountRestrictedError(status, errBody)
			lastStatus = status
			lastMsg = errBody
			lastRetryAfter = retryAfter
			if restricted {
				reqID := ExtractUpstreamRequestID(errBody)
				rt.logErrf("[CodeBuddy] Account restricted by upstream (11140) | Account = %s | Model = %s | RequestID = %s | Cooldown = %s",
					acctName, baseModel, firstNonEmpty(reqID, "-"), restrictedAccountCooldown)
				rt.pool.RecordFailure(acct.ID, status, errBody, restrictedAccountCooldown)
				_ = rt.PersistConfig()
				continue
			}
			if status == http.StatusTooManyRequests {
				rt.logWarnf("[CodeBuddy] Upstream rate-limited | Account = %s | Model = %s | Status = %d | RetryAfter = %s | Error = %s",
					acctName, baseModel, status, retryAfter, truncateStr(errBody, 160))
			} else {
				rt.logErrf("[CodeBuddy] Upstream error | Account = %s | Model = %s | Status = %d | Error = %s", acctName, baseModel, status, truncateStr(errBody, 160))
			}
			shouldFailover := status == http.StatusUnauthorized ||
				status == http.StatusForbidden ||
				status == http.StatusPaymentRequired ||
				status == http.StatusRequestTimeout ||
				status == http.StatusTooManyRequests ||
				status >= 500 ||
				retryAfter > 0 ||
				isCodeBuddyAccountQuotaOrRegionError(status, errBody)
			if shouldFailover {
				rt.pool.RecordFailure(acct.ID, status, errBody, retryAfter)
				if retryAfter >= 5*time.Minute || status == http.StatusPaymentRequired || status == http.StatusForbidden {
					_ = rt.PersistConfig()
				}
				if isTransientUpstreamStatus(status) || status == http.StatusRequestTimeout {
					transientCandidates = append(transientCandidates, acct)
				}
				continue
			}
			// Non-retryable 4xx (e.g. invalid request payload): return directly.
			return nil, status, errBody, retryAfter
		}

		if round >= maxRounds-1 || len(transientCandidates) == 0 {
			break
		}
		if ctx != nil && ctx.Err() != nil {
			return nil, contextEndedStatus(ctx, ctx.Err()), ctx.Err().Error(), 0
		}
		backoff := rt.transientRetryBackoff(round)
		rt.logWarnf("[CodeBuddy] Retrying transient upstream failure | Model = %s | Round = %d/%d | LastStatus = %d | Backoff = %s",
			firstNonEmpty(reqModel, baseModel), round+1, maxRounds-1, lastStatus, backoff)
		if !waitWithContext(ctx, backoff) {
			return nil, contextEndedStatus(ctx, ctx.Err()), ctx.Err().Error(), 0
		}
		if fresh := rt.pool.PickCandidatesForSession(preferredRegion, scope, sessionKey); len(fresh) > 0 {
			candidates = fresh
		} else {
			candidates = transientCandidates
		}
	}

	return nil, lastStatus, lastMsg, lastRetryAfter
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
	var nonDataBuf strings.Builder
	seenData := false
	toolByIdx := map[int]*CollectedToolCall{}
	var toolOrder []int

	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			if !seenData && line != "" && nonDataBuf.Len() < 16*1024 {
				nonDataBuf.WriteString(line)
				nonDataBuf.WriteByte('\n')
			}
			continue
		}
		seenData = true
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "[DONE]" {
			break
		}
		if data == "" {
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
	if !seenData && nonDataBuf.Len() > 0 {
		raw := strings.TrimSpace(nonDataBuf.String())
		if strings.HasPrefix(raw, "{") {
			var errObj map[string]any
			if json.Unmarshal([]byte(raw), &errObj) == nil {
				_, hasErr := errObj["error"]
				codeVal, hasCode := floatVal(errObj["code"])
				if (hasErr && errObj["error"] != nil) || (hasCode && codeVal != 0) {
					return nil, fmt.Errorf("upstream returned error body with HTTP 200: %s", truncateStr(raw, 240))
				}
			}
		}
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
	} else if res.FinishReason == "stop" && len(res.ToolCalls) > 0 {
		res.FinishReason = "tool_calls"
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

const codeBuddyInitialPeekBytes = 64 * 1024

type replayReadCloser struct {
	io.Reader
	closer io.Closer
}

func (r *replayReadCloser) Close() error { return r.closer.Close() }

func normalizeUpstreamHTTPStatus(code int) int {
	if code >= 400 && code <= 599 {
		return code
	}
	return 0
}

func codeBuddyUpstreamError(obj map[string]any) (int, string, bool) {
	status := 0
	msg := ""
	if errVal, ok := obj["error"]; ok && errVal != nil {
		switch v := errVal.(type) {
		case string:
			msg = v
		case map[string]any:
			msg = firstNonEmpty(stringVal(v["message"]), stringVal(v["msg"]), stringVal(v["type"]))
			if code, ok := floatVal(v["code"]); ok {
				status = normalizeUpstreamHTTPStatus(int(code))
			}
			if status == 0 {
				if code, ok := floatVal(v["status"]); ok {
					status = normalizeUpstreamHTTPStatus(int(code))
				}
			}
		}
		if msg == "" {
			msg = "upstream returned an error event"
		}
	}
	if code, ok := floatVal(obj["code"]); ok && code != 0 {
		status = normalizeUpstreamHTTPStatus(int(code))
		if msg == "" {
			msg = firstNonEmpty(stringVal(obj["message"]), stringVal(obj["msg"]), "upstream returned an error")
		}
	}
	if msg == "" {
		typ := stringVal(obj["type"])
		if typ == "error" || typ == "abort" {
			msg = firstNonEmpty(stringVal(obj["message"]), stringVal(obj["msg"]), "upstream aborted the stream")
		}
	}
	if msg == "" {
		return 0, "", false
	}
	if status == 0 {
		status = http.StatusBadGateway
	}
	return status, msg, true
}

func reopenBodyWithPrefix(resp *http.Response, prefix []byte, remaining io.Reader) *http.Response {
	if len(prefix) == 0 {
		return resp
	}
	orig := resp.Body
	resp.Body = &replayReadCloser{Reader: io.MultiReader(bytes.NewReader(prefix), remaining), closer: orig}
	return resp
}

// peekCodeBuddyUpstream inspects the first meaningful payload of a 2xx response
// so in-band errors fail over before the gateway commits a status to the client.
// On success the consumed bytes are replayed from the start of resp.Body.
func peekCodeBuddyUpstream(resp *http.Response) (*http.Response, int, string, bool) {
	if resp == nil || resp.Body == nil {
		return resp, 0, "", true
	}
	fail := func(status int, msg string) (*http.Response, int, string, bool) {
		_ = resp.Body.Close()
		if status == 0 {
			status = http.StatusBadGateway
		}
		return nil, status, msg, false
	}
	br := bufio.NewReaderSize(resp.Body, 32*1024)
	var peeked []byte
	var nonData strings.Builder
	var lineBuf []byte
	for len(peeked) < codeBuddyInitialPeekBytes {
		frag, err := br.ReadSlice('\n')
		peeked = append(peeked, frag...)
		lineBuf = append(lineBuf, frag...)
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil && !errors.Is(err, io.EOF) {
			return fail(http.StatusBadGateway, "upstream body read failed: "+err.Error())
		}
		line := strings.TrimSpace(string(lineBuf))
		lineBuf = lineBuf[:0]
		if strings.HasPrefix(line, "data:") {
			data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
			if data == "[DONE]" {
				return fail(http.StatusBadGateway, "upstream returned an empty SSE stream")
			}
			var obj map[string]any
			if json.Unmarshal([]byte(data), &obj) == nil {
				if status, msg, isErr := codeBuddyUpstreamError(obj); isErr {
					return fail(status, msg)
				}
				if _, hasChoices := obj["choices"]; hasChoices {
					return reopenBodyWithPrefix(resp, peeked, br), 0, "", true
				}
			}
		} else if line != "" {
			nonData.WriteString(line)
			nonData.WriteByte('\n')
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	raw := strings.TrimSpace(nonData.String())
	if strings.HasPrefix(raw, "{") {
		var obj map[string]any
		if json.Unmarshal([]byte(raw), &obj) == nil {
			if status, msg, isErr := codeBuddyUpstreamError(obj); isErr {
				return fail(status, msg)
			}
			return reopenBodyWithPrefix(resp, peeked, br), 0, "", true
		}
	}
	if len(peeked) >= codeBuddyInitialPeekBytes {
		return reopenBodyWithPrefix(resp, peeked, br), 0, "", true
	}
	return fail(http.StatusBadGateway, "upstream returned no response payload")
}

func (rt *Runtime) logGatewaySuccess(channel, model, account string, latency time.Duration, promptTok, compTok int64) {
	rt.logf("[CodeBuddy] Request completed | Channel = %s | Model = %s | Account = %s | Status = 200 | Latency = %dms | Tokens = %d+%d",
		channel, firstNonEmpty(strings.TrimSpace(model), "-"), firstNonEmpty(strings.TrimSpace(account), "-"), latency.Milliseconds(), promptTok, compTok)
}

func (rt *Runtime) logGatewayFailure(channel, model string, status int, latency time.Duration, errMsg string) {
	if status == 499 {
		rt.logf("[CodeBuddy] Request canceled by client | Channel = %s | Model = %s | Latency = %dms",
			channel, firstNonEmpty(strings.TrimSpace(model), "-"), latency.Milliseconds())
		return
	}
	if status == http.StatusTooManyRequests {
		rt.logWarnf("[CodeBuddy] Request failed | Channel = %s | Model = %s | Status = %d | Latency = %dms | Error = %s",
			channel, firstNonEmpty(strings.TrimSpace(model), "-"), status, latency.Milliseconds(), truncateStr(errMsg, 180))
		return
	}
	rt.logErrf("[CodeBuddy] Request failed | Channel = %s | Model = %s | Status = %d | Latency = %dms | Error = %s",
		channel, firstNonEmpty(strings.TrimSpace(model), "-"), status, latency.Milliseconds(), truncateStr(errMsg, 180))
}

func (rt *Runtime) collectUpstreamCompletion(
	ctx context.Context,
	body map[string]any,
	clientHeaders http.Header,
	scope AccountScope,
) (*CollectedCompletion, int, string, time.Duration) {
	attempt, status, errMsg, retryAfter := rt.executeUpstreamStream(ctx, body, clientHeaders, scope)
	if attempt == nil {
		return nil, status, errMsg, retryAfter
	}
	defer attempt.resp.Body.Close()
	collected, err := collectSSEResponse(attempt.resp.Body, attempt.model, attempt.toolAliases)
	if err != nil {
		if isContextEnded(ctx, err) {
			return nil, contextEndedStatus(ctx, err), err.Error(), 0
		}
		rt.logErrf("[CodeBuddy] Upstream SSE stream failed | Account = %s | Model = %s | Error = %v", codeBuddyAccountLabel(attempt.account), attempt.model, err)
		rt.pool.RecordFailure(attempt.account.ID, http.StatusBadGateway, err.Error(), 0)
		return nil, http.StatusBadGateway, "upstream stream read failed: " + err.Error(), 0
	}
	collected.accountName = codeBuddyAccountLabel(attempt.account)
	rt.pool.RecordSuccess(attempt.account.ID, collected.PromptTokens, collected.CompletionTokens)
	return collected, http.StatusOK, "", 0
}

// HandleChatCompletions serves POST /v1/chat/completions (streaming & non-streaming,
// including optional server-side web_search/web_fetch loop).
func (rt *Runtime) HandleChatCompletions(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	started := time.Now()
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, MaxChatRequestBytes)).Decode(&body); err != nil {
		rt.logErrf("[CodeBuddy] Request rejected | Channel = openai_chat | Status = 400 | Latency = %dms | Error = %v", time.Since(started).Milliseconds(), err)
		writeGatewayError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON body: "+err.Error())
		return
	}
	reqModel := stringVal(body["model"])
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
		var lastRetryAfter time.Duration
		cb := rt.WebTools()
		collected, _, err := RunServerToolLoop(r.Context(), body, activeSpec, cb, func(ctx context.Context, roundBody map[string]any) (*CollectedCompletion, error) {
			c, st, em, ra := rt.collectUpstreamCompletion(ctx, roundBody, r.Header, scope)
			if c == nil {
				lastStatus = st
				lastErr = em
				lastRetryAfter = ra
				return nil, errors.New(em)
			}
			return c, nil
		})
		if err != nil {
			msg := firstNonEmpty(lastErr, err.Error())
			rt.logGatewayFailure("openai_chat", reqModel, lastStatus, time.Since(started), msg)
			writeGatewayErrorWithRetryAfter(w, lastStatus, "upstream_error", msg, lastRetryAfter)
			return
		}
		ch := "openai_chat"
		if wantStream {
			ch = "openai_chat_stream"
			writeCollectedAsOpenAISSE(w, collected)
		} else {
			writeCollectedAsOpenAIJSON(w, collected)
		}
		rt.logGatewaySuccess(ch, firstNonEmpty(collected.Model, reqModel), collected.accountName, time.Since(started), collected.PromptTokens, collected.CompletionTokens)
		return
	}

	// Standard direct path: non-streaming collects forced upstream SSE; streaming passes through normalized SSE.
	if !wantStream {
		collected, status, errMsg, retryAfter := rt.collectUpstreamCompletion(r.Context(), body, r.Header, scope)
		if collected == nil {
			rt.logGatewayFailure("openai_chat", reqModel, status, time.Since(started), errMsg)
			writeGatewayErrorWithRetryAfter(w, status, "upstream_error", errMsg, retryAfter)
			return
		}
		writeCollectedAsOpenAIJSON(w, collected)
		rt.logGatewaySuccess("openai_chat", firstNonEmpty(collected.Model, reqModel), collected.accountName, time.Since(started), collected.PromptTokens, collected.CompletionTokens)
		return
	}

	attempt, status, errMsg, retryAfter := rt.executeUpstreamStream(r.Context(), body, r.Header, scope)
	if attempt == nil {
		rt.logGatewayFailure("openai_chat_stream", reqModel, status, time.Since(started), errMsg)
		writeGatewayErrorWithRetryAfter(w, status, "upstream_error", errMsg, retryAfter)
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
	sawToolCalls := false
	sawFinishReason := false
	var lastChunkID, lastChunkModel string
	var lastCreated int64
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		if !strings.HasPrefix(trimmed, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
		if data == "[DONE]" {
			sawDone = true
			break
		}
		var chunk map[string]any
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if id := stringVal(chunk["id"]); id != "" {
			lastChunkID = id
		}
		if m := stringVal(chunk["model"]); m != "" {
			lastChunkModel = m
		}
		if cr, ok := floatVal(chunk["created"]); ok {
			lastCreated = int64(cr)
		}
		if usage, ok := chunk["usage"].(map[string]any); ok {
			if pt, ok := floatVal(usage["prompt_tokens"]); ok {
				promptTok = int64(pt)
			}
			if ct, ok := floatVal(usage["completion_tokens"]); ok {
				compTok = int64(ct)
			}
		}
		normalizeStreamChunkWithState(chunk, attempt.model, attempt.toolAliases, &sawToolCalls, &sawFinishReason)
		outBytes, err := json.Marshal(chunk)
		if err != nil {
			continue
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", outBytes)
		if flusher != nil {
			flusher.Flush()
		}
	}
	// A terminal event completes the protocol even if the transport closes abruptly.
	streamErr := r.Context().Err()
	if streamErr == nil && !sawDone {
		streamErr = scanner.Err()
	}
	if err := streamErr; err != nil {
		// Do not synthesize a clean finish or record success on a truncated/failed stream.
		if isContextEnded(r.Context(), err) {
			rt.logGatewayFailure("openai_chat_stream", reqModel, contextEndedStatus(r.Context(), err), time.Since(started), err.Error())
		} else {
			rt.pool.RecordFailure(attempt.account.ID, http.StatusBadGateway, err.Error(), 0)
			rt.logGatewayFailure("openai_chat_stream", reqModel, http.StatusBadGateway, time.Since(started), err.Error())
		}
		return
	}
	if !sawFinishReason {
		emitSyntheticOpenAIFinishChunk(w, flusher, lastChunkID, lastChunkModel, lastCreated, sawToolCalls)
	}
	_, _ = io.WriteString(w, "data: [DONE]\n\n")
	if flusher != nil {
		flusher.Flush()
	}
	rt.pool.RecordSuccess(attempt.account.ID, promptTok, compTok)
	rt.logGatewaySuccess("openai_chat_stream", firstNonEmpty(attempt.model, reqModel), codeBuddyAccountLabel(attempt.account), time.Since(started), promptTok, compTok)
}

func normalizeStreamChunkWithState(chunk map[string]any, model string, toolAliases map[string]string, sawToolCalls *bool, sawFinishReason *bool) {
	if model != "" {
		chunk["model"] = model
	}
	choices, _ := chunk["choices"].([]any)
	for _, rawChoice := range choices {
		choice, ok := rawChoice.(map[string]any)
		if !ok {
			continue
		}
		delta, _ := choice["delta"].(map[string]any)
		if delta != nil {
			if role, exists := delta["role"]; exists {
				if s, ok := role.(string); ok && strings.TrimSpace(s) == "" {
					delete(delta, "role")
				}
			}
			if tcs, ok := delta["tool_calls"].([]any); ok && len(tcs) > 0 {
				if sawToolCalls != nil {
					*sawToolCalls = true
				}
				for idx, rawTC := range tcs {
					tcm, ok := rawTC.(map[string]any)
					if !ok {
						continue
					}
					if _, hasType := tcm["type"]; !hasType || strings.TrimSpace(stringVal(tcm["type"])) == "" {
						tcm["type"] = "function"
					}
					if _, hasIdx := tcm["index"]; !hasIdx {
						tcm["index"] = idx
					}
					if len(toolAliases) > 0 {
						if fn, ok := tcm["function"].(map[string]any); ok {
							if name := stringVal(fn["name"]); name != "" {
								fn["name"] = restoreToolAlias(name, toolAliases)
							}
						}
					}
				}
			}
		}
		if fr, ok := choice["finish_reason"].(string); ok {
			if strings.TrimSpace(fr) == "" {
				choice["finish_reason"] = nil
			} else {
				if sawToolCalls != nil && *sawToolCalls && fr == "stop" {
					choice["finish_reason"] = "tool_calls"
				}
				if sawFinishReason != nil {
					*sawFinishReason = true
				}
			}
		} else if choice["finish_reason"] != nil {
			if sawFinishReason != nil {
				*sawFinishReason = true
			}
		}
	}
}

func emitSyntheticOpenAIFinishChunk(w http.ResponseWriter, flusher http.Flusher, id, model string, created int64, sawToolCalls bool) bool {
	finishReason := "stop"
	if sawToolCalls {
		finishReason = "tool_calls"
	}
	if id == "" {
		id = "chatcmpl-codebuddy"
	}
	if created == 0 {
		created = time.Now().Unix()
	}
	chunk := map[string]any{
		"id":      id,
		"object":  "chat.completion.chunk",
		"created": created,
		"model":   model,
		"choices": []map[string]any{{
			"index":         0,
			"delta":         map[string]any{},
			"finish_reason": finishReason,
		}},
	}
	outBytes, err := json.Marshal(chunk)
	if err != nil {
		return false
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", outBytes)
	if flusher != nil {
		flusher.Flush()
	}
	return true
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

func headersWithSessionKey(h http.Header, body map[string]any) http.Header {
	if ExtractClientSessionKey(h, nil) != "" {
		return h
	}
	key := ExtractClientSessionKey(nil, body)
	if key == "" {
		return h
	}
	cloned := make(http.Header, len(h)+1)
	for k, vals := range h {
		cloned[k] = append([]string(nil), vals...)
	}
	cloned.Set("X-Session-Id", key)
	return cloned
}

// HandleResponses serves POST /v1/responses by translating OpenAI Responses API
// requests to/from CodeBuddy's Chat Completions backend.
func (rt *Runtime) HandleResponses(w http.ResponseWriter, r *http.Request, scope AccountScope) {
	started := time.Now()
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, MaxChatRequestBytes)).Decode(&body); err != nil {
		rt.logErrf("[CodeBuddy] Request rejected | Channel = openai_responses | Status = 400 | Latency = %dms | Error = %v", time.Since(started).Milliseconds(), err)
		writeGatewayError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON body: "+err.Error())
		return
	}
	reqModel := stringVal(body["model"])
	wantStream, _ := body["stream"].(bool)
	chatBody, activeSpec := translateResponsesToChat(body, rt.ConfigSnapshot().ServerToolsActive())
	clientHeaders := headersWithSessionKey(r.Header, body)

	var collected *CollectedCompletion
	var records []ServerToolRecord
	if len(activeSpec) > 0 {
		var lastStatus = http.StatusBadGateway
		var lastErr = ""
		var lastRetryAfter time.Duration
		var err error
		collected, records, err = RunServerToolLoop(r.Context(), chatBody, activeSpec, rt.WebTools(), func(ctx context.Context, roundBody map[string]any) (*CollectedCompletion, error) {
			c, st, em, ra := rt.collectUpstreamCompletion(ctx, roundBody, clientHeaders, scope)
			if c == nil {
				lastStatus = st
				lastErr = em
				lastRetryAfter = ra
				return nil, errors.New(em)
			}
			return c, nil
		})
		if err != nil {
			msg := firstNonEmpty(lastErr, err.Error())
			rt.logGatewayFailure("openai_responses", reqModel, lastStatus, time.Since(started), msg)
			writeGatewayErrorWithRetryAfter(w, lastStatus, "upstream_error", msg, lastRetryAfter)
			return
		}
	} else {
		var status int
		var errMsg string
		var retryAfter time.Duration
		collected, status, errMsg, retryAfter = rt.collectUpstreamCompletion(r.Context(), chatBody, clientHeaders, scope)
		if collected == nil {
			rt.logGatewayFailure("openai_responses", reqModel, status, time.Since(started), errMsg)
			writeGatewayErrorWithRetryAfter(w, status, "upstream_error", errMsg, retryAfter)
			return
		}
	}

	respObj := buildResponsesObject(collected, records)
	ch := "openai_responses"
	if !wantStream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(respObj)
	} else {
		ch = "openai_responses_stream"
		writeResponsesSSE(w, collected, respObj)
	}
	rt.logGatewaySuccess(ch, firstNonEmpty(collected.Model, reqModel), collected.accountName, time.Since(started), collected.PromptTokens, collected.CompletionTokens)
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
		var pendingReasoning strings.Builder
		var lastMsg map[string]any
		for _, raw := range inp {
			item, ok := raw.(map[string]any)
			if !ok {
				continue
			}
			switch stringVal(item["type"]) {
			case "reasoning", "compaction":
				pendingReasoning.WriteString(extractResponsesReasoning(item))
			case "function_call":
				toolCall := map[string]any{
					"id":   firstNonEmpty(stringVal(item["call_id"]), stringVal(item["id"]), "call_"+randomHex(4)),
					"type": "function",
					"function": map[string]any{
						"name":      stringVal(item["name"]),
						"arguments": stringVal(item["arguments"]),
					},
				}
				if lastMsg != nil {
					if calls, ok := lastMsg["tool_calls"].([]any); ok {
						lastMsg["tool_calls"] = append(calls, toolCall)
					} else {
						lastMsg = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{toolCall}}
						msgs = append(msgs, lastMsg)
					}
				} else {
					lastMsg = map[string]any{"role": "assistant", "content": nil, "tool_calls": []any{toolCall}}
					msgs = append(msgs, lastMsg)
				}
				if pendingReasoning.Len() > 0 {
					lastMsg["reasoning"] = stringVal(lastMsg["reasoning"]) + pendingReasoning.String()
					pendingReasoning.Reset()
				}
			case "function_call_output":
				lastMsg = map[string]any{
					"role":         "tool",
					"tool_call_id": stringVal(item["call_id"]),
					"content":      stringifyAnyContent(item["output"]),
				}
				msgs = append(msgs, lastMsg)
			default:
				role := firstNonEmpty(stringVal(item["role"]), "user")
				lastMsg = map[string]any{
					"role":    role,
					"content": convertResponsesInputContent(item["content"]),
				}
				msgs = append(msgs, lastMsg)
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

func extractResponsesReasoning(item map[string]any) string {
	const reasoningPrefix = "cbreason1:"
	if blob := stringVal(item["encrypted_content"]); strings.HasPrefix(blob, reasoningPrefix) {
		return strings.TrimPrefix(blob, reasoningPrefix)
	}
	summary, ok := item["summary"].([]any)
	if !ok {
		return ""
	}
	var out strings.Builder
	for _, entry := range summary {
		switch e := entry.(type) {
		case string:
			out.WriteString(e)
		case map[string]any:
			out.WriteString(stringVal(e["text"]))
		}
	}
	return out.String()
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
			if s, ok := raw.(string); ok && s != "" {
				out = append(out, map[string]any{"type": "text", "text": s})
			}
			continue
		}
		switch stringVal(m["type"]) {
		case "input_text", "output_text", "text":
			if txt := stringVal(m["text"]); txt != "" {
				out = append(out, map[string]any{"type": "text", "text": txt})
			}
		case "input_image":
			if imgURL := stringVal(m["image_url"]); imgURL != "" {
				out = append(out, map[string]any{"type": "image_url", "image_url": map[string]any{"url": imgURL}})
			}
		default:
			out = append(out, m)
		}
	}
	if len(out) == 0 && len(arr) > 0 {
		return ""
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
	started := time.Now()
	var body map[string]any
	if err := json.NewDecoder(io.LimitReader(r.Body, MaxChatRequestBytes)).Decode(&body); err != nil {
		rt.logErrf("[CodeBuddy] Request rejected | Channel = anthropic_messages | Status = 400 | Latency = %dms | Error = %v", time.Since(started).Milliseconds(), err)
		writeAnthropicError(w, http.StatusBadRequest, "invalid_request_error", "invalid JSON body: "+err.Error())
		return
	}
	reqModel := stringVal(body["model"])
	wantStream, _ := body["stream"].(bool)
	chatBody, activeSpec := translateAnthropicToChat(body, rt.ConfigSnapshot().ServerToolsActive())

	var collected *CollectedCompletion
	var records []ServerToolRecord
	if len(activeSpec) > 0 {
		var lastStatus = http.StatusBadGateway
		var lastErr = ""
		var lastRetryAfter time.Duration
		var err error
		collected, records, err = RunServerToolLoop(r.Context(), chatBody, activeSpec, rt.WebTools(), func(ctx context.Context, roundBody map[string]any) (*CollectedCompletion, error) {
			c, st, em, ra := rt.collectUpstreamCompletion(ctx, roundBody, r.Header, scope)
			if c == nil {
				lastStatus = st
				lastErr = em
				lastRetryAfter = ra
				return nil, errors.New(em)
			}
			return c, nil
		})
		if err != nil {
			msg := firstNonEmpty(lastErr, err.Error())
			rt.logGatewayFailure("anthropic_messages", reqModel, lastStatus, time.Since(started), msg)
			writeAnthropicErrorWithRetryAfter(w, lastStatus, "api_error", msg, lastRetryAfter)
			return
		}
	} else {
		var status int
		var errMsg string
		var retryAfter time.Duration
		collected, status, errMsg, retryAfter = rt.collectUpstreamCompletion(r.Context(), chatBody, r.Header, scope)
		if collected == nil {
			rt.logGatewayFailure("anthropic_messages", reqModel, status, time.Since(started), errMsg)
			writeAnthropicErrorWithRetryAfter(w, status, "api_error", errMsg, retryAfter)
			return
		}
	}

	msgObj := buildAnthropicMessage(collected, records)
	ch := "anthropic_messages"
	if !wantStream {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(msgObj)
	} else {
		ch = "anthropic_messages_stream"
		writeAnthropicSSE(w, collected, msgObj)
	}
	rt.logGatewaySuccess(ch, firstNonEmpty(collected.Model, reqModel), collected.accountName, time.Since(started), collected.PromptTokens, collected.CompletionTokens)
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
						if txt := stringVal(block["text"]); txt != "" {
							textParts = append(textParts, map[string]any{"type": "text", "text": txt})
						}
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
