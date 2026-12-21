package freekit

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"math"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"unified2api/internal/fsutil"
	"unified2api/internal/proxyintel"
	"unified2api/internal/security"
)

const (
	// MaxAttemptsPerRequest bounds key failover attempts per client request.
	MaxAttemptsPerRequest = 8

	cbStateClosed   = "closed"
	cbStateDegraded = "degraded"
	cbStateOpen     = "open"
	cbStateHalfOpen = "half_open"

	maxSessionPins = 4096
)

// KeyPoolOptions configures a per-provider KeyPool.
type KeyPoolOptions struct {
	ProviderID     string
	Strategy       string
	Keys           []KeyConfig
	DefaultRPM     int
	MaxConcurrency int
	DailyLimit     int
	ResetTimezone  string
	Resilience     *ResilienceConfig
	GetResilience  func() ResilienceConfig
	StatePath      string
	Now            func() time.Time
	DebounceDelay  time.Duration
}

// AcquireOptions parameterizes key selection for one gateway request.
type AcquireOptions struct {
	Model         string
	SessionID     string
	AllowedKeyIDs []string
	ScopeEnforced bool
}

type cooldownEntry struct {
	Until  time.Time
	Reason string
	Steps  int
}

type groupQuotaState struct {
	Used     int       `json:"used"`
	Limit    int       `json:"limit,omitempty"`
	ResetsAt time.Time `json:"resets_at"`
	Cooldown *cooldownEntry
}

type persistedGroupQuota struct {
	Used     int       `json:"used"`
	Limit    int       `json:"limit,omitempty"`
	ResetsAt time.Time `json:"resets_at"`
	Cooldown time.Time `json:"cooldown,omitempty"`
}

type persistedPoolState struct {
	ProviderID  string                         `json:"provider_id"`
	QuotaGroups map[string]persistedGroupQuota `json:"quota_groups"`
	UpdatedAt   time.Time                      `json:"updated_at"`
}

type keyRuntimeState struct {
	cfg                   KeyConfig
	keyCooldown           *cooldownEntry
	modelCooldowns        map[string]*cooldownEntry
	authFailures          int
	authInvalidated       bool
	cbState               string
	cbFailures            int
	cbOpenUntil           time.Time
	halfOpenProbeInFlight bool
	rpmTimestamps         []time.Time
	inFlight              int
	totalUsed             uint64
	swrrCurrentWeight     int
	lastError             string
}

type sessionPinEntry struct {
	keyID  string
	lastAt time.Time
}

// KeyPool manages key selection, non-blocking RPM/concurrency slots,
// dual-granularity cooldowns, grouped daily quotas, and circuit breaking.
type KeyPool struct {
	persistMu      sync.Mutex
	mu             sync.Mutex
	providerID     string
	strategy       string
	defaultRPM     int
	maxConcurrency int
	dailyLimit     int
	resetTimezone  string
	resilience     ResilienceConfig
	getResilience  func() ResilienceConfig
	statePath      string
	nowFn          func() time.Time
	debounceDelay  time.Duration

	keys        []*keyRuntimeState
	byID        map[string]*keyRuntimeState
	quotaGroups map[string]*groupQuotaState
	sessionPins map[string]sessionPinEntry
	rrCursor    uint64

	dirty     bool
	dirtyGen  uint64
	saveTimer *time.Timer
	closed    bool
	saveWg    sync.WaitGroup
}

// NewKeyPool creates a thread-safe KeyPool and restores persisted daily counters when present.
func NewKeyPool(opts KeyPoolOptions) *KeyPool {
	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}
	delay := opts.DebounceDelay
	if delay <= 0 {
		delay = 500 * time.Millisecond
	}
	strategy := strings.ToLower(strings.TrimSpace(opts.Strategy))
	if strategy == "" {
		strategy = StrategyRoundRobin
	}
	res := DefaultResilienceConfig()
	if opts.Resilience != nil {
		res = opts.Resilience.Normalized()
	}
	tz := strings.TrimSpace(opts.ResetTimezone)
	if tz == "" {
		if opts.ProviderID == ProviderGemini {
			tz = "America/Los_Angeles"
		} else {
			tz = "UTC"
		}
	}

	p := &KeyPool{
		providerID:     opts.ProviderID,
		strategy:       strategy,
		defaultRPM:     opts.DefaultRPM,
		maxConcurrency: opts.MaxConcurrency,
		dailyLimit:     opts.DailyLimit,
		resetTimezone:  tz,
		resilience:     res,
		getResilience:  opts.GetResilience,
		statePath:      strings.TrimSpace(opts.StatePath),
		nowFn:          nowFn,
		debounceDelay:  delay,
		byID:           make(map[string]*keyRuntimeState),
		quotaGroups:    make(map[string]*groupQuotaState),
		sessionPins:    make(map[string]sessionPinEntry),
	}
	p.loadState()
	p.SetKeys(opts.Keys)
	return p
}

// SetKeys reconciles the pool's configured keys while preserving active
// cooldowns, auth state, and RPM/in-flight counters for unchanged key IDs.
func (p *KeyPool) SetKeys(keys []KeyConfig) {
	p.mu.Lock()
	defer p.mu.Unlock()

	nextKeys := make([]*keyRuntimeState, 0, len(keys))
	nextByID := make(map[string]*keyRuntimeState, len(keys))
	for _, raw := range keys {
		k := raw
		if k.ID == "" {
			k.ID = security.Fingerprint(k.APIKey)
		}
		if existing, ok := p.byID[k.ID]; ok {
			existing.cfg = k
			nextKeys = append(nextKeys, existing)
			nextByID[k.ID] = existing
		} else {
			st := &keyRuntimeState{
				cfg:            k,
				modelCooldowns: make(map[string]*cooldownEntry),
				cbState:        cbStateClosed,
			}
			nextKeys = append(nextKeys, st)
			nextByID[k.ID] = st
		}
		p.ensureGroupLocked(k.EffectiveQuotaGroup(), p.nowFn())
	}
	p.keys = nextKeys
	p.byID = nextByID
}

// UpdateConfig applies updated ProviderConfig strategy, limits, and keys live.
func (p *KeyPool) UpdateConfig(cfg ProviderConfig) {
	p.mu.Lock()
	if s := strings.ToLower(strings.TrimSpace(cfg.Strategy)); s != "" {
		p.strategy = s
	}
	p.defaultRPM = cfg.DefaultRPM
	p.maxConcurrency = cfg.MaxConcurrency
	p.mu.Unlock()
	p.SetKeys(cfg.Keys)
}

// SetDefaultDailyLimit updates the fallback daily request limit per QuotaGroup.
func (p *KeyPool) SetDefaultDailyLimit(limit int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if limit < 0 {
		limit = 0
	}
	p.dailyLimit = limit
}

// SetQuotaGroupLimit overrides the daily request limit for one QuotaGroup.
func (p *KeyPool) SetQuotaGroupLimit(group string, limit int) {
	group = strings.TrimSpace(group)
	if group == "" {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	g := p.ensureGroupLocked(group, p.nowFn())
	if limit < 0 {
		limit = 0
	}
	g.Limit = limit
	p.scheduleSaveLocked()
}

// AcquireOrder selects eligible keys ordered by the pool strategy (capped at
// MaxAttemptsPerRequest = 8) or returns the earliest retryAfter when all matching keys are capped.
func (p *KeyPool) AcquireOrder(opts AcquireOptions) ([]KeyConfig, time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.nowFn()
	model := strings.TrimSpace(opts.Model)
	p.refreshAllGroupsLocked(now)

	var scopedEnabled []*keyRuntimeState
	var eligible []*keyRuntimeState

	for _, ks := range p.keys {
		if !ks.cfg.IsEnabled() {
			continue
		}
		if opts.ScopeEnforced && !keyAllowedByScope(ks.cfg, opts.AllowedKeyIDs) {
			continue
		}
		scopedEnabled = append(scopedEnabled, ks)
		if p.isKeyEligibleLocked(ks, model, now) {
			eligible = append(eligible, ks)
		}
	}

	if len(eligible) == 0 {
		if len(scopedEnabled) == 0 {
			return nil, 0
		}
		return nil, p.computeRetryAfterLocked(scopedEnabled, model, now)
	}

	ordered := p.orderEligibleLocked(eligible, opts.SessionID, now, true)
	limit := len(ordered)
	if limit > MaxAttemptsPerRequest {
		limit = MaxAttemptsPerRequest
	}
	out := make([]KeyConfig, 0, limit)
	for i := 0; i < limit; i++ {
		out = append(out, ordered[i].cfg)
	}
	return out, 0
}

// AllCappedRetryAfter returns the earliest positive duration until at least one
// enabled scoped key becomes eligible, or 0 if a key is already eligible or none exist.
func (p *KeyPool) AllCappedRetryAfter(model string, allowedKeyIDs []string, scopeEnforced bool) time.Duration {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.nowFn()
	model = strings.TrimSpace(model)
	p.refreshAllGroupsLocked(now)

	var scopedEnabled []*keyRuntimeState
	for _, ks := range p.keys {
		if !ks.cfg.IsEnabled() {
			continue
		}
		if scopeEnforced && !keyAllowedByScope(ks.cfg, allowedKeyIDs) {
			continue
		}
		scopedEnabled = append(scopedEnabled, ks)
		if p.isKeyEligibleLocked(ks, model, now) {
			return 0
		}
	}
	if len(scopedEnabled) == 0 {
		return 0
	}
	return p.computeRetryAfterLocked(scopedEnabled, model, now)
}

// PoolSizeScoped returns the number of enabled keys matching scope.
func (p *KeyPool) PoolSizeScoped(allowedKeyIDs []string, scopeEnforced bool) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	count := 0
	for _, ks := range p.keys {
		if !ks.cfg.IsEnabled() {
			continue
		}
		if scopeEnforced && !keyAllowedByScope(ks.cfg, allowedKeyIDs) {
			continue
		}
		count++
	}
	return count
}

// AcquireNext dynamically picks the next eligible key not in excluded using the pool strategy.
func (p *KeyPool) AcquireNext(opts AcquireOptions, excluded map[string]bool) (KeyConfig, bool, time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.nowFn()
	model := strings.TrimSpace(opts.Model)
	p.refreshAllGroupsLocked(now)

	var scopedEnabled []*keyRuntimeState
	var eligible []*keyRuntimeState

	for _, ks := range p.keys {
		if !ks.cfg.IsEnabled() {
			continue
		}
		if opts.ScopeEnforced && !keyAllowedByScope(ks.cfg, opts.AllowedKeyIDs) {
			continue
		}
		scopedEnabled = append(scopedEnabled, ks)
		if excluded[ks.cfg.ID] {
			continue
		}
		if p.isKeyEligibleLocked(ks, model, now) {
			eligible = append(eligible, ks)
		}
	}

	if len(eligible) == 0 {
		if len(scopedEnabled) == 0 {
			return KeyConfig{}, false, 0
		}
		return KeyConfig{}, false, p.computeRetryAfterLocked(scopedEnabled, model, now)
	}
	ordered := p.orderEligibleLocked(eligible, opts.SessionID, now, len(excluded) == 0)
	return ordered[0].cfg, true, 0
}

// MarkKeyCooldown places a key on a short monotonic cooldown without escalating auth strikes or CB state.
func (p *KeyPool) MarkKeyCooldown(keyID string, dur time.Duration, reason string) {
	if dur <= 0 {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	ks, ok := p.byID[strings.TrimSpace(keyID)]
	if !ok {
		return
	}
	until := p.nowFn().Add(dur)
	if ks.keyCooldown == nil || until.After(ks.keyCooldown.Until) {
		ks.keyCooldown = &cooldownEntry{
			Until:  until,
			Reason: reason,
			Steps:  1,
		}
		ks.lastError = reason
	}
}

// AcquireSlot atomically checks RPM, concurrency, cooldown, daily cap, and CB state
// without blocking, returning a release func on success.
func (p *KeyPool) AcquireSlot(keyID, model string) (func(), bool) {
	rel, ok := p.AcquireSlotWithRollback(keyID, model)
	if !ok {
		return nil, false
	}
	return func() { rel(true) }, true
}

// AcquireSlotWithRollback works like AcquireSlot, rolling back the RPM/usage reservation
// when release(false) is called (for example after a local proxy failure before upstream I/O).
func (p *KeyPool) AcquireSlotWithRollback(keyID, model string) (func(commitUsage bool), bool) {
	p.mu.Lock()
	defer p.mu.Unlock()

	ks, ok := p.byID[strings.TrimSpace(keyID)]
	if !ok || !ks.cfg.IsEnabled() {
		return nil, false
	}
	now := p.nowFn()
	model = strings.TrimSpace(model)
	p.refreshAllGroupsLocked(now)

	if !p.isKeyEligibleLocked(ks, model, now) {
		return nil, false
	}

	isHalfOpenProbe := false
	if ks.cbState == cbStateOpen && !now.Before(ks.cbOpenUntil) {
		ks.cbState = cbStateHalfOpen
		ks.halfOpenProbeInFlight = true
		isHalfOpenProbe = true
	} else if ks.cbState == cbStateHalfOpen {
		if ks.halfOpenProbeInFlight {
			return nil, false
		}
		ks.halfOpenProbeInFlight = true
		isHalfOpenProbe = true
	}

	ks.inFlight++
	ks.rpmTimestamps = append(ks.rpmTimestamps, now)
	ks.totalUsed++

	var once sync.Once
	release := func(commitUsage bool) {
		once.Do(func() {
			p.mu.Lock()
			defer p.mu.Unlock()
			if ks.inFlight > 0 {
				ks.inFlight--
			}
			if isHalfOpenProbe {
				ks.halfOpenProbeInFlight = false
			}
			if !commitUsage {
				for i := len(ks.rpmTimestamps) - 1; i >= 0; i-- {
					if ks.rpmTimestamps[i].Equal(now) {
						ks.rpmTimestamps = append(ks.rpmTimestamps[:i], ks.rpmTimestamps[i+1:]...)
						break
					}
				}
				if ks.totalUsed > 0 {
					ks.totalUsed--
				}
			}
		})
	}
	return release, true
}

// RecordSuccess resets transient error/CB streaks on keyID and increments its
// QuotaGroup's daily counter.
func (p *KeyPool) RecordSuccess(keyID, model string) {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.nowFn()
	ks, ok := p.byID[strings.TrimSpace(keyID)]
	if !ok {
		return
	}
	ks.authFailures = 0
	ks.authInvalidated = false
	ks.cbFailures = 0
	ks.cbState = cbStateClosed
	ks.cbOpenUntil = time.Time{}
	ks.halfOpenProbeInFlight = false
	ks.lastError = ""
	ks.keyCooldown = nil
	if model = strings.TrimSpace(model); model != "" {
		delete(ks.modelCooldowns, model)
	}

	g := p.ensureGroupLocked(ks.cfg.EffectiveQuotaGroup(), now)
	g.Used++
	p.scheduleSaveLocked()
}

// RecordFailure applies dual-granularity cooldowns, group-scoped daily cooldowns,
// 2-strike auth invalidation, and circuit breaker transitions.
func (p *KeyPool) RecordFailure(keyID, model string, ce ClassifiedError) {
	if !ce.PenalizeKey {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.nowFn()
	res := p.currentResilienceLocked()
	ks, ok := p.byID[strings.TrimSpace(keyID)]
	if !ok {
		return
	}
	model = strings.TrimSpace(model)
	ks.lastError = ce.Message

	if ce.Class == ErrClassAuth {
		ks.authFailures++
		if ks.authFailures >= res.AuthFailureThreshold {
			ks.authInvalidated = true
		}
		p.advanceCircuitBreakerLocked(ks, res, now)
		return
	}

	if ce.DailyQuota {
		groupName := ks.cfg.EffectiveQuotaGroup()
		g := p.ensureGroupLocked(groupName, now)
		resetsAt := ce.ResetsAt
		if resetsAt.IsZero() {
			resetsAt = NextMidnightIn(now, p.resetTimezone)
		}
		g.Cooldown = &cooldownEntry{
			Until:  resetsAt,
			Reason: ce.Message,
			Steps:  1,
		}
		if resetsAt.After(g.ResetsAt) {
			g.ResetsAt = resetsAt
		}
		p.scheduleSaveLocked()
		return
	}

	if ce.ModelScoped && model != "" {
		prev := ks.modelCooldowns[model]
		steps := 1
		if prev != nil {
			steps = prev.Steps + 1
		}
		dur := computeCooldownDuration(ce.RetryAfter, steps, res)
		ks.modelCooldowns[model] = &cooldownEntry{
			Until:  now.Add(dur),
			Reason: ce.Message,
			Steps:  steps,
		}
	} else {
		steps := 1
		if ks.keyCooldown != nil {
			steps = ks.keyCooldown.Steps + 1
		}
		dur := computeCooldownDuration(ce.RetryAfter, steps, res)
		ks.keyCooldown = &cooldownEntry{
			Until:  now.Add(dur),
			Reason: ce.Message,
			Steps:  steps,
		}
	}

	if ce.Class == ErrClassUnavailable || ce.Class == ErrClassNetwork {
		p.advanceCircuitBreakerLocked(ks, res, now)
		if ks.cbState == cbStateOpen && ce.RetryAfter == 0 {
			// Circuit breaker open window (CBResetSec) governs half-open probe timing.
			ks.keyCooldown = nil
		}
	}
}

// ClearCooldown removes cooldowns matching keyID / model (empty means wildcard).
// When both are empty, all active cooldowns and group daily cooldowns in this pool are cleared.
func (p *KeyPool) ClearCooldown(keyID, model string) int {
	p.mu.Lock()
	defer p.mu.Unlock()

	keyID = strings.TrimSpace(keyID)
	model = strings.TrimSpace(model)
	cleared := 0
	clearedGroup := false

	for _, ks := range p.keys {
		if keyID != "" && ks.cfg.ID != keyID {
			continue
		}
		if model == "" {
			if ks.keyCooldown != nil {
				ks.keyCooldown = nil
				cleared++
			}
			for m := range ks.modelCooldowns {
				delete(ks.modelCooldowns, m)
				cleared++
			}
			if ks.cbState == cbStateOpen || ks.cbState == cbStateDegraded || ks.cbState == cbStateHalfOpen {
				ks.cbState = cbStateClosed
				ks.cbFailures = 0
				ks.cbOpenUntil = time.Time{}
				ks.halfOpenProbeInFlight = false
			}
			groupName := ks.cfg.EffectiveQuotaGroup()
			if g, ok := p.quotaGroups[groupName]; ok && g.Cooldown != nil {
				g.Cooldown = nil
				cleared++
				clearedGroup = true
			}
		} else {
			if _, ok := ks.modelCooldowns[model]; ok {
				delete(ks.modelCooldowns, model)
				cleared++
			}
		}
	}

	if keyID == "" && model == "" {
		for _, g := range p.quotaGroups {
			if g.Cooldown != nil {
				g.Cooldown = nil
				cleared++
				clearedGroup = true
			}
		}
	}
	if clearedGroup {
		p.scheduleSaveLocked()
	}
	return cleared
}

// ReenableKey clears 2-strike auth invalidation, circuit breaker, and key/model cooldowns.
func (p *KeyPool) ReenableKey(keyID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	ks, ok := p.byID[strings.TrimSpace(keyID)]
	if !ok {
		return false
	}
	ks.authInvalidated = false
	ks.authFailures = 0
	ks.cbState = cbStateClosed
	ks.cbFailures = 0
	ks.cbOpenUntil = time.Time{}
	ks.halfOpenProbeInFlight = false
	ks.keyCooldown = nil
	ks.modelCooldowns = make(map[string]*cooldownEntry)
	ks.lastError = ""
	return true
}

// ReenableAuthOnly clears 2-strike auth invalidation and circuit breaker state
// without clearing active 429 key/model inference cooldowns.
func (p *KeyPool) ReenableAuthOnly(keyID string) bool {
	p.mu.Lock()
	defer p.mu.Unlock()

	ks, ok := p.byID[strings.TrimSpace(keyID)]
	if !ok {
		return false
	}
	ks.authInvalidated = false
	ks.authFailures = 0
	ks.cbState = cbStateClosed
	ks.cbFailures = 0
	ks.cbOpenUntil = time.Time{}
	ks.halfOpenProbeInFlight = false
	ks.lastError = ""
	return true
}

// CooldownSnapshot returns all currently active cooldowns for this pool.
func (p *KeyPool) CooldownSnapshot() []CooldownItem {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.nowFn()
	p.refreshAllGroupsLocked(now)
	var items []CooldownItem
	reportedGroups := make(map[string]struct{})

	for _, ks := range p.keys {
		groupName := ks.cfg.EffectiveQuotaGroup()
		g := p.quotaGroups[groupName]
		dailyUsed, dailyLimit := p.groupUsageLocked(g)

		if ks.keyCooldown != nil && now.Before(ks.keyCooldown.Until) {
			until := ks.keyCooldown.Until
			items = append(items, CooldownItem{
				ProviderID:   p.providerID,
				QuotaGroup:   groupName,
				KeyID:        ks.cfg.ID,
				Scope:        "key",
				Reason:       ks.keyCooldown.Reason,
				RemainingSec: ceilSeconds(until.Sub(now)),
				ResetsAt:     &until,
				DailyUsed:    dailyUsed,
				DailyLimit:   dailyLimit,
			})
		}
		for model, cd := range ks.modelCooldowns {
			if cd != nil && now.Before(cd.Until) {
				until := cd.Until
				items = append(items, CooldownItem{
					ProviderID:   p.providerID,
					QuotaGroup:   groupName,
					KeyID:        ks.cfg.ID,
					Model:        model,
					Scope:        "key_model",
					Reason:       cd.Reason,
					RemainingSec: ceilSeconds(until.Sub(now)),
					ResetsAt:     &until,
					DailyUsed:    dailyUsed,
					DailyLimit:   dailyLimit,
				})
			}
		}
		if g != nil && g.Cooldown != nil && now.Before(g.Cooldown.Until) {
			until := g.Cooldown.Until
			if _, reported := reportedGroups[groupName]; !reported {
				reportedGroups[groupName] = struct{}{}
				items = append(items, CooldownItem{
					ProviderID:   p.providerID,
					QuotaGroup:   groupName,
					KeyID:        ks.cfg.ID,
					Scope:        "quota_group",
					Reason:       g.Cooldown.Reason,
					RemainingSec: ceilSeconds(until.Sub(now)),
					ResetsAt:     &until,
					DailyUsed:    dailyUsed,
					DailyLimit:   dailyLimit,
				})
			}
		}
		if ks.cbState == cbStateOpen && now.Before(ks.cbOpenUntil) {
			until := ks.cbOpenUntil
			items = append(items, CooldownItem{
				ProviderID:   p.providerID,
				QuotaGroup:   groupName,
				KeyID:        ks.cfg.ID,
				Scope:        "circuit",
				Reason:       ks.lastError,
				RemainingSec: ceilSeconds(until.Sub(now)),
				ResetsAt:     &until,
				DailyUsed:    dailyUsed,
				DailyLimit:   dailyLimit,
			})
		}
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].KeyID != items[j].KeyID {
			return items[i].KeyID < items[j].KeyID
		}
		if items[i].Scope != items[j].Scope {
			return items[i].Scope < items[j].Scope
		}
		return items[i].Model < items[j].Model
	})
	return items
}

// KeySnapshots returns redacted canonical KeySnapshot entries matching Admin GET /keys.
func (p *KeyPool) KeySnapshots() []KeySnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()

	now := p.nowFn()
	p.refreshAllGroupsLocked(now)
	out := make([]KeySnapshot, 0, len(p.keys))

	for _, ks := range p.keys {
		pruneRPMLocked(ks, now)
		groupName := ks.cfg.EffectiveQuotaGroup()
		g := p.quotaGroups[groupName]
		dailyUsed, dailyLimit := p.groupUsageLocked(g)

		var active []CooldownItem
		if ks.keyCooldown != nil && now.Before(ks.keyCooldown.Until) {
			until := ks.keyCooldown.Until
			active = append(active, CooldownItem{
				ProviderID:   p.providerID,
				QuotaGroup:   groupName,
				KeyID:        ks.cfg.ID,
				Scope:        "key",
				Reason:       ks.keyCooldown.Reason,
				RemainingSec: ceilSeconds(until.Sub(now)),
				ResetsAt:     &until,
			})
		}
		for model, cd := range ks.modelCooldowns {
			if cd != nil && now.Before(cd.Until) {
				until := cd.Until
				active = append(active, CooldownItem{
					ProviderID:   p.providerID,
					QuotaGroup:   groupName,
					KeyID:        ks.cfg.ID,
					Model:        model,
					Scope:        "key_model",
					Reason:       cd.Reason,
					RemainingSec: ceilSeconds(until.Sub(now)),
					ResetsAt:     &until,
				})
			}
		}
		if g != nil && g.Cooldown != nil && now.Before(g.Cooldown.Until) {
			until := g.Cooldown.Until
			active = append(active, CooldownItem{
				ProviderID:   p.providerID,
				QuotaGroup:   groupName,
				KeyID:        ks.cfg.ID,
				Scope:        "quota_group",
				Reason:       g.Cooldown.Reason,
				RemainingSec: ceilSeconds(until.Sub(now)),
				ResetsAt:     &until,
				DailyUsed:    dailyUsed,
				DailyLimit:   dailyLimit,
			})
		}
		if ks.cbState == cbStateOpen && now.Before(ks.cbOpenUntil) {
			until := ks.cbOpenUntil
			active = append(active, CooldownItem{
				ProviderID:   p.providerID,
				QuotaGroup:   groupName,
				KeyID:        ks.cfg.ID,
				Scope:        "circuit",
				Reason:       ks.lastError,
				RemainingSec: ceilSeconds(until.Sub(now)),
				ResetsAt:     &until,
			})
		}

		status := "ok"
		switch {
		case !ks.cfg.IsEnabled():
			status = "disabled"
		case ks.authInvalidated:
			status = "auth_error"
		case ks.cbState == cbStateOpen && now.Before(ks.cbOpenUntil):
			status = "circuit_open"
		case (dailyLimit > 0 && dailyUsed >= dailyLimit) || (g != nil && g.Cooldown != nil && now.Before(g.Cooldown.Until)):
			status = "capped"
		case len(active) > 0:
			status = "cooldown"
		}

		out = append(out, KeySnapshot{
			ID:              ks.cfg.ID,
			Name:            ks.cfg.Name,
			MaskedKey:       security.MaskValue(ks.cfg.APIKey),
			QuotaGroup:      groupName,
			AccountID:       ks.cfg.AccountID,
			AuthType:        ks.cfg.EffectiveAuthType(),
			Email:           ks.cfg.Email,
			Note:            ks.cfg.Note,
			Weight:          ks.cfg.EffectiveWeight(),
			Enabled:         ks.cfg.IsEnabled(),
			ProxyID:         ks.cfg.ProxyID,
			Status:          status,
			ActiveCooldowns: active,
			DailyUsed:       dailyUsed,
			DailyLimit:      dailyLimit,
			RPMUsed:         len(ks.rpmTimestamps),
			RPMLimit:        p.defaultRPM,
			LastError:       ks.lastError,
		})
	}
	return out
}

// SaveState synchronously flushes daily quota counters atomically to StatePath.
func (p *KeyPool) SaveState() error {
	p.persistMu.Lock()
	defer p.persistMu.Unlock()

	p.mu.Lock()
	p.stopPendingTimerLocked()
	if p.statePath == "" {
		p.dirty = false
		p.mu.Unlock()
		return nil
	}
	payload := p.buildPersistedStateLocked()
	path := p.statePath
	gen := p.dirtyGen
	p.mu.Unlock()

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	if err := fsutil.WriteFileAtomic(path, append(data, '\n'), false); err != nil {
		return err
	}

	// Clear the dirty flag only after a successful write, and only when no
	// mutation dirtied the pool again while the write was in flight; otherwise
	// the newest counters would look persisted when they are not.
	p.mu.Lock()
	if p.dirtyGen == gen {
		p.dirty = false
	}
	p.mu.Unlock()
	return nil
}

// Close cancels pending debounced saves, flushes dirty state, and waits for completion.
func (p *KeyPool) Close() {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	p.stopPendingTimerLocked()
	shouldFlush := p.dirty && p.statePath != ""
	p.mu.Unlock()

	if shouldFlush {
		_ = p.SaveState()
	}
	p.saveWg.Wait()
}

func (p *KeyPool) buildPersistedStateLocked() persistedPoolState {
	now := p.nowFn().UTC()
	groups := make(map[string]persistedGroupQuota, len(p.quotaGroups))
	for name, g := range p.quotaGroups {
		var cooldown time.Time
		if g.Cooldown != nil && g.Cooldown.Until.After(now) {
			cooldown = g.Cooldown.Until.UTC()
		}
		groups[name] = persistedGroupQuota{
			Used:     g.Used,
			Limit:    g.Limit,
			ResetsAt: g.ResetsAt,
			Cooldown: cooldown,
		}
	}
	return persistedPoolState{
		ProviderID:  p.providerID,
		QuotaGroups: groups,
		UpdatedAt:   now,
	}
}

func (p *KeyPool) loadState() {
	if p.statePath == "" {
		return
	}
	data, err := os.ReadFile(p.statePath)
	if err != nil {
		return
	}
	var loaded persistedPoolState
	if json.Unmarshal(data, &loaded) != nil {
		return
	}
	now := p.nowFn()
	for name, q := range loaded.QuotaGroups {
		var cd *cooldownEntry
		if !q.Cooldown.IsZero() && q.Cooldown.After(now) {
			cd = &cooldownEntry{
				Until:  q.Cooldown.UTC(),
				Reason: "daily quota exhausted",
				Steps:  1,
			}
		}
		g := &groupQuotaState{
			Used:     q.Used,
			Limit:    q.Limit,
			ResetsAt: q.ResetsAt,
			Cooldown: cd,
		}
		p.refreshGroupLocked(g, now)
		p.quotaGroups[name] = g
	}
}

func (p *KeyPool) stopPendingTimerLocked() {
	if p.saveTimer != nil {
		if p.saveTimer.Stop() {
			p.saveWg.Done()
		}
		p.saveTimer = nil
	}
}

func (p *KeyPool) scheduleSaveLocked() {
	if p.closed || p.statePath == "" {
		return
	}
	p.dirty = true
	p.dirtyGen++
	if p.saveTimer != nil {
		return
	}
	p.saveWg.Add(1)
	p.saveTimer = time.AfterFunc(p.debounceDelay, func() {
		defer p.saveWg.Done()
		p.mu.Lock()
		p.saveTimer = nil
		closed := p.closed
		dirty := p.dirty
		p.mu.Unlock()
		if !closed && dirty {
			_ = p.SaveState()
		}
	})
}

func (p *KeyPool) currentResilienceLocked() ResilienceConfig {
	if p.getResilience != nil {
		return p.getResilience().Normalized()
	}
	return p.resilience.Normalized()
}

func (p *KeyPool) ensureGroupLocked(groupName string, now time.Time) *groupQuotaState {
	g, ok := p.quotaGroups[groupName]
	if !ok {
		g = &groupQuotaState{
			ResetsAt: NextMidnightIn(now, p.resetTimezone),
		}
		p.quotaGroups[groupName] = g
		return g
	}
	p.refreshGroupLocked(g, now)
	return g
}

func (p *KeyPool) refreshAllGroupsLocked(now time.Time) {
	for _, g := range p.quotaGroups {
		p.refreshGroupLocked(g, now)
	}
}

func (p *KeyPool) refreshGroupLocked(g *groupQuotaState, now time.Time) {
	if g == nil {
		return
	}
	if g.ResetsAt.IsZero() || !now.Before(g.ResetsAt) {
		g.Used = 0
		g.ResetsAt = NextMidnightIn(now, p.resetTimezone)
	}
	if g.Cooldown != nil && !now.Before(g.Cooldown.Until) {
		g.Cooldown = nil
	}
}

func (p *KeyPool) groupUsageLocked(g *groupQuotaState) (used, limit int) {
	if g != nil {
		used = g.Used
		limit = g.Limit
	}
	if limit <= 0 {
		limit = p.dailyLimit
	}
	return used, limit
}

func (p *KeyPool) isKeyEligibleLocked(ks *keyRuntimeState, model string, now time.Time) bool {
	if ks.authInvalidated {
		return false
	}
	if ks.keyCooldown != nil && now.Before(ks.keyCooldown.Until) {
		return false
	}
	if model != "" {
		if mc := ks.modelCooldowns[model]; mc != nil && now.Before(mc.Until) {
			return false
		}
	}
	g := p.quotaGroups[ks.cfg.EffectiveQuotaGroup()]
	if g != nil {
		if g.Cooldown != nil && now.Before(g.Cooldown.Until) {
			return false
		}
		used, limit := p.groupUsageLocked(g)
		if limit > 0 && used >= limit {
			return false
		}
	}
	switch ks.cbState {
	case cbStateOpen:
		if now.Before(ks.cbOpenUntil) {
			return false
		}
	case cbStateHalfOpen:
		if ks.halfOpenProbeInFlight {
			return false
		}
	}
	pruneRPMLocked(ks, now)
	if p.defaultRPM > 0 && len(ks.rpmTimestamps) >= p.defaultRPM {
		return false
	}
	if p.maxConcurrency > 0 && ks.inFlight >= p.maxConcurrency {
		return false
	}
	return true
}

func (p *KeyPool) computeRetryAfterLocked(keys []*keyRuntimeState, model string, now time.Time) time.Duration {
	var minWait time.Duration
	for _, ks := range keys {
		if ks.authInvalidated {
			continue
		}
		var keyWait time.Duration
		if ks.keyCooldown != nil && now.Before(ks.keyCooldown.Until) {
			if w := ks.keyCooldown.Until.Sub(now); w > keyWait {
				keyWait = w
			}
		}
		if model != "" {
			if mc := ks.modelCooldowns[model]; mc != nil && now.Before(mc.Until) {
				if w := mc.Until.Sub(now); w > keyWait {
					keyWait = w
				}
			}
		}
		g := p.quotaGroups[ks.cfg.EffectiveQuotaGroup()]
		if g != nil {
			if g.Cooldown != nil && now.Before(g.Cooldown.Until) {
				if w := g.Cooldown.Until.Sub(now); w > keyWait {
					keyWait = w
				}
			}
			used, limit := p.groupUsageLocked(g)
			if limit > 0 && used >= limit && now.Before(g.ResetsAt) {
				if w := g.ResetsAt.Sub(now); w > keyWait {
					keyWait = w
				}
			}
		}
		if ks.cbState == cbStateOpen && now.Before(ks.cbOpenUntil) {
			if w := ks.cbOpenUntil.Sub(now); w > keyWait {
				keyWait = w
			}
		}
		pruneRPMLocked(ks, now)
		if p.defaultRPM > 0 && len(ks.rpmTimestamps) >= p.defaultRPM {
			oldest := ks.rpmTimestamps[0]
			w := oldest.Add(time.Minute).Sub(now)
			if w < time.Second {
				w = time.Second
			}
			if w > keyWait {
				keyWait = w
			}
		}
		if p.maxConcurrency > 0 && ks.inFlight >= p.maxConcurrency && keyWait == 0 {
			keyWait = time.Second
		}
		if keyWait > 0 && (minWait == 0 || keyWait < minWait) {
			minWait = keyWait
		}
	}
	return minWait
}

func (p *KeyPool) orderEligibleLocked(eligible []*keyRuntimeState, sessionID string, now time.Time, advance bool) []*keyRuntimeState {
	ordered := slices.Clone(eligible)
	switch p.strategy {
	case StrategyFillFirst:
		return ordered

	case StrategyLeastUsed:
		sort.SliceStable(ordered, func(i, j int) bool {
			pruneRPMLocked(ordered[i], now)
			pruneRPMLocked(ordered[j], now)
			li := ordered[i].inFlight + len(ordered[i].rpmTimestamps)
			lj := ordered[j].inFlight + len(ordered[j].rpmTimestamps)
			if li != lj {
				return li < lj
			}
			return ordered[i].totalUsed < ordered[j].totalUsed
		})
		return ordered

	case StrategyLeastRemaining:
		sort.SliceStable(ordered, func(i, j int) bool {
			ri := p.remainingCapacityLocked(ordered[i], now)
			rj := p.remainingCapacityLocked(ordered[j], now)
			if ri != rj {
				return ri > rj
			}
			pruneRPMLocked(ordered[i], now)
			pruneRPMLocked(ordered[j], now)
			return len(ordered[i].rpmTimestamps) < len(ordered[j].rpmTimestamps)
		})
		return ordered

	case StrategyWeighted:
		if len(ordered) <= 1 {
			return ordered
		}
		totalWeight := 0
		bestIdx := 0
		if advance {
			for i, ks := range ordered {
				w := ks.cfg.EffectiveWeight()
				totalWeight += w
				ks.swrrCurrentWeight += w
				if ks.swrrCurrentWeight > ordered[bestIdx].swrrCurrentWeight {
					bestIdx = i
				}
			}
			ordered[bestIdx].swrrCurrentWeight -= totalWeight
		} else {
			projected := make([]int, len(ordered))
			for i, ks := range ordered {
				projected[i] = ks.swrrCurrentWeight + ks.cfg.EffectiveWeight()
				if projected[i] > projected[bestIdx] {
					bestIdx = i
				}
			}
		}
		return rotateFromIndex(ordered, bestIdx)

	case StrategySessionSticky:
		if sessionID = strings.TrimSpace(sessionID); sessionID != "" {
			sum := sha256.Sum256([]byte(sessionID))
			sessionHash := hex.EncodeToString(sum[:])
			if pin, ok := p.sessionPins[sessionHash]; ok {
				for idx, ks := range ordered {
					if ks.cfg.ID == pin.keyID {
						if advance {
							p.sessionPins[sessionHash] = sessionPinEntry{keyID: pin.keyID, lastAt: now}
						}
						return rotateFromIndex(ordered, idx)
					}
				}
			}
			startIdx := int(binary.BigEndian.Uint64(sum[:8]) % uint64(len(ordered)))
			if advance {
				p.recordSessionPinLocked(sessionHash, ordered[startIdx].cfg.ID, now)
			}
			return rotateFromIndex(ordered, startIdx)
		}
		fallthrough

	default: // StrategyRoundRobin
		startIdx := int(p.rrCursor % uint64(len(ordered)))
		if advance {
			p.rrCursor++
		}
		return rotateFromIndex(ordered, startIdx)
	}
}

func (p *KeyPool) remainingCapacityLocked(ks *keyRuntimeState, now time.Time) int {
	g := p.quotaGroups[ks.cfg.EffectiveQuotaGroup()]
	used, limit := p.groupUsageLocked(g)
	if limit > 0 {
		rem := limit - used
		if rem < 0 {
			return 0
		}
		return rem
	}
	pruneRPMLocked(ks, now)
	if p.defaultRPM > 0 {
		return max(0, p.defaultRPM-len(ks.rpmTimestamps))
	}
	return math.MaxInt32 - int(ks.totalUsed)
}

func (p *KeyPool) recordSessionPinLocked(sessionHash, keyID string, now time.Time) {
	if len(p.sessionPins) >= maxSessionPins {
		var oldestHash string
		var oldestTime time.Time
		for h, entry := range p.sessionPins {
			if oldestHash == "" || entry.lastAt.Before(oldestTime) {
				oldestHash = h
				oldestTime = entry.lastAt
			}
		}
		if oldestHash != "" {
			delete(p.sessionPins, oldestHash)
		}
	}
	p.sessionPins[sessionHash] = sessionPinEntry{keyID: keyID, lastAt: now}
}

func (p *KeyPool) advanceCircuitBreakerLocked(ks *keyRuntimeState, res ResilienceConfig, now time.Time) {
	ks.cbFailures++
	if ks.cbState == cbStateHalfOpen || ks.cbFailures >= res.CBFailureThreshold {
		ks.cbState = cbStateOpen
		ks.cbOpenUntil = now.Add(time.Duration(res.CBResetSec) * time.Second)
		ks.halfOpenProbeInFlight = false
		return
	}
	if ks.cbFailures > 0 {
		ks.cbState = cbStateDegraded
	}
}

func pruneRPMLocked(ks *keyRuntimeState, now time.Time) {
	cutoff := now.Add(-time.Minute)
	n := 0
	for _, ts := range ks.rpmTimestamps {
		if ts.After(cutoff) {
			ks.rpmTimestamps[n] = ts
			n++
		}
	}
	ks.rpmTimestamps = ks.rpmTimestamps[:n]
}

func keyAllowedByScope(k KeyConfig, allowed []string) bool {
	for _, item := range allowed {
		trimmed := strings.TrimSpace(item)
		if trimmed == "" {
			continue
		}
		if trimmed == k.ID || (k.Name != "" && trimmed == k.Name) {
			return true
		}
	}
	return false
}

func rotateFromIndex[T any](items []T, startIdx int) []T {
	if len(items) <= 1 || startIdx <= 0 || startIdx >= len(items) {
		return items
	}
	out := make([]T, 0, len(items))
	out = append(out, items[startIdx:]...)
	out = append(out, items[:startIdx]...)
	return out
}

func computeCooldownDuration(explicit time.Duration, steps int, res ResilienceConfig) time.Duration {
	maxCap := time.Duration(res.RetryAfterMaxSec) * time.Second
	if explicit > 0 {
		return clampDuration(explicit, maxCap)
	}
	if steps < 1 {
		steps = 1
	}
	maxSteps := res.MaxBackoffSteps
	if maxSteps < 1 {
		maxSteps = 1
	}
	shift := steps - 1
	if shift > maxSteps-1 {
		shift = maxSteps - 1
	}
	if shift > 10 {
		shift = 10
	}
	dur := time.Duration(res.BaseCooldownSec) * time.Second * time.Duration(1<<shift)
	return clampDuration(dur, maxCap)
}

func ceilSeconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}
	return int(math.Ceil(d.Seconds()))
}

// SessionHash computes the local SHA-256 affinity key from an X-Session-Id header.
func SessionHash(sessionID string) string {
	trimmed := strings.TrimSpace(sessionID)
	if trimmed == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(trimmed))
	return hex.EncodeToString(sum[:])
}

// SharedHub coordinates the shared ProxyManager, shared ResilienceConfig,
// and registry of per-provider KeyPools across all freekit providers.
type SharedHub struct {
	mu         sync.RWMutex
	proxies    *ProxyManager
	profiles   []ProxyProfile
	resilience ResilienceConfig
	pools      map[string]*KeyPool
}

// NewSharedHub initializes a SharedHub with shared proxies and resilience settings.
func NewSharedHub(profiles []ProxyProfile, resilience ResilienceConfig) (*SharedHub, error) {
	normRes := resilience.Normalized()
	pm, err := NewProxyManager(profiles, normRes)
	if err != nil {
		return nil, err
	}
	return &SharedHub{
		proxies:    pm,
		profiles:   slices.Clone(profiles),
		resilience: normRes,
		pools:      make(map[string]*KeyPool),
	}, nil
}

// ProxyManager returns the shared ProxyManager instance.
func (h *SharedHub) ProxyManager() *ProxyManager {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.proxies
}

// Resilience returns the current shared ResilienceConfig.
func (h *SharedHub) Resilience() ResilienceConfig {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.resilience
}

// UpdateResilience validates and updates the shared ResilienceConfig live.
func (h *SharedHub) UpdateResilience(res ResilienceConfig) error {
	norm := res.Normalized()
	h.mu.Lock()
	h.resilience = norm
	pm := h.proxies
	h.mu.Unlock()
	if pm != nil {
		pm.UpdateResilience(norm)
	}
	return nil
}

// UpdateProxies replaces the shared proxy node list and evicts removed transports.
func (h *SharedHub) UpdateProxies(profiles []ProxyProfile) error {
	h.mu.Lock()
	pm := h.proxies
	h.mu.Unlock()
	if pm == nil {
		return nil
	}
	if err := pm.UpdateProfiles(profiles); err != nil {
		return err
	}
	h.mu.Lock()
	h.profiles = slices.Clone(profiles)
	h.mu.Unlock()
	return nil
}

// SetIntelStore wires the shared proxy intelligence store into the SharedHub's ProxyManager.
func (h *SharedHub) SetIntelStore(store *proxyintel.Store) {
	pm := h.ProxyManager()
	if pm != nil {
		pm.SetIntelStore(store)
	}
}

// ProbeProxies runs bounded concurrent health checks across shared proxies.
func (h *SharedHub) ProbeProxies(ctx context.Context, concurrency int) []ProxySnapshot {
	pm := h.ProxyManager()
	if pm == nil {
		return nil
	}
	return pm.ProbeAll(ctx, concurrency)
}

// ProbeProxyIDs runs bounded concurrent health checks against specific proxy IDs
// (or all enabled proxies when ids is empty) and returns the full snapshot list.
func (h *SharedHub) ProbeProxyIDs(ctx context.Context, ids []string, concurrency int) []ProxySnapshot {
	pm := h.ProxyManager()
	if pm == nil {
		return nil
	}
	return pm.ProbeIDs(ctx, ids, concurrency)
}

// ProxySnapshots returns redacted canonical snapshots for GET /api/hub/pool/proxies.
func (h *SharedHub) ProxySnapshots() []ProxySnapshot {
	pm := h.ProxyManager()
	if pm == nil {
		return nil
	}
	return pm.Snapshots()
}

// RawProxyProfiles returns a shallow clone of configured proxy profiles including raw URLs.
// Callers MUST NOT serialize raw URLs directly to admin HTTP responses without redaction.
func (h *SharedHub) RawProxyProfiles() []ProxyProfile {
	h.mu.RLock()
	defer h.mu.RUnlock()
	return slices.Clone(h.profiles)
}

// ResolveProxyURL resolves a shared proxy ID to a usable raw proxy URL fail-closed.
func (h *SharedHub) ResolveProxyURL(proxyID string) (string, error) {
	pm := h.ProxyManager()
	if pm == nil {
		return "", ErrProxyUnavailable
	}
	return pm.ResolveRawProxyURL(proxyID)
}

// RegisterPool attaches a provider KeyPool to SharedHub.
func (h *SharedHub) RegisterPool(providerID string, pool *KeyPool) {
	if pool == nil || strings.TrimSpace(providerID) == "" {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.pools[strings.TrimSpace(providerID)] = pool
}

// UnregisterPool detaches a provider KeyPool from SharedHub.
func (h *SharedHub) UnregisterPool(providerID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	delete(h.pools, strings.TrimSpace(providerID))
}

// Pool retrieves a registered provider KeyPool.
func (h *SharedHub) Pool(providerID string) (*KeyPool, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	p, ok := h.pools[strings.TrimSpace(providerID)]
	return p, ok
}

// AllCooldowns aggregates active cooldowns across all registered pools.
func (h *SharedHub) AllCooldowns() []CooldownItem {
	h.mu.RLock()
	pools := make([]*KeyPool, 0, len(h.pools))
	for _, p := range h.pools {
		pools = append(pools, p)
	}
	h.mu.RUnlock()

	var all []CooldownItem
	for _, p := range pools {
		all = append(all, p.CooldownSnapshot()...)
	}
	sort.Slice(all, func(i, j int) bool {
		if all[i].ProviderID != all[j].ProviderID {
			return all[i].ProviderID < all[j].ProviderID
		}
		if all[i].KeyID != all[j].KeyID {
			return all[i].KeyID < all[j].KeyID
		}
		return all[i].Model < all[j].Model
	})
	return all
}

// ClearCooldowns clears cooldowns across a specific provider (or all providers when providerID == "").
func (h *SharedHub) ClearCooldowns(providerID, keyID, model string) int {
	providerID = strings.TrimSpace(providerID)
	h.mu.RLock()
	var targets []*KeyPool
	if providerID != "" {
		if p, ok := h.pools[providerID]; ok {
			targets = []*KeyPool{p}
		}
	} else {
		targets = make([]*KeyPool, 0, len(h.pools))
		for _, p := range h.pools {
			targets = append(targets, p)
		}
	}
	h.mu.RUnlock()

	cleared := 0
	for _, p := range targets {
		cleared += p.ClearCooldown(keyID, model)
	}
	return cleared
}

// Secrets returns all proxy URLs and embedded credentials held by SharedHub.
func (h *SharedHub) Secrets() []string {
	h.mu.RLock()
	profiles := slices.Clone(h.profiles)
	h.mu.RUnlock()

	var out []string
	for _, p := range profiles {
		out = append(out, p.Secrets()...)
	}
	return DedupeStrings(out)
}

// Close closes the shared ProxyManager and flushes/closes all registered pools.
func (h *SharedHub) Close() {
	h.mu.Lock()
	pm := h.proxies
	pools := make([]*KeyPool, 0, len(h.pools))
	for _, p := range h.pools {
		pools = append(pools, p)
	}
	h.pools = make(map[string]*KeyPool)
	h.mu.Unlock()

	for _, p := range pools {
		p.Close()
	}
	if pm != nil {
		pm.Close()
	}
}
