package service

import (
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"unified2api/internal/providers/claude/repository"
)

func TestAccountCacheFreshnessAcrossMutationsAndInitDB(t *testing.T) {
	dir1 := t.TempDir()
	if err := repository.InitDB(filepath.Join(dir1, "db1.db")); err != nil {
		t.Fatalf("InitDB db1: %v", err)
	}
	t.Cleanup(func() { _ = repository.CloseDB() })

	models := []repository.AccountModel{{ID: "claude-sonnet-4-6", Name: "Sonnet", Thinking: true}}
	if err := repository.UpsertAccount(&repository.Account{
		Email:            "a@example.com",
		OrgUUID:          "org-a",
		Cookies:          map[string]string{"sessionKey": "sk-a"},
		Status:           "active",
		SubscriptionPlan: "claude_pro",
		Models:           models,
	}); err != nil {
		t.Fatalf("UpsertAccount a: %v", err)
	}

	// Warm cache.
	picked := pickAPIAccount("claude-sonnet-4-6", nil)
	if picked == nil || picked.Email != "a@example.com" {
		t.Fatalf("initial pick = %v, want a@example.com", picked)
	}

	// UpsertAccount must invalidate cache immediately.
	if err := repository.UpsertAccount(&repository.Account{
		Email:            "b@example.com",
		OrgUUID:          "org-b",
		Cookies:          map[string]string{"sessionKey": "sk-b"},
		Status:           "active",
		SubscriptionPlan: "claude_pro",
		Models:           models,
	}); err != nil {
		t.Fatalf("UpsertAccount b: %v", err)
	}
	if got := PublicAccounts(); len(got) != 2 {
		t.Fatalf("PublicAccounts after UpsertAccount = %d, want 2", len(got))
	}

	// UpdateAccount must invalidate cache immediately (mark a@example.com error -> only b@example.com picked).
	if !repository.UpdateAccount("a@example.com", func(a *repository.Account) { a.Status = "error" }) {
		t.Fatal("UpdateAccount a failed")
	}
	picked = pickAPIAccount("claude-sonnet-4-6", nil)
	if picked == nil || picked.Email != "b@example.com" {
		t.Fatalf("pick after a=error = %v, want b@example.com", picked)
	}

	// UpdateAccountProxy & UpdateAccountsProxyBatch must invalidate cache immediately.
	if ok, err := repository.UpdateAccountProxy("b@example.com", "px-1"); err != nil || !ok {
		t.Fatalf("UpdateAccountProxy = (%v, %v)", ok, err)
	}
	if acct := AccountByEmail("b@example.com"); acct == nil || acct.ProxyID != "px-1" {
		t.Fatalf("ProxyID after UpdateAccountProxy = %v, want px-1", acct)
	}
	if err := repository.UpdateAccountsProxyBatch(map[string]string{"b@example.com": "px-2"}); err != nil {
		t.Fatalf("UpdateAccountsProxyBatch: %v", err)
	}
	if acct := AccountByEmail("b@example.com"); acct == nil || acct.ProxyID != "px-2" {
		t.Fatalf("ProxyID after UpdateAccountsProxyBatch = %v, want px-2", acct)
	}

	// UpdateAccountUsage must invalidate cache immediately.
	future := time.Now().UTC().Add(30 * time.Minute).Unix()
	if err := repository.UpdateAccountUsage("b@example.com", &repository.AccountUsage{
		Windows: map[string]repository.UsageWindow{
			"5h": {Status: "exhausted", ResetsAt: future, Utilization: 1.0},
		},
	}, time.Now().UTC()); err != nil {
		t.Fatalf("UpdateAccountUsage: %v", err)
	}
	if got, _ := pickAPIAccountExcluding("claude-sonnet-4-6", nil, nil, time.Now().UTC()); got != nil {
		t.Fatalf("expected nil pick after usage cap, got %s", got.Email)
	}

	// DeleteAccountsByStatus & DeleteAccount must invalidate cache immediately.
	deleted := repository.DeleteAccountsByStatus([]string{"error"})
	if len(deleted) != 1 || deleted[0] != "a@example.com" {
		t.Fatalf("DeleteAccountsByStatus = %v, want [a@example.com]", deleted)
	}
	if len(PublicAccounts()) != 1 {
		t.Fatalf("PublicAccounts after DeleteAccountsByStatus = %d, want 1", len(PublicAccounts()))
	}
	if n := repository.DeleteAccount("b@example.com"); n != 1 {
		t.Fatalf("DeleteAccount = %d, want 1", n)
	}
	if len(PublicAccounts()) != 0 {
		t.Fatalf("PublicAccounts after DeleteAccount = %d, want 0", len(PublicAccounts()))
	}

	// ReloadAccounts must explicitly refresh cache from DB.
	if err := repository.UpsertAccount(&repository.Account{
		Email:            "c@example.com",
		OrgUUID:          "org-c",
		Cookies:          map[string]string{"sessionKey": "sk-c"},
		Status:           "active",
		SubscriptionPlan: "claude_pro",
		Models:           models,
	}); err != nil {
		t.Fatalf("UpsertAccount c: %v", err)
	}
	if accts := ReloadAccounts(); len(accts) != 1 || accts[0].Email != "c@example.com" {
		t.Fatalf("ReloadAccounts = %+v, want [c@example.com]", accts)
	}

	// Switching to a brand-new DB via InitDB must invalidate stale cache from DB1.
	dir2 := t.TempDir()
	if err := repository.InitDB(filepath.Join(dir2, "db2.db")); err != nil {
		t.Fatalf("InitDB db2: %v", err)
	}
	if got := PublicAccounts(); len(got) != 0 {
		t.Fatalf("stale cache leaked across InitDB: got %d accounts, want 0", len(got))
	}

	// Verify AccountByEmail returns an isolated copy so caller mutation does not corrupt cache.
	if err := repository.UpsertAccount(&repository.Account{
		Email:            "iso@example.com",
		OrgUUID:          "org-iso",
		Cookies:          map[string]string{"sessionKey": "sk-iso"},
		Status:           "active",
		SubscriptionPlan: "claude_pro",
		Models:           models,
	}); err != nil {
		t.Fatalf("UpsertAccount iso: %v", err)
	}
	copyAcct := AccountByEmail("iso@example.com")
	copyAcct.Status = "mutated"
	copyAcct.Cookies["sessionKey"] = "tampered"
	if fresh := AccountByEmail("iso@example.com"); fresh.Status != "active" || fresh.Cookies["sessionKey"] != "sk-iso" {
		t.Fatalf("cache corrupted via AccountByEmail caller mutation: status=%q cookie=%q", fresh.Status, fresh.Cookies["sessionKey"])
	}
}

func BenchmarkPickAPIAccountExcluding(b *testing.B) {
	if err := repository.InitDB(filepath.Join(b.TempDir(), "bench.db")); err != nil {
		b.Fatalf("InitDB: %v", err)
	}
	b.Cleanup(func() { _ = repository.CloseDB() })

	models := []repository.AccountModel{
		{ID: "claude-sonnet-4-6", Name: "Sonnet", Thinking: true},
		{ID: "claude-opus-4-6", Name: "Opus", Thinking: true},
	}
	for i := 0; i < 10; i++ {
		if err := repository.UpsertAccount(&repository.Account{
			Email:            fmt.Sprintf("bench-%d@example.com", i),
			OrgUUID:          fmt.Sprintf("org-%d", i),
			Cookies:          map[string]string{"sessionKey": "sk-bench"},
			Status:           "active",
			SubscriptionPlan: "claude_pro",
			Models:           models,
		}); err != nil {
			b.Fatalf("UpsertAccount: %v", err)
		}
	}

	now := time.Now().UTC()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		acct, _ := pickAPIAccountExcluding("claude-sonnet-4-6", nil, nil, now)
		if acct == nil {
			b.Fatal("expected account")
		}
	}
}
