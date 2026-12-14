package gateway

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"unified2api/internal/providers/opencode/config"
)

func TestProxyBlacklistStorePersistenceSecurityAndPruning(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json.proxy-blacklist.json")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.Now().UTC()

	rawProxy := "http://secretuser:secretpass@10.0.0.1:8080"
	store := newProxyBlacklistStore(path, time.UTC, logger)
	dec := rateLimitDecision{
		Until:   now.Add(6 * time.Hour),
		Tier:    rateLimitTierDaily,
		Reason:  "body:daily_limit",
		Persist: true,
	}
	if err := store.Add(rawProxy, dec, "deepseek-v4.1-flash-free", now); err != nil {
		t.Fatalf("Add: %v", err)
	}

	rawBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile sidecar: %v", err)
	}
	rawText := string(rawBytes)
	if strings.Contains(rawText, "secretuser") || strings.Contains(rawText, "secretpass") {
		t.Fatalf("sidecar leaked credentials: %s", rawText)
	}
	wantID := config.Fingerprint(rawProxy)
	if !strings.Contains(rawText, wantID) {
		t.Fatalf("sidecar missing fingerprint %s: %s", wantID, rawText)
	}

	// Reload into a fresh store and confirm entry is active before expiry and pruned after.
	reloaded := newProxyBlacklistStore(path, time.UTC, logger)
	entry, ok := reloaded.IsBlacklisted(rawProxy, now.Add(5*time.Hour))
	if !ok {
		t.Fatal("expected reloaded store to report proxy blacklisted before expiry")
	}
	if entry.ID != wantID || entry.Proxy != config.RedactURL(rawProxy) || entry.Hits != 1 {
		t.Fatalf("unexpected reloaded entry: %+v", entry)
	}
	if _, ok := reloaded.IsBlacklisted(rawProxy, now.Add(6*time.Hour)); ok {
		t.Fatal("expected entry to expire exactly at ExpiresAt")
	}
}

func TestProxyBlacklistStoreRemoveClearCorruptAndConcurrency(t *testing.T) {
	dir := t.TempDir()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.Now().UTC()

	t.Run("remove_by_id_or_redacted_and_clear_all", func(t *testing.T) {
		path := filepath.Join(dir, "remove.json")
		store := newProxyBlacklistStore(path, time.UTC, logger)
		p1 := "http://u1:p1@10.0.0.1:8081"
		p2 := "http://u2:p2@10.0.0.2:8082"
		p3 := "http://u3:p3@10.0.0.3:8083"
		dec := rateLimitDecision{Until: now.Add(4 * time.Hour), Tier: rateLimitTierDaily, Reason: "429_escalated_daily", Persist: true}
		for _, p := range []string{p1, p2, p3} {
			if err := store.Add(p, dec, "deepseek-v4.1-flash-free", now); err != nil {
				t.Fatalf("Add %s: %v", p, err)
			}
		}

		removed, err := store.Remove(config.Fingerprint(p1), now)
		if err != nil || removed != 1 {
			t.Fatalf("Remove by ID = (%d, %v), want (1, nil)", removed, err)
		}
		removed, err = store.Remove(config.RedactURL(p2), now)
		if err != nil || removed != 1 {
			t.Fatalf("Remove by redacted = (%d, %v), want (1, nil)", removed, err)
		}
		if _, ok := store.IsBlacklisted(p3, now); !ok {
			t.Fatal("p3 should remain blacklisted")
		}
		cleared, err := store.ClearAll(now)
		if err != nil || cleared != 1 {
			t.Fatalf("ClearAll = (%d, %v), want (1, nil)", cleared, err)
		}
		reloaded := newProxyBlacklistStore(path, time.UTC, logger)
		if got := len(reloaded.Entries(now)); got != 0 {
			t.Fatalf("reloaded entries after ClearAll = %d, want 0", got)
		}
	})

	t.Run("corrupt_sidecar_starts_empty_without_crash", func(t *testing.T) {
		path := filepath.Join(dir, "corrupt.json")
		if err := os.WriteFile(path, []byte("{not-valid-json"), 0o600); err != nil {
			t.Fatal(err)
		}
		store := newProxyBlacklistStore(path, time.UTC, logger)
		if got := len(store.Entries(now)); got != 0 {
			t.Fatalf("corrupt store entries = %d, want 0", got)
		}
	})

	t.Run("concurrent_adds_and_removes_stay_consistent_on_disk", func(t *testing.T) {
		path := filepath.Join(dir, "concurrent.json")
		store := newProxyBlacklistStore(path, time.UTC, logger)
		dec := rateLimitDecision{Until: now.Add(4 * time.Hour), Tier: rateLimitTierDaily, Reason: "429_escalated_daily", Persist: true}

		var wg sync.WaitGroup
		for i := range 20 {
			wg.Add(1)
			go func(idx int) {
				defer wg.Done()
				raw := fmt.Sprintf("http://user:pass@10.0.1.%d:9000", idx+1)
				_ = store.Add(raw, dec, "deepseek-v4.1-flash-free", now)
				if idx%2 == 0 {
					_, _ = store.Remove(config.Fingerprint(raw), now)
				}
			}(i)
		}
		wg.Wait()

		memEntries := store.Entries(now)
		reloaded := newProxyBlacklistStore(path, time.UTC, logger)
		diskEntries := reloaded.Entries(now)
		if len(memEntries) != 10 || len(diskEntries) != 10 {
			t.Fatalf("mem=%d disk=%d, want 10/10 (no stale overwrite)", len(memEntries), len(diskEntries))
		}
	})

	t.Run("persist_failure_rolls_back_remove_and_clear_all_in_memory", func(t *testing.T) {
		parentFile := filepath.Join(dir, "file-not-dir")
		if err := os.WriteFile(parentFile, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		store := newProxyBlacklistStore("", time.UTC, logger)
		raw := "http://u:p@10.0.2.1:9000"
		dec := rateLimitDecision{Until: now.Add(4 * time.Hour), Tier: rateLimitTierDaily, Reason: "body:daily_limit", Persist: true}
		if err := store.Add(raw, dec, "deepseek-v4.1-flash-free", now); err != nil {
			t.Fatalf("in-memory Add: %v", err)
		}
		// Point store.path inside a regular file so WriteFileAtomic fails deterministically.
		store.path = filepath.Join(parentFile, "bl.json")

		if _, err := store.Remove(config.Fingerprint(raw), now); err == nil {
			t.Fatal("expected Remove error when persist fails")
		}
		if _, ok := store.IsBlacklisted(raw, now); !ok {
			t.Fatal("Remove must roll back in-memory entry when disk persist fails")
		}
		if _, err := store.ClearAll(now); err == nil {
			t.Fatal("expected ClearAll error when persist fails")
		}
		if _, ok := store.IsBlacklisted(raw, now); !ok {
			t.Fatal("ClearAll must roll back in-memory entries when disk persist fails")
		}
	})
}

func TestProxyBlacklistRemoveRawURLPersistsAndSameKeyConcurrency(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bl-raw.json")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	now := time.Now().UTC()

	rawProxy := "http://user:secretpass@10.9.9.9:8080"
	store := newProxyBlacklistStore(path, time.UTC, logger)
	dec := rateLimitDecision{Until: now.Add(6 * time.Hour), Tier: rateLimitTierDaily, Reason: "body:daily_limit", Persist: true}
	if err := store.Add(rawProxy, dec, "deepseek-v4.1-flash-free", now); err != nil {
		t.Fatalf("Add: %v", err)
	}

	// G5: Remove with raw unredacted proxy URL must match fingerprint/redacted entry and persist.
	removed, err := store.Remove(rawProxy, now)
	if err != nil || removed != 1 {
		t.Fatalf("Remove(rawProxy) = (%d, %v), want (1, nil)", removed, err)
	}
	reloaded := newProxyBlacklistStore(path, time.UTC, logger)
	if _, ok := reloaded.IsBlacklisted(rawProxy, now); ok {
		t.Fatal("entry removed via raw proxy URL must not survive reload")
	}

	// G3: Concurrent Add and Remove on the same key must stay consistent between RAM and disk.
	for i := 0; i < 20; i++ {
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			_ = store.Add(rawProxy, dec, "deepseek-v4.1-flash-free", now)
		}()
		go func() {
			defer wg.Done()
			_, _ = store.Remove(rawProxy, now)
		}()
		wg.Wait()

		_, inMem := store.IsBlacklisted(rawProxy, now)
		diskStore := newProxyBlacklistStore(path, time.UTC, logger)
		_, onDisk := diskStore.IsBlacklisted(rawProxy, now)
		if inMem != onDisk {
			t.Fatalf("iter %d: RAM/disk divergence after concurrent Add/Remove: inMem=%v onDisk=%v", i, inMem, onDisk)
		}
	}
}

func TestClearRateLimitClearsMirrored429CooldownAndCountsAccurately(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "bl-clear.json")
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))
	now := time.Now().UTC()

	p1 := "http://user:p1@10.1.0.1:8080"
	p2 := "http://user:p2@10.1.0.2:8080"
	p3 := "http://user:p3@10.1.0.3:8080"
	transports, err := transportPool([]string{p1, p2}, config.PerformanceConfig{
		MaxIdleConns:           4,
		MaxIdleConnsPerHost:    4,
		IdleConnTimeoutSeconds: 30,
		ConnectTimeoutSeconds:  2,
		FailureCooldownSeconds: 15,
	}, 5*time.Second)
	if err != nil {
		t.Fatalf("transportPool: %v", err)
	}
	store := newProxyBlacklistStore(path, time.UTC, logger)
	// Add stale/extra persisted entry p3 not in p.nodes.
	if err := store.Add(p3, rateLimitDecision{Until: now.Add(4 * time.Hour), Tier: rateLimitTierDaily, Reason: "body:daily_limit", Persist: true}, "m1", now); err != nil {
		t.Fatalf("store.Add p3: %v", err)
	}

	pool := anonymousPool(true, transports, 15*time.Second, anonymousBackoff{})
	pool.AttachBlacklist(store, time.UTC)

	// Short 429 (non-persisted) on p1 mirrored into cooldownUntil.
	pool.MarkFailure(pool.nodes[0], &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Retry-After": {"120"}},
		Body:       http.NoBody,
	}, nil)
	if pool.nodes[0].cooldownUntil.Load() == 0 {
		t.Fatal("expected MarkFailure 429 to mirror cooldownUntil")
	}

	// Non-429 5xx cooldown on p2 must NOT be cleared by clearing p1 or 429s.
	pool.MarkFailure(pool.nodes[1], &http.Response{StatusCode: http.StatusBadGateway, Header: http.Header{}}, nil)
	p2CooldownBefore := pool.nodes[1].cooldownUntil.Load()
	if p2CooldownBefore == 0 {
		t.Fatal("expected 5xx cooldown on p2")
	}

	// Clear p1 using raw URL: clears rateLimitedUntil AND mirrored cooldownUntil!
	clearedOne, err := pool.ClearRateLimit(p1, now)
	if err != nil || clearedOne != 1 {
		t.Fatalf("ClearRateLimit(p1) = (%d, %v), want (1, nil)", clearedOne, err)
	}
	if pool.nodes[0].rateLimitedUntil.Load() != 0 {
		t.Fatalf("p1 rateLimitedUntil = %d, want 0", pool.nodes[0].rateLimitedUntil.Load())
	}
	if pool.nodes[0].cooldownUntil.Load() != 0 {
		t.Fatalf("G4: p1 mirrored 429 cooldownUntil = %d, want 0", pool.nodes[0].cooldownUntil.Load())
	}
	if pool.nodes[1].cooldownUntil.Load() != p2CooldownBefore {
		t.Fatalf("unrelated 5xx cooldown on p2 changed: got %d want %d", pool.nodes[1].cooldownUntil.Load(), p2CooldownBefore)
	}

	// G7 count: p1 (in-memory short 429) + p2 (persisted daily 429) + p3 (persisted-only) => 3 unique entries.
	pool.MarkFailure(pool.nodes[0], &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Retry-After": {"120"}},
		Body:       http.NoBody,
	}, nil)
	if err := store.Add(p2, rateLimitDecision{Until: now.Add(4 * time.Hour), Tier: rateLimitTierDaily, Reason: "body:daily_limit", Persist: true}, "m1", now); err != nil {
		t.Fatalf("store.Add p2: %v", err)
	}
	pool.nodes[1].rateLimitedUntil.Store(now.Add(4 * time.Hour).UnixNano())
	clearedAll, err := pool.ClearRateLimit("", now)
	if err != nil {
		t.Fatalf("ClearRateLimit all: %v", err)
	}
	if clearedAll != 3 {
		t.Fatalf("G7: ClearRateLimit all count = %d, want 3 (p1 mem-only + p2 mem+disk + p3 disk-only)", clearedAll)
	}

	// G7 log persist error in MarkRateLimited when blacklist disk write fails.
	badDir := filepath.Join(dir, "blocker")
	if err := os.WriteFile(badDir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	store.path = filepath.Join(badDir, "bl.json")
	pool.MarkRateLimited(pool.nodes[0], rateLimitSignal{IsDaily: true, Source: "body:daily_limit"}, "m1", now)
	if !strings.Contains(logBuf.String(), "proxy_blacklist_persist_failed") {
		t.Fatalf("G7: expected logged proxy_blacklist_persist_failed warning, got %q", logBuf.String())
	}
}
