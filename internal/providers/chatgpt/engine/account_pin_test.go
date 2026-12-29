package engine

import "testing"

func TestPinnedAccountIntersectsPlanScope(t *testing.T) {
	allowed := Account{ID: "one", Name: "two", Plan: "plus"}
	other := Account{ID: "two", Name: "one", Plan: "free"}
	scope := AccountScope{Mode: "plans", Plans: []string{"plus"}, PinnedID: "two"}
	if scope.Allows(allowed) || scope.Allows(other) {
		t.Fatal("pin must intersect plan scope and match exact account ID")
	}
	scope.PinnedID = "one"
	if !scope.Allows(allowed) || scope.Allows(other) {
		t.Fatal("expected only the exact permitted account")
	}
}

func TestDynamicSubscriptionPlanScopeAuthorization(t *testing.T) {
	scope := AccountScope{Mode: "plans", Plans: []string{"Self_Serve_Business_Prolite"}}
	if !scope.Allows(Account{ID: "prolite", Plan: "self_serve_business_prolite"}) {
		t.Fatal("expected dynamic subscription plan slug to be allowed")
	}
	if scope.Allows(Account{ID: "free", Plan: "free"}) {
		t.Fatal("expected unrelated plan to remain denied")
	}
	invalid := AccountScope{Mode: "plans", Plans: []string{"self_serve_business_prolite"}}
	if invalid.Allows(Account{ID: "empty"}) {
		t.Fatal("expected empty plan to fail closed")
	}
}
