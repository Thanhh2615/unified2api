package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"unified2api/internal/fsutil"
)

type usageRecorder interface {
	Record(prompt, completion, cacheRead, cacheWrite int)
}

// UsageTracker stores durable request/token counters and cached quota snapshots
// for one Runtime instance, persisted atomically to filePath.
type UsageTracker struct {
	TotalRequests    atomic.Int64 `json:"total_requests"`
	PromptTokens     atomic.Int64 `json:"prompt_tokens"`
	CompletionTokens atomic.Int64 `json:"completion_tokens"`
	CacheReadTokens  atomic.Int64 `json:"cache_read_tokens"`
	CacheWriteTokens atomic.Int64 `json:"cache_write_tokens"`

	filePath string
	saveMu   sync.Mutex

	accMu      sync.Mutex
	accounts   map[string]*UsageCounters
	clientKeys map[string]*UsageCounters
	quotas     map[string]*QuotaSnapshot
	cooldowns  map[string]time.Time
}

type UsageCounters struct {
	Requests         atomic.Int64
	PromptTokens     atomic.Int64
	CompletionTokens atomic.Int64
	CacheReadTokens  atomic.Int64
	CacheWriteTokens atomic.Int64
}

func (c *UsageCounters) add(prompt, completion, cacheRead, cacheWrite int) {
	c.Requests.Add(1)
	c.PromptTokens.Add(int64(prompt))
	c.CompletionTokens.Add(int64(completion))
	if cacheRead > 0 {
		c.CacheReadTokens.Add(int64(cacheRead))
	}
	if cacheWrite > 0 {
		c.CacheWriteTokens.Add(int64(cacheWrite))
	}
}

func (c *UsageCounters) restore(entry UsageSnapshotEntry) {
	c.Requests.Store(entry.Requests)
	c.PromptTokens.Store(entry.PromptTokens)
	c.CompletionTokens.Store(entry.CompletionTokens)
	c.CacheReadTokens.Store(entry.CacheReadTokens)
	c.CacheWriteTokens.Store(entry.CacheWriteTokens)
}

func (c *UsageCounters) snapshot() UsageSnapshotEntry {
	return UsageSnapshotEntry{
		Requests:         c.Requests.Load(),
		PromptTokens:     c.PromptTokens.Load(),
		CompletionTokens: c.CompletionTokens.Load(),
		CacheReadTokens:  c.CacheReadTokens.Load(),
		CacheWriteTokens: c.CacheWriteTokens.Load(),
	}
}

func (u *UsageTracker) Record(prompt, completion, cacheRead, cacheWrite int) {
	if u == nil {
		return
	}
	u.TotalRequests.Add(1)
	u.PromptTokens.Add(int64(prompt))
	u.CompletionTokens.Add(int64(completion))
	if cacheRead > 0 {
		u.CacheReadTokens.Add(int64(cacheRead))
	}
	if cacheWrite > 0 {
		u.CacheWriteTokens.Add(int64(cacheWrite))
	}
}

func (u *UsageTracker) ForAccount(a *Account) usageRecorder {
	if a == nil {
		return u
	}
	return u.Recorder(a.IDValue(), "")
}

func (u *UsageTracker) RecorderFor(a *Account, clientKeyID string) usageRecorder {
	if a == nil {
		return u.Recorder("", clientKeyID)
	}
	return u.Recorder(a.IDValue(), clientKeyID)
}

func (u *UsageTracker) Recorder(accountID, clientKeyID string) usageRecorder {
	if u == nil || (accountID == "" && clientKeyID == "") {
		return u
	}
	return &mirrorUsageRecorder{tracker: u, accountID: accountID, clientKeyID: clientKeyID}
}

type mirrorUsageRecorder struct {
	tracker     *UsageTracker
	accountID   string
	clientKeyID string
}

func (r *mirrorUsageRecorder) Record(prompt, completion, cacheRead, cacheWrite int) {
	if r == nil || r.tracker == nil {
		return
	}
	r.tracker.Record(prompt, completion, cacheRead, cacheWrite)
	if c := r.tracker.accountCounter(r.accountID); c != nil {
		c.add(prompt, completion, cacheRead, cacheWrite)
	}
	if c := r.tracker.clientKeyCounter(r.clientKeyID); c != nil {
		c.add(prompt, completion, cacheRead, cacheWrite)
	}
}

func (u *UsageTracker) counter(m *map[string]*UsageCounters, id string) *UsageCounters {
	if id == "" {
		return nil
	}
	u.accMu.Lock()
	defer u.accMu.Unlock()
	u.ensureMapsLocked()
	target := *m
	if target == nil {
		target = make(map[string]*UsageCounters)
		*m = target
	}
	c, ok := target[id]
	if !ok {
		c = &UsageCounters{}
		target[id] = c
	}
	return c
}

func (u *UsageTracker) accountCounter(id string) *UsageCounters {
	return u.counter(&u.accounts, id)
}

func (u *UsageTracker) clientKeyCounter(id string) *UsageCounters {
	return u.counter(&u.clientKeys, id)
}

func (u *UsageTracker) ensureMapsLocked() {
	if u.accounts == nil {
		u.accounts = make(map[string]*UsageCounters)
	}
	if u.clientKeys == nil {
		u.clientKeys = make(map[string]*UsageCounters)
	}
	if u.quotas == nil {
		u.quotas = make(map[string]*QuotaSnapshot)
	}
	if u.cooldowns == nil {
		u.cooldowns = make(map[string]time.Time)
	}
}

func (u *UsageTracker) countersFor(m *map[string]*UsageCounters, id string) UsageSnapshotEntry {
	u.accMu.Lock()
	c := (*m)[id]
	u.accMu.Unlock()
	if c == nil {
		return UsageSnapshotEntry{}
	}
	return c.snapshot()
}

func (u *UsageTracker) AccountUsage(id string) UsageSnapshotEntry {
	return u.countersFor(&u.accounts, id)
}

func (u *UsageTracker) ClientKeyUsage(id string) UsageSnapshotEntry {
	return u.countersFor(&u.clientKeys, id)
}

func (u *UsageTracker) DropAccount(id string) {
	u.accMu.Lock()
	defer u.accMu.Unlock()
	delete(u.accounts, id)
	delete(u.quotas, id)
	delete(u.cooldowns, id)
}

func (u *UsageTracker) Quota(id string) *QuotaSnapshot {
	if u == nil {
		return nil
	}
	u.accMu.Lock()
	defer u.accMu.Unlock()
	return u.quotas[id]
}

func (u *UsageTracker) SetQuota(id string, snap *QuotaSnapshot) {
	if u == nil || id == "" || snap == nil {
		return
	}
	u.accMu.Lock()
	defer u.accMu.Unlock()
	u.ensureMapsLocked()
	u.quotas[id] = snap
}

func (u *UsageTracker) DropQuota(id string) {
	u.accMu.Lock()
	defer u.accMu.Unlock()
	delete(u.quotas, id)
}

func (u *UsageTracker) quotaSnapshot() map[string]*QuotaSnapshot {
	u.accMu.Lock()
	defer u.accMu.Unlock()
	if len(u.quotas) == 0 {
		return nil
	}
	out := make(map[string]*QuotaSnapshot, len(u.quotas))
	for id, q := range u.quotas {
		out[id] = q
	}
	return out
}

func (u *UsageTracker) SetCooldown(id string, until time.Time) {
	if u == nil || id == "" {
		return
	}
	u.accMu.Lock()
	defer u.accMu.Unlock()
	u.ensureMapsLocked()
	if until.IsZero() || !until.After(time.Now()) {
		delete(u.cooldowns, id)
		return
	}
	if existing, ok := u.cooldowns[id]; !ok || until.After(existing) {
		u.cooldowns[id] = until.UTC()
	}
}

func (u *UsageTracker) Cooldowns(now time.Time) map[string]time.Time {
	if u == nil {
		return nil
	}
	return u.cooldownSnapshot(now)
}

func (u *UsageTracker) cooldownSnapshot(now time.Time) map[string]time.Time {
	u.accMu.Lock()
	defer u.accMu.Unlock()
	if len(u.cooldowns) == 0 {
		return nil
	}
	var out map[string]time.Time
	for id, until := range u.cooldowns {
		if until.After(now) {
			if out == nil {
				out = make(map[string]time.Time)
			}
			out[id] = until
		}
	}
	return out
}

func (u *UsageTracker) MoveAccount(oldID, newID string) {
	if oldID == "" || newID == "" || oldID == newID {
		return
	}
	u.accMu.Lock()
	defer u.accMu.Unlock()
	u.ensureMapsLocked()
	old := u.accounts[oldID]
	if old == nil {
		return
	}
	delete(u.accounts, oldID)
	target := u.accounts[newID]
	if target == nil {
		u.accounts[newID] = old
		return
	}
	target.Requests.Add(old.Requests.Load())
	target.PromptTokens.Add(old.PromptTokens.Load())
	target.CompletionTokens.Add(old.CompletionTokens.Load())
	target.CacheReadTokens.Add(old.CacheReadTokens.Load())
	target.CacheWriteTokens.Add(old.CacheWriteTokens.Load())
}

func (u *UsageTracker) Snapshot() UsageSnapshot {
	if u == nil {
		return UsageSnapshot{}
	}
	snap := UsageSnapshot{
		TotalRequests:    u.TotalRequests.Load(),
		PromptTokens:     u.PromptTokens.Load(),
		CompletionTokens: u.CompletionTokens.Load(),
		CacheReadTokens:  u.CacheReadTokens.Load(),
		CacheWriteTokens: u.CacheWriteTokens.Load(),
	}
	u.accMu.Lock()
	defer u.accMu.Unlock()
	if len(u.accounts) > 0 {
		snap.Accounts = make(map[string]UsageSnapshotEntry, len(u.accounts))
		for id, c := range u.accounts {
			snap.Accounts[id] = c.snapshot()
		}
	}
	if len(u.clientKeys) > 0 {
		snap.ClientKeys = make(map[string]UsageSnapshotEntry, len(u.clientKeys))
		for id, c := range u.clientKeys {
			snap.ClientKeys[id] = c.snapshot()
		}
	}
	return snap
}

type UsageSnapshot struct {
	TotalRequests    int64 `json:"total_requests"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`

	Accounts   map[string]UsageSnapshotEntry `json:"accounts,omitempty"`
	ClientKeys map[string]UsageSnapshotEntry `json:"client_keys,omitempty"`
}

type UsageSnapshotEntry struct {
	Requests         int64 `json:"requests"`
	PromptTokens     int64 `json:"prompt_tokens"`
	CompletionTokens int64 `json:"completion_tokens"`
	CacheReadTokens  int64 `json:"cache_read_tokens"`
	CacheWriteTokens int64 `json:"cache_write_tokens"`
}

type persistedUsage struct {
	UsageSnapshot
	Quotas    map[string]*QuotaSnapshot `json:"quotas,omitempty"`
	Cooldowns map[string]time.Time      `json:"cooldowns,omitempty"`
}

func (s UsageSnapshot) TotalTokens() int64 {
	return s.PromptTokens + s.CompletionTokens
}

// LoadUsage loads persisted usage and quota snapshots from filePath.
// An empty filePath disables disk persistence (in-memory only).
func LoadUsage(filePath string) *UsageTracker {
	u := &UsageTracker{filePath: filePath}
	if filePath == "" {
		return u
	}
	data, err := os.ReadFile(filePath)
	if err != nil {
		return u
	}
	var snap persistedUsage
	if json.Unmarshal(data, &snap) != nil {
		return u
	}
	u.TotalRequests.Store(snap.TotalRequests)
	u.PromptTokens.Store(snap.PromptTokens)
	u.CompletionTokens.Store(snap.CompletionTokens)
	u.CacheReadTokens.Store(snap.CacheReadTokens)
	u.CacheWriteTokens.Store(snap.CacheWriteTokens)

	u.accMu.Lock()
	u.ensureMapsLocked()
	for id, entry := range snap.Accounts {
		c := &UsageCounters{}
		c.restore(entry)
		u.accounts[id] = c
	}
	for id, entry := range snap.ClientKeys {
		c := &UsageCounters{}
		c.restore(entry)
		u.clientKeys[id] = c
	}
	for id, q := range snap.Quotas {
		u.quotas[id] = q
	}
	now := time.Now()
	for id, until := range snap.Cooldowns {
		if until.After(now) {
			u.cooldowns[id] = until
		}
	}
	u.accMu.Unlock()
	return u
}

func (u *UsageTracker) Save() error {
	if u == nil || u.filePath == "" {
		return nil
	}
	u.saveMu.Lock()
	defer u.saveMu.Unlock()

	snap := persistedUsage{
		UsageSnapshot: u.Snapshot(),
		Quotas:        u.quotaSnapshot(),
		Cooldowns:     u.cooldownSnapshot(time.Now()),
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(u.filePath), 0o755); err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(u.filePath, append(data, '\n'), false)
}
