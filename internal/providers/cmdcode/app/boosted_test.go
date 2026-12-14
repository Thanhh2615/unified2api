package app

import (
	"encoding/json"
	"math"
	"testing"
)

func approx(t *testing.T, got, want float64, label string) {
	t.Helper()
	if math.Abs(got-want) > 0.01 {
		t.Fatalf("%s = %v, want %v", label, got, want)
	}
}

func TestBoostedForGoatAndJSONShape(t *testing.T) {
	snap := &QuotaSnapshot{
		MonthlyCredits: floatPtr(34.9968542434),
		Usage:          &QuotaUsage{TotalCredits: 35.01748727819996},
		FiveHour:       &QuotaWindow{Used: 0.4058471802, Cap: 14},
		Weekly:         &QuotaWindow{Used: 35.0031457566, Cap: 35},
		Plan: &QuotaPlan{
			PlanID:         "individual-goat",
			Name:           "GOAT",
			MonthlyCredits: floatPtr(70.01434152159996),
		},
	}
	view := BoostedFor(snap)
	if view == nil {
		t.Fatal("BoostedFor returned nil for GOAT snapshot")
	}
	if view.Plan != "goat" || view.StandardUSD != 20 || view.Standard <= 0 {
		t.Fatalf("unexpected boosted header: %+v", view)
	}
	var deepseek *BoostedModelView
	for i := range view.Models {
		if view.Models[i].ID == "deepseek-v4.1-flash" {
			deepseek = &view.Models[i]
		}
	}
	if deepseek == nil {
		t.Fatal("deepseek-v4.1-flash missing from boosted list")
	}
	approx(t, deepseek.AllowanceUSD, 100, "allowance")
	approx(t, deepseek.Factor, 100.0/70.01434152159996, "factor")
	approx(t, deepseek.RemainingUSD, 49.985, "remaining USD")
	if deepseek.FiveHourUSD == nil {
		t.Fatal("five-hour USD missing")
	}
	approx(t, *deepseek.FiveHourUSD, 19.417, "five-hour USD")
	if deepseek.WeeklyUSD == nil || *deepseek.WeeklyUSD != 0 {
		t.Fatalf("weekly USD = %v, want 0", deepseek.WeeklyUSD)
	}
	if deepseek.Category == "" {
		t.Fatal("expected category on BoostedModelView")
	}

	raw, err := json.Marshal(view)
	if err != nil {
		t.Fatalf("marshal BoostedView: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := decoded["source"]; !ok {
		t.Fatalf("expected 'source' JSON field matching frontend contract: %s", raw)
	}
	if _, ok := decoded["captured"]; !ok {
		t.Fatalf("expected 'captured' JSON field matching frontend contract: %s", raw)
	}
}

func TestBoostedForSkipsUnknownOrIncomplete(t *testing.T) {
	cases := []*QuotaSnapshot{
		nil,
		{MonthlyCredits: floatPtr(10)},
		{MonthlyCredits: floatPtr(10), Usage: &QuotaUsage{TotalCredits: 5}, Plan: &QuotaPlan{PlanID: "individual-provider", MonthlyCredits: floatPtr(15)}},
		{MonthlyCredits: floatPtr(100), Usage: &QuotaUsage{TotalCredits: 50}, Plan: &QuotaPlan{PlanID: "individual-max", MonthlyCredits: floatPtr(150)}},
		{MonthlyCredits: floatPtr(34), Plan: &QuotaPlan{PlanID: "individual-goat", MonthlyCredits: floatPtr(100)}},
	}
	for i, snap := range cases {
		if view := BoostedFor(snap); view != nil {
			t.Fatalf("case %d: expected nil, got %+v", i, view)
		}
	}
}
