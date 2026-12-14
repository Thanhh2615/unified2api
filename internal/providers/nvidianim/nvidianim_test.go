package nvidianim

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"unified2api/internal/freekit"
	"unified2api/internal/hub"
	"unified2api/internal/security"
)

func TestNvidiaNIMSlotsToolIDNormalizeStripClampAndDegraded(t *testing.T) {
	var _ hub.Provider = (*Provider)(nil)
	var _ hub.SecretContributor = (*Provider)(nil)
	var _ hub.UpstreamSourceProvider = (*Provider)(nil)
	if _, ok := any((*Provider)(nil)).(hub.UpstreamRepoProvider); ok {
		t.Fatal("nvidia-nim MUST NOT implement hub.UpstreamRepoProvider")
	}
	if DocsURL == "" || GetKeyURL == "" {
		t.Fatal("DocsURL and GetKeyURL must be exported")
	}

	var mu sync.Mutex
	var lastReqBody map[string]any
	var k1InFlight atomic.Int32
	k1Hold := make(chan struct{})
	k1Entered := make(chan struct{}, 6)
	var k2Hits atomic.Int32

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/models") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": "nvidia/nemotron-3-ultra-550b-a55b"},
					{"id": "meta/llama-3.3-70b-instruct"},
				},
			})
			return
		}
		raw, _ := io.ReadAll(r.Body)
		var parsed map[string]any
		_ = json.Unmarshal(raw, &parsed)

		auth := r.Header.Get("Authorization")
		if strings.Contains(string(raw), "saturate-slots") && auth == "Bearer nvapi-1" {
			k1InFlight.Add(1)
			k1Entered <- struct{}{}
			<-k1Hold
			k1InFlight.Add(-1)
		}
		if strings.Contains(string(raw), "saturate-slots") && auth == "Bearer nvapi-2" {
			k2Hits.Add(1)
		}

		mu.Lock()
		lastReqBody = parsed
		mu.Unlock()

		if strings.Contains(string(raw), "trigger-degraded") && auth == "Bearer nvapi-1" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"status":400,"title":"Function 'nvidia/nemotron-3-ultra-550b-a55b' is DEGRADED"}`))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "nim-1",
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "nim-ok"}, "finish_reason": "stop"}},
		})
	}))
	defer upstream.Close()

	dir := t.TempDir()
	provCfg, _ := json.Marshal(map[string]any{
		"base_url":        upstream.URL,
		"strategy":        "fill_first",
		"default_rpm":     40,
		"max_concurrency": 6,
		"keys": []map[string]any{
			{"id": "nv1", "name": "NV 1", "api_key": "nvapi-1"},
			{"id": "nv2", "name": "NV 2", "api_key": "nvapi-2"},
		},
	})
	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub:     hub.HubConfig{DataDir: dir, Auth: hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60}},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"nvidia-nim": {Enabled: true, Config: provCfg},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	sh, _ := freekit.NewSharedHub(nil, freekit.DefaultResilienceConfig())
	defer sh.Close()

	p, err := NewProvider(store, sh, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown(context.Background())

	// 1. Tool call 9-char alphanumeric ID normalization, strip client_metadata/prompt_cache_key, clamp max_tokens.
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model": "meta/llama-3.3-70b-instruct",
		"max_tokens": 999999,
		"prompt_cache_key": "cache-key-abc",
		"client_metadata": {"app": "test"},
		"messages": [
			{"role": "user", "content": "go"},
			{"role": "assistant", "tool_calls": [{"id": "call_very_long_anthropic_or_openai_id_123", "type": "function", "function": {"name": "ping", "arguments": "{}"}}]},
			{"role": "tool", "tool_call_id": "call_very_long_anthropic_or_openai_id_123", "name": "ping", "content": "pong"}
		]
	}`))
	rec := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("nvidia-nim failed: %d %s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	body := lastReqBody
	mu.Unlock()
	if _, hasMeta := body["client_metadata"]; hasMeta {
		t.Fatal("client_metadata must be stripped")
	}
	if _, hasCache := body["prompt_cache_key"]; hasCache {
		t.Fatal("prompt_cache_key must be stripped")
	}
	if mt, _ := body["max_tokens"].(float64); mt > 8192 || mt <= 0 {
		t.Fatalf("expected max_tokens clamped to <= 8192 for meta/llama-3.3-70b-instruct, got %v", body["max_tokens"])
	}
	msgs := body["messages"].([]any)
	tcID := msgs[1].(map[string]any)["tool_calls"].([]any)[0].(map[string]any)["id"].(string)
	toolCallID := msgs[2].(map[string]any)["tool_call_id"].(string)
	alnum9 := regexp.MustCompile(`^[a-zA-Z0-9]{9}$`)
	if !alnum9.MatchString(tcID) || tcID != toolCallID {
		t.Fatalf("tool_call IDs must be matching 9-char alphanumeric, got tcID=%q toolCallID=%q", tcID, toolCallID)
	}

	// 2. Concurrency-6 non-blocking slot guard rotates 7th concurrent request immediately to nv2!
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"nvidia/nemotron-3-ultra-550b-a55b","messages":[{"role":"user","content":"saturate-slots"}]}`))
			p.GatewayHandler().ServeHTTP(httptest.NewRecorder(), r)
		}()
		<-k1Entered
	}
	r7 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"nvidia/nemotron-3-ultra-550b-a55b","messages":[{"role":"user","content":"saturate-slots"}]}`))
	rec7 := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(rec7, r7)
	close(k1Hold)
	wg.Wait()
	if rec7.Code != http.StatusOK || k2Hits.Load() != 1 {
		t.Fatalf("7th concurrent request should rotate immediately to nv2, got code=%d k2Hits=%d", rec7.Code, k2Hits.Load())
	}

	// 3. 400 "Function ... DEGRADED" -> ModelScoped ErrClassModelCapacity (cools nv1 for nemotron only, rotates to nv2, leaves llama unblocked on nv1).
	reqDeg := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"nvidia/nemotron-3-ultra-550b-a55b","messages":[{"role":"user","content":"trigger-degraded"}]}`))
	recDeg := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(recDeg, reqDeg)
	if recDeg.Code != http.StatusOK {
		t.Fatalf("DEGRADED failover failed: %d %s", recDeg.Code, recDeg.Body.String())
	}
	cds := p.rt.Pool().CooldownSnapshot()
	if len(cds) != 1 || cds[0].Scope != "key_model" || cds[0].KeyID != "nv1" || cds[0].Model != "nvidia/nemotron-3-ultra-550b-a55b" {
		t.Fatalf("expected ModelScoped cooldown on nv1 for nemotron, got %+v", cds)
	}
	candsLlama, _ := p.rt.Pool().AcquireOrder(freekit.AcquireOptions{Model: "meta/llama-3.3-70b-instruct"})
	if len(candsLlama) != 2 {
		t.Fatalf("expected nv1 unblocked for other models, got %d candidates", len(candsLlama))
	}

	// 4. /models refresh.
	admin := p.AdminHandler(hub.AdminDeps{})
	refRec := httptest.NewRecorder()
	admin.ServeHTTP(refRec, httptest.NewRequest(http.MethodPost, "/models/refresh", strings.NewReader(`{}`)))
	if refRec.Code != http.StatusOK || !strings.Contains(refRec.Body.String(), "nvidia/nemotron-3-ultra-550b-a55b") {
		t.Fatalf("nvidia-nim /models/refresh failed: %d %s", refRec.Code, refRec.Body.String())
	}
	_ = time.Second
}

// TestNvidiaFetchModelsKeepsOnlyChatModels covers Task 2B item 6: the NIM /models
// endpoint also publishes embeddings, rerankers, OCR/parsing, diffusion and science
// models; only chat models may enter the catalog.
func TestNvidiaFetchModelsKeepsOnlyChatModels(t *testing.T) {
	chatIDs := []string{
		"nvidia/nemotron-3-ultra-550b-a55b",
		"nvidia/llama-3.3-nemotron-super-49b-v1.5",
		"meta/llama-3.3-70b-instruct",
		"deepseek-ai/deepseek-r1",
		"qwen/qwen3-235b-a22b",
	}
	nonChatIDs := []string{
		"nvidia/nv-embed-v1",
		"nvidia/rerank-qa-mistral-4b",
		"nvidia/clip-vit-large-patch14",
		"nvidia/ocdrnet",
		"nvidia/nemotron-parse",
		"ai/deplot",
		"stabilityai/stable-diffusion-xl",
		"stabilityai/sdxl-turbo",
		"black-forest-labs/flux.1-schnell",
		"nvidia/corrdiff",
		"nvidia/fourcastnet",
		"nvidia/alphafold",
		"nvidia/boltz-1",
		"nvidia/evo2-40b",
		"esm2-650m",
		"nvidia/llama-3.1-nemotron-safety-guard-8b-v3",
		"nvidia/nemotron-3.5-content-safety",
		"fastino/gliner2-pii",
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			t.Errorf("unexpected path %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		data := make([]map[string]any, 0, len(chatIDs)+len(nonChatIDs))
		for _, id := range append(append([]string{}, chatIDs...), nonChatIDs...) {
			data = append(data, map[string]any{"id": id})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"data": data})
	}))
	defer srv.Close()

	models, err := NewExecutor(security.NewRedactor()).FetchModels(context.Background(), srv.Client(), srv.URL, freekit.KeyConfig{APIKey: "nvapi_test"})
	if err != nil {
		t.Fatalf("FetchModels: %v", err)
	}
	got := make(map[string]bool, len(models))
	for _, m := range models {
		got[m.ID] = true
	}
	for _, id := range chatIDs {
		if !got[id] {
			t.Fatalf("chat model %q was filtered out (kept=%v)", id, got)
		}
	}
	for _, id := range nonChatIDs {
		if got[id] {
			t.Fatalf("non-chat model %q leaked into the catalog", id)
		}
	}
	if len(models) != len(chatIDs) {
		t.Fatalf("kept %d models, want %d: %v", len(models), len(chatIDs), got)
	}
	// An explicit exposed_models override still resolves even though the id is
	// absent from the catalog.
	store := freekit.NewCatalogStore(freekit.ProviderNvidiaNIM)
	if resolved, ok := store.ResolveModel("nvidia/nv-embed-v1", freekit.ProviderConfig{ExposedModels: []string{"nvidia/nv-embed-v1"}}); !ok || resolved != "nvidia/nv-embed-v1" {
		t.Fatalf("exposed_models override = (%q, %v)", resolved, ok)
	}
}
