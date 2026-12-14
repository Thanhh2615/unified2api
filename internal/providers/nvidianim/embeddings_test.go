package nvidianim

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"unified2api/internal/freekit"
	"unified2api/internal/security"
)

func TestEmbeddingsCallsNIMEndpoint(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"object":"list","model":"nvidia/nv-embed-v1","data":[{"object":"embedding","index":0,"embedding":[0.5,0.25]}],"usage":{"prompt_tokens":2,"total_tokens":2}}`))
	}))
	defer srv.Close()

	exec := NewExecutor(security.NewRedactor())
	resp, err := exec.Embeddings(context.Background(), srv.Client(), srv.URL, freekit.KeyConfig{APIKey: "nvapi-test"}, &freekit.EmbeddingsRequest{
		Model:      "nvidia/nv-embed-v1",
		Input:      []string{"hello"},
		Dimensions: 2,
	})
	if err != nil {
		t.Fatalf("Embeddings: %v", err)
	}
	if gotPath != "/embeddings" {
		t.Fatalf("path = %q, want /embeddings", gotPath)
	}
	if inputs, ok := gotBody["input"].([]any); !ok || len(inputs) != 1 || inputs[0] != "hello" {
		t.Fatalf("forwarded input = %#v", gotBody["input"])
	}
	if gotBody["dimensions"] != float64(2) {
		t.Fatalf("forwarded dimensions = %#v", gotBody["dimensions"])
	}
	if len(resp.Data) != 1 || len(resp.Data[0].Embedding) != 2 {
		t.Fatalf("decoded data = %#v", resp.Data)
	}
	if resp.Usage.PromptTokens != 2 {
		t.Fatalf("usage = %#v", resp.Usage)
	}
}

func TestEmbeddingsRejectsBase64Encoding(t *testing.T) {
	exec := NewExecutor(security.NewRedactor())
	_, err := exec.Embeddings(context.Background(), http.DefaultClient, "http://127.0.0.1:1", freekit.KeyConfig{APIKey: "k"}, &freekit.EmbeddingsRequest{
		Model:          "nvidia/nv-embed-v1",
		Input:          []string{"hello"},
		EncodingFormat: "base64",
	})
	pe, ok := freekit.AsProtocolError(err)
	if !ok || pe.StatusCode != http.StatusBadRequest || pe.Code != "unsupported_encoding_format" {
		t.Fatalf("error = %#v, want 400 unsupported_encoding_format", err)
	}
}

func TestRerankMapsNIMRankings(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"nvidia/rerank-qa-mistral-4b","rankings":[{"index":0,"logit":0.1},{"index":1,"logit":0.9}],"usage":{"prompt_tokens":12,"total_tokens":12}}`))
	}))
	defer srv.Close()

	exec := NewExecutor(security.NewRedactor())
	resp, err := exec.Rerank(context.Background(), srv.Client(), srv.URL, freekit.KeyConfig{APIKey: "nvapi-test"}, &freekit.RerankRequest{
		Model:     "nvidia/rerank-qa-mistral-4b",
		Query:     "what is go",
		Documents: []string{"go is a language", "rust is a language"},
		TopN:      1,
	})
	if err != nil {
		t.Fatalf("Rerank: %v", err)
	}
	if gotPath != "/reranking" {
		t.Fatalf("path = %q, want /reranking", gotPath)
	}
	query, _ := gotBody["query"].(map[string]any)
	if query["text"] != "what is go" {
		t.Fatalf("forwarded query = %#v", gotBody["query"])
	}
	if passages, ok := gotBody["passages"].([]any); !ok || len(passages) != 2 {
		t.Fatalf("forwarded passages = %#v", gotBody["passages"])
	}
	if len(resp.Results) != 1 || resp.Results[0].Index != 1 || resp.Results[0].RelevanceScore != 0.9 {
		t.Fatalf("results = %#v, want index 1 at 0.9 only", resp.Results)
	}
}

func TestEmbeddingsPreservesZeroIndexAndFallsBackWhenOmitted(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "omitted") {
			_, _ = w.Write([]byte(`{"object":"list","model":"nvidia/nv-embed-v1","data":[{"embedding":[0.1]},{"embedding":[0.2]}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"object":"list","model":"nvidia/nv-embed-v1","data":[{"object":"embedding","index":2,"embedding":[0.2]},{"object":"embedding","index":0,"embedding":[0.1]}]}`))
	}))
	defer srv.Close()

	exec := NewExecutor(security.NewRedactor())
	resp, err := exec.Embeddings(context.Background(), srv.Client(), srv.URL, freekit.KeyConfig{APIKey: "nvapi-test"}, &freekit.EmbeddingsRequest{
		Model: "nvidia/nv-embed-v1",
		Input: []string{"a", "b"},
	})
	if err != nil {
		t.Fatalf("Embeddings: %v", err)
	}
	if len(resp.Data) != 2 || resp.Data[0].Index != 2 || resp.Data[1].Index != 0 {
		t.Fatalf("indexes = [%d, %d], want [2, 0]", resp.Data[0].Index, resp.Data[1].Index)
	}

	respOmitted, err := exec.Embeddings(context.Background(), srv.Client(), srv.URL+"/omitted", freekit.KeyConfig{APIKey: "nvapi-test"}, &freekit.EmbeddingsRequest{
		Model: "nvidia/nv-embed-v1",
		Input: []string{"a", "b"},
	})
	if err != nil {
		t.Fatalf("Embeddings omitted: %v", err)
	}
	if len(respOmitted.Data) != 2 || respOmitted.Data[0].Index != 0 || respOmitted.Data[1].Index != 1 {
		t.Fatalf("omitted indexes = [%d, %d], want [0, 1]", respOmitted.Data[0].Index, respOmitted.Data[1].Index)
	}
}

func TestRerankPreservesZeroRelevanceScore(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"model":"nvidia/rerank-qa-mistral-4b","rankings":[{"index":0,"relevance_score":0,"logit":-4.5},{"index":1,"relevance_score":0.8,"logit":2.1},{"index":2,"score":0,"logit":99.0}]}`))
	}))
	defer srv.Close()

	exec := NewExecutor(security.NewRedactor())
	resp, err := exec.Rerank(context.Background(), srv.Client(), srv.URL, freekit.KeyConfig{APIKey: "nvapi-test"}, &freekit.RerankRequest{
		Model:     "nvidia/rerank-qa-mistral-4b",
		Query:     "q",
		Documents: []string{"d0", "d1", "d2"},
	})
	if err != nil {
		t.Fatalf("Rerank: %v", err)
	}
	if len(resp.Results) != 3 {
		t.Fatalf("results len = %d, want 3", len(resp.Results))
	}
	if resp.Results[0].Index != 1 || resp.Results[0].RelevanceScore != 0.8 {
		t.Fatalf("top result = %+v, want index 1 score 0.8", resp.Results[0])
	}
	for _, r := range resp.Results[1:] {
		if r.RelevanceScore != 0 {
			t.Fatalf("expected explicit 0 score preserved without logit fallback, got %+v", r)
		}
	}
}
