package middleware

import (
	"testing"

	"unified2api/internal/hub"
	"unified2api/internal/providers/claude/repository"
)

func TestAPIKeyFromHubRecordScopes(t *testing.T) {
	acctA := &repository.Account{Email: "a@example.com", Status: "active", SubscriptionPlan: "claude_pro"}
	acctB := &repository.Account{Email: "b@example.com", Status: "active", SubscriptionPlan: "claude_free"}

	if got := APIKeyFromHubRecord(hub.APIKeyRecord{}); got != nil {
		t.Fatalf("empty record returned %+v, want nil", got)
	}

	kDefault := APIKeyFromHubRecord(hub.APIKeyRecord{ID: "k-default", Enabled: true})
	if kDefault == nil || !kDefault.AllowsAccount(acctA) || !kDefault.AllowsAccount(acctB) {
		t.Fatalf("omitted scope should allow all accounts, got %+v", kDefault)
	}

	kAll := APIKeyFromHubRecord(hub.APIKeyRecord{
		ID:      "k-all",
		Enabled: true,
		ProviderScopes: map[hub.ProviderID]hub.ProviderKeyScope{
			"claude": {Mode: "all"},
		},
	})
	if kAll == nil || !kAll.AllowsAccount(acctA) || !kAll.AllowsAccount(acctB) {
		t.Fatalf("mode=all should allow all accounts, got %+v", kAll)
	}

	kAccounts := APIKeyFromHubRecord(hub.APIKeyRecord{
		ID:      "k-accts",
		Enabled: true,
		ProviderScopes: map[hub.ProviderID]hub.ProviderKeyScope{
			"claude": {Mode: "accounts", Accounts: []string{"a@example.com"}},
		},
	})
	if kAccounts == nil || !kAccounts.AllowsAccount(acctA) || kAccounts.AllowsAccount(acctB) {
		t.Fatalf("mode=accounts mismatch: %+v", kAccounts)
	}

	kPlans := APIKeyFromHubRecord(hub.APIKeyRecord{
		ID:      "k-plans",
		Enabled: true,
		ProviderScopes: map[hub.ProviderID]hub.ProviderKeyScope{
			"claude": {Mode: "plans", Plans: []string{"claude_pro"}},
		},
	})
	if kPlans == nil || !kPlans.AllowsAccount(acctA) || kPlans.AllowsAccount(acctB) {
		t.Fatalf("mode=plans mismatch: %+v", kPlans)
	}

	kInvalid := APIKeyFromHubRecord(hub.APIKeyRecord{
		ID:      "k-invalid",
		Enabled: true,
		ProviderScopes: map[hub.ProviderID]hub.ProviderKeyScope{
			"claude": {Mode: "invalid_mode"},
		},
	})
	if kInvalid == nil || kInvalid.AllowsAccount(acctA) || kInvalid.AllowsAccount(acctB) {
		t.Fatalf("unknown scope mode must fail closed, got %+v", kInvalid)
	}
}
