package cloudflare

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"unified2api/internal/freekit"
	"unified2api/internal/security"
)

const (
	// DefaultEmbeddingModel is Workers AI's multilingual embedding model.
	DefaultEmbeddingModel = "@cf/baai/bge-m3"
	// DefaultRerankModel is Workers AI's cross-encoder reranker.
	DefaultRerankModel = "@cf/baai/bge-reranker-base"
)

// Embeddings runs Workers AI's native embedding model through /ai/run, which is
// available on every account regardless of OpenAI-compatibility beta rollout.
func (e *Executor) Embeddings(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig, req *freekit.EmbeddingsRequest) (*freekit.EmbeddingsResponse, error) {
	if req == nil {
		return nil, errTaskRequestRequired()
	}
	aiBase, err := resolveAccountAIBase(baseURL, key.AccountID)
	if err != nil {
		return nil, missingAccountIDError(err)
	}
	headers, err := buildAuthHeaders(key)
	if err != nil {
		return nil, invalidCredentialsError(err)
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = DefaultEmbeddingModel
	}
	payload := map[string]any{"text": req.Input}
	body, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		return nil, marshalErr
	}

	endpoint := workersAIRunEndpoint(aiBase, model)
	var decoded workersAIEnvelope
	if err := freekit.PostJSONAndDecode(ctx, client, endpoint, headers, body, freekit.ProviderCloudflare, e.redactor, &decoded); err != nil {
		return nil, err
	}
	if err := decoded.envelopeError(e.redactor); err != nil {
		return nil, err
	}
	return decoded.Result.toEmbeddings(model, len(req.Input))
}

// Rerank runs @cf/baai/bge-reranker-base with the documented query/contexts body.
func (e *Executor) Rerank(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig, req *freekit.RerankRequest) (*freekit.RerankResponse, error) {
	if req == nil {
		return nil, errTaskRequestRequired()
	}
	aiBase, err := resolveAccountAIBase(baseURL, key.AccountID)
	if err != nil {
		return nil, missingAccountIDError(err)
	}
	headers, err := buildAuthHeaders(key)
	if err != nil {
		return nil, invalidCredentialsError(err)
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = DefaultRerankModel
	}
	contexts := make([]map[string]string, 0, len(req.Documents))
	for _, doc := range req.Documents {
		contexts = append(contexts, map[string]string{"text": doc})
	}
	payload := map[string]any{
		"query":    req.Query,
		"contexts": contexts,
	}
	if req.TopN > 0 {
		payload["top_k"] = req.TopN
	}
	body, marshalErr := json.Marshal(payload)
	if marshalErr != nil {
		return nil, marshalErr
	}

	endpoint := workersAIRunEndpoint(aiBase, model)
	var decoded workersAIEnvelope
	if err := freekit.PostJSONAndDecode(ctx, client, endpoint, headers, body, freekit.ProviderCloudflare, e.redactor, &decoded); err != nil {
		return nil, err
	}
	if err := decoded.envelopeError(e.redactor); err != nil {
		return nil, err
	}
	return decoded.Result.toRerank(model, req), nil
}

// workersAIRunEndpoint strips the OpenAI-compatible suffix so /ai/run resolves
// from the account root returned by resolveAccountAIBase.
func workersAIRunEndpoint(aiBase, model string) string {
	root := strings.TrimSuffix(strings.TrimRight(aiBase, "/"), "/ai/v1")
	return root + "/ai/run/" + strings.TrimPrefix(strings.TrimSpace(model), "/")
}

func errTaskRequestRequired() error {
	return &freekit.ProtocolError{
		StatusCode: http.StatusBadRequest,
		Type:       "invalid_request_error",
		Code:       "invalid_request",
		Message:    "request is required",
	}
}

func missingAccountIDError(err error) error {
	// A key without account_id is a configuration gap, not a bad token: it must
	// not increment authFailures and auto-disable an otherwise valid API key.
	return &freekit.UpstreamCallError{
		Classified: freekit.ClassifiedError{
			Class:       freekit.ErrClassAuth,
			StatusCode:  http.StatusUnauthorized,
			Retryable:   true,
			PenalizeKey: false,
			Code:        "missing_account_id",
			Message:     err.Error(),
		},
		Sanitized: &freekit.SanitizedError{
			StatusCode: http.StatusUnauthorized,
			Class:      freekit.ErrClassAuth,
			Code:       "missing_account_id",
			Message:    err.Error(),
		},
	}
}

func invalidCredentialsError(err error) error {
	return &freekit.UpstreamCallError{
		Classified: freekit.ClassifiedError{
			Class:       freekit.ErrClassAuth,
			StatusCode:  http.StatusUnauthorized,
			Retryable:   true,
			PenalizeKey: true,
			Code:        "invalid_credentials",
			Message:     err.Error(),
		},
		Sanitized: &freekit.SanitizedError{
			StatusCode: http.StatusUnauthorized,
			Class:      freekit.ErrClassAuth,
			Code:       "invalid_credentials",
			Message:    err.Error(),
		},
	}
}

type workersAIEnvelope struct {
	Success  bool             `json:"success"`
	Errors   []workersAIError `json:"errors"`
	Messages []string         `json:"messages"`
	Result   workersAIResult  `json:"result"`
}

type workersAIError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

type workersAIResult struct {
	Shape    []int             `json:"shape"`
	Data     json.RawMessage   `json:"data"`
	Response []workersAIRerank `json:"response"`
}

type workersAIRerank struct {
	ID    int     `json:"id"`
	Score float64 `json:"score"`
}

func (e workersAIEnvelope) envelopeError(redactor *security.Redactor) error {
	if e.Success && len(e.Errors) == 0 {
		return nil
	}
	message := "Workers AI request failed"
	if len(e.Errors) > 0 && strings.TrimSpace(e.Errors[0].Message) != "" {
		message = e.Errors[0].Message
	} else if len(e.Messages) > 0 && strings.TrimSpace(e.Messages[0]) != "" {
		message = e.Messages[0]
	}
	code := "workers_ai_error"
	if len(e.Errors) > 0 && e.Errors[0].Code != 0 {
		code = "workers_ai_" + strconv.Itoa(e.Errors[0].Code)
	}
	message = freekit.SanitizeErrorMessage(message, redactor, 240)
	return &freekit.UpstreamCallError{
		Classified: freekit.ClassifiedError{
			Class:       freekit.ErrClassUnavailable,
			StatusCode:  http.StatusBadGateway,
			Retryable:   false,
			PenalizeKey: false,
			Code:        code,
			Message:     message,
		},
		Sanitized: &freekit.SanitizedError{
			StatusCode: http.StatusBadGateway,
			Class:      freekit.ErrClassUnavailable,
			Code:       code,
			Message:    message,
		},
	}
}

func (r workersAIResult) toEmbeddings(model string, want int) (*freekit.EmbeddingsResponse, error) {
	vectors, err := r.vectors()
	if err != nil {
		return nil, err
	}
	if want > 0 && len(vectors) != want {
		// Workers AI echoes one vector per input; a mismatch means the upstream
		// answer cannot be correlated with the caller's inputs.
		return nil, errShapeMismatch()
	}
	out := &freekit.EmbeddingsResponse{
		Object: "list",
		Model:  model,
		Data:   make([]freekit.EmbeddingItem, 0, len(vectors)),
	}
	for i, vector := range vectors {
		out.Data = append(out.Data, freekit.EmbeddingItem{Object: "embedding", Index: i, Embedding: vector})
	}
	out.Usage.TotalTokens = 0
	return out, nil
}

// vectors decodes both Workers AI shapes: result.data as [][]float64 for
// embeddings, or result.data as [{"embedding": [...]}] if the account is served
// through the OpenAI-compatible surface.
func (r workersAIResult) vectors() ([][]float64, error) {
	raw := strings.TrimSpace(string(r.Data))
	if raw == "" || raw == "null" {
		return nil, errShapeMismatch()
	}
	var matrix [][]float64
	if err := json.Unmarshal(r.Data, &matrix); err == nil && len(matrix) > 0 {
		return matrix, nil
	}
	var items []struct {
		Embedding []float64 `json:"embedding"`
	}
	if err := json.Unmarshal(r.Data, &items); err == nil && len(items) > 0 {
		out := make([][]float64, 0, len(items))
		for _, item := range items {
			out = append(out, item.Embedding)
		}
		return out, nil
	}
	return nil, errShapeMismatch()
}

func (r workersAIResult) toRerank(model string, req *freekit.RerankRequest) *freekit.RerankResponse {
	results := make([]freekit.RerankItem, 0, len(r.Response))
	for _, row := range r.Response {
		if row.ID < 0 || row.ID >= len(req.Documents) {
			continue
		}
		results = append(results, freekit.RerankItem{Index: row.ID, RelevanceScore: row.Score})
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].RelevanceScore > results[j].RelevanceScore })
	if req.TopN > 0 && len(results) > req.TopN {
		results = results[:req.TopN]
	}
	return &freekit.RerankResponse{Model: model, Results: results}
}

func errShapeMismatch() error {
	return &freekit.UpstreamCallError{
		Classified: freekit.ClassifiedError{
			Class:       freekit.ErrClassUnavailable,
			StatusCode:  http.StatusBadGateway,
			Retryable:   true,
			PenalizeKey: false,
			Code:        "invalid_upstream_shape",
			Message:     "Workers AI returned an unexpected embeddings shape",
		},
		Sanitized: &freekit.SanitizedError{
			StatusCode: http.StatusBadGateway,
			Class:      freekit.ErrClassUnavailable,
			Code:       "invalid_upstream_shape",
			Message:    "Workers AI returned an unexpected embeddings shape",
		},
	}
}
