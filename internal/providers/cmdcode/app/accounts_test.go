package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func floatPtr(v float64) *float64 { return &v }
func strPtr(s string) *string     { return &s }

func poolWithKeys(keys ...string) *AccountPool {
	list := make([]AccountConfig, 0, len(keys))
	for i, key := range keys {
		list = append(list, AccountConfig{Name: fmt.Sprintf("acct-%d", i), APIKey: key})
	}
	return NewAccountPool(list)
}

func chatRequestForTest() *ChatRequest {
	return &ChatRequest{
		Model:    "test-model",
		Messages: []Message{{Role: "user", Content: TextContent("hello")}},
	}
}

func TestAccountPoolRoundRobin(t *testing.T) {
	pool := poolWithKeys("key-a", "key-b", "key-c")
	var order []string
	for i := 0; i < 6; i++ {
		acct := pool.Acquire()
		if acct == nil {
			t.Fatalf("Acquire() = nil at %d", i)
		}
		order = append(order, acct.APIKey)
	}
	want := []string{"key-a", "key-b", "key-c", "key-a", "key-b", "key-c"}
	for i := range want {
		if order[i] != want[i] {
			t.Fatalf("rotation order = %v, want %v", order, want)
		}
	}
}

func TestAccountPauseBelowCredits(t *testing.T) {
	pool := NewAccountPool([]AccountConfig{{Name: "main", APIKey: "key-a", PauseBelowCredits: 5}})
	acct := pool.Get(accountID("key-a"))
	if acct == nil {
		t.Fatal("account missing")
	}

	acct.ApplyQuotaThreshold(floatPtr(5))
	if !acct.Paused() {
		t.Fatal("account not paused at threshold")
	}
	if got := pool.Acquire(); got != nil {
		t.Fatalf("Acquire() = %v, want nil for paused pool", got)
	}
	if n := pool.PausedCount(); n != 1 {
		t.Fatalf("PausedCount() = %d, want 1", n)
	}
	view := acct.View()
	if view.Status != "paused" || !view.Paused || view.PauseBelowCredits != 5 {
		t.Fatalf("view = %+v, want paused at 5", view)
	}

	acct.ApplyQuotaThreshold(floatPtr(5.01))
	if acct.Paused() {
		t.Fatal("account still paused after recovery")
	}

	acct.ApplyQuotaThreshold(floatPtr(3))
	if !acct.Paused() {
		t.Fatal("account not paused at 3 with floor 5")
	}
	pool.SetPauseBelowCredits(acct.ID, 2)
	if acct.Paused() {
		t.Fatal("lowering floor did not resume account")
	}

	pool.SetPauseBelowCredits(acct.ID, 0)
	acct.ApplyQuotaThreshold(nil)
	if acct.Paused() {
		t.Fatal("account paused with guard disabled")
	}
}

func TestAccountPoolSkipsDisabledRateLimitedAndAuthErrors(t *testing.T) {
	pool := poolWithKeys("key-a", "key-b", "key-c", "key-d")
	pool.SetEnabled(accountID("key-a"), false)
	pool.Get(accountID("key-b")).RecordFailure(&upstreamAPIError{Status: http.StatusTooManyRequests})
	dead := pool.Get(accountID("key-c"))
	for i := 0; i < authErrorThreshold; i++ {
		dead.RecordFailure(&upstreamAPIError{Status: http.StatusUnauthorized, Message: "bad key"})
	}
	if dead.View().Status != "auth_error" {
		t.Fatalf("status = %q, want auth_error", dead.View().Status)
	}
	for i := 0; i < 4; i++ {
		acct := pool.Acquire()
		if acct == nil || acct.APIKey != "key-d" {
			t.Fatalf("Acquire() = %v, want key-d", acct)
		}
	}
}

func TestCCClientFailoverAndNoFailoverOn400(t *testing.T) {
	var seen []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		key := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		seen = append(seen, key)
		if key == "key-a" {
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"slow down"}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("data: {\"type\":\"finish\",\"finishReason\":\"stop\"}\n\ndata: [DONE]\n\n"))
	}))
	defer upstream.Close()

	client := NewCCClientWithPool(poolWithKeys("key-a", "key-b"), upstream.URL)
	resp, acct, err := client.Send(context.Background(), chatRequestForTest(), AccountScope{})
	if err != nil {
		t.Fatalf("Send error: %v", err)
	}
	_ = resp.Body.Close()
	if acct == nil || acct.APIKey != "key-b" {
		t.Fatalf("served by %v, want key-b", acct)
	}
	if len(seen) != 2 || seen[0] != "key-a" || seen[1] != "key-b" {
		t.Fatalf("upstream saw %v, want [key-a key-b]", seen)
	}

	calls := 0
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		calls++
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"message":"bad messages"}`))
	}))
	defer badSrv.Close()

	client400 := NewCCClientWithPool(poolWithKeys("key-a", "key-b"), badSrv.URL)
	_, _, err = client400.Send(context.Background(), chatRequestForTest(), AccountScope{})
	var upErr *upstreamAPIError
	if !errors.As(err, &upErr) || upErr.Status != http.StatusBadRequest || calls != 1 {
		t.Fatalf("expected single 400 without failover: err=%v calls=%d", err, calls)
	}
}

func TestUsagePersistenceAtomicInTempDir(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cmdcode", "usage.json")
	usage := LoadUsage(path)
	usage.ForAccount(newAccount("main", "key-a", true, 0)).Record(5, 6, 3, 2)
	usage.SetQuota(accountID("key-a"), &QuotaSnapshot{
		OrgID:          "org_1",
		OrgName:        "Acme",
		MonthlyCredits: floatPtr(12.5),
		Plan:           &QuotaPlan{PlanID: "individual-pro", Name: "Pro", MonthlyCredits: floatPtr(30)},
	})
	if err := usage.Save(); err != nil {
		t.Fatalf("Save: %v", err)
	}

	reloaded := LoadUsage(path)
	acc := reloaded.AccountUsage(accountID("key-a"))
	if acc.Requests != 1 || acc.PromptTokens != 5 || acc.CompletionTokens != 6 || acc.CacheReadTokens != 3 || acc.CacheWriteTokens != 2 {
		t.Fatalf("persisted account usage = %+v", acc)
	}
	q := reloaded.Quota(accountID("key-a"))
	if q == nil || q.OrgID != "org_1" || q.MonthlyCredits == nil || *q.MonthlyCredits != 12.5 {
		t.Fatalf("persisted quota = %+v", q)
	}
}

func TestAccountPoolSetKeyResetsHealthFields(t *testing.T) {
	pool := NewAccountPool([]AccountConfig{{Name: "main", APIKey: "old-key", PauseBelowCredits: 5}})
	oldID := accountID("old-key")
	acct := pool.Get(oldID)

	for i := 0; i < authErrorThreshold; i++ {
		acct.RecordFailure(&upstreamAPIError{Status: http.StatusUnauthorized, Message: "revoked"})
	}
	acct.RecordFailure(&upstreamAPIError{Status: http.StatusTooManyRequests, RetryAfter: "120"})
	acct.ApplyQuotaThreshold(floatPtr(1))

	newID, err := pool.SetKey(oldID, "brand-new-key")
	if err != nil || newID == oldID {
		t.Fatalf("SetKey: id=%s err=%v", newID, err)
	}
	view := acct.View()
	if view.AuthFailures != 0 || view.RateLimited || view.Paused || view.LastError != "" || view.Status != "ok" {
		t.Fatalf("stale health fields not reset after SetKey: %+v", view)
	}
}

func TestLogRingStripsANSIAndPaginates(t *testing.T) {
	ring := NewLogRing()
	_, _ = fmt.Fprint(ring, "first line\n")
	_, _ = fmt.Fprint(ring, "\x1b[31mred line\x1b[0m\n")
	_, _ = fmt.Fprint(ring, "third line\n")

	entries, last := ring.After(0)
	if len(entries) != 3 || last != 3 {
		t.Fatalf("entries=%d last=%d want 3/3", len(entries), last)
	}
	if entries[1].Line != "red line" {
		t.Fatalf("ANSI not stripped: %q", entries[1].Line)
	}
	entries, _ = ring.After(2)
	if len(entries) != 1 || entries[0].Line != "third line" {
		t.Fatalf("After(2) = %+v", entries)
	}
}

func TestAccountZDRAndOpenAIToCCFeatures(t *testing.T) {
	catalog := NewCatalogStore(nil, nil)
	zdrFalse := false
	catalog.Set([]ModelInfo{
		{ID: "anthropic/claude-sonnet-4-6", MaxOutputTokens: 16384, ReasoningEfforts: []string{"low", "medium", "high"}, ZDR: &zdrFalse},
	})

	ccReq, err := openAIToCCWithCatalog(&ChatRequest{
		Model:               "claude-sonnet-4-6",
		MaxCompletionTokens: 384000,
		ReasoningEffort:     "minimal",
		Messages: []Message{
			{Role: "system", Content: TextContent("be helpful")},
			{Role: "user", Content: TextContent("hi")},
			{Role: "assistant", ToolCalls: []ToolCall{{ID: "tc1", Type: "function", Function: CallFunc{Name: "snap", Arguments: `{"a":1}`}}}},
			{Role: "tool", ToolCallID: "tc1", Content: PartsContent(
				ContentPart{Type: "text", Text: "captured"},
				ContentPart{Type: "image_url", ImageURL: &ImageURL{URL: "data:image/png;base64,iVBORw0KGgo="}},
			)},
		},
	}, catalog)
	if err != nil {
		t.Fatalf("openAIToCCWithCatalog: %v", err)
	}
	if ccReq.Params.Model != "anthropic/claude-sonnet-4-6" {
		t.Fatalf("model = %q", ccReq.Params.Model)
	}
	if ccReq.Params.MaxTokens != 16384 {
		t.Fatalf("clamped max_tokens = %d, want 16384", ccReq.Params.MaxTokens)
	}
	if ccReq.Params.ReasoningEffort != "low" {
		t.Fatalf("reasoning_effort = %q, want low", ccReq.Params.ReasoningEffort)
	}
	if ccReq.Params.System != "be helpful" {
		t.Fatalf("system = %q", ccReq.Params.System)
	}
	// Tool image must be hoisted into a trailing user message.
	if len(ccReq.Params.Messages) != 4 || ccReq.Params.Messages[3].Role != "user" || len(ccReq.Params.Messages[3].Content) != 1 || ccReq.Params.Messages[3].Content[0].Type != "image" {
		t.Fatalf("hoisted tool image missing: %+v", ccReq.Params.Messages)
	}

	// ZDR guard rejects model with zdr=false when all accounts enforce ZDR=on.
	client := NewCCClientWithPool(poolWithKeys("key-a"), "http://127.0.0.1:0")
	client.Catalog = catalog
	client.SetZDRMode(ZDROn)
	_, _, err = client.Send(context.Background(), &ChatRequest{
		Model:    "anthropic/claude-sonnet-4-6",
		Messages: []Message{{Role: "user", Content: TextContent("hi")}},
	}, AccountScope{})
	var inv *invalidRequestError
	if !errors.As(err, &inv) || !strings.Contains(inv.Error(), "ZDR") {
		t.Fatalf("expected invalidRequestError for ZDR=false model, got %v", err)
	}
}

func TestConfigDecodePreservesExplicitEmptyExcludes(t *testing.T) {
	def, err := DecodePersistedConfig(nil)
	if err != nil || len(def.ExcludeModels) != 3 {
		t.Fatalf("default config excludes = %v err=%v", def.ExcludeModels, err)
	}
	explicitEmpty, err := DecodePersistedConfig([]byte(`{"exclude_models":[]}`))
	if err != nil || len(explicitEmpty.ExcludeModels) != 0 {
		t.Fatalf("explicit empty excludes = %v err=%v", explicitEmpty.ExcludeModels, err)
	}
	if explicitEmpty.BaseURL != DefaultBaseURL {
		t.Fatalf("base_url = %q, want %q", explicitEmpty.BaseURL, DefaultBaseURL)
	}
}

func TestParseRetryAfterHTTPDate(t *testing.T) {
	a := newAccount("x", "key-date", true, 0)
	target := time.Now().UTC().Add(45 * time.Second).Truncate(time.Second)
	a.RecordFailure(&upstreamAPIError{
		Status:     http.StatusTooManyRequests,
		RetryAfter: target.Format(http.TimeFormat),
	})
	a.mu.Lock()
	until := a.rateLimitedUntil
	a.mu.Unlock()
	diff := time.Until(until)
	if diff < 40*time.Second || diff > 50*time.Second {
		t.Fatalf("HTTP-date cooldown = %v, want ~45s", diff)
	}
}

func TestAcquireOrderScopedSkipsQuotaBlockedAndReportsEarliestWait(t *testing.T) {
	pool := poolWithKeys("key-a", "key-b")
	idA := accountID("key-a")
	idB := accountID("key-b")

	now := time.Now()
	resetA := now.Add(20 * time.Minute)
	resetB := now.Add(5 * time.Minute)
	quotas := map[string]*QuotaSnapshot{
		idA: {FiveHour: &QuotaWindow{Exceeded: true, ResetAt: &resetA}},
	}
	qLookup := func(id string) *QuotaSnapshot { return quotas[id] }

	order := pool.AcquireOrderScoped("", AccountScope{}, qLookup)
	if len(order) != 1 || order[0].ID != idB {
		t.Fatalf("expected only key-b when key-a is quota-blocked, got %v", order)
	}

	// Block key-b with earlier reset -> pool empty, earliest wait reflects key-b (~5m).
	quotas[idB] = &QuotaSnapshot{FiveHour: &QuotaWindow{Exceeded: true, ResetAt: &resetB}}
	if order := pool.AcquireOrderScoped("", AccountScope{}, qLookup); len(order) != 0 {
		t.Fatalf("expected empty acquire order when both quota-blocked, got %d", len(order))
	}
	wait := pool.EarliestRateLimitWaitScoped(now, AccountScope{}, qLookup)
	if wait < 4*time.Minute+50*time.Second || wait > 5*time.Minute+5*time.Second {
		t.Fatalf("EarliestRateLimitWaitScoped = %v, want ~5m", wait)
	}

	// Once key-a reset passes, key-a becomes eligible again automatically.
	past := now.Add(-1 * time.Minute)
	quotas[idA] = &QuotaSnapshot{Limited: true, Exceeded: "five_hour", FiveHour: &QuotaWindow{Exceeded: true, ResetAt: &past}}
	order = pool.AcquireOrderScoped("", AccountScope{}, qLookup)
	if len(order) != 1 || order[0].ID != idA {
		t.Fatalf("expected key-a eligible after ResetAt passed, got %v", order)
	}

	// windowLimits.limited=true (Go plan) must not exclude healthy accounts
	// even when no usage window is exceeded.
	fresh := time.Now()
	quotas[idA] = &QuotaSnapshot{Limited: true, LastChecked: &fresh}
	quotas[idB] = &QuotaSnapshot{Limited: true, LastChecked: &fresh}
	if order := pool.AcquireOrderScoped("", AccountScope{}, qLookup); len(order) != 2 {
		t.Fatalf("limited=true without exceeded windows must keep both accounts, got %d", len(order))
	}
}

func TestRetryAfterFromRateLimitHandlesUnixMsAndOverflow(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)

	msReset := float64(now.Add(15 * time.Minute).UnixMilli())
	if got := retryAfterFromRateLimit(msReset, "", now); got != "900" {
		t.Fatalf("Unix ms reset: got %q, want 900", got)
	}

	secReset := float64(now.Add(15 * time.Minute).Unix())
	if got := retryAfterFromRateLimit(secReset, "", now); got != "900" {
		t.Fatalf("Unix sec reset: got %q, want 900", got)
	}

	if got := retryAfterFromRateLimit(9e25, "", now); got != "86400" {
		t.Fatalf("overflow reset: got %q, want 86400", got)
	}

	if got := retryAfterFromRateLimit(1e11, "", now); got != "86400" {
		t.Fatalf("distant Unix sec reset: got %q, want 86400", got)
	}

	if got := retryAfterFromRateLimit(math.NaN(), "", now); got != "" {
		t.Fatalf("NaN reset: got %q, want empty", got)
	}
	if got := retryAfterFromRateLimit(math.Inf(1), "", now); got != "" {
		t.Fatalf("+Inf reset: got %q, want empty", got)
	}

	if d := parseRetryAfterCooldown("999999999999", now); d != 24*time.Hour {
		t.Fatalf("huge Retry-After cooldown = %v, want 24h", d)
	}
	if d := parseRetryAfterCooldown("1.5", now); d != 1500*time.Millisecond {
		t.Fatalf("float Retry-After cooldown = %v, want 1500ms", d)
	}

	// normalizeUpstreamError selects MAX across Retry-After, X-RateLimit-Reset, RateLimit-Reset, and body reset.
	h := http.Header{}
	h.Set("Retry-After", "30")
	h.Set("X-RateLimit-Reset", fmt.Sprintf("%d", time.Now().Add(120*time.Second).UnixMilli()))
	upErr := normalizeUpstreamError(http.StatusTooManyRequests, []byte(`{"error":{"message":"slow down"}}`), h)
	if d := parseRetryAfterCooldown(upErr.RetryAfter, time.Now()); d < 110*time.Second || d > 130*time.Second {
		t.Fatalf("expected MAX RetryAfter (~120s) from X-RateLimit-Reset over Retry-After:30, got %q (%v)", upErr.RetryAfter, d)
	}

	// 402 and 400 credit error also parse Retry-After / reset headers.
	h402 := http.Header{}
	h402.Set("RateLimit-Reset", "600")
	up402 := normalizeUpstreamError(http.StatusPaymentRequired, []byte(`{"error":{"message":"insufficient credits"}}`), h402)
	if up402.RetryAfter != "600" {
		t.Fatalf("402 RateLimit-Reset: got %q, want 600", up402.RetryAfter)
	}
}

func TestAccountMatchesScopePlansRequiresActiveSubscription(t *testing.T) {
	acct := newAccount("main", "key-plan-scope", true, 0)
	scope := AccountScope{Mode: "plans", Plans: []string{"individual-pro"}}

	for _, status := range []string{"", "active", "trialing", "past_due"} {
		lookup := func(string) *QuotaSnapshot {
			return &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-pro", Status: status}}
		}
		if !AccountMatchesScope(acct, scope, lookup) {
			t.Fatalf("status=%q: expected account to match plan scope", status)
		}
	}
	for _, status := range []string{"canceled", "paused", "unpaid"} {
		lookup := func(string) *QuotaSnapshot {
			return &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-pro", Status: status}}
		}
		if AccountMatchesScope(acct, scope, lookup) {
			t.Fatalf("status=%q: inactive subscription must not match plan scope", status)
		}
	}
}
