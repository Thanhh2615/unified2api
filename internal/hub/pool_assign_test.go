package hub

import (
	"errors"
	"testing"
)

func TestPlanProxyAssignments_OneToOne_KeepsExcess(t *testing.T) {
	targets := []ProxyAssignTarget{
		{ProviderID: "gemini", AccountID: "acc-1", AccountName: "Acc 1"},
		{ProviderID: "gemini", AccountID: "acc-2", AccountName: "Acc 2"},
		{ProviderID: "gemini", AccountID: "acc-3", AccountName: "Acc 3"},
	}
	proxies := []ProxyAssignCandidate{
		{ID: "px-1", Name: "Proxy 1", Enabled: true, CurrentLoad: 0},
		{ID: "px-2", Name: "Proxy 2", Enabled: true, CurrentLoad: 0},
	}

	plan, err := PlanProxyAssignments(targets, proxies, ProxyAssignOptions{
		Mode:           ProxyAssignModeOneToOne,
		OnlyUnassigned: true,
		SkipUnhealthy:  true,
	})
	if err != nil {
		t.Fatalf("PlanProxyAssignments returned unexpected error: %v", err)
	}
	if plan.PlannedCount != 2 || plan.SkippedCount != 1 {
		t.Fatalf("got planned=%d skipped=%d, want planned=2 skipped=1", plan.PlannedCount, plan.SkippedCount)
	}
	if len(plan.Items) != 3 {
		t.Fatalf("got %d items, want 3", len(plan.Items))
	}
	if plan.Items[0].NewProxyID != "px-1" || plan.Items[0].Status != ProxyAssignStatusPlanned {
		t.Errorf("item[0] = %+v, want px-1 planned", plan.Items[0])
	}
	if plan.Items[1].NewProxyID != "px-2" || plan.Items[1].Status != ProxyAssignStatusPlanned {
		t.Errorf("item[1] = %+v, want px-2 planned", plan.Items[1])
	}
	if plan.Items[2].Status != ProxyAssignStatusSkipped || plan.Items[2].Reason != "no_proxy_left" || plan.Items[2].NewProxyID != "" {
		t.Errorf("item[2] = %+v, want skipped with reason no_proxy_left and empty NewProxyID", plan.Items[2])
	}
}

func TestPlanProxyAssignments_OneToOne_PrefersEmptyProxies(t *testing.T) {
	targets := []ProxyAssignTarget{
		{ProviderID: "claude", AccountID: "acc-1"},
		{ProviderID: "claude", AccountID: "acc-2"},
	}
	proxies := []ProxyAssignCandidate{
		{ID: "px-busy-1", Name: "Busy 1", Enabled: true, CurrentLoad: 3},
		{ID: "px-empty-1", Name: "Empty 1", Enabled: true, CurrentLoad: 0},
		{ID: "px-busy-2", Name: "Busy 2", Enabled: true, CurrentLoad: 1},
		{ID: "px-empty-2", Name: "Empty 2", Enabled: true, CurrentLoad: 0},
	}

	plan, err := PlanProxyAssignments(targets, proxies, ProxyAssignOptions{
		Mode:          ProxyAssignModeOneToOne,
		SkipUnhealthy: true,
	})
	if err != nil {
		t.Fatalf("PlanProxyAssignments returned unexpected error: %v", err)
	}
	if plan.PlannedCount != 2 || plan.SkippedCount != 0 {
		t.Fatalf("got planned=%d skipped=%d, want planned=2 skipped=0", plan.PlannedCount, plan.SkippedCount)
	}
	if plan.Items[0].NewProxyID != "px-empty-1" {
		t.Errorf("item[0].NewProxyID = %q, want %q", plan.Items[0].NewProxyID, "px-empty-1")
	}
	if plan.Items[1].NewProxyID != "px-empty-2" {
		t.Errorf("item[1].NewProxyID = %q, want %q", plan.Items[1].NewProxyID, "px-empty-2")
	}
}

func TestPlanProxyAssignments_Balanced_LeastLoaded(t *testing.T) {
	targets := []ProxyAssignTarget{
		{ProviderID: "nvidia-nim", AccountID: "acc-1"},
		{ProviderID: "nvidia-nim", AccountID: "acc-2"},
		{ProviderID: "nvidia-nim", AccountID: "acc-3"},
		{ProviderID: "nvidia-nim", AccountID: "acc-4"},
	}
	proxies := []ProxyAssignCandidate{
		{ID: "px-a", Name: "Proxy A", Enabled: true, CurrentLoad: 2},
		{ID: "px-b", Name: "Proxy B", Enabled: true, CurrentLoad: 1},
		{ID: "px-c", Name: "Proxy C", Enabled: true, CurrentLoad: 1},
	}

	plan, err := PlanProxyAssignments(targets, proxies, ProxyAssignOptions{
		Mode:          ProxyAssignModeBalanced,
		SkipUnhealthy: true,
	})
	if err != nil {
		t.Fatalf("PlanProxyAssignments returned unexpected error: %v", err)
	}
	// Initial loads: px-a=2, px-b=1, px-c=1
	// 1st target -> px-b (1->2, tie-break input order before px-c)
	// 2nd target -> px-c (1->2)
	// 3rd target -> px-a (2->3, tie-break input order before px-b, px-c)
	// 4th target -> px-b (2->3, tie-break input order before px-c)
	want := []string{"px-b", "px-c", "px-a", "px-b"}
	if len(plan.Items) != len(want) {
		t.Fatalf("got %d items, want %d", len(plan.Items), len(want))
	}
	for i, wantID := range want {
		if plan.Items[i].NewProxyID != wantID || plan.Items[i].Status != ProxyAssignStatusPlanned {
			t.Errorf("item[%d] = %+v, want NewProxyID=%q planned", i, plan.Items[i], wantID)
		}
	}
	if plan.ProxyLoadsAfter["px-a"] != 3 || plan.ProxyLoadsAfter["px-b"] != 3 || plan.ProxyLoadsAfter["px-c"] != 2 {
		t.Errorf("ProxyLoadsAfter = %v, want px-a:3 px-b:3 px-c:2", plan.ProxyLoadsAfter)
	}
}

func TestPlanProxyAssignments_Single_AssignsAllEligible(t *testing.T) {
	targets := []ProxyAssignTarget{
		{ProviderID: "gemini", AccountID: "acc-1", CurrentProxyID: "px-old"},
		{ProviderID: "gemini", AccountID: "acc-2"},
		{ProviderID: "openrouter", AccountID: "acc-3"},
	}
	proxies := []ProxyAssignCandidate{
		{ID: "px-1", Name: "Proxy 1", Enabled: true, CurrentLoad: 0},
		{ID: "px-2", Name: "Proxy 2", Enabled: true, CurrentLoad: 1},
	}

	plan, err := PlanProxyAssignments(targets, proxies, ProxyAssignOptions{
		Mode:           ProxyAssignModeSingle,
		TargetProxyID:  "px-2",
		OnlyUnassigned: true,
		SkipUnhealthy:  true,
	})
	if err != nil {
		t.Fatalf("PlanProxyAssignments returned unexpected error: %v", err)
	}
	if plan.PlannedCount != 2 || plan.SkippedCount != 1 {
		t.Fatalf("got planned=%d skipped=%d, want planned=2 skipped=1", plan.PlannedCount, plan.SkippedCount)
	}
	if plan.Items[0].Status != ProxyAssignStatusSkipped || plan.Items[0].Reason != "already_assigned" || plan.Items[0].NewProxyID != "px-old" {
		t.Errorf("item[0] = %+v, want skipped already_assigned keeping px-old", plan.Items[0])
	}
	if plan.Items[1].NewProxyID != "px-2" || plan.Items[1].Status != ProxyAssignStatusPlanned {
		t.Errorf("item[1] = %+v, want px-2 planned", plan.Items[1])
	}
	if plan.Items[2].NewProxyID != "px-2" || plan.Items[2].Status != ProxyAssignStatusPlanned {
		t.Errorf("item[2] = %+v, want px-2 planned", plan.Items[2])
	}

	// Also verify fallback to single candidate proxy when ProxyID/TargetProxyID is omitted.
	planSingleCand, err := PlanProxyAssignments(
		[]ProxyAssignTarget{{ProviderID: "gemini", AccountID: "acc-2"}},
		[]ProxyAssignCandidate{{ID: "px-only", Name: "Only", Enabled: true}},
		ProxyAssignOptions{Mode: ProxyAssignModeSingle, SkipUnhealthy: true},
	)
	if err != nil {
		t.Fatalf("single candidate fallback returned error: %v", err)
	}
	if planSingleCand.Items[0].NewProxyID != "px-only" {
		t.Errorf("got %q, want px-only", planSingleCand.Items[0].NewProxyID)
	}
}

func TestPlanProxyAssignments_Unassign_IgnoresOnlyUnassigned(t *testing.T) {
	targets := []ProxyAssignTarget{
		{ProviderID: "gemini", AccountID: "acc-1", CurrentProxyID: "px-1"},
		{ProviderID: "claude", AccountID: "acc-2", CurrentProxyID: "px-2"},
		{ProviderID: "nvidia-nim", AccountID: "acc-3", CurrentProxyID: ""},
	}

	plan, err := PlanProxyAssignments(targets, nil, ProxyAssignOptions{
		Mode:           ProxyAssignModeUnassign,
		OnlyUnassigned: true,
	})
	if err != nil {
		t.Fatalf("PlanProxyAssignments returned unexpected error: %v", err)
	}
	if plan.PlannedCount != 2 || plan.SkippedCount != 1 {
		t.Fatalf("got planned=%d skipped=%d, want planned=2 skipped=1", plan.PlannedCount, plan.SkippedCount)
	}
	if plan.Items[0].Status != ProxyAssignStatusPlanned || plan.Items[0].NewProxyID != "" || plan.Items[0].OldProxyID != "px-1" {
		t.Errorf("item[0] = %+v, want planned unassign from px-1", plan.Items[0])
	}
	if plan.Items[1].Status != ProxyAssignStatusPlanned || plan.Items[1].NewProxyID != "" || plan.Items[1].OldProxyID != "px-2" {
		t.Errorf("item[1] = %+v, want planned unassign from px-2", plan.Items[1])
	}
	if plan.Items[2].Status != ProxyAssignStatusSkipped || plan.Items[2].Reason != "already_unassigned" || plan.Items[2].NewProxyID != "" {
		t.Errorf("item[2] = %+v, want skipped already_unassigned", plan.Items[2])
	}
}

func TestPlanProxyAssignments_SkipsUnhealthyAndDeduplicatesTargets(t *testing.T) {
	targets := []ProxyAssignTarget{
		{ProviderID: "gemini", AccountID: "acc-1", AccountName: "First"},
		{ProviderID: "gemini", AccountID: "acc-2", AccountName: "Second"},
		{ProviderID: "gemini", AccountID: "acc-1", AccountName: "Duplicate"},
		{ProviderID: "claude", AccountID: "acc-1", AccountName: "Different Provider"},
	}
	proxies := []ProxyAssignCandidate{
		{ID: "px-disabled", Enabled: false, CurrentLoad: 0},
		{ID: "px-paused", Enabled: true, Paused: true, CurrentLoad: 0},
		{ID: "px-cooldown", Enabled: true, InCooldown: true, CurrentLoad: 0},
		{ID: "px-unhealthy", Enabled: true, Unhealthy: true, CurrentLoad: 0},
		{ID: "px-ok-1", Name: "OK 1", Enabled: true, CurrentLoad: 0},
		{ID: "px-ok-2", Name: "OK 2", Enabled: true, CurrentLoad: 0},
	}

	plan, err := PlanProxyAssignments(targets, proxies, ProxyAssignOptions{
		Mode:          ProxyAssignModeOneToOne,
		SkipUnhealthy: true,
	})
	if err != nil {
		t.Fatalf("PlanProxyAssignments returned unexpected error: %v", err)
	}
	if plan.DeduplicatedCount != 1 {
		t.Fatalf("got DeduplicatedCount=%d, want 1", plan.DeduplicatedCount)
	}
	if len(plan.Items) != 3 {
		t.Fatalf("got %d items, want 3", len(plan.Items))
	}
	if plan.Items[0].AccountName != "First" || plan.Items[0].NewProxyID != "px-ok-1" {
		t.Errorf("item[0] = %+v, want First -> px-ok-1", plan.Items[0])
	}
	if plan.Items[1].AccountID != "acc-2" || plan.Items[1].NewProxyID != "px-ok-2" {
		t.Errorf("item[1] = %+v, want acc-2 -> px-ok-2", plan.Items[1])
	}
	if plan.Items[2].ProviderID != "claude" || plan.Items[2].Status != ProxyAssignStatusSkipped || plan.Items[2].Reason != "no_proxy_left" {
		t.Errorf("item[2] = %+v, want claude/acc-1 skipped no_proxy_left", plan.Items[2])
	}
}

func TestPlanProxyAssignments_ValidationErrors(t *testing.T) {
	validTargets := []ProxyAssignTarget{{ProviderID: "gemini", AccountID: "acc-1"}}
	validProxies := []ProxyAssignCandidate{{ID: "px-1", Enabled: true}, {ID: "px-2", Enabled: true}}

	cases := []struct {
		name    string
		targets []ProxyAssignTarget
		proxies []ProxyAssignCandidate
		opts    ProxyAssignOptions
	}{
		{name: "unknown mode", targets: validTargets, proxies: validProxies, opts: ProxyAssignOptions{Mode: "unknown"}},
		{name: "empty targets", targets: nil, proxies: validProxies, opts: ProxyAssignOptions{Mode: ProxyAssignModeBalanced}},
		{name: "single missing proxy_id with multiple eligible", targets: validTargets, proxies: validProxies, opts: ProxyAssignOptions{Mode: ProxyAssignModeSingle}},
		{name: "single missing proxy_id not found", targets: validTargets, proxies: validProxies, opts: ProxyAssignOptions{Mode: ProxyAssignModeSingle, ProxyID: "missing"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := PlanProxyAssignments(tc.targets, tc.proxies, tc.opts)
			if err == nil {
				t.Fatalf("expected error, got nil")
			}
			if !errors.Is(err, ErrInvalidProxyAssignRequest) {
				t.Fatalf("err = %v, want errors.Is(_, ErrInvalidProxyAssignRequest)", err)
			}
		})
	}
}

func TestPlanProxyAssignments_Balanced_ReassignDecrementsOldProxyInHeap(t *testing.T) {
	// px-a starts with load 3 (bound to acc-1, acc-2, acc-3), px-b starts with load 0.
	// Reassigning acc-1 -> px-b drops px-a to 2 and raises px-b to 1.
	// Reassigning acc-2 -> px-b drops px-a to 1 and raises px-b to 2.
	// Reassigning acc-3 -> px-a (load 1 < px-b load 2), unchanged -> skipped!
	targets := []ProxyAssignTarget{
		{ProviderID: "gemini", AccountID: "acc-1", CurrentProxyID: "px-a"},
		{ProviderID: "gemini", AccountID: "acc-2", CurrentProxyID: "px-a"},
		{ProviderID: "gemini", AccountID: "acc-3", CurrentProxyID: "px-a"},
	}
	proxies := []ProxyAssignCandidate{
		{ID: "px-a", Name: "A", Enabled: true, CurrentLoad: 3},
		{ID: "px-b", Name: "B", Enabled: true, CurrentLoad: 0},
	}
	plan, err := PlanProxyAssignments(targets, proxies, ProxyAssignOptions{
		Mode:           ProxyAssignModeBalanced,
		OnlyUnassigned: false,
		SkipUnhealthy:  true,
	})
	if err != nil {
		t.Fatalf("PlanProxyAssignments: %v", err)
	}
	if plan.Items[0].NewProxyID != "px-b" || plan.Items[1].NewProxyID != "px-b" {
		t.Fatalf("unexpected first two assignments: %+v", plan.Items)
	}
	if plan.Items[2].Status != ProxyAssignStatusSkipped || plan.Items[2].Reason != "unchanged" || plan.Items[2].NewProxyID != "px-a" {
		t.Fatalf("item[2] = %+v, want skipped unchanged on px-a (load 1 < px-b load 2)", plan.Items[2])
	}
	if plan.ProxyLoadsAfter["px-a"] != 1 || plan.ProxyLoadsAfter["px-b"] != 2 {
		t.Fatalf("ProxyLoadsAfter = %v, want px-a:1 px-b:2", plan.ProxyLoadsAfter)
	}
}
