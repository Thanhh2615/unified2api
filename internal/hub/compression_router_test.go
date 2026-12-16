package hub

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"unified2api/internal/compression"
	"unified2api/internal/security"
)

func buildCompressibleChatPayload(t *testing.T, model string) []byte {
	t.Helper()
	// Build a repetitive structured JSON array inside a tool result (>= 8 uniform rows)
	// so the lossless headroom engine deterministically compresses it into compact TSV.
	rows := make([]map[string]any, 0, 14)
	for i := 0; i < 14; i++ {
		rows = append(rows, map[string]any{
			"id":          i + 1,
			"service":     "unified2api-gateway-worker",
			"region":      "ap-southeast-1",
			"environment": "production",
			"status":      "healthy",
			"latency_ms":  12 + i,
			"description": "standardized telemetry health check row for context compression verification",
		})
	}
	rowsJSON, err := json.Marshal(rows)
	if err != nil {
		t.Fatalf("marshal rows: %v", err)
	}
	payload := map[string]any{
		"model": model,
		"messages": []map[string]any{
			{"role": "system", "content": "You are a concise infrastructure assistant."},
			{"role": "user", "content": "Please inspect the service health report and summarize any anomalies."},
			{"role": "assistant", "content": "Checking service health report now."},
			{"role": "tool", "tool_call_id": "call_health_1", "name": "get_health", "content": string(rowsJSON)},
			{"role": "user", "content": "Summarize the highest latency service from the report above."},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal chat payload: %v", err)
	}
	return raw
}

func buildCompressibleResponsesPayload(t *testing.T, model string) []byte {
	t.Helper()
	rows := make([]map[string]any, 0, 14)
	for i := 0; i < 14; i++ {
		rows = append(rows, map[string]any{
			"id":          i + 1,
			"service":     "unified2api-responses-worker",
			"region":      "us-east-1",
			"environment": "production",
			"status":      "healthy",
			"latency_ms":  20 + i,
			"description": "standardized responses payload row for context compression verification",
		})
	}
	rowsJSON, err := json.Marshal(rows)
	if err != nil {
		t.Fatalf("marshal rows: %v", err)
	}
	payload := map[string]any{
		"model":        model,
		"instructions": "You are a concise assistant.",
		"input": []map[string]any{
			{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "Inspect the health rows."}}},
			{"type": "function_call_output", "call_id": "fc_1", "output": string(rowsJSON)},
			{"type": "message", "role": "user", "content": []map[string]any{{"type": "input_text", "text": "Summarize the rows."}}},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal responses payload: %v", err)
	}
	return raw
}

func buildCompressibleAnthropicPayload(t *testing.T, model string) []byte {
	t.Helper()
	rows := make([]map[string]any, 0, 14)
	for i := 0; i < 14; i++ {
		rows = append(rows, map[string]any{
			"id":          i + 1,
			"service":     "unified2api-anthropic-worker",
			"region":      "eu-west-1",
			"environment": "production",
			"status":      "healthy",
			"latency_ms":  15 + i,
			"description": "standardized anthropic payload row for context compression verification",
		})
	}
	rowsJSON, err := json.Marshal(rows)
	if err != nil {
		t.Fatalf("marshal rows: %v", err)
	}
	payload := map[string]any{
		"model":      model,
		"max_tokens": 256,
		"system":     "You are a concise assistant.",
		"messages": []map[string]any{
			{"role": "user", "content": []map[string]any{{"type": "tool_result", "tool_use_id": "toolu_1", "content": string(rowsJSON)}}},
			{"role": "assistant", "content": "I have received the table."},
			{"role": "user", "content": "Give me a brief summary."},
		},
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal anthropic payload: %v", err)
	}
	return raw
}

func TestConfig_BackwardCompatibleWithoutCompressionField(t *testing.T) {
	// 1. Legacy config.json without any "compression" field must pass strict decoding.
	legacyDir := t.TempDir()
	legacyPath := filepath.Join(legacyDir, "config.json")
	legacyRaw := `{
		"version": 1,
		"hub": {
			"gateway_listen": "127.0.0.1:18080",
			"webui_listen": "127.0.0.1:18081",
			"data_dir": ".",
			"auth": {"username": "admin", "password": "legacy-password-123", "session_ttl_minutes": 120},
			"api_keys": [
				{"id": "k1", "name": "legacy-key", "key": "sk-legacy-1", "scopes": ["*"], "enabled": true}
			]
		},
		"providers": {
			"opencode": {"enabled": true, "config": {}}
		}
	}`
	if err := os.WriteFile(legacyPath, []byte(legacyRaw), 0o600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}
	legacyStore, err := NewConfigStore(legacyPath, nil)
	if err != nil {
		t.Fatalf("legacy config without compression failed strict decode: %v", err)
	}
	legacySnap := legacyStore.Snapshot()
	if legacySnap.Hub.Compression != nil {
		t.Fatalf("expected nil Hub.Compression for legacy config, got %+v", legacySnap.Hub.Compression)
	}
	if len(legacySnap.Hub.APIKeys) != 1 || legacySnap.Hub.APIKeys[0].Compression != nil {
		t.Fatalf("expected nil APIKey.Compression for legacy config, got %+v", legacySnap.Hub.APIKeys)
	}

	// 2. Config with Hub.Compression and APIKeyRecord.Compression normalizes and deep-clones cleanly.
	enabledTrue := true
	compCfg := compression.DefaultConfig()
	compCfg.Enabled = true
	compCfg.Exclusions = []string{" OpenCode/legacy-* "}
	store := seedConfig(t, RootConfig{
		Hub: HubConfig{
			Compression: &compCfg,
			APIKeys: []APIKeyRecord{
				{
					ID:          "k-comp",
					Name:        "comp-key",
					Key:         "sk-comp-1",
					Scopes:      []string{"*"},
					Enabled:     true,
					Compression: &compression.KeyOverride{Mode: " SAFE ", Enabled: &enabledTrue},
				},
			},
		},
	})
	snap := store.Snapshot()
	if snap.Hub.Compression == nil || !snap.Hub.Compression.Enabled {
		t.Fatalf("expected enabled Hub.Compression, got %+v", snap.Hub.Compression)
	}
	if len(snap.Hub.Compression.Exclusions) != 1 || snap.Hub.Compression.Exclusions[0] != "opencode/legacy-*" {
		t.Fatalf("expected normalized exclusions, got %v", snap.Hub.Compression.Exclusions)
	}
	if snap.Hub.APIKeys[0].Compression == nil || snap.Hub.APIKeys[0].Compression.Mode != "safe" {
		t.Fatalf("expected normalized APIKey.Compression mode=safe, got %+v", snap.Hub.APIKeys[0].Compression)
	}

	// Mutating snapshot must not leak into store.
	snap.Hub.Compression.Enabled = false
	snap.Hub.Compression.Exclusions[0] = "mutated"
	*snap.Hub.APIKeys[0].Compression.Enabled = false
	snap.Hub.APIKeys[0].Compression.Mode = "off"

	fresh := store.Snapshot()
	if !fresh.Hub.Compression.Enabled || fresh.Hub.Compression.Exclusions[0] != "opencode/legacy-*" {
		t.Fatalf("Hub.Compression snapshot leaked mutation: %+v", fresh.Hub.Compression)
	}
	if fresh.Hub.APIKeys[0].Compression.Mode != "safe" || !*fresh.Hub.APIKeys[0].Compression.Enabled {
		t.Fatalf("APIKey.Compression snapshot leaked mutation: %+v", fresh.Hub.APIKeys[0].Compression)
	}

	// 3. Invalid compression config or key override must be rejected on load.
	for _, badJSON := range []string{
		`{"hub":{"compression":{"default_mode":"bogus"}}}`,
		`{"hub":{"compression":{"enabled":true,"bogus":1}}}`,
		`{"hub":{"compression":{"unknown_field":true}}}`,
		`{"hub":{"api_keys":[{"id":"k1","key":"sk-1","scopes":["*"],"enabled":true,"compression":{"mode":"combo"}}]}}`,
		`{"hub":{"api_keys":[{"id":"k1","key":"sk-1","scopes":["*"],"enabled":true,"compression":{"mode":"invalid"}}]}}`,
	} {
		f := filepath.Join(t.TempDir(), "bad.json")
		if err := os.WriteFile(f, []byte(badJSON), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := NewConfigStore(f, nil); err == nil {
			t.Fatalf("expected invalid compression config to fail: %s", badJSON)
		}
	}

	// 4. Hand-edited partial {"compression":{"enabled":true}} preserves default-true safety guardrails
	//    and ActiveComboID="safe-lossless", while honoring explicit false overrides.
	partialPath := filepath.Join(t.TempDir(), "partial.json")
	if err := os.WriteFile(partialPath, []byte(`{"hub":{"compression":{"enabled":true}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	partialStore, err := NewConfigStore(partialPath, nil)
	if err != nil {
		t.Fatalf("partial compression config failed load: %v", err)
	}
	pComp := partialStore.CompressionConfig()
	if pComp == nil || !pComp.Enabled {
		t.Fatalf("expected enabled partial CompressionConfig, got %+v", pComp)
	}
	if pComp.ActiveComboID != "safe-lossless" {
		t.Fatalf("partial ActiveComboID = %q, want safe-lossless", pComp.ActiveComboID)
	}
	if !pComp.Guardrails.RiskGate.Enabled || !pComp.Guardrails.FidelityGate.Enabled || !pComp.Guardrails.CircuitBreaker.Enabled {
		t.Fatalf("partial compression zeroed safety guardrails: %+v", pComp.Guardrails)
	}
	// Mutating CompressionConfig() return value must not affect stored state.
	pComp.Enabled = false
	pComp.Guardrails.RiskGate.Enabled = false
	if freshComp := partialStore.CompressionConfig(); freshComp == nil || !freshComp.Enabled || !freshComp.Guardrails.RiskGate.Enabled {
		t.Fatalf("CompressionConfig() leaked mutation: %+v", freshComp)
	}

	explicitFalsePath := filepath.Join(t.TempDir(), "explicit-false.json")
	if err := os.WriteFile(explicitFalsePath, []byte(`{"hub":{"compression":{"enabled":true,"guardrails":{"risk_gate":{"enabled":false}}}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	explicitFalseStore, err := NewConfigStore(explicitFalsePath, nil)
	if err != nil {
		t.Fatalf("explicit-false compression config failed load: %v", err)
	}
	efComp := explicitFalseStore.CompressionConfig()
	if efComp == nil || efComp.Guardrails.RiskGate.Enabled {
		t.Fatalf("expected explicit risk_gate.enabled=false to be honored, got %+v", efComp)
	}
	if !efComp.Guardrails.FidelityGate.Enabled || !efComp.Guardrails.CircuitBreaker.Enabled {
		t.Fatalf("expected sibling guardrails to remain enabled, got %+v", efComp.Guardrails)
	}

	// 5. Repository config.example.json must validate cleanly with Hub.Compression == nil (commented out).
	examplePath := filepath.Join("..", "..", "config.example.json")
	rawExample, err := os.ReadFile(examplePath)
	if err != nil {
		t.Fatalf("read config.example.json: %v", err)
	}
	tmpExample := filepath.Join(t.TempDir(), "config.example.json")
	if err := os.WriteFile(tmpExample, rawExample, 0o600); err != nil {
		t.Fatal(err)
	}
	exStore, err := NewConfigStore(tmpExample, nil)
	if err != nil {
		t.Fatalf("config.example.json failed NewConfigStore: %v", err)
	}
	exSnap := exStore.Snapshot()
	if exSnap.Hub.Compression != nil {
		t.Fatalf("expected config.example.json Hub.Compression == nil, got %+v", exSnap.Hub.Compression)
	}
	if exStore.CompressionConfig() != nil {
		t.Fatalf("expected config.example.json CompressionConfig() == nil, got %+v", exStore.CompressionConfig())
	}
}

type compressionTaskMockProvider struct {
	*mockGatewayProvider
	tasks map[string]bool
}

func (m *compressionTaskMockProvider) HandlesTask(_ context.Context, _ string, task string) bool {
	return m.tasks[task]
}

func TestRouter_CompressesInferenceAndSkipsTasksAndSystemOne(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	compCfg := compression.DefaultConfig()
	compCfg.Enabled = true
	compCfg.Exclusions = []string{"opencode/excluded-inline-model"}

	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir:     dir,
			Auth:        AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Compression: &compCfg,
			Routing: RoutingConfig{
				DefaultProvider: "opencode",
				Priority:        []ProviderID{"opencode", "claude"},
			},
			APIKeys: []APIKeyRecord{
				{ID: "k-all", Name: "all", Key: "sk-comp-all", Scopes: []string{"*"}, Enabled: true},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {Enabled: true, Config: json.RawMessage(`{}`)},
			"claude":   {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	compSvc, err := compression.NewService(store.DataDir(), store.CompressionConfig, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer compSvc.Close()

	var (
		gotBody          []byte
		gotContentLength int64
		gotCLHeader      string
	)
	captureHandler := func(w http.ResponseWriter, r *http.Request) {
		gotContentLength = r.ContentLength
		gotCLHeader = r.Header.Get("Content-Length")
		// Note: mockGatewayProvider already read r.Body before invoking handlerFn;
		// use r.GetBody to inspect the exact forwarded payload bytes cleanly.
		if r.GetBody != nil {
			rc, err := r.GetBody()
			if err == nil {
				gotBody, _ = io.ReadAll(rc)
				_ = rc.Close()
			}
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	}

	ocBase := &mockGatewayProvider{
		id:           "opencode",
		name:         "OpenCode",
		enabled:      true,
		maxBodyBytes: 64 << 10,
		extraPath:    "/v1/systemone",
		models:       []ProviderModel{{ID: "gpt-5", Provider: "opencode"}},
		handles:      map[string]bool{"gpt-5": true, "excluded-inline-model": true},
		handlerFn:    captureHandler,
	}
	oc := &compressionTaskMockProvider{
		mockGatewayProvider: ocBase,
		tasks:               map[string]bool{GatewayTaskEmbedding: true, GatewayTaskRerank: true},
	}

	// Claude has a tight MaxBodyBytes (2800 bytes) that rejects uncompressed Anthropic payload
	// (~3736 bytes) unless compression shrinks it first!
	cl := &mockGatewayProvider{
		id:           "claude",
		name:         "Claude",
		enabled:      true,
		maxBodyBytes: 2800,
		models:       []ProviderModel{{ID: "claude-sonnet-4-5", Provider: "claude"}},
		handles:      map[string]bool{"claude-sonnet-4-5": true},
		handlerFn:    captureHandler,
	}

	reg := NewRegistry()
	if err := reg.Register(oc); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(cl); err != nil {
		t.Fatal(err)
	}
	keys := NewKeyStore(store)
	router := NewGatewayRouterWithExtras(store, reg, keys, nil, GatewayExtras{Compression: compSvc})

	sendWithStaleCL := func(method, target string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, target, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sk-comp-all")
		if len(body) > 0 {
			req.Header.Set("Content-Length", strconv.Itoa(len(body)))
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// 1. Standard /v1/chat/completions compresses and removes stale Content-Length header.
	chatBody := buildCompressibleChatPayload(t, "gpt-5")
	gotBody = nil
	rec := sendWithStaleCL(http.MethodPost, "/v1/chat/completions", chatBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/chat/completions = %d: %s", rec.Code, rec.Body.String())
	}
	compHdr := rec.Header().Get(CompressionHeaderName)
	if compHdr == "" || !strings.Contains(compHdr, "tokens=") || !strings.Contains(compHdr, "saved=") {
		t.Fatalf("expected %s header on /v1/chat/completions, got %q", CompressionHeaderName, compHdr)
	}
	if len(gotBody) == 0 || len(gotBody) >= len(chatBody) {
		t.Fatalf("expected compressed chat body < %d bytes, got %d", len(chatBody), len(gotBody))
	}
	if gotCLHeader != "" {
		t.Fatalf("expected stale Content-Length header to be stripped on cloned request, got %q", gotCLHeader)
	}
	if gotContentLength != int64(len(gotBody)) {
		t.Fatalf("forwarded r.ContentLength = %d, want %d", gotContentLength, len(gotBody))
	}

	// 2. Standard /v1/responses compresses.
	respBody := buildCompressibleResponsesPayload(t, "gpt-5")
	gotBody = nil
	rec = sendWithStaleCL(http.MethodPost, "/v1/responses", respBody)
	if rec.Code != http.StatusOK || rec.Header().Get(CompressionHeaderName) == "" || len(gotBody) >= len(respBody) {
		t.Fatalf("/v1/responses failed compression: code=%d hdr=%q orig=%d got=%d", rec.Code, rec.Header().Get(CompressionHeaderName), len(respBody), len(gotBody))
	}

	// 3. Standard /v1/messages compresses AND passes claude's tight MaxBodyBytes (2800) only because compression ran first!
	anthBody := buildCompressibleAnthropicPayload(t, "claude-sonnet-4-5")
	if len(anthBody) <= int(cl.maxBodyBytes) {
		t.Fatalf("test fixture error: anthBody (%d) must exceed claude maxBodyBytes (%d)", len(anthBody), cl.maxBodyBytes)
	}
	gotBody = nil
	rec = sendWithStaleCL(http.MethodPost, "/v1/messages", anthBody)
	if rec.Code != http.StatusOK || rec.Header().Get(CompressionHeaderName) == "" || len(gotBody) >= len(anthBody) {
		t.Fatalf("/v1/messages failed pre-MaxBodyBytes compression: code=%d hdr=%q orig=%d got=%d body=%s", rec.Code, rec.Header().Get(CompressionHeaderName), len(anthBody), len(gotBody), rec.Body.String())
	}

	// 4. Explicit provider path /claude/v1/messages compresses before MaxBodyBytes check.
	gotBody = nil
	rec = sendWithStaleCL(http.MethodPost, "/claude/v1/messages", anthBody)
	if rec.Code != http.StatusOK || rec.Header().Get(CompressionHeaderName) == "" || len(gotBody) >= len(anthBody) {
		t.Fatalf("/claude/v1/messages failed compression: code=%d hdr=%q orig=%d got=%d", rec.Code, rec.Header().Get(CompressionHeaderName), len(anthBody), len(gotBody))
	}

	// 5. Inline prefix strips provider prefix BEFORE compression so exclusions match clean upstream model ID.
	inlineExcludedBody := buildCompressibleChatPayload(t, "opencode/excluded-inline-model")
	gotBody = nil
	rec = sendWithStaleCL(http.MethodPost, "/v1/chat/completions", inlineExcludedBody)
	if rec.Code != http.StatusOK {
		t.Fatalf("inline prefixed excluded model = %d: %s", rec.Code, rec.Body.String())
	}
	if oc.lastModel != "excluded-inline-model" {
		t.Fatalf("expected stripped model excluded-inline-model, got %q", oc.lastModel)
	}
	if hdr := rec.Header().Get(CompressionHeaderName); !strings.Contains(hdr, "source=excluded") {
		t.Fatalf("expected exclusion to match stripped model ID, got %s=%q", CompressionHeaderName, hdr)
	}

	// 6. Non-inference endpoints MUST NEVER be compressed and MUST NOT emit X-Unified2API-Compression.
	embedBody := []byte(`{"model":"gpt-5","input":"` + strings.Repeat("redundant embedding text ", 40) + `"}`)
	gotBody = nil
	rec = sendWithStaleCL(http.MethodPost, "/v1/embeddings", embedBody)
	if rec.Code != http.StatusOK || rec.Header().Get(CompressionHeaderName) != "" || !bytes.Equal(gotBody, embedBody) {
		t.Fatalf("/v1/embeddings must skip compression: code=%d hdr=%q sameBody=%v", rec.Code, rec.Header().Get(CompressionHeaderName), bytes.Equal(gotBody, embedBody))
	}

	// Explicit provider embeddings path must also skip compression.
	gotBody = nil
	rec = sendWithStaleCL(http.MethodPost, "/opencode/v1/embeddings", embedBody)
	if rec.Code != http.StatusOK || rec.Header().Get(CompressionHeaderName) != "" || !bytes.Equal(gotBody, embedBody) {
		t.Fatalf("/opencode/v1/embeddings must skip compression: code=%d hdr=%q sameBody=%v", rec.Code, rec.Header().Get(CompressionHeaderName), bytes.Equal(gotBody, embedBody))
	}

	// Rerank task must skip compression.
	rerankBody := []byte(`{"model":"gpt-5","query":"q","documents":["doc1","doc2"]}`)
	gotBody = nil
	rec = sendWithStaleCL(http.MethodPost, "/v1/rerank", rerankBody)
	if rec.Code != http.StatusOK || rec.Header().Get(CompressionHeaderName) != "" || !bytes.Equal(gotBody, rerankBody) {
		t.Fatalf("/v1/rerank must skip compression: code=%d hdr=%q sameBody=%v", rec.Code, rec.Header().Get(CompressionHeaderName), bytes.Equal(gotBody, rerankBody))
	}

	// Extra provider route /v1/systemone must skip compression.
	rec = sendWithStaleCL(http.MethodPost, "/v1/systemone", []byte(`{"messages":[{"role":"user","content":"should not touch"}]}`))
	if rec.Code != http.StatusOK || rec.Header().Get(CompressionHeaderName) != "" {
		t.Fatalf("/v1/systemone must skip compression: code=%d hdr=%q", rec.Code, rec.Header().Get(CompressionHeaderName))
	}

	// GET /v1/models and /healthz must never emit compression header.
	rec = doJSONReq(t, router, http.MethodGet, "/v1/models", "sk-comp-all", nil)
	if rec.Code != http.StatusOK || rec.Header().Get(CompressionHeaderName) != "" {
		t.Fatalf("/v1/models must skip compression: code=%d hdr=%q", rec.Code, rec.Header().Get(CompressionHeaderName))
	}
	rec = doJSONReq(t, router, http.MethodGet, "/healthz", "", nil)
	if rec.Code != http.StatusOK || rec.Header().Get(CompressionHeaderName) != "" {
		t.Fatalf("/healthz must skip compression: code=%d hdr=%q", rec.Code, rec.Header().Get(CompressionHeaderName))
	}
}

func TestRouter_GeminiAutoLiveZoneAndCrossFailoverPerTarget(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	compCfg := compression.DefaultConfig()
	compCfg.Enabled = true
	// Deliberately disable global LiveZone so ONLY targetID == "gemini" forces LiveZone!
	compCfg.Guardrails.LiveZone.Enabled = false

	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir:     dir,
			Auth:        AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Compression: &compCfg,
			Routing: RoutingConfig{
				DefaultProvider: "gemini",
				Priority:        []ProviderID{"gemini", "opencode"},
				CrossFailover:   true,
			},
			APIKeys: []APIKeyRecord{
				{ID: "k-gem", Name: "gem", Key: "sk-gem-lz", Scopes: []string{"*"}, Enabled: true},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"gemini":   {Enabled: true, Config: json.RawMessage(`{}`)},
			"opencode": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	compSvc, err := compression.NewService(store.DataDir(), store.CompressionConfig, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer compSvc.Close()

	var (
		gemFail      bool
		opencodeBody []byte
		geminiBody   []byte
	)
	gemProv := &mockGatewayProvider{
		id:           "gemini",
		name:         "Gemini",
		enabled:      true,
		maxBodyBytes: 64 << 10,
		models:       []ProviderModel{{ID: "shared-chat", Provider: "gemini"}},
		handles:      map[string]bool{"shared-chat": true},
		handlerFn: func(w http.ResponseWriter, r *http.Request) {
			if r.GetBody != nil {
				if rc, err := r.GetBody(); err == nil {
					geminiBody, _ = io.ReadAll(rc)
					_ = rc.Close()
				}
			}
			if gemFail {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"error":{"message":"gemini upstream 502"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"provider":"gemini"}`))
		},
	}
	ocProv := &mockGatewayProvider{
		id:           "opencode",
		name:         "OpenCode",
		enabled:      true,
		maxBodyBytes: 64 << 10,
		models:       []ProviderModel{{ID: "shared-chat", Provider: "opencode"}},
		handles:      map[string]bool{"shared-chat": true},
		handlerFn: func(w http.ResponseWriter, r *http.Request) {
			if r.GetBody != nil {
				if rc, err := r.GetBody(); err == nil {
					opencodeBody, _ = io.ReadAll(rc)
					_ = rc.Close()
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"provider":"opencode"}`))
		},
	}

	reg := NewRegistry()
	if err := reg.Register(gemProv); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(ocProv); err != nil {
		t.Fatal(err)
	}
	router := NewGatewayRouterWithExtras(store, reg, NewKeyStore(store), nil, GatewayExtras{Compression: compSvc})

	postSession := func(target, sessionID string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, target, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sk-gem-lz")
		if sessionID != "" {
			req.Header.Set(SessionHeaderName, sessionID)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	// Build Turn 1 and Turn 2 sharing the exact same prefix messages.
	turn1Map := map[string]any{
		"model": "shared-chat",
		"messages": []map[string]any{
			{"role": "system", "content": "You are a helpful assistant."},
			{"role": "user", "content": "Turn one question about latency metrics."},
		},
	}
	turn1Bytes, _ := json.Marshal(turn1Map)

	turn2Bytes := buildCompressibleChatPayload(t, "shared-chat")
	// Prepend Turn 1 prefix into Turn 2 so LiveZone prefix matching triggers on turn 2.
	var turn2Obj map[string]any
	_ = json.Unmarshal(turn2Bytes, &turn2Obj)
	origMsgs := turn2Obj["messages"].([]any)
	turn2Obj["messages"] = append([]any{
		map[string]any{"role": "system", "content": "You are a helpful assistant."},
		map[string]any{"role": "user", "content": "Turn one question about latency metrics."},
		map[string]any{"role": "assistant", "content": "Turn one reply."},
	}, origMsgs[1:]...)
	turn2Bytes, _ = json.Marshal(turn2Obj)

	// 1. Gemini Turn 1 stores LiveZone prefix (even with global LiveZone disabled).
	rec1 := postSession("/gemini/v1/chat/completions", "sess-auto-lz", turn1Bytes)
	if rec1.Code != http.StatusOK {
		t.Fatalf("gemini turn 1 = %d: %s", rec1.Code, rec1.Body.String())
	}
	if strings.Contains(rec1.Header().Get(CompressionHeaderName), "livezone=hit") {
		t.Fatalf("turn 1 should prime LiveZone, not hit yet: %q", rec1.Header().Get(CompressionHeaderName))
	}

	// 2. Gemini Turn 2 MUST hit LiveZone automatically!
	rec2 := postSession("/gemini/v1/chat/completions", "sess-auto-lz", turn2Bytes)
	if rec2.Code != http.StatusOK {
		t.Fatalf("gemini turn 2 = %d: %s", rec2.Code, rec2.Body.String())
	}
	if hdr := rec2.Header().Get(CompressionHeaderName); !strings.Contains(hdr, "livezone=hit") {
		t.Fatalf("expected gemini turn 2 to auto-force LiveZone (livezone=hit), got %q", hdr)
	}

	// 3. OpenCode Turn 1 + Turn 2 with global LiveZone disabled MUST NOT hit LiveZone.
	recOC1 := postSession("/opencode/v1/chat/completions", "sess-oc-nolz", turn1Bytes)
	if recOC1.Code != http.StatusOK {
		t.Fatalf("opencode turn 1 = %d", recOC1.Code)
	}
	recOC2 := postSession("/opencode/v1/chat/completions", "sess-oc-nolz", turn2Bytes)
	if recOC2.Code != http.StatusOK {
		t.Fatalf("opencode turn 2 = %d", recOC2.Code)
	}
	if hdr := recOC2.Header().Get(CompressionHeaderName); strings.Contains(hdr, "livezone=hit") {
		t.Fatalf("opencode must NOT force LiveZone when global live_zone.enabled=false, got %q", hdr)
	}

	// 4. Cross-failover: Gemini (livezone=hit) returns 502 -> retries OpenCode using original
	//    untouched body; Gemini's livezone=hit header MUST NOT leak onto OpenCode's winning 200!
	gemFail = true
	geminiBody = nil
	opencodeBody = nil
	recFailover := postSession("/v1/chat/completions", "sess-auto-lz", turn2Bytes)
	if recFailover.Code != http.StatusOK {
		t.Fatalf("cross-failover = %d: %s", recFailover.Code, recFailover.Body.String())
	}
	if gotProv := recFailover.Header().Get("X-Unified2API-Provider"); gotProv != "opencode" {
		t.Fatalf("expected failover winner opencode, got %q", gotProv)
	}
	if hdr := recFailover.Header().Get(CompressionHeaderName); hdr == "" || strings.Contains(hdr, "livezone=hit") {
		t.Fatalf("failed gemini livezone=hit header leaked onto opencode response: %q", hdr)
	}
	if len(geminiBody) == 0 || len(opencodeBody) == 0 {
		t.Fatalf("expected both candidates to receive bodies during failover (gem=%d oc=%d)", len(geminiBody), len(opencodeBody))
	}

	// 5. Cross-failover where OpenCode is excluded from compression:
	//    Gemini compresses & fails with 502 -> OpenCode MUST receive the untouched ORIGINAL bytes
	//    and response header MUST show opencode's excluded status (never Gemini's compressed header).
	_, err = store.UpdateHub(func(h *HubConfig) error {
		h.Compression.Exclusions = []string{"opencode/*"}
		return nil
	})
	if err != nil {
		t.Fatalf("UpdateHub exclusions: %v", err)
	}
	opencodeBody = nil
	recFailoverExcluded := postSession("/v1/chat/completions", "sess-auto-lz", turn2Bytes)
	if recFailoverExcluded.Code != http.StatusOK {
		t.Fatalf("cross-failover excluded = %d: %s", recFailoverExcluded.Code, recFailoverExcluded.Body.String())
	}
	if !bytes.Equal(opencodeBody, turn2Bytes) {
		t.Fatalf("excluded failover candidate received mutated body (len=%d, want untouched %d)", len(opencodeBody), len(turn2Bytes))
	}
	if hdr := recFailoverExcluded.Header().Get(CompressionHeaderName); !strings.Contains(hdr, "source=excluded") {
		t.Fatalf("expected excluded failover winner header, got %q", hdr)
	}

	// 6. Cross-failover where Gemini fails with 502 and OpenCode exceeds MaxBodyBytes (skipped):
	//    Final 502 error response must NOT leak Gemini's X-Unified2API-Compression header!
	ocProv.maxBodyBytes = 64
	recAllFailed := postSession("/v1/chat/completions", "sess-auto-lz", turn2Bytes)
	if recAllFailed.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 when fallback candidate exceeds MaxBodyBytes, got %d (%s)", recAllFailed.Code, recAllFailed.Body.String())
	}
	if hdr := recAllFailed.Header().Get(CompressionHeaderName); hdr != "" {
		t.Fatalf("failed candidate compression header leaked onto final 502 error response: %q", hdr)
	}
}

func TestRouter_PerKeyOverrideAndRequestHeaderControl(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	compCfg := compression.DefaultConfig()
	compCfg.Enabled = true
	compCfg.AllowRequestHeaderOverride = true

	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir:     dir,
			Auth:        AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Compression: &compCfg,
			Routing: RoutingConfig{
				DefaultProvider: "opencode",
				Priority:        []ProviderID{"opencode"},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	compSvc, err := compression.NewService(store.DataDir(), store.CompressionConfig, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer compSvc.Close()

	keys := NewKeyStore(store)
	keyOff, err := keys.CreateWithCompression("off-key", "sk-key-off", []string{"*"}, nil, &compression.KeyOverride{Mode: "off"})
	if err != nil {
		t.Fatalf("CreateWithCompression off: %v", err)
	}
	keySafe, err := keys.CreateWithCompression("safe-key", "sk-key-safe", []string{"*"}, nil, &compression.KeyOverride{Mode: "safe"})
	if err != nil {
		t.Fatalf("CreateWithCompression safe: %v", err)
	}
	keyInherit, err := keys.Create("inherit-key", "sk-key-inherit", []string{"*"})
	if err != nil {
		t.Fatalf("Create inherit: %v", err)
	}

	// Verify KeyStore masking, authentication, reveal, and deep cloning of KeyOverride.
	authRec, ok := keys.AuthenticateToken(keyOff.Key)
	if !ok || authRec.Compression == nil || authRec.Compression.Mode != "off" {
		t.Fatalf("AuthenticateToken did not preserve key compression override: %+v", authRec.Compression)
	}
	authRec.Compression.Mode = "mutated"
	if checkRec, _ := keys.AuthenticateToken(keyOff.Key); checkRec.Compression.Mode != "off" {
		t.Fatalf("AuthenticateToken did not deep-clone Compression override")
	}
	revealed, err := keys.Reveal(keySafe.ID)
	if err != nil || revealed.Compression == nil || revealed.Compression.Mode != "safe" {
		t.Fatalf("Reveal did not preserve compression override: %+v err=%v", revealed.Compression, err)
	}
	views := keys.ListMasked()
	foundOffView := false
	for _, v := range views {
		if v.ID == keyOff.ID && v.Compression != nil && v.Compression.Mode == "off" {
			foundOffView = true
		}
	}
	if !foundOffView {
		t.Fatalf("ListMasked did not expose Compression override: %+v", views)
	}

	// Verify Update rejects contradictory ClearCompression + Compression without mutating existing key.
	if _, err := keys.Update(keyOff.ID, APIKeyPatch{
		Compression:      &compression.KeyOverride{Mode: "safe"},
		ClearCompression: true,
	}); err == nil || !strings.Contains(err.Error(), "cannot specify both compression and clear_compression") {
		t.Fatalf("expected contradictory APIKeyPatch error, got %v", err)
	}
	if checkOff, ok := keys.AuthenticateToken(keyOff.Key); !ok || checkOff.Compression == nil || checkOff.Compression.Mode != "off" {
		t.Fatalf("contradictory APIKeyPatch mutated existing key config: %+v", checkOff.Compression)
	}

	// Verify Update + ClearCompression resets key back to inherit-global (nil).
	patchedView, err := keys.Update(keyInherit.ID, APIKeyPatch{Compression: &compression.KeyOverride{Mode: "off"}})
	if err != nil || patchedView.Compression == nil || patchedView.Compression.Mode != "off" {
		t.Fatalf("Update Compression override failed: view=%+v err=%v", patchedView, err)
	}
	clearedView, err := keys.Update(keyInherit.ID, APIKeyPatch{ClearCompression: true})
	if err != nil || clearedView.Compression != nil {
		t.Fatalf("ClearCompression failed: view=%+v err=%v", clearedView, err)
	}

	var gotBody []byte
	oc := &mockGatewayProvider{
		id:           "opencode",
		name:         "OpenCode",
		enabled:      true,
		maxBodyBytes: 64 << 10,
		models:       []ProviderModel{{ID: "gpt-5", Provider: "opencode"}},
		handles:      map[string]bool{"gpt-5": true},
		handlerFn: func(w http.ResponseWriter, r *http.Request) {
			if r.GetBody != nil {
				if rc, err := r.GetBody(); err == nil {
					gotBody, _ = io.ReadAll(rc)
					_ = rc.Close()
				}
			}
			if r.Header.Get("Accept") == "text/event-stream" {
				w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n")
				_, _ = io.WriteString(w, "data: [DONE]\n\n")
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"id":"chatcmpl-comp","choices":[{"message":{"role":"assistant","content":"done"}}]}`))
		},
	}
	reg := NewRegistry()
	if err := reg.Register(oc); err != nil {
		t.Fatal(err)
	}
	router := NewGatewayRouterWithExtras(store, reg, keys, nil, GatewayExtras{Compression: compSvc})

	postWithHeader := func(apiKey, compReqHdr string, body []byte) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+apiKey)
		if compReqHdr != "" {
			req.Header.Set(CompressionHeaderName, compReqHdr)
		}
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		return rec
	}

	chatBody := buildCompressibleChatPayload(t, "gpt-5")

	// 1. Per-key override Mode=off skips compression even if request header asks for safe.
	gotBody = nil
	rec := postWithHeader(keyOff.Key, "safe", chatBody)
	if rec.Code != http.StatusOK || !bytes.Equal(gotBody, chatBody) {
		t.Fatalf("key override off should keep original body: code=%d same=%v", rec.Code, bytes.Equal(gotBody, chatBody))
	}
	if hdr := rec.Header().Get(CompressionHeaderName); !strings.Contains(hdr, "off; source=api-key") {
		t.Fatalf("expected off; source=api-key, got %q", hdr)
	}

	// 2. Per-key override Mode=safe uses lossless api-key plan and overrides request header.
	gotBody = nil
	rec = postWithHeader(keySafe.Key, "off", chatBody)
	if rec.Code != http.StatusOK || len(gotBody) >= len(chatBody) {
		t.Fatalf("key override safe should compress despite header off: code=%d orig=%d got=%d", rec.Code, len(chatBody), len(gotBody))
	}
	if hdr := rec.Header().Get(CompressionHeaderName); !strings.Contains(hdr, "source=api-key") {
		t.Fatalf("expected source=api-key, got %q", hdr)
	}

	// 3. Inherit key honors X-Unified2API-Compression: off when AllowRequestHeaderOverride=true.
	gotBody = nil
	rec = postWithHeader(keyInherit.Key, "off", chatBody)
	if rec.Code != http.StatusOK || !bytes.Equal(gotBody, chatBody) {
		t.Fatalf("request header off should skip compression: code=%d same=%v", rec.Code, bytes.Equal(gotBody, chatBody))
	}
	if hdr := rec.Header().Get(CompressionHeaderName); !strings.Contains(hdr, "off; source=request-header") {
		t.Fatalf("expected off; source=request-header, got %q", hdr)
	}

	// 4. When AllowRequestHeaderOverride=false, external API key header is ignored,
	//    but Playground compression_mode is STILL honored!
	_, err = store.UpdateHub(func(h *HubConfig) error {
		h.Compression.AllowRequestHeaderOverride = false
		return nil
	})
	if err != nil {
		t.Fatalf("disable AllowRequestHeaderOverride: %v", err)
	}
	gotBody = nil
	rec = postWithHeader(keyInherit.Key, "off", chatBody)
	if rec.Code != http.StatusOK || len(gotBody) >= len(chatBody) {
		t.Fatalf("header override must be ignored when AllowRequestHeaderOverride=false: code=%d orig=%d got=%d", rec.Code, len(chatBody), len(gotBody))
	}
	if hdr := rec.Header().Get(CompressionHeaderName); strings.Contains(hdr, "source=request-header") {
		t.Fatalf("unexpected request-header source when AllowRequestHeaderOverride=false: %q", hdr)
	}

	// 5. Playground non-streaming & streaming A/B compression_mode + Compression response metadata.
	pg := NewPlaygroundHandler(reg, router)
	var chatObj map[string]any
	_ = json.Unmarshal(chatBody, &chatObj)

	pgPayloadOff, _ := json.Marshal(map[string]any{
		"provider":         "opencode",
		"endpoint":         "chat",
		"model":            "gpt-5",
		"messages":         chatObj["messages"],
		"stream":           false,
		"compression_mode": "off",
	})
	pgRecOff := httptest.NewRecorder()
	pgReqOff := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", bytes.NewReader(pgPayloadOff))
	pgReqOff.RemoteAddr = "127.0.0.1:51001"
	pg.HandleInference(pgRecOff, pgReqOff)
	if pgRecOff.Code != http.StatusOK {
		t.Fatalf("playground compression_mode=off status=%d body=%s", pgRecOff.Code, pgRecOff.Body.String())
	}
	var pgRespOff PlaygroundResponse
	if err := json.Unmarshal(pgRecOff.Body.Bytes(), &pgRespOff); err != nil {
		t.Fatalf("decode PlaygroundResponse off: %v", err)
	}
	if !strings.Contains(pgRespOff.Compression, "off; source=request-header") {
		t.Fatalf("expected PlaygroundResponse.Compression to reflect off override, got %q", pgRespOff.Compression)
	}

	pgPayloadSafe, _ := json.Marshal(map[string]any{
		"provider":         "opencode",
		"endpoint":         "chat",
		"model":            "gpt-5",
		"messages":         chatObj["messages"],
		"stream":           false,
		"compression_mode": "safe",
	})
	pgRecSafe := httptest.NewRecorder()
	pgReqSafe := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", bytes.NewReader(pgPayloadSafe))
	pgReqSafe.RemoteAddr = "127.0.0.1:51002"
	pg.HandleInference(pgRecSafe, pgReqSafe)
	if pgRecSafe.Code != http.StatusOK {
		t.Fatalf("playground compression_mode=safe status=%d body=%s", pgRecSafe.Code, pgRecSafe.Body.String())
	}
	var pgRespSafe PlaygroundResponse
	if err := json.Unmarshal(pgRecSafe.Body.Bytes(), &pgRespSafe); err != nil {
		t.Fatalf("decode PlaygroundResponse safe: %v", err)
	}
	if !strings.Contains(pgRespSafe.Compression, "source=request-header") || !strings.Contains(pgRespSafe.Compression, "saved=") {
		t.Fatalf("expected PlaygroundResponse.Compression savings stats, got %q", pgRespSafe.Compression)
	}

	// Playground SSE streaming forwards compression_mode and exposes X-Unified2API-Compression header.
	pgPayloadStream, _ := json.Marshal(map[string]any{
		"provider":         "opencode",
		"endpoint":         "chat",
		"model":            "gpt-5",
		"messages":         chatObj["messages"],
		"stream":           true,
		"compression_mode": "safe",
	})
	pgRecStream := newFlushingRecorder()
	pgReqStream := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", bytes.NewReader(pgPayloadStream))
	pgReqStream.RemoteAddr = "127.0.0.1:51003"
	pg.HandleInference(pgRecStream, pgReqStream)
	if pgRecStream.Code != http.StatusOK {
		t.Fatalf("playground streaming compression status=%d body=%s", pgRecStream.Code, pgRecStream.Body.String())
	}
	if hdr := pgRecStream.Header().Get(CompressionHeaderName); !strings.Contains(hdr, "source=request-header") || !strings.Contains(hdr, "saved=") {
		t.Fatalf("expected SSE %s header on Playground stream, got %q", CompressionHeaderName, hdr)
	}

	// Playground rejects invalid compression_mode containing ASCII control chars or exceeding 128 bytes.
	for i, badMode := range []string{
		"safe\x00evil",
		"safe\x1fmode",
		"safe\x7fmode",
		"safe\r\nX-Injected: 1",
		strings.Repeat("a", 129),
	} {
		badPayload, _ := json.Marshal(map[string]any{
			"provider":         "opencode",
			"endpoint":         "chat",
			"model":            "gpt-5",
			"prompt":           "hello",
			"compression_mode": badMode,
		})
		badRec := httptest.NewRecorder()
		badReq := httptest.NewRequest(http.MethodPost, "/api/hub/playground/inference", bytes.NewReader(badPayload))
		badReq.RemoteAddr = "127.0.0.1:" + strconv.Itoa(51100+i)
		pg.HandleInference(badRec, badReq)
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for invalid compression_mode %q, got %d (%s)", badMode, badRec.Code, badRec.Body.String())
		}
	}
}

type countingBodyReader struct {
	r io.Reader
	n int
}

func (c *countingBodyReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.n += n
	return n, err
}

func TestRouter_DisabledCompressionEnforcesTightMaxBodyBytesAtReadTime(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	compCfg := compression.DefaultConfig()
	compCfg.Enabled = false

	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir:     dir,
			Auth:        AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Compression: &compCfg,
			Routing: RoutingConfig{
				DefaultProvider: "claude",
				Priority:        []ProviderID{"claude"},
			},
			APIKeys: []APIKeyRecord{
				{ID: "k-tight", Name: "tight", Key: "sk-tight-1", Scopes: []string{"*"}, Enabled: true},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"claude": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	compSvc, err := compression.NewService(store.DataDir(), store.CompressionConfig, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer compSvc.Close()

	cl := &mockGatewayProvider{
		id:           "claude",
		name:         "Claude",
		enabled:      true,
		maxBodyBytes: 128,
		models:       []ProviderModel{{ID: "claude-sonnet-4-5", Provider: "claude"}},
		handles:      map[string]bool{"claude-sonnet-4-5": true},
	}
	reg := NewRegistry()
	if err := reg.Register(cl); err != nil {
		t.Fatal(err)
	}
	router := NewGatewayRouterWithExtras(store, reg, NewKeyStore(store), nil, GatewayExtras{Compression: compSvc})

	// 100 KiB payload far exceeds claude's 128-byte MaxBodyBytes; with compression disabled,
	// MaxBytesReader must stop at read time rather than buffering up to 64 MiB.
	hugePayload := []byte(`{"model":"claude-sonnet-4-5","messages":[{"role":"user","content":"` + strings.Repeat("x", 100<<10) + `"}]}`)

	for _, target := range []string{"/claude/v1/messages", "/v1/chat/completions"} {
		t.Run(target, func(t *testing.T) {
			cr := &countingBodyReader{r: bytes.NewReader(hugePayload)}
			req := httptest.NewRequest(http.MethodPost, target, cr)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer sk-tight-1")
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)

			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("%s status = %d, want 413: %s", target, rec.Code, rec.Body.String())
			}
			if cr.n > 4096 {
				t.Fatalf("%s buffered %d bytes with compression disabled; expected early read-time stop near 128 bytes", target, cr.n)
			}
			if cl.calls != 0 {
				t.Fatalf("%s reached upstream handler %d times despite 413", target, cl.calls)
			}
			if hdr := rec.Header().Get(CompressionHeaderName); hdr != "" {
				t.Fatalf("%s leaked %s=%q on 413", target, CompressionHeaderName, hdr)
			}
		})
	}
}

func TestDataTransfer_IncludesCustomRtkFiltersExcludesTelemetryDB(t *testing.T) {
	ctx := context.Background()
	srcRoot := t.TempDir()
	srcDataDir := filepath.Join(srcRoot, "data")
	srcConfigPath := filepath.Join(srcDataDir, "config.json")
	if err := os.MkdirAll(srcDataDir, 0o755); err != nil {
		t.Fatalf("mkdir srcDataDir: %v", err)
	}

	compCfg := compression.DefaultConfig()
	compCfg.Enabled = true
	store, err := SaveInitialConfig(srcConfigPath, RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir:     ".",
			Compression: &compCfg,
			Auth:        AuthConfig{Username: "admin", Password: "backup-pass-123", SessionTTLMinutes: 60},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}

	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(srcDataDir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}

	tomlContent := "schema_version = 1\n\n[filters.custom_deploy]\nmatch_command = \"^deploy\"\nstrip_lines_matching = [\"^DEBUG:\"]\n"
	jsonContent := `{"filters":[{"id":"custom_json","match_command":"^make"}]}`
	mustWrite("compression/rtk/filters.toml", tomlContent)
	mustWrite("compression/rtk/filters.json", jsonContent)

	// Telemetry DB + WAL/SHM + raw outputs MUST be excluded.
	createTestSQLiteDB(t, filepath.Join(srcDataDir, "compression", "telemetry.db"), []string{
		`CREATE TABLE compression_events (id INTEGER PRIMARY KEY, provider TEXT);`,
		`INSERT INTO compression_events (id, provider) VALUES (1, 'opencode');`,
	})
	mustWrite("compression/telemetry.db-wal", "wal-noise")
	mustWrite("compression/telemetry.db-shm", "shm-noise")
	mustWrite("compression/rtk/raw-output/0123456789abcdef01234567.txt", "raw-tool-output-secret")

	var zipBuf bytes.Buffer
	manifest, err := ExportDataBackupZip(ctx, store, "v2.0.0", &zipBuf)
	if err != nil {
		t.Fatalf("ExportDataBackupZip: %v", err)
	}
	if !slices.Contains(manifest.Excludes, "compression.telemetry") {
		t.Fatalf("expected manifest.Excludes to contain compression.telemetry, got %v", manifest.Excludes)
	}

	zr, err := zip.NewReader(bytes.NewReader(zipBuf.Bytes()), int64(zipBuf.Len()))
	if err != nil {
		t.Fatalf("zip.NewReader: %v", err)
	}
	entries := make(map[string]bool, len(zr.File))
	for _, f := range zr.File {
		entries[f.Name] = true
	}

	for _, want := range []string{"config.json", "compression/rtk/filters.toml", "compression/rtk/filters.json"} {
		if !entries[want] {
			t.Fatalf("expected %q in backup zip, got entries=%v", want, entries)
		}
	}
	for _, forbidden := range []string{
		"compression/telemetry.db",
		"compression/telemetry.db-wal",
		"compression/telemetry.db-shm",
		"compression/rtk/raw-output/0123456789abcdef01234567.txt",
	} {
		if entries[forbidden] {
			t.Fatalf("forbidden compression artifact %q leaked into backup zip", forbidden)
		}
	}

	// Verify StageDataImportZip + ApplyPendingDataImport restores custom RTK filters cleanly.
	dstRoot := t.TempDir()
	dstConfigPath := filepath.Join(dstRoot, "config.json")
	dstDataDir := filepath.Join(dstRoot, "data")
	if err := os.MkdirAll(dstDataDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := SaveInitialConfig(dstConfigPath, RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir: "data",
			Auth:    AuthConfig{Username: "old", Password: "old-password-123", SessionTTLMinutes: 60},
		},
	}, security.NewRedactor()); err != nil {
		t.Fatalf("seed dst config: %v", err)
	}
	zipPath := filepath.Join(t.TempDir(), "comp-backup.zip")
	if err := os.WriteFile(zipPath, zipBuf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := StageDataImportZip(ctx, zipPath, dstConfigPath, dstDataDir); err != nil {
		t.Fatalf("StageDataImportZip: %v", err)
	}
	applied, err := ApplyPendingDataImport(ctx, dstConfigPath, nil)
	if err != nil || !applied {
		t.Fatalf("ApplyPendingDataImport: applied=%v err=%v", applied, err)
	}
	gotToml, err := os.ReadFile(filepath.Join(dstDataDir, "compression", "rtk", "filters.toml"))
	if err != nil || string(gotToml) != tomlContent {
		t.Fatalf("restored filters.toml mismatch: got=%q err=%v", string(gotToml), err)
	}
	gotJSON, err := os.ReadFile(filepath.Join(dstDataDir, "compression", "rtk", "filters.json"))
	if err != nil || string(gotJSON) != jsonContent {
		t.Fatalf("restored filters.json mismatch: got=%q err=%v", string(gotJSON), err)
	}

	// Verify disallowed compression paths are rejected on import even if listed in manifest.
	for _, disallowed := range []string{
		"compression/telemetry.db",
		"compression/rtk/raw-output/0123456789abcdef01234567.txt",
	} {
		if isAllowedBackupArchivePath(disallowed) {
			t.Fatalf("isAllowedBackupArchivePath(%q) = true, want false", disallowed)
		}
	}
}

func TestRouter_DisabledKeyAndHeaderEnforceTightMaxBodyBytesAndStripHeaders(t *testing.T) {
	// Verify bounded pre-compression read cap math (never blindly 64 MiB for 8 MiB providers).
	if got := preCompressionReadCap(8 << 20); got != 16<<20 {
		t.Fatalf("preCompressionReadCap(8 MiB) = %d, want 16 MiB", got)
	}
	if got := preCompressionReadCap(20 << 20); got != 40<<20 {
		t.Fatalf("preCompressionReadCap(20 MiB) = %d, want 40 MiB", got)
	}
	if got := preCompressionReadCap(64 << 20); got != defaultGatewayMaxBodyBytes {
		t.Fatalf("preCompressionReadCap(64 MiB) = %d, want 64 MiB", got)
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	compCfg := compression.DefaultConfig()
	compCfg.Enabled = true
	compCfg.AllowRequestHeaderOverride = true

	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir:     dir,
			Auth:        AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Compression: &compCfg,
			Routing: RoutingConfig{
				DefaultProvider: "claude",
				Priority:        []ProviderID{"claude", "opencode"},
				CrossFailover:   true,
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"claude":   {Enabled: true, Config: json.RawMessage(`{}`)},
			"opencode": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}
	compSvc, err := compression.NewService(store.DataDir(), store.CompressionConfig, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer compSvc.Close()

	keys := NewKeyStore(store)
	keyOff, err := keys.CreateWithCompression("off-key", "sk-tight-off", []string{"*"}, nil, &compression.KeyOverride{Mode: "off"})
	if err != nil {
		t.Fatalf("CreateWithCompression off: %v", err)
	}
	keyInherit, err := keys.Create("inherit-key", "sk-tight-inherit", []string{"*"})
	if err != nil {
		t.Fatalf("Create inherit: %v", err)
	}

	var (
		gotTE        []string
		gotTEHeader  string
		gotCompReq   string
		gotSessReq   string
		upstreamHits int
	)
	cl := &mockGatewayProvider{
		id:           "claude",
		name:         "Claude",
		enabled:      true,
		maxBodyBytes: 128,
		models:       []ProviderModel{{ID: "claude-sonnet-4", Provider: "claude"}},
		handles:      map[string]bool{"claude-sonnet-4": true},
		handlerFn: func(w http.ResponseWriter, r *http.Request) {
			upstreamHits++
			gotTE = slices.Clone(r.TransferEncoding)
			gotTEHeader = r.Header.Get("Transfer-Encoding")
			gotCompReq = r.Header.Get(CompressionHeaderName)
			gotSessReq = r.Header.Get(SessionHeaderName)
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		},
	}
	oc := &mockGatewayProvider{
		id:           "opencode",
		name:         "OpenCode",
		enabled:      true,
		maxBodyBytes: 128,
		models:       []ProviderModel{{ID: "claude-sonnet-4", Provider: "opencode"}},
		handles:      map[string]bool{"claude-sonnet-4": true},
	}
	reg := NewRegistry()
	if err := reg.Register(cl); err != nil {
		t.Fatal(err)
	}
	if err := reg.Register(oc); err != nil {
		t.Fatal(err)
	}
	router := NewGatewayRouterWithExtras(store, reg, keys, nil, GatewayExtras{Compression: compSvc})

	hugePayload := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"user","content":"` + strings.Repeat("x", 100<<10) + `"}]}`)

	cases := []struct {
		name    string
		target  string
		apiKey  string
		compHdr string
	}{
		{"key_off_explicit", "/claude/v1/messages", keyOff.Key, ""},
		{"key_off_standard", "/v1/chat/completions", keyOff.Key, ""},
		{"header_off_explicit", "/claude/v1/messages", keyInherit.Key, "off"},
		{"header_off_standard", "/v1/chat/completions", keyInherit.Key, "off"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			cr := &countingBodyReader{r: bytes.NewReader(hugePayload)}
			req := httptest.NewRequest(http.MethodPost, tc.target, cr)
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", "Bearer "+tc.apiKey)
			if tc.compHdr != "" {
				req.Header.Set(CompressionHeaderName, tc.compHdr)
			}
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, req)
			if rec.Code != http.StatusRequestEntityTooLarge {
				t.Fatalf("%s status = %d, want 413: %s", tc.name, rec.Code, rec.Body.String())
			}
			if cr.n > 4096 {
				t.Fatalf("%s buffered %d bytes despite compression disabled for key/header; expected tight read stop near 128 bytes", tc.name, cr.n)
			}
		})
	}
	if upstreamHits != 0 {
		t.Fatalf("expected 0 upstream hits for oversized disabled requests, got %d", upstreamHits)
	}

	// Verify L-3: cloneGatewayRequest strips Transfer-Encoding, X-Unified2API-Compression, and X-Unified2API-Session-Id.
	smallBody := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"user","content":"hi"}]}`)
	req := httptest.NewRequest(http.MethodPost, "/claude/v1/messages", bytes.NewReader(smallBody))
	req.TransferEncoding = []string{"chunked"}
	req.Header.Set("Transfer-Encoding", "chunked")
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+keyInherit.Key)
	req.Header.Set(CompressionHeaderName, "safe")
	req.Header.Set(SessionHeaderName, "sess-secret-1")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("small request failed: %d %s", rec.Code, rec.Body.String())
	}
	if len(gotTE) != 0 || gotTEHeader != "" || gotCompReq != "" || gotSessReq != "" {
		t.Fatalf("cloneGatewayRequest leaked upstream headers: te=%v teHdr=%q comp=%q sess=%q", gotTE, gotTEHeader, gotCompReq, gotSessReq)
	}
}

func TestRouter_AdaptiveContextBudgetLiveEscalation(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	compCfg := compression.DefaultConfig()
	compCfg.Enabled = true
	compCfg.ActiveComboID = "safe-lossless"
	compCfg.ContextBudget = compression.ContextBudgetConfig{
		Mode:           "floor",
		Policy:         "absolute",
		AbsoluteBudget: 1024,
	}

	store, err := SaveInitialConfig(cfgPath, RootConfig{
		Version: 1,
		Hub: HubConfig{
			DataDir:     dir,
			Auth:        AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
			Compression: &compCfg,
			Routing: RoutingConfig{
				DefaultProvider: "opencode",
				Priority:        []ProviderID{"opencode"},
			},
			APIKeys: []APIKeyRecord{
				{ID: "k-adapt", Name: "adapt", Key: "sk-adapt-1", Scopes: []string{"*"}, Enabled: true},
			},
		},
		Providers: map[ProviderID]ProviderEntry{
			"opencode": {Enabled: true, Config: json.RawMessage(`{}`)},
		},
	}, nil)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}
	compSvc, err := compression.NewService(store.DataDir(), store.CompressionConfig, nil)
	if err != nil {
		t.Fatalf("NewService: %v", err)
	}
	defer compSvc.Close()

	var gotBody []byte
	oc := &mockGatewayProvider{
		id:           "opencode",
		name:         "OpenCode",
		enabled:      true,
		maxBodyBytes: 4 << 20,
		models:       []ProviderModel{{ID: "custom-unknown-model", Provider: "opencode"}, {ID: "gpt-4o", Provider: "opencode"}, {ID: "claude-sonnet-4", Provider: "opencode"}},
		handles:      map[string]bool{"custom-unknown-model": true, "gpt-4o": true, "claude-sonnet-4": true},
		handlerFn: func(w http.ResponseWriter, r *http.Request) {
			if r.GetBody != nil {
				if rc, err := r.GetBody(); err == nil {
					gotBody, _ = io.ReadAll(rc)
					_ = rc.Close()
				}
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"ok":true}`))
		},
	}
	reg := NewRegistry()
	if err := reg.Register(oc); err != nil {
		t.Fatal(err)
	}
	router := NewGatewayRouterWithExtras(store, reg, NewKeyStore(store), nil, GatewayExtras{Compression: compSvc})

	buildLargeProse := func(model string, maxTokens int) []byte {
		prose := strings.Repeat("Please basically make sure that in order to actually understand the very verbose explanation you carefully review every single redundant filler sentence in this paragraph. ", 45)
		payload := map[string]any{
			"model": model,
			"messages": []map[string]any{
				{"role": "user", "content": prose},
			},
		}
		if maxTokens > 0 {
			payload["max_tokens"] = maxTokens
		}
		b, _ := json.Marshal(payload)
		return b
	}

	// 1. Policy "absolute" MUST escalate on live traffic even for unknown model (ModelContextLimit == 0).
	absBody := buildLargeProse("custom-unknown-model", 0)
	gotBody = nil
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(absBody))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer sk-adapt-1")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("absolute policy request failed: %d %s", rec.Code, rec.Body.String())
	}
	if hdr := rec.Header().Get(CompressionHeaderName); !strings.Contains(hdr, "source=adaptive") {
		t.Fatalf("expected live absolute policy to escalate with source=adaptive, got %q", hdr)
	}
	if len(gotBody) == 0 || len(gotBody) >= len(absBody) {
		t.Fatalf("expected adaptive escalation to shrink body (orig=%d got=%d)", len(absBody), len(gotBody))
	}

	// 2. Policy "reserve-output" MUST infer context window for claude-sonnet-4 (200k) and gpt-4o (128k)
	//    and escalate live gateway requests when max_tokens reserves nearly the entire inferred window.
	if _, err := store.UpdateHub(func(h *HubConfig) error {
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
	for _, tc := range []struct {
		model     string
		maxTokens int
	}{
		{"claude-sonnet-4", 198500}, // 200_000 - 198_500 - 1024 = 476 token budget < ~1200 prompt tokens
		{"gpt-4o", 126500},          // 128_000 - 126_500 - 1024 = 476 token budget < ~1200 prompt tokens
	} {
		body := buildLargeProse(tc.model, tc.maxTokens)
		gotBody = nil
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer sk-adapt-1")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("reserve-output %s failed: %d %s", tc.model, rec.Code, rec.Body.String())
		}
		if hdr := rec.Header().Get(CompressionHeaderName); !strings.Contains(hdr, "source=adaptive") {
			t.Fatalf("expected reserve-output for %s to infer window and escalate with source=adaptive, got %q", tc.model, hdr)
		}
		if len(gotBody) == 0 || len(gotBody) >= len(body) {
			t.Fatalf("expected adaptive escalation for %s to shrink body (orig=%d got=%d)", tc.model, len(body), len(gotBody))
		}
	}
}
