package app

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFetchQuotaSnapshotHappyPathAndAdminProjection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/whoami":
			_, _ = fmt.Fprint(w, `{"user":{"userName":"alice"},"org":{"id":"org_123","name":"Acme Org"}}`)
		case "/v1/billing/credits":
			_, _ = fmt.Fprint(w, `{"credits":{"monthlyCredits":12.5,"purchasedCredits":3.25,"freeCredits":1.5,"belowThreshold":true,"creditThreshold":5},"windowLimits":{"limited":true,"exceeded":"weekly","fiveHour":{"used":4,"cap":10,"resetAt":1800000000000},"weekly":{"used":25,"cap":20,"resetAt":1800000000}}}`)
		case "/v1/billing/subscriptions":
			_, _ = fmt.Fprint(w, `{"data":{"planId":"individual-pro-v1","status":"active","currentPeriodStart":1764547200000,"currentPeriodEnd":1767225600000,"cancelAtPeriodEnd":true}}`)
		case "/v1/usage/summary":
			_, _ = fmt.Fprint(w, `{"data":{"totalCount":42,"totalCost":9.5,"averageCost":0.22,"successRate":0.98,"completedCount":40,"failedCount":2,"totalTokensIn":1000,"totalTokensOut":2000,"totalCredits":8.5,"periodBasis":"billing_period"}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	snap, err := fetchQuotaSnapshot(context.Background(), srv.Client(), srv.URL, "cc-key")
	if err != nil {
		t.Fatalf("fetchQuotaSnapshot: %v", err)
	}
	if snap.OrgID != "org_123" || snap.OrgName != "Acme Org" {
		t.Fatalf("org = (%q, %q), want (org_123, Acme Org)", snap.OrgID, snap.OrgName)
	}
	if snap.Plan == nil || snap.Plan.MonthlyCredits == nil || *snap.Plan.MonthlyCredits != 21 {
		t.Fatalf("derived allowance = %+v, want 21", snap.Plan)
	}

	view := snap.ToAdminView()
	if view == nil || view.OrgID != "org_123" || view.OrgName != "Acme Org" || view.Plan != "individual-pro-v1" {
		t.Fatalf("admin view = %+v", view)
	}
	if view.FiveHourPct == nil || *view.FiveHourPct != 40 {
		t.Fatalf("five_hour_pct = %v, want 40", view.FiveHourPct)
	}
	if view.WeeklyPct == nil || *view.WeeklyPct != 125 {
		t.Fatalf("weekly_pct = %v, want 125", view.WeeklyPct)
	}
	if view.TotalRemaining == nil || *view.TotalRemaining != 17.25 {
		t.Fatalf("total_remaining = %v, want 17.25", view.TotalRemaining)
	}
	if !view.LowBalance || view.Exceeded != "weekly" {
		t.Fatalf("flags = low_balance:%v exceeded:%q", view.LowBalance, view.Exceeded)
	}
}

func TestQuotaServicePreservesPreviousSnapshotOnErrorAndRespectsContext(t *testing.T) {
	var mu sync.Mutex
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		down := fail
		mu.Unlock()
		if down {
			http.Error(w, "down", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/v1/whoami":
			_, _ = fmt.Fprint(w, `{"org":{"id":"org_1"}}`)
		case "/v1/billing/credits":
			_, _ = fmt.Fprint(w, `{"credits":{"monthlyCredits":12.5}}`)
		case "/v1/billing/subscriptions":
			_, _ = fmt.Fprint(w, `{"data":{"planId":"individual-pro"}}`)
		case "/v1/usage/summary":
			_, _ = fmt.Fprint(w, `{"totalCredits":2.5}`)
		}
	}))
	defer srv.Close()

	rt, err := NewRuntime(RuntimeOptions{
		DataDir: t.TempDir(),
		InitialConfig: PersistedConfig{
			BaseURL:  srv.URL,
			Accounts: []AccountConfig{{Name: "main", APIKey: "cc-key", Enabled: boolPtr(true)}},
		},
	})
	if err != nil {
		t.Fatalf("NewRuntime: %v", err)
	}
	defer func() { _ = rt.Shutdown(context.Background()) }()

	acct := rt.Pool().Get(accountID("cc-key"))
	first := rt.Quotas().RefreshAccount(context.Background(), acct)
	if first == nil || first.MonthlyCredits == nil || *first.MonthlyCredits != 12.5 {
		t.Fatalf("first refresh = %+v", first)
	}

	mu.Lock()
	fail = true
	mu.Unlock()
	second := rt.Quotas().RefreshAccount(context.Background(), acct)
	if second == nil || second.LastError == "" || second.MonthlyCredits == nil || *second.MonthlyCredits != 12.5 {
		t.Fatalf("expected preserved credits + error on failure: %+v", second)
	}

	// Rejected key fails immediately on whoami without calling downstream endpoints.
	var paths []string
	rejSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path)
		http.Error(w, "denied", http.StatusForbidden)
	}))
	defer rejSrv.Close()
	_, err = fetchQuotaSnapshot(context.Background(), rejSrv.Client(), rejSrv.URL, "bad")
	if err == nil || !strings.Contains(err.Error(), "rejected") || len(paths) != 1 {
		t.Fatalf("rejected key behavior: err=%v paths=%v", err, paths)
	}
}

func TestQuotaSnapshotBlockedAtRespectsResetAtAndExceededWindows(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	future5h := now.Add(20 * time.Minute)
	futureWeekly := now.Add(2 * time.Hour)
	past := now.Add(-1 * time.Minute)

	// Active five-hour exceeded window returns true + ResetAt.
	snapActive := &QuotaSnapshot{
		FiveHour: &QuotaWindow{Exceeded: true, ResetAt: &future5h},
	}
	if blocked, resetAt := snapActive.BlockedAt(now); !blocked || !resetAt.Equal(future5h) {
		t.Fatalf("active five_hour: got (%v, %v), want (true, %v)", blocked, resetAt, future5h)
	}

	// Expired five-hour window (even with stale Exceeded/Limited flags) auto-unblocks after ResetAt.
	snapExpired := &QuotaSnapshot{
		Limited:  true,
		Exceeded: "five_hour",
		FiveHour: &QuotaWindow{Exceeded: true, ResetAt: &past},
	}
	if blocked, resetAt := snapExpired.BlockedAt(now); blocked || !resetAt.IsZero() {
		t.Fatalf("expired five_hour: got (%v, %v), want (false, zero)", blocked, resetAt)
	}

	// windowLimits.limited=true alone must NOT block: CommandCode sets it for
	// window-limited plans even when no usage window is exceeded.
	freshChecked := now
	snapLimited := &QuotaSnapshot{Limited: true, LastChecked: &freshChecked}
	if blocked, resetAt := snapLimited.BlockedAt(now); blocked || !resetAt.IsZero() {
		t.Fatalf("standalone limited: got (%v, %v), want (false, zero)", blocked, resetAt)
	}

	// Advisory BelowThreshold alone does not block (handled separately via PauseBelowCredits).
	snapLow := &QuotaSnapshot{BelowThreshold: true}
	if blocked, _ := snapLow.BlockedAt(now); blocked {
		t.Fatalf("advisory below_threshold alone should not hard-block")
	}

	// Multiple exceeded windows return latest ResetAt so account stays blocked until all clear.
	snapBoth := &QuotaSnapshot{
		FiveHour: &QuotaWindow{Exceeded: true, ResetAt: &future5h},
		Weekly:   &QuotaWindow{Exceeded: true, ResetAt: &futureWeekly},
	}
	if blocked, resetAt := snapBoth.BlockedAt(now); !blocked || !resetAt.Equal(futureWeekly) {
		t.Fatalf("multiple exceeded windows: got (%v, %v), want (true, %v)", blocked, resetAt, futureWeekly)
	}
}

func TestFetchQuotaSnapshotShortCircuitsOnUpgradeRequired(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusUpgradeRequired)
		_, _ = fmt.Fprint(w, `{"error":{"code":"upgrade_required","message":"CLI version too old","minVersion":"1.97.0"}}`)
	}))
	defer srv.Close()

	_, err := fetchQuotaSnapshot(context.Background(), srv.Client(), srv.URL, "cc-key")
	if err == nil {
		t.Fatal("expected error on 426 upgrade_required")
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1 (should short-circuit without calling billing endpoints)", hits.Load())
	}
	var upErr *upstreamAPIError
	if !errors.As(err, &upErr) || upErr.Code != "upgrade_required" || upErr.MinVersion != "1.97.0" {
		t.Fatalf("err = %v, want *upstreamAPIError with upgrade_required and minVersion=1.97.0", err)
	}
	if strings.Contains(strings.ToLower(err.Error()), "api key rejected") {
		t.Fatalf("426 upgrade_required must not be reported as API key rejected: %v", err)
	}
}

func TestQuotaSnapshotActivePlanIDAndMoatMembership(t *testing.T) {
	cases := []struct {
		name           string
		snap           *QuotaSnapshot
		wantPlanID     string
		wantMembership string
	}{
		{"nil snapshot", nil, "", "none"},
		{"no moat no plan", &QuotaSnapshot{}, "", "none"},
		{"active plan without moat", &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-pro", Status: "active"}}, "individual-pro", "none"},
		{"empty status fallback plan", &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-go"}}, "individual-go", "none"},
		{"trialing plan with moat", &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-pro", Status: "trialing"}, Moat: &QuotaMoat{Interval: "month"}}, "individual-pro", "with-plan"},
		{"past_due plan with moat", &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-goat", Status: "past_due"}, Moat: &QuotaMoat{Interval: "year"}}, "individual-goat", "with-plan"},
		{"moat only no plan", &QuotaSnapshot{Moat: &QuotaMoat{Interval: "month"}}, "", "moat-only"},
		{"moat with canceled plan", &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-pro", Status: "canceled"}, Moat: &QuotaMoat{Interval: "month"}}, "", "moat-only"},
		{"paused plan without moat", &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-go", Status: "paused"}}, "", "none"},
		{"unpaid plan without moat", &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-pro", Status: "unpaid"}}, "", "none"},
	}
	for _, tc := range cases {
		if got := tc.snap.ActivePlanID(); got != tc.wantPlanID {
			t.Fatalf("%s: ActivePlanID() = %q, want %q", tc.name, got, tc.wantPlanID)
		}
		if got := tc.snap.MoatMembership(); got != tc.wantMembership {
			t.Fatalf("%s: MoatMembership() = %q, want %q", tc.name, got, tc.wantMembership)
		}
	}
}

func TestQuotaAdminViewDeepCopiesUsageAndMoat(t *testing.T) {
	avg := 0.25
	periodEnd := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	snap := &QuotaSnapshot{
		MonthlyCredits: floatPtr(12),
		Usage: &QuotaUsage{
			TotalCount:     10,
			AverageCost:    &avg,
			TotalTokensIn:  100,
			TotalTokensOut: 200,
			TotalCredits:   3.5,
		},
		Moat: &QuotaMoat{
			Interval:         "month",
			CurrentPeriodEnd: &periodEnd,
			SavingsTotalUsd:  4.5,
			Discounts: []QuotaMoatDiscount{
				{ModelID: "claude-sonnet-4-6", PercentOff: 20},
			},
		},
	}

	view := snap.ToAdminView()
	if view == nil || view.Usage == nil || view.Moat == nil {
		t.Fatalf("ToAdminView() = %+v, want usage and moat projections", view)
	}

	view.Usage.TotalCount = 999
	view.Usage.TotalTokensIn = 999
	view.Usage.TotalCredits = 999
	*view.Usage.AverageCost = 999
	view.Moat.SavingsTotalUsd = 999
	view.Moat.Interval = "year"
	*view.Moat.CurrentPeriodEnd = periodEnd.Add(48 * time.Hour)
	view.Moat.Discounts[0].ModelID = "mutated"
	view.Moat.Discounts[0].PercentOff = 99
	view.Moat.Discounts = append(view.Moat.Discounts, QuotaMoatDiscount{ModelID: "extra", PercentOff: 50})

	if snap.Usage.TotalCount != 10 || snap.Usage.TotalTokensIn != 100 || snap.Usage.TotalCredits != 3.5 {
		t.Fatalf("stored usage mutated through admin view: %+v", snap.Usage)
	}
	if snap.Usage.AverageCost == nil || *snap.Usage.AverageCost != 0.25 {
		t.Fatalf("stored usage.AverageCost mutated: %v", snap.Usage.AverageCost)
	}
	if snap.Moat.SavingsTotalUsd != 4.5 || snap.Moat.Interval != "month" {
		t.Fatalf("stored moat mutated: %+v", snap.Moat)
	}
	if snap.Moat.CurrentPeriodEnd == nil || !snap.Moat.CurrentPeriodEnd.Equal(periodEnd) {
		t.Fatalf("stored moat.CurrentPeriodEnd mutated: %v", snap.Moat.CurrentPeriodEnd)
	}
	if len(snap.Moat.Discounts) != 1 || snap.Moat.Discounts[0].ModelID != "claude-sonnet-4-6" || snap.Moat.Discounts[0].PercentOff != 20 {
		t.Fatalf("stored moat.Discounts mutated: %+v", snap.Moat.Discounts)
	}
}

func TestAllowancesCatalog20261228(t *testing.T) {
	initAllowances()
	if allowanceSourceDate != "2026-12-28" {
		t.Fatalf("allowance source date = %q, want 2026-12-28", allowanceSourceDate)
	}

	savant, ok := allowanceFor("subq-savant-1.5")
	if !ok {
		t.Fatal("subq-savant-1.5 missing from 2026-12-28 allowances catalog")
	}
	if savant.Go != 6 || savant.Goat != 30 || savant.Pro != 40 {
		t.Fatalf("subq-savant-1.5 allowances = go:%v goat:%v pro:%v, want go:6 goat:30 pro:40", savant.Go, savant.Goat, savant.Pro)
	}

	opus, ok := allowanceFor("claude-opus-5-6")
	if !ok {
		t.Fatal("claude-opus-5-6 missing from 2026-12-28 allowances catalog")
	}
	if opus.Name != "Claude Opus 5.6" || opus.Category != "premium" {
		t.Fatalf("claude-opus-5-6 entry = %+v, want Claude Opus 5.6 premium", opus)
	}
}
