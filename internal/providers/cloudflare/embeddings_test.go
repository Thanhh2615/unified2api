package cloudflare

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"unified2api/internal/freekit"
	"unified2api/internal/security"
)

func TestEmbeddingsUsesWorkersAIRunEndpoint(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{"shape":[1,2],"data":[[0.1,0.2]]},"success":true,"errors":[],"messages":[]}`))
	}))
	defer srv.Close()

	exec := NewExecutor(security.NewRedactor())
	resp, err := exec.Embeddings(context.Background(), srv.Client(), srv.URL, freekit.KeyConfig{APIKey: "cf-token", AccountID: "acct-1"}, &freekit.EmbeddingsRequest{
		Model: DefaultEmbeddingModel,
		Input: []string{"hello"},
	})
	if err != nil {
		t.Fatalf("Embeddings: %v", err)
	}
	if want := "/client/v4/accounts/acct-1/ai/run/@cf/baai/bge-m3"; gotPath != want {
		t.Fatalf("path = %q, want %q", gotPath, want)
	}
	if texts, ok := gotBody["text"].([]any); !ok || len(texts) != 1 || texts[0] != "hello" {
		t.Fatalf("forwarded text = %#v", gotBody["text"])
	}
	if len(resp.Data) != 1 || len(resp.Data[0].Embedding) != 2 || resp.Data[0].Index != 0 {
		t.Fatalf("decoded data = %#v", resp.Data)
	}
}

func TestEmbeddingsSurfacesWorkersAIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{},"success":false,"errors":[{"code":5006,"message":"Invalid model"}],"messages":[]}`))
	}))
	defer srv.Close()

	exec := NewExecutor(security.NewRedactor())
	_, err := exec.Embeddings(context.Background(), srv.Client(), srv.URL, freekit.KeyConfig{APIKey: "cf-token", AccountID: "acct-1"}, &freekit.EmbeddingsRequest{
		Model: DefaultEmbeddingModel,
		Input: []string{"hello"},
	})
	var uce *freekit.UpstreamCallError
	if !errors.As(err, &uce) || uce.Sanitized == nil {
		t.Fatalf("error = %#v, want UpstreamCallError", err)
	}
	if uce.Sanitized.Code != "5006" || uce.Sanitized.Message != "Invalid model" {
		t.Fatalf("sanitized = %#v, want code 5006 Invalid model", uce.Sanitized)
	}
	if uce.Sanitized.StatusCode != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502", uce.Sanitized.StatusCode)
	}
}

// TestMissingAccountIDDoesNotPenalizeTheKey pins the Cloudflare regression: a
// key without account_id is a configuration gap, not an invalid token, so it
// must not count against the key's auth failures.
func TestMissingAccountIDDoesNotPenalizeTheKey(t *testing.T) {
	exec := NewExecutor(security.NewRedactor())
	_, err := exec.Embeddings(context.Background(), http.DefaultClient, "https://api.cloudflare.com/client/v4", freekit.KeyConfig{APIKey: "cf-token"}, &freekit.EmbeddingsRequest{
		Model: DefaultEmbeddingModel,
		Input: []string{"hello"},
	})
	var uce *freekit.UpstreamCallError
	if !errors.As(err, &uce) {
		t.Fatalf("error = %v, want UpstreamCallError", err)
	}
	if uce.Classified.Code != "missing_account_id" {
		t.Fatalf("code = %q, want missing_account_id", uce.Classified.Code)
	}
	if uce.Classified.PenalizeKey {
		t.Fatal("missing account_id must not penalize the API key")
	}
	if uce.Sanitized == nil || uce.Sanitized.StatusCode != http.StatusUnauthorized {
		t.Fatalf("sanitized = %#v, want 401 guidance", uce.Sanitized)
	}
}

func TestRerankUsesWorkersAIReranker(t *testing.T) {
	var gotPath string
	var gotBody map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &gotBody)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"result":{"response":[{"id":0,"score":0.2},{"id":1,"score":0.8}]},"success":true,"errors":[],"messages":[]}`))
	}))
	defer srv.Close()

	exec := NewExecutor(security.NewRedactor())
	resp, err := exec.Rerank(context.Background(), srv.Client(), srv.URL, freekit.KeyConfig{APIKey: "cf-token", AccountID: "acct-1"}, &freekit.RerankRequest{
		Model:     DefaultRerankModel,
		Query:     "what is go",
		Documents: []string{"go is a language", "rust is a language"},
		TopN:      1,
	})
	if err != nil {
		t.Fatalf("Rerank: %v", err)
	}
	if want := "/client/v4/accounts/acct-1/ai/run/@cf/baai/bge-reranker-base"; gotPath != want {
		t.Fatalf("path = %q, want %q", gotPath, want)
	}
	if gotBody["query"] != "what is go" {
		t.Fatalf("forwarded query = %#v", gotBody["query"])
	}
	if contexts, ok := gotBody["contexts"].([]any); !ok || len(contexts) != 2 {
		t.Fatalf("forwarded contexts = %#v", gotBody["contexts"])
	}
	if len(resp.Results) != 1 || resp.Results[0].Index != 1 || resp.Results[0].RelevanceScore != 0.8 {
		t.Fatalf("results = %#v, want index 1 at 0.8 only", resp.Results)
	}
}
