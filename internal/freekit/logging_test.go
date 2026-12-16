package freekit

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"unified2api/internal/hub"
)

type stubEmbedExecutor struct {
	*stubExecutor
}

func (s *stubEmbedExecutor) Embeddings(_ context.Context, _ *http.Client, _ string, _ KeyConfig, req *EmbeddingsRequest) (*EmbeddingsResponse, error) {
	return &EmbeddingsResponse{
		Object: "list",
		Model:  req.Model,
		Data:   []EmbeddingItem{{Object: "embedding", Index: 0, Embedding: []float64{0.1, 0.2}}},
	}, nil
}

func snapshotRuntimeLogs(t *testing.T, rt *Runtime) []LogEntry {
	t.Helper()
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/logs?limit=50", nil)
	rt.AdminHandler(hub.AdminDeps{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /logs status = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Logs []LogEntry `json:"logs"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode /logs: %v", err)
	}
	return payload.Logs
}

func TestGatewayEarlyRejectionsAreLogged(t *testing.T) {
	spec, _ := DefaultSpec(ProviderNvidiaNIM)
	spec.KeylessModels = false

	raw := json.RawMessage(`{
		"strategy": "fill_first",
		"max_body_bytes": 256,
		"hidden_models": ["blocked-model"],
		"keys": [
			{"id": "k1", "name": "Key One", "api_key": "nvapi-secret-key-0001", "account_id": "acct-1"}
		]
	}`)

	rt, _, _ := newTestRuntime(t, spec, raw, &stubEmbedExecutor{stubExecutor: &stubExecutor{}})
	rt.EnsureStarted()

	doGateway := func(target *Runtime, path, body string, ctx context.Context) *httptest.ResponseRecorder {
		var r *http.Request
		if body == "<nil>" {
			r = httptest.NewRequest(http.MethodPost, path, nil)
			r.Body = nil
		} else {
			r = httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
		}
		if ctx != nil {
			r = r.WithContext(ctx)
		}
		rec := httptest.NewRecorder()
		target.GatewayHandler().ServeHTTP(rec, r)
		return rec
	}

	// 1. Nil body -> 400 empty_body.
	if rec := doGateway(rt, "/v1/chat/completions", "<nil>", nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("nil body status = %d, want 400", rec.Code)
	}

	// 2. Oversized body -> 413 request_too_large.
	hugePayload := `{"model":"nvidia/nemotron-3-ultra-550b-a55b","messages":[{"role":"user","content":"` + strings.Repeat("x", 512) + `"}]}`
	if rec := doGateway(rt, "/v1/chat/completions", hugePayload, nil); rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("oversized body status = %d, want 413", rec.Code)
	}

	// 3. Decode/validation error (400) with model hint preserved.
	if rec := doGateway(rt, "/v1/chat/completions", `{"model":"nvidia/nemotron-3-ultra-550b-a55b","messages":[]}`, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("empty messages status = %d, want 400", rec.Code)
	}

	// 4. Embeddings malformed JSON -> 400.
	if rec := doGateway(rt, "/v1/embeddings", `{bad json`, nil); rec.Code != http.StatusBadRequest {
		t.Fatalf("embeddings bad json status = %d, want 400", rec.Code)
	}

	// 5. Model resolution rejection -> 403 model_hidden.
	if rec := doGateway(rt, "/v1/chat/completions", `{"model":"blocked-model","messages":[{"role":"user","content":"hi"}]}`, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("hidden model status = %d, want 403", rec.Code)
	}

	// 6. Embeddings model resolution rejection -> 403 model_hidden.
	if rec := doGateway(rt, "/v1/embeddings", `{"model":"blocked-model","input":"hello"}`, nil); rec.Code != http.StatusForbidden {
		t.Fatalf("embeddings hidden model status = %d, want 403", rec.Code)
	}

	// 7. API-key scope rejections (invalid_scope & insufficient_scope -> 403).
	badModeCtx := hub.WithGatewayAPIKey(context.Background(), hub.APIKeyRecord{
		ID:     "hub-bad-mode",
		Scopes: []string{"nvidia-nim"},
		ProviderScopes: map[hub.ProviderID]hub.ProviderKeyScope{
			"nvidia-nim": {Mode: "unknown_mode", Accounts: []string{"acct-1"}},
		},
	})
	if rec := doGateway(rt, "/v1/chat/completions", `{"model":"nvidia/nemotron-3-ultra-550b-a55b","messages":[{"role":"user","content":"hi"}]}`, badModeCtx); rec.Code != http.StatusForbidden {
		t.Fatalf("bad scope mode status = %d, want 403", rec.Code)
	}

	noMatchScopeCtx := hub.WithGatewayAPIKey(context.Background(), hub.APIKeyRecord{
		ID:     "hub-no-match",
		Scopes: []string{"nvidia-nim"},
		ProviderScopes: map[hub.ProviderID]hub.ProviderKeyScope{
			"nvidia-nim": {Mode: "accounts", Accounts: []string{"acct-missing"}},
		},
	})
	if rec := doGateway(rt, "/v1/chat/completions", `{"model":"nvidia/nemotron-3-ultra-550b-a55b","messages":[{"role":"user","content":"hi"}]}`, noMatchScopeCtx); rec.Code != http.StatusForbidden {
		t.Fatalf("unmatched scope status = %d, want 403", rec.Code)
	}

	// 8. All keys on cooldown -> 429 rate_limit_exceeded.
	rt.pool.RecordFailure("k1", "nvidia/nemotron-3-ultra-550b-a55b", ClassifiedError{
		Class:       ErrClassRateLimited,
		StatusCode:  http.StatusTooManyRequests,
		PenalizeKey: true,
		RetryAfter:  30 * time.Second,
		Message:     "rate limit",
	})
	if rec := doGateway(rt, "/v1/chat/completions", `{"model":"nvidia/nemotron-3-ultra-550b-a55b","messages":[{"role":"user","content":"hi"}]}`, nil); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("all keys on cooldown status = %d, want 429", rec.Code)
	}

	// 9. No enabled keys configured -> 503 no_keys.
	noKeysRaw := json.RawMessage(`{"strategy": "fill_first", "keys": []}`)
	noKeysRT, _, _ := newTestRuntime(t, spec, noKeysRaw, &stubExecutor{})
	noKeysRT.EnsureStarted()
	if rec := doGateway(noKeysRT, "/v1/chat/completions", `{"model":"nvidia/nemotron-3-ultra-550b-a55b","messages":[{"role":"user","content":"hi"}]}`, nil); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("no keys status = %d, want 503", rec.Code)
	}

	logs := snapshotRuntimeLogs(t, rt)
	wantChecks := []struct {
		status int
		proto  string
		substr string
		model  string
	}{
		{http.StatusBadRequest, string(protocolOpenAIChat), "empty request body", ""},
		{http.StatusRequestEntityTooLarge, string(protocolOpenAIChat), "request body exceeds limit", ""},
		{http.StatusBadRequest, string(protocolOpenAIChat), "invalid openai_chat payload", "nvidia/nemotron-3-ultra-550b-a55b"},
		{http.StatusBadRequest, TaskEmbedding, "invalid embedding payload", ""},
		{http.StatusForbidden, string(protocolOpenAIChat), "model resolution failed", "blocked-model"},
		{http.StatusForbidden, TaskEmbedding, "model resolution failed", "blocked-model"},
		{http.StatusForbidden, string(protocolOpenAIChat), "invalid key scope", "nvidia/nemotron-3-ultra-550b-a55b"},
		{http.StatusForbidden, string(protocolOpenAIChat), "insufficient key scope", "nvidia/nemotron-3-ultra-550b-a55b"},
		{http.StatusTooManyRequests, string(protocolOpenAIChat), "all eligible keys on cooldown", "nvidia/nemotron-3-ultra-550b-a55b"},
	}
	for _, want := range wantChecks {
		found := false
		for _, entry := range logs {
			if entry.Status == want.status && entry.Protocol == want.proto && strings.Contains(entry.Detail, want.substr) {
				if want.model != "" && entry.Model != want.model {
					t.Errorf("log entry model = %q, want %q (detail=%q)", entry.Model, want.model, entry.Detail)
				}
				if entry.Error == "" {
					t.Errorf("expected non-empty Error for status=%d detail=%q", want.status, entry.Detail)
				}
				found = true
				break
			}
		}
		if !found {
			t.Errorf("missing expected log entry status=%d proto=%q substr=%q; got logs=%+v", want.status, want.proto, want.substr, logs)
		}
	}

	noKeysLogs := snapshotRuntimeLogs(t, noKeysRT)
	foundNoKeys := false
	for _, entry := range noKeysLogs {
		if entry.Status == http.StatusServiceUnavailable && entry.Protocol == string(protocolOpenAIChat) && strings.Contains(entry.Detail, "no enabled keys available") {
			foundNoKeys = true
			break
		}
	}
	if !foundNoKeys {
		t.Errorf("missing 503 no_keys log entry; got logs=%+v", noKeysLogs)
	}
}
