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
	extraOnly := ModelInfo{ID: "openai/o3-deep", Category: "premium", MinimumPlan: nil, MinimumPlanSet: true}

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
