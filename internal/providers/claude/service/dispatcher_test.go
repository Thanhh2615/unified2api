package service

import (
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	fhttp "github.com/bogdanfinn/fhttp"
	tlsclient "github.com/bogdanfinn/tls-client"
	"unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/repository"
)

func TestPickAPIAccountRespectsKeyScope(t *testing.T) {
	if err := repository.InitDB(filepath.Join(t.TempDir(), "app.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		apiIndexLock.Lock()
		apiIndexes = map[string]int{}
		apiClients = map[string]*accountClient{}
		apiIndexLock.Unlock()
		if err := repository.CloseDB(); err != nil {
			t.Error(err)
		}
	})

	models := []repository.AccountModel{
		{ID: "claude-sonnet-4-6", Name: "Sonnet", Thinking: true},
		{ID: "claude-opus-4-6", Name: "Opus", Thinking: true},
	}
	for _, a := range []*repository.Account{
		{Email: "free1@example.com", Status: "active", SubscriptionPlan: "claude_free", Cookies: map[string]string{"sessionKey": "k1"}, Models: models},
		{Email: "pro1@example.com", Status: "active", SubscriptionPlan: "claude_pro", Cookies: map[string]string{"sessionKey": "k2"}, Models: models},
		{Email: "pro2@example.com", Status: "active", SubscriptionPlan: "claude_pro", Cookies: map[string]string{"sessionKey": "k3"}, Models: models},
	} {
		if err := repository.UpsertAccount(a); err != nil {
			t.Fatal(err)
		}
	}

	// Seed a cached client for an active account outside the scoped key to ensure it is not evicted.
	apiIndexLock.Lock()
	apiClients["free1@example.com"] = &accountClient{sessionKey: "k1"}
	apiIndexLock.Unlock()

	planKey := &repository.APIKey{ID: 10, ScopeType: repository.ScopePlans, ScopePlans: []string{"claude_pro"}}
	first := pickAPIAccount("claude-sonnet-4-6", planKey)
	second := pickAPIAccount("claude-sonnet-4-6", planKey)
	third := pickAPIAccount("claude-sonnet-4-6", planKey)
	if first == nil || second == nil || third == nil {
		t.Fatal("plans-scoped round-robin failed to pick Pro accounts")
	}
	if first.Email != "pro1@example.com" || second.Email != "pro2@example.com" || third.Email != "pro1@example.com" {
		t.Fatalf("unexpected plans round-robin sequence: %s, %s, %s", first.Email, second.Email, third.Email)
	}

	// Second key with Hub string KeyRef gets an independent round-robin cursor starting at pro1.
	planKey2 := &repository.APIKey{KeyRef: "hub-plan-key-2", ScopeType: repository.ScopePlans, ScopePlans: []string{"claude_pro"}}
	independentFirst := pickAPIAccount("claude-sonnet-4-6", planKey2)
	if independentFirst == nil || independentFirst.Email != "pro1@example.com" {
		t.Fatalf("expected independent cursor for KeyRef key to start at pro1, got %+v", independentFirst)
	}

	apiIndexLock.Lock()
	_, kept := apiClients["free1@example.com"]
	apiIndexLock.Unlock()
	if !kept {
		t.Fatal("scoped account filtering evicted active cached client outside scope")
	}

	acctKey := &repository.APIKey{ID: 20, ScopeType: repository.ScopeAccounts, ScopeAccounts: []string{"free1@example.com", "pro2@example.com"}}
	a1 := pickAPIAccount("claude-sonnet-4-6", acctKey)
	a2 := pickAPIAccount("claude-sonnet-4-6", acctKey)
	if a1 == nil || a2 == nil || a1.Email != "free1@example.com" || a2.Email != "pro2@example.com" {
		t.Fatalf("unexpected accounts round-robin sequence: %+v, %+v", a1, a2)
	}

	freeOnlyKey := &repository.APIKey{ID: 30, ScopeType: repository.ScopeAccounts, ScopeAccounts: []string{"free1@example.com"}}
	if got := pickAPIAccount("claude-opus-4-6", freeOnlyKey); got != nil {
		t.Fatalf("expected nil when scoped account does not support opus, got %+v", got)
	}
}

func TestAccountUsableRejectsExpiredAndError(t *testing.T) {
	base := repository.Account{Cookies: map[string]string{"sessionKey": "sk-1"}}
	base.Status = "active"
	if !AccountUsable(&base) {
		t.Fatal("active account with sessionKey should be usable")
	}
	base.Status = "expired"
	if AccountUsable(&base) {
		t.Fatal("expired account must not be usable")
	}
	base.Status = "error"
	if AccountUsable(&base) {
		t.Fatal("error account must not be usable")
	}
}

func TestAccountUsageBlockedUntilAndParseRetryAfter(t *testing.T) {
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	future := now.Add(2 * time.Hour).Unix()
	past := now.Add(-10 * time.Minute).Unix()

	acct := &repository.Account{
		Usage: &repository.AccountUsage{
			Windows: map[string]repository.UsageWindow{
				"five_hour": {Status: "ok", Utilization: 1.0, ResetsAt: future},
				"expired":   {Status: "rate_limited", Utilization: 1.0, ResetsAt: past},
			},
		},
	}
	if got := accountUsageBlockedUntil(acct, now); !got.Equal(time.Unix(future, 0).UTC()) {
		t.Fatalf("accountUsageBlockedUntil = %v, want %v", got, time.Unix(future, 0).UTC())
	}

	okAcct := &repository.Account{
		Usage: &repository.AccountUsage{
			Windows: map[string]repository.UsageWindow{
				"five_hour": {Status: "ok", Utilization: 0.75, ResetsAt: future},
			},
		},
	}
	if got := accountUsageBlockedUntil(okAcct, now); !got.IsZero() {
		t.Fatalf("expected zero blocked-until for healthy usage window, got %v", got)
	}

	h1 := http.Header{"Retry-After": {" 120 "}}
	if d := parseClaudeRetryAfter(h1, now); d != 120*time.Second {
		t.Fatalf("Retry-After int = %v, want 120s", d)
	}
	h2 := http.Header{"Retry-After": {" " + now.Add(5*time.Minute).Format(http.TimeFormat) + " "}}
	if d := parseClaudeRetryAfter(h2, now); d != 5*time.Minute {
		t.Fatalf("Retry-After HTTP-date = %v, want 5m", d)
	}
	h4 := http.Header{"X-Ratelimit-Reset": {strconv.FormatInt(now.Add(20*time.Minute).UnixMilli(), 10)}}
	if d := parseClaudeRetryAfter(h4, now); d != 20*time.Minute {
		t.Fatalf("X-RateLimit-Reset ms = %v, want 20m", d)
	}
	hCap := http.Header{"Retry-After": {"999999999"}}
	if d := parseClaudeRetryAfter(hCap, now); d != 48*time.Hour {
		t.Fatalf("capped Retry-After = %v, want 48h", d)
	}
}

func TestPickAPIAccountExcludingSkipsTriedRateLimitedAndUsageBlocked(t *testing.T) {
	if err := repository.InitDB(filepath.Join(t.TempDir(), "app.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		apiIndexLock.Lock()
		apiIndexes = map[string]int{}
		apiClients = map[string]*accountClient{}
		apiIndexLock.Unlock()
		resetAccountRateLimitsForTest()
		if err := repository.CloseDB(); err != nil {
			t.Error(err)
		}
	})

	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	models := []repository.AccountModel{{ID: "claude-sonnet-4-6", Name: "Sonnet", Thinking: true}}
	accts := []*repository.Account{
		{Email: "a1@example.com", Status: "active", SubscriptionPlan: "claude_pro", Cookies: map[string]string{"sessionKey": "k1"}, Models: models},
		{Email: "a2@example.com", Status: "active", SubscriptionPlan: "claude_pro", Cookies: map[string]string{"sessionKey": "k2"}, Models: models},
		{Email: "a3@example.com", Status: "active", SubscriptionPlan: "claude_pro", Cookies: map[string]string{"sessionKey": "k3"}, Models: models},
	}
	for _, a := range accts {
		if err := repository.UpsertAccount(a); err != nil {
			t.Fatal(err)
		}
	}
	// Mark a2 as usage-exhausted for 30m.
	if err := repository.UpdateAccountUsage("a2@example.com", &repository.AccountUsage{
		Windows: map[string]repository.UsageWindow{
			"five_hour": {Status: "ok", Utilization: 1.0, ResetsAt: now.Add(30 * time.Minute).Unix()},
		},
	}, now); err != nil {
		t.Fatal(err)
	}

	loaded := repository.LoadAccounts()
	idByEmail := map[string]uint{}
	for _, a := range loaded {
		idByEmail[a.Email] = a.ID
	}
	markAccountRateLimited(idByEmail["a1@example.com"], now.Add(5*time.Minute))

	picked, earliest := pickAPIAccountExcluding("claude-sonnet-4-6", nil, nil, now)
	if picked == nil || picked.Email != "a3@example.com" || !earliest.IsZero() {
		t.Fatalf("expected a3, got acct=%+v earliest=%v", picked, earliest)
	}

	// Exclude a3 -> all remaining are blocked, should return earliest reset (a1 at +5m).
	picked, earliest = pickAPIAccountExcluding("claude-sonnet-4-6", nil, map[uint]bool{idByEmail["a3@example.com"]: true}, now)
	if picked != nil {
		t.Fatalf("expected nil when all remaining blocked, got %+v", picked)
	}
	if !earliest.Equal(now.Add(5 * time.Minute)) {
		t.Fatalf("earliest reset = %v, want %v", earliest, now.Add(5*time.Minute))
	}
}

type fakeClaudeHTTPClient struct {
	tlsclient.HttpClient
	mu   sync.Mutex
	fn   func(req *fhttp.Request) (*fhttp.Response, error)
	reqs []string
}

func (f *fakeClaudeHTTPClient) Do(req *fhttp.Request) (*fhttp.Response, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req.Method+" "+req.URL.Path)
	fn := f.fn
	f.mu.Unlock()
	return fn(req)
}

func TestDispatcherComplete429FailoverCleanupAndFailFast(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "app.db")
	if err := repository.InitDB(dbPath); err != nil {
		t.Fatal(err)
	}
	config.LoadEmbedded(dir, dbPath, config.Settings{RetryCount: 0, ChatDelete: true, MaxChatHistoryLength: 12000}, func(config.Settings) error {
		return nil
	})
	t.Cleanup(func() {
		apiIndexLock.Lock()
		apiIndexes = map[string]int{}
		apiClients = map[string]*accountClient{}
		apiIndexLock.Unlock()
		resetAccountRateLimitsForTest()
		_ = repository.CloseDB()
	})

	models := []repository.AccountModel{{ID: "claude-sonnet-4-6", Name: "Sonnet", Thinking: true}}
	for _, a := range []*repository.Account{
		{Email: "c1@example.com", OrgUUID: "org-1", Status: "active", SubscriptionPlan: "claude_pro", Cookies: map[string]string{"sessionKey": "k1"}, Models: models},
		{Email: "c2@example.com", OrgUUID: "org-2", Status: "active", SubscriptionPlan: "claude_pro", Cookies: map[string]string{"sessionKey": "k2"}, Models: models},
	} {
		if err := repository.UpsertAccount(a); err != nil {
			t.Fatal(err)
		}
	}

	var c1Deleted atomic.Int32
	c1HTTP := &fakeClaudeHTTPClient{
		fn: func(req *fhttp.Request) (*fhttp.Response, error) {
			switch {
			case req.Method == fhttp.MethodPost && strings.HasSuffix(req.URL.Path, "/chat_conversations"):
				return &fhttp.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"uuid":"conv-1"}`))}, nil
			case req.Method == fhttp.MethodPost && strings.HasSuffix(req.URL.Path, "/completion"):
				return &fhttp.Response{
					StatusCode: 429,
					Header:     fhttp.Header{"Retry-After": {"180"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":"rate_limit"}`)),
				}, nil
			case req.Method == fhttp.MethodDelete:
				c1Deleted.Add(1)
				return &fhttp.Response{StatusCode: 204, Body: io.NopCloser(strings.NewReader(""))}, nil
			default:
				return &fhttp.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			}
		},
	}

	c2Calls := atomic.Int32{}
	c2Deleted := atomic.Int32{}
	c2Should429 := atomic.Bool{}
	c2HTTP := &fakeClaudeHTTPClient{
		fn: func(req *fhttp.Request) (*fhttp.Response, error) {
			c2Calls.Add(1)
			switch {
			case req.Method == fhttp.MethodPost && strings.HasSuffix(req.URL.Path, "/chat_conversations"):
				return &fhttp.Response{StatusCode: 201, Body: io.NopCloser(strings.NewReader(`{"uuid":"conv-2"}`))}, nil
			case req.Method == fhttp.MethodPost && strings.HasSuffix(req.URL.Path, "/completion"):
				if c2Should429.Load() {
					return &fhttp.Response{
						StatusCode: 429,
						Header:     fhttp.Header{"Retry-After": {"90"}},
						Body:       io.NopCloser(strings.NewReader(`{"error":"rate_limit"}`)),
					}, nil
				}
				sse := "data: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"hello from c2\"}}\n\n"
				return &fhttp.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(sse))}, nil
			case req.Method == fhttp.MethodDelete:
				c2Deleted.Add(1)
				return &fhttp.Response{StatusCode: 204, Body: io.NopCloser(strings.NewReader(""))}, nil
			default:
				return &fhttp.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("{}"))}, nil
			}
		},
	}

	c1Lease := &accountClient{ClaudeAI: &ClaudeAI{orgUUID: "org-1", client: c1HTTP, headers: map[string]string{}, modeSet: true}, sessionKey: "k1", ready: true}
	c2Lease := &accountClient{ClaudeAI: &ClaudeAI{orgUUID: "org-2", client: c2HTTP, headers: map[string]string{}, modeSet: true}, sessionKey: "k2", ready: true}
	apiIndexLock.Lock()
	apiClients["c1@example.com"] = c1Lease
	apiClients["c2@example.com"] = c2Lease
	apiIndexLock.Unlock()

	var gotText strings.Builder
	res, err := (Dispatcher{}).Complete("claude-sonnet-4-6", Prompt{Text: "hi"}, func(s string) { gotText.WriteString(s) })
	if err != nil {
		t.Fatalf("expected failover from c1 (429) to c2 even with RetryCount=0, got err=%v", err)
	}
	if res.Account != "c2@example.com" || gotText.String() != "hello from c2" {
		t.Fatalf("unexpected result: account=%q text=%q", res.Account, gotText.String())
	}
	if !c1Lease.ready {
		t.Fatal("429 should not reset lease.ready to false")
	}

	// Wait briefly for async orphan conversation deletion on c1 after failed SendMessage.
	deadline := time.Now().Add(500 * time.Millisecond)
	for c1Deleted.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if c1Deleted.Load() == 0 {
		t.Fatal("expected orphan conversation on c1 to be deleted after SendMessage 429")
	}

	// Now rate-limit c2 as well, then ensure a third call fails fast with 0 HTTP calls.
	c2Should429.Store(true)
	_, err = (Dispatcher{}).Complete("claude-sonnet-4-6", Prompt{Text: "second"}, nil)
	if err == nil {
		t.Fatal("expected error when c2 also returns 429")
	}
	var compErr *CompletionError
	var rlErr *RateLimitError
	if !errors.As(err, &compErr) || compErr.StatusCode != 429 || !errors.As(err, &rlErr) {
		t.Fatalf("expected wrapped CompletionError(429) + RateLimitError, got %T: %v", err, err)
	}

	// Wait for async orphan conversation deletion on c2 from the second call before snapshotting c2Calls.
	c2Deadline := time.Now().Add(500 * time.Millisecond)
	for c2Deleted.Load() < 2 && time.Now().Before(c2Deadline) {
		time.Sleep(10 * time.Millisecond)
	}

	c2CallsBefore := c2Calls.Load()
	_, err = (Dispatcher{}).Complete("claude-sonnet-4-6", Prompt{Text: "third"}, nil)
	if err == nil {
		t.Fatal("expected fail-fast 429 when all accounts are rate limited")
	}
	if !errors.As(err, &compErr) || compErr.StatusCode != 429 || !errors.As(err, &rlErr) || rlErr.RetryAfter <= 0 {
		t.Fatalf("expected fail-fast CompletionError(429) + RateLimitError with RetryAfter>0, got %T: %v", err, err)
	}
	if c2Calls.Load() != c2CallsBefore {
		t.Fatalf("fail-fast should make 0 HTTP calls, saw %d new calls on c2", c2Calls.Load()-c2CallsBefore)
	}
}
