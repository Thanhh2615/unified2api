package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCmdCode402And400CreditApplyCooldownAndClient400DoesNotPenalize(t *testing.T) {
	// 1) 402 (any message) puts account into >= 10m cooldown and fails over to account 2.
	var seen []string
	srv402 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		seen = append(seen, key)
		if key == "key-a" {
			w.WriteHeader(http.StatusPaymentRequired)
			_, _ = w.Write([]byte(`{"error":{"message":"billing required"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"type\":\"finish\",\"finishReason\":\"stop\"}\n\ndata: [DONE]\n\n"))
	}))
	defer srv402.Close()

	pool402 := poolWithKeys("key-a", "key-b")
	client402 := NewCCClientWithPool(pool402, srv402.URL)
	resp, acct, err := client402.Send(context.Background(), chatRequestForTest(), AccountScope{})
	if err != nil {
		t.Fatalf("expected 402 failover to succeed, got %v", err)
	}
	_ = resp.Body.Close()
	if acct == nil || acct.APIKey != "key-b" || len(seen) != 2 {
		t.Fatalf("expected failover from key-a to key-b, acct=%v seen=%v", acct, seen)
	}
	acctA := pool402.Get(accountID("key-a"))
	if wait := pool402.EarliestRateLimitWait(time.Now()); wait < 9*time.Minute+50*time.Second {
		t.Fatalf("expected >=10m cooldown on 402 account, got wait=%v rateLimited=%v", wait, acctA.RateLimited(time.Now()))
	}

	// 2) 400 credit/usage error also puts account into >= 10m cooldown and fails over.
	srv400Credit := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if key == "key-a" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"code":"usage_exceeded","message":"insufficient credits"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"type\":\"finish\",\"finishReason\":\"stop\"}\n\ndata: [DONE]\n\n"))
	}))
	defer srv400Credit.Close()

	pool400C := poolWithKeys("key-a", "key-b")
	client400C := NewCCClientWithPool(pool400C, srv400Credit.URL)
	resp, acct, err = client400C.Send(context.Background(), chatRequestForTest(), AccountScope{})
	if err != nil {
		t.Fatalf("expected 400 credit failover to succeed, got %v", err)
	}
	_ = resp.Body.Close()
	if acct == nil || acct.APIKey != "key-b" {
		t.Fatalf("expected key-b after 400 credit failover, got %v", acct)
	}
	if !pool400C.Get(accountID("key-a")).RateLimited(time.Now()) {
		t.Fatal("expected key-a to be cooled down after 400 credit error")
	}

	// 3) Plain client 400 (invalid_request) must NOT penalize account (Errors == 0, not cooled).
	srvBadReq := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"code":"invalid_request","message":"malformed messages"}}`))
	}))
	defer srvBadReq.Close()

	poolBad := poolWithKeys("key-a", "key-b")
	clientBad := NewCCClientWithPool(poolBad, srvBadReq.URL)
	_, _, err = clientBad.Send(context.Background(), chatRequestForTest(), AccountScope{})
	var upErr *upstreamAPIError
	if !errors.As(err, &upErr) || upErr.Status != http.StatusBadRequest {
		t.Fatalf("expected 400 error, got %v", err)
	}
	aBad := poolBad.Get(accountID("key-a"))
	if aBad.Errors.Load() != 0 || aBad.RateLimited(time.Now()) {
		t.Fatalf("plain client 400 must NOT call RecordFailure: errors=%d rateLimited=%v", aBad.Errors.Load(), aBad.RateLimited(time.Now()))
	}
}

func TestCmdCodeSendReturnsMinRetryAfterAndDistinguishesAuthError(t *testing.T) {
	// 1) Account 1 returns 429 Retry-After: 30, Account 2 returns 429 Retry-After: 300 -> MIN "30".
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if key == "key-a" {
			w.Header().Set("Retry-After", "30")
		} else {
			w.Header().Set("Retry-After", "300")
		}
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"slow down"}}`))
	}))
	defer srv.Close()

	pool := poolWithKeys("key-a", "key-b")
	client := NewCCClientWithPool(pool, srv.URL)
	client.SetSessionIDDisabled(true)
	_, _, err := client.Send(context.Background(), chatRequestForTest(), AccountScope{})
	var upErr *upstreamAPIError
	if !errors.As(err, &upErr) || upErr.Status != http.StatusTooManyRequests {
		t.Fatalf("expected 429 error, got %v", err)
	}
	if upErr.RetryAfter != "30" {
		t.Fatalf("expected MIN Retry-After=30 across failed accounts, got %q", upErr.RetryAfter)
	}

	// 2) Monotonic rateLimitedUntil: shorter 60s 429 must NOT overwrite active 300s cooldown.
	acctB := pool.Get(accountID("key-b"))
	acctB.RecordFailure(&upstreamAPIError{Status: http.StatusTooManyRequests, RetryAfter: "60"})
	acctB.mu.Lock()
	rem := time.Until(acctB.rateLimitedUntil)
	acctB.mu.Unlock()
	if rem < 250*time.Second {
		t.Fatalf("shorter 60s 429 overwrote active 300s cooldown: remaining=%v", rem)
	}

	// 3) All accounts auth_error (authFailures >= 3) -> 503 accounts_auth_error (NOT 429).
	authPool := poolWithKeys("key-x", "key-y")
	for _, k := range []string{"key-x", "key-y"} {
		a := authPool.Get(accountID(k))
		for i := 0; i < authErrorThreshold; i++ {
			a.RecordFailure(&upstreamAPIError{Status: http.StatusUnauthorized, Message: "invalid key"})
		}
	}
	authClient := NewCCClientWithPool(authPool, srv.URL)
	_, _, err = authClient.Send(context.Background(), chatRequestForTest(), AccountScope{})
	var authUp *upstreamAPIError
	if !errors.As(err, &authUp) || authUp.Status != http.StatusServiceUnavailable || authUp.Code != "accounts_auth_error" {
		t.Fatalf("expected 503 accounts_auth_error when all accounts have auth errors, got %+v (%v)", authUp, err)
	}
}

func TestCmdCodeDisableSessionIdentityUsesRoundRobinAndQuotaAllowedFailClosed(t *testing.T) {
	// 1) With DisableSessionIdentity=true, repeated identical requests rotate across accounts.
	var served []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		served = append(served, strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "))
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"type\":\"finish\",\"finishReason\":\"stop\"}\n\ndata: [DONE]\n\n"))
	}))
	defer srv.Close()

	pool := poolWithKeys("key-a", "key-b")
	client := NewCCClientWithPool(pool, srv.URL)
	client.SetSessionIDDisabled(true)
	for i := 0; i < 4; i++ {
		resp, _, err := client.Send(context.Background(), chatRequestForTest(), AccountScope{})
		if err != nil {
			t.Fatalf("Send %d: %v", i, err)
		}
		_ = resp.Body.Close()
	}
	if len(served) != 4 || served[0] == served[1] || served[1] == served[2] {
		t.Fatalf("expected round-robin alternation with DisableSessionIdentity=true, got %v", served)
	}

	// 2) Fail-closed 403 when len(quotaAllowed) == 0 (no account plan allows requested model).
	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL: srv.URL,
			Accounts: []AccountConfig{
				{Name: "free-acct", APIKey: "key-free", Enabled: boolPtr(true)},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	minPlan := "individual-pro-v1"
	rt.Catalog().Set([]ModelInfo{
		{ID: "anthropic/claude-opus-4-6", Category: "premium", MinimumPlan: &minPlan},
	})
	rt.Usage().SetQuota(accountID("key-free"), &QuotaSnapshot{
		Plan: &QuotaPlan{PlanID: "individual-go"},
	})
	_, _, err = rt.CC().Send(context.Background(), &ChatRequest{
		Model:    "anthropic/claude-opus-4-6",
		Messages: []Message{{Role: "user", Content: TextContent("hi")}},
	}, AccountScope{})
	var qErr *upstreamAPIError
	if !errors.As(err, &qErr) || qErr.Status != http.StatusForbidden {
		t.Fatalf("expected fail-closed 403 when no account plan allows model, got %+v (%v)", qErr, err)
	}
}

func TestCmdCodeWebToolsCeilRetryAfterAndRefreshCatalogFailover(t *testing.T) {
	// 1) sendWebTool with 200ms remaining cooldown emits Retry-After: "1" (NOT empty).
	pool := poolWithKeys("key-a")
	acct := pool.Get(accountID("key-a"))
	acct.mu.Lock()
	acct.rateLimitedUntil = time.Now().Add(200 * time.Millisecond)
	acct.mu.Unlock()
	client := NewCCClientWithPool(pool, "http://127.0.0.1:1")
	_, err := client.sendWebTool(context.Background(), "/v1/web-search", []byte(`{"query":"go","numResults":3}`), AccountScope{})
	var upErr *upstreamAPIError
	if !errors.As(err, &upErr) || upErr.Status != http.StatusTooManyRequests || upErr.RetryAfter != "1" {
		t.Fatalf("expected 429 with ceil Retry-After=1 for 200ms wait, got %+v (%v)", upErr, err)
	}

	// 2) RefreshCatalog skips rate-limited/auth-error account 1 and fails over to account 2.
	var modelCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasPrefix(r.URL.Path, "/provider/v1/models") {
			http.NotFound(w, r)
			return
		}
		modelCalls.Add(1)
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if key == "key-1" || key == "key-2" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"bad key"}}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"data":[{"id":"anthropic/claude-sonnet-4-6","maxOutputTokens":8192}]}`))
	}))
	defer srv.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL: srv.URL,
			Accounts: []AccountConfig{
				{Name: "a1-rl", APIKey: "key-1", Enabled: boolPtr(true)},
				{Name: "a2-401", APIKey: "key-2", Enabled: boolPtr(true)},
				{Name: "a3-ok", APIKey: "key-3", Enabled: boolPtr(true)},
			},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// Mark key-1 rate-limited; RefreshCatalog must skip key-1, try key-2 (401 -> failover), and succeed on key-3.
	rt.Pool().Get(accountID("key-1")).RecordFailure(&upstreamAPIError{Status: http.StatusTooManyRequests, RetryAfter: "120"})
	count := rt.RefreshCatalog(context.Background())
	if count != 1 {
		t.Fatalf("expected RefreshCatalog failover to load 1 model from key-3, got %d (calls=%d)", count, modelCalls.Load())
	}
	if modelCalls.Load() != 2 {
		t.Fatalf("expected RefreshCatalog to skip rate-limited key-1 and call key-2 + key-3 (2 calls), got %d", modelCalls.Load())
	}
}

func TestCmdCodeCooldownsPersistInUsageJSONAcrossRestart(t *testing.T) {
	dir := t.TempDir()
	cfg := PersistedConfig{
		BaseURL: "http://127.0.0.1:1",
		Accounts: []AccountConfig{
			{Name: "a1", APIKey: "key-persist-1", Enabled: boolPtr(true)},
			{Name: "a2", APIKey: "key-persist-2", Enabled: boolPtr(true)},
		},
	}

	rt1, err := NewRuntime(RuntimeOptions{DataDir: dir, InitialConfig: cfg})
	if err != nil {
		t.Fatalf("NewRuntime 1: %v", err)
	}
	rt1.Pool().Get(accountID("key-persist-1")).RecordFailure(&upstreamAPIError{
		Status:     http.StatusTooManyRequests,
		RetryAfter: "600",
	})
	_ = rt1.Shutdown(context.Background())

	// Verify usage.json actually wrote cooldowns and also inject an already-expired cooldown for a2.
	usagePath := filepath.Join(dir, "usage.json")
	raw, err := os.ReadFile(usagePath)
	if err != nil {
		t.Fatalf("read usage.json: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("unmarshal usage.json: %v", err)
	}
	rawCooldowns, ok := doc["cooldowns"].(map[string]any)
	if !ok || rawCooldowns[accountID("key-persist-1")] == nil {
		t.Fatalf("expected persisted cooldown for key-persist-1 in usage.json, got %s", string(raw))
	}
	rawCooldowns[accountID("key-persist-2")] = time.Now().Add(-5 * time.Minute).UTC().Format(time.RFC3339)
	updated, _ := json.MarshalIndent(doc, "", "  ")
	if err := os.WriteFile(usagePath, updated, 0o600); err != nil {
		t.Fatalf("rewrite usage.json: %v", err)
	}

	// Restart Runtime against same DataDir -> key-persist-1 STILL cooling, key-persist-2 (expired) NOT cooling.
	rt2, err := NewRuntime(RuntimeOptions{DataDir: dir, InitialConfig: cfg})
	if err != nil {
		t.Fatalf("NewRuntime 2: %v", err)
	}
	defer func() { _ = rt2.Shutdown(context.Background()) }()

	if !rt2.Pool().Get(accountID("key-persist-1")).RateLimited(time.Now()) {
		t.Fatal("expected key-persist-1 cooldown to survive restart")
	}
	if rt2.Pool().Get(accountID("key-persist-2")).RateLimited(time.Now()) {
		t.Fatal("expected expired cooldown for key-persist-2 to be ignored on restart")
	}
}
