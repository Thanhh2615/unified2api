package engine

import (
	"testing"
)

func setupGeminiAssignTestDB(t *testing.T) {
	t.Helper()
	resetSeedState(t)
	loadProxies()
}

func TestEnsureProxyByURL_Idempotent(t *testing.T) {
	setupGeminiAssignTestDB(t)

	id1, err := ensureProxyByURL("US-1", "http://user:pass@10.0.0.1:8080", true)
	if err != nil || id1 <= 0 {
		t.Fatalf("first ensureProxyByURL failed: id=%d err=%v", id1, err)
	}

	// Same URL (even with pool+ marker) MUST return the exact same proxy ID without duplicating rows.
	id2, err := ensureProxyByURL("US-1 Renamed", "pool+http://user:pass@10.0.0.1:8080", true)
	if err != nil {
		t.Fatalf("second ensureProxyByURL failed: %v", err)
	}
	if id2 != id1 {
		t.Fatalf("expected idempotent id=%d, got %d", id1, id2)
	}
	if got := len(listProxies()); got != 1 {
		t.Fatalf("expected 1 proxy row, got %d", got)
	}
}

func TestBindAccountsProxyBatch_Atomic(t *testing.T) {
	setupGeminiAssignTestDB(t)

	acc1, err := accountInsert("acc-1", "SID=1; SAPISID=s1", "")
	if err != nil {
		t.Fatalf("accountInsert 1 failed: %v", err)
	}
	acc2, err := accountInsert("acc-2", "SID=2; SAPISID=s2", "")
	if err != nil {
		t.Fatalf("accountInsert 2 failed: %v", err)
	}
	px1, err := ensureProxyByURL("P1", "socks5://10.0.0.10:1080", true)
	if err != nil {
		t.Fatalf("ensureProxyByURL P1 failed: %v", err)
	}
	px2, err := ensureProxyByURL("P2", "socks5://10.0.0.11:1080", true)
	if err != nil {
		t.Fatalf("ensureProxyByURL P2 failed: %v", err)
	}

	// Valid batch commits both bindings atomically.
	if err := bindAccountsProxyBatch(map[int64]int64{
		acc1: px1,
		acc2: px2,
	}); err != nil {
		t.Fatalf("bindAccountsProxyBatch valid failed: %v", err)
	}
	if got := accountByID(acc1); got == nil || got.ProxyID != px1 {
		t.Fatalf("acc1 proxy_id=%v, want %d", got, px1)
	}
	if got := accountByID(acc2); got == nil || got.ProxyID != px2 {
		t.Fatalf("acc2 proxy_id=%v, want %d", got, px2)
	}

	// Verify AccountProxyCountsByURL matches.
	counts := accountProxyCountsByURL()
	if counts["socks5://10.0.0.10:1080"] != 1 || counts["socks5://10.0.0.11:1080"] != 1 {
		t.Fatalf("accountProxyCountsByURL = %v, want 1 each", counts)
	}

	// Invalid batch containing a non-existent proxy ID MUST roll back ALL updates.
	if err := bindAccountsProxyBatch(map[int64]int64{
		acc1: 0,
		acc2: 999999,
	}); err == nil {
		t.Fatalf("expected error for missing proxy_id, got nil")
	}
	if got := accountByID(acc1); got == nil || got.ProxyID != px1 {
		t.Fatalf("rollback failed: acc1 proxy_id=%d, want preserved %d", got.ProxyID, px1)
	}
	if got := accountByID(acc2); got == nil || got.ProxyID != px2 {
		t.Fatalf("rollback failed: acc2 proxy_id=%d, want preserved %d", got.ProxyID, px2)
	}

	// Unassign (proxy_id=0) succeeds cleanly.
	if err := bindAccountsProxyBatch(map[int64]int64{acc1: 0}); err != nil {
		t.Fatalf("unassign batch failed: %v", err)
	}
	if got := accountByID(acc1); got == nil || got.ProxyID != 0 {
		t.Fatalf("acc1 after unassign=%+v, want proxy_id=0", got)
	}
}
