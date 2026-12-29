package app

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func setTestUsageNow(t *testing.T, ts time.Time) {
	t.Helper()
	prev := usageNow
	usageNow = func() time.Time { return ts }
	t.Cleanup(func() { usageNow = prev })
}

func makePeriodQuota(start, end time.Time, usage *QuotaUsage) *QuotaSnapshot {
	snap := &QuotaSnapshot{
		Plan: &QuotaPlan{
			PlanID: "individual-pro",
		},
		Usage: usage,
	}
	if !start.IsZero() {
		s := start.UTC()
		snap.Plan.CurrentPeriodStart = &s
	}
	if !end.IsZero() {
		e := end.UTC()
		snap.Plan.CurrentPeriodEnd = &e
	}
	return snap
}

func TestAccountCyclesRecordsAnchoredAndAllTime(t *testing.T) {
	t0 := time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC)
	t1 := t0.Add(2 * time.Hour)
	now := t0
	prevNow := usageNow
	usageNow = func() time.Time { return now }
	t.Cleanup(func() { usageNow = prevNow })

	pStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pEnd := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	u := &UsageTracker{}
	u.SetQuota("a1", makePeriodQuota(pStart, pEnd, nil))
	u.Recorder("a1", "k1").Record(100, 200, 30, 40)

	now = t1
	u.Recorder("a1", "k1").Record(50, 60, 10, 0)

	allTime := u.AccountUsage("a1")
	if allTime.Requests != 2 || allTime.PromptTokens != 150 || allTime.CompletionTokens != 260 || allTime.CacheReadTokens != 40 || allTime.CacheWriteTokens != 40 {
		t.Fatalf("unexpected all-time usage: %+v", allTime)
	}

	cyc := u.AccountCycles("a1")
	if cyc == nil || cyc.Current == nil {
		t.Fatalf("expected current cycle, got %+v", cyc)
	}
	if cyc.Current.PeriodStart == nil || !cyc.Current.PeriodStart.Equal(pStart) {
		t.Fatalf("period start = %v, want %v", cyc.Current.PeriodStart, pStart)
	}
	if cyc.Current.PeriodEnd == nil || !cyc.Current.PeriodEnd.Equal(pEnd) {
		t.Fatalf("period end = %v, want %v", cyc.Current.PeriodEnd, pEnd)
	}
	if cyc.Current.Requests != 2 || cyc.Current.PromptTokens != 150 || cyc.Current.CompletionTokens != 260 || cyc.Current.CacheReadTokens != 40 || cyc.Current.CacheWriteTokens != 40 {
		t.Fatalf("unexpected current cycle counters: %+v", cyc.Current.UsageSnapshotEntry)
	}
	if cyc.Current.FirstRecordedAt == nil || !cyc.Current.FirstRecordedAt.Equal(t0) {
		t.Fatalf("first_recorded_at = %v, want %v", cyc.Current.FirstRecordedAt, t0)
	}
	if cyc.Current.LastRecordedAt == nil || !cyc.Current.LastRecordedAt.Equal(t1) {
		t.Fatalf("last_recorded_at = %v, want %v", cyc.Current.LastRecordedAt, t1)
	}
	if len(cyc.History) != 0 {
		t.Fatalf("expected empty history, got %d", len(cyc.History))
	}
}

func TestAccountCyclesAdoptsPendingRequestsAfterFirstQuotaSync(t *testing.T) {
	pStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pEnd := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	setTestUsageNow(t, time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC))

	u := &UsageTracker{}
	u.Recorder("a1", "").Record(10, 20, 5, 1)

	cyc := u.AccountCycles("a1")
	if cyc == nil || cyc.Current == nil || cyc.Current.PeriodStart != nil || cyc.Current.PeriodEnd != nil {
		t.Fatalf("expected unanchored current cycle before sync, got %+v", cyc)
	}

	u.SetQuota("a1", makePeriodQuota(pStart, pEnd, nil))
	cyc = u.AccountCycles("a1")
	if cyc == nil || cyc.Current == nil {
		t.Fatalf("expected anchored current cycle after sync, got %+v", cyc)
	}
	if cyc.Current.PeriodStart == nil || !cyc.Current.PeriodStart.Equal(pStart) {
		t.Fatalf("period start = %v, want %v", cyc.Current.PeriodStart, pStart)
	}
	if cyc.Current.Requests != 1 || cyc.Current.PromptTokens != 10 || cyc.Current.CompletionTokens != 20 {
		t.Fatalf("expected pending usage to be adopted, got %+v", cyc.Current.UsageSnapshotEntry)
	}
	if len(cyc.History) != 0 {
		t.Fatalf("expected no history after adopting in-period pending usage, got %+v", cyc.History)
	}
}

func TestAccountCyclesArchivesStaleUnanchoredBeforeNewPeriod(t *testing.T) {
	oldTime := time.Date(2026, 11, 15, 8, 0, 0, 0, time.UTC)
	setTestUsageNow(t, oldTime)

	u := &UsageTracker{}
	u.Recorder("a1", "").Record(120, 240, 10, 0)

	pStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	pEnd := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	u.SetQuota("a1", makePeriodQuota(pStart, pEnd, nil))

	cyc := u.AccountCycles("a1")
	if cyc == nil || cyc.Current == nil {
		t.Fatalf("expected current cycle, got %+v", cyc)
	}
	if cyc.Current.Requests != 0 {
		t.Fatalf("expected fresh current cycle with 0 requests, got %d", cyc.Current.Requests)
	}
	if cyc.Current.PeriodStart == nil || !cyc.Current.PeriodStart.Equal(pStart) {
		t.Fatalf("current period start = %v, want %v", cyc.Current.PeriodStart, pStart)
	}
	if len(cyc.History) != 1 {
		t.Fatalf("expected 1 archived unanchored cycle, got %d", len(cyc.History))
	}
	if cyc.History[0].PeriodStart != nil || cyc.History[0].Requests != 1 || cyc.History[0].PromptTokens != 120 {
		t.Fatalf("unexpected archived unanchored cycle: %+v", cyc.History[0])
	}
}

func TestAccountCyclesRolloverArchivesWithUpstreamSnapshot(t *testing.T) {
	octStart := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	novStart := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	decStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	janStart := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	setTestUsageNow(t, time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC))

	u := &UsageTracker{}
	avg := 0.25
	octUpstream := &QuotaUsage{
		TotalCount:     15,
		TotalCost:      3.75,
		AverageCost:    &avg,
		TotalTokensIn:  5000,
		TotalTokensOut: 2500,
		TotalCredits:   3.2,
	}
	u.SetQuota("a1", makePeriodQuota(octStart, novStart, octUpstream))
	u.Recorder("a1", "").Record(1000, 500, 200, 50)

	u.SetQuota("a1", makePeriodQuota(novStart, decStart, nil))
	avg = 999

	u.SetQuota("a1", makePeriodQuota(decStart, janStart, nil))
	u.Recorder("a1", "").Record(40, 60, 0, 0)

	u.SetQuota("a1", makePeriodQuota(janStart, janStart.AddDate(0, 1, 0), nil))

	cyc := u.AccountCycles("a1")
	if cyc == nil || cyc.Current == nil {
		t.Fatalf("expected current cycle, got %+v", cyc)
	}
	if cyc.Current.Requests != 0 || !cyc.Current.PeriodStart.Equal(janStart) {
		t.Fatalf("unexpected current cycle: %+v", cyc.Current)
	}
	if len(cyc.History) != 2 {
		t.Fatalf("expected 2 non-empty history cycles (empty Nov skipped), got %d: %+v", len(cyc.History), cyc.History)
	}
	if !cyc.History[0].PeriodStart.Equal(decStart) || cyc.History[0].Requests != 1 || cyc.History[0].Upstream != nil {
		t.Fatalf("unexpected history[0] (Dec): %+v", cyc.History[0])
	}
	if !cyc.History[1].PeriodStart.Equal(octStart) || cyc.History[1].PromptTokens != 1000 || cyc.History[1].Upstream == nil {
		t.Fatalf("unexpected history[1] (Oct): %+v", cyc.History[1])
	}
	if cyc.History[1].Upstream.TotalTokensIn != 5000 || cyc.History[1].Upstream.TotalTokensOut != 2500 || cyc.History[1].Upstream.TotalCredits != 3.2 {
		t.Fatalf("unexpected archived upstream usage: %+v", cyc.History[1].Upstream)
	}
	if cyc.History[1].Upstream.AverageCost == nil || *cyc.History[1].Upstream.AverageCost != 0.25 {
		t.Fatalf("expected deep-copied AverageCost 0.25, got %v", cyc.History[1].Upstream.AverageCost)
	}
}

func TestAccountCyclesPartialFailureAndStalePeriodDoNotClobber(t *testing.T) {
	novStart := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	decStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	janStart := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	setTestUsageNow(t, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))

	u := &UsageTracker{}
	u.SetQuota("a1", makePeriodQuota(decStart, janStart, &QuotaUsage{TotalCount: 5, TotalTokensIn: 50}))
	u.Recorder("a1", "").Record(20, 30, 4, 2)

	u.SetQuota("a1", &QuotaSnapshot{MonthlyCredits: floatPtr(12.5)})
	u.SetQuota("a1", cloneForQuotaError(u.Quota("a1"), "timeout", time.Now()))
	u.SetQuota("a1", makePeriodQuota(novStart, decStart, &QuotaUsage{TotalCount: 99}))

	cyc := u.AccountCycles("a1")
	if cyc == nil || cyc.Current == nil {
		t.Fatalf("expected current cycle to survive, got %+v", cyc)
	}
	if !cyc.Current.PeriodStart.Equal(decStart) || cyc.Current.Requests != 1 || cyc.Current.PromptTokens != 20 {
		t.Fatalf("current cycle was clobbered: %+v", cyc.Current)
	}
	if len(cyc.History) != 0 {
		t.Fatalf("expected no history created on partial failure / stale rollback, got %+v", cyc.History)
	}
}

func TestAccountCyclesMoveAccountKeyRotationAndReplacement(t *testing.T) {
	decStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	janStart := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	novStart := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	setTestUsageNow(t, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))

	u := &UsageTracker{}
	u.SetQuota("old", makePeriodQuota(decStart, janStart, &QuotaUsage{TotalTokensIn: 100, TotalTokensOut: 200}))
	u.Recorder("old", "").Record(10, 20, 3, 4)

	u.MoveAccount("old", "new")
	u.DropQuota("old")
	u.SetQuota("new", makePeriodQuota(decStart, janStart, nil))
	u.Recorder("new", "").Record(5, 6, 1, 0)

	cyc := u.AccountCycles("new")
	if cyc == nil || cyc.Current == nil {
		t.Fatalf("expected migrated cycle, got %+v", cyc)
	}
	if cyc.Current.Requests != 2 || cyc.Current.PromptTokens != 15 || cyc.Current.CompletionTokens != 26 {
		t.Fatalf("expected same-period continuation after key rotation, got %+v", cyc.Current)
	}
	if len(cyc.History) != 0 {
		t.Fatalf("expected no spurious archive on same period, got %+v", cyc.History)
	}

	u.MoveAccount("new", "other")
	u.DropQuota("new")
	u.SetQuota("other", makePeriodQuota(novStart, decStart, nil))

	cyc = u.AccountCycles("other")
	if cyc == nil || cyc.Current == nil || !cyc.Current.PeriodStart.Equal(novStart) || cyc.Current.Requests != 0 {
		t.Fatalf("expected switch to new credential's earlier period, got %+v", cyc)
	}
	if len(cyc.History) != 1 || !cyc.History[0].PeriodStart.Equal(decStart) || cyc.History[0].Requests != 2 {
		t.Fatalf("expected old period archived on replacement, got %+v", cyc.History)
	}

	u.DropAccount("other")
	if got := u.AccountCycles("other"); got != nil {
		t.Fatalf("expected nil cycles after DropAccount, got %+v", got)
	}
}

func TestAccountCyclesPersistenceUpgradeAndPrivacy(t *testing.T) {
	dataDir := t.TempDir()
	rt, err := NewRuntime(RuntimeOptions{DataDir: dataDir})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()
	usage := rt.Usage()

	decStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	janStart := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	febStart := time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC)
	setTestUsageNow(t, time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC))

	acct, err := rt.Pool().Add("main", "sk-test-cycle-1", true)
	if err != nil {
		t.Fatal(err)
	}
	usage.SetQuota(acct.ID, makePeriodQuota(decStart, janStart, &QuotaUsage{TotalCount: 9, TotalTokensIn: 500, TotalTokensOut: 300, TotalCredits: 2.5}))
	usage.Recorder(acct.ID, "").Record(100, 200, 50, 10)
	usage.SetQuota(acct.ID, makePeriodQuota(janStart, febStart, &QuotaUsage{TotalCount: 2, TotalTokensIn: 40, TotalTokensOut: 60, TotalCredits: 0.4}))
	usage.Recorder(acct.ID, "").Record(11, 22, 3, 4)

	if err := usage.Save(); err != nil {
		t.Fatalf("save usage: %v", err)
	}

	reloaded := LoadUsage(filepath.Join(dataDir, "usage.json"))
	cyc := reloaded.AccountCycles(acct.ID)
	if cyc == nil || cyc.Current == nil || cyc.Current.Requests != 1 || cyc.Current.PromptTokens != 11 {
		t.Fatalf("unexpected reloaded current cycle: %+v", cyc)
	}
	if len(cyc.History) != 1 || cyc.History[0].PromptTokens != 100 || cyc.History[0].Upstream == nil || cyc.History[0].Upstream.TotalTokensIn != 500 {
		t.Fatalf("unexpected reloaded history: %+v", cyc.History)
	}

	pubJSON, err := json.Marshal(reloaded.Snapshot())
	if err != nil {
		t.Fatal(err)
	}
	var pubMap map[string]any
	if err := json.Unmarshal(pubJSON, &pubMap); err != nil {
		t.Fatal(err)
	}
	if _, exists := pubMap["account_cycles"]; exists {
		t.Fatalf("public UsageSnapshot leaked account_cycles: %s", pubJSON)
	}
	if _, exists := pubMap["billing_cycles"]; exists {
		t.Fatalf("public UsageSnapshot leaked billing_cycles: %s", pubJSON)
	}

	srv := httptest.NewServer(rt.AdminHandler(AdminCallbacks{}))
	defer srv.Close()
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get(srv.URL + "/accounts")
	if err != nil {
		t.Fatalf("GET /accounts: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /accounts status %d", resp.StatusCode)
	}
	var body map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode accounts: %v", err)
	}
	accounts, _ := body["accounts"].([]any)
	if len(accounts) != 1 {
		t.Fatalf("expected 1 account, got %d", len(accounts))
	}
	row := accounts[0].(map[string]any)
	bc, ok := row["billing_cycles"].(map[string]any)
	if !ok {
		t.Fatalf("expected billing_cycles in admin account response, got %+v", row)
	}
	cur, ok := bc["current"].(map[string]any)
	if !ok || cur["requests"].(float64) != 1 {
		t.Fatalf("unexpected billing_cycles.current: %+v", bc["current"])
	}
	hist, ok := bc["history"].([]any)
	if !ok || len(hist) != 1 {
		t.Fatalf("unexpected billing_cycles.history: %+v", bc["history"])
	}
	quota, ok := row["quota"].(map[string]any)
	if !ok {
		t.Fatalf("expected quota view in admin account response, got %+v", row)
	}
	upstreamUsage, ok := quota["usage"].(map[string]any)
	if !ok || upstreamUsage["total_tokens_in"].(float64) != 40 || upstreamUsage["total_credits"].(float64) != 0.4 {
		t.Fatalf("unexpected quota.usage projection: %+v", quota["usage"])
	}

	legacyPath := filepath.Join(t.TempDir(), "legacy-usage.json")
	legacyData := `{
		"total_requests": 50,
		"prompt_tokens": 5000,
		"completion_tokens": 6000,
		"accounts": {"legacy-1": {"requests": 50, "prompt_tokens": 5000, "completion_tokens": 6000}},
		"quotas": {"legacy-1": {"plan": {"plan_id": "individual-pro", "current_period_start": "2026-12-01T00:00:00Z", "current_period_end": "2027-01-01T00:00:00Z"}}}
	}`
	if err := os.WriteFile(legacyPath, []byte(legacyData), 0644); err != nil {
		t.Fatal(err)
	}

	upgraded := LoadUsage(legacyPath)
	if got := upgraded.AccountUsage("legacy-1"); got.Requests != 50 {
		t.Fatalf("expected all-time usage preserved, got %+v", got)
	}
	upCyc := upgraded.AccountCycles("legacy-1")
	if upCyc == nil || upCyc.Current == nil {
		t.Fatalf("expected seeded current cycle for legacy file, got %+v", upCyc)
	}
	if !upCyc.Current.PeriodStart.Equal(decStart) || !upCyc.Current.PeriodEnd.Equal(janStart) {
		t.Fatalf("unexpected seeded period: %+v", upCyc.Current)
	}
	if upCyc.Current.Requests != 0 || upCyc.Current.PromptTokens != 0 {
		t.Fatalf("legacy upgrade must not copy all-time totals into current cycle, got %+v", upCyc.Current)
	}
}

func TestAccountCyclesHistoryCapAndConcurrency(t *testing.T) {
	u := &UsageTracker{filePath: filepath.Join(t.TempDir(), "usage.json")}
	base := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	totalCycles := maxAccountCycleHistory + 5
	for i := 0; i < totalCycles; i++ {
		s := base.AddDate(0, i, 0)
		e := s.AddDate(0, 1, 0)
		u.SetQuota("cap", makePeriodQuota(s, e, nil))
		u.Recorder("cap", "").Record(i+1, 1, 0, 0)
	}
	u.SetQuota("cap", makePeriodQuota(base.AddDate(0, totalCycles, 0), base.AddDate(0, totalCycles+1, 0), nil))

	cyc := u.AccountCycles("cap")
	if cyc == nil || len(cyc.History) != maxAccountCycleHistory {
		t.Fatalf("expected history capped at %d, got %+v", maxAccountCycleHistory, cyc)
	}
	wantNewestStart := base.AddDate(0, totalCycles-1, 0)
	if !cyc.History[0].PeriodStart.Equal(wantNewestStart) {
		t.Fatalf("newest history start = %v, want %v", cyc.History[0].PeriodStart, wantNewestStart)
	}
	wantOldestStart := base.AddDate(0, totalCycles-maxAccountCycleHistory, 0)
	if !cyc.History[len(cyc.History)-1].PeriodStart.Equal(wantOldestStart) {
		t.Fatalf("oldest kept history start = %v, want %v", cyc.History[len(cyc.History)-1].PeriodStart, wantOldestStart)
	}

	var wg sync.WaitGroup
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for g := 0; g < 8; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			rec := u.Recorder("race", "k")
			for i := 0; i < 40; i++ {
				rec.Record(1, 2, 0, 0)
				if i%10 == 0 {
					s := start.AddDate(0, i/10, 0)
					u.SetQuota("race", makePeriodQuota(s, s.AddDate(0, 1, 0), &QuotaUsage{TotalCount: int64(i + id)}))
				}
				_ = u.AccountCycles("race")
				if i%20 == 0 {
					_ = u.Save()
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestMoveAccountMergesExistingCyclesWithoutLoss(t *testing.T) {
	octStart := time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	novStart := time.Date(2026, 11, 1, 0, 0, 0, 0, time.UTC)
	decStart := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	janStart := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)

	now := time.Date(2026, 10, 15, 0, 0, 0, 0, time.UTC)
	prevNow := usageNow
	usageNow = func() time.Time { return now }
	t.Cleanup(func() { usageNow = prevNow })

	u := &UsageTracker{}
	u.SetQuota("old", makePeriodQuota(octStart, novStart, &QuotaUsage{TotalCount: 3, TotalTokensIn: 10}))
	u.Recorder("old", "").Record(100, 10, 0, 0)
	now = time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	u.SetQuota("old", makePeriodQuota(novStart, decStart, nil))
	u.Recorder("old", "").Record(200, 20, 0, 0)
	now = time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)
	u.SetQuota("old", makePeriodQuota(decStart, janStart, nil))
	u.Recorder("old", "").Record(300, 30, 0, 0)

	now = time.Date(2026, 11, 6, 0, 0, 0, 0, time.UTC)
	u.SetQuota("new", makePeriodQuota(novStart, decStart, nil))
	u.Recorder("new", "").Record(40, 4, 0, 0)
	now = time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)
	u.SetQuota("new", makePeriodQuota(decStart, janStart, nil))
	u.Recorder("new", "").Record(50, 5, 0, 0)

	u.MoveAccount("old", "new")
	if got := u.AccountCycles("old"); got != nil {
		t.Fatalf("old account cycles should be removed after MoveAccount, got %+v", got)
	}

	cyc := u.AccountCycles("new")
	if cyc == nil || cyc.Current == nil {
		t.Fatalf("expected merged current cycle, got %+v", cyc)
	}
	if !cyc.Current.PeriodStart.Equal(decStart) || cyc.Current.Requests != 2 || cyc.Current.PromptTokens != 350 || cyc.Current.CompletionTokens != 35 {
		t.Fatalf("merged current cycle = %+v, want Dec with 2 requests / 350 prompt / 35 completion", cyc.Current)
	}
	if cyc.Current.FirstRecordedAt == nil || !cyc.Current.FirstRecordedAt.Equal(time.Date(2026, 12, 5, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("current first_recorded_at = %v, want earlier Dec 5 time", cyc.Current.FirstRecordedAt)
	}
	if cyc.Current.LastRecordedAt == nil || !cyc.Current.LastRecordedAt.Equal(time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC)) {
		t.Fatalf("current last_recorded_at = %v, want later Dec 6 time", cyc.Current.LastRecordedAt)
	}
	if len(cyc.History) != 2 {
		t.Fatalf("expected 2 merged history cycles (Nov, Oct), got %d: %+v", len(cyc.History), cyc.History)
	}
	nov := cyc.History[0]
	if !nov.PeriodStart.Equal(novStart) || nov.Requests != 2 || nov.PromptTokens != 240 || nov.CompletionTokens != 24 {
		t.Fatalf("merged Nov history = %+v, want 2 requests / 240 prompt / 24 completion", nov)
	}
	oct := cyc.History[1]
	if !oct.PeriodStart.Equal(octStart) || oct.Requests != 1 || oct.PromptTokens != 100 || oct.CompletionTokens != 10 {
		t.Fatalf("preserved Oct history = %+v", oct)
	}
	if oct.Upstream == nil || oct.Upstream.TotalTokensIn != 10 || oct.Upstream.TotalCount != 3 {
		t.Fatalf("preserved Oct upstream summary = %+v", oct.Upstream)
	}
}

func TestAccountCyclesRecordedThroughResponsesAndMessages(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/generate" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"text-delta\",\"delta\":\"ok\"}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"type\":\"finish\",\"finishReason\":\"stop\",\"totalUsage\":{\"inputTokens\":11,\"outputTokens\":7,\"inputTokenDetails\":{\"cacheReadTokens\":3,\"cacheWriteTokens\":2}}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer upstream.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:       upstream.URL,
			Accounts:      []AccountConfig{{Name: "main", APIKey: "cc_cycle_rec_key", Enabled: boolPtr(true)}},
			ExcludeModels: []string{},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	acct := rt.Pool().Get(accountID("cc_cycle_rec_key"))
	if acct == nil {
		t.Fatal("account missing from pool")
	}

	rec := httptest.NewRecorder()
	rt.HandleResponses(rec, httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(`{"model":"ok-model","input":"hi"}`)), AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/responses status = %d, body = %s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	rt.HandleAnthropicMessages(rec, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"ok-model","max_tokens":32,"messages":[{"role":"user","content":"hi"}]}`)), AccountScope{})
	if rec.Code != http.StatusOK {
		t.Fatalf("/v1/messages status = %d, body = %s", rec.Code, rec.Body.String())
	}

	cyc := rt.Usage().AccountCycles(acct.ID)
	if cyc == nil || cyc.Current == nil {
		t.Fatalf("expected account cycle after protocol calls, got %+v", cyc)
	}
	cur := cyc.Current
	if cur.Requests != 2 || cur.PromptTokens != 22 || cur.CompletionTokens != 14 || cur.CacheReadTokens != 6 || cur.CacheWriteTokens != 4 {
		t.Fatalf("cycle counters = %+v, want requests=2 prompt=22 completion=14 cacheRead=6 cacheWrite=4", cur.UsageSnapshotEntry)
	}
}
