package repository

import (
	"path/filepath"
	"testing"
)

func TestUpsertAccount_PreservesProxyID(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "claude_proxy_test.db")
	if err := InitDB(dbPath); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { _ = CloseDB() })

	if err := UpsertAccount(&Account{
		Email:            "alice@example.com",
		OrgUUID:          "org-1",
		ProxyID:          "px-alpha",
		Cookies:          map[string]string{"sessionKey": "sk-1"},
		Status:           "active",
		SubscriptionPlan: "claude_pro",
	}); err != nil {
		t.Fatalf("initial UpsertAccount failed: %v", err)
	}

	// Re-syncing cookies via UpsertAccount with empty ProxyID MUST NOT wipe ProxyID.
	if err := UpsertAccount(&Account{
		Email:            "alice@example.com",
		OrgUUID:          "org-1",
		ProxyID:          "",
		Cookies:          map[string]string{"sessionKey": "sk-2"},
		Status:           "active",
		SubscriptionPlan: "claude_max",
	}); err != nil {
		t.Fatalf("re-sync UpsertAccount failed: %v", err)
	}

	got := AccountByEmail("alice@example.com")
	if got == nil {
		t.Fatalf("AccountByEmail returned nil")
	}
	if got.ProxyID != "px-alpha" {
		t.Errorf("got ProxyID=%q, want %q", got.ProxyID, "px-alpha")
	}
	if got.Cookies["sessionKey"] != "sk-2" || got.SubscriptionPlan != "claude_max" {
		t.Errorf("expected refreshed cookie/plan, got %+v", got)
	}
}

func TestUpdateAccountsProxyBatch(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "claude_batch_test.db")
	if err := InitDB(dbPath); err != nil {
		t.Fatalf("InitDB failed: %v", err)
	}
	t.Cleanup(func() { _ = CloseDB() })

	for _, email := range []string{"a@example.com", "b@example.com", "c@example.com"} {
		if err := UpsertAccount(&Account{
			Email:   email,
			Cookies: map[string]string{"sessionKey": "sk-" + email},
			Status:  "active",
		}); err != nil {
			t.Fatalf("UpsertAccount(%s) failed: %v", email, err)
		}
	}

	if err := UpdateAccountsProxyBatch(map[string]string{
		"a@example.com": "px-1",
		"b@example.com": "px-1",
		"c@example.com": "px-2",
	}); err != nil {
		t.Fatalf("UpdateAccountsProxyBatch failed: %v", err)
	}

	counts := AccountProxyCounts()
	if counts["px-1"] != 2 || counts["px-2"] != 1 {
		t.Fatalf("AccountProxyCounts = %v, want px-1:2 px-2:1", counts)
	}

	// Unassign one account via single update and verify count updates.
	updated, err := UpdateAccountProxy("b@example.com", "")
	if err != nil || !updated {
		t.Fatalf("UpdateAccountProxy failed: updated=%v err=%v", updated, err)
	}
	if got := AccountByEmail("b@example.com"); got == nil || got.ProxyID != "" {
		t.Fatalf("expected b@example.com proxy_id cleared, got %+v", got)
	}
	counts = AccountProxyCounts()
	if counts["px-1"] != 1 || counts["px-2"] != 1 {
		t.Fatalf("AccountProxyCounts after unassign = %v, want px-1:1 px-2:1", counts)
	}
}
