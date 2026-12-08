package repository

import (
	"path/filepath"
	"slices"
	"testing"
)

func setupAPIKeyTestDB(t *testing.T) {
	t.Helper()
	dbPath := filepath.Join(t.TempDir(), "app.db")
	if err := InitDB(dbPath); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() {
		if err := CloseDB(); err != nil {
			t.Error(err)
		}
	})
}

func TestAPIKeyScopeCRUDAndMatching(t *testing.T) {
	setupAPIKeyTestDB(t)

	// Default scope resolves to "all".
	allKey, err := CreateAPIKey("All", "sk-all-1", "", nil, nil)
	if err != nil {
		t.Fatalf("create default scope key: %v", err)
	}
	if allKey.ScopeType != ScopeAll || allKey.IsScoped() {
		t.Fatalf("unexpected default scope: %+v", allKey)
	}

	// Accounts scope requires non-empty account list and deduplicates values.
	if _, err := CreateAPIKey("BadAcct", "sk-bad-acct", ScopeAccounts, nil, nil); err == nil {
		t.Fatal("expected error for empty accounts list")
	}
	acctKey, err := CreateAPIKey("Accounts", "sk-acct-1", ScopeAccounts, []string{" a@example.com ", "b@example.com", "a@example.com"}, nil)
	if err != nil {
		t.Fatalf("create accounts key: %v", err)
	}
	if !slices.Equal(acctKey.ScopeAccounts, []string{"a@example.com", "b@example.com"}) {
		t.Fatalf("accounts not normalized/deduplicated: %v", acctKey.ScopeAccounts)
	}

	// Plans scope requires non-empty plan list.
	if _, err := CreateAPIKey("BadPlan", "sk-bad-plan", ScopePlans, nil, nil); err == nil {
		t.Fatal("expected error for empty plans list")
	}
	planKey, err := CreateAPIKey("Plans", "sk-plan-1", ScopePlans, nil, []string{"claude_pro", "claude_max_5x"})
	if err != nil {
		t.Fatalf("create plans key: %v", err)
	}

	aFree := &Account{Email: "a@example.com", SubscriptionPlan: "claude_free"}
	bPro := &Account{Email: "b@example.com", SubscriptionPlan: "claude_pro"}
	cPro := &Account{Email: "c@example.com", SubscriptionPlan: "claude_pro"}
	dUnknown := &Account{Email: "d@example.com", SubscriptionPlan: ""}

	if !allKey.AllowsAccount(aFree) || !allKey.AllowsAccount(dUnknown) {
		t.Fatal("wildcard key should allow all accounts")
	}
	if !acctKey.AllowsAccount(aFree) || !acctKey.AllowsAccount(bPro) || acctKey.AllowsAccount(cPro) {
		t.Fatal("accounts key matched unexpected account")
	}
	if planKey.AllowsAccount(aFree) || !planKey.AllowsAccount(bPro) || !planKey.AllowsAccount(cPro) || planKey.AllowsAccount(dUnknown) {
		t.Fatal("plans key matched unexpected account")
	}

	// Reload and update scope.
	loaded := APIKeyByValue("sk-acct-1")
	if loaded == nil || loaded.ScopeType != ScopeAccounts || len(loaded.ScopeAccounts) != 2 {
		t.Fatalf("APIKeyByValue mismatch: %+v", loaded)
	}
	updated, err := UpdateAPIKey(loaded.ID, "SwitchToPlans", ScopePlans, nil, []string{"claude_free"})
	if err != nil {
		t.Fatalf("UpdateAPIKey failed: %v", err)
	}
	if updated.ScopeType != ScopePlans || len(updated.ScopeAccounts) != 0 || !slices.Equal(updated.ScopePlans, []string{"claude_free"}) {
		t.Fatalf("unexpected updated scope: %+v", updated)
	}
	if !updated.AllowsAccount(aFree) || updated.AllowsAccount(bPro) {
		t.Fatal("updated key scope matching failed")
	}

	// RoundRobinKey uses KeyRef first, then ID, then default.
	hubKey := &APIKey{ID: 0, KeyRef: "hub-key-abc"}
	if hubKey.RoundRobinKey() != "hub-key-abc" || updated.RoundRobinKey() == "default" {
		t.Fatalf("unexpected RoundRobinKey values: %q %q", hubKey.RoundRobinKey(), updated.RoundRobinKey())
	}
}
