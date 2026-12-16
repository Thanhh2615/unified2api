package hub_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"unified2api/internal/compression"
	"unified2api/internal/freekit"
	"unified2api/internal/hub"
	"unified2api/internal/providers/chatgpt"
	"unified2api/internal/providers/claude"
	clauderepo "unified2api/internal/providers/claude/repository"
	"unified2api/internal/providers/cloudflare"
	"unified2api/internal/providers/cmdcode"
	"unified2api/internal/providers/codebuddy"
	"unified2api/internal/providers/gemini"
	"unified2api/internal/providers/nvidianim"
	"unified2api/internal/providers/opencode"
	"unified2api/internal/providers/openrouter"
	"unified2api/internal/security"
)

type capturedUpstreamRequest struct {
	Path                   string
	Body                   []byte
	ContentLength          int64
	ContentLengthHeader    string
	TransferEncoding       []string
	TransferEncodingHeader string
	CompressionHeader      string
	SessionHeader          string
}

type integrationMockProvider struct {
	id           hub.ProviderID
	name         string
	enabled      bool
	maxBodyBytes int64
	modelID      string
	extraPath    string
	tasks        map[string]bool

	mu       sync.Mutex
	calls    int
	captured capturedUpstreamRequest
}

func (p *integrationMockProvider) ID() hub.ProviderID             { return p.id }
func (p *integrationMockProvider) Name() string                   { return p.name }
func (p *integrationMockProvider) Enabled() bool                  { return p.enabled }
func (p *integrationMockProvider) MaxBodyBytes() int64            { return p.maxBodyBytes }
func (p *integrationMockProvider) Shutdown(context.Context) error { return nil }

func (p *integrationMockProvider) Models(context.Context) ([]hub.ProviderModel, error) {
	return []hub.ProviderModel{
		{ID: p.modelID, Name: p.modelID, OwnedBy: string(p.id), Provider: p.id},
	}, nil
}

func (p *integrationMockProvider) HandlesModel(_ context.Context, modelID string) bool {
	return modelID == p.modelID || modelID == "custom-9p-model" || modelID == "claude-sonnet-4" || modelID == "gpt-4o"
}

func (p *integrationMockProvider) Status(context.Context) hub.ProviderStatus {
	return hub.ProviderStatus{
		ID:           p.id,
		Name:         p.name,
		Enabled:      p.enabled,
		Status:       "ok",
		ModelsCount:  1,
		MaxBodyBytes: p.maxBodyBytes,
	}
}

func (p *integrationMockProvider) AdminHandler(hub.AdminDeps) http.Handler {
	return http.NotFoundHandler()
}

func (p *integrationMockProvider) HandlesTask(_ context.Context, _ string, task string) bool {
	return p.tasks[task]
}

func (p *integrationMockProvider) RegisterGatewayRoutes(mux *http.ServeMux) {
	if p.extraPath != "" {
		mux.Handle(p.extraPath, p.GatewayHandler())
	}
}

func (p *integrationMockProvider) GatewayHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		p.mu.Lock()
		p.calls++
		p.captured = capturedUpstreamRequest{
			Path:                   r.URL.Path,
			Body:                   body,
			ContentLength:          r.ContentLength,
			ContentLengthHeader:    r.Header.Get("Content-Length"),
			TransferEncoding:       slices.Clone(r.TransferEncoding),
			TransferEncodingHeader: r.Header.Get("Transfer-Encoding"),
			CompressionHeader:      r.Header.Get(hub.CompressionHeaderName),
			SessionHeader:          r.Header.Get(hub.SessionHeaderName),
		}
		p.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprintf(w, `{"provider":%q,"ok":true}`, string(p.id))
	})
}

func (p *integrationMockProvider) lastCapture() (int, capturedUpstreamRequest) {
	p.mu.Lock()
	defer p.mu.Unlock()
	cp := p.captured
	cp.Body = slices.Clone(cp.Body)
	cp.TransferEncoding = slices.Clone(cp.TransferEncoding)
	return p.calls, cp
}

type integrationCountingReader struct {
	r io.Reader
	n int
}

func (c *integrationCountingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func parseHeaderTokens(hdr string) (orig int, comp int, ok bool) {
	idx := strings.Index(hdr, "tokens=")
	if idx < 0 {
		return 0, 0, false
	}
	rest := hdr[idx+len("tokens="):]
	if semi := strings.IndexByte(rest, ';'); semi >= 0 {
		rest = rest[:semi]
	}
	left, right, cutOK := strings.Cut(strings.TrimSpace(rest), "->")
	if !cutOK {
		return 0, 0, false
	}
	a, errA := strconv.Atoi(strings.TrimSpace(left))
	b, errB := strconv.Atoi(strings.TrimSpace(right))
	if errA != nil || errB != nil {
		return 0, 0, false
	}
	return a, b, true
}

func buildCodingAgentENAndVIPayloads(t *testing.T, model string) (chatBody, respBody, anthBody []byte) {
	t.Helper()
	// Combine verbose English + Vietnamese filler prose (for Caveman EN & VI)
	// AND noisy CLI tool output (for RTK).
	noisyGitStatus := strings.Join([]string{
		"On branch main",
		"Your branch is up to date with 'origin/main'.",
		"",
		"Changes not staged for commit:",
		"  (use \"git add <file>...\" to update what will be committed)",
		"  (use \"git restore <file>...\" to discard changes in working directory)",
		"\tmodified:   internal/hub/router.go",
		"\tmodified:   internal/hub/auth.go",
		"\tmodified:   internal/compression/pipeline.go",
		"\tmodified:   internal/compression/rtk_filter.go",
		"",
		"Untracked files:",
		"  (use \"git add <file>...\" to include in what will be committed)",
		"\tinternal/hub/all_providers_integration_test.go",
		"",
		"no changes added to commit (use \"git add\" and/or \"git commit -a\")",
	}, "\n")

	enProse := "Please basically make sure that in order to actually understand the very verbose gateway diagnostic report, you should really carefully inspect every single redundant filler phrase and explain the root cause clearly."
	viProse := "Bạn vui lòng thực sự kiểm tra lại chi tiết giúp mình các thay đổi ở trên một cách cẩn thận nhé, nói chung là thực ra chúng ta cần tối ưu hóa toàn bộ hệ thống định tuyến và bảo mật."

	chatPayload := map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "system", "content": "You are a concise engineering assistant."},
			{"role": "user", "content": enProse + " " + viProse},
			{"role": "assistant", "content": "Checking git status now."},
			{"role": "tool", "tool_call_id": "call_git_1", "name": "bash", "content": "$ git status\n" + noisyGitStatus},
			{"role": "user", "content": "Please basically summarize the modified files and explain what we should test next."},
		},
	}
	respPayload := map[string]any{
		"model":        model,
		"instructions": "You are a concise engineering assistant.",
		"input": []map[string]any{
			{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": enProse + " " + viProse}}},
			{"type": "function_call_output", "call_id": "fc_git_1", "output": "$ git status\n" + noisyGitStatus},
			{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "Please basically summarize the modified files."}}},
		},
	}
	anthPayload := map[string]any{
		"model":      model,
		"max_tokens": 512,
		"system":     "You are a concise engineering assistant.",
		"messages": []map[string]any{
			{"role": "user", "content": []map[string]any{
				{"type": "text", "text": enProse + " " + viProse},
				{"type": "tool_result", "tool_use_id": "toolu_git_1", "content": "$ git status\n" + noisyGitStatus},
			}},
			{"role": "assistant", "content": "I have inspected the git status output."},
			{"role": "user", "content": "Please basically summarize the modified files in Vietnamese and English."},
		},
	}

	var err error
	if chatBody, err = json.Marshal(chatPayload); err != nil {
		t.Fatalf("marshal chat: %v", err)
	}
	if respBody, err = json.Marshal(respPayload); err != nil {
		t.Fatalf("marshal responses: %v", err)
	}
	if anthBody, err = json.Marshal(anthPayload); err != nil {
		t.Fatalf("marshal anthropic: %v", err)
	}
	return chatBody, respBody, anthBody
}

func TestAll9Providers_GatewayCompressionEndToEnd(t *testing.T) {
	allNine := []struct {
		id    hub.ProviderID
		name  string
		model string
	}{
		{"opencode", "OpenCode", "opencode-model-1"},
		{"claude", "Claude", "claude-model-1"},
		{"cmdcode", "CmdCode", "cmdcode-model-1"},
		{"codebuddy", "CodeBuddy", "codebuddy-model-1"},
		{"chatgpt", "ChatGPT", "chatgpt-model-1"},
		{"gemini", "Gemini", "gemini-model-1"},
		{"openrouter", "OpenRouter", "openrouter-model-1"},
		{"cloudflare", "Cloudflare", "cloudflare-model-1"},
		{hub.ProviderID(freekit.ProviderNvidiaNIM), "NVIDIA NIM", "nvidianim-model-1"},
	}

	dir := t.TempDir()
	compCfg := compression.DefaultConfig()
	compCfg.Enabled = true
	compCfg.ActiveComboID = "coding-agent"
	compCfg.AllowRequestHeaderOverride = true
	compCfg.Guardrails.LiveZone.Enabled = false // Keep global LiveZone off to verify gemini ForceLiveZone.

	providersCfg := make(map[hub.ProviderID]hub.ProviderEntry, len(allNine))
	priority := make([]hub.ProviderID, 0, len(allNine))
	for _, spec := range allNine {
		providersCfg[spec.id] = hub.ProviderEntry{Enabled: true, Config: json.RawMessage(`{}`)}
		priority = append(priority, spec.id)
	}

	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir:     dir,
			Auth:        hub.AuthConfig{Username: "admin", Password: "all9-e2e-password-11", SessionTTLMinutes: 60},
			Compression: &compCfg,
			Routing: hub.RoutingConfig{
				DefaultProvider: "opencode",
				Priority:        priority,
			},
			APIKeys: []hub.APIKeyRecord{
				{ID: "k-all9", Name: "all-9", Key: "sk-all9-main", Scopes: []string{"*"}, Enabled: true},
				{
					ID:          "k-off",
					Name:        "key-off",
					Key:         "sk-all9-off",
					Scopes:      []string{"*"},
					Enabled:     true,
					Compression: &compression.KeyOverride{Mode: "off"},
				},
				{
					ID:          "k-deleted-combo",
					Name:        "key-deleted-combo",
					Key:         "sk-all9-deleted-combo",
					Scopes:      []string{"*"},
					Enabled:     true,
					Compression: &compression.KeyOverride{Mode: "combo", ComboID: "deleted-missing-combo"},
				},
			},
		},
		Providers: providersCfg,
	}, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	compSvc, err := compression.NewService(store.DataDir(), store.CompressionConfig, nil)
	if err != nil {
		t.Fatalf("compression.NewService: %v", err)
	}
	t.Cleanup(func() { _ = compSvc.Close() })

	reg := hub.NewRegistry()
	mocks := make(map[hub.ProviderID]*integrationMockProvider, len(allNine))
	for _, spec := range allNine {
		mp := &integrationMockProvider{
			id:           spec.id,
			name:         spec.name,
			enabled:      true,
			maxBodyBytes: 8 << 20,
			modelID:      spec.model,
		}
		if spec.id == "opencode" {
			mp.extraPath = "/v1/systemone"
		}
		if spec.id == "cloudflare" {
			mp.tasks = map[string]bool{
				hub.GatewayTaskEmbedding: true,
				hub.GatewayTaskRerank:    true,
			}
		}
		mocks[spec.id] = mp
		if err := reg.Register(mp); err != nil {
			t.Fatalf("Register(%s): %v", spec.id, err)
		}
	}

	router := hub.NewGatewayRouterWithExtras(store, reg, hub.NewKeyStore(store), nil, hub.GatewayExtras{
		Compression: compSvc,
	})

	// 1. All 9 providers across /<provider>/v1/chat/completions, /<provider>/v1/responses,
	//    /<provider>/v1/messages, and inline <provider>/<model> with coding-agent (RTK + Caveman EN & VI).
	t.Run("all_9_providers_all_protocols_and_inline_coding_agent", func(t *testing.T) {
		for _, spec := range allNine {
			mp := mocks[spec.id]
			chatBody, respBody, anthBody := buildCodingAgentENAndVIPayloads(t, spec.model)
			inlineChatBody, _, _ := buildCodingAgentENAndVIPayloads(t, string(spec.id)+"/"+spec.model)

			endpoints := []struct {
				name   string
				target string
				body   []byte
			}{
				{"explicit_chat", "/" + string(spec.id) + "/v1/chat/completions", chatBody},
				{"explicit_responses", "/" + string(spec.id) + "/v1/responses", respBody},
				{"explicit_messages", "/" + string(spec.id) + "/v1/messages", anthBody},
				{"inline_prefix_chat", "/v1/chat/completions", inlineChatBody},
			}

			for _, ep := range endpoints {
				req := httptest.NewRequest(http.MethodPost, ep.target, bytes.NewReader(ep.body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Authorization", "Bearer sk-all9-main")
				req.Header.Set("Content-Length", strconv.Itoa(len(ep.body)))
				req.TransferEncoding = []string{"chunked"}
				req.Header.Set("Transfer-Encoding", "chunked")
				req.Header.Set(hub.CompressionHeaderName, "coding-agent")
				req.Header.Set(hub.SessionHeaderName, "sess-all9-"+string(spec.id))

				rec := httptest.NewRecorder()
				router.ServeHTTP(rec, req)
				if rec.Code != http.StatusOK {
					t.Fatalf("%s/%s status = %d: %s", spec.id, ep.name, rec.Code, rec.Body.String())
				}
				if gotProv := rec.Header().Get("X-Unified2API-Provider"); gotProv != string(spec.id) {
					t.Fatalf("%s/%s X-Unified2API-Provider = %q, want %q", spec.id, ep.name, gotProv, spec.id)
				}
				compHdr := rec.Header().Get(hub.CompressionHeaderName)
				origTok, compTok, parsedOK := parseHeaderTokens(compHdr)
				if !parsedOK || origTok <= 0 || compTok >= origTok || !strings.Contains(compHdr, "saved=") {
					t.Fatalf("%s/%s expected token savings in %s header, got %q", spec.id, ep.name, hub.CompressionHeaderName, compHdr)
				}

				_, capReq := mp.lastCapture()
				if len(capReq.Body) == 0 || len(capReq.Body) >= len(ep.body) {
					t.Fatalf("%s/%s forwarded body did not shrink: orig=%d got=%d", spec.id, ep.name, len(ep.body), len(capReq.Body))
				}
				if capReq.ContentLength != int64(len(capReq.Body)) {
					t.Fatalf("%s/%s ContentLength=%d, want actual body len %d", spec.id, ep.name, capReq.ContentLength, len(capReq.Body))
				}
				if capReq.ContentLengthHeader != "" {
					t.Fatalf("%s/%s stale Content-Length header leaked upstream: %q", spec.id, ep.name, capReq.ContentLengthHeader)
				}
				if len(capReq.TransferEncoding) != 0 || capReq.TransferEncodingHeader != "" {
					t.Fatalf("%s/%s Transfer-Encoding leaked upstream: slice=%v hdr=%q", spec.id, ep.name, capReq.TransferEncoding, capReq.TransferEncodingHeader)
				}
				if capReq.CompressionHeader != "" || capReq.SessionHeader != "" {
					t.Fatalf("%s/%s internal headers leaked upstream: comp=%q sess=%q", spec.id, ep.name, capReq.CompressionHeader, capReq.SessionHeader)
				}
			}
		}
	})

	// 2. Gemini automatic ForceLiveZone multi-turn prefix freeze (even with global LiveZone disabled).
	t.Run("gemini_auto_force_livezone_multiturn", func(t *testing.T) {
		turn1, _ := json.Marshal(map[string]any{
			"model": "gemini-model-1",
			"messages": []map[string]any{
				{"role": "system", "content": "You are a concise Gemini assistant."},
				{"role": "user", "content": "Please basically explain how prefix freeze works in multi-turn chat sessions."},
			},
		})
		turn2, _ := json.Marshal(map[string]any{
			"model": "gemini-model-1",
			"messages": []map[string]any{
				{"role": "system", "content": "You are a concise Gemini assistant."},
				{"role": "user", "content": "Please basically explain how prefix freeze works in multi-turn chat sessions."},
				{"role": "assistant", "content": "Prefix freeze keeps previous turns byte-identical for cache hits."},
				{"role": "user", "content": "Please basically verify that turn two really actually compresses only this latest user prompt cleanly."},
			},
		})
		postGem := func(target, sess string, body []byte) *httptest.ResponseRecorder {
			req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer sk-all9-main")
			req.Header.Set(hub.SessionHeaderName, sess)
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec
		}

		r1 := postGem("/gemini/v1/chat/completions", "sess-gem-lz-1", turn1)
		if r1.Code != http.StatusOK || strings.Contains(r1.Header().Get(hub.CompressionHeaderName), "livezone=hit") {
			t.Fatalf("gemini turn 1 unexpected: code=%d hdr=%q", r1.Code, r1.Header().Get(hub.CompressionHeaderName))
		}
		r2 := postGem("/gemini/v1/chat/completions", "sess-gem-lz-1", turn2)
		if r2.Code != http.StatusOK || !strings.Contains(r2.Header().Get(hub.CompressionHeaderName), "livezone=hit") {
			t.Fatalf("gemini turn 2 expected automatic livezone=hit, got code=%d hdr=%q", r2.Code, r2.Header().Get(hub.CompressionHeaderName))
		}

		// Non-gemini provider with global LiveZone disabled MUST NOT auto-freeze.
		oc1 := postGem("/opencode/v1/chat/completions", "sess-oc-nolz-1", turn1)
		oc2 := postGem("/opencode/v1/chat/completions", "sess-oc-nolz-1", turn2)
		if oc1.Code != http.StatusOK || oc2.Code != http.StatusOK || strings.Contains(oc2.Header().Get(hub.CompressionHeaderName), "livezone=hit") {
			t.Fatalf("opencode should not auto-force LiveZone: code2=%d hdr2=%q", oc2.Code, oc2.Header().Get(hub.CompressionHeaderName))
		}
	})

	// 3. Adaptive Context Budget escalating live traffic for policy=absolute AND policy=reserve-output.
	t.Run("adaptive_context_budget_live_escalation", func(t *testing.T) {
		longProse := strings.Repeat("Please basically make sure that in order to actually understand the entire infrastructure setup you really review every verbose filler phrase carefully. ", 45)
		send := func(target string, payload map[string]any) *httptest.ResponseRecorder {
			raw, _ := json.Marshal(payload)
			req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer sk-all9-main")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec
		}

		// Policy: absolute (unknown model -> ModelContextLimit=0, still escalates!).
		if _, err := store.UpdateHub(func(h *hub.HubConfig) error {
			h.Compression.ActiveComboID = "safe-lossless"
			h.Compression.ContextBudget = compression.ContextBudgetConfig{
				Mode:           "floor",
				Policy:         "absolute",
				AbsoluteBudget: 1024,
			}
			return nil
		}); err != nil {
			t.Fatalf("UpdateHub absolute: %v", err)
		}
		absRec := send("/opencode/v1/chat/completions", map[string]any{
			"model":    "custom-9p-model",
			"messages": []map[string]any{{"role": "user", "content": longProse}},
		})
		if absRec.Code != http.StatusOK || !strings.Contains(absRec.Header().Get(hub.CompressionHeaderName), "source=adaptive") {
			t.Fatalf("absolute adaptive escalation failed: code=%d hdr=%q", absRec.Code, absRec.Header().Get(hub.CompressionHeaderName))
		}

		// Policy: reserve-output with inferred model context window (claude-sonnet-4 = 200k, gpt-4o = 128k).
		if _, err := store.UpdateHub(func(h *hub.HubConfig) error {
			h.Compression.ContextBudget = compression.ContextBudgetConfig{
				Mode:          "floor",
				Policy:        "reserve-output",
				OutputReserve: 4096,
				SafetyMargin:  1024,
			}
			return nil
		}); err != nil {
			t.Fatalf("UpdateHub reserve-output: %v", err)
		}
		claudeRec := send("/claude/v1/messages", map[string]any{
			"model":      "claude-sonnet-4",
			"max_tokens": 198500,
			"messages":   []map[string]any{{"role": "user", "content": longProse}},
		})
		if claudeRec.Code != http.StatusOK || !strings.Contains(claudeRec.Header().Get(hub.CompressionHeaderName), "source=adaptive") {
			t.Fatalf("reserve-output claude-sonnet-4 failed: code=%d hdr=%q", claudeRec.Code, claudeRec.Header().Get(hub.CompressionHeaderName))
		}
		gptRec := send("/opencode/v1/chat/completions", map[string]any{
			"model":      "gpt-4o",
			"max_tokens": 126500,
			"messages":   []map[string]any{{"role": "user", "content": longProse}},
		})
		if gptRec.Code != http.StatusOK || !strings.Contains(gptRec.Header().Get(hub.CompressionHeaderName), "source=adaptive") {
			t.Fatalf("reserve-output gpt-4o failed: code=%d hdr=%q", gptRec.Code, gptRec.Header().Get(hub.CompressionHeaderName))
		}

		// Restore ContextBudget to off for remaining subtests.
		_, _ = store.UpdateHub(func(h *hub.HubConfig) error {
			h.Compression.ActiveComboID = "coding-agent"
			h.Compression.ContextBudget.Mode = "off"
			return nil
		})
	})

	// 4. Non-inference endpoints bypass compression completely.
	t.Run("non_inference_endpoints_bypass", func(t *testing.T) {
		doReq := func(method, target string, body []byte) *httptest.ResponseRecorder {
			var rdr io.Reader
			if body != nil {
				rdr = bytes.NewReader(body)
			}
			req := httptest.NewRequest(method, target, rdr)
			req.Header.Set("Authorization", "Bearer sk-all9-main")
			if body != nil {
				req.Header.Set("Content-Type", "application/json")
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			return rec
		}

		// GET /v1/models
		if rec := doReq(http.MethodGet, "/v1/models", nil); rec.Code != http.StatusOK || rec.Header().Get(hub.CompressionHeaderName) != "" {
			t.Fatalf("GET /v1/models bypass failed: code=%d hdr=%q", rec.Code, rec.Header().Get(hub.CompressionHeaderName))
		}
		// POST /v1/embeddings
		embBody := []byte(`{"model":"cloudflare-model-1","input":"` + strings.Repeat("Please basically repeat this embedding text ", 20) + `"}`)
		if rec := doReq(http.MethodPost, "/v1/embeddings", embBody); rec.Code != http.StatusOK || rec.Header().Get(hub.CompressionHeaderName) != "" {
			t.Fatalf("POST /v1/embeddings bypass failed: code=%d hdr=%q body=%s", rec.Code, rec.Header().Get(hub.CompressionHeaderName), rec.Body.String())
		}
		if _, capEmb := mocks["cloudflare"].lastCapture(); !bytes.Equal(capEmb.Body, embBody) {
			t.Fatalf("POST /v1/embeddings body was mutated")
		}
		// POST /v1/rerank
		rerankBody := []byte(`{"model":"cloudflare-model-1","query":"test","documents":["Please basically check doc one","Please basically check doc two"]}`)
		if rec := doReq(http.MethodPost, "/v1/rerank", rerankBody); rec.Code != http.StatusOK || rec.Header().Get(hub.CompressionHeaderName) != "" {
			t.Fatalf("POST /v1/rerank bypass failed: code=%d hdr=%q body=%s", rec.Code, rec.Header().Get(hub.CompressionHeaderName), rec.Body.String())
		}
		if _, capRR := mocks["cloudflare"].lastCapture(); !bytes.Equal(capRR.Body, rerankBody) {
			t.Fatalf("POST /v1/rerank body was mutated")
		}
		// POST /v1/messages/count_tokens
		countBody := []byte(`{"model":"claude-model-1","messages":[{"role":"user","content":"Please basically count these tokens accurately."}]}`)
		if rec := doReq(http.MethodPost, "/v1/messages/count_tokens", countBody); rec.Code != http.StatusOK || rec.Header().Get(hub.CompressionHeaderName) != "" {
			t.Fatalf("POST /v1/messages/count_tokens bypass failed: code=%d hdr=%q body=%s", rec.Code, rec.Header().Get(hub.CompressionHeaderName), rec.Body.String())
		}
		// POST /v1/systemone (extra route)
		sysOneBody := []byte(`{"messages":[{"role":"user","content":"Please basically do not touch systemone"}]}`)
		if rec := doReq(http.MethodPost, "/v1/systemone", sysOneBody); rec.Code != http.StatusOK || rec.Header().Get(hub.CompressionHeaderName) != "" {
			t.Fatalf("POST /v1/systemone bypass failed: code=%d hdr=%q", rec.Code, rec.Header().Get(hub.CompressionHeaderName))
		}
		if _, capSO := mocks["opencode"].lastCapture(); !bytes.Equal(capSO.Body, sysOneBody) {
			t.Fatalf("POST /v1/systemone body was mutated")
		}
	})

	// 5. KeyOverride{Mode:"off"} preserves tight MaxBodyBytes & deleted combo fails closed at Layer 3.
	t.Run("key_off_tight_max_body_and_deleted_combo_fail_closed", func(t *testing.T) {
		prevCap := mocks["claude"].maxBodyBytes
		mocks["claude"].maxBodyBytes = 128
		defer func() { mocks["claude"].maxBodyBytes = prevCap }()

		huge := []byte(`{"model":"claude-model-1","messages":[{"role":"user","content":"` + strings.Repeat("x", 64<<10) + `"}]}`)
		cr := &integrationCountingReader{r: bytes.NewReader(huge)}
		req := httptest.NewRequest(http.MethodPost, "/claude/v1/messages", cr)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sk-all9-off")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("key-off oversized body status = %d, want 413", rec.Code)
		}
		if cr.n > 4096 {
			t.Fatalf("key-off read %d bytes instead of stopping at tight 128-byte MaxBodyBytes", cr.n)
		}

		// Deleted combo pinned on API key MUST fail closed to lossless api-key plan
		// and NEVER fall through to RequestHeader: allow-lossy.
		proseOnly, _ := json.Marshal(map[string]any{
			"model": "opencode-model-1",
			"messages": []map[string]any{
				{"role": "user", "content": "Please basically make sure that in order to actually verify fail-closed lossless behavior you really check every single redundant filler word here."},
			},
		})
		reqDel := httptest.NewRequest(http.MethodPost, "/opencode/v1/chat/completions", bytes.NewReader(proseOnly))
		reqDel.Header.Set("Content-Type", "application/json")
		reqDel.Header.Set("Authorization", "Bearer sk-all9-deleted-combo")
		reqDel.Header.Set(hub.CompressionHeaderName, "allow-lossy")
		recDel := httptest.NewRecorder()
		router.ServeHTTP(recDel, reqDel)
		if recDel.Code != http.StatusOK {
			t.Fatalf("deleted-combo request failed: %d %s", recDel.Code, recDel.Body.String())
		}
		hdr := recDel.Header().Get(hub.CompressionHeaderName)
		if !strings.Contains(hdr, "source=api-key") || strings.Contains(hdr, "source=request-header") {
			t.Fatalf("deleted combo leaked out of Layer 3: hdr=%q", hdr)
		}
		if _, capOC := mocks["opencode"].lastCapture(); !bytes.Equal(capOC.Body, proseOnly) {
			t.Fatalf("deleted combo ran lossy engine on prose-only payload (orig=%d got=%d)", len(proseOnly), len(capOC.Body))
		}
	})
}

func TestAll9Providers_RevealPolicyAndSecurityEndToEnd(t *testing.T) {
	const (
		adminPass     = "all9-reveal-security-admin-99"
		hubKeySecret  = "u2a-all9-hub-api-key-secret-0001"
		poolSecretURL = "http://pooluser:poolsecret0002@127.0.0.1:18088"
		orSecretKey   = "sk-or-v1-all9-openrouter-secret-111"
		cfSecretKey   = "cf-all9-cloudflare-secret-222"
		nvSecretKey   = "nvapi-all9-nvidianim-secret-333"
		gptRefreshTok = "rt-all9-chatgpt-secret-444"
		claudeSessKey = "sk-ant-sid01-all9-claude-secret-555"
		ccSecretKey   = "cc_all9_cmdcode_secret_666"
		cbSecretKey   = "ck_all9_codebuddy_secret_777"
		ocZenKey      = "sk-zen-all9-opencode-secret-888"
		gemProxyURL   = "http://user:p@ssword123@127.0.0.1:8080"
	)

	orKeyID := security.Fingerprint(orSecretKey)
	cfKeyID := security.Fingerprint(cfSecretKey)
	nvKeyID := security.Fingerprint(nvSecretKey)

	dir := t.TempDir()
	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: dir,
			Auth:    hub.AuthConfig{Username: "admin", Password: adminPass, SessionTTLMinutes: 60},
			SharedPool: &hub.SharedPoolConfig{
				Proxies: []hub.SharedProxyConfig{
					{ID: "px-all9-1", Name: "Pool Proxy 1", URL: poolSecretURL, Enabled: true},
				},
			},
			APIKeys: []hub.APIKeyRecord{
				{ID: "key-all9-1", Name: "Hub Key 1", Key: hubKeySecret, Scopes: []string{"*"}, Enabled: true},
			},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"openrouter": {
				Enabled: false,
				Config:  json.RawMessage(`{"keys":[{"id":"` + orKeyID + `","name":"or-1","api_key":"` + orSecretKey + `"}]}`),
			},
			"cloudflare": {
				Enabled: false,
				Config:  json.RawMessage(`{"keys":[{"id":"` + cfKeyID + `","name":"cf-1","api_key":"` + cfSecretKey + `","account_id":"0123456789abcdef0123456789abcdef","auth_type":"bearer"}]}`),
			},
			hub.ProviderID(freekit.ProviderNvidiaNIM): {
				Enabled: false,
				Config:  json.RawMessage(`{"keys":[{"id":"` + nvKeyID + `","name":"nv-1","api_key":"` + nvSecretKey + `"}]}`),
			},
			"chatgpt":   {Enabled: false},
			"claude":    {Enabled: false},
			"cmdcode":   {Enabled: false, Config: json.RawMessage(`{"accounts":[{"name":"main","api_key":"` + ccSecretKey + `","enabled":true}]}`)},
			"codebuddy": {Enabled: false},
			"opencode":  {Enabled: false, Config: json.RawMessage(`{"anonymous":false,"zen_keys":["` + ocZenKey + `"]}`)},
			"gemini":    {Enabled: true},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	sh, err := freekit.NewSharedHub(nil, freekit.DefaultResilienceConfig())
	if err != nil {
		t.Fatalf("NewSharedHub: %v", err)
	}
	t.Cleanup(sh.Close)

	reg := hub.NewRegistry()
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = reg.ShutdownAll(ctx)
	})

	// Instantiate and register ALL 9 real provider adapters.
	builders := []struct {
		id    string
		build func() (hub.Provider, error)
	}{
		{"openrouter", func() (hub.Provider, error) { return openrouter.NewProvider(store, sh, nil) }},
		{"cloudflare", func() (hub.Provider, error) { return cloudflare.NewProvider(store, sh, nil) }},
		{"nvidianim", func() (hub.Provider, error) { return nvidianim.NewProvider(store, sh, nil) }},
		{"chatgpt", func() (hub.Provider, error) { return chatgpt.NewProvider(store, nil) }},
		{"claude", func() (hub.Provider, error) { return claude.NewProvider(store) }},
		{"cmdcode", func() (hub.Provider, error) { return cmdcode.NewProvider(store, nil) }},
		{"codebuddy", func() (hub.Provider, error) { return codebuddy.NewProvider(store, nil) }},
		{"opencode", func() (hub.Provider, error) { return opencode.NewProvider(store) }},
		{"gemini", func() (hub.Provider, error) { return gemini.NewProvider(store, nil) }},
	}
	for _, b := range builders {
		prov, pErr := b.build()
		if pErr != nil {
			t.Fatalf("NewProvider(%s): %v", b.id, pErr)
		}
		if rErr := reg.Register(prov); rErr != nil {
			t.Fatalf("Register(%s): %v", b.id, rErr)
		}
	}
	if len(reg.All()) != 9 {
		t.Fatalf("expected 9 registered real providers, got %d", len(reg.All()))
	}

	// Seed Claude SQLite account.
	if err := clauderepo.UpsertAccount(&clauderepo.Account{
		Email:            "all9@example.com",
		OrgUUID:          "org-all9",
		Cookies:          map[string]string{"sessionKey": claudeSessKey},
		Status:           "active",
		SubscriptionPlan: "claude_pro",
	}); err != nil {
		t.Fatalf("claude UpsertAccount: %v", err)
	}

	auth := hub.NewAuthManager(store, nil)
	srv, err := hub.NewAdminServer(hub.AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     auth,
		Keys:     hub.NewKeyStore(store),
	})
	if err != nil {
		t.Fatalf("NewAdminServer: %v", err)
	}
	h := srv.Handler()
	cookie, csrf, loginResp := loginRevealTestAdmin(t, h, adminPass)
	if got, ok := loginResp["require_reauth_for_reveal"].(bool); !ok || !got {
		t.Fatalf("default require_reauth_for_reveal = %#v, want true", loginResp["require_reauth_for_reveal"])
	}

	do := func(method, target, body string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, strings.NewReader(body))
		req.AddCookie(cookie)
		req.Header.Set("X-CSRF-Token", csrf)
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		return rec
	}

	// Seed ChatGPT account via real AdminServer route.
	gptJWT := makeTestChatGPTJWT("all9gpt@example.com", "plus", "u-all9-1", "acc-all9-1", time.Now().Add(24*time.Hour).Unix())
	gptAdd := do(http.MethodPost, "/api/providers/chatgpt/accounts", `{"access_token":"`+gptJWT+`","refresh_token":"`+gptRefreshTok+`"}`)
	if gptAdd.Code != http.StatusOK {
		t.Fatalf("seed chatgpt account = %d: %s", gptAdd.Code, gptAdd.Body.String())
	}
	var gptAdded struct {
		Account struct {
			ID string `json:"id"`
		} `json:"account"`
	}
	if err := json.Unmarshal(gptAdd.Body.Bytes(), &gptAdded); err != nil || gptAdded.Account.ID == "" {
		t.Fatalf("decode chatgpt account: err=%v body=%s", err, gptAdd.Body.String())
	}

	// Seed CodeBuddy account via real AdminServer route.
	cbAdd := do(http.MethodPost, "/api/providers/codebuddy/accounts", `{"name":"cb-all9","api_key":"`+cbSecretKey+`","region":"intl"}`)
	if cbAdd.Code != http.StatusCreated {
		t.Fatalf("seed codebuddy account = %d: %s", cbAdd.Code, cbAdd.Body.String())
	}
	var cbAdded struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(cbAdd.Body.Bytes(), &cbAdded); err != nil || cbAdded.ID == "" {
		t.Fatalf("decode codebuddy account: err=%v body=%s", err, cbAdd.Body.String())
	}

	// Fetch CmdCode account ID via real AdminServer route.
	ccList := do(http.MethodGet, "/api/providers/cmdcode/accounts", "")
	if ccList.Code != http.StatusOK {
		t.Fatalf("list cmdcode accounts = %d: %s", ccList.Code, ccList.Body.String())
	}
	var ccListed struct {
		Accounts []struct {
			ID string `json:"id"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(ccList.Body.Bytes(), &ccListed); err != nil || len(ccListed.Accounts) != 1 {
		t.Fatalf("decode cmdcode accounts: err=%v body=%s", err, ccList.Body.String())
	}
	ccAcctID := ccListed.Accounts[0].ID

	// Seed Gemini proxy with '@' inside password via real AdminServer route.
	gemAdd := do(http.MethodPost, "/api/providers/gemini/proxies", `{"name":"AtPassProxy","url":"`+gemProxyURL+`","weight":1}`)
	if gemAdd.Code != http.StatusOK {
		t.Fatalf("seed gemini proxy = %d: %s", gemAdd.Code, gemAdd.Body.String())
	}

	revealTargets := []struct {
		name         string
		path         string
		emptyBody    string
		secretSubstr string
	}{
		{"hub_api_key", "/api/hub/api-keys/key-all9-1/reveal", `{}`, hubKeySecret},
		{"hub_pool_proxy", "/api/hub/pool/proxies/reveal", `{"ids":["px-all9-1"]}`, "poolsecret0002"},
		{"openrouter_reveal", "/api/providers/openrouter/keys/" + orKeyID + "/reveal", `{}`, orSecretKey},
		{"openrouter_export", "/api/providers/openrouter/keys/export", `{}`, orSecretKey},
		{"cloudflare_reveal", "/api/providers/cloudflare/keys/" + cfKeyID + "/reveal", `{}`, cfSecretKey},
		{"cloudflare_export", "/api/providers/cloudflare/keys/export", `{}`, cfSecretKey},
		{"nvidianim_reveal", "/api/providers/" + freekit.ProviderNvidiaNIM + "/keys/" + nvKeyID + "/reveal", `{}`, nvSecretKey},
		{"nvidianim_export", "/api/providers/" + freekit.ProviderNvidiaNIM + "/keys/export", `{}`, nvSecretKey},
		{"chatgpt_reveal", "/api/providers/chatgpt/accounts/" + gptAdded.Account.ID + "/reveal", `{}`, gptRefreshTok},
		{"chatgpt_export", "/api/providers/chatgpt/accounts/export", `{}`, gptRefreshTok},
		{"claude_export", "/api/providers/claude/accounts/export", `{}`, claudeSessKey},
		{"cmdcode_reveal", "/api/providers/cmdcode/accounts/" + ccAcctID + "/reveal", `{}`, ccSecretKey},
		{"codebuddy_reveal", "/api/providers/codebuddy/accounts/" + cbAdded.ID + "/reveal", `{}`, cbSecretKey},
		{"codebuddy_export", "/api/providers/codebuddy/accounts/export", `{}`, cbSecretKey},
		{"opencode_reveal", "/api/providers/opencode/config/reveal", `{}`, ocZenKey},
	}

	// 1. Default policy = true: ChatGPT empty password returns 400 (L-2) and Hub/Claude empty passwords return 400.
	if rec := do(http.MethodPost, "/api/providers/chatgpt/accounts/"+gptAdded.Account.ID+"/reveal", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("chatgpt empty reveal under policy=true = %d, want 400", rec.Code)
	}
	if rec := do(http.MethodPost, "/api/providers/chatgpt/accounts/export", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("chatgpt empty export under policy=true = %d, want 400", rec.Code)
	}
	if rec := do(http.MethodPost, "/api/hub/api-keys/key-all9-1/reveal", `{}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("hub key empty reveal under policy=true = %d, want 400", rec.Code)
	}

	// 2. Toggle true -> false with valid password.
	offRec := do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"password":"`+adminPass+`","require_reauth_for_reveal":false}`)
	if offRec.Code != http.StatusOK || offRec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("toggle true->false failed: code=%d cc=%q body=%s", offRec.Code, offRec.Header().Get("Cache-Control"), offRec.Body.String())
	}

	// 3. Under policy=false, ALL 8 reveal/export providers + Hub key & pool proxy succeed passwordlessly with Cache-Control: no-store!
	for _, rt := range revealTargets {
		rec := do(http.MethodPost, rt.path, rt.emptyBody)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s passwordless under policy=false = %d: %s", rt.name, rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), rt.secretSubstr) {
			t.Fatalf("%s did not return expected secret %q: %s", rt.name, rt.secretSubstr, rec.Body.String())
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-store" {
			t.Fatalf("%s Cache-Control = %q, want no-store", rt.name, cc)
		}
	}

	// 4. Protected routes PUT /api/hub/account and POST /api/hub/data/export STILL require password!
	if rec := do(http.MethodPut, "/api/hub/account", `{"current_password":"","username":"admin2"}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("PUT /api/hub/account empty pass under policy=false = %d, want 400", rec.Code)
	}
	if rec := do(http.MethodPut, "/api/hub/account", `{"current_password":"wrong-1","username":"admin2"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("PUT /api/hub/account wrong pass under policy=false = %d, want 401", rec.Code)
	}
	if rec := do(http.MethodPost, "/api/hub/data/export", `{"password":""}`); rec.Code != http.StatusBadRequest {
		t.Fatalf("POST /api/hub/data/export empty pass under policy=false = %d, want 400", rec.Code)
	}
	if rec := do(http.MethodPost, "/api/hub/data/export", `{"password":"wrong-2"}`); rec.Code != http.StatusUnauthorized {
		t.Fatalf("POST /api/hub/data/export wrong pass under policy=false = %d, want 401", rec.Code)
	}

	// 5. Gemini (9th provider) proxies endpoint scrubs '@'-in-password AND sets Cache-Control: no-store!
	gemProxies := do(http.MethodGet, "/api/providers/gemini/proxies", "")
	if gemProxies.Code != http.StatusOK {
		t.Fatalf("GET /api/providers/gemini/proxies = %d: %s", gemProxies.Code, gemProxies.Body.String())
	}
	if cc := gemProxies.Header().Get("Cache-Control"); cc != "no-store" {
		t.Fatalf("GET /api/providers/gemini/proxies Cache-Control = %q, want no-store", cc)
	}
	if strings.Contains(gemProxies.Body.String(), "ssword123") || !strings.Contains(gemProxies.Body.String(), "http://***@127.0.0.1:8080") {
		t.Fatalf("Gemini proxy credentials not scrubbed properly: %s", gemProxies.Body.String())
	}

	// 6. Toggle false -> true with valid password (also resets the 2 wrong-password failures above).
	onRec := do(http.MethodPut, "/api/hub/auth/reveal-policy", `{"password":"`+adminPass+`","require_reauth_for_reveal":true}`)
	if onRec.Code != http.StatusOK {
		t.Fatalf("toggle false->true failed: %d %s", onRec.Code, onRec.Body.String())
	}

	// 7. Enforcement restored across ALL 8 providers + Hub key & pool proxy (empty body rejected, never 200).
	for _, rt := range revealTargets {
		// Use a fresh AuthManager? No: empty password on Hub/Claude/ChatGPT returns 400 (0 failures),
		// while providers returning 403 on empty password could hit the 5-failure lockout (429) —
		// in every case the route MUST reject (400, 403, or 429) and NEVER return 200 or leak secret!
		rec := do(http.MethodPost, rt.path, rt.emptyBody)
		if rec.Code == http.StatusOK || strings.Contains(rec.Body.String(), rt.secretSubstr) {
			t.Fatalf("%s leaked secret after policy restored to true: code=%d body=%s", rt.name, rec.Code, rec.Body.String())
		}
	}

	// 8. Concurrent 20-goroutine burst against PUT /api/hub/auth/reveal-policy (H-1) on a clean AuthManager
	//    proving strictly at most 5 Argon2id verifications execute and the remaining 15 get 429 rate_limited!
	burstAuth := hub.NewAuthManager(store, nil)
	burstSrv, err := hub.NewAdminServer(hub.AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     burstAuth,
		Keys:     hub.NewKeyStore(store),
	})
	if err != nil {
		t.Fatalf("NewAdminServer(burst): %v", err)
	}
	bh := burstSrv.Handler()
	bCookie, bCSRF, _ := loginRevealTestAdmin(t, bh, adminPass)

	const burstN = 20
	gate := make(chan struct{})
	var (
		wg       sync.WaitGroup
		cnt403   atomic.Int32
		cnt429   atomic.Int32
		cntOther atomic.Int32
	)
	for i := 0; i < burstN; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-gate
			req := httptest.NewRequest(http.MethodPut, "/api/hub/auth/reveal-policy", strings.NewReader(`{"password":"wrong-burst","require_reauth_for_reveal":false}`))
			req.AddCookie(bCookie)
			req.Header.Set("X-CSRF-Token", bCSRF)
			req.Header.Set("Content-Type", "application/json")
			rec := httptest.NewRecorder()
			bh.ServeHTTP(rec, req)
			switch rec.Code {
			case http.StatusForbidden:
				cnt403.Add(1)
			case http.StatusTooManyRequests:
				if strings.Contains(rec.Body.String(), "rate_limited") && rec.Header().Get("Retry-After") != "" {
					cnt429.Add(1)
				} else {
					cntOther.Add(1)
				}
			default:
				cntOther.Add(1)
			}
		}()
	}
	close(gate)
	wg.Wait()

	if cntOther.Load() != 0 || cnt403.Load() != 5 || cnt429.Load() != burstN-5 {
		t.Fatalf("20-goroutine burst failed H-1 cap: 403=%d 429=%d other=%d (want 5, 15, 0)", cnt403.Load(), cnt429.Load(), cntOther.Load())
	}
}
