package freekit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"unified2api/internal/hub"
	"unified2api/internal/security"
)

const (
	// ProviderAttributionHeader is stamped on every proxied response path (JSON, SSE, error).
	ProviderAttributionHeader = "X-Freekit-Provider"

	sessionHeaderName = "X-Session-Id"
)

type protocolKind string

const (
	protocolOpenAIChat protocolKind = "openai_chat"
	protocolResponses  protocolKind = "openai_responses"
	protocolAnthropic  protocolKind = "anthropic_messages"
)

type streamCommittedErr struct {
	err error
}

func (e *streamCommittedErr) Error() string { return e.err.Error() }
func (e *streamCommittedErr) Unwrap() error { return e.err }

// MarkStreamCommitted wraps err so DoWithFailover stops retrying once HTTP 200 SSE bytes were flushed.
func MarkStreamCommitted(err error) error {
	if err == nil {
		return nil
	}
	return &streamCommittedErr{err: err}
}

type prefetchedStream struct {
	first StreamDelta
	sent  bool
	inner UpstreamStream
}

func (p *prefetchedStream) Next() (StreamDelta, error) {
	if !p.sent {
		p.sent = true
		return p.first, nil
	}
	return p.inner.Next()
}

func (p *prefetchedStream) Close() error {
	if p.inner != nil {
		return p.inner.Close()
	}
	return nil
}

func (rt *Runtime) buildGatewayHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v1/models", rt.handleGatewayModels)
	mux.HandleFunc("POST /v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		rt.handleGatewayInference(w, r, protocolOpenAIChat)
	})
	mux.HandleFunc("POST /v1/responses", func(w http.ResponseWriter, r *http.Request) {
		rt.handleGatewayInference(w, r, protocolResponses)
	})
	mux.HandleFunc("POST /v1/messages", func(w http.ResponseWriter, r *http.Request) {
		rt.handleGatewayInference(w, r, protocolAnthropic)
	})
	mux.HandleFunc("POST /v1/embeddings", rt.handleGatewayEmbeddings)
	mux.HandleFunc("POST /v1/rerank", rt.handleGatewayRerank)
	return mux
}

// GatewayHandler returns the provider's HTTP handler for /v1/* gateway endpoints.
func (rt *Runtime) GatewayHandler() http.Handler {
	return rt.gatewayHandler
}

func (rt *Runtime) handleGatewayModels(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(ProviderAttributionHeader, rt.spec.ID)
	scope, hasScope := scopeFromContext(r.Context(), rt.spec.ID)
	models := rt.Models(scope, hasScope)
	data := make([]map[string]any, 0, len(models))
	for _, m := range models {
		item := map[string]any{
			"id":       m.ID,
			"object":   "model",
			"owned_by": m.OwnedBy,
			"provider": rt.spec.ID,
		}
		if m.Name != "" {
			item["name"] = m.Name
		}
		for k, v := range m.Raw {
			if _, exists := item[k]; !exists {
				item[k] = v
			}
		}
		data = append(data, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"object": "list",
		"data":   data,
	})
}

func (rt *Runtime) handleGatewayInference(w http.ResponseWriter, r *http.Request, proto protocolKind) {
	w.Header().Set(ProviderAttributionHeader, rt.spec.ID)

	body, ok := rt.readLimitedRequestBody(w, r, rt.MaxBodyBytes(), proto, string(proto))
	if !ok {
		return
	}

	req, err := decodeProtocolRequest(body, proto)
	if err != nil {
		status := http.StatusBadRequest
		errType := "invalid_request_error"
		code := "invalid_request"
		if pe, isPE := AsProtocolError(err); isPE {
			status = pe.StatusCode
			if pe.Type != "" {
				errType = pe.Type
			}
			if pe.Code != "" {
				code = pe.Code
			}
		}
		rt.logRejectedRequest(string(proto), extractModelHint(body), status, err.Error(), fmt.Sprintf("[FreeKit/%s] rejected request: invalid %s payload (%s)", rt.spec.ID, proto, code))
		writeProtocolError(w, proto, status, errType, code, err.Error(), 0)
		return
	}

	cfg := rt.Config()
	resolvedModel, modifier, modelErr := rt.resolveRequestModel(req.Model, cfg)
	if modelErr != nil {
		status, code := rejectedProtocolStatus(modelErr, http.StatusBadRequest, "model_not_allowed")
		rt.logRejectedRequest(string(proto), req.Model, status, modelErr.Error(), fmt.Sprintf("[FreeKit/%s] rejected request: model resolution failed (%s)", rt.spec.ID, code))
		writeProtocolError(w, proto, status, "invalid_request_error", code, modelErr.Error(), 0)
		return
	}
	req.Model = resolvedModel
	if modifier != nil {
		modifier(req)
	}

	scope, hasScope := scopeFromContext(r.Context(), rt.spec.ID)
	// Consume X-Session-Id strictly locally for affinity; never forward upstream.
	sessionID := strings.TrimSpace(r.Header.Get(sessionHeaderName))

	started := time.Now()
	var committed bool
	var usedUsage *UsageInfo

	hops, _, _, retryAfter, callErr := rt.DoWithFailover(
		r.Context(),
		req.Model,
		sessionID,
		scope,
		hasScope,
		string(proto),
		func(ctx context.Context, client *http.Client, baseURL string, key KeyConfig) (*UsageInfo, error) {
			reqCopy := cloneChatRequest(req)
			res, err := rt.executor.Send(ctx, client, baseURL, key, reqCopy)
			if err != nil {
				return nil, err
			}
			if req.Stream && res.Stream != nil {
				defer res.Stream.Close()
				firstDelta, firstErr := res.Stream.Next()
				if firstErr != nil {
					if errors.Is(firstErr, io.EOF) {
						return nil, &UpstreamCallError{
							Classified: ClassifiedError{Class: ErrClassUnavailable, StatusCode: http.StatusBadGateway, Retryable: true, PenalizeKey: true, Message: "upstream closed stream before first event"},
							Sanitized:  &SanitizedError{StatusCode: http.StatusBadGateway, Class: ErrClassUnavailable, Code: "empty_stream", Message: "upstream closed stream before first event"},
						}
					}
					return nil, firstErr
				}
				if firstDelta.Error != nil {
					return nil, firstDelta.Error
				}
				committed = true
				u, streamErr := writeProtocolStream(w, proto, &prefetchedStream{first: firstDelta, inner: res.Stream}, req.Model)
				usedUsage = u
				if streamErr != nil {
					return u, MarkStreamCommitted(streamErr)
				}
				return u, nil
			}
			if res.Stream != nil {
				defer res.Stream.Close()
				collected, err := CollectStreamToResponse(res.Stream, req.Model)
				if err != nil {
					return nil, err
				}
				res.Response = collected
			}
			if res.Response == nil {
				return nil, &UpstreamCallError{
					Classified: ClassifiedError{Class: ErrClassUnavailable, StatusCode: http.StatusBadGateway, Retryable: true, PenalizeKey: true, Message: "empty upstream response"},
					Sanitized:  &SanitizedError{StatusCode: http.StatusBadGateway, Class: ErrClassUnavailable, Message: "empty upstream response"},
				}
			}
			committed = true
			usedUsage = &res.Response.Usage
			writeProtocolResponse(w, proto, res.Response, req.Model)
			return usedUsage, nil
		},
	)

	latencyMS := time.Since(started).Milliseconds()
	if callErr == nil {
		rt.recordTraffic(true, max(0, hops-1), latencyMS, usedUsage)
		return
	}

	if committed {
		rt.recordTraffic(false, max(0, hops-1), latencyMS, usedUsage)
		return
	}

	if errors.Is(callErr, context.Canceled) {
		writeProtocolError(w, proto, 499, "request_canceled", "client_canceled", "client canceled request", 0)
		return
	}
	if errors.Is(callErr, context.DeadlineExceeded) {
		writeProtocolError(w, proto, http.StatusGatewayTimeout, "timeout_error", "request_timeout", "request deadline exceeded", 0)
		return
	}

	rt.recordTraffic(false, max(0, hops-1), latencyMS, nil)

	var pe *ProtocolError
	if errors.As(callErr, &pe) {
		writeProtocolError(w, proto, pe.StatusCode, pe.Type, pe.Code, pe.Message, retryAfter)
		return
	}
	var se *SanitizedError
	if errors.As(callErr, &se) {
		writeProtocolError(w, proto, se.StatusCode, mapSanitizedErrorType(se.Class), se.Code, se.Message, minPositiveDuration(retryAfter, se.RetryAfter))
		return
	}
	var uce *UpstreamCallError
	if errors.As(callErr, &uce) && uce.Sanitized != nil {
		writeProtocolError(w, proto, uce.Sanitized.StatusCode, mapSanitizedErrorType(uce.Sanitized.Class), uce.Sanitized.Code, uce.Sanitized.Message, minPositiveDuration(retryAfter, uce.Sanitized.RetryAfter))
		return
	}

	msg := SanitizeLogText(callErr.Error(), rt.redactor)
	writeProtocolError(w, proto, http.StatusBadGateway, "api_error", "upstream_error", msg, retryAfter)
}

// DoWithFailover runs fn across eligible keys in KeyPool respecting ProviderKeyScope,
// X-Session-Id local SHA-256 affinity, MaxAttemptsPerRequest=8, RetryAfterMaxSec cumulative bound,
// non-blocking AcquireSlot, ProxyManager sticky/rotate/override handling, and context.Canceled safety.
func (rt *Runtime) DoWithFailover(
	ctx context.Context,
	model string,
	sessionID string,
	scope hub.ProviderKeyScope,
	hasScope bool,
	protocol string,
	fn func(ctx context.Context, client *http.Client, baseURL string, key KeyConfig) (*UsageInfo, error),
) (hops int, lastKeyName string, lastQuotaGroup string, retryAfter time.Duration, err error) {
	cfg := rt.Config()
	scopeMode := strings.ToLower(strings.TrimSpace(scope.Mode))
	scopeEnforced := false
	var resolvedIDs []string

	if hasScope && scopeMode != "" && scopeMode != "all" {
		if scopeMode != "accounts" {
			rt.logRejectedRequest(protocol, model, http.StatusForbidden, "unsupported provider key scope mode", fmt.Sprintf("[FreeKit/%s] rejected request: invalid key scope", rt.spec.ID))
			return 0, "", "", 0, &ProtocolError{
				StatusCode: http.StatusForbidden,
				Type:       "permission_error",
				Code:       "invalid_scope",
				Message:    "unsupported provider key scope mode",
			}
		}
		scopeEnforced = true
		resolvedIDs = resolveScopedKeyIDs(cfg.Keys, scope.Accounts)
		if len(resolvedIDs) == 0 {
			rt.logRejectedRequest(protocol, model, http.StatusForbidden, "no configured keys match API key scope", fmt.Sprintf("[FreeKit/%s] rejected request: insufficient key scope", rt.spec.ID))
			return 0, "", "", 0, &ProtocolError{
				StatusCode: http.StatusForbidden,
				Type:       "permission_error",
				Code:       "insufficient_scope",
				Message:    "no configured keys match API key scope",
			}
		}
	}

	acquireOpts := AcquireOptions{
		Model:         model,
		SessionID:     sessionID,
		AllowedKeyIDs: resolvedIDs,
		ScopeEnforced: scopeEnforced,
	}
	poolSize := rt.pool.PoolSizeScoped(resolvedIDs, scopeEnforced)
	if poolSize == 0 {
		rt.logRejectedRequest(protocol, model, http.StatusServiceUnavailable, "no enabled upstream keys configured", fmt.Sprintf("[FreeKit/%s] rejected request: no enabled keys available", rt.spec.ID))
		return 0, "", "", 0, &ProtocolError{
			StatusCode: http.StatusServiceUnavailable,
			Type:       "service_unavailable_error",
			Code:       "no_keys",
			Message:    "no enabled upstream keys configured",
		}
	}
	maxAttempts := max(MaxAttemptsPerRequest, min(poolSize, 24))

	sessionHash := SessionHash(sessionID)
	maxWait := rt.retryAfterMaxCap()
	callCtx := withRetryAfterMaxCap(ctx, maxWait)

	loopStart := time.Now()
	var trace []string
	var lastErr error
	var lastStatus int
	var allBusy bool
	excluded := make(map[string]bool, min(poolSize, maxAttempts))

	for attempt := 0; attempt < maxAttempts; attempt++ {
		if ctx.Err() != nil {
			errKind := context.Canceled
			status := 499
			detail := fmt.Sprintf("[FreeKit/%s] client canceled", rt.spec.ID)
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				errKind = context.DeadlineExceeded
				status = http.StatusGatewayTimeout
				detail = fmt.Sprintf("[FreeKit/%s] request deadline exceeded", rt.spec.ID)
			}
			rt.logs.Append(LogEntry{
				ProviderID: rt.spec.ID,
				Protocol:   protocol,
				Model:      model,
				Status:     status,
				LatencyMS:  time.Since(loopStart).Milliseconds(),
				Hops:       hops,
				KeyName:    lastKeyName,
				QuotaGroup: lastQuotaGroup,
				Detail:     detail,
				Trace:      trace,
			})
			return hops, lastKeyName, lastQuotaGroup, 0, errKind
		}

		cand, found, wait := rt.pool.AcquireNext(acquireOpts, excluded)
		if !found {
			if attempt == 0 && len(excluded) == 0 && wait > 0 {
				rt.logRejectedRequest(protocol, model, http.StatusTooManyRequests, "all eligible keys are currently capped or cooling down", fmt.Sprintf("[FreeKit/%s] rejected request: all eligible keys on cooldown (retry_after=%ds)", rt.spec.ID, max(1, int(wait.Seconds()))))
				return 0, "", "", wait, &SanitizedError{
					StatusCode: http.StatusTooManyRequests,
					Class:      ErrClassRateLimited,
					Code:       "rate_limit_exceeded",
					Message:    "all eligible keys are currently capped or cooling down",
					RetryAfter: wait,
				}
			}
			if wait > 0 {
				retryAfter = minPositiveDuration(retryAfter, wait)
			}
			break
		}
		excluded[cand.ID] = true

		release, ok := rt.pool.AcquireSlotWithRollback(cand.ID, model)
		if !ok {
			allBusy = true
			continue
		}
		allBusy = false
		hops++
		lastKeyName = cand.Name
		if lastKeyName == "" {
			lastKeyName = cand.ID
		}
		lastQuotaGroup = cand.EffectiveQuotaGroup()

		stickyKey := sessionHash
		if stickyKey == "" && cfg.ProxyMode == ProxyModeSticky {
			stickyKey = "key:" + cand.ID
		}
		client, proxyID, pErr := rt.proxyClient(ctx, cfg.ProxyMode, cand.ProxyID, stickyKey)
		if pErr != nil {
			release(false)
			if strings.TrimSpace(cand.ProxyID) != "" {
				rt.pool.MarkKeyCooldown(cand.ID, 60*time.Second, "pinned proxy unavailable")
			}
			trace = append(trace, fmt.Sprintf("hop %d key=%s proxy_error=%s", hops, lastKeyName, pErr.Error()))
			lastStatus = http.StatusBadGateway
			lastErr = &SanitizedError{
				StatusCode: http.StatusBadGateway,
				Class:      ErrClassNetwork,
				Code:       "proxy_unavailable",
				Message:    SanitizeLogText(pErr.Error(), rt.redactor),
			}
			continue
		}

		attemptStart := time.Now()
		_, callErr := fn(callCtx, client, cfg.BaseURL, cand)
		if callErr == nil {
			release(true)
			if proxyID != "" && rt.sharedHub != nil && rt.sharedHub.ProxyManager() != nil {
				rt.sharedHub.ProxyManager().ReportSuccess(proxyID)
			}
			rt.pool.RecordSuccess(cand.ID, model)
			rt.recordKeySuccess(cand.ID)
			trace = append(trace, fmt.Sprintf("hop %d key=%s ok (%dms)", hops, lastKeyName, time.Since(attemptStart).Milliseconds()))
			rt.logs.Append(LogEntry{
				ProviderID: rt.spec.ID,
				Protocol:   protocol,
				Model:      model,
				Status:     http.StatusOK,
				LatencyMS:  time.Since(loopStart).Milliseconds(),
				Hops:       hops,
				KeyName:    lastKeyName,
				QuotaGroup: lastQuotaGroup,
				Detail:     fmt.Sprintf("[FreeKit/%s] request ok (hops=%d)", rt.spec.ID, hops),
				Trace:      trace,
			})
			return hops, lastKeyName, lastQuotaGroup, 0, nil
		}

		release(true)

		// Committed mid-stream errors cannot retry or touch headers.
		var committedErr *streamCommittedErr
		if errors.As(callErr, &committedErr) {
			trace = append(trace, fmt.Sprintf("hop %d key=%s mid_stream_error=%s", hops, lastKeyName, committedErr.Error()))
			rt.logs.Append(LogEntry{
				ProviderID: rt.spec.ID,
				Protocol:   protocol,
				Model:      model,
				Status:     http.StatusBadGateway,
				LatencyMS:  time.Since(loopStart).Milliseconds(),
				Hops:       hops,
				KeyName:    lastKeyName,
				QuotaGroup: lastQuotaGroup,
				Error:      committedErr.Error(),
				Detail:     fmt.Sprintf("[FreeKit/%s] stream terminated mid-response", rt.spec.ID),
				Trace:      trace,
			})
			return hops, lastKeyName, lastQuotaGroup, 0, committedErr
		}

		// Client cancellation or request deadline NEVER penalizes keys or proxies.
		if errors.Is(callErr, context.Canceled) || errors.Is(ctx.Err(), context.Canceled) ||
			errors.Is(callErr, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
			errKind := context.Canceled
			status := 499
			traceMsg := fmt.Sprintf("hop %d key=%s canceled", hops, lastKeyName)
			detail := fmt.Sprintf("[FreeKit/%s] client canceled", rt.spec.ID)
			if errors.Is(callErr, context.DeadlineExceeded) || errors.Is(ctx.Err(), context.DeadlineExceeded) {
				errKind = context.DeadlineExceeded
				status = http.StatusGatewayTimeout
				traceMsg = fmt.Sprintf("hop %d key=%s deadline_exceeded", hops, lastKeyName)
				detail = fmt.Sprintf("[FreeKit/%s] request deadline exceeded", rt.spec.ID)
			}
			trace = append(trace, traceMsg)
			rt.logs.Append(LogEntry{
				ProviderID: rt.spec.ID,
				Protocol:   protocol,
				Model:      model,
				Status:     status,
				LatencyMS:  time.Since(loopStart).Milliseconds(),
				Hops:       hops,
				KeyName:    lastKeyName,
				QuotaGroup: lastQuotaGroup,
				Detail:     detail,
				Trace:      trace,
			})
			return hops, lastKeyName, lastQuotaGroup, 0, errKind
		}

		ce, se := unwrapUpstreamError(callErr, rt.redactor)
		if proxyID != "" && ce.Class == ErrClassNetwork && rt.sharedHub != nil && rt.sharedHub.ProxyManager() != nil {
			rt.sharedHub.ProxyManager().ReportFailure(proxyID, stickyKey, ce.Message)
		}
		if ce.PenalizeKey {
			rt.pool.RecordFailure(cand.ID, model, ce)
			rt.recordKeyFailure(cand.ID, ce)
		}

		lastStatus = se.StatusCode
		lastErr = se
		retryAfter = minPositiveDuration(retryAfter, ce.RetryAfter)
		trace = append(trace, fmt.Sprintf("hop %d key=%s status=%d class=%s", hops, lastKeyName, se.StatusCode, se.Class))

		if !ce.Retryable {
			break
		}
		if time.Since(loopStart) > maxWait {
			trace = append(trace, fmt.Sprintf("retry elapsed budget exceeded (%s > %s)", time.Since(loopStart), maxWait))
			break
		}
	}

	if lastErr == nil && allBusy {
		wait := rt.pool.AllCappedRetryAfter(model, resolvedIDs, scopeEnforced)
		if wait <= 0 {
			wait = time.Second
		}
		retryAfter = wait
		lastStatus = http.StatusTooManyRequests
		lastErr = &SanitizedError{
			StatusCode: http.StatusTooManyRequests,
			Class:      ErrClassRateLimited,
			Code:       "rate_limit_exceeded",
			Message:    "all keys are currently busy or rate limited",
			RetryAfter: wait,
		}
	}

	if lastErr == nil {
		lastStatus = http.StatusServiceUnavailable
		lastErr = &SanitizedError{
			StatusCode: http.StatusServiceUnavailable,
			Class:      ErrClassUnavailable,
			Code:       "upstream_unavailable",
			Message:    "no upstream key succeeded",
		}
	}

	errText := SanitizeLogText(lastErr.Error(), rt.redactor)
	rt.logs.Append(LogEntry{
		ProviderID: rt.spec.ID,
		Protocol:   protocol,
		Model:      model,
		Status:     lastStatus,
		LatencyMS:  time.Since(loopStart).Milliseconds(),
		Hops:       hops,
		KeyName:    lastKeyName,
		QuotaGroup: lastQuotaGroup,
		Error:      errText,
		Detail:     fmt.Sprintf("[FreeKit/%s] request failed (status=%d hops=%d)", rt.spec.ID, lastStatus, hops),
		Trace:      trace,
	})
	return hops, lastKeyName, lastQuotaGroup, retryAfter, lastErr
}

func (rt *Runtime) resolveRequestModel(rawModel string, cfg ProviderConfig) (string, func(*ChatRequest), error) {
	trimmed := strings.TrimSpace(rawModel)
	if trimmed == "" {
		return "", nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "missing_model", Message: "model is required"}
	}

	var modifier func(*ChatRequest)
	candidate := trimmed
	if rt.opts.NormalizeModelHook != nil {
		norm, mod, err := rt.opts.NormalizeModelHook(candidate, cfg)
		if err != nil {
			return "", nil, err
		}
		if norm != "" {
			candidate = norm
		}
		modifier = mod
	}

	// First try full CatalogStore resolution (prefix + alias + visibility).
	if resolved, ok := rt.catalog.ResolveModel(candidate, cfg); ok {
		return resolved, modifier, nil
	}

	// Strip explicit <provider>/ prefix and resolve aliases for unlisted models
	// while still enforcing FreeOnly / HiddenModels / ExposedModels policy!
	explicit := false
	req := candidate
	if stripped, ok := strings.CutPrefix(req, rt.spec.ID+"/"); ok {
		req = strings.TrimSpace(stripped)
		explicit = true
		if req == "" {
			return "", nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "invalid_model", Message: "model is required"}
		}
	}
	target := req
	if !explicit && len(cfg.Aliases) > 0 {
		if mapped, ok := cfg.Aliases[req]; ok && strings.TrimSpace(mapped) != "" {
			target = strings.TrimSpace(mapped)
		}
	}
	if rt.opts.NormalizeModelHook != nil && target != candidate {
		if norm, mod, err := rt.opts.NormalizeModelHook(target, cfg); err == nil && norm != "" {
			target = norm
			if modifier == nil {
				modifier = mod
			}
		}
	}

	// Check known catalog entry visibility (blocks hidden / paid / non-exposed catalog models).
	if entry, known := rt.catalog.Lookup(target); known {
		if !isModelVisible(entry, cfg) {
			return "", nil, &ProtocolError{
				StatusCode: http.StatusForbidden,
				Type:       "permission_error",
				Code:       "model_not_allowed",
				Message:    fmt.Sprintf("model %q is blocked by provider policy", target),
			}
		}
		return entry.ID, modifier, nil
	}

	if slices.Contains(cfg.HiddenModels, target) {
		return "", nil, &ProtocolError{
			StatusCode: http.StatusForbidden,
			Type:       "permission_error",
			Code:       "model_hidden",
			Message:    fmt.Sprintf("model %q is hidden", target),
		}
	}
	if len(cfg.ExposedModels) > 0 && !slices.Contains(cfg.ExposedModels, target) {
		return "", nil, &ProtocolError{
			StatusCode: http.StatusForbidden,
			Type:       "permission_error",
			Code:       "model_not_exposed",
			Message:    fmt.Sprintf("model %q is not in exposed_models", target),
		}
	}
	if cfg.FreeOnly && rt.spec.ID == ProviderOpenRouter && !strings.HasSuffix(target, ":free") && target != "openrouter/free" {
		return "", nil, &ProtocolError{
			StatusCode: http.StatusForbidden,
			Type:       "permission_error",
			Code:       "free_only_policy",
			Message:    fmt.Sprintf("paid model %q is blocked while free_only is enabled", target),
		}
	}
	return target, modifier, nil
}

func unwrapUpstreamError(err error, redactor *security.Redactor) (ClassifiedError, *SanitizedError) {
	var uce *UpstreamCallError
	if errors.As(err, &uce) {
		ce := uce.Classified
		ce.Code = SanitizeLogText(ce.Code, redactor)
		ce.Message = SanitizeLogText(ce.Message, redactor)
		se := uce.Sanitized
		if se == nil {
			se = sanitizeClassifiedError(ce, ce.StatusCode, redactor)
		} else {
			copied := *se
			copied.Code = SanitizeLogText(copied.Code, redactor)
			copied.Message = SanitizeLogText(copied.Message, redactor)
			se = &copied
		}
		return ce, se
	}
	var se *SanitizedError
	if errors.As(err, &se) {
		ce := ClassifiedError{
			Class:       se.Class,
			StatusCode:  se.StatusCode,
			Retryable:   se.StatusCode == http.StatusTooManyRequests || se.StatusCode == http.StatusPaymentRequired || se.StatusCode >= 500 || se.StatusCode == 401 || se.StatusCode == 403,
			PenalizeKey: se.StatusCode == http.StatusTooManyRequests || se.StatusCode == http.StatusPaymentRequired || se.StatusCode >= 500 || se.StatusCode == 401 || se.StatusCode == 403,
			RetryAfter:  se.RetryAfter,
			Code:        se.Code,
			Message:     se.Message,
		}
		if se.Classification != nil {
			ce.Retryable = se.Classification.Retryable
			ce.PenalizeKey = se.Classification.PenalizeKey
			ce.ModelScoped = se.Classification.ModelScoped
			ce.DailyQuota = se.Classification.DailyQuota
		}
		return ce, se
	}
	ce := ClassifyTransportError(err)
	return ce, sanitizeClassifiedError(ce, http.StatusBadGateway, redactor)
}

func scopeFromContext(ctx context.Context, providerID string) (hub.ProviderKeyScope, bool) {
	rec, ok := hub.GatewayAPIKeyFromContext(ctx)
	if !ok {
		return hub.ProviderKeyScope{}, false
	}
	ps, has := rec.ProviderScopes[hub.ProviderID(providerID)]
	return ps, has
}

func (rt *Runtime) logRejectedRequest(protocol, model string, status int, errMsg, detail string) {
	if rt == nil || rt.logs == nil {
		return
	}
	rt.logs.Append(LogEntry{
		ProviderID: rt.spec.ID,
		Protocol:   protocol,
		Model:      strings.TrimSpace(model),
		Status:     status,
		Error:      SanitizeLogText(errMsg, rt.redactor),
		Detail:     detail,
	})
}

func rejectedProtocolStatus(err error, defaultStatus int, defaultCode string) (int, string) {
	if pe, isPE := AsProtocolError(err); isPE {
		status := defaultStatus
		if pe.StatusCode > 0 {
			status = pe.StatusCode
		}
		code := defaultCode
		if pe.Code != "" {
			code = pe.Code
		}
		return status, code
	}
	return defaultStatus, defaultCode
}

func extractModelHint(body []byte) string {
	var hint struct {
		Model string `json:"model"`
	}
	if json.Unmarshal(body, &hint) == nil {
		return strings.TrimSpace(hint.Model)
	}
	return ""
}

func (rt *Runtime) readLimitedRequestBody(w http.ResponseWriter, r *http.Request, limit int64, proto protocolKind, logProtocol string) ([]byte, bool) {
	if r.Body == nil {
		rt.logRejectedRequest(logProtocol, "", http.StatusBadRequest, "request body is required", fmt.Sprintf("[FreeKit/%s] rejected request: empty request body", rt.spec.ID))
		writeProtocolError(w, proto, http.StatusBadRequest, "invalid_request_error", "empty_body", "request body is required", 0)
		return nil, false
	}
	if limit <= 0 {
		limit = DefaultMaxBodyBytes
	}
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, limit))
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			rt.logRejectedRequest(logProtocol, "", http.StatusRequestEntityTooLarge, "request body exceeds limit", fmt.Sprintf("[FreeKit/%s] rejected request: request body exceeds limit", rt.spec.ID))
			writeProtocolError(w, proto, http.StatusRequestEntityTooLarge, "invalid_request_error", "request_too_large", "request body exceeds limit", 0)
			return nil, false
		}
		rt.logRejectedRequest(logProtocol, "", http.StatusBadRequest, "failed to read request body", fmt.Sprintf("[FreeKit/%s] rejected request: invalid request body", rt.spec.ID))
		writeProtocolError(w, proto, http.StatusBadRequest, "invalid_request_error", "invalid_body", "failed to read request body", 0)
		return nil, false
	}
	return data, true
}

func decodeProtocolRequest(body []byte, proto protocolKind) (*ChatRequest, error) {
	var (
		req *ChatRequest
		err error
	)
	switch proto {
	case protocolAnthropic:
		req, err = DecodeAnthropicRequest(body)
	case protocolResponses:
		req, err = DecodeResponsesRequest(body)
	default:
		req, err = DecodeOpenAIChatRequest(body)
	}
	if err != nil || req == nil {
		return req, err
	}
	TruncateToolMessages(req.Messages, DefaultToolOutputLimit)
	return req, nil
}

func writeProtocolResponse(w http.ResponseWriter, proto protocolKind, resp *ChatResponse, model string) {
	switch proto {
	case protocolAnthropic:
		WriteAnthropicResponse(w, resp, model)
	case protocolResponses:
		WriteResponsesResponse(w, resp, model)
	default:
		WriteOpenAIChatResponse(w, resp, model)
	}
}

func writeProtocolStream(w http.ResponseWriter, proto protocolKind, stream UpstreamStream, model string) (*UsageInfo, error) {
	switch proto {
	case protocolAnthropic:
		return WriteAnthropicStream(w, stream, model)
	case protocolResponses:
		return WriteResponsesStream(w, stream, model)
	default:
		return WriteOpenAIChatStream(w, stream, model)
	}
}

func writeProtocolError(w http.ResponseWriter, proto protocolKind, status int, errType, code, message string, retryAfter time.Duration) {
	if status < 400 {
		status = http.StatusBadGateway
	}
	if status == http.StatusTooManyRequests || retryAfter > 0 {
		secs := int(math.Ceil(retryAfter.Seconds()))
		if secs < 1 && status == http.StatusTooManyRequests {
			secs = 1
		}
		if secs > 0 {
			w.Header().Set("Retry-After", strconv.Itoa(secs))
		}
	}
	switch proto {
	case protocolAnthropic:
		WriteAnthropicError(w, status, errType, message)
	case protocolResponses:
		WriteResponsesError(w, status, errType, code, message)
	default:
		WriteResponsesError(w, status, errType, code, message)
	}
}

func mapSanitizedErrorType(class ErrorClass) string {
	switch class {
	case ErrClassAuth:
		return "authentication_error"
	case ErrClassForbidden:
		return "permission_error"
	case ErrClassRateLimited, ErrClassQuotaExhausted:
		return "rate_limit_error"
	case ErrClassBadRequest, ErrClassPayloadTooLarge:
		return "invalid_request_error"
	case ErrClassUnavailable, ErrClassModelCapacity, ErrClassNetwork:
		return "api_error"
	default:
		return "api_error"
	}
}

func cloneChatRequest(req *ChatRequest) *ChatRequest {
	if req == nil {
		return nil
	}
	cp := *req
	cp.Messages = slices.Clone(req.Messages)
	cp.Stop = slices.Clone(req.Stop)
	cp.Tools = slices.Clone(req.Tools)
	cp.ToolChoice = slices.Clone(req.ToolChoice)
	cp.ResponseFormat = slices.Clone(req.ResponseFormat)
	if req.Extra != nil {
		cp.Extra = make(map[string]json.RawMessage, len(req.Extra))
		for k, v := range req.Extra {
			cp.Extra[k] = slices.Clone(v)
		}
	}
	return &cp
}
