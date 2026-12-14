package cloudflare

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"unified2api/internal/freekit"
	"unified2api/internal/hub"
	"unified2api/internal/security"
)

func TestCloudflareAuthFlattenReasoningPromotionNeuronsAndDetectAccount(t *testing.T) {
	var _ hub.Provider = (*Provider)(nil)
	var _ hub.SecretContributor = (*Provider)(nil)
	var _ hub.UpstreamSourceProvider = (*Provider)(nil)
	if _, ok := any((*Provider)(nil)).(hub.UpstreamRepoProvider); ok {
		t.Fatal("cloudflare MUST NOT implement hub.UpstreamRepoProvider")
	}
	if DocsURL == "" || GetKeyURL == "" {
		t.Fatal("DocsURL and GetKeyURL must be exported")
	}

	var seenPaths []string
	var seenHeaders []http.Header
	var seenBodies []map[string]any

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPaths = append(seenPaths, r.URL.Path)
		seenHeaders = append(seenHeaders, r.Header.Clone())

		if r.Method == http.MethodGet && r.URL.Path == "/client/v4/accounts" {
			if r.Header.Get("Authorization") != "Bearer cfat_detect_secret_99" &&
				(r.Header.Get("X-Auth-Email") != "cf@example.com" || r.Header.Get("X-Auth-Key") != "cfglobal_99") {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"success":false,"errors":[{"code":10000,"message":"auth error"}]}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"result": []map[string]any{
					{"id": "acct-cf-detected-1", "name": "Primary Workers Account"},
				},
			})
			return
		}

		if r.Method == http.MethodGet && strings.Contains(r.URL.Path, "/ai/models/search") {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"result": []map[string]any{
					{"name": "@cf/zai-org/glm-4.7-flash", "description": "GLM 4.7 Flash"},
				},
			})
			return
		}

		raw, _ := io.ReadAll(r.Body)
		var parsed map[string]any
		_ = json.Unmarshal(raw, &parsed)
		seenBodies = append(seenBodies, parsed)

		if strings.Contains(string(raw), "neuron-cap") && r.Header.Get("Authorization") == "Bearer cfat_bearer_1" {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"errors":[{"code":4006,"message":"Daily free allocation of 10000 neurons exceeded"}]}`))
			return
		}

		if stream, _ := parsed["stream"].(bool); stream {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = w.Write([]byte("data: {\"id\":\"s1\",\"choices\":[{\"delta\":{\"reasoning_content\":\"42\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": "cf-1",
			"choices": []map[string]any{{
				"message": map[string]any{
					"role":              "assistant",
					"content":           "",
					"reasoning_content": "The answer is 42.",
				},
				"finish_reason": "stop",
			}},
		})
	}))
	defer upstream.Close()

	dir := t.TempDir()
	provCfg, _ := json.Marshal(map[string]any{
		"base_url": upstream.URL + "/client/v4",
		"strategy": "fill_first",
		"keys": []map[string]any{
			{"id": "cf-bearer", "name": "CF Bearer", "api_key": "cfat_bearer_1", "account_id": "acct-1", "auth_type": "bearer"},
			{"id": "cf-global", "name": "CF Global", "api_key": "cfglobal_2", "account_id": "acct-2", "auth_type": "global", "email": "ops@example.com"},
		},
	})
	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub:     hub.HubConfig{DataDir: dir, Auth: hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60}},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"cloudflare": {Enabled: true, Config: provCfg},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatal(err)
	}
	sh, _ := freekit.NewSharedHub(nil, freekit.DefaultResilienceConfig())
	defer sh.Close()

	var logCapture bytes.Buffer
	p, err := NewProviderWithLogger(store, sh, nil, &logCapture)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown(context.Background())

	// 1. Null content -> "" and all-text content array flattened; multimodal image array preserved.
	// Reasoning-only answer NOT promoted when thinking is NOT explicitly disabled.
	reqNormal := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model": "@cf/zai-org/glm-4.7-flash",
		"messages": [
			{"role": "assistant", "content": null},
			{"role": "user", "content": [{"type": "text", "text": "Hello "}, {"type": "text", "text": "World"}]},
			{"role": "user", "content": [{"type": "text", "text": "Look"}, {"type": "image_url", "image_url": {"url": "https://example.com/a.png"}}]}
		]
	}`))
	recNormal := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(recNormal, reqNormal)
	if recNormal.Code != http.StatusOK {
		t.Fatalf("cf normal failed: %d %s", recNormal.Code, recNormal.Body.String())
	}
	var respNormal map[string]any
	_ = json.Unmarshal(recNormal.Body.Bytes(), &respNormal)
	msgNormal := respNormal["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if msgNormal["content"] != "" || msgNormal["reasoning_content"] != "The answer is 42." {
		t.Fatalf("must NOT promote reasoning when thinking not explicitly disabled: %+v", msgNormal)
	}
	sentMsgs := seenBodies[0]["messages"].([]any)
	if sentMsgs[0].(map[string]any)["content"] != "" {
		t.Fatalf("null content was not normalized to empty string: %+v", sentMsgs[0])
	}
	if sentMsgs[1].(map[string]any)["content"] != "Hello \nWorld" && sentMsgs[1].(map[string]any)["content"] != "Hello World" {
		t.Fatalf("all-text content array was not flattened to string: %+v", sentMsgs[1])
	}
	if _, isArr := sentMsgs[2].(map[string]any)["content"].([]any); !isArr {
		t.Fatalf("multimodal image array must stay array: %+v", sentMsgs[2])
	}
	// Background catalog refreshes may interleave with the chat call, so assert on
	// the first chat request rather than the first request of any kind.
	var firstChatPath string
	var firstChatHeaders http.Header
	for i, seen := range seenPaths {
		if strings.Contains(seen, "/ai/v1/chat/completions") {
			firstChatPath = seen
			firstChatHeaders = seenHeaders[i]
			break
		}
	}
	if firstChatPath != "/client/v4/accounts/acct-1/ai/v1/chat/completions" {
		t.Fatalf("unexpected Cloudflare chat path: %q (seen=%v)", firstChatPath, seenPaths)
	}
	if firstChatHeaders.Get("Authorization") != "Bearer cfat_bearer_1" {
		t.Fatalf("expected Bearer header for cf-bearer, got %v", firstChatHeaders)
	}

	// 2. promoteReasoningOnlyAnswer strictly when thinking explicitly disabled (sync + stream).
	reqDisabledSync := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model": "@cf/zai-org/glm-4.7-flash",
		"reasoning_effort": "none",
		"messages": [{"role": "user", "content": "hi"}]
	}`))
	recDisabledSync := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(recDisabledSync, reqDisabledSync)
	if recDisabledSync.Code != http.StatusOK {
		t.Fatalf("cf disabled thinking sync failed: %d", recDisabledSync.Code)
	}
	var respPromoted map[string]any
	_ = json.Unmarshal(recDisabledSync.Body.Bytes(), &respPromoted)
	msgPromoted := respPromoted["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)
	if msgPromoted["content"] != "The answer is 42." || msgPromoted["reasoning_content"] != nil {
		t.Fatalf("expected reasoning promoted to content when thinking disabled, got %+v", msgPromoted)
	}

	reqDisabledStream := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model": "@cf/zai-org/glm-4.7-flash",
		"enable_thinking": false,
		"stream": true,
		"messages": [{"role": "user", "content": "hi"}]
	}`))
	recDisabledStream := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(recDisabledStream, reqDisabledStream)
	if recDisabledStream.Code != http.StatusOK || !strings.Contains(recDisabledStream.Body.String(), `"content":"42"`) {
		t.Fatalf("expected stream reasoning promoted to content when enable_thinking=false, got code=%d body=%s", recDisabledStream.Code, recDisabledStream.Body.String())
	}

	// 3. 10K Neuron midnight UTC exhaustion rotates from cf-bearer to cf-global (testing X-Auth-Email + X-Auth-Key!).
	reqNeuron := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model": "@cf/zai-org/glm-4.7-flash",
		"messages": [{"role": "user", "content": "neuron-cap"}]
	}`))
	recNeuron := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(recNeuron, reqNeuron)
	if recNeuron.Code != http.StatusOK {
		t.Fatalf("expected failover to cf-global on 10K neuron exhaustion, got %d: %s", recNeuron.Code, recNeuron.Body.String())
	}
	lastH := seenHeaders[len(seenHeaders)-1]
	if lastH.Get("X-Auth-Email") != "ops@example.com" || lastH.Get("X-Auth-Key") != "cfglobal_2" {
		t.Fatalf("expected legacy Global X-Auth-Email + X-Auth-Key headers, got %v", lastH)
	}
	if cds := p.rt.Pool().CooldownSnapshot(); len(cds) == 0 || cds[0].Scope != "quota_group" {
		t.Fatalf("expected quota_group midnight UTC cooldown on cf-bearer, got %+v", cds)
	}

	// 4. POST /detect-account never logs or persists submitted token.
	admin := p.AdminHandler(hub.AdminDeps{})
	detRec := httptest.NewRecorder()
	admin.ServeHTTP(detRec, httptest.NewRequest(http.MethodPost, "/detect-account", strings.NewReader(`{"api_key":"cfat_detect_secret_99"}`)))
	if detRec.Code != http.StatusOK || !strings.Contains(detRec.Body.String(), "acct-cf-detected-1") {
		t.Fatalf("POST /detect-account failed: %d %s", detRec.Code, detRec.Body.String())
	}
	if strings.Contains(logCapture.String(), "cfat_detect_secret_99") {
		t.Fatal("POST /detect-account logged raw token!")
	}
	for _, s := range p.Secrets() {
		if s == "cfat_detect_secret_99" {
			t.Fatal("POST /detect-account persisted raw token!")
		}
	}
}

// TestCloudflareFetchModelsPaginatesAndFiltersTextGeneration covers Task 2B item 4:
// /ai/models/search is paginated (per_page=100, at most 10 pages, stopping on a short
// page or at result_info.total_pages); chat, embedding, and rerank models are kept
// with their task tag while image, speech, and translation models are dropped.
func TestCloudflareFetchModelsPaginatesAndFiltersTextGeneration(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.Contains(r.URL.Path, "/ai/models/search") {
			t.Errorf("unexpected path %q", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		page := r.URL.Query().Get("page")
		pages = append(pages, page+"/"+r.URL.Query().Get("per_page"))
		w.Header().Set("Content-Type", "application/json")
		switch page {
		case "1":
			items := make([]map[string]any, 0, 100)
			items = append(items, map[string]any{
				"name": "@cf/zai-org/glm-4.7-flash",
				"task": map[string]any{"name": "Text Generation"},
			})
			for i := 0; i < 99; i++ {
				items = append(items, map[string]any{
					"name": fmt.Sprintf("@cf/image-gen-%02d", i),
					"task": map[string]any{"name": "Text-to-Image"},
				})
			}
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success":     true,
				"result":      items,
				"result_info": map[string]any{"count": 100, "page": 1, "per_page": 100, "total_pages": 2},
			})
		case "2":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"success": true,
				"result": []map[string]any{
					{"name": "@cf/meta/llama-3.3-70b-instruct-fp8-fast", "task": map[string]any{"name": "text generation"}},
					{"name": "@cf/baai/bge-large-en-v1.5", "task": map[string]any{"name": "Text Embeddings"}},
				},
				"result_info": map[string]any{"count": 2, "page": 2, "per_page": 100, "total_pages": 2},
			})
		default:
			_ = json.NewEncoder(w).Encode(map[string]any{"success": true, "result": []map[string]any{}})
		}
	}))
	defer srv.Close()

	models, err := NewExecutor(security.NewRedactor()).FetchModels(context.Background(), srv.Client(), srv.URL+"/client/v4", freekit.KeyConfig{
		APIKey:    "cfat_pagination_test",
		AccountID: "acct-page",
	})
	if err != nil {
		t.Fatalf("FetchModels: %v", err)
	}
	ids := make([]string, 0, len(models))
	tasks := make(map[string]string, len(models))
	for _, m := range models {
		ids = append(ids, m.ID)
		tasks[m.ID] = m.Task
	}
	want := "@cf/zai-org/glm-4.7-flash,@cf/meta/llama-3.3-70b-instruct-fp8-fast,@cf/baai/bge-large-en-v1.5"
	if strings.Join(ids, ",") != want {
		t.Fatalf("kept models = %v, want %s", ids, want)
	}
	if tasks["@cf/baai/bge-large-en-v1.5"] != freekit.TaskEmbedding {
		t.Fatalf("embedding task = %q, want %q", tasks["@cf/baai/bge-large-en-v1.5"], freekit.TaskEmbedding)
	}
	if tasks["@cf/zai-org/glm-4.7-flash"] != "" {
		t.Fatalf("chat model task = %q, want empty", tasks["@cf/zai-org/glm-4.7-flash"])
	}
	if strings.Join(pages, ",") != "1/100,2/100" {
		t.Fatalf("requested pages = %v, want [1/100 2/100]", pages)
	}
}

// TestCloudflareFetchModelsStopsAtTotalPages proves a full page does not force an
// extra request when result_info.total_pages says the listing is complete.
func TestCloudflareFetchModelsStopsAtTotalPages(t *testing.T) {
	var pages []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		pages = append(pages, r.URL.Query().Get("page"))
		items := make([]map[string]any, 0, 100)
		for i := 0; i < 100; i++ {
			items = append(items, map[string]any{
				"name": fmt.Sprintf("@cf/audio-%02d", i),
				"task": map[string]any{"name": "Automatic Speech Recognition"},
			})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"success":     true,
			"result":      items,
			"result_info": map[string]any{"count": 100, "page": 1, "per_page": 100, "total_pages": 1},
		})
	}))
	defer srv.Close()

	models, err := NewExecutor(security.NewRedactor()).FetchModels(context.Background(), srv.Client(), srv.URL+"/client/v4", freekit.KeyConfig{
		APIKey:    "cfat_pagination_test",
		AccountID: "acct-page",
	})
	if err != nil {
		t.Fatalf("FetchModels: %v", err)
	}
	if len(models) != 0 {
		t.Fatalf("kept %d non-text models, want 0", len(models))
	}
	if strings.Join(pages, ",") != "1" {
		t.Fatalf("requested pages = %v, want exactly one page", pages)
	}
}

func TestClassifyWorkersAITaskDropsGuardClassifiers(t *testing.T) {
	if got := classifyWorkersAITask("Text Generation", "@cf/meta/llama-guard-3-8b"); got != "" {
		t.Fatalf("guard classifier classified as %q, want dropped", got)
	}
	if got := classifyWorkersAITask("Text Generation", "@cf/openai/gpt-oss-120b"); got != freekit.TaskChat {
		t.Fatalf("chat model classified as %q, want %q", got, freekit.TaskChat)
	}
	if got := classifyWorkersAITask("Text Embeddings", "@cf/baai/bge-large-en-v1.5"); got != freekit.TaskEmbedding {
		t.Fatalf("embedding model classified as %q, want %q", got, freekit.TaskEmbedding)
	}
}
