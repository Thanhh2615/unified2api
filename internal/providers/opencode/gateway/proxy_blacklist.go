package gateway

import (
	"encoding/json"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"unified2api/internal/fsutil"
	"unified2api/internal/providers/opencode/config"
)

const proxyBlacklistVersion = 1

// ProxyBlacklistEntry represents one proxy currently excluded due to an
// upstream 429 rate limit or daily quota exhaustion. Only the proxy fingerprint
// and redacted URL are stored; credentials never touch disk or API responses.
type ProxyBlacklistEntry struct {
	ID            string    `json:"id"`
	Proxy         string    `json:"proxy"`
	Host          string    `json:"host"`
	Reason        string    `json:"reason"`
	Model         string    `json:"model,omitempty"`
	Day           string    `json:"day"`
	Hits          int       `json:"hits"`
	BlacklistedAt time.Time `json:"blacklisted_at"`
	ExpiresAt     time.Time `json:"expires_at"`
}

// AnonymousPoolSummary reports live anonymous proxy availability across
// persistent daily blacklists, short 429 cooldowns, and 403 IP blocks.
type AnonymousPoolSummary struct {
	Timezone       string    `json:"timezone"`
	CurrentDay     string    `json:"current_day"`
	NextResetAt    time.Time `json:"next_reset_at"`
	TotalProxies   int       `json:"total_proxies"`
	Available      int       `json:"available"`
	Blacklisted429 int       `json:"blacklisted_429"`
	ShortCooldown  int       `json:"short_cooldown_429"`
	Blocked403     int       `json:"blocked_403"`
}

// ProxyBlacklistSnapshot is the operator/admin view of active 429 blacklists.
type ProxyBlacklistSnapshot struct {
	AnonymousPoolSummary
	Entries []ProxyBlacklistEntry `json:"entries"`
}

type proxyBlacklistDisk struct {
	Version   int                            `json:"version"`
	Timezone  string                         `json:"timezone"`
	UpdatedAt time.Time                      `json:"updated_at"`
	Entries   map[string]ProxyBlacklistEntry `json:"entries"`
}

// proxyBlacklistStore persists durable 429 proxy exclusions in a sidecar JSON
// file. All disk writes are serialized under persistMu (taking the snapshot
// inside persistMu) so concurrent updates can never write a stale snapshot.
type proxyBlacklistStore struct {
	path      string
	logger    *slog.Logger
	persistMu sync.Mutex

	mu      sync.RWMutex
	loc     *time.Location
	entries map[string]ProxyBlacklistEntry
}

func newProxyBlacklistStore(path string, loc *time.Location, logger *slog.Logger) *proxyBlacklistStore {
	if loc == nil {
		loc = time.UTC
	}
	store := &proxyBlacklistStore{
		path:    strings.TrimSpace(path),
		logger:  logger,
		loc:     loc,
		entries: make(map[string]ProxyBlacklistEntry),
	}
	store.load(time.Now().UTC())
	return store
}

func (s *proxyBlacklistStore) load(now time.Time) {
	if s == nil || s.path == "" {
		return
	}
	raw, err := os.ReadFile(s.path)
	if err != nil {
		if !os.IsNotExist(err) && s.logger != nil {
			s.logger.Warn("proxy blacklist sidecar could not be read; starting empty", "component", "upstream", "event", "proxy_blacklist_load_failed", "path", s.path, "error", err)
		}
		return
	}
	var disk proxyBlacklistDisk
	if err := json.Unmarshal(raw, &disk); err != nil {
		if s.logger != nil {
			s.logger.Warn("proxy blacklist sidecar is corrupt; starting empty", "component", "upstream", "event", "proxy_blacklist_corrupt", "path", s.path, "error", err)
		}
		return
	}
	nowUTC := now.UTC()
	s.mu.Lock()
	for id, entry := range disk.Entries {
		if id == "" || !entry.ExpiresAt.After(nowUTC) {
			continue
		}
		if entry.ID == "" {
			entry.ID = id
		}
		entry.BlacklistedAt = entry.BlacklistedAt.UTC()
		entry.ExpiresAt = entry.ExpiresAt.UTC()
		s.entries[id] = entry
	}
	s.mu.Unlock()
}

func (s *proxyBlacklistStore) SetTimezone(loc *time.Location) {
	if s == nil {
		return
	}
	if loc == nil {
		loc = time.UTC
	}
	s.mu.Lock()
	s.loc = loc
	s.mu.Unlock()
}

func (s *proxyBlacklistStore) Location() *time.Location {
	if s == nil {
		return time.UTC
	}
	s.mu.RLock()
	loc := s.loc
	s.mu.RUnlock()
	if loc == nil {
		return time.UTC
	}
	return loc
}

func (s *proxyBlacklistStore) IsBlacklisted(rawProxy string, now time.Time) (ProxyBlacklistEntry, bool) {
	if s == nil || rawProxy == "" {
		return ProxyBlacklistEntry{}, false
	}
	id := config.Fingerprint(rawProxy)
	nowUTC := now.UTC()
	s.mu.RLock()
	entry, ok := s.entries[id]
	s.mu.RUnlock()
	if !ok {
		return ProxyBlacklistEntry{}, false
	}
	if !entry.ExpiresAt.After(nowUTC) {
		s.mu.Lock()
		if cur, exists := s.entries[id]; exists && !cur.ExpiresAt.After(nowUTC) {
			delete(s.entries, id)
		}
		s.mu.Unlock()
		return ProxyBlacklistEntry{}, false
	}
	return entry, true
}

func (s *proxyBlacklistStore) Add(rawProxy string, decision rateLimitDecision, model string, now time.Time) error {
	if s == nil || rawProxy == "" || !decision.Until.After(now.UTC()) {
		return nil
	}
	nowUTC := now.UTC()
	untilUTC := decision.Until.UTC()
	id := config.Fingerprint(rawProxy)

	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	s.mu.Lock()
	loc := s.loc
	if loc == nil {
		loc = time.UTC
	}
	s.pruneLocked(nowUTC)
	prev := s.entries[id]
	hits := prev.Hits + 1
	if !prev.ExpiresAt.After(nowUTC) {
		hits = 1
	}
	expires := untilUTC
	if prev.ExpiresAt.After(expires) {
		expires = prev.ExpiresAt
	}
	s.entries[id] = ProxyBlacklistEntry{
		ID:            id,
		Proxy:         config.RedactURL(rawProxy),
		Host:          proxyHost(rawProxy),
		Reason:        decision.Reason,
		Model:         strings.TrimSpace(model),
		Day:           nowUTC.In(loc).Format("2006-01-02"),
		Hits:          hits,
		BlacklistedAt: nowUTC,
		ExpiresAt:     expires,
	}
	s.mu.Unlock()

	return s.persistLocked(nowUTC)
}

func (s *proxyBlacklistStore) Remove(idOrRedacted string, now time.Time) (int, error) {
	ids, err := s.removeIDs(idOrRedacted, now)
	return len(ids), err
}

func (s *proxyBlacklistStore) removeIDs(idOrRedacted string, now time.Time) ([]string, error) {
	if s == nil {
		return nil, nil
	}
	target := strings.TrimSpace(idOrRedacted)
	if target == "" {
		return nil, nil
	}
	targetFP := config.Fingerprint(target)
	targetRedacted := config.RedactURL(target)
	cleanTarget, _ := config.ParseProxyEntry(target)
	cleanFP := config.Fingerprint(cleanTarget)
	cleanRedacted := config.RedactURL(cleanTarget)
	nowUTC := now.UTC()
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	s.mu.Lock()
	s.pruneLocked(nowUTC)
	backup := make(map[string]ProxyBlacklistEntry)
	matchEntry := func(id string, entry ProxyBlacklistEntry) bool {
		if id == target || (targetFP != "" && id == targetFP) || (cleanFP != "" && id == cleanFP) {
			return true
		}
		if entry.Proxy == target || (targetRedacted != "" && entry.Proxy == targetRedacted) || (cleanRedacted != "" && entry.Proxy == cleanRedacted) {
			return true
		}
		return false
	}
	for id, entry := range s.entries {
		if matchEntry(id, entry) {
			backup[id] = entry
			delete(s.entries, id)
		}
	}
	s.mu.Unlock()
	if len(backup) == 0 {
		return nil, nil
	}
	if err := s.persistLocked(nowUTC); err != nil {
		s.mu.Lock()
		for id, entry := range backup {
			if _, exists := s.entries[id]; !exists {
				s.entries[id] = entry
			}
		}
		s.mu.Unlock()
		return nil, err
	}
	ids := make([]string, 0, len(backup))
	for id := range backup {
		ids = append(ids, id)
	}
	return ids, nil
}

func (s *proxyBlacklistStore) ClearAll(now time.Time) (int, error) {
	ids, err := s.clearAllIDs(now)
	return len(ids), err
}

func (s *proxyBlacklistStore) clearAllIDs(now time.Time) ([]string, error) {
	if s == nil {
		return nil, nil
	}
	nowUTC := now.UTC()
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	s.mu.Lock()
	s.pruneLocked(nowUTC)
	backup := s.entries
	cleared := len(backup)
	if cleared > 0 {
		s.entries = make(map[string]ProxyBlacklistEntry)
	}
	s.mu.Unlock()
	if cleared == 0 {
		return nil, nil
	}
	if err := s.persistLocked(nowUTC); err != nil {
		s.mu.Lock()
		for id, entry := range backup {
			if _, exists := s.entries[id]; !exists {
				s.entries[id] = entry
			}
		}
		s.mu.Unlock()
		return nil, err
	}
	ids := make([]string, 0, len(backup))
	for id := range backup {
		ids = append(ids, id)
	}
	return ids, nil
}

func (s *proxyBlacklistStore) PruneExpired(now time.Time) int {
	if s == nil {
		return 0
	}
	nowUTC := now.UTC()
	s.persistMu.Lock()
	defer s.persistMu.Unlock()

	s.mu.Lock()
	removed := s.pruneLocked(nowUTC)
	s.mu.Unlock()
	if removed > 0 {
		if err := s.persistLocked(nowUTC); err != nil && s.logger != nil {
			s.logger.Warn("proxy blacklist prune persist failed", "component", "upstream", "event", "proxy_blacklist_persist_failed", "error", err)
		}
	}
	return removed
}

func (s *proxyBlacklistStore) Entries(now time.Time) []ProxyBlacklistEntry {
	if s == nil {
		return nil
	}
	nowUTC := now.UTC()
	s.mu.RLock()
	out := make([]ProxyBlacklistEntry, 0, len(s.entries))
	for _, entry := range s.entries {
		if entry.ExpiresAt.After(nowUTC) {
			out = append(out, entry)
		}
	}
	s.mu.RUnlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].ExpiresAt.Equal(out[j].ExpiresAt) {
			return out[i].ExpiresAt.Before(out[j].ExpiresAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (s *proxyBlacklistStore) Summary(now time.Time, nodes []*anonymousNode, isShortRateLimited func(*anonymousNode, time.Time) bool) AnonymousPoolSummary {
	nowUTC := now.UTC()
	loc := s.Location()
	summary := AnonymousPoolSummary{
		Timezone:    loc.String(),
		CurrentDay:  nowUTC.In(loc).Format("2006-01-02"),
		NextResetAt: nextDayBoundary(nowUTC, loc),
	}
	for _, node := range nodes {
		if node == nil || node.proxy == nil {
			continue
		}
		summary.TotalProxies++
		if node.proxy.blocked(nowUTC) {
			summary.Blocked403++
			continue
		}
		if _, daily := s.IsBlacklisted(node.proxy.name, nowUTC); daily {
			summary.Blacklisted429++
			continue
		}
		if isShortRateLimited != nil && isShortRateLimited(node, nowUTC) {
			summary.ShortCooldown++
			continue
		}
		if node.proxy.healthy.Load() {
			summary.Available++
		}
	}
	return summary
}

func (s *proxyBlacklistStore) Snapshot(now time.Time, nodes []*anonymousNode, isShortRateLimited func(*anonymousNode, time.Time) bool) ProxyBlacklistSnapshot {
	return ProxyBlacklistSnapshot{
		AnonymousPoolSummary: s.Summary(now, nodes, isShortRateLimited),
		Entries:              s.Entries(now),
	}
}

func (s *proxyBlacklistStore) pruneLocked(nowUTC time.Time) int {
	removed := 0
	for id, entry := range s.entries {
		if !entry.ExpiresAt.After(nowUTC) {
			delete(s.entries, id)
			removed++
		}
	}
	return removed
}

func (s *proxyBlacklistStore) persist(now time.Time) error {
	if s == nil || s.path == "" {
		return nil
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	return s.persistLocked(now)
}

func (s *proxyBlacklistStore) persistLocked(now time.Time) error {
	if s == nil || s.path == "" {
		return nil
	}
	nowUTC := now.UTC()
	s.mu.Lock()
	s.pruneLocked(nowUTC)
	loc := s.loc
	if loc == nil {
		loc = time.UTC
	}
	copied := make(map[string]ProxyBlacklistEntry, len(s.entries))
	for id, entry := range s.entries {
		copied[id] = entry
	}
	s.mu.Unlock()

	payload := proxyBlacklistDisk{
		Version:   proxyBlacklistVersion,
		Timezone:  loc.String(),
		UpdatedAt: nowUTC,
		Entries:   copied,
	}
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.WriteFileAtomic(s.path, append(raw, '\n'), false)
}
