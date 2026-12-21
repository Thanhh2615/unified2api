package freekit

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"unified2api/internal/hub"
	"unified2api/internal/security"
)

type stubExecutor struct {
	sendFn        func(ctx context.Context, client *http.Client, baseURL string, key KeyConfig, req *ChatRequest) (*SendResult, error)
	fetchModelsFn func(ctx context.Context, client *http.Client, baseURL string, key KeyConfig) ([]ModelEntry, error)
}

func (s *stubExecutor) Send(ctx context.Context, client *http.Client, baseURL string, key KeyConfig, req *ChatRequest) (*SendResult, error) {
	if s.sendFn != nil {
		return s.sendFn(ctx, client, baseURL, key, req)
	}
	return &SendResult{
		StatusCode: http.StatusOK,
		Response: &ChatResponse{
			ID:           "resp-stub",
			Model:        req.Model,
			Content:      "ok",
			FinishReason: "stop",
			Usage:        UsageInfo{PromptTokens: 3, CompletionTokens: 2, TotalTokens: 5},
		},
	}, nil
}

func (s *stubExecutor) FetchModels(ctx context.Context, client *http.Client, baseURL string, key KeyConfig) ([]ModelEntry, error) {
	if s.fetchModelsFn != nil {
		return s.fetchModelsFn(ctx, client, baseURL, key)
	}
	return DefaultCatalog(ProviderNvidiaNIM), nil
}

func newTestRuntime(t *testing.T, spec ProviderSpec, raw json.RawMessage, exec UpstreamExecutor, optsMut ...func(*RuntimeOptions)) (*Runtime, *security.Redactor, *bool) {
	t.Helper()
	redactor := security.NewRedactor()
	sh, err := NewSharedHub(nil, DefaultResilienceConfig())
	if err != nil {
		t.Fatalf("NewSharedHub: %v", err)
	}
	t.Cleanup(func() { sh.Close() })

	enabled := true
	opts := RuntimeOptions{
		Spec:             spec,
		SharedHub:        sh,
		DataDir:          t.TempDir(),
		InitialRawConfig: raw,
		Executor:         exec,
		Redactor:         redactor,
		IsEnabled:        func() bool { return enabled },
		SetEnabled: func(v bool) error {
			enabled = v
			return nil
		},
		OnSecretsChanged: func() {},
	}
	for _, fn := range optsMut {
		fn(&opts)
	}
	rt, err := NewRuntime(opts)
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	// Wait deterministically: a keyless catalog refresh may still be writing its
	// cache file, and t.TempDir removal must not race with that write.
	t.Cleanup(func() {
		_ = rt.Shutdown(nil)
	})
	redactor.ReplaceValues(rt.Secrets())
	return rt, redactor, &enabled
}

func TestCorruptConfigBoot(t *testing.T) {
	spec, ok := DefaultSpec(ProviderNvidiaNIM)
	if !ok {
		t.Fatal("missing nvidia-nim spec")
	}
	spec.KeylessModels = false
	enabled := true
	sh, err := NewSharedHub(nil, DefaultResilienceConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer sh.Close()

	var logBuf bytes.Buffer
	rt, err := NewRuntime(RuntimeOptions{
		Spec:             spec,
		SharedHub:        sh,
		DataDir:          t.TempDir(),
		InitialRawConfig: json.RawMessage(`{"unknown_corrupt_field": 999}`),
		Executor:         &stubExecutor{},
		IsEnabled:        func() bool { return enabled },
		SetEnabled: func(v bool) error {
			enabled = v
			return nil
		},
		WarnLogWriter: &logBuf,
	})
	if err != nil {
		t.Fatalf("corrupt persisted config must not abort boot, got err=%v", err)
	}
	defer rt.Shutdown(context.Background())

	if enabled {
		t.Fatal("expected corrupt config boot to force enabled=false")
	}
	if rt.Enabled() {
		t.Fatal("rt.Enabled() = true, want false after corrupt boot")
	}
	cfg := rt.Config()
	if cfg.BaseURL != spec.DefaultBaseURL || cfg.ProxyMode != ProxyModeDirect {
		t.Fatalf("expected spec defaults after corrupt boot, got %+v", cfg)
	}
	if !strings.Contains(logBuf.String(), "[FreeKit/nvidia-nim]") {
		t.Fatalf("expected concise warning log with [FreeKit/nvidia-nim], got %q", logBuf.String())
	}

	// Non-object JSON should also boot disabled with defaults.
	enabled2 := true
	rt2, err := NewRuntime(RuntimeOptions{
		Spec:             spec,
		SharedHub:        sh,
		DataDir:          t.TempDir(),
		InitialRawConfig: json.RawMessage(`"not-an-object"`),
		Executor:         &stubExecutor{},
		IsEnabled:        func() bool { return enabled2 },
		SetEnabled: func(v bool) error {
			enabled2 = v
			return nil
		},
	})
	if err != nil {
		t.Fatalf("non-object config must not abort boot, got err=%v", err)
	}
	defer rt2.Shutdown(context.Background())
	if enabled2 || rt2.Enabled() {
		t.Fatal("expected non-object corrupt config to boot disabled")
	}
}

func TestAllKeysCapped429(t *testing.T) {
	spec, _ := DefaultSpec(ProviderNvidiaNIM)
	raw := json.RawMessage(`{
		"default_rpm": 1,
		"max_concurrency": 6,
		"keys": [
			{"id": "k1", "name": "Key 1", "api_key": "nvapi-cap-1"},
			{"id": "k2", "name": "Key 2", "api_key": "nvapi-cap-2"}
		]
	}`)

	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	rt, _, _ := newTestRuntime(t, spec, raw, &stubExecutor{}, func(o *RuntimeOptions) {
		o.Now = func() time.Time { return now }
	})
	rt.EnsureStarted()

	// Exhaust 1 RPM on k1 and k2 via gateway requests.
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"nvidia/nemotron-3-ultra-550b-a55b","messages":[{"role":"user","content":"hi"}]}`))
		rec := httptest.NewRecorder()
		rt.GatewayHandler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("warmup request %d status = %d: %s", i+1, rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("X-Freekit-Provider"); got != ProviderNvidiaNIM {
			t.Fatalf("X-Freekit-Provider = %q, want %q", got, ProviderNvidiaNIM)
		}
	}

	// 3rd request: every key is at RPM cap -> must return 429 with Retry-After and X-Freekit-Provider.
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"nvidia/nemotron-3-ultra-550b-a55b","messages":[{"role":"user","content":"hi"}]}`))
	rec := httptest.NewRecorder()
	rt.GatewayHandler().ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when all keys capped, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("X-Freekit-Provider"); got != ProviderNvidiaNIM {
		t.Fatalf("429 X-Freekit-Provider = %q, want %q", got, ProviderNvidiaNIM)
	}
	raStr := strings.TrimSpace(rec.Header().Get("Retry-After"))
	raSec, err := strconv.Atoi(raStr)
	if err != nil || raSec <= 0 {
		t.Fatalf("expected positive integer Retry-After header, got %q (%v)", raStr, err)
	}
}

func TestSessionAffinityAndAttemptCap(t *testing.T) {
	spec, _ := DefaultSpec(ProviderNvidiaNIM)
	spec.KeylessModels = false
	keys := make([]KeyConfig, 12)
	for i := range keys {
		keys[i] = KeyConfig{
			ID:     fmt.Sprintf("k-%02d", i),
			Name:   fmt.Sprintf("Key %02d", i),
			APIKey: fmt.Sprintf("nvapi_secret_%02d", i),
		}
	}
	cfg := DefaultProviderConfig(spec)
	cfg.Strategy = StrategySessionSticky
	cfg.Keys = keys
	raw, _ := json.Marshal(cfg)

	var seenMu sync.Mutex
	seenKeys := make([]string, 0, 12)
	var sawUpstreamSessionHeader atomic.Bool

	// Use real httptest upstream server to prove X-Session-Id is never forwarded.
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Session-Id") != "" || r.Header.Get("x-session-id") != "" {
			sawUpstreamSessionHeader.Store(true)
		}
		auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		seenMu.Lock()
		seenKeys = append(seenKeys, auth)
		seenMu.Unlock()

		// Return 429 with Retry-After=5s on attempt 1..8 when model == "fail-cap-model", else 200.
		body, _ := io.ReadAll(r.Body)
		if strings.Contains(string(body), "fail-cap") {
			w.Header().Set("Retry-After", "40")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limited"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"id":"c1","choices":[{"message":{"role":"assistant","content":"pinned-ok"},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`))
	}))
	defer upstream.Close()

	exec := &stubExecutor{
		sendFn: func(ctx context.Context, client *http.Client, baseURL string, key KeyConfig, req *ChatRequest) (*SendResult, error) {
			payload, _ := json.Marshal(map[string]any{"model": req.Model})
			httpReq, _ := http.NewRequestWithContext(ctx, http.MethodPost, upstream.URL+"/chat/completions", bytes.NewReader(payload))
			httpReq.Header.Set("Authorization", "Bearer "+key.APIKey)
			httpReq.Header.Set("Content-Type", "application/json")
			resp, err := DoRequestAndPeek(ctx, client, httpReq, ProviderNvidiaNIM, req.Stream, nil, 5*time.Minute)
			if err != nil {
				return nil, err
			}
			defer resp.Body.Close()
			b, _ := io.ReadAll(resp.Body)
			parsed, err := DecodeOpenAIChatResponse(b, req.Model)
			if err != nil {
				return nil, err
			}
			return &SendResult{StatusCode: resp.StatusCode, Response: parsed}, nil
		},
	}

	rt, _, _ := newTestRuntime(t, spec, raw, exec)
	rt.EnsureStarted()

	// 1. Two requests with same X-Session-Id pin to the same key, and X-Session-Id is never sent upstream.
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"meta/llama-3.3-70b-instruct","messages":[{"role":"user","content":"hi"}]}`))
		req.Header.Set("X-Session-Id", "user-session-xyz-999")
		rec := httptest.NewRecorder()
		rt.GatewayHandler().ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("session req %d = %d: %s", i+1, rec.Code, rec.Body.String())
		}
	}
	if sawUpstreamSessionHeader.Load() {
		t.Fatal("X-Session-Id header MUST NEVER be forwarded upstream")
	}
	seenMu.Lock()
	if len(seenKeys) != 2 || seenKeys[0] != seenKeys[1] {
		t.Fatalf("expected same session key pinned across requests, got %v", seenKeys)
	}
	seenKeys = seenKeys[:0]
	seenMu.Unlock()

	// 2. RetryAfterMaxSec does not abort immediate key failover (no wall-clock sleep occurs):
	// with 12 keys returning Retry-After=40s and RetryAfterMaxSec=100, failover tries all 8 capped attempts.
	_ = rt.sharedHub.UpdateResilience(ResilienceConfig{
		BaseCooldownSec:      15,
		MaxBackoffSteps:      4,
		RetryAfterMaxSec:     100,
		AuthFailureThreshold: 2,
		CBFailureThreshold:   5,
		CBResetSec:           60,
		RecoveryProbeSec:     60,
	})
	rt.catalog.MergeUpstream([]ModelEntry{{ID: "fail-cap-model", ProviderID: ProviderNvidiaNIM, Free: true}}, time.Now())
	reqBound := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"fail-cap-model","messages":[{"role":"user","content":"hi"}]}`))
	recBound := httptest.NewRecorder()
	rt.GatewayHandler().ServeHTTP(recBound, reqBound)
	if recBound.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429 when all attempted keys are rate limited, got %d: %s", recBound.Code, recBound.Body.String())
	}
	seenMu.Lock()
	boundedCount := len(seenKeys)
	seenKeys = seenKeys[:0]
	seenMu.Unlock()
	if boundedCount != 12 {
		t.Fatalf("expected immediate failover to try all 12 eligible candidates, got %d", boundedCount)
	}

	// 3. Dynamic attempt cap reaches all 12 keys (up to max 24) when RetryAfterMaxSec is generous.
	rt.pool.ClearCooldown("", "")
	_ = rt.sharedHub.UpdateResilience(ResilienceConfig{
		BaseCooldownSec:      15,
		MaxBackoffSteps:      4,
		RetryAfterMaxSec:     600,
		AuthFailureThreshold: 2,
		CBFailureThreshold:   5,
		CBResetSec:           60,
		RecoveryProbeSec:     60,
	})
	reqCap := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"fail-cap-model","messages":[{"role":"user","content":"hi"}]}`))
	recCap := httptest.NewRecorder()
	rt.GatewayHandler().ServeHTTP(recCap, reqCap)
	seenMu.Lock()
	cappedAttempts := len(seenKeys)
	seenMu.Unlock()
	if cappedAttempts != 12 {
		t.Fatalf("expected dynamic attempt cap to reach all 12 keys, got %d", cappedAttempts)
	}
}

func TestKeysImportSSE(t *testing.T) {
	spec, _ := DefaultSpec(ProviderCloudflare)
	// Seed 1 existing key to verify duplicate skip by key hash.
	raw := json.RawMessage(`{
		"keys": [
			{"id": "existing-1", "name": "cf-existing", "api_key": "cfat_existing_secret_001", "account_id": "acct-existing"}
		]
	}`)

	exec := &stubExecutor{
		fetchModelsFn: func(_ context.Context, _ *http.Client, _ string, key KeyConfig) ([]ModelEntry, error) {
			if strings.Contains(key.APIKey, "invalid") {
				return nil, &UpstreamCallError{
					Classified: ClassifiedError{Class: ErrClassAuth, StatusCode: 401, Message: "invalid token " + key.APIKey},
					Sanitized:  &SanitizedError{StatusCode: 401, Class: ErrClassAuth, Message: "invalid token ***"},
				}
			}
			return []ModelEntry{{ID: "@cf/zai-org/glm-4.7-flash", ProviderID: ProviderCloudflare, Free: true}}, nil
		},
	}

	rt, redactor, _ := newTestRuntime(t, spec, raw, exec, func(o *RuntimeOptions) {
		o.ResolveAccountID = func(_ context.Context, _ *http.Client, _ string, key KeyConfig) (string, error) {
			if key.AccountID != "" {
				return key.AccountID, nil
			}
			return "auto-acct-123", nil
		}
	})

	deps := hub.AdminDeps{
		VerifyPassword: func(p string) bool { return p == "admin-pass-123" },
		RefreshSecrets: func() { redactor.ReplaceValues(rt.Secrets()) },
	}
	admin := rt.AdminHandler(deps)

	// 1. Line-based import with BOM, CRLF, duplicate, invalid, and auto-resolved account_id.
	batchText := "\uFEFF# header comment\r\n" +
		"dup|acct-existing|cfat_existing_secret_001\r\n" +
		"cf-good-1|0123456789abcdef0123456789abcdef|cfat_live_valid_111|team-a\r\n" +
		"cf-bad-1|fedcba9876543210fedcba9876543210|cfat_invalid_222\r\n" +
		"cf-auto|cfat_auto_acct_333\r\n"

	payload, _ := json.Marshal(map[string]any{"raw": batchText, "validate": true})
	req := httptest.NewRequest(http.MethodPost, "/keys/import", bytes.NewReader(payload))
	rec := httptest.NewRecorder()
	admin.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("POST /keys/import status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Header().Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected SSE Content-Type, got %q", rec.Header().Get("Content-Type"))
	}
	body := rec.Body.String()
	if strings.Contains(body, "cfat_live_valid_111") || strings.Contains(body, "cfat_invalid_222") {
		t.Fatalf("SSE import output leaked raw key: %s", body)
	}

	events := parseSSEEvents(t, body)
	if len(events) < 3 {
		t.Fatalf("expected start + progress + done SSE events, got %d: %s", len(events), body)
	}
	if events[0].name != "start" || int(events[0].data["total"].(float64)) != 4 {
		t.Fatalf("unexpected start event: %+v", events[0])
	}
	last := events[len(events)-1]
	if last.name != "done" ||
		int(last.data["added"].(float64)) != 2 ||
		int(last.data["skipped"].(float64)) != 1 ||
		int(last.data["invalid"].(float64)) != 1 {
		t.Fatalf("unexpected done event: %+v (full=%s)", last, body)
	}

	// Verify auto-resolved account_id saved on cf-auto.
	keysList := rt.pool.KeySnapshots()
	foundAuto := false
	for _, k := range keysList {
		if k.Name == "cf-auto" && k.AccountID == "auto-acct-123" {
			foundAuto = true
		}
	}
	if !foundAuto {
		t.Fatalf("expected auto-resolved account_id on cf-auto, got %+v", keysList)
	}

	// 2. JSON array tolerance via POST /keys/import.
	jsonPayload, _ := json.Marshal(map[string]any{
		"raw":      `[{"name":"cf-json","account_id":"acct-j1","api_key":"cfat_json_valid_444"}]`,
		"validate": false,
	})
	req2 := httptest.NewRequest(http.MethodPost, "/keys/import", bytes.NewReader(jsonPayload))
	rec2 := httptest.NewRecorder()
	admin.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("JSON array /keys/import status = %d: %s", rec2.Code, rec2.Body.String())
	}
	events2 := parseSSEEvents(t, rec2.Body.String())
	last2 := events2[len(events2)-1]
	if last2.name != "done" || int(last2.data["added"].(float64)) != 1 {
		t.Fatalf("JSON array import done mismatch: %+v", last2)
	}
}

func TestRuntimeGatewayPeekScopeCancelAndAdminCRUD(t *testing.T) {
	spec, _ := DefaultSpec(ProviderNvidiaNIM)
	spec.KeylessModels = false
	raw := json.RawMessage(`{
		"strategy": "fill_first",
		"keys": [
			{"id": "k1", "name": "Key One", "api_key": "nvapiSecretOne11111", "account_id": "proj-1"},
			{"id": "k2", "name": "Key Two", "api_key": "nvapiSecretTwo22222", "account_id": "proj-2"}
		]
	}`)

	var callSeq atomic.Int32
	exec := &stubExecutor{
		sendFn: func(ctx context.Context, _ *http.Client, _ string, key KeyConfig, req *ChatRequest) (*SendResult, error) {
			n := callSeq.Add(1)
			if req.Model == "cancel-model" {
				return nil, context.Canceled
			}
			// On key k1 with stream=true, simulate HTTP 200 with JSON error caught by PeekResponseForError BEFORE committing SSE 200!
			if key.ID == "k1" && req.Stream {
				fake200Err := &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"rate_limit","message":"quota hit for nvapiSecretOne11111"}}`)),
				}
				_, ce, se := PeekResponseForError(fake200Err, ProviderNvidiaNIM, true, nil, time.Minute)
				if ce != nil {
					return nil, &UpstreamCallError{Classified: *ce, Sanitized: se}
				}
			}
			if req.Stream {
				return &SendResult{
					StatusCode: http.StatusOK,
					Stream: &sliceStreamStub{deltas: []StreamDelta{
						{ID: fmt.Sprintf("c-%d", n), Content: "hello from " + key.ID},
						{FinishReason: "stop", Usage: &UsageInfo{PromptTokens: 4, CompletionTokens: 3, TotalTokens: 7}},
					}},
				}, nil
			}
			return &SendResult{
				StatusCode: http.StatusOK,
				Response: &ChatResponse{
					ID:           "resp-1",
					Model:        req.Model,
					Content:      "reply from " + key.ID,
					FinishReason: "stop",
					Usage:        UsageInfo{PromptTokens: 5, CompletionTokens: 4, TotalTokens: 9},
				},
			}, nil
		},
		fetchModelsFn: func(_ context.Context, _ *http.Client, _ string, key KeyConfig) ([]ModelEntry, error) {
			if key.ID == "k1" {
				return nil, &UpstreamCallError{
					Classified: ClassifiedError{Class: ErrClassAuth, StatusCode: 401, Message: "bad key"},
					Sanitized:  &SanitizedError{StatusCode: 401, Class: ErrClassAuth, Message: "bad key"},
				}
			}
			return DefaultCatalog(ProviderNvidiaNIM), nil
		},
	}

	var extraHit atomic.Bool
	rt, redactor, _ := newTestRuntime(t, spec, raw, exec, func(o *RuntimeOptions) {
		o.ExtraAdminRoutes = func(mux *http.ServeMux, _ hub.AdminDeps) {
			mux.HandleFunc("POST /custom-hook", func(w http.ResponseWriter, _ *http.Request) {
				extraHit.Store(true)
				writeJSON(w, http.StatusOK, map[string]any{"custom": true})
			})
		}
	})
	rt.EnsureStarted()

	if rt.MaxBodyBytes() != 8<<20 {
		t.Fatalf("MaxBodyBytes = %d, want 8 MiB", rt.MaxBodyBytes())
	}

	// 1. Pre-commit streaming peek failover from k1 to k2 on /v1/messages (Anthropic SSE).
	reqStream := httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{
		"model": "nvidia/nemotron-3-ultra-550b-a55b",
		"stream": true,
		"max_tokens": 128,
		"messages": [{"role":"user","content":"hi"}]
	}`))
	recStream := httptest.NewRecorder()
	rt.GatewayHandler().ServeHTTP(recStream, reqStream)
	if recStream.Code != http.StatusOK {
		t.Fatalf("pre-commit peek failover status = %d: %s", recStream.Code, recStream.Body.String())
	}
	if !strings.Contains(recStream.Body.String(), "hello from k2") || !strings.Contains(recStream.Body.String(), "event: message_stop") {
		t.Fatalf("expected Anthropic SSE failover output from k2, got:\n%s", recStream.Body.String())
	}
	if strings.Contains(recStream.Body.String(), "nvapiSecretOne11111") {
		t.Fatal("leaked secret in SSE response")
	}

	// 2. context.Canceled never penalizes keys.
	rt.pool.ClearCooldown("", "")
	rt.catalog.MergeUpstream(append(DefaultCatalog(ProviderNvidiaNIM), ModelEntry{ID: "cancel-model", ProviderID: ProviderNvidiaNIM, Free: true}), time.Now())
	reqCancel := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"cancel-model","messages":[{"role":"user","content":"hi"}]}`))
	recCancel := httptest.NewRecorder()
	rt.GatewayHandler().ServeHTTP(recCancel, reqCancel)
	if len(rt.pool.CooldownSnapshot()) != 0 {
		t.Fatalf("context.Canceled must never penalize keys, got cooldowns=%+v", rt.pool.CooldownSnapshot())
	}

	// 3. ProviderKeyScope (mode: "accounts" pins exact ID/Name/AccountID; unknown mode fails closed).
	scopedCtx := hub.WithGatewayAPIKey(context.Background(), hub.APIKeyRecord{
		ID:     "hub-key-1",
		Scopes: []string{"nvidia-nim"},
		ProviderScopes: map[hub.ProviderID]hub.ProviderKeyScope{
			"nvidia-nim": {Mode: "accounts", Accounts: []string{"proj-2"}},
		},
	})
	reqScoped := httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"nvidia/nemotron-3-ultra-550b-a55b","input":"hi"}`)).WithContext(scopedCtx)
	recScoped := httptest.NewRecorder()
	rt.GatewayHandler().ServeHTTP(recScoped, reqScoped)
	if recScoped.Code != http.StatusOK || !strings.Contains(recScoped.Body.String(), "reply from k2") {
		t.Fatalf("accounts scope pinning by account_id failed: status=%d body=%s", recScoped.Code, recScoped.Body.String())
	}

	badScopeCtx := hub.WithGatewayAPIKey(context.Background(), hub.APIKeyRecord{
		ID:     "hub-key-bad",
		Scopes: []string{"nvidia-nim"},
		ProviderScopes: map[hub.ProviderID]hub.ProviderKeyScope{
			"nvidia-nim": {Mode: "unknown_mode", Accounts: []string{"k1"}},
		},
	})
	reqBadScope := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"nvidia/nemotron-3-ultra-550b-a55b","messages":[{"role":"user","content":"hi"}]}`)).WithContext(badScopeCtx)
	recBadScope := httptest.NewRecorder()
	rt.GatewayHandler().ServeHTTP(recBadScope, reqBadScope)
	if recBadScope.Code != http.StatusForbidden {
		t.Fatalf("unknown scope mode must fail closed with 403, got %d", recBadScope.Code)
	}

	// 4. Admin API checks: overview, masked keys, reveal password gate, delete-invalid, config validation, logs & SSE stream, MaxBytesReader, ExtraAdminRoutes.
	refreshCalls := 0
	admin := rt.AdminHandler(hub.AdminDeps{
		VerifyPassword: func(pw string) bool { return pw == "correct-pw" },
		RefreshSecrets: func() {
			refreshCalls++
			redactor.ReplaceValues(rt.Secrets())
		},
	})

	// Overview shape.
	ovRec := httptest.NewRecorder()
	admin.ServeHTTP(ovRec, httptest.NewRequest(http.MethodGet, "/overview", nil))
	if ovRec.Code != http.StatusOK || !strings.Contains(ovRec.Body.String(), `"requests_60m"`) || !strings.Contains(ovRec.Body.String(), `"provider_id":"nvidia-nim"`) {
		t.Fatalf("GET /overview mismatch: code=%d body=%s", ovRec.Code, ovRec.Body.String())
	}

	// GET /keys must mask secrets.
	keysRec := httptest.NewRecorder()
	admin.ServeHTTP(keysRec, httptest.NewRequest(http.MethodGet, "/keys", nil))
	if strings.Contains(keysRec.Body.String(), "nvapiSecretOne11111") || strings.Contains(keysRec.Body.String(), "nvapiSecretTwo22222") {
		t.Fatalf("GET /keys leaked raw API keys: %s", keysRec.Body.String())
	}

	// POST /keys/{id}/reveal: 403 on wrong password, 200 on right password.
	revWrong := httptest.NewRecorder()
	admin.ServeHTTP(revWrong, httptest.NewRequest(http.MethodPost, "/keys/k1/reveal", strings.NewReader(`{"password":"wrong"}`)))
	if revWrong.Code != http.StatusForbidden {
		t.Fatalf("reveal wrong password = %d, want 403", revWrong.Code)
	}
	revOK := httptest.NewRecorder()
	admin.ServeHTTP(revOK, httptest.NewRequest(http.MethodPost, "/keys/k1/reveal", strings.NewReader(`{"password":"correct-pw"}`)))
	if revOK.Code != http.StatusOK || !strings.Contains(revOK.Body.String(), "nvapiSecretOne11111") {
		t.Fatalf("reveal right password failed: code=%d body=%s", revOK.Code, revOK.Body.String())
	}

	// POST /keys/export password gate.
	expWrong := httptest.NewRecorder()
	admin.ServeHTTP(expWrong, httptest.NewRequest(http.MethodPost, "/keys/export", strings.NewReader(`{"password":"wrong"}`)))
	if expWrong.Code != http.StatusForbidden {
		t.Fatalf("export wrong password = %d, want 403", expWrong.Code)
	}
	expOK := httptest.NewRecorder()
	admin.ServeHTTP(expOK, httptest.NewRequest(http.MethodPost, "/keys/export", strings.NewReader(`{"password":"correct-pw","ids":["k2"]}`)))
	if expOK.Code != http.StatusOK || !strings.Contains(expOK.Body.String(), "nvapiSecretTwo22222") || strings.Contains(expOK.Body.String(), "nvapiSecretOne11111") {
		t.Fatalf("export filtered failed: code=%d body=%s", expOK.Code, expOK.Body.String())
	}

	// POST /keys/test-all then POST /keys/delete-invalid removes only k1.
	testAllRec := httptest.NewRecorder()
	admin.ServeHTTP(testAllRec, httptest.NewRequest(http.MethodPost, "/keys/test-all", strings.NewReader(`{}`)))
	if testAllRec.Code != http.StatusOK {
		t.Fatalf("test-all = %d: %s", testAllRec.Code, testAllRec.Body.String())
	}
	delInvRec := httptest.NewRecorder()
	admin.ServeHTTP(delInvRec, httptest.NewRequest(http.MethodPost, "/keys/delete-invalid", strings.NewReader(`{}`)))
	if delInvRec.Code != http.StatusOK || !strings.Contains(delInvRec.Body.String(), `"removed":1`) {
		t.Fatalf("delete-invalid = %d: %s", delInvRec.Code, delInvRec.Body.String())
	}
	if len(rt.pool.KeySnapshots()) != 1 || rt.pool.KeySnapshots()[0].ID != "k2" || refreshCalls == 0 {
		t.Fatalf("expected only k2 remaining + RefreshSecrets called, got keys=%+v refresh=%d", rt.pool.KeySnapshots(), refreshCalls)
	}

	// PUT /config rejects alias loop / shadow and accepts valid config.
	badAliasRec := httptest.NewRecorder()
	admin.ServeHTTP(badAliasRec, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(`{"aliases":{"nvidia/nemotron-3-ultra-550b-a55b":"meta/llama-3.3-70b-instruct"}}`)))
	if badAliasRec.Code != http.StatusBadRequest {
		t.Fatalf("expected shadowed alias rejected with 400, got %d", badAliasRec.Code)
	}

	// MaxBytesReader rejects oversized admin body (> 1 MiB on /config).
	hugeBody := `{"title":"` + strings.Repeat("a", (2<<20)+100) + `"}`
	hugeRec := httptest.NewRecorder()
	admin.ServeHTTP(hugeRec, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(hugeBody)))
	if hugeRec.Code != http.StatusRequestEntityTooLarge && hugeRec.Code != http.StatusBadRequest {
		t.Fatalf("expected oversized admin body rejected, got %d", hugeRec.Code)
	}

	// ExtraAdminRoutes hook works.
	extraRec := httptest.NewRecorder()
	admin.ServeHTTP(extraRec, httptest.NewRequest(http.MethodPost, "/custom-hook", strings.NewReader(`{}`)))
	if extraRec.Code != http.StatusOK || !extraHit.Load() {
		t.Fatalf("ExtraAdminRoutes hook failed: code=%d", extraRec.Code)
	}

	// GET /logs must contain zero raw secrets.
	logsRec := httptest.NewRecorder()
	admin.ServeHTTP(logsRec, httptest.NewRequest(http.MethodGet, "/logs", nil))
	if logsRec.Code != http.StatusOK {
		t.Fatalf("GET /logs = %d", logsRec.Code)
	}
	if strings.Contains(logsRec.Body.String(), "nvapiSecretOne11111") || strings.Contains(logsRec.Body.String(), "nvapiSecretTwo22222") {
		t.Fatalf("logs leaked secrets: %s", logsRec.Body.String())
	}

	// GET /logs/stream SSE pushes live redacted events cleanly.
	streamCtx, cancelStream := context.WithCancel(context.Background())
	defer cancelStream()
	srv := httptest.NewServer(admin)
	defer srv.Close()
	sseReq, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, srv.URL+"/logs/stream", nil)
	sseResp, err := srv.Client().Do(sseReq)
	if err != nil {
		t.Fatal(err)
	}
	defer sseResp.Body.Close()

	rt.logs.Append(LogEntry{
		Model:      "nvidia/nemotron-3-ultra-550b-a55b",
		Status:     429,
		Detail:     "failover with nvapiSecretTwo22222 \x1b[31mred\x1b[0m",
		ProviderID: ProviderNvidiaNIM,
	})

	scanner := bufio.NewScanner(sseResp.Body)
	foundLiveLog := false
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") && strings.Contains(line, "nvidia/nemotron-3-ultra-550b-a55b") {
			if strings.Contains(line, "nvapiSecretTwo22222") || strings.Contains(line, "\x1b[") {
				t.Fatalf("SSE log leaked secret or ANSI: %s", line)
			}
			foundLiveLog = true
			break
		}
	}
	cancelStream()
	if !foundLiveLog {
		t.Fatal("expected live SSE log event on /logs/stream")
	}

	// Shutdown cleanly exits goroutines.
	before := runtime.NumGoroutine()
	if err := rt.Shutdown(context.Background()); err != nil {
		t.Fatalf("Shutdown failed: %v", err)
	}
	time.Sleep(50 * time.Millisecond)
	after := runtime.NumGoroutine()
	if after > before+2 {
		t.Fatalf("possible goroutine leak after Shutdown: before=%d after=%d", before, after)
	}
}

type sseParsedEvent struct {
	name string
	data map[string]any
}

func parseSSEEvents(t *testing.T, raw string) []sseParsedEvent {
	t.Helper()
	var out []sseParsedEvent
	blocks := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n\n")
	for _, block := range blocks {
		block = strings.TrimSpace(block)
		if block == "" {
			continue
		}
		var name string
		var dataLines []string
		for _, line := range strings.Split(block, "\n") {
			if strings.HasPrefix(line, "event:") {
				name = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			} else if strings.HasPrefix(line, "data:") {
				dataLines = append(dataLines, strings.TrimSpace(strings.TrimPrefix(line, "data:")))
			}
		}
		if len(dataLines) == 0 {
			continue
		}
		var m map[string]any
		if err := json.Unmarshal([]byte(strings.Join(dataLines, "\n")), &m); err != nil {
			t.Fatalf("invalid SSE JSON %q: %v", strings.Join(dataLines, "\n"), err)
		}
		out = append(out, sseParsedEvent{name: name, data: m})
	}
	return out
}

type sliceStreamStub struct {
	deltas []StreamDelta
	idx    int
}

func (s *sliceStreamStub) Next() (StreamDelta, error) {
	if s.idx >= len(s.deltas) {
		return StreamDelta{}, io.EOF
	}
	d := s.deltas[s.idx]
	s.idx++
	return d, nil
}

func (s *sliceStreamStub) Close() error { return nil }

func TestProviderConfigMaxBodyBytesOverride(t *testing.T) {
	spec, ok := DefaultSpec(ProviderNvidiaNIM)
	if !ok {
		t.Fatal("missing nvidia-nim spec")
	}
	spec.KeylessModels = false
	raw := json.RawMessage(`{"keys":[{"id":"k1","name":"K1","api_key":"nvapi_body_1"}]}`)
	var saved ProviderConfig
	var saveCount int
	rt, _, _ := newTestRuntime(t, spec, raw, &stubExecutor{}, func(o *RuntimeOptions) {
		o.OnSave = func(c ProviderConfig) error {
			saved = c
			saveCount++
			return nil
		}
	})
	rt.EnsureStarted()
	adapter := NewHubAdapter(rt)
	admin := rt.AdminHandler(hub.AdminDeps{})

	// 1. Default reports 8 MiB.
	if got := rt.MaxBodyBytes(); got != DefaultMaxBodyBytes {
		t.Fatalf("default rt.MaxBodyBytes() = %d, want %d", got, DefaultMaxBodyBytes)
	}
	if got := adapter.MaxBodyBytes(); got != DefaultMaxBodyBytes {
		t.Fatalf("default adapter.MaxBodyBytes() = %d, want %d", got, DefaultMaxBodyBytes)
	}
	if got := adapter.Status(context.Background()).MaxBodyBytes; got != DefaultMaxBodyBytes {
		t.Fatalf("default adapter.Status().MaxBodyBytes = %d, want %d", got, DefaultMaxBodyBytes)
	}

	// 2. PUT {"max_body_bytes":4194304} overrides runtime, adapter, status, and persisted config.
	putRec := httptest.NewRecorder()
	admin.ServeHTTP(putRec, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(`{"max_body_bytes":4194304}`)))
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /config 4 MiB failed: %d %s", putRec.Code, putRec.Body.String())
	}
	if saveCount != 1 || saved.MaxBodyBytes != 4194304 {
		t.Fatalf("expected OnSave with MaxBodyBytes=4194304, got saveCount=%d saved=%d", saveCount, saved.MaxBodyBytes)
	}
	if rt.MaxBodyBytes() != 4194304 || adapter.MaxBodyBytes() != 4194304 || adapter.Status(context.Background()).MaxBodyBytes != 4194304 {
		t.Fatalf("effective MaxBodyBytes mismatch: rt=%d adapter=%d status=%d", rt.MaxBodyBytes(), adapter.MaxBodyBytes(), adapter.Status(context.Background()).MaxBodyBytes)
	}

	getRec := httptest.NewRecorder()
	admin.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/config", nil))
	var cfgResp struct {
		Config map[string]any `json:"config"`
	}
	_ = json.Unmarshal(getRec.Body.Bytes(), &cfgResp)
	if int64(cfgResp.Config["max_body_bytes"].(float64)) != 4194304 {
		t.Fatalf("GET /config max_body_bytes = %v, want 4194304", cfgResp.Config["max_body_bytes"])
	}

	// 3. Gateway MaxBytesReader enforces the 4 MiB override by rejecting a 5 MiB body with 413.
	oversized := fmt.Sprintf(`{"model":"meta/llama-3.3-70b-instruct","messages":[{"role":"user","content":"%s"}]}`, strings.Repeat("a", 5<<20))
	gwRec := httptest.NewRecorder()
	rt.GatewayHandler().ServeHTTP(gwRec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(oversized)))
	if gwRec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected 413 under 4 MiB cap for 5 MiB body, got %d: %s", gwRec.Code, gwRec.Body.String())
	}

	// 4. Out-of-range (< 0 and > 64 MiB) rejected 400 without mutating state.
	for _, bad := range []string{`{"max_body_bytes":-1}`, fmt.Sprintf(`{"max_body_bytes":%d}`, (64<<20)+1)} {
		badRec := httptest.NewRecorder()
		admin.ServeHTTP(badRec, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(bad)))
		if badRec.Code != http.StatusBadRequest || !strings.Contains(badRec.Body.String(), "invalid_config") {
			t.Fatalf("expected 400 invalid_config for %s, got %d %s", bad, badRec.Code, badRec.Body.String())
		}
		if rt.MaxBodyBytes() != 4194304 {
			t.Fatalf("rejected PUT %s mutated rt.MaxBodyBytes() to %d", bad, rt.MaxBodyBytes())
		}
	}

	// 5. Exact upper bound 64 MiB accepted, then 0 resets to spec default (8 MiB).
	maxRec := httptest.NewRecorder()
	admin.ServeHTTP(maxRec, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(fmt.Sprintf(`{"max_body_bytes":%d}`, 64<<20))))
	if maxRec.Code != http.StatusOK || rt.MaxBodyBytes() != 64<<20 {
		t.Fatalf("PUT 64 MiB boundary failed: code=%d got=%d", maxRec.Code, rt.MaxBodyBytes())
	}

	resetRec := httptest.NewRecorder()
	admin.ServeHTTP(resetRec, httptest.NewRequest(http.MethodPut, "/config", strings.NewReader(`{"max_body_bytes":0}`)))
	if resetRec.Code != http.StatusOK {
		t.Fatalf("PUT 0 reset failed: %d %s", resetRec.Code, resetRec.Body.String())
	}
	if rt.MaxBodyBytes() != DefaultMaxBodyBytes || adapter.MaxBodyBytes() != DefaultMaxBodyBytes || adapter.Status(context.Background()).MaxBodyBytes != DefaultMaxBodyBytes {
		t.Fatalf("expected reset to %d, got rt=%d adapter=%d status=%d", DefaultMaxBodyBytes, rt.MaxBodyBytes(), adapter.MaxBodyBytes(), adapter.Status(context.Background()).MaxBodyBytes)
	}
}

func TestRefreshModelsFetchesKeylessCatalogWithoutKeys(t *testing.T) {
	spec, ok := DefaultSpec(ProviderNvidiaNIM)
	if !ok {
		t.Fatal("missing nvidia-nim spec")
	}
	spec.KeylessModels = true
	calls := 0
	exec := &stubExecutor{fetchModelsFn: func(_ context.Context, _ *http.Client, baseURL string, key KeyConfig) ([]ModelEntry, error) {
		calls++
		if key.APIKey != "" {
			t.Fatalf("keyless fetch used API key %q", key.APIKey)
		}
		if !strings.Contains(baseURL, "integrate.api.nvidia.com") {
			t.Fatalf("baseURL = %q", baseURL)
		}
		return []ModelEntry{{
			ID: "nvidia/keyless-chat", ProviderID: ProviderNvidiaNIM, Name: "Keyless",
			Free: true, Source: "upstream",
		}}, nil
	}}
	rt, _, _ := newTestRuntime(t, spec, json.RawMessage(`{}`), exec)
	models, err := rt.RefreshModels(context.Background())
	if err != nil {
		t.Fatalf("RefreshModels: %v", err)
	}
	if calls != 1 {
		t.Fatalf("fetch calls = %d, want 1", calls)
	}
	found := false
	for _, m := range models {
		if m.ID == "nvidia/keyless-chat" {
			found = true
		}
	}
	if !found {
		t.Fatalf("keyless model missing from %d visible models", len(models))
	}
}

func TestRefreshModelsSkipsFetchWithoutKeysWhenNotKeyless(t *testing.T) {
	spec, ok := DefaultSpec(ProviderCloudflare)
	if !ok {
		t.Fatal("missing cloudflare spec")
	}
	called := false
	exec := &stubExecutor{fetchModelsFn: func(_ context.Context, _ *http.Client, _ string, _ KeyConfig) ([]ModelEntry, error) {
		called = true
		return nil, nil
	}}
	rt, _, _ := newTestRuntime(t, spec, json.RawMessage(`{}`), exec)
	models, err := rt.RefreshModels(context.Background())
	if err != nil {
		t.Fatalf("RefreshModels: %v", err)
	}
	if called {
		t.Fatal("keyless fetch must not run for a keyed provider without keys")
	}
	if len(models) == 0 {
		t.Fatal("expected the seeded catalog to remain visible")
	}
}

type stubEmbeddingsExecutor struct {
	*stubExecutor
}

func (s *stubEmbeddingsExecutor) Embeddings(_ context.Context, _ *http.Client, _ string, _ KeyConfig, _ *EmbeddingsRequest) (*EmbeddingsResponse, error) {
	return &EmbeddingsResponse{Data: []EmbeddingItem{}}, nil
}

type stubRerankExecutor struct {
	*stubExecutor
}

func (s *stubRerankExecutor) Rerank(_ context.Context, _ *http.Client, _ string, _ KeyConfig, _ *RerankRequest) (*RerankResponse, error) {
	return &RerankResponse{Results: []RerankItem{}}, nil
}

// TestStatusAdvertisesImplementedTaskCapabilities pins the runtime status: a
// provider only advertises embeddings/rerank when its executor really serves
// those tasks, so the WebUI never offers an endpoint that would 404.
func TestStatusAdvertisesImplementedTaskCapabilities(t *testing.T) {
	spec, ok := DefaultSpec(ProviderCloudflare)
	if !ok {
		t.Fatal("missing cloudflare spec")
	}
	cases := []struct {
		name   string
		exec   UpstreamExecutor
		want   []string
		reject []string
	}{
		{name: "chat only", exec: &stubExecutor{}, reject: []string{"embeddings", "rerank"}},
		{name: "embeddings", exec: &stubEmbeddingsExecutor{stubExecutor: &stubExecutor{}}, want: []string{"embeddings"}, reject: []string{"rerank"}},
		{name: "rerank", exec: &stubRerankExecutor{stubExecutor: &stubExecutor{}}, want: []string{"rerank"}, reject: []string{"embeddings"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rt, _, _ := newTestRuntime(t, spec, json.RawMessage(`{}`), tc.exec)
			status := rt.Status(context.Background())
			for _, capability := range tc.want {
				if !containsCapability(status.Capabilities, capability) {
					t.Fatalf("capabilities = %v, want %q", status.Capabilities, capability)
				}
			}
			for _, capability := range tc.reject {
				if containsCapability(status.Capabilities, capability) {
					t.Fatalf("capabilities = %v, must not advertise %q", status.Capabilities, capability)
				}
			}
		})
	}
}

func containsCapability(capabilities []string, want string) bool {
	for _, capability := range capabilities {
		if capability == want {
			return true
		}
	}
	return false
}

// TestKeysImportBoundsLiveValidationWorkers pins the import dispatcher: a large
// pasted batch must not spawn one goroutine per key while validation waits.
func TestKeysImportBoundsLiveValidationWorkers(t *testing.T) {
	spec, ok := DefaultSpec(ProviderNvidiaNIM)
	if !ok {
		t.Fatal("missing nvidia-nim spec")
	}
	spec.KeylessModels = false

	const total = 64
	batch := make([]map[string]string, 0, total)
	for i := 0; i < total; i++ {
		batch = append(batch, map[string]string{
			"name":    fmt.Sprintf("import-%02d", i),
			"api_key": fmt.Sprintf("nvapi_import_secret_%02d", i),
		})
	}
	rawBatch, err := json.Marshal(batch)
	if err != nil {
		t.Fatalf("marshal batch: %v", err)
	}

	entered := make(chan struct{}, total)
	release := make(chan struct{})
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()

	rt, redactor, _ := newTestRuntime(t, spec, json.RawMessage(`{}`), &stubExecutor{}, func(o *RuntimeOptions) {
		o.ValidateKeyFunc = func(context.Context, *http.Client, string, KeyConfig) KeyTestResult {
			entered <- struct{}{}
			<-release
			return KeyTestResult{OK: true, Status: http.StatusOK}
		}
	})
	admin := rt.AdminHandler(hub.AdminDeps{
		VerifyPassword: func(string) bool { return true },
		RefreshSecrets: func() { redactor.ReplaceValues(rt.Secrets()) },
	})

	payload, err := json.Marshal(map[string]any{"raw": string(rawBatch), "validate": true})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	base := runtime.NumGoroutine()
	done := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		req := httptest.NewRequest(http.MethodPost, "/keys/import", bytes.NewReader(payload))
		rec := httptest.NewRecorder()
		admin.ServeHTTP(rec, req)
		done <- rec
	}()

	for i := 0; i < 8; i++ {
		<-entered
	}
	time.Sleep(150 * time.Millisecond)
	live := runtime.NumGoroutine()
	if live > base+32 {
		t.Fatalf("live goroutines during import = %d (baseline %d), want the dispatcher to stay bounded", live, base)
	}

	close(release)
	rec := <-done
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /keys/import status = %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "event: done") {
		t.Fatalf("import response missing the done event: %s", rec.Body.String())
	}
}

func TestRecordKeyTestResultPreservesInference429Cooldown(t *testing.T) {
	spec, _ := DefaultSpec(ProviderNvidiaNIM)
	spec.KeylessModels = false
	raw := json.RawMessage(`{
		"keys": [
			{"id": "k1", "name": "Key 1", "api_key": "nvapi-preserve-cooldown-111"}
		]
	}`)
	rt, _, _ := newTestRuntime(t, spec, raw, &stubExecutor{})

	rt.pool.RecordFailure("k1", "meta/llama-3.3-70b-instruct", ClassifiedError{
		Class:       ErrClassRateLimited,
		Retryable:   true,
		PenalizeKey: true,
		ModelScoped: true,
		RetryAfter:  120 * time.Second,
		Message:     "429",
	})
	rt.pool.RecordFailure("k1", "", ClassifiedError{Class: ErrClassAuth, Retryable: true, PenalizeKey: true, Message: "401 #1"})
	rt.pool.RecordFailure("k1", "", ClassifiedError{Class: ErrClassAuth, Retryable: true, PenalizeKey: true, Message: "401 #2"})

	rt.recordKeyTestResult("k1", rt.Config().Keys[0], KeyTestResult{OK: true, Status: http.StatusOK})

	candsOther, _ := rt.pool.AcquireOrder(AcquireOptions{Model: "other-model"})
	if len(candsOther) != 1 || candsOther[0].ID != "k1" {
		t.Fatalf("expected authCleared on other model, got %+v", candsOther)
	}
	candsRL, wait := rt.pool.AcquireOrder(AcquireOptions{Model: "meta/llama-3.3-70b-instruct"})
	if len(candsRL) != 0 || wait <= 0 {
		t.Fatalf("recordKeyTestResult must preserve active 429 cooldown, got cands=%+v wait=%v", candsRL, wait)
	}
}

func TestAdminKeyMutationsSerializePoolUpdateConfig(t *testing.T) {
	spec, _ := DefaultSpec(ProviderNvidiaNIM)
	spec.KeylessModels = false
	rt, redactor, _ := newTestRuntime(t, spec, json.RawMessage(`{}`), &stubExecutor{})
	admin := rt.AdminHandler(hub.AdminDeps{
		VerifyPassword: func(string) bool { return true },
		RefreshSecrets: func() { redactor.ReplaceValues(rt.Secrets()) },
	})

	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		i := i
		wg.Add(1)
		go func() {
			defer wg.Done()
			apiKey := fmt.Sprintf("nvapi-concurrent-key-%02d-abcdef", i)
			if i%2 == 0 {
				_, _ = rt.AddKeyFromOAuth(KeyConfig{
					Name:   fmt.Sprintf("oauth-%02d", i),
					APIKey: apiKey,
				})
				return
			}
			body, _ := json.Marshal(map[string]any{
				"name":    fmt.Sprintf("admin-%02d", i),
				"api_key": apiKey,
			})
			req := httptest.NewRequest(http.MethodPost, "/keys", bytes.NewReader(body))
			rec := httptest.NewRecorder()
			admin.ServeHTTP(rec, req)
		}()
	}
	wg.Wait()

	cfgKeys := rt.Config().Keys
	poolSnaps := rt.pool.KeySnapshots()
	if len(cfgKeys) != 12 || len(poolSnaps) != 12 {
		t.Fatalf("key count mismatch: cfg=%d pool=%d, want 12/12", len(cfgKeys), len(poolSnaps))
	}
	cfgSet := make(map[string]bool, len(cfgKeys))
	for _, k := range cfgKeys {
		cfgSet[k.ID] = true
	}
	for _, s := range poolSnaps {
		if !cfgSet[s.ID] {
			t.Fatalf("pool contains key %q absent from rt.Config()", s.ID)
		}
	}

	// Compile-time pin that configSyncMu exists on Runtime.
	rt.configSyncMu.Lock()
	rt.configSyncMu.Unlock()
}
