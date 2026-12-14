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
