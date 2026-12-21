package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func boolPtrParity(v bool) *bool { return &v }

func TestExcludeModelsWhitespaceTrimAndAliasBypass(t *testing.T) {
	var upstreamHits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		upstreamHits.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: {\"type\":\"text-delta\",\"text\":\"leaked\"}\n\ndata: {\"type\":\"finish\",\"finishReason\":\"stop\"}\n\ndata: [DONE]\n\n")
	}))
	defer upstream.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:       upstream.URL,
			ExcludeModels: []string{"claude-sonnet-4-6"},
			Accounts:      []AccountConfig{{Name: "main", APIKey: "cc-key-exclude", Enabled: boolPtrParity(true)}},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	rt.Catalog().Set([]ModelInfo{
		{ID: "claude-sonnet-4-6", Aliases: []string{"sonnet-alias"}},
		{ID: "gpt-5"},
	})

	attempts := []struct {
		path string
		body string
	}{
		{"/v1/chat/completions", `{"model":" claude-sonnet-4-6 ","messages":[{"role":"user","content":"hi"}]}`},
		{"/v1/chat/completions", `{"model":"sonnet-alias","messages":[{"role":"user","content":"hi"}]}`},
		{"/v1/responses", `{"model":"  sonnet-alias  ","input":"hi"}`},
		{"/v1/messages", `{"model":" claude-sonnet-4-6","max_tokens":64,"messages":[{"role":"user","content":"hi"}]}`},
	}

	for _, tc := range attempts {
		req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
		rec := httptest.NewRecorder()
		switch tc.path {
		case "/v1/chat/completions":
			rt.HandleChatCompletions(rec, req, AccountScope{})
		case "/v1/responses":
			rt.HandleResponses(rec, req, AccountScope{})
		case "/v1/messages":
			rt.HandleAnthropicMessages(rec, req, AccountScope{})
		}
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s %s status = %d, want 404 (body=%s)", tc.path, tc.body, rec.Code, rec.Body.String())
		}
	}
	if upstreamHits.Load() != 0 {
		t.Fatalf("excluded model bypassed guard and hit upstream %d times", upstreamHits.Load())
	}
}

func TestModelsAndHandlesModelReturnEmptyWithZeroEnabledAccounts(t *testing.T) {
	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			Accounts: []AccountConfig{{Name: "off", APIKey: "cc-disabled", Enabled: boolPtrParity(false)}},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	rt.Catalog().Set([]ModelInfo{{ID: "claude-sonnet-4-6"}, {ID: "gpt-5"}})

	if models := rt.Models(AccountScope{}); len(models) != 0 {
		t.Fatalf("Models() with 0 enabled accounts = %d models, want 0", len(models))
	}
	if rt.HandlesModel("claude-sonnet-4-6", AccountScope{}) {
		t.Fatal("HandlesModel returned true when 0 accounts are enabled")
	}
}

func TestBackgroundLoopsSkipUpstreamWhenDisabled(t *testing.T) {
	var hits atomic.Int32
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/provider/v1/models":
			_, _ = io.WriteString(w, `{"models":[{"id":"gpt-5"}]}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer upstream.Close()

	var enabled atomic.Bool
	enabled.Store(false)

	rt, err := NewRuntime(RuntimeOptions{
		DataDir:         t.TempDir(),
		CatalogInterval: 20 * time.Millisecond,
		QuotaInterval:   20 * time.Millisecond,
		IsEnabled:       enabled.Load,
		InitialConfig: PersistedConfig{
			BaseURL:  upstream.URL,
			Accounts: []AccountConfig{{Name: "main", APIKey: "cc-bg-key", Enabled: boolPtrParity(true)}},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	rt.EnsureStarted()
	time.Sleep(110 * time.Millisecond)
	if n := hits.Load(); n != 0 {
		t.Fatalf("disabled runtime polled upstream %d times, want 0", n)
	}

	enabled.Store(true)
	deadline := time.Now().Add(time.Second)
	for hits.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(15 * time.Millisecond)
	}
	if hits.Load() == 0 {
		t.Fatal("re-enabled runtime never polled upstream")
	}

	enabled.Store(false)
	time.Sleep(40 * time.Millisecond)
	baseline := hits.Load()
	time.Sleep(110 * time.Millisecond)
	if after := hits.Load(); after > baseline {
		t.Fatalf("live-disabled runtime continued polling upstream: before=%d after=%d", baseline, after)
	}
}

func TestAdminSettingsValidationAndPolicyPreserveExpose(t *testing.T) {
	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			NewModelsDefault: NewModelsExpose,
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	rt.Catalog().Set([]ModelInfo{{ID: "claude-sonnet-4-6"}, {ID: "gpt-5"}})

	adminSrv := httptest.NewServer(rt.AdminHandler(AdminCallbacks{}))
	defer adminSrv.Close()
	client := &http.Client{Timeout: 3 * time.Second}

	for _, badURL := range []string{
		"https://user:pass@api.example.com",
		"https://api.example.com?token=secret",
		"https://api.example.com#frag",
		"ftp://api.example.com",
	} {
		req, _ := http.NewRequest(http.MethodPut, adminSrv.URL+"/settings",
			strings.NewReader(fmt.Sprintf(`{"base_url":%q}`, badURL)))
		req.Header.Set("Content-Type", "application/json")
		resp, err := client.Do(req)
		if err != nil {
			t.Fatalf("PUT invalid base_url %q: %v", badURL, err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("base_url %q returned HTTP %d, want 400", badURL, resp.StatusCode)
		}
	}

	// Switching policy from expose -> hide while passing explicit expose_models in the same payload must preserve expose_models.
	req, _ := http.NewRequest(http.MethodPut, adminSrv.URL+"/settings",
		strings.NewReader(`{"new_models_default":"hide","expose_models":["claude-sonnet-4-6"]}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatalf("PUT policy + expose_models: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("PUT policy + expose_models status = %d, want 200", resp.StatusCode)
	}
	if !rt.Config().IsModelExposed("claude-sonnet-4-6") {
		t.Fatalf("explicit expose_models was clobbered by new_models_default switch; exposed=%v", rt.Config().Exposed())
	}
	if rt.Config().IsModelExposed("gpt-5") {
		t.Fatal("gpt-5 should remain hidden under new_models_default=hide")
	}
}

func TestAdminAccountAddRollbackAndPatchRefresh(t *testing.T) {
	t.Run("POST /accounts rolls back pool when PersistConfig fails", func(t *testing.T) {
		rt, err := NewRuntime(RuntimeOptions{
			DataDir: t.TempDir(),
			OnSave: func(_ PersistedConfig) error {
				return errors.New("save denied")
			},
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		defer func() { _ = rt.Shutdown(context.Background()) }()

		adminSrv := httptest.NewServer(rt.AdminHandler(AdminCallbacks{}))
		defer adminSrv.Close()

		resp, err := (&http.Client{Timeout: 3 * time.Second}).Post(
			adminSrv.URL+"/accounts",
			"application/json",
			strings.NewReader(`{"name":"temp","api_key":"cc-rollback-key"}`),
		)
		if err != nil {
			t.Fatalf("POST /accounts: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusInternalServerError {
			t.Fatalf("POST /accounts status = %d on persist failure, want 500", resp.StatusCode)
		}
		if rt.Pool().Len() != 0 {
			t.Fatalf("pool len = %d after PersistConfig failure, want 0 rollback", rt.Pool().Len())
		}
	})

	t.Run("PATCH /accounts enabling account triggers catalog and quota refresh", func(t *testing.T) {
		var modelHits, quotaHits atomic.Int32
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/provider/v1/models":
				modelHits.Add(1)
				_, _ = io.WriteString(w, `{"models":[{"id":"gpt-5"}]}`)
			case "/v1/whoami":
				quotaHits.Add(1)
				_, _ = io.WriteString(w, `{"user":{"userName":"alice"}}`)
			default:
				_, _ = io.WriteString(w, `{}`)
			}
		}))
		defer upstream.Close()

		rt, err := NewRuntime(RuntimeOptions{
			DataDir: t.TempDir(),
			InitialConfig: PersistedConfig{
				BaseURL:  upstream.URL,
				Accounts: []AccountConfig{{Name: "acct", APIKey: "cc-patch-refresh-key", Enabled: boolPtrParity(false)}},
			},
		})
		if err != nil {
			t.Fatalf("NewRuntime: %v", err)
		}
		defer func() { _ = rt.Shutdown(context.Background()) }()

		adminSrv := httptest.NewServer(rt.AdminHandler(AdminCallbacks{}))
		defer adminSrv.Close()

		id := rt.Pool().List()[0].IDValue()
		req, _ := http.NewRequest(http.MethodPatch, adminSrv.URL+"/accounts/"+id, strings.NewReader(`{"enabled":true}`))
		req.Header.Set("Content-Type", "application/json")
		resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
		if err != nil {
			t.Fatalf("PATCH /accounts: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("PATCH status = %d, want 200", resp.StatusCode)
		}

		deadline := time.Now().Add(2 * time.Second)
		for (modelHits.Load() == 0 || quotaHits.Load() == 0) && time.Now().Before(deadline) {
			time.Sleep(15 * time.Millisecond)
		}
		if modelHits.Load() == 0 || quotaHits.Load() == 0 {
			t.Fatalf("expected catalog and quota refresh on re-enable, got models=%d quota=%d", modelHits.Load(), quotaHits.Load())
		}
	})
}

func TestLogRingAndQuotaErrorScrubSecrets(t *testing.T) {
	secret := "cc-secret-xyz-12345"
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		http.Error(w, "rejected bearer "+secret, http.StatusBadGateway)
	}))
	defer upstream.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:  upstream.URL,
			Accounts: []AccountConfig{{Name: "sec", APIKey: secret, Enabled: boolPtrParity(true)}},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	rt.logf("[CmdCode] leaked secret=%s in log", secret)
	entries, _ := rt.Logs().After(0)
	for _, entry := range entries {
		if strings.Contains(entry.Line, secret) {
			t.Fatalf("LogRing failed to scrub API key: %q", entry.Line)
		}
	}

	acct := rt.Pool().List()[0]
	snap := rt.Quotas().RefreshAccount(context.Background(), acct)
	if snap != nil && strings.Contains(snap.LastError, secret) {
		t.Fatalf("QuotaSnapshot.LastError leaked API key: %q", snap.LastError)
	}
}

func TestAdminQuotaViewProjectedWindowLimitsAndSubscription(t *testing.T) {
	resetAt := time.Unix(1800000000, 0).UTC()
	monthly := 50.0
	snap := &QuotaSnapshot{
		OrgID:            "org_1",
		OrgName:          "Acme",
		MonthlyCredits:   floatPtr(12),
		PurchasedCredits: floatPtr(2),
		FreeCredits:      floatPtr(1),
		FiveHour:         &QuotaWindow{Used: 4, Cap: 10, ResetAt: &resetAt},
		Daily:            &QuotaWindow{Used: 1.5, Cap: 5, ResetAt: &resetAt},
		Weekly:           &QuotaWindow{Used: 25, Cap: 20, ResetAt: &resetAt},
		Plan: &QuotaPlan{
			PlanID:            "individual-pro-v1",
			Status:            "active",
			MonthlyCredits:    &monthly,
			CancelAtPeriodEnd: true,
		},
	}

	view := snap.ToAdminView()
	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("marshal AdminQuotaView: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal AdminQuotaView: %v", err)
	}

	for _, key := range []string{
		"five_hour_used", "five_hour_limit",
		"weekly_used", "weekly_limit",
		"daily_pct", "daily_used", "daily_limit", "daily_resets_at",
		"plan_status", "cancel_at_period_end",
	} {
		if _, ok := decoded[key]; !ok {
			t.Fatalf("AdminQuotaView missing key %q in %s", key, raw)
		}
	}
	if decoded["five_hour_used"] != float64(4) || decoded["five_hour_limit"] != float64(10) {
		t.Fatalf("five_hour used/limit = (%v, %v)", decoded["five_hour_used"], decoded["five_hour_limit"])
	}
	if decoded["plan_status"] != "active" || decoded["cancel_at_period_end"] != true {
		t.Fatalf("plan projection = (%v, %v)", decoded["plan_status"], decoded["cancel_at_period_end"])
	}
}

func TestCCClientHeadersZDRSessionToolChoiceCacheAndFailover(t *testing.T) {
	type capturedReq struct {
		Auth    string
		Headers http.Header
		Body    CCRequest
	}
	var seen []capturedReq
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var ccReq CCRequest
		_ = json.Unmarshal(raw, &ccReq)
		seen = append(seen, capturedReq{
			Auth:    r.Header.Get("Authorization"),
			Headers: r.Header.Clone(),
			Body:    ccReq,
		})
		if len(seen) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = io.WriteString(w, `{"message":"rate limited"}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, strings.Join([]string{
			`data: {"type":"text-delta","text":"ok"}`,
			`data: {"type":"finish","finishReason":"stop","totalUsage":{"inputTokens":50,"outputTokens":10}}`,
			`data: {"type":"provider-metadata","providerMetadata":{"anthropic":{"usage":{"cache_creation":{"ephemeral_1h_input_tokens":321}}}}}`,
			`data: [DONE]`,
		}, "\n\n")+"\n\n")
	}))
	defer upstream.Close()

	zdrFalse := false
	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL: upstream.URL,
			ZDR:     ZDROn,
			Accounts: []AccountConfig{
				{Name: "a1", APIKey: "cc-failover-1", Enabled: boolPtrParity(true), ZDR: ZDROff},
				{Name: "a2", APIKey: "cc-failover-2", Enabled: boolPtrParity(true), ZDR: ZDROff},
			},
			DisableSessionIdentity: true,
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	rt.Catalog().Set([]ModelInfo{
		{ID: "non-zdr-model", ZDR: &zdrFalse},
	})

	// 1. ZDR-ineligible model blocks ZDR accounts before upstream call.
	rt.Pool().Get(accountID("cc-failover-1")).SetZDRMode(ZDROn)
	rt.Pool().Get(accountID("cc-failover-2")).SetZDRMode(ZDROn)
	if _, _, err := rt.CC().Send(context.Background(), &ChatRequest{
		Model:    "non-zdr-model",
		Messages: []Message{{Role: "user", Content: TextContent("hi")}},
	}, AccountScope{}); err == nil || len(seen) != 0 {
		t.Fatalf("expected non-ZDR rejection before upstream hit, err=%v seen=%d", err, len(seen))
	}

	// 2. Allowed ZDR=off lets request reach upstream, verifies CLI headers, tool_choice narrowing/none/required, disabled session identity, 429 failover, and 1h cache write usage.
	rt.Pool().Get(accountID("cc-failover-1")).SetZDRMode(ZDROff)
	rt.Pool().Get(accountID("cc-failover-2")).SetZDRMode(ZDROff)

	reqBody, _ := json.Marshal(map[string]any{
		"model":       "non-zdr-model",
		"tool_choice": "required",
		"tools": []map[string]any{
			{"type": "function", "function": map[string]any{"name": "lookup", "description": "lookup item"}},
			{"type": "function", "function": map[string]any{"name": "search", "description": "search item"}},
		},
		"messages": []map[string]any{{"role": "user", "content": "hi"}},
	})
	httpReq := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(reqBody))
	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, httpReq, AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200; body=%s", rec.Code, rec.Body.String())
	}
	if len(seen) != 2 {
		t.Fatalf("expected 429 failover across 2 accounts, got %d hits", len(seen))
	}
	h := seen[1].Headers
	if h.Get("User-Agent") != ccUserAgent ||
		h.Get("x-command-code-version") != ccCLIVersion ||
		h.Get("x-cli-environment") != ccCLIEnvironment ||
		h.Get("x-project-slug") != ccProjectSlug ||
		h.Get("x-taste-learning") != ccTasteLearning {
		t.Fatalf("unexpected CLI headers: %v", h)
	}
	if h.Get("x-session-id") != "" || seen[1].Body.ThreadID != "" {
		t.Fatalf("disable_session_identity failed: header=%q threadId=%q", h.Get("x-session-id"), seen[1].Body.ThreadID)
	}
	if len(seen[1].Body.Params.Tools) != 2 {
		t.Fatalf("tool_choice=required tools len = %d, want 2", len(seen[1].Body.Params.Tools))
	}
	if snap := rt.UsageSnapshot(); snap.CacheWriteTokens != 321 {
		t.Fatalf("ephemeral_1h_input_tokens = %d, want 321", snap.CacheWriteTokens)
	}

	noneCC, err := openAIToCCWithCatalog(&ChatRequest{
		Model:      "non-zdr-model",
		Messages:   []Message{{Role: "user", Content: TextContent("hi")}},
		ToolChoice: json.RawMessage(`"none"`),
		Tools: []Tool{
			{Type: "function", Function: ToolFunction{Name: "lookup"}},
			{Type: "function", Function: ToolFunction{Name: "search"}},
		},
	}, rt.Catalog())
	if err != nil || len(noneCC.Params.Tools) != 0 {
		t.Fatalf("tool_choice=none tools=%+v err=%v", noneCC.Params.Tools, err)
	}

	namedCC, err := openAIToCCWithCatalog(&ChatRequest{
		Model:      "non-zdr-model",
		Messages:   []Message{{Role: "user", Content: TextContent("hi")}},
		ToolChoice: json.RawMessage(`{"type":"function","function":{"name":"lookup"}}`),
		Tools: []Tool{
			{Type: "function", Function: ToolFunction{Name: "lookup"}},
			{Type: "function", Function: ToolFunction{Name: "search"}},
		},
	}, rt.Catalog())
	if err != nil || len(namedCC.Params.Tools) != 1 || namedCC.Params.Tools[0].Name != "lookup" {
		t.Fatalf("named tool_choice tools=%+v err=%v", namedCC.Params.Tools, err)
	}
}

func TestCCCLIVersionPinnedAt11000(t *testing.T) {
	if ccCLIVersion != "1.100.0" {
		t.Fatalf("ccCLIVersion = %q, want 1.100.0", ccCLIVersion)
	}
}

func TestNormalizeUpstreamErrorUpgradeRequired(t *testing.T) {
	nestedBody, _ := json.Marshal(map[string]any{
		"error": map[string]any{
			"code":       "upgrade_required",
			"message":    "CLI version too old",
			"minVersion": "1.97.0",
		},
	})
	gotNested := normalizeUpstreamError(http.StatusUpgradeRequired, nestedBody, http.Header{})
	if gotNested.Code != "upgrade_required" || gotNested.MinVersion != "1.97.0" || gotNested.Message != "CLI version too old" {
		t.Fatalf("nested = %+v", gotNested)
	}
	if !strings.Contains(gotNested.Error(), "min_version=1.97.0") {
		t.Fatalf("Error() = %q, want min_version=1.97.0", gotNested.Error())
	}

	topBody, _ := json.Marshal(map[string]any{
		"code":       "upgrade_required",
		"message":    "Please update",
		"minVersion": " 1.98.0 ",
	})
	gotTop := normalizeUpstreamError(http.StatusForbidden, topBody, http.Header{})
	if gotTop.Code != "upgrade_required" || gotTop.MinVersion != "1.98.0" {
		t.Fatalf("top = %+v", gotTop)
	}

	gotBare := normalizeUpstreamError(http.StatusUpgradeRequired, []byte("Upgrade Required"), http.Header{})
	if gotBare.Code != "upgrade_required" || gotBare.Type != "api_error" {
		t.Fatalf("bare 426 = %+v", gotBare)
	}
}

func TestShouldFailoverUpgradeRequired(t *testing.T) {
	for _, status := range []int{http.StatusUpgradeRequired, http.StatusForbidden, http.StatusBadRequest} {
		err := &upstreamAPIError{
			Status:     status,
			Code:       "upgrade_required",
			Message:    "upgrade",
			MinVersion: "1.97.0",
		}
		if shouldFailover(err) {
			t.Fatalf("shouldFailover(status=%d, upgrade_required) = true, want false", status)
		}
	}
	if shouldFailover(&upstreamAPIError{Status: http.StatusUpgradeRequired, Message: "upgrade"}) {
		t.Fatalf("shouldFailover(426) = true, want false")
	}
}

func TestCCClientSendUpgradeRequiredSkipsFailoverAndFailureRecording(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		attempts.Add(1)
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = w.Write([]byte(`{"error":{"code":"upgrade_required","message":"Please upgrade","minVersion":"1.97.0"}}`))
	}))
	defer srv.Close()

	var logs []string
	pool := NewAccountPool([]AccountConfig{
		{Name: "a1", APIKey: "key-a", Enabled: boolPtrParity(true)},
		{Name: "a2", APIKey: "key-b", Enabled: boolPtrParity(true)},
	})
	client := NewCCClientWithPool(pool, srv.URL)
	client.Logf = func(format string, args ...any) {
		logs = append(logs, fmt.Sprintf(format, args...))
	}

	_, _, err := client.Send(context.Background(), &ChatRequest{
		Model:    "deepseek/deepseek-v4.1-flash",
		Messages: []Message{{Role: "user", Content: TextContent("hi")}},
	}, AccountScope{})
	var upErr *upstreamAPIError
	if !errors.As(err, &upErr) {
		t.Fatalf("err = %v, want *upstreamAPIError", err)
	}
	if upErr.Code != "upgrade_required" || upErr.MinVersion != "1.97.0" {
		t.Fatalf("upErr = %+v, want code=upgrade_required minVersion=1.97.0", upErr)
	}
	if attempts.Load() != 1 {
		t.Fatalf("attempts = %d, want 1 (no failover on upgrade_required)", attempts.Load())
	}
	for _, k := range []string{"key-a", "key-b"} {
		acct := pool.Get(accountID(k))
		if acct.Errors.Load() != 0 || acct.View().LastError != "" {
			t.Fatalf("account %s recorded unexpected failure: errors=%d view=%+v", acct.NameValue(), acct.Errors.Load(), acct.View())
		}
	}
	foundWarn := false
	for _, line := range logs {
		if strings.Contains(line, "[CmdCode] [WARN]") && strings.Contains(line, "current=1.100.0") && strings.Contains(line, "min_version=") && strings.Contains(line, "1.97.0") {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Fatalf("expected [CmdCode] [WARN] upgrade log with current=1.100.0 and min_version=1.97.0, got logs=%v", logs)
	}
}

func TestWriteSendErrorSanitizesControlCharsAndAvoidsDuplicate426Log(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = w.Write([]byte(`{"error":{"code":"upgrade_required","message":"bad\nFORGED LINE","minVersion":"1.97.0\r\nFAKE"}}`))
	}))
	defer upstream.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:  upstream.URL,
			Accounts: []AccountConfig{{Name: "a1", APIKey: "cc-426-log", Enabled: boolPtrParity(true)}},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// 1. Direct writeSendError with non-426 newline message must escape control chars.
	recDirect := httptest.NewRecorder()
	rt.writeSendError(recDirect, &upstreamAPIError{
		Status:  http.StatusBadGateway,
		Type:    "server_error",
		Code:    "upstream_server_error",
		Message: "boom\nINJECTED",
	})
	recAnthroDirect := httptest.NewRecorder()
	rt.writeAnthropicSendError(recAnthroDirect, &upstreamAPIError{
		Status:  http.StatusBadGateway,
		Type:    "server_error",
		Code:    "upstream_server_error",
		Message: "anthro\r\nINJECTED",
	})

	// 2. End-to-end 426 on Chat and Anthropic must emit only the single [CmdCode] [WARN] line (no duplicate failure log).
	chatRec := httptest.NewRecorder()
	rt.HandleChatCompletions(chatRec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions",
		strings.NewReader(`{"model":"deepseek/deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if chatRec.Code != http.StatusUpgradeRequired {
		t.Fatalf("chat status = %d, want 426", chatRec.Code)
	}

	anthroRec := httptest.NewRecorder()
	rt.HandleAnthropicMessages(anthroRec, httptest.NewRequest(http.MethodPost, "/v1/messages",
		strings.NewReader(`{"model":"deepseek/deepseek-v4.1-flash","max_tokens":16,"messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if anthroRec.Code != http.StatusUpgradeRequired {
		t.Fatalf("anthropic status = %d, want 426", anthroRec.Code)
	}

	entries, _ := rt.ring.After(0)
	warnCount := 0
	for _, entry := range entries {
		if strings.ContainsAny(entry.Line, "\r\n") {
			t.Fatalf("log line contains raw CR/LF control character: %q", entry.Line)
		}
		if strings.Contains(entry.Line, "[CmdCode] [WARN]") {
			warnCount++
		}
		if strings.Contains(entry.Line, "upgrade_required") &&
			(strings.Contains(entry.Line, "Upstream request failed:") || strings.Contains(entry.Line, "Anthropic bridge upstream failed:")) {
			t.Fatalf("unexpected duplicate generic failure log for 426: %q", entry.Line)
		}
		if strings.Contains(entry.Line, "min_version=1.97.0") &&
			(strings.Contains(entry.Line, "Upstream request failed:") || strings.Contains(entry.Line, "Anthropic bridge upstream failed:")) {
			t.Fatalf("unexpected duplicate 426 failure log: %q", entry.Line)
		}
	}
	if warnCount != 2 {
		t.Fatalf("warnCount = %d, want 2 (one for Chat, one for Anthropic); entries=%+v", warnCount, entries)
	}
}
