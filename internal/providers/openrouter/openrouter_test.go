package openrouter

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/tidwall/gjson"

	"unified2api/internal/freekit"
	"unified2api/internal/hub"
	"unified2api/internal/security"
)

func TestOpenRouterFreeOnlyHeadersRegexProbeAndOAuthPKCE(t *testing.T) {
	var _ hub.Provider = (*Provider)(nil)
	var _ hub.SecretContributor = (*Provider)(nil)
	var _ hub.UpstreamSourceProvider = (*Provider)(nil)
	if _, ok := any((*Provider)(nil)).(hub.UpstreamRepoProvider); ok {
		t.Fatal("openrouter MUST NOT implement hub.UpstreamRepoProvider")
	}
	if DocsURL == "" || GetKeyURL == "" {
		t.Fatal("DocsURL and GetKeyURL must be exported")
	}

	var lastReqHeaders http.Header
	var lastReqBody map[string]any
	var calls atomic.Int32
	var exchangedChallenge, exchangedVerifier string

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/key":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": map[string]any{"label": "or-main", "limit": 0, "usage": 1.5, "is_free_tier": false},
			})
			return
		case "/api/v1/credits":
			if r.Header.Get("Authorization") == "Bearer sk-or-v1-rich" {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"total_credits": 15.0, "total_usage": 2.0}})
			} else {
				_ = json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{"total_credits": 0.0, "total_usage": 0.0}})
			}
			return
		case "/api/v1/auth/keys":
			var body struct {
				Code                string `json:"code"`
				CodeVerifier        string `json:"code_verifier"`
				CodeChallengeMethod string `json:"code_challenge_method"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			sum := sha256.Sum256([]byte(body.CodeVerifier))
			derived := base64.RawURLEncoding.EncodeToString(sum[:])
			if body.Code != "or_auth_code_99" || body.CodeChallengeMethod != "S256" || derived != exchangedChallenge {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = w.Write([]byte(`{"error":{"message":"invalid pkce verifier"}}`))
				return
			}
			exchangedVerifier = body.CodeVerifier
			_ = json.NewEncoder(w).Encode(map[string]any{"key": "sk-or-v1-minted-pkce-key-001"})
			return
		case "/api/v1/models":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{"id": "nvidia/nemotron-3-ultra-550b-a55b:free", "name": "Nemotron Free", "pricing": map[string]string{"prompt": "0", "completion": "0"}},
					{"id": "meta-llama/llama-3.3-70b-instruct", "name": "Zero-price Llama", "pricing": map[string]string{"prompt": "0", "completion": "0.0"}},
					{"id": "openai/gpt-4o", "name": "GPT-4o Paid", "pricing": map[string]string{"prompt": "0.005", "completion": "0.015"}},
				},
			})
			return
		}

		calls.Add(1)
		lastReqHeaders = r.Header.Clone()
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &lastReqBody)

		// Key 1 returns 402 Quota Exhausted -> rotates to Key 2.
		if strings.Contains(string(raw), "trigger-402") && r.Header.Get("Authorization") == "Bearer sk-or-v1-rich" {
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(`{"error":{"message":"insufficient credits"}}`))
			return
		}
		// 404 data policy fails fast without rotating.
		if strings.Contains(string(raw), "trigger-404") {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"No endpoints found matching your data policy"}}`))
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id":      "chatcmpl-or-1",
			"choices": []map[string]any{{"message": map[string]any{"role": "assistant", "content": "or-ok"}, "finish_reason": "stop"}},
		})
	}))
	defer upstream.Close()

	dir := t.TempDir()
	provCfg, _ := json.Marshal(map[string]any{
		"base_url": upstream.URL + "/api/v1",
		"strategy": "fill_first",
		"referer":  "https://my-app.example.com",
		"title":    "My App",
		"keys": []map[string]any{
			{"id": "or1", "name": "OR Rich", "api_key": "sk-or-v1-rich", "account_id": "acct-rich"},
			{"id": "or2", "name": "OR Free", "api_key": "sk-or-v1-free", "account_id": "acct-free"},
		},
	})
	redactor := security.NewRedactor()
	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: dir,
			Auth:    hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{"openrouter": {Enabled: true, Config: provCfg}},
	}, redactor)
	if err != nil {
		t.Fatal(err)
	}
	sh, _ := freekit.NewSharedHub(nil, freekit.DefaultResilienceConfig())
	defer sh.Close()

	refreshCount := 0
	var p *Provider
	p, err = NewProviderWithOptions(store, sh, func() {
		refreshCount++
		if p != nil {
			redactor.ReplaceValues(p.Secrets())
		}
	}, Options{AuthBaseURL: upstream.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown(context.Background())

	// 1. Default free_only=true rejects paid model.
	recPaid := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(recPaid, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"openai/gpt-4o","messages":[{"role":"user","content":"hi"}]}`)))
	if recPaid.Code != http.StatusForbidden {
		t.Fatalf("expected paid model blocked under free_only=true, got %d: %s", recPaid.Code, recPaid.Body.String())
	}

	// 2. Injects HTTP-Referer & X-Title, strips invalid tool pattern regex while keeping valid regex.
	reqFree := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{
		"model": "nvidia/nemotron-3-ultra-550b-a55b:free",
		"messages": [{"role": "user", "content": "hi"}],
		"tools": [{
			"type": "function",
			"function": {
				"name": "search",
				"parameters": {
					"type": "object",
					"properties": {
						"bad": {"type": "string", "pattern": "[unclosed-regex"},
						"good": {"type": "string", "pattern": "^[a-z]+$"}
					}
				}
			}
		}]
	}`))
	recFree := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(recFree, reqFree)
	if recFree.Code != http.StatusOK {
		t.Fatalf("free model failed: %d %s", recFree.Code, recFree.Body.String())
	}
	if lastReqHeaders.Get("HTTP-Referer") != "https://my-app.example.com" || lastReqHeaders.Get("X-Title") != "My App" {
		t.Fatalf("missing Referer/Title headers: %v", lastReqHeaders)
	}
	props := lastReqBody["tools"].([]any)[0].(map[string]any)["function"].(map[string]any)["parameters"].(map[string]any)["properties"].(map[string]any)
	if _, hasBad := props["bad"].(map[string]any)["pattern"]; hasBad {
		t.Fatal("invalid regex pattern should have been stripped")
	}
	if props["good"].(map[string]any)["pattern"] != "^[a-z]+$" {
		t.Fatalf("valid regex pattern should be preserved, got %v", props["good"])
	}

	// 3. TestKey probes /api/v1/key + /api/v1/credits ($15 -> 1000 RPD; $0 -> 50 RPD).
	var secretRefreshCalls int
	admin := p.AdminHandler(hub.AdminDeps{
		RefreshSecrets: func() {
			secretRefreshCalls++
			redactor.ReplaceValues(p.Secrets())
		},
	})
	testRich := httptest.NewRecorder()
	admin.ServeHTTP(testRich, httptest.NewRequest(http.MethodPost, "/keys/or1/test", strings.NewReader(`{}`)))
	if testRich.Code != http.StatusOK || !strings.Contains(testRich.Body.String(), "1000") {
		t.Fatalf("rich credits probe failed: %d %s", testRich.Code, testRich.Body.String())
	}
	// A passing validation probe must also refresh the catalog (Task 2B item 3).
	var richResult freekit.KeyTestResult
	if err := json.Unmarshal(testRich.Body.Bytes(), &richResult); err != nil {
		t.Fatalf("decode rich probe: %v", err)
	}
	if richResult.Models != 3 {
		t.Fatalf("ValidateKey refreshed models = %d, want 3 (%s)", richResult.Models, testRich.Body.String())
	}
	if entry, ok := p.rt.Catalog().Lookup("meta-llama/llama-3.3-70b-instruct"); !ok || !entry.Free {
		t.Fatalf("$0 catalog model = (%+v, %v), want present and Free", entry, ok)
	}

	// 2b. A $0 model without the ":free" suffix is allowed under free_only, while a
	// genuinely paid model stays blocked after the refresh.
	recZero := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(recZero, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"meta-llama/llama-3.3-70b-instruct","messages":[{"role":"user","content":"hi"}]}`)))
	if recZero.Code != http.StatusOK {
		t.Fatalf("$0 model must bypass free_only_policy, got %d: %s", recZero.Code, recZero.Body.String())
	}
	recPaidAfterRefresh := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(recPaidAfterRefresh, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"openai/gpt-4o","messages":[{"role":"user","content":"hi"}]}`)))
	if recPaidAfterRefresh.Code != http.StatusForbidden {
		t.Fatalf("paid model must stay blocked after refresh, got %d: %s", recPaidAfterRefresh.Code, recPaidAfterRefresh.Body.String())
	}
	testFree := httptest.NewRecorder()
	admin.ServeHTTP(testFree, httptest.NewRequest(http.MethodPost, "/keys/or2/test", strings.NewReader(`{}`)))
	if testFree.Code != http.StatusOK || !strings.Contains(testFree.Body.String(), "50") {
		t.Fatalf("free credits probe failed: %d %s", testFree.Code, testFree.Body.String())
	}

	// 4. 402 rotates to second key; 404 policy fails fast (1 call).
	calls.Store(0)
	rec402 := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(rec402, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"openrouter/free","messages":[{"role":"user","content":"trigger-402"}]}`)))
	if rec402.Code != http.StatusOK || calls.Load() != 2 {
		t.Fatalf("402 must rotate to second key, got code=%d calls=%d body=%s", rec402.Code, calls.Load(), rec402.Body.String())
	}

	calls.Store(0)
	rec404 := httptest.NewRecorder()
	p.GatewayHandler().ServeHTTP(rec404, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"openrouter/free","messages":[{"role":"user","content":"trigger-404"}]}`)))
	if rec404.Code != http.StatusNotFound || calls.Load() != 1 {
		t.Fatalf("404 data policy must not retry, got code=%d calls=%d", rec404.Code, calls.Load())
	}

	// 5. OAuth PKCE flow: start -> status -> bad state rejected -> complete -> replay rejected -> redactor updated.
	startReq := httptest.NewRequest(http.MethodPost, "/oauth/start", strings.NewReader(`{}`))
	startReq.Host = "127.0.0.1:8081"
	startRec := httptest.NewRecorder()
	admin.ServeHTTP(startRec, startReq)
	if startRec.Code != http.StatusOK {
		t.Fatalf("POST /oauth/start = %d: %s", startRec.Code, startRec.Body.String())
	}
	var startPayload struct {
		AuthURL string `json:"auth_url"`
		State   string `json:"state"`
	}
	_ = json.Unmarshal(startRec.Body.Bytes(), &startPayload)
	parsedAuth, _ := url.Parse(startPayload.AuthURL)
	q := parsedAuth.Query()
	exchangedChallenge = q.Get("code_challenge")
	cbParam := q.Get("callback_url")
	cbParsed, cbErr := url.Parse(cbParam)
	if exchangedChallenge == "" || q.Get("code_challenge_method") != "S256" || !strings.Contains(cbParam, "/oauth/openrouter/callback") || cbErr != nil || cbParsed.Query().Get("state") != startPayload.State {
		t.Fatalf("invalid OAuth auth_url or missing embedded state in callback_url: %q", startPayload.AuthURL)
	}

	statusRec := httptest.NewRecorder()
	admin.ServeHTTP(statusRec, httptest.NewRequest(http.MethodGet, "/oauth/status", nil))
	var pendingStatus struct {
		State  string `json:"state"`
		Status string `json:"status"`
	}
	_ = json.Unmarshal(statusRec.Body.Bytes(), &pendingStatus)
	if pendingStatus.State != "pending" || pendingStatus.Status != "pending" {
		t.Fatalf("expected state=pending & status=pending, got %s", statusRec.Body.String())
	}

	// Wrong state rejected.
	badStateRec := httptest.NewRecorder()
	admin.ServeHTTP(badStateRec, httptest.NewRequest(http.MethodPost, "/oauth/complete", strings.NewReader(`{"code":"or_auth_code_99","state":"wrong-state"}`)))
	if badStateRec.Code != http.StatusForbidden {
		t.Fatalf("wrong OAuth state must fail 403, got %d", badStateRec.Code)
	}

	// Complete via callback_url fallback.
	cbURL := "http://127.0.0.1:8081/oauth/openrouter/callback?code=or_auth_code_99&state=" + url.QueryEscape(startPayload.State)
	compBody, _ := json.Marshal(map[string]string{"callback_url": cbURL})
	compRec := httptest.NewRecorder()
	admin.ServeHTTP(compRec, httptest.NewRequest(http.MethodPost, "/oauth/complete", strings.NewReader(string(compBody))))
	if compRec.Code != http.StatusOK || !strings.Contains(compRec.Body.String(), `"ok":true`) {
		t.Fatalf("POST /oauth/complete = %d: %s", compRec.Code, compRec.Body.String())
	}
	if exchangedVerifier == "" || secretRefreshCalls == 0 {
		t.Fatalf("expected PKCE exchange and RefreshSecrets callback")
	}
	if strings.Contains(redactor.Scrub("leaked sk-or-v1-minted-pkce-key-001"), "sk-or-v1-minted-pkce-key-001") {
		t.Fatal("Redactor did not immediately scrub newly minted OAuth key")
	}

	doneStatusRec := httptest.NewRecorder()
	admin.ServeHTTP(doneStatusRec, httptest.NewRequest(http.MethodGet, "/oauth/status", nil))
	var doneStatus struct {
		State   string `json:"state"`
		KeyID   string `json:"key_id"`
		KeyName string `json:"key_name"`
	}
	_ = json.Unmarshal(doneStatusRec.Body.Bytes(), &doneStatus)
	if doneStatus.State != "success" || doneStatus.KeyID == "" || doneStatus.KeyName == "" {
		t.Fatalf("expected status state=success with key_id/key_name after completion, got %s", doneStatusRec.Body.String())
	}

	// One-time state replay must fail!
	replayRec := httptest.NewRecorder()
	admin.ServeHTTP(replayRec, httptest.NewRequest(http.MethodPost, "/oauth/complete", strings.NewReader(string(compBody))))
	if replayRec.Code == http.StatusOK {
		t.Fatal("OAuth state must be one-time use only")
	}

	// Start & cancel flow.
	admin.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/oauth/start", strings.NewReader(`{}`)))
	cancelRec := httptest.NewRecorder()
	admin.ServeHTTP(cancelRec, httptest.NewRequest(http.MethodPost, "/oauth/cancel", strings.NewReader(`{}`)))
	if cancelRec.Code != http.StatusOK || !strings.Contains(cancelRec.Body.String(), `"canceled":true`) {
		t.Fatalf("POST /oauth/cancel failed: %d %s", cancelRec.Code, cancelRec.Body.String())
	}
	_ = refreshCount
}

func TestKeepOpenRouterChatModelRejectsNonTextOutput(t *testing.T) {
	cases := []struct {
		raw  string
		want bool
	}{
		{`{"architecture":{"modality":"text->text","output_modalities":["text"]}}`, true},
		{`{"architecture":{"modality":"text+image->text","output_modalities":["text"]}}`, true},
		{`{"architecture":{"modality":"text+image->text+audio","output_modalities":["text","audio"]}}`, false},
		{`{"architecture":{"modality":"text->image","output_modalities":["image"]}}`, false},
		{`{}`, true},
	}
	for _, tc := range cases {
		if got := keepOpenRouterChatModel(gjson.Parse(tc.raw)); got != tc.want {
			t.Fatalf("keepOpenRouterChatModel(%s) = %v, want %v", tc.raw, got, tc.want)
		}
	}
}

// TestFetchModelsKeepsPaidChatAndDropsNonTextModels pins the wiring: the free
// predicate must only set ModelEntry.Free, while the chat predicate must remove
// non-text output models (music, speech, images) from the catalog entirely.
func TestFetchModelsKeepsPaidChatAndDropsNonTextModels(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"data":[
			{"id":"meta/chat-free","pricing":{"prompt":"0","completion":"0"},"architecture":{"output_modalities":["text"]}},
			{"id":"google/lyria-3-pro-preview","pricing":{"prompt":"0","completion":"0"},"architecture":{"output_modalities":["text","audio"]}},
			{"id":"openai/chat-paid","pricing":{"prompt":"0.000001","completion":"0.000002"},"architecture":{"output_modalities":["text"]}}
		]}`)
	}))
	defer upstream.Close()

	executor := NewExecutor(security.NewRedactor())
	models, err := executor.FetchModels(context.Background(), upstream.Client(), upstream.URL, freekit.KeyConfig{})
	if err != nil {
		t.Fatalf("FetchModels: %v", err)
	}
	got := make(map[string]bool, len(models))
	for _, model := range models {
		got[model.ID] = model.Free
	}
	if _, ok := got["google/lyria-3-pro-preview"]; ok {
		t.Fatal("non-text output model must not enter the chat catalog")
	}
	if free, ok := got["meta/chat-free"]; !ok || !free {
		t.Fatalf("free text model missing or mislabeled: present=%v free=%v", ok, free)
	}
	if free, ok := got["openai/chat-paid"]; !ok || free {
		t.Fatalf("paid text model must stay with Free=false: present=%v free=%v", ok, free)
	}
}
