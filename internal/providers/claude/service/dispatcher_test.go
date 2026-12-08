package service

import (
	"path/filepath"
	"testing"

	"unified2api/internal/providers/claude/repository"
)

func TestPickAPIAccountRespectsKeyScope(t *testing.T) {
	if err := repository.InitDB(filepath.Join(t.TempDir(), "app.db")); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		apiIndexLock.Lock()
		apiIndexes = map[string]int{}
		apiClients = map[string]*accountClient{}
		apiIndexLock.Unlock()
		if err := repository.CloseDB(); err != nil {
			t.Error(err)
		}
	})

	models := []repository.AccountModel{
		{ID: "claude-sonnet-4-6", Name: "Sonnet", Thinking: true},
		{ID: "claude-opus-4-6", Name: "Opus", Thinking: true},
	}
	for _, a := range []*repository.Account{
		{Email: "free1@example.com", Status: "active", SubscriptionPlan: "claude_free", Cookies: map[string]string{"sessionKey": "k1"}, Models: models},
		{Email: "pro1@example.com", Status: "active", SubscriptionPlan: "claude_pro", Cookies: map[string]string{"sessionKey": "k2"}, Models: models},
		{Email: "pro2@example.com", Status: "active", SubscriptionPlan: "claude_pro", Cookies: map[string]string{"sessionKey": "k3"}, Models: models},
	} {
		if err := repository.UpsertAccount(a); err != nil {
			t.Fatal(err)
		}
	}

	// Seed a cached client for an active account outside the scoped key to ensure it is not evicted.
	apiIndexLock.Lock()
	apiClients["free1@example.com"] = &accountClient{sessionKey: "k1"}
	apiIndexLock.Unlock()

	planKey := &repository.APIKey{ID: 10, ScopeType: repository.ScopePlans, ScopePlans: []string{"claude_pro"}}
	first := pickAPIAccount("claude-sonnet-4-6", planKey)
	second := pickAPIAccount("claude-sonnet-4-6", planKey)
	third := pickAPIAccount("claude-sonnet-4-6", planKey)
	if first == nil || second == nil || third == nil {
		t.Fatal("plans-scoped round-robin failed to pick Pro accounts")
	}
	if first.Email != "pro1@example.com" || second.Email != "pro2@example.com" || third.Email != "pro1@example.com" {
		t.Fatalf("unexpected plans round-robin sequence: %s, %s, %s", first.Email, second.Email, third.Email)
	}

	// Second key with Hub string KeyRef gets an independent round-robin cursor starting at pro1.
	planKey2 := &repository.APIKey{KeyRef: "hub-plan-key-2", ScopeType: repository.ScopePlans, ScopePlans: []string{"claude_pro"}}
	independentFirst := pickAPIAccount("claude-sonnet-4-6", planKey2)
	if independentFirst == nil || independentFirst.Email != "pro1@example.com" {
		t.Fatalf("expected independent cursor for KeyRef key to start at pro1, got %+v", independentFirst)
	}

	apiIndexLock.Lock()
	_, kept := apiClients["free1@example.com"]
	apiIndexLock.Unlock()
	if !kept {
		t.Fatal("scoped account filtering evicted active cached client outside scope")
	}

	acctKey := &repository.APIKey{ID: 20, ScopeType: repository.ScopeAccounts, ScopeAccounts: []string{"free1@example.com", "pro2@example.com"}}
	a1 := pickAPIAccount("claude-sonnet-4-6", acctKey)
	a2 := pickAPIAccount("claude-sonnet-4-6", acctKey)
	if a1 == nil || a2 == nil || a1.Email != "free1@example.com" || a2.Email != "pro2@example.com" {
		t.Fatalf("unexpected accounts round-robin sequence: %+v, %+v", a1, a2)
	}

	freeOnlyKey := &repository.APIKey{ID: 30, ScopeType: repository.ScopeAccounts, ScopeAccounts: []string{"free1@example.com"}}
	if got := pickAPIAccount("claude-opus-4-6", freeOnlyKey); got != nil {
		t.Fatalf("expected nil when scoped account does not support opus, got %+v", got)
	}
}
