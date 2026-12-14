package gateway

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"unified2api/internal/providers/opencode/config"
	"unified2api/internal/providers/opencode/telemetry"
)

func makeTestTransportPool(t *testing.T, proxies []string) *proxyTransports {
	t.Helper()
	transports, err := transportPool(proxies, config.PerformanceConfig{
		MaxIdleConns:           10,
		MaxIdleConnsPerHost:    10,
		IdleConnTimeoutSeconds: 30,
		ConnectTimeoutSeconds:  2,
		FailureCooldownSeconds: 15,
	}, 10*time.Second)
	if err != nil {
		t.Fatalf("transportPool: %v", err)
	}
	return transports
}

func TestAnonymousCursorNeverFallsBackToRateLimitedOrBlacklisted(t *testing.T) {
	proxies := []string{"http://10.0.0.1:1001", "http://10.0.0.2:1002"}
	transports := makeTestTransportPool(t, proxies)
	pool := anonymousPool(true, transports, 15*time.Second, anonymousBackoff{})
	store := newProxyBlacklistStore("", time.UTC, slog.New(slog.NewTextHandler(io.Discard, nil)))
	pool.AttachBlacklist(store, time.UTC)

	now := time.Now().UTC()
	// Node 0 gets stage-1 short RAM 429 cooldown (15m).
	dec0 := pool.MarkRateLimited(pool.nodes[0], rateLimitSignal{}, "deepseek-v4.1-flash-free", now)
	if dec0.Tier != rateLimitTierCooldown || dec0.Persist {
		t.Fatalf("node 0 decision = %+v, want short RAM cooldown", dec0)
	}
	// Node 1 gets explicit daily 429 blacklist.
	dec1 := pool.MarkRateLimited(pool.nodes[1], rateLimitSignal{IsDaily: true}, "deepseek-v4.1-flash-free", now)
	if dec1.Tier != rateLimitTierDaily || !dec1.Persist {
		t.Fatalf("node 1 decision = %+v, want persisted daily blacklist", dec1)
	}

	cursor := anonymousCursor{pool: pool, start: 0}
	if got := cursor.Next(); got != nil {
		t.Fatalf("cursor.Next() = %s, want nil when all proxies are 429", got.proxy.name)
	}
	allLimited, earliest := pool.AllRateLimited(now)
	if !allLimited {
		t.Fatal("expected AllRateLimited = true")
	}
	if earliest.Before(now.Add(14*time.Minute)) || earliest.After(now.Add(16*time.Minute)) {
		t.Fatalf("earliest = %v, want ~now+15m (%v)", earliest, dec0.Until)
	}
	if pool.HasAvailable(now) {
		t.Fatal("expected HasAvailable = false")
	}
}

func TestAnonymousRestoreProxyDoesNotClear429(t *testing.T) {
	proxies := []string{"http://10.0.0.1:1001"}
	transports := makeTestTransportPool(t, proxies)
	pool := anonymousPool(true, transports, 15*time.Second, anonymousBackoff{})
	store := newProxyBlacklistStore("", time.UTC, slog.New(slog.NewTextHandler(io.Discard, nil)))
	pool.AttachBlacklist(store, time.UTC)

	now := time.Now().UTC()
	pool.MarkRateLimited(pool.nodes[0], rateLimitSignal{IsDaily: true}, "deepseek-v4.1-flash-free", now)
	pool.RestoreProxy(pool.nodes[0].proxy)

	cursor := anonymousCursor{pool: pool, start: 0}
	if got := cursor.Next(); got != nil {
		t.Fatalf("RestoreProxy must not clear 429 exclusion; got %s", got.proxy.name)
	}
}

func TestAnonymousEscalatesToDailyBlacklistOnSecond429AndResetsOn200(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bl.json")
	transports := makeTestTransportPool(t, []string{"http://u:p@10.0.0.1:1001", "http://u:p@10.0.0.2:1002"})
	pool := anonymousPool(true, transports, 15*time.Second, anonymousBackoff{})
	store := newProxyBlacklistStore(path, time.UTC, slog.New(slog.NewTextHandler(io.Discard, nil)))
	pool.AttachBlacklist(store, time.UTC)

	now := time.Now().UTC()
	// Node 0: 1st 429 -> stage 1 RAM cooldown; 2nd 429 within 2h -> persisted daily blacklist.
	d1 := pool.MarkRateLimited(pool.nodes[0], rateLimitSignal{}, "deepseek-v4.1-flash-free", now)
	if d1.Persist {
		t.Fatal("stage 1 must not persist to disk")
	}
	if _, ok := store.IsBlacklisted(pool.nodes[0].proxy.name, now); ok {
		t.Fatal("node 0 should not be in persistent store after stage 1")
	}
	d2 := pool.MarkRateLimited(pool.nodes[0], rateLimitSignal{}, "deepseek-v4.1-flash-free", now.Add(20*time.Minute))
	if !d2.Persist || d2.Tier != rateLimitTierDaily {
		t.Fatalf("stage 2 = %+v, want persisted daily blacklist", d2)
	}
	if _, ok := store.IsBlacklisted(pool.nodes[0].proxy.name, now.Add(20*time.Minute)); !ok {
		t.Fatal("node 0 should be persisted after stage 2 escalation")
	}

	// Node 1: 1st 429 -> 200 success resets streak -> next 429 stays stage 1.
	pool.MarkRateLimited(pool.nodes[1], rateLimitSignal{}, "deepseek-v4.1-flash-free", now)
	pool.MarkSuccessWithLatency(pool.nodes[1], 120*time.Millisecond)
	dAfterSuccess := pool.MarkRateLimited(pool.nodes[1], rateLimitSignal{}, "deepseek-v4.1-flash-free", now.Add(25*time.Minute))
	if dAfterSuccess.Persist || dAfterSuccess.Tier != rateLimitTierCooldown {
		t.Fatalf("after 200 success, next 429 must start at stage 1; got %+v", dAfterSuccess)
	}
}

func TestAnonymousCursorPrefersStickyThenFastestCleanDifferentHost(t *testing.T) {
	proxies := []string{
		"http://10.0.0.1:1001", // index 0: sticky start, host A
		"http://10.0.0.1:1002", // index 1: same host A (different port)
		"http://10.0.0.2:2001", // index 2: host B, slow EWMA
		"http://10.0.0.3:3001", // index 3: host C, fast EWMA
		"http://10.0.0.4:4001", // index 4: host D, rate-limited 429
	}
	transports := makeTestTransportPool(t, proxies)
	pool := anonymousPool(true, transports, 15*time.Second, anonymousBackoff{})
	store := newProxyBlacklistStore("", time.UTC, slog.New(slog.NewTextHandler(io.Discard, nil)))
	pool.AttachBlacklist(store, time.UTC)

	pool.MarkSuccessWithLatency(pool.nodes[2], 1800*time.Millisecond)
	pool.MarkSuccessWithLatency(pool.nodes[3], 180*time.Millisecond)
	pool.MarkRateLimited(pool.nodes[4], rateLimitSignal{IsDaily: true}, "deepseek-v4.1-flash-free", time.Now().UTC())

	cursor := anonymousCursor{pool: pool, start: 0}
	// First pick preserves sticky session node 0.
	first := cursor.Next()
	if first == nil || first.proxy.name != proxies[0] {
		t.Fatalf("first = %v, want sticky %s", first, proxies[0])
	}
	cursor.MarkHostFailed(first)

	// Failover prefers different host with best EWMA latency (node 3: 180ms over node 2: 1800ms).
	second := cursor.Next()
	if second == nil || second.proxy.name != proxies[3] {
		t.Fatalf("second = %v, want fastest different host %s", second, proxies[3])
	}
	third := cursor.Next()
	if third == nil || third.proxy.name != proxies[2] {
		t.Fatalf("third = %v, want remaining different host %s", third, proxies[2])
	}
	// Same-host alternate port only after distinct hosts are exhausted.
	fourth := cursor.Next()
	if fourth == nil || fourth.proxy.name != proxies[1] {
		t.Fatalf("fourth = %v, want same-host fallback %s", fourth, proxies[1])
	}
	// Rate-limited node 4 must never be returned.
	if fifth := cursor.Next(); fifth != nil {
		t.Fatalf("fifth = %v, want nil (node 4 is 429 blacklisted)", fifth.proxy.name)
	}
}

func TestUpstreamNodesNeverFallBackTo429AndRestoreRebindPreserve429(t *testing.T) {
	proxies := []string{"http://10.0.0.1:1001", "http://10.0.0.2:1002"}
	transports := makeTestTransportPool(t, proxies)
	keys, err := nodePool([]string{"go-key-1", "go-key-2"}, transports, 15*time.Second, nil, false)
	if err != nil {
		t.Fatalf("nodePool: %v", err)
	}

	resp429Short := &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": []string{"120"}}}
	resp429Long := &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": []string{"300"}}}
	keys.MarkFailure(keys.nodes[0], resp429Short, nil)
	keys.MarkFailure(keys.nodes[1], resp429Long, nil)

	// RestoreProxy and RebindProxy must NOT wipe 429 rateLimitedUntil.
	keys.RebindProxy(0)
	keys.RestoreProxy(0)

	cursor := keys.CursorFor("session-1")
	if got := cursor.Next(); got != nil {
		t.Fatalf("nodeCursor.Next() = %s, want nil when all keys are 429", got.key)
	}
	nextAt := keys.NextAvailableAfter(time.Now().UTC())
	remaining := time.Until(nextAt)
	if remaining < 100*time.Second || remaining > 130*time.Second {
		t.Fatalf("NextAvailableAfter remaining = %s, want ~120s", remaining)
	}
}

func TestAnonymousMarkSuccessWithoutLatencyDoesNotBeatMeasuredFastProxy(t *testing.T) {
	proxies := []string{
		"http://10.0.0.1:1001", // index 0: sticky start (fails)
		"http://10.0.0.2:2001", // index 1: catalog-refresh MarkSuccess (latency = 0)
		"http://10.0.0.3:3001", // index 2: measured fast proxy (150ms)
	}
	transports := makeTestTransportPool(t, proxies)
	pool := anonymousPool(true, transports, 15*time.Second, anonymousBackoff{})

	pool.MarkSuccess(pool.nodes[1]) // latency == 0 (unmeasured)
	pool.MarkSuccessWithLatency(pool.nodes[2], 150*time.Millisecond)

	cursor := anonymousCursor{pool: pool, start: 0}
	first := cursor.Next()
	cursor.MarkHostFailed(first)

	second := cursor.Next()
	if second == nil || second.proxy.name != proxies[2] {
		t.Fatalf("second = %v, want measured fast proxy %s (not unmeasured 0ms %s)", second, proxies[2], proxies[1])
	}
}

func TestResourcesExposeBlockedUntilFor403Proxy(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "opencode", "config.json")
	cfg := config.DefaultConfig()
	cfg.Anonymous = true
	cfg.Proxies = []string{"http://10.0.0.1:1001", "http://10.0.0.2:1002"}
	cfg.WebUI.Enabled = false

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	ctl, err := RuntimeManagerWithOptions(ctx, RuntimeOptions{
		SidecarPrefix: prefix,
		Persist:       func(config.Config) error { return nil },
		Reload:        func() (config.Config, error) { return cfg, nil },
	}, cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), telemetry.Monitor(), telemetry.LogHub(100), config.SecretRedactor(), &slog.LevelVar{}, nil)
	if err != nil {
		t.Fatalf("RuntimeManagerWithOptions: %v", err)
	}
	defer ctl.Shutdown()

	rt := ctl.current.Load()
	blockUntil := time.Now().UTC().Add(15 * time.Minute).Truncate(time.Second)
	rt.gateway.transports.items[0].markBlocked(blockUntil)

	snap := ctl.Resources()
	if snap.AnonymousPool == nil || snap.AnonymousPool.Blocked403 != 1 {
		t.Fatalf("expected AnonymousPool.Blocked403 = 1, got %+v", snap.AnonymousPool)
	}
	if len(snap.Proxies) < 2 || snap.Proxies[0].BlockedUntil == nil || !snap.Proxies[0].BlockedUntil.Equal(blockUntil) {
		t.Fatalf("expected Proxies[0].BlockedUntil = %v, got %+v", blockUntil, snap.Proxies)
	}
	if snap.Proxies[1].BlockedUntil != nil {
		t.Fatalf("expected unblocked Proxies[1].BlockedUntil = nil, got %v", snap.Proxies[1].BlockedUntil)
	}
}
