package service

import (
	"context"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strings"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	"unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/repository"
)

func TestStartAccountStatusMonitorExitsOnCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	done := runAccountStatusMonitor(ctx, time.Hour, func() {})
	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("account status monitor did not exit after context cancellation")
	}

	// Ensure exported entry point compiles and accepts context.Context.
	ctx2, cancel2 := context.WithCancel(context.Background())
	StartAccountStatusMonitor(ctx2)
	cancel2()
}

func TestRefreshAccountClassifiesDefiniteAuthVsTransientErrors(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "app.db")
	if err := repository.InitDB(dbPath); err != nil {
		t.Fatal(err)
	}
	config.LoadEmbedded(dir, dbPath, config.Settings{RemoveInvalidAccount: false}, func(config.Settings) error { return nil })
	t.Cleanup(func() { _ = repository.CloseDB() })

	for _, email := range []string{"transient@example.com", "invalid401@example.com", "forbidden403@example.com"} {
		if err := repository.UpsertAccount(&repository.Account{
			Email:            email,
			Status:           "active",
			SubscriptionPlan: "claude_pro",
			Cookies:          map[string]string{"sessionKey": "sk-" + email},
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Helper invoking GetUserInfo against controlled responses.
	makeClientErr := func(status int, body string, netErr error) error {
		c := &ClaudeAI{
			client: &fakeClaudeHTTPClient{
				fn: func(*fhttp.Request) (*fhttp.Response, error) {
					if netErr != nil {
						return nil, netErr
					}
					return &fhttp.Response{
						StatusCode: status,
						Body:       io.NopCloser(strings.NewReader(body)),
					}, nil
				},
			},
			headers: map[string]string{},
		}
		_, err := c.GetUserInfo(context.Background())
		return err
	}

	prevFetcher := fetchAccountUserInfo
	t.Cleanup(func() { fetchAccountUserInfo = prevFetcher })

	// 1. Transient proxy/network/5xx/429/CF-challenge errors MUST preserve "active" status.
	transientCases := []error{
		makeClientErr(0, "", errors.New("proxyconnect tcp: i/o timeout")),
		makeClientErr(http.StatusBadGateway, "bad gateway", nil),
		makeClientErr(http.StatusTooManyRequests, "rate limited", nil),
		makeClientErr(http.StatusForbidden, "<html><title>Just a moment...</title></html>", nil),
	}
	for i, tcErr := range transientCases {
		fetchAccountUserInfo = func(string, string, string) (*UserInfo, error) {
			return nil, tcErr
		}
		acct, removed, err := RefreshAccountDetailed("transient@example.com")
		if removed || err == nil || acct == nil || acct.Status != "active" || !AccountUsable(acct) {
			t.Fatalf("case %d: transient error mutated account or missed error: removed=%v err=%v acct=%+v", i, removed, err, acct)
		}
	}

	// 2. Definite 401 / account_session_invalid marks account "expired".
	fetchAccountUserInfo = func(string, string, string) (*UserInfo, error) {
		return nil, makeClientErr(http.StatusUnauthorized, `{"error":{"type":"account_session_invalid"}}`, nil)
	}
	acct401, removed, err := RefreshAccountDetailed("invalid401@example.com")
	if removed || err == nil || acct401 == nil || acct401.Status != "expired" || AccountUsable(acct401) {
		t.Fatalf("401 session invalid should mark expired: removed=%v err=%v acct=%+v", removed, err, acct401)
	}

	// 3. Definite non-Cloudflare 403 marks account "error".
	fetchAccountUserInfo = func(string, string, string) (*UserInfo, error) {
		return nil, makeClientErr(http.StatusForbidden, `{"type":"error","error":{"type":"permission_error","message":"account suspended"}}`, nil)
	}
	acct403, removed, err := RefreshAccountDetailed("forbidden403@example.com")
	if removed || err == nil || acct403 == nil || acct403.Status != "error" || AccountUsable(acct403) {
		t.Fatalf("403 non-CF should mark error: removed=%v err=%v acct=%+v", removed, err, acct403)
	}
}

func TestAccountUsageBlockedUntilModelScopedWindows(t *testing.T) {
	if err := repository.InitDB(filepath.Join(t.TempDir(), "app.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		apiIndexLock.Lock()
		apiIndexes = map[string]int{}
		apiClients = map[string]*accountClient{}
		apiIndexLock.Unlock()
		resetAccountRateLimitsForTest()
		_ = repository.CloseDB()
	})

	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	future := now.Add(48 * time.Hour).Unix()
	models := []repository.AccountModel{
		{ID: "claude-sonnet-4-6", Name: "Sonnet"},
		{ID: "claude-opus-4-6", Name: "Opus", Thinking: true},
	}
	if err := repository.UpsertAccount(&repository.Account{
		Email:            "opus-capped@example.com",
		Status:           "active",
		SubscriptionPlan: "claude_pro",
		Cookies:          map[string]string{"sessionKey": "sk-1"},
		Models:           models,
	}); err != nil {
		t.Fatal(err)
	}
	if err := repository.UpdateAccountUsage("opus-capped@example.com", &repository.AccountUsage{
		Windows: map[string]repository.UsageWindow{
			"5h":             {Status: "within_limit", Utilization: 0.20, ResetsAt: now.Add(time.Hour).Unix()},
			"seven_day_opus": {Status: "exhausted", Utilization: 1.0, ResetsAt: future},
		},
	}, now); err != nil {
		t.Fatal(err)
	}

	// Sonnet must NOT be blocked when only seven_day_opus is exhausted.
	sonnetAcct, sonnetReset := pickAPIAccountExcluding("claude-sonnet-4-6", nil, nil, now)
	if sonnetAcct == nil || !sonnetReset.IsZero() {
		t.Fatalf("expected sonnet account to remain usable when only opus window is exhausted, got acct=%+v reset=%v", sonnetAcct, sonnetReset)
	}

	// Opus (including -thinking) MUST be blocked until future.
	opusAcct, opusReset := pickAPIAccountExcluding("claude-opus-4-6-thinking", nil, nil, now)
	if opusAcct != nil || !opusReset.Equal(time.Unix(future, 0).UTC()) {
		t.Fatalf("expected opus blocked until %v, got acct=%+v reset=%v", time.Unix(future, 0).UTC(), opusAcct, opusReset)
	}
}
