package freekit

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestClassifyUpstreamErrorsAndRetryAfter(t *testing.T) {
	now := time.Date(2026, 5, 10, 18, 0, 0, 0, time.UTC)
	maxCap := 5 * time.Minute

	// Integer Retry-After.
	if d, ok := ParseRetryAfter("42", nil, now, maxCap); !ok || d != 42*time.Second {
		t.Fatalf("ParseRetryAfter int = (%v, %v), want (42s, true)", d, ok)
	}
	// Clamped to maxCap.
	if d, ok := ParseRetryAfter("9999", nil, now, maxCap); !ok || d != maxCap {
		t.Fatalf("ParseRetryAfter clamp = (%v, %v), want (%v, true)", d, ok, maxCap)
	}
	// HTTP-date Retry-After.
	httpDate := now.Add(90 * time.Second).UTC().Format(http.TimeFormat)
	if d, ok := ParseRetryAfter(httpDate, nil, now, maxCap); !ok || d != 90*time.Second {
		t.Fatalf("ParseRetryAfter HTTP-date = (%v, %v), want (90s, true)", d, ok)
	}
	// Google RetryInfo in JSON body.
	googleBody := []byte(`{"error":{"code":429,"status":"RESOURCE_EXHAUSTED","details":[{"@type":"type.googleapis.com/google.rpc.RetryInfo","retryDelay":"38s"}]}}`)
	if d, ok := ParseRetryAfter("", googleBody, now, maxCap); !ok || d != 38*time.Second {
		t.Fatalf("ParseRetryAfter RetryInfo = (%v, %v), want (38s, true)", d, ok)
	}

	// Gemini _per_day RPD vs token_count TPM.
	gemRPD := []byte(`{"error":{"code":429,"message":"Quota exceeded for quota metric 'Generate Requests' and limit 'GenerateRequestsPerDayPerProjectPerModel-FreeTier' (requests_per_day)","details":[{"@type":"type.googleapis.com/google.rpc.ErrorInfo","metadata":{"quota_metric":"generativelanguage.googleapis.com/generate_content_free_tier_requests","quota_id":"GenerateRequestsPerDayPerProjectPerModel_per_day"}}]}}`)
	ceRPD := ClassifyUpstreamError(ProviderGemini, 429, nil, gemRPD, now, maxCap)
	if ceRPD.Class != ErrClassQuotaExhausted || !ceRPD.DailyQuota || ceRPD.ModelScoped {
		t.Fatalf("Gemini RPD classify = %+v, want ErrClassQuotaExhausted DailyQuota=true ModelScoped=false", ceRPD)
	}
	laLoc, _ := time.LoadLocation("America/Los_Angeles")
	laMidnight := ceRPD.ResetsAt.In(laLoc)
	if laMidnight.Hour() != 0 || laMidnight.Minute() != 0 {
		t.Fatalf("Gemini RPD ResetsAt = %v, want midnight America/Los_Angeles", laMidnight)
	}

	gemTPM := []byte(`{"error":{"code":429,"message":"Quota exceeded for token_count per minute"}}`)
	ceTPM := ClassifyUpstreamError(ProviderGemini, 429, nil, gemTPM, now, maxCap)
	if ceTPM.Class != ErrClassRateLimited || ceTPM.DailyQuota || !ceTPM.ModelScoped {
		t.Fatalf("Gemini TPM classify = %+v, want ErrClassRateLimited ModelScoped=true", ceTPM)
	}

	// 413 Payload Too Large -> non-retryable, never cools key.
	ce413 := ClassifyUpstreamError(ProviderNvidiaNIM, 413, nil, []byte(`{"error":{"message":"Request too large: Requested > Limit"}}`), now, maxCap)
	if ce413.Class != ErrClassPayloadTooLarge || ce413.Retryable || ce413.PenalizeKey {
		t.Fatalf("413 classify = %+v, want non-retryable PayloadTooLarge", ce413)
	}

	// OpenRouter 402 vs 404 data policy.
	ceOR402 := ClassifyUpstreamError(ProviderOpenRouter, 402, nil, []byte(`{"error":{"message":"Insufficient credits"}}`), now, maxCap)
	if ceOR402.Class != ErrClassQuotaExhausted || !ceOR402.Retryable || !ceOR402.PenalizeKey {
		t.Fatalf("OpenRouter 402 classify = %+v", ceOR402)
	}
	ceOR404 := ClassifyUpstreamError(ProviderOpenRouter, 404, nil, []byte(`{"error":{"message":"No endpoints found matching your data policy"}}`), now, maxCap)
	if ceOR404.Class != ErrClassForbidden || !ceOR404.Retryable || !ceOR404.PenalizeKey || ceOR404.RetryAfter != 10*time.Minute {
		t.Fatalf("OpenRouter 404 data policy classify = %+v, want retryable 10m cooldown", ceOR404)
	}

	// NVIDIA 400 Function ... DEGRADED -> ModelScoped ErrClassModelCapacity.
	ceNV := ClassifyUpstreamError(ProviderNvidiaNIM, 400, nil, []byte(`{"status":400,"title":"Function 'abc' is DEGRADED"}`), now, maxCap)
	if ceNV.Class != ErrClassModelCapacity || !ceNV.Retryable || !ceNV.ModelScoped {
		t.Fatalf("NVIDIA DEGRADED classify = %+v", ceNV)
	}

	// Cloudflare 10K Neuron midnight UTC.
	ceCF := ClassifyUpstreamError(ProviderCloudflare, 429, nil, []byte(`{"errors":[{"code":4006,"message":"Daily free allocation of 10000 neurons exceeded"}]}`), now, maxCap)
	if ceCF.Class != ErrClassQuotaExhausted || !ceCF.DailyQuota || ceCF.ResetsAt.UTC().Hour() != 0 {
		t.Fatalf("Cloudflare Neuron classify = %+v", ceCF)
	}

	// x-ratelimit-reset header.
	h := http.Header{}
	h.Set("x-ratelimit-reset-requests", "12s")
	ceRL := ClassifyUpstreamError(ProviderNvidiaNIM, 429, h, []byte(`{"error":{"message":"rate limit"}}`), now, maxCap)
	if ceRL.RetryAfter != 12*time.Second {
		t.Fatalf("x-ratelimit-reset-requests = %v, want 12s", ceRL.RetryAfter)
	}
}

func TestKeyPoolDualGranularityAuthInvalidationAndCircuitBreaker(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	res := DefaultResilienceConfig()
	res.AuthFailureThreshold = 2
	res.CBFailureThreshold = 3
	res.CBResetSec = 30

	pool := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderGemini,
		Strategy:   StrategyRoundRobin,
		Keys: []KeyConfig{
			{ID: "k1", Name: "Key 1", APIKey: "AIza-1"},
			{ID: "k2", Name: "Key 2", APIKey: "AIza-2"},
		},
		Resilience:    &res,
		ResetTimezone: "America/Los_Angeles",
		Now:           func() time.Time { return now },
	})
	defer pool.Close()

	// 1. Dual-granularity: 429 on (k1, gemini-3.5-flash-lite) leaves (k1, gemma-4-31b-it) unblocked and rotates flash-lite to k2.
	pool.RecordFailure("k1", "gemini-3.5-flash-lite", ClassifiedError{
		Class: ErrClassRateLimited, Retryable: true, PenalizeKey: true, ModelScoped: true, RetryAfter: 30 * time.Second, Message: "rpm limit",
	})
	candsFlash, _ := pool.AcquireOrder(AcquireOptions{Model: "gemini-3.5-flash-lite"})
	if len(candsFlash) != 1 || candsFlash[0].ID != "k2" {
		t.Fatalf("flash-lite candidates = %+v, want only k2", candsFlash)
	}
	candsGemma, _ := pool.AcquireOrder(AcquireOptions{Model: "gemma-4-31b-it"})
	if len(candsGemma) != 2 {
		t.Fatalf("gemma candidates = %d, want 2 (k1 must remain unblocked for other models)", len(candsGemma))
	}

	// 2. 2-strike auth invalidation + ReenableKey.
	pool.ClearCooldown("k1", "")
	pool.RecordFailure("k1", "", ClassifiedError{Class: ErrClassAuth, Retryable: true, PenalizeKey: true, Message: "401"})
	if snap := pool.KeySnapshots()[0]; snap.Status == "auth_error" {
		t.Fatal("1st auth failure should not permanently invalidate key yet")
	}
	pool.RecordFailure("k1", "", ClassifiedError{Class: ErrClassAuth, Retryable: true, PenalizeKey: true, Message: "401"})
	if snap := pool.KeySnapshots()[0]; snap.Status != "auth_error" {
		t.Fatalf("after 2nd auth failure status = %q, want auth_error", snap.Status)
	}
	if !pool.ReenableKey("k1") {
		t.Fatal("ReenableKey returned false")
	}
	if snap := pool.KeySnapshots()[0]; snap.Status != "ok" {
		t.Fatalf("after ReenableKey status = %q, want ok", snap.Status)
	}

	// 3. Circuit breaker open -> half-open -> closed.
	for i := 0; i < 3; i++ {
		pool.RecordFailure("k2", "", ClassifiedError{Class: ErrClassUnavailable, Retryable: true, PenalizeKey: true, Message: "503"})
	}
	if snap := pool.KeySnapshots()[1]; snap.Status != "circuit_open" {
		t.Fatalf("CB status = %q, want circuit_open", snap.Status)
	}
	candsAfterCB, _ := pool.AcquireOrder(AcquireOptions{Model: "gemini-3.5-flash-lite"})
	if len(candsAfterCB) != 1 || candsAfterCB[0].ID != "k1" {
		t.Fatalf("expected k2 skipped while CB open, got %+v", candsAfterCB)
	}

	// Advance past CBResetSec -> half_open allows 1 probe, success closes CB.
	now = now.Add(31 * time.Second)
	rel, ok := pool.AcquireSlot("k2", "gemini-3.5-flash-lite")
	if !ok {
		t.Fatal("expected k2 half-open probe slot to succeed after CBResetSec")
	}
	// Second concurrent attempt while half-open probe in flight must not get k2.
	if _, ok2 := pool.AcquireSlot("k2", "gemini-3.5-flash-lite"); ok2 {
		t.Fatal("expected half-open to admit only 1 probe in flight")
	}
	rel()
	pool.RecordSuccess("k2", "gemini-3.5-flash-lite")
	if snap := pool.KeySnapshots()[1]; snap.Status != "ok" {
		t.Fatalf("after half-open success status = %q, want ok", snap.Status)
	}
}

func TestKeyPoolNvidiaRPMSlotAndConcurrencyAndAllKeysCapped429(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	pool := NewKeyPool(KeyPoolOptions{
		ProviderID:     ProviderNvidiaNIM,
		Strategy:       StrategyFillFirst,
		Keys:           []KeyConfig{{ID: "nv1", APIKey: "nvapi-1"}, {ID: "nv2", APIKey: "nvapi-2"}},
		DefaultRPM:     40,
		MaxConcurrency: 6,
		Now:            func() time.Time { return now },
	})
	defer pool.Close()

	// Saturate concurrency=6 on nv1 non-blockingly.
	releases := make([]func(), 0, 6)
	for i := 0; i < 6; i++ {
		rel, ok := pool.AcquireSlot("nv1", "nvidia/nemotron-3-ultra-550b-a55b")
		if !ok {
			t.Fatalf("slot %d failed unexpectedly", i)
		}
		releases = append(releases, rel)
	}
	if _, ok := pool.AcquireSlot("nv1", "nvidia/nemotron-3-ultra-550b-a55b"); ok {
		t.Fatal("expected 7th concurrent slot on nv1 to fail non-blockingly")
	}
	// nv2 is still eligible in AcquireOrder while nv1 is saturated.
	cands, wait := pool.AcquireOrder(AcquireOptions{Model: "nvidia/nemotron-3-ultra-550b-a55b"})
	if wait != 0 || len(cands) != 1 || cands[0].ID != "nv2" {
		t.Fatalf("expected immediate rotation to nv2, got cands=%+v wait=%v", cands, wait)
	}
	for _, r := range releases {
		r()
	}

	// Exhaust 40 RPM on both nv1 (6 already used, 34 more) and nv2 (40 used) -> AllCappedRetryAfter > 0.
	for i := 0; i < 34; i++ {
		rel, ok := pool.AcquireSlot("nv1", "nvidia/nemotron-3-ultra-550b-a55b")
		if !ok {
			t.Fatalf("nv1 rpm slot %d failed", i)
		}
		rel()
	}
	for i := 0; i < 40; i++ {
		rel, ok := pool.AcquireSlot("nv2", "nvidia/nemotron-3-ultra-550b-a55b")
		if !ok {
			t.Fatalf("nv2 rpm slot %d failed", i)
		}
		rel()
	}
	cands, retryAfter := pool.AcquireOrder(AcquireOptions{Model: "nvidia/nemotron-3-ultra-550b-a55b"})
	if len(cands) != 0 || retryAfter <= 0 {
		t.Fatalf("TestAllKeysCapped429: expected 0 candidates & positive retryAfter, got len=%d retryAfter=%v", len(cands), retryAfter)
	}
	if pool.AllCappedRetryAfter("nvidia/nemotron-3-ultra-550b-a55b", nil, false) <= 0 {
		t.Fatal("AllCappedRetryAfter expected > 0")
	}
}

func TestQuotaGroupDailyBudgetAndPersistence(t *testing.T) {
	dir := t.TempDir()
	stateFile := filepath.Join(dir, "openrouter_state.json")

	// OpenRouter UTC midnight test.
	nowOR := time.Date(2026, 5, 10, 23, 50, 0, 0, time.UTC)
	orPool := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderOpenRouter,
		Strategy:   StrategyRoundRobin,
		Keys: []KeyConfig{
			{ID: "or-k1", APIKey: "sk-or-1", AccountID: "acct-shared", QuotaGroup: "acct-shared"},
			{ID: "or-k2", APIKey: "sk-or-2", AccountID: "acct-shared", QuotaGroup: "acct-shared"},
			{ID: "or-k3", APIKey: "sk-or-3", AccountID: "acct-other", QuotaGroup: "acct-other"},
		},
		DailyLimit:    2,
		ResetTimezone: "UTC",
		StatePath:     stateFile,
		Now:           func() time.Time { return nowOR },
		DebounceDelay: 5 * time.Millisecond,
	})

	// Shared group consumes 1 shared limit across or-k1 and or-k2.
	orPool.RecordSuccess("or-k1", "openrouter/free")
	orPool.RecordSuccess("or-k2", "openrouter/free")
	cands, _ := orPool.AcquireOrder(AcquireOptions{Model: "openrouter/free"})
	if len(cands) != 1 || cands[0].ID != "or-k3" {
		t.Fatalf("shared quota group exhausted must bench both or-k1 & or-k2, got %+v", cands)
	}
	if err := orPool.SaveState(); err != nil {
		t.Fatalf("SaveState failed: %v", err)
	}
	orPool.Close()

	// Reload from disk across restart before UTC midnight -> limit still enforced!
	orPool2 := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderOpenRouter,
		Strategy:   StrategyRoundRobin,
		Keys: []KeyConfig{
			{ID: "or-k1", APIKey: "sk-or-1", QuotaGroup: "acct-shared"},
			{ID: "or-k2", APIKey: "sk-or-2", QuotaGroup: "acct-shared"},
			{ID: "or-k3", APIKey: "sk-or-3", QuotaGroup: "acct-other"},
		},
		DailyLimit:    2,
		ResetTimezone: "UTC",
		StatePath:     stateFile,
		Now:           func() time.Time { return nowOR },
	})
	defer orPool2.Close()

	cands2, _ := orPool2.AcquireOrder(AcquireOptions{Model: "openrouter/free"})
	if len(cands2) != 1 || cands2[0].ID != "or-k3" {
		t.Fatalf("persisted quota group cap lost after restart: %+v", cands2)
	}

	// Cross 00:00 UTC -> daily budget resets automatically.
	nowOR = time.Date(2026, 5, 11, 0, 0, 1, 0, time.UTC)
	candsReset, _ := orPool2.AcquireOrder(AcquireOptions{Model: "openrouter/free"})
	if len(candsReset) != 3 {
		t.Fatalf("expected all 3 keys active after 00:00 UTC reset, got %d", len(candsReset))
	}

	// Gemini America/Los_Angeles midnight reset check.
	// 2026-05-10 23:55 PDT == 2026-05-11 06:55 UTC (PDT is UTC-7).
	laLoc, err := time.LoadLocation("America/Los_Angeles")
	if err != nil {
		t.Fatal(err)
	}
	nowGem := time.Date(2026, 5, 10, 23, 55, 0, 0, laLoc)
	gemPool := NewKeyPool(KeyPoolOptions{
		ProviderID:    ProviderGemini,
		Keys:          []KeyConfig{{ID: "g1", APIKey: "AIza-1", QuotaGroup: "proj-1"}},
		DailyLimit:    1,
		ResetTimezone: "America/Los_Angeles",
		Now:           func() time.Time { return nowGem },
	})
	defer gemPool.Close()
	gemPool.RecordSuccess("g1", "gemini-3.5-flash-lite")

	// Crossing 00:00 UTC is NOT midnight LA, so still capped!
	nowGem = nowGem.Add(2 * time.Minute)
	if c, ra := gemPool.AcquireOrder(AcquireOptions{Model: "gemini-3.5-flash-lite"}); len(c) != 0 || ra <= 0 {
		t.Fatalf("expected Gemini still capped before midnight LA: len=%d ra=%v", len(c), ra)
	}
	// Crossing 00:00 America/Los_Angeles -> resets!
	nowGem = time.Date(2026, 5, 11, 0, 1, 0, 0, laLoc)
	if c, _ := gemPool.AcquireOrder(AcquireOptions{Model: "gemini-3.5-flash-lite"}); len(c) != 1 {
		t.Fatalf("expected Gemini reset after midnight America/Los_Angeles, got %d", len(c))
	}
}

func TestSessionAffinityAndAttemptCapAndSharedHub(t *testing.T) {
	keys := make([]KeyConfig, 12)
	for i := range keys {
		keys[i] = KeyConfig{ID: string(rune('a'+i)) + "-key", APIKey: "k-" + string(rune('a'+i))}
	}
	pool := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderNvidiaNIM,
		Strategy:   StrategySessionSticky,
		Keys:       keys,
	})
	defer pool.Close()

	c1, _ := pool.AcquireOrder(AcquireOptions{Model: "openai/gpt-oss-120b", SessionID: "session-alpha"})
	c2, _ := pool.AcquireOrder(AcquireOptions{Model: "openai/gpt-oss-120b", SessionID: "session-alpha"})
	if len(c1) != 8 {
		t.Fatalf("expected attempt cap min(12, 8) = 8, got %d", len(c1))
	}
	if c1[0].ID != c2[0].ID {
		t.Fatalf("session_sticky did not reuse pinned key: %q vs %q", c1[0].ID, c2[0].ID)
	}

	// Verify a different session picks a different primary key among 12 keys.
	rotatedDifferent := false
	for _, sid := range []string{"session-beta", "session-gamma", "session-delta", "session-epsilon"} {
		other, _ := pool.AcquireOrder(AcquireOptions{Model: "openai/gpt-oss-120b", SessionID: sid})
		if other[0].ID != c1[0].ID {
			rotatedDifferent = true
			break
		}
	}
	if !rotatedDifferent {
		t.Fatal("expected distinct session IDs to rotate across keys")
	}

	// SharedHub cross-provider cooldown aggregation & bulk clear.
	hub, err := NewSharedHub(nil, DefaultResilienceConfig())
	if err != nil {
		t.Fatal(err)
	}
	defer hub.Close()
	hub.RegisterPool(ProviderNvidiaNIM, pool)

	pool.RecordFailure("a-key", "nvidia/nemotron-3-ultra-550b-a55b", ClassifiedError{
		Class: ErrClassRateLimited, Retryable: true, PenalizeKey: true, ModelScoped: true, RetryAfter: 45 * time.Second, Message: "429",
	})
	cds := hub.AllCooldowns()
	if len(cds) != 1 || cds[0].ProviderID != ProviderNvidiaNIM || cds[0].KeyID != "a-key" {
		t.Fatalf("SharedHub AllCooldowns = %+v", cds)
	}
	cleared := hub.ClearCooldowns("", "", "")
	if cleared != 1 || len(hub.AllCooldowns()) != 0 {
		t.Fatalf("SharedHub ClearCooldowns = %d, remaining = %d", cleared, len(hub.AllCooldowns()))
	}

	// Verify weighted and least_used strategies distribute as expected.
	wPool := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderNvidiaNIM,
		Strategy:   StrategyWeighted,
		Keys: []KeyConfig{
			{ID: "heavy", APIKey: "k-h", Weight: 3},
			{ID: "light", APIKey: "k-l", Weight: 1},
		},
	})
	defer wPool.Close()
	counts := map[string]int{}
	for i := 0; i < 4; i++ {
		c, _ := wPool.AcquireOrder(AcquireOptions{})
		counts[c[0].ID]++
	}
	if counts["heavy"] != 3 || counts["light"] != 1 {
		t.Fatalf("weighted distribution = %v, want heavy=3 light=1", counts)
	}

	// Verify least_used & least_remaining strategies.
	luPool := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderNvidiaNIM,
		Strategy:   StrategyLeastUsed,
		Keys: []KeyConfig{
			{ID: "k1", APIKey: "k-1", QuotaGroup: "g1"},
			{ID: "k2", APIKey: "k-2", QuotaGroup: "g2"},
		},
		DailyLimit: 10,
	})
	defer luPool.Close()
	rel, ok := luPool.AcquireSlot("k1", "meta/llama-3.3-70b-instruct")
	if !ok {
		t.Fatal("AcquireSlot k1 failed")
	}
	luCands, _ := luPool.AcquireOrder(AcquireOptions{})
	if len(luCands) == 0 || luCands[0].ID != "k2" {
		t.Fatalf("least_used picked %+v, want k2 first while k1 has slot", luCands)
	}
	rel()

	lrPool := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderOpenRouter,
		Strategy:   StrategyLeastRemaining,
		Keys: []KeyConfig{
			{ID: "k1", APIKey: "k-1", QuotaGroup: "g1"},
			{ID: "k2", APIKey: "k-2", QuotaGroup: "g2"},
		},
		DailyLimit: 10,
	})
	defer lrPool.Close()
	lrPool.RecordSuccess("k1", "openrouter/free")
	lrPool.RecordSuccess("k1", "openrouter/free")
	lrCands, _ := lrPool.AcquireOrder(AcquireOptions{})
	if len(lrCands) != 2 || lrCands[0].ID != "k2" {
		t.Fatalf("least_remaining picked %+v, want k2 (10 remaining) before k1 (8 remaining)", lrCands)
	}
}

// TestCooldownSnapshotDeduplicatesQuotaGroupRows pins the snapshot shape: a
// group cooldown is one row per quota group, not one row per key in the group.
func TestCooldownSnapshotDeduplicatesQuotaGroupRows(t *testing.T) {
	now := time.Date(2026, 5, 10, 12, 0, 0, 0, time.UTC)
	pool := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderNvidiaNIM,
		Keys: []KeyConfig{
			{ID: "g1", APIKey: "nvapi-1", QuotaGroup: "shared"},
			{ID: "g2", APIKey: "nvapi-2", QuotaGroup: "shared"},
		},
		Now: func() time.Time { return now },
	})
	defer pool.Close()

	pool.mu.Lock()
	group, ok := pool.quotaGroups["shared"]
	if !ok {
		group = &groupQuotaState{}
		pool.quotaGroups["shared"] = group
	}
	group.Cooldown = &cooldownEntry{Until: now.Add(2 * time.Minute), Reason: "quota_group_exhausted"}
	pool.mu.Unlock()

	groupRows := 0
	for _, item := range pool.CooldownSnapshot() {
		if item.Scope != "quota_group" {
			continue
		}
		groupRows++
		if item.QuotaGroup != "shared" {
			t.Fatalf("quota_group row = %+v, want group shared", item)
		}
	}
	if groupRows != 1 {
		t.Fatalf("quota_group rows = %d, want exactly 1 for the shared group", groupRows)
	}
}

// TestSaveStateKeepsDirtyOnWriteFailure pins H10: the dirty flag may only be
// cleared after the atomic write succeeded, otherwise a transient write error
// silently loses the counters and the next tick believes they are persisted.
func TestSaveStateKeepsDirtyOnWriteFailure(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "blocker")
	if err := os.WriteFile(blocker, []byte("not a directory"), 0o600); err != nil {
		t.Fatalf("write blocker: %v", err)
	}

	pool := NewKeyPool(KeyPoolOptions{
		ProviderID:    ProviderNvidiaNIM,
		Keys:          []KeyConfig{{ID: "k1", APIKey: "nvapi-1"}},
		StatePath:     filepath.Join(blocker, "state.json"),
		DebounceDelay: time.Minute,
	})
	defer pool.Close()
	pool.RecordSuccess("k1", "model")

	if err := pool.SaveState(); err == nil {
		t.Fatal("SaveState must fail when the state directory cannot be created")
	}
	pool.mu.Lock()
	dirty := pool.dirty
	pool.mu.Unlock()
	if !dirty {
		t.Fatal("a failed save must leave the pool dirty so a retry can persist it")
	}
}

func TestKeyPoolPersistsAndRestoresDailyGroupCooldown(t *testing.T) {
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	statePath := filepath.Join(t.TempDir(), "openrouter_state.json")
	keys := []KeyConfig{
		{ID: "k1", APIKey: "sk-or-1", QuotaGroup: "g1"},
		{ID: "k2", APIKey: "sk-or-2", QuotaGroup: "g2"},
	}
	pool := NewKeyPool(KeyPoolOptions{
		ProviderID:    ProviderOpenRouter,
		Keys:          keys,
		StatePath:     statePath,
		Now:           func() time.Time { return now },
		DebounceDelay: time.Minute,
	})
	ce := ClassifyUpstreamError(
		ProviderOpenRouter,
		http.StatusTooManyRequests,
		nil,
		[]byte(`{"error":{"message":"Rate limit exceeded: free-models-per-day"}}`),
		now,
		5*time.Minute,
	)
	pool.RecordFailure("k1", "openrouter/free", ce)
	if err := pool.SaveState(); err != nil {
		t.Fatalf("SaveState failed: %v", err)
	}
	pool.Close()

	// Reload before midnight -> g1 daily cooldown MUST survive restart and k1 must be skipped.
	reloaded := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderOpenRouter,
		Keys:       keys,
		StatePath:  statePath,
		Now:        func() time.Time { return now.Add(time.Hour) },
	})
	defer reloaded.Close()

	cands, _ := reloaded.AcquireOrder(AcquireOptions{Model: "openrouter/free"})
	if len(cands) != 1 || cands[0].ID != "k2" {
		t.Fatalf("after restart with active daily cooldown, candidates = %+v, want only k2", cands)
	}

	// Reload after midnight -> expired cooldown MUST NOT block k1.
	afterReset := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderOpenRouter,
		Keys:       keys,
		StatePath:  statePath,
		Now:        func() time.Time { return NextMidnightUTC(now).Add(time.Minute) },
	})
	defer afterReset.Close()

	candsAfter, _ := afterReset.AcquireOrder(AcquireOptions{Model: "openrouter/free"})
	if len(candsAfter) != 2 {
		t.Fatalf("after midnight reset, candidates = %+v, want both keys eligible", candsAfter)
	}

	// Clearing a persisted daily group cooldown must schedule persistence so Close()+reload does not resurrect it.
	reloaded2 := NewKeyPool(KeyPoolOptions{
		ProviderID:    ProviderOpenRouter,
		Keys:          keys,
		StatePath:     statePath,
		Now:           func() time.Time { return now.Add(time.Hour) },
		DebounceDelay: time.Minute,
	})
	if cleared := reloaded2.ClearCooldown("k1", ""); cleared == 0 {
		t.Fatal("expected ClearCooldown to clear persisted daily cooldown")
	}
	reloaded2.Close()

	afterClear := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderOpenRouter,
		Keys:       keys,
		StatePath:  statePath,
		Now:        func() time.Time { return now.Add(time.Hour) },
	})
	defer afterClear.Close()
	candsCleared, _ := afterClear.AcquireOrder(AcquireOptions{Model: "openrouter/free"})
	if len(candsCleared) != 2 {
		t.Fatalf("after ClearCooldown + restart, candidates = %+v, want both keys eligible", candsCleared)
	}
}

func TestKeyPoolSaveStateAndCloseSerializedByPersistMu(t *testing.T) {
	statePath := filepath.Join(t.TempDir(), "nvidia_nim_state.json")
	pool := NewKeyPool(KeyPoolOptions{
		ProviderID:    ProviderNvidiaNIM,
		Keys:          []KeyConfig{{ID: "k1", APIKey: "nvapi-1", QuotaGroup: "g1"}},
		StatePath:     statePath,
		DebounceDelay: time.Millisecond,
	})

	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		pool.RecordSuccess("k1", "meta/llama-3.3-70b-instruct")
		wg.Add(1)
		go func() {
			defer wg.Done()
			_ = pool.SaveState()
		}()
	}
	wg.Wait()
	pool.Close()

	data, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatalf("ReadFile state: %v", err)
	}
	var saved persistedPoolState
	if err := json.Unmarshal(data, &saved); err != nil {
		t.Fatalf("Unmarshal state: %v", err)
	}
	if got := saved.QuotaGroups["g1"].Used; got != 20 {
		t.Fatalf("persisted Used = %d, want 20 (latest generation)", got)
	}

	// Compile-time pin that persistMu exists and is usable.
	pool.persistMu.Lock()
	pool.persistMu.Unlock()
}

func TestKeyPoolReenableAuthOnlyPreservesInference429Cooldown(t *testing.T) {
	now := time.Date(2026, 12, 12, 8, 0, 0, 0, time.UTC)
	pool := NewKeyPool(KeyPoolOptions{
		ProviderID: ProviderNvidiaNIM,
		Keys:       []KeyConfig{{ID: "k1", APIKey: "nvapi-1"}},
		Now:        func() time.Time { return now },
	})
	defer pool.Close()

	pool.RecordFailure("k1", "meta/llama-3.3-70b-instruct", ClassifiedError{
		Class: ErrClassRateLimited, Retryable: true, PenalizeKey: true, ModelScoped: true, RetryAfter: 90 * time.Second, Message: "429",
	})
	pool.RecordFailure("k1", "", ClassifiedError{
		Class: ErrClassAuth, Retryable: true, PenalizeKey: true, Message: "401 #1",
	})
	pool.RecordFailure("k1", "", ClassifiedError{
		Class: ErrClassAuth, Retryable: true, PenalizeKey: true, Message: "401 #2",
	})

	if !pool.ReenableAuthOnly("k1") {
		t.Fatal("ReenableAuthOnly returned false for existing key")
	}

	// Auth invalidation cleared (other models usable), while model 429 cooldown remains intact.
	candsOther, _ := pool.AcquireOrder(AcquireOptions{Model: "other-model"})
	if len(candsOther) != 1 || candsOther[0].ID != "k1" {
		t.Fatalf("expected k1 eligible for non-rate-limited model after ReenableAuthOnly, got %+v", candsOther)
	}
	candsRL, wait := pool.AcquireOrder(AcquireOptions{Model: "meta/llama-3.3-70b-instruct"})
	if len(candsRL) != 0 || wait <= 0 {
		t.Fatalf("expected model 429 cooldown preserved after ReenableAuthOnly, got cands=%+v wait=%v", candsRL, wait)
	}
}
