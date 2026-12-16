package freekit

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// taskRequestModel lets serveTaskRequest resolve and rewrite the model field
// without knowing the concrete embeddings/rerank payload type.
type taskRequestModel interface {
	TaskModel() string
	SetTaskModel(model string)
}

// handleGatewayEmbeddings serves POST /v1/embeddings for providers whose
// executor implements EmbeddingsExecutor; everyone else gets a clean 501.
func (rt *Runtime) handleGatewayEmbeddings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(ProviderAttributionHeader, rt.spec.ID)
	exec, ok := rt.executor.(EmbeddingsExecutor)
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "embeddings_not_supported", "provider does not support embeddings")
		return
	}
	serveTaskRequest(rt, w, r, TaskEmbedding, DecodeEmbeddingsRequest,
		func(ctx context.Context, client *http.Client, baseURL string, key KeyConfig, req *EmbeddingsRequest) (*EmbeddingsResponse, *UsageInfo, error) {
			resp, err := exec.Embeddings(ctx, client, baseURL, key, req)
			if err != nil {
				return nil, nil, err
			}
			if resp == nil || len(resp.Data) == 0 {
				return nil, nil, emptyTaskResponseError()
			}
			return resp, &resp.Usage, nil
		})
}

// handleGatewayRerank serves POST /v1/rerank for providers whose executor
// implements RerankExecutor; everyone else gets a clean 501.
func (rt *Runtime) handleGatewayRerank(w http.ResponseWriter, r *http.Request) {
	w.Header().Set(ProviderAttributionHeader, rt.spec.ID)
	exec, ok := rt.executor.(RerankExecutor)
	if !ok {
		writeJSONError(w, http.StatusNotImplemented, "rerank_not_supported", "provider does not support rerank")
		return
	}
	serveTaskRequest(rt, w, r, TaskRerank, DecodeRerankRequest,
		func(ctx context.Context, client *http.Client, baseURL string, key KeyConfig, req *RerankRequest) (*RerankResponse, *UsageInfo, error) {
			resp, err := exec.Rerank(ctx, client, baseURL, key, req)
			if err != nil {
				return nil, nil, err
			}
			if resp == nil || len(resp.Results) == 0 {
				return nil, nil, emptyTaskResponseError()
			}
			return resp, &resp.Usage, nil
		})
}

// serveTaskRequest is the shared embeddings/rerank pipeline: bounded body read,
// request decode, model resolution against the catalog, key failover, traffic
// accounting, and sanitized error mapping.
func serveTaskRequest[Req taskRequestModel, Res any](
	rt *Runtime,
	w http.ResponseWriter,
	r *http.Request,
	task string,
	decode func([]byte) (Req, error),
	call func(context.Context, *http.Client, string, KeyConfig, Req) (Res, *UsageInfo, error),
) {
	body, ok := rt.readLimitedRequestBody(w, r, rt.MaxBodyBytes(), protocolOpenAIChat, task)
	if !ok {
		return
	}
	req, err := decode(body)
	if err != nil {
		status, code := rejectedProtocolStatus(err, http.StatusBadRequest, "invalid_json")
		rt.logRejectedRequest(task, extractModelHint(body), status, err.Error(), fmt.Sprintf("[FreeKit/%s] rejected request: invalid %s payload (%s)", rt.spec.ID, task, code))
		rt.writeTaskCallError(w, err, 0)
		return
	}

	// resolveRequestModel also returns a chat-only payload modifier; task
	// payloads carry no thinking/max_tokens knobs, so it is intentionally dropped.
	resolved, _, modelErr := rt.resolveRequestModel(req.TaskModel(), rt.Config())
	if modelErr != nil {
		status, code := rejectedProtocolStatus(modelErr, http.StatusBadRequest, "invalid_model")
		rt.logRejectedRequest(task, req.TaskModel(), status, modelErr.Error(), fmt.Sprintf("[FreeKit/%s] rejected request: model resolution failed (%s)", rt.spec.ID, code))
		rt.writeTaskCallError(w, modelErr, 0)
		return
	}
	req.SetTaskModel(resolved)

	scope, hasScope := scopeFromContext(r.Context(), rt.spec.ID)
	// Consume X-Session-Id strictly locally for key affinity; never forward upstream.
	sessionID := strings.TrimSpace(r.Header.Get(sessionHeaderName))

	started := time.Now()
	var usedUsage *UsageInfo
	_, _, _, retryAfter, callErr := rt.DoWithFailover(
		r.Context(),
		resolved,
		sessionID,
		scope,
		hasScope,
		task,
		func(ctx context.Context, client *http.Client, baseURL string, key KeyConfig) (*UsageInfo, error) {
			res, usage, err := call(ctx, client, baseURL, key, req)
			if err != nil {
				return nil, err
			}
			usedUsage = usage
			writeJSON(w, http.StatusOK, res)
			return usage, nil
		},
	)

	latencyMS := time.Since(started).Milliseconds()
	if callErr != nil {
		rt.recordTraffic(false, 0, latencyMS, nil)
		rt.writeTaskCallError(w, callErr, retryAfter)
		return
	}
	rt.recordTraffic(true, 0, latencyMS, usedUsage)
}

func emptyTaskResponseError() error {
	ce := ClassifiedError{
		Class:       ErrClassUnavailable,
		StatusCode:  http.StatusBadGateway,
		Retryable:   true,
		PenalizeKey: true,
		Message:     "empty upstream response",
	}
	return &UpstreamCallError{
		Classified: ce,
		Sanitized:  &SanitizedError{StatusCode: http.StatusBadGateway, Class: ce.Class, Code: "empty_response", Message: ce.Message},
	}
}

// writeTaskCallError renders task failures with the OpenAI error envelope,
// reusing the same classification mapping as chat inference.
func (rt *Runtime) writeTaskCallError(w http.ResponseWriter, callErr error, retryAfter time.Duration) {
	if errors.Is(callErr, context.Canceled) {
		writeProtocolError(w, protocolOpenAIChat, 499, "request_canceled", "client_canceled", "client canceled request", 0)
		return
	}
	var pe *ProtocolError
	if errors.As(callErr, &pe) {
		writeProtocolError(w, protocolOpenAIChat, pe.StatusCode, pe.Type, pe.Code, pe.Message, retryAfter)
		return
	}
	var se *SanitizedError
	if errors.As(callErr, &se) {
		writeProtocolError(w, protocolOpenAIChat, se.StatusCode, mapSanitizedErrorType(se.Class), se.Code, se.Message, minPositiveDuration(retryAfter, se.RetryAfter))
		return
	}
	var uce *UpstreamCallError
	if errors.As(callErr, &uce) && uce.Sanitized != nil {
		writeProtocolError(w, protocolOpenAIChat, uce.Sanitized.StatusCode, mapSanitizedErrorType(uce.Sanitized.Class), uce.Sanitized.Code, uce.Sanitized.Message, minPositiveDuration(retryAfter, uce.Sanitized.RetryAfter))
		return
	}
	msg := SanitizeLogText(callErr.Error(), rt.redactor)
	writeProtocolError(w, protocolOpenAIChat, http.StatusBadGateway, "api_error", "upstream_error", msg, retryAfter)
}
