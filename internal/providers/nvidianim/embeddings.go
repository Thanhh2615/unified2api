package nvidianim

import (
	"context"
	"encoding/json"
	"net/http"
	"sort"
	"strings"

	"unified2api/internal/freekit"
)

// EmbeddingModel is NVIDIA NIM's hosted embedding endpoint default. The
// catalog keeps the full model id so /v1/embeddings routes by exact name.
const EmbeddingModel = "nvidia/nv-embed-v1"

// RerankModel is NVIDIA NIM's hosted reranking endpoint default.
const RerankModel = "nvidia/rerank-qa-mistral-4b"

// Embeddings calls POST /embeddings on the NIM OpenAI-compatible surface.
func (e *Executor) Embeddings(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig, req *freekit.EmbeddingsRequest) (*freekit.EmbeddingsResponse, error) {
	if req == nil {
		return nil, errTaskRequestRequired()
	}
	if format := strings.ToLower(strings.TrimSpace(req.EncodingFormat)); format != "" && format != "float" {
		return nil, &freekit.ProtocolError{
			StatusCode: http.StatusBadRequest,
			Type:       "invalid_request_error",
			Code:       "unsupported_encoding_format",
			Message:    "NVIDIA NIM embeddings only support encoding_format=float",
		}
	}

	payload := map[string]any{
		"model": req.Model,
		"input": req.Input,
	}
	if req.Dimensions > 0 {
		payload["dimensions"] = req.Dimensions
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/embeddings"
	headers := nvidiaAuthHeaders(key)

	var decoded nvidiaEmbeddingsEnvelope
	if err := freekit.PostJSONAndDecode(ctx, client, endpoint, headers, body, freekit.ProviderNvidiaNIM, e.redactor, &decoded); err != nil {
		return nil, err
	}
	return decoded.toFreekit(req.Model), nil
}

// Rerank calls POST /reranking with NIM's query/passages contract and maps the
// logit rankings back to Cohere-style relevance scores.
func (e *Executor) Rerank(ctx context.Context, client *http.Client, baseURL string, key freekit.KeyConfig, req *freekit.RerankRequest) (*freekit.RerankResponse, error) {
	if req == nil {
		return nil, errTaskRequestRequired()
	}

	passages := make([]map[string]string, 0, len(req.Documents))
	for _, doc := range req.Documents {
		passages = append(passages, map[string]string{"text": doc})
	}
	payload := map[string]any{
		"model":    req.Model,
		"query":    map[string]string{"text": req.Query},
		"passages": passages,
		"truncate": "END",
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}

	endpoint := strings.TrimRight(strings.TrimSpace(baseURL), "/") + "/reranking"
	headers := nvidiaAuthHeaders(key)

	var decoded nvidiaRerankEnvelope
	if err := freekit.PostJSONAndDecode(ctx, client, endpoint, headers, body, freekit.ProviderNvidiaNIM, e.redactor, &decoded); err != nil {
		return nil, err
	}
	return decoded.toFreekit(req), nil
}

func nvidiaAuthHeaders(key freekit.KeyConfig) http.Header {
	return http.Header{
		"Authorization": []string{"Bearer " + strings.TrimSpace(key.APIKey)},
	}
}

func errTaskRequestRequired() error {
	return &freekit.ProtocolError{
		StatusCode: http.StatusBadRequest,
		Type:       "invalid_request_error",
		Code:       "invalid_request",
		Message:    "request is required",
	}
}

type nvidiaEmbeddingsEnvelope struct {
	Object string `json:"object"`
	Model  string `json:"model"`
	Data   []struct {
		Object    string    `json:"object"`
		Index     *int      `json:"index"`
		Embedding []float64 `json:"embedding"`
	} `json:"data"`
	Usage struct {
		PromptTokens int `json:"prompt_tokens"`
		TotalTokens  int `json:"total_tokens"`
	} `json:"usage"`
}

func (r nvidiaEmbeddingsEnvelope) toFreekit(requestedModel string) *freekit.EmbeddingsResponse {
	model := strings.TrimSpace(r.Model)
	if model == "" {
		model = requestedModel
	}
	out := &freekit.EmbeddingsResponse{
		Object: "list",
		Model:  model,
		Data:   make([]freekit.EmbeddingItem, 0, len(r.Data)),
		Usage: freekit.UsageInfo{
			PromptTokens: r.Usage.PromptTokens,
			TotalTokens:  r.Usage.TotalTokens,
		},
	}
	for i, item := range r.Data {
		index := i
		if item.Index != nil {
			index = *item.Index
		}
		out.Data = append(out.Data, freekit.EmbeddingItem{
			Object:    "embedding",
			Index:     index,
			Embedding: item.Embedding,
		})
	}
	return out
}

type nvidiaRerankEnvelope struct {
	Model string `json:"model"`
	// NIM returns "rankings"; some deployments expose "results" instead.
	Rankings []nvidiaRerankRow `json:"rankings"`
	Results  []nvidiaRerankRow `json:"results"`
	Usage    struct {
		PromptTokens int `json:"prompt_tokens"`
		TotalTokens  int `json:"total_tokens"`
	} `json:"usage"`
}

type nvidiaRerankRow struct {
	Index          int      `json:"index"`
	Logit          *float64 `json:"logit"`
	Score          *float64 `json:"score"`
	RelevanceScore *float64 `json:"relevance_score"`
}

func (r nvidiaRerankEnvelope) toFreekit(req *freekit.RerankRequest) *freekit.RerankResponse {
	rows := r.Rankings
	if len(rows) == 0 {
		rows = r.Results
	}
	model := strings.TrimSpace(r.Model)
	if model == "" {
		model = req.Model
	}

	results := make([]freekit.RerankItem, 0, len(rows))
	for _, row := range rows {
		if row.Index < 0 || row.Index >= len(req.Documents) {
			continue
		}
		var score float64
		switch {
		case row.RelevanceScore != nil:
			score = *row.RelevanceScore
		case row.Score != nil:
			score = *row.Score
		case row.Logit != nil:
			score = *row.Logit
		}
		results = append(results, freekit.RerankItem{Index: row.Index, RelevanceScore: score})
	}
	sort.SliceStable(results, func(i, j int) bool { return results[i].RelevanceScore > results[j].RelevanceScore })
	if req.TopN > 0 && len(results) > req.TopN {
		results = results[:req.TopN]
	}

	return &freekit.RerankResponse{
		Model:   model,
		Results: results,
		Usage: freekit.UsageInfo{
			PromptTokens: r.Usage.PromptTokens,
			TotalTokens:  r.Usage.TotalTokens,
		},
	}
}
