package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func makeCodeBuddySSEOKResponse(content string) *http.Response {
	sse := "data: {\"id\":\"chatcmpl-ok\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\"" + content + "\"},\"finish_reason\":null}]}\n\n" +
		"data: {\"id\":\"chatcmpl-ok\",\"object\":\"chat.completion.chunk\",\"created\":1700000000,\"model\":\"deepseek-v4.1-flash\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":10,\"completion_tokens\":5}}\n\n" +
		"data: [DONE]\n\n"
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sse)),
	}
}

func TestClientCancelDoesNotCooldownPoolAccounts(t *testing.T) {
	var upstreamCalls atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			upstreamCalls.Add(1)
			if err := r.Context().Err(); err != nil {
				return nil, err
			}
			return makeCodeBuddySSEOKResponse("recovered"), nil
		}),
	}

	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{ID: "acct-1", Name: "One", Region: RegionIntl, AuthKind: AuthKindAPIKey, APIKey: "ck_test_1", Enabled: true},
		{ID: "acct-2", Name: "Two", Region: RegionIntl, AuthKind: AuthKindAPIKey, APIKey: "ck_test_2", Enabled: true},
	}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    client,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// Simulate an already-canceled client request (like Antigravity aborting an in-flight call).
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`)).WithContext(canceledCtx)
	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, req, AccountScope{})

	// Neither account should have FailCount > 0 or CooldownUntil set.
	for _, a := range rt.pool.SnapshotAccounts() {
		if a.FailCount != 0 {
			t.Fatalf("account %s FailCount = %d after client cancel, want 0", a.ID, a.FailCount)
		}
		if a.CooldownUntil != nil {
			t.Fatalf("account %s got CooldownUntil=%v after client cancel, want nil", a.ID, a.CooldownUntil)
		}
	}

	// Next live request must succeed immediately instead of getting 503 "no active CodeBuddy accounts available".
	req2 := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hello"}]}`))
	rec2 := httptest.NewRecorder()
	rt.HandleChatCompletions(rec2, req2, AccountScope{})
	if rec2.Code != http.StatusOK {
		t.Fatalf("follow-up request status = %d, want 200; body=%s", rec2.Code, rec2.Body.String())
	}
}

func TestTransientUpstream503AndTransportErrorAutoRetrySingleAccount(t *testing.T) {
	tests := []struct {
		name      string
		stream    bool
		failCount int32
		failErr   error
		failCode  int
	}{
		{
			name:      "stream recovers after two 503 responses",
			stream:    true,
			failCount: 2,
			failCode:  http.StatusServiceUnavailable,
		},
		{
			name:      "non-stream recovers after transport EOF",
			stream:    false,
			failCount: 1,
			failErr:   errors.New("unexpected EOF"),
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			client := &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					n := attempts.Add(1)
					if n <= tc.failCount {
						if tc.failErr != nil {
							return nil, tc.failErr
						}
						return &http.Response{
							StatusCode: tc.failCode,
							Header:     http.Header{"Content-Type": []string{"application/json"}},
							Body:       io.NopCloser(strings.NewReader(`{"error":"temporarily overloaded"}`)),
						}, nil
					}
					return makeCodeBuddySSEOKResponse("ok-after-retry"), nil
				}),
			}

			cfg := DefaultPersistedConfig()
			cfg.Accounts = []Account{
				{ID: "acct-solo", Name: "Solo", Region: RegionIntl, AuthKind: AuthKindAPIKey, APIKey: "ck_test_solo", Enabled: true},
			}
			rt, err := NewRuntime(RuntimeOptions{
				DataDir:       t.TempDir(),
				InitialConfig: cfg,
				HTTPClient:    client,
				IsEnabled:     func() bool { return true },
			})
			if err != nil {
				t.Fatalf("NewRuntime: %v", err)
			}
			defer func() { _ = rt.Shutdown(context.Background()) }()

			body := `{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`
			if tc.stream {
				body = `{"model":"deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`
			}
			rec := httptest.NewRecorder()
			rt.HandleChatCompletions(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(body)), AccountScope{})
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 after retry (attempts=%d); body=%s", rec.Code, attempts.Load(), rec.Body.String())
			}
			if attempts.Load() != tc.failCount+1 {
				t.Fatalf("attempts = %d, want %d", attempts.Load(), tc.failCount+1)
			}
		})
	}
}

func TestProgressive5xxCooldownAndRetryAfterHeaderOnPoolExhaustion(t *testing.T) {
	pool := NewAccountPool([]Account{
		{ID: "acct-1", Name: "Solo", Region: RegionIntl, AuthKind: AuthKindAPIKey, APIKey: "ck_1", Enabled: true},
	})

	// 1st transient 5xx failure must NOT impose a harsh 30s lockout (expected <= 5s).
	before := time.Now().UTC()
	pool.RecordFailure("acct-1", http.StatusServiceUnavailable, "upstream 503", 0)
	acct, ok := pool.Get("acct-1")
	if !ok || acct.CooldownUntil == nil {
		t.Fatalf("expected cooldown to be set after 503")
	}
	firstDur := acct.CooldownUntil.Sub(before)
	if firstDur > 5*time.Second {
		t.Fatalf("first 5xx cooldown = %v, want <= 5s (not 30s cliff)", firstDur)
	}

	// Verify Retry-After header is emitted when all accounts are on longer 429 cooldown.
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{ID: "acct-1", Name: "Solo", Region: RegionIntl, AuthKind: AuthKindAPIKey, APIKey: "ck_1", Enabled: true},
	}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    &http.Client{},
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	rt.pool.RecordFailure("acct-1", http.StatusTooManyRequests, "rate limited", 45*time.Second)
	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
	if ra := strings.TrimSpace(rec.Header().Get("Retry-After")); ra == "" {
		t.Fatalf("expected non-empty Retry-After header when all accounts are cooling down")
	}
}

func TestShortTransientCooldownWaitsAndRecovers(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return makeCodeBuddySSEOKResponse("recovered-after-short-cooldown"), nil
		}),
	}
	cfg := DefaultPersistedConfig()
	cfg.Accounts = []Account{
		{ID: "acct-1", Name: "Solo", Region: RegionIntl, AuthKind: AuthKindAPIKey, APIKey: "ck_1", Enabled: true},
	}
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: cfg,
		HTTPClient:    client,
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	// Put the only account in a brief 120ms cooldown (simulating a recent transient 5xx).
	rt.pool.Update("acct-1", func(a *Account) {
		until := time.Now().UTC().Add(120 * time.Millisecond)
		a.CooldownUntil = &until
	})
	rec := httptest.NewRecorder()
	rt.HandleChatCompletions(rec, httptest.NewRequest(http.MethodPost, "/v1/chat/completions", strings.NewReader(`{"model":"deepseek-v4.1-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 after waiting brief cooldown; body=%s", rec.Code, rec.Body.String())
	}
}

func TestRuntimeSetLoggerForwardsErrors(t *testing.T) {
	rt, err := NewRuntime(RuntimeOptions{
		DataDir:       t.TempDir(),
		InitialConfig: DefaultPersistedConfig(),
		IsEnabled:     func() bool { return true },
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	var buf bytes.Buffer
	rt.SetLogger(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelWarn})))
	rt.logErrf("[CodeBuddy] Synthetic test failure | Status = 503")
	if !strings.Contains(buf.String(), "Synthetic test failure") {
		t.Fatalf("expected injected logger to receive error log, got: %q", buf.String())
	}
}
