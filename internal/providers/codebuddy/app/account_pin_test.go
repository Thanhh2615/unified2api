package app

import "testing"

func TestPinnedAccountIntersectsRegionScope(t *testing.T) {
	allowed := Account{ID: "one", Name: "two", Region: RegionIntl}
	other := Account{ID: "two", Name: "one", Region: RegionCN}
	scope := AccountScope{Mode: "plans", Plans: []string{"intl"}, PinnedID: "two"}
	if MatchScope(allowed, scope) || MatchScope(other, scope) {
		t.Fatal("pin must intersect scope and match exact ID")
	}
	scope.PinnedID = "one"
	if !MatchScope(allowed, scope) || MatchScope(other, scope) {
		t.Fatal("expected only exact permitted account")
	}
}
