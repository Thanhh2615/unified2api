package freekit

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
)

const (
	// maxEmbeddingInputs bounds a single embeddings call to keep memory and
	// upstream payloads predictable. Larger batches must be split client-side.
	maxEmbeddingInputs = 256
	// maxRerankDocuments bounds the number of passages sent upstream per call.
	maxRerankDocuments = 1000
)

// EmbeddingsExecutor is optionally implemented by providers that can serve
// POST /v1/embeddings. It stays separate from UpstreamExecutor so chat-only
// providers keep compiling without changes.
type EmbeddingsExecutor interface {
	Embeddings(ctx context.Context, client *http.Client, baseURL string, key KeyConfig, req *EmbeddingsRequest) (*EmbeddingsResponse, error)
}

// RerankExecutor is optionally implemented by providers that can serve
// POST /v1/rerank.
type RerankExecutor interface {
	Rerank(ctx context.Context, client *http.Client, baseURL string, key KeyConfig, req *RerankRequest) (*RerankResponse, error)
}

// EmbeddingsRequest is the normalized OpenAI-compatible embeddings request.
type EmbeddingsRequest struct {
	Model          string   `json:"model"`
	Input          []string `json:"input"`
	Dimensions     int      `json:"dimensions,omitempty"`
	EncodingFormat string   `json:"encoding_format,omitempty"`
}

// EmbeddingItem is one embedding vector in OpenAI "list" shape.
type EmbeddingItem struct {
	Object    string    `json:"object"`
	Index     int       `json:"index"`
	Embedding []float64 `json:"embedding"`
}

// TaskModel reports the requested model, satisfying the task handler contract.
func (r *EmbeddingsRequest) TaskModel() string { return r.Model }

// SetTaskModel rewrites the resolved catalog model id.
func (r *EmbeddingsRequest) SetTaskModel(model string) { r.Model = model }

// EmbeddingsResponse mirrors the OpenAI embeddings response envelope.
type EmbeddingsResponse struct {
	Object string          `json:"object"`
	Model  string          `json:"model"`
	Data   []EmbeddingItem `json:"data"`
	Usage  UsageInfo       `json:"usage"`
}

// RerankRequest is a Cohere/Jina-compatible rerank request.
type RerankRequest struct {
	Model     string   `json:"model"`
	Query     string   `json:"query"`
	Documents []string `json:"documents"`
	TopN      int      `json:"top_n,omitempty"`
}

// TaskModel reports the requested model, satisfying the task handler contract.
func (r *RerankRequest) TaskModel() string { return r.Model }

// SetTaskModel rewrites the resolved catalog model id.
func (r *RerankRequest) SetTaskModel(model string) { r.Model = model }

// RerankItem is one scored document index.
type RerankItem struct {
	Index          int     `json:"index"`
	RelevanceScore float64 `json:"relevance_score"`
}

// RerankResponse mirrors the Cohere v2 rerank response envelope.
type RerankResponse struct {
	ID      string       `json:"id,omitempty"`
	Model   string       `json:"model"`
	Results []RerankItem `json:"results"`
	Usage   UsageInfo    `json:"usage"`
}

// DecodeEmbeddingsRequest accepts OpenAI "input" as a single string or an array
// of strings. Token-array input is rejected explicitly instead of silently sent
// upstream, because NIM and Workers AI expect text.
func DecodeEmbeddingsRequest(body []byte) (*EmbeddingsRequest, error) {
	var raw struct {
		Model          string          `json:"model"`
		Input          json.RawMessage `json:"input"`
		Dimensions     int             `json:"dimensions"`
		EncodingFormat string          `json:"encoding_format"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "invalid_json", Message: "request body is not valid JSON"}
	}

	model := strings.TrimSpace(raw.Model)
	if model == "" {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "missing_model", Message: "model is required"}
	}
	inputs, err := decodeEmbeddingInput(raw.Input)
	if err != nil {
		return nil, err
	}
	if raw.Dimensions < 0 {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "invalid_dimensions", Message: "dimensions must be positive"}
	}
	return &EmbeddingsRequest{
		Model:          model,
		Input:          inputs,
		Dimensions:     raw.Dimensions,
		EncodingFormat: strings.TrimSpace(raw.EncodingFormat),
	}, nil
}

func decodeEmbeddingInput(raw json.RawMessage) ([]string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "missing_input", Message: "input is required"}
	}
	if strings.HasPrefix(trimmed, `"`) {
		var single string
		if err := json.Unmarshal(raw, &single); err != nil {
			return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "invalid_input", Message: "input must be a string or an array of strings"}
		}
		single = strings.TrimSpace(single)
		if single == "" {
			return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "missing_input", Message: "input must not be empty"}
		}
		return []string{single}, nil
	}
	if !strings.HasPrefix(trimmed, "[") {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "invalid_input", Message: "input must be a string or an array of strings"}
	}

	var many []string
	if err := json.Unmarshal(raw, &many); err != nil {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "unsupported_input", Message: "token-array input is not supported; send text strings"}
	}
	out := make([]string, 0, len(many))
	for _, item := range many {
		if text := strings.TrimSpace(item); text != "" {
			out = append(out, text)
		}
	}
	if len(out) == 0 {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "missing_input", Message: "input must contain at least one non-empty string"}
	}
	if len(out) > maxEmbeddingInputs {
		return nil, &ProtocolError{StatusCode: http.StatusRequestEntityTooLarge, Type: "invalid_request_error", Code: "too_many_inputs", Message: "input array exceeds 256 items"}
	}
	return out, nil
}

// DecodeRerankRequest accepts "query" as a string or {"text": "..."} and
// "documents" as []string or []{"text": "..."}.
func DecodeRerankRequest(body []byte) (*RerankRequest, error) {
	var raw struct {
		Model     string          `json:"model"`
		Query     json.RawMessage `json:"query"`
		Documents json.RawMessage `json:"documents"`
		TopN      int             `json:"top_n"`
	}
	if err := json.Unmarshal(body, &raw); err != nil {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "invalid_json", Message: "request body is not valid JSON"}
	}

	model := strings.TrimSpace(raw.Model)
	if model == "" {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "missing_model", Message: "model is required"}
	}
	query, err := decodeTextValue(raw.Query, "query")
	if err != nil {
		return nil, err
	}
	documents, err := decodeTextList(raw.Documents)
	if err != nil {
		return nil, err
	}
	return &RerankRequest{Model: model, Query: query, Documents: documents, TopN: raw.TopN}, nil
}

func decodeTextValue(raw json.RawMessage, field string) (string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return "", &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "missing_" + field, Message: field + " is required"}
	}
	if strings.HasPrefix(trimmed, `"`) {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return "", &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "invalid_" + field, Message: field + " must be a string"}
		}
		text = strings.TrimSpace(text)
		if text == "" {
			return "", &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "missing_" + field, Message: field + " must not be empty"}
		}
		return text, nil
	}

	var obj struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &obj); err != nil {
		return "", &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "invalid_" + field, Message: field + " must be a string or an object with text"}
	}
	text := strings.TrimSpace(obj.Text)
	if text == "" {
		return "", &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "missing_" + field, Message: field + " must not be empty"}
	}
	return text, nil
}

func decodeTextList(raw json.RawMessage) ([]string, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "missing_documents", Message: "documents must contain at least one item"}
	}

	out := make([]string, 0, 16)
	var asStrings []string
	if err := json.Unmarshal(raw, &asStrings); err == nil {
		for _, item := range asStrings {
			if text := strings.TrimSpace(item); text != "" {
				out = append(out, text)
			}
		}
	} else {
		var asObjects []struct {
			Text string `json:"text"`
		}
		if err := json.Unmarshal(raw, &asObjects); err != nil {
			return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "invalid_documents", Message: "documents must be an array of strings or objects with text"}
		}
		for _, item := range asObjects {
			if text := strings.TrimSpace(item.Text); text != "" {
				out = append(out, text)
			}
		}
	}

	if len(out) == 0 {
		return nil, &ProtocolError{StatusCode: http.StatusBadRequest, Type: "invalid_request_error", Code: "missing_documents", Message: "documents must contain at least one non-empty item"}
	}
	if len(out) > maxRerankDocuments {
		return nil, &ProtocolError{StatusCode: http.StatusRequestEntityTooLarge, Type: "invalid_request_error", Code: "too_many_documents", Message: "documents array exceeds 1000 items"}
	}
	return out, nil
}
