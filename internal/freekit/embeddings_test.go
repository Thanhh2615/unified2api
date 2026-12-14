package freekit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"unified2api/internal/hub"
)

type taskExecutor struct {
	*stubExecutor
	embedFn  func(context.Context, *http.Client, string, KeyConfig, *EmbeddingsRequest) (*EmbeddingsResponse, error)
	rerankFn func(context.Context, *http.Client, string, KeyConfig, *RerankRequest) (*RerankResponse, error)
}

func (e *taskExecutor) Embeddings(ctx context.Context, client *http.Client, baseURL string, key KeyConfig, req *EmbeddingsRequest) (*EmbeddingsResponse, error) {
	return e.embedFn(ctx, client, baseURL, key, req)
}

func (e *taskExecutor) Rerank(ctx context.Context, client *http.Client, baseURL string, key KeyConfig, req *RerankRequest) (*RerankResponse, error) {
	return e.rerankFn(ctx, client, baseURL, key, req)
}

// embedOnlyExecutor implements only EmbeddingsExecutor, proving task detection is
// per-interface rather than per-provider.
type embedOnlyExecutor struct {
	*stubExecutor
}

func (e *embedOnlyExecutor) Embeddings(context.Context, *http.Client, string, KeyConfig, *EmbeddingsRequest) (*EmbeddingsResponse, error) {
	return nil, nil
}

func newTaskTestRuntime(t *testing.T, exec UpstreamExecutor) *Runtime {
	t.Helper()
	spec, ok := DefaultSpec(ProviderNvidiaNIM)
	if !ok {
		t.Fatal("missing nvidia nim spec")
	}
	raw := json.RawMessage(`{
		"default_rpm": 100,
		"max_concurrency": 6,
		"keys": [{"id": "k1", "name": "Key 1", "api_key": "nvapi-task-test-1"}]
	}`)
	rt, _, _ := newTestRuntime(t, spec, raw, exec)
	rt.EnsureStarted()
	return rt
}

func TestDecodeEmbeddingsRequestAcceptsStringAndArray(t *testing.T) {
	single, err := DecodeEmbeddingsRequest([]byte(`{"model":"nvidia/nv-embed-v1","input":"  hello world  "}`))
	if err != nil {
		t.Fatalf("single string input: %v", err)
	}
	if len(single.Input) != 1 || single.Input[0] != "hello world" {
		t.Fatalf("single input = %#v, want trimmed one-element slice", single.Input)
	}

	many, err := DecodeEmbeddingsRequest([]byte(`{"model":"nvidia/nv-embed-v1","input":["a","","b"],"dimensions":256}`))
	if err != nil {
		t.Fatalf("array input: %v", err)
	}
	if len(many.Input) != 2 || many.Input[0] != "a" || many.Input[1] != "b" {
		t.Fatalf("array input = %#v, want empty entries dropped", many.Input)
	}
	if many.Dimensions != 256 {
		t.Fatalf("dimensions = %d, want 256", many.Dimensions)
	}
}

func TestDecodeEmbeddingsRequestRejectsTokenArrays(t *testing.T) {
	_, err := DecodeEmbeddingsRequest([]byte(`{"model":"m","input":[1,2,3]}`))
	pe, ok := AsProtocolError(err)
	if !ok || pe.Code != "unsupported_input" || pe.StatusCode != http.StatusBadRequest {
		t.Fatalf("token array error = %#v, want 400 unsupported_input", err)
	}
}

func TestDecodeEmbeddingsRequestCapsInputs(t *testing.T) {
	items := make([]string, maxEmbeddingInputs+1)
	for i := range items {
		items[i] = "x"
	}
	body, err := json.Marshal(map[string]any{"model": "m", "input": items})
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	_, decodeErr := DecodeEmbeddingsRequest(body)
	pe, ok := AsProtocolError(decodeErr)
	if !ok || pe.Code != "too_many_inputs" || pe.StatusCode != http.StatusRequestEntityTooLarge {
		t.Fatalf("cap error = %#v, want 413 too_many_inputs", decodeErr)
	}
}

func TestDecodeRerankRequestAcceptsObjectShapes(t *testing.T) {
	req, err := DecodeRerankRequest([]byte(`{"model":"nvidia/rerank-qa-mistral-4b","query":{"text":"what is go"},"documents":[{"text":"go is a language"},{"text":"rust is a language"}],"top_n":1}`))
	if err != nil {
		t.Fatalf("object shapes: %v", err)
	}
	if req.Query != "what is go" || len(req.Documents) != 2 || req.TopN != 1 {
		t.Fatalf("decoded = %#v, want query and two documents", req)
	}

	plain, err := DecodeRerankRequest([]byte(`{"model":"m","query":"q","documents":["a","b"]}`))
	if err != nil {
		t.Fatalf("plain shapes: %v", err)
	}
	if plain.Query != "q" || len(plain.Documents) != 2 {
		t.Fatalf("decoded plain = %#v", plain)
	}
}

func TestGatewayEmbeddingsReturns501WhenUnsupported(t *testing.T) {
	rt := newTaskTestRuntime(t, &stubExecutor{})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"nvidia/nv-embed-v1","input":"hi"}`))
	rt.GatewayHandler().ServeHTTP(rec, req)

	if rec.Code != http.StatusNotImplemented {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get(ProviderAttributionHeader); got != ProviderNvidiaNIM {
		t.Fatalf("attribution header = %q, want %q", got, ProviderNvidiaNIM)
	}
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.Error.Code != "embeddings_not_supported" {
		t.Fatalf("error code = %q", payload.Error.Code)
	}
}

func TestGatewayEmbeddingsHappyPath(t *testing.T) {
	exec := &taskExecutor{stubExecutor: &stubExecutor{}}
	exec.embedFn = func(_ context.Context, _ *http.Client, baseURL string, key KeyConfig, req *EmbeddingsRequest) (*EmbeddingsResponse, error) {
		if key.APIKey != "nvapi-task-test-1" {
			t.Fatalf("executor saw key %q", key.APIKey)
		}
		if len(req.Input) != 1 || req.Input[0] != "hello" {
			t.Fatalf("executor saw input %#v", req.Input)
		}
		return &EmbeddingsResponse{
			Object: "list",
			Model:  req.Model,
			Data:   []EmbeddingItem{{Object: "embedding", Index: 0, Embedding: []float64{0.1, 0.2}}},
			Usage:  UsageInfo{PromptTokens: 3, TotalTokens: 3},
		}, nil
	}

	rt := newTaskTestRuntime(t, exec)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/embeddings", strings.NewReader(`{"model":"nvidia/nv-embed-v1","input":"hello"}`))
	rt.GatewayHandler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Object string `json:"object"`
		Data   []struct {
			Embedding []float64 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if payload.Object != "list" || len(payload.Data) != 1 || len(payload.Data[0].Embedding) != 2 {
		t.Fatalf("payload = %s", rec.Body.String())
	}
}

func TestGatewayRerankHappyPath(t *testing.T) {
	exec := &taskExecutor{stubExecutor: &stubExecutor{}}
	exec.rerankFn = func(_ context.Context, _ *http.Client, _ string, _ KeyConfig, req *RerankRequest) (*RerankResponse, error) {
		if req.Query != "q" || len(req.Documents) != 2 {
			t.Fatalf("executor saw request %#v", req)
		}
		return &RerankResponse{
			Model:   req.Model,
			Results: []RerankItem{{Index: 1, RelevanceScore: 0.9}},
		}, nil
	}

	rt := newTaskTestRuntime(t, exec)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/rerank", strings.NewReader(`{"model":"nvidia/rerank-qa-mistral-4b","query":"q","documents":["a","b"]}`))
	rt.GatewayHandler().ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Results []RerankItem `json:"results"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(payload.Results) != 1 || payload.Results[0].Index != 1 {
		t.Fatalf("payload = %s", rec.Body.String())
	}
}

func TestHandlesTaskRequiresCapableExecutor(t *testing.T) {
	plain := newTaskTestRuntime(t, &stubExecutor{})
	if plain.HandlesTask("nvidia/nv-embed-v1", TaskEmbedding, hub.ProviderKeyScope{}, false) {
		t.Fatal("chat-only executor must not claim embeddings")
	}
	if plain.HandlesTask("nvidia/nv-embed-v1", TaskRerank, hub.ProviderKeyScope{}, false) {
		t.Fatal("chat-only executor must not claim rerank")
	}

	exec := &embedOnlyExecutor{stubExecutor: &stubExecutor{}}
	capable := newTaskTestRuntime(t, exec)
	if !capable.HandlesTask("nvidia/nv-embed-v1", TaskEmbedding, hub.ProviderKeyScope{}, false) {
		t.Fatal("task executor must claim embeddings")
	}
	if capable.HandlesTask("nvidia/nv-embed-v1", TaskRerank, hub.ProviderKeyScope{}, false) {
		t.Fatal("executor without rerank must not claim rerank")
	}
}
