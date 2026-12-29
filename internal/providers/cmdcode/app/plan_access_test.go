package app

import (
	"reflect"
	"testing"
	"time"
)

func snapWithPlan(planID string) *QuotaSnapshot {
	return &QuotaSnapshot{Plan: &QuotaPlan{PlanID: planID}}
}

func TestModelAllowedForQuotaAndIntersection(t *testing.T) {
	openModel := ModelInfo{ID: "qwen3-coder", Category: "opensource"}
	premModel := ModelInfo{ID: "claude-sonnet-4-6", Category: "premium"}
	maxModel := ModelInfo{ID: "claude-opus-4-6", Category: "premium", MinimumPlan: strPtr("individual-max"), MinimumPlanSet: true}
	extraOnly := ModelInfo{ID: "openai/o3-deep", Category: "premium", MinimumPlanSet: true}

	// Extra credits unlock everything.
	if !ModelAllowedForQuota(extraOnly, &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-go"}, PurchasedCredits: floatPtr(1)}) {
		t.Fatal("purchased credits should unlock extra-only model")
	}
	// Go plan denies premium & extraOnly, allows opensource.
	if !ModelAllowedForQuota(openModel, snapWithPlan("individual-go")) {
		t.Fatal("go should allow opensource")
	}
	if ModelAllowedForQuota(premModel, snapWithPlan("individual-go")) {
		t.Fatal("go should deny premium")
	}
	if ModelAllowedForQuota(extraOnly, snapWithPlan("individual-ultra")) {
		t.Fatal("ultra without credits should deny explicit null minimumPlan")
	}
	if !ModelAllowedForQuota(maxModel, snapWithPlan("individual_max_monthly")) {
		t.Fatal("normalized individual_max_monthly should satisfy individual-max")
	}

	catalog := []ModelInfo{
		openModel,
		premModel,
		maxModel,
		extraOnly,
		{ID: "hidden-1", Category: "opensource", Hidden: true},
	}
	now := time.Now()
	if got := PoolIntersectModels([]*QuotaSnapshot{nil, {LastChecked: &now, LastError: "timeout"}}, catalog); got != nil {
		t.Fatalf("expected nil intersection without plan/credit data, got %v", got)
	}
	got := PoolIntersectModels([]*QuotaSnapshot{snapWithPlan("individual-go"), snapWithPlan("individual-max")}, catalog)
	if !reflect.DeepEqual(got, map[string]bool{"qwen3-coder": true}) {
		t.Fatalf("go+max intersection = %v", got)
	}
	if got := ModelMinimumPlanLabel(extraOnly); got != "Extra usage" {
		t.Fatalf("ModelMinimumPlanLabel(extraOnly) = %q, want Extra usage", got)
	}
	if got := ModelMinimumPlanLabel(premModel); got != "Pro" {
		t.Fatalf("ModelMinimumPlanLabel(premModel) = %q, want Pro", got)
	}
}

func TestModelAllowedForQuotaSubscriptionStatus(t *testing.T) {
	prem := ModelInfo{ID: "claude-sonnet-4-6", Category: "premium"}
	open := ModelInfo{ID: "deepseek-v4.1-flash", Category: "opensource"}
	catalog := []ModelInfo{open, prem}

	for _, status := range []string{"", "active", "trialing", "past_due", "ACTIVE"} {
		snap := &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-go", Status: status}}
		if ModelAllowedForQuota(prem, snap) {
			t.Fatalf("status=%q: expected premium model denied on individual-go", status)
		}
	}

	for _, status := range []string{"canceled", "paused", "unpaid"} {
		snap := &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-go", Status: status}}
		if snap.ActivePlanID() != "" {
			t.Fatalf("status=%q: ActivePlanID() = %q, want empty", status, snap.ActivePlanID())
		}
		if !ModelAllowedForQuota(prem, snap) {
			t.Fatalf("status=%q: expected inactive plan ignored (fail-open for premium)", status)
		}
		got := PoolIntersectModels([]*QuotaSnapshot{snap, snapWithPlan("individual-pro")}, catalog)
		want := map[string]bool{"deepseek-v4.1-flash": true, "claude-sonnet-4-6": true}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("status=%q: intersection = %v, want %v", status, got, want)
		}
	}
}

func TestPoolUnionModelsIgnoresInactiveSubscriptionZeroCredits(t *testing.T) {
	openModel := ModelInfo{ID: "qwen3-coder", Category: "opensource"}
	premModel := ModelInfo{ID: "claude-sonnet-4-6", Category: "premium"}
	extraOnly := ModelInfo{ID: "openai/o3-deep", Category: "premium", MinimumPlanSet: true}
	catalog := []ModelInfo{openModel, premModel, extraOnly}

	activeGo := snapWithPlan("individual-go")
	canceledZero := &QuotaSnapshot{
		Plan:           &QuotaPlan{PlanID: "individual-go", Status: "canceled"},
		MonthlyCredits: floatPtr(0),
	}

	got := PoolUnionModels([]*QuotaSnapshot{activeGo, canceledZero}, catalog)
	wantGoOnly := map[string]bool{"qwen3-coder": true}
	if !reflect.DeepEqual(got, wantGoOnly) {
		t.Fatalf("activeGo + canceledGo{0 credits} union = %v, want %v", got, wantGoOnly)
	}

	canceledWithPurchased := &QuotaSnapshot{
		Plan:             &QuotaPlan{PlanID: "individual-go", Status: "canceled"},
		PurchasedCredits: floatPtr(5),
	}
	wantAll := map[string]bool{"qwen3-coder": true, "claude-sonnet-4-6": true, "openai/o3-deep": true}
	if got := PoolUnionModels([]*QuotaSnapshot{activeGo, canceledWithPurchased}, catalog); !reflect.DeepEqual(got, wantAll) {
		t.Fatalf("activeGo + canceledGo{purchased=5} union = %v, want %v", got, wantAll)
	}

	moatOnly := &QuotaSnapshot{
		Plan: &QuotaPlan{PlanID: "individual-go", Status: "canceled"},
		Moat: &QuotaMoat{Interval: "month"},
	}
	if got := PoolUnionModels([]*QuotaSnapshot{activeGo, moatOnly}, catalog); !reflect.DeepEqual(got, wantAll) {
		t.Fatalf("activeGo + moatOnly union = %v, want %v", got, wantAll)
	}

	now := time.Now()
	if got := PoolUnionModels([]*QuotaSnapshot{nil, {LastChecked: &now, LastError: "timeout"}}, catalog); got != nil {
		t.Fatalf("expected nil union without quota info, got %v", got)
	}
	allInactive := PoolUnionModels([]*QuotaSnapshot{canceledZero}, catalog)
	if allInactive == nil || len(allInactive) != 0 {
		t.Fatalf("expected empty non-nil fail-closed union when all synced accounts are inactive zero-credit, got %#v", allInactive)
	}
	if avail := AccountAvailableModels(canceledZero, catalog); len(avail) != 0 {
		t.Fatalf("AccountAvailableModels(inactive zero-credit) = %v, want empty", avail)
	}
}

func TestAccountEligibleForModelRouting(t *testing.T) {
	openModel := ModelInfo{ID: "qwen3-coder", Category: "opensource"}
	premModel := ModelInfo{ID: "claude-sonnet-4-6", Category: "premium"}
	extraOnly := ModelInfo{ID: "openai/o3-deep", Category: "premium", MinimumPlanSet: true}

	if !AccountEligibleForModelRouting(premModel, nil) {
		t.Fatal("nil snapshot should be eligible (defer to quota check)")
	}
	if !AccountEligibleForModelRouting(openModel, snapWithPlan("individual-go")) {
		t.Fatal("active go plan should allow opensource model")
	}
	if AccountEligibleForModelRouting(premModel, snapWithPlan("individual-go")) {
		t.Fatal("active go plan should reject premium model")
	}
	if !AccountEligibleForModelRouting(premModel, snapWithPlan("individual-pro")) {
		t.Fatal("active pro plan should allow premium model")
	}

	for _, status := range []string{"canceled", "paused", "unpaid"} {
		inactive := &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-pro", Status: status}}
		for _, m := range []ModelInfo{openModel, premModel, extraOnly} {
			if AccountEligibleForModelRouting(m, inactive) {
				t.Fatalf("status=%q model=%s: inactive zero-credit account must be rejected", status, m.ID)
			}
		}

		withPurchased := &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-go", Status: status}, PurchasedCredits: floatPtr(5)}
		if !AccountEligibleForModelRouting(extraOnly, withPurchased) {
			t.Fatalf("status=%q: positive purchased credits must allow extra-only model", status)
		}
		withFree := &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-go", Status: status}, FreeCredits: floatPtr(1)}
		if !AccountEligibleForModelRouting(extraOnly, withFree) {
			t.Fatalf("status=%q: positive free credits must allow extra-only model", status)
		}
		withMoat := &QuotaSnapshot{Plan: &QuotaPlan{PlanID: "individual-go", Status: status}, Moat: &QuotaMoat{Interval: "month"}}
		if !AccountEligibleForModelRouting(extraOnly, withMoat) {
			t.Fatalf("status=%q: MOAT membership must allow extra-only model", status)
		}
	}
}
