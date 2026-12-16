package compression

import (
	"container/list"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

const (
	defaultLiveZoneMaxEntries    = 128
	defaultLiveZoneMaxTotalBytes = int64(32 << 20) // 32 MiB
	maxLiveZoneEntryBytes        = int64(2 << 20)  // 2 MiB
)

// LiveZoneKey uniquely scopes a frozen conversation prefix cache entry.
type LiveZoneKey struct {
	PrincipalID string
	SessionID   string
	ProviderID  string
	Protocol    string
	VariantHash string
}

// FrozenPrefixResult describes the outcome of attempting to freeze and reuse a cached prefix.
type FrozenPrefixResult struct {
	Hit            bool
	FrozenCount    int
	LiveStartIndex int
	RestoredSlots  map[int][]string
}

type liveZoneEntry struct {
	key                   LiveZoneKey
	prefixLen             int
	systemHash            string
	rawHashes             []string
	compressedPrefixSlots [][]string
	storedAt              time.Time
	expiresAt             time.Time
	sizeBytes             int64
}

// LiveZoneCache is a thread-safe bounded LRU cache that preserves byte-identical compressed
// prefixes across turns so upstream prompt caches and Gemini MultiTurn prefix matching stay hot.
type LiveZoneCache struct {
	mu            sync.Mutex
	maxEntries    int
	maxTotalBytes int64
	totalBytes    int64
	entries       map[LiveZoneKey]*list.Element
	lru           *list.List
	now           func() time.Time
}

// NewLiveZoneCache initializes a bounded LRU LiveZoneCache with safe defaults (128 entries, 32 MiB).
func NewLiveZoneCache(maxEntries int, maxTotalBytes int64) *LiveZoneCache {
	if maxEntries <= 0 {
		maxEntries = defaultLiveZoneMaxEntries
	}
	if maxTotalBytes <= 0 {
		maxTotalBytes = defaultLiveZoneMaxTotalBytes
	}
	return &LiveZoneCache{
		maxEntries:    maxEntries,
		maxTotalBytes: maxTotalBytes,
		entries:       make(map[LiveZoneKey]*list.Element, maxEntries),
		lru:           list.New(),
		now:           time.Now,
	}
}

// ComputeMessageHashes computes SHA-256 hex digests for top-level system slots and each
// message 0..N-1 over their raw pre-compression slot texts and structural metadata.
func ComputeMessageHashes(p *AdaptedPayload) (systemHash string, msgHashes []string) {
	if p == nil {
		return "", nil
	}

	sysH := sha256.New()
	fmt.Fprintf(sysH, "sys:%d:", len(p.SystemSlots))
	for _, s := range p.SystemSlots {
		if s == nil {
			sysH.Write([]byte("nil;"))
			continue
		}
		fmt.Fprintf(sysH, "%t|%d:%s;", s.HasCacheControl, len(s.Text), s.Text)
	}
	systemHash = hex.EncodeToString(sysH.Sum(nil))

	msgHashes = make([]string, len(p.Messages))
	for i := range p.Messages {
		msg := &p.Messages[i]
		h := sha256.New()
		fmt.Fprintf(
			h,
			"msg:%s|%s|%s|%s|%t|%t|%t|%t|%t|%d:",
			msg.Role,
			msg.OrigRole,
			msg.ResponseItemType,
			msg.CallID,
			msg.Dropped,
			msg.HasCacheControl,
			msg.HasToolUse,
			msg.HasThinking,
			msg.HasMedia,
			len(msg.Slots),
		)
		for _, s := range msg.Slots {
			if s == nil {
				h.Write([]byte("nil;"))
				continue
			}
			fmt.Fprintf(
				h,
				"%t|%t|%t|%d:%s|%d:%s;",
				s.HasCacheControl,
				s.IsToolResult,
				s.IsToolError,
				len(s.CallID),
				s.CallID,
				len(s.Text),
				s.Text,
			)
		}
		msgHashes[i] = hex.EncodeToString(h.Sum(nil))
	}

	return systemHash, msgHashes
}

// TryFreezePrefix checks whether a non-expired cached prefix matches p's system hash and raw
// messages 0..cached.PrefixLen-1 byte-for-byte. On hit, it writes the previously-compressed
// slot texts onto messages 0..cached.PrefixLen-1 so engines only process messages >= LiveStartIndex.
func (c *LiveZoneCache) TryFreezePrefix(key LiveZoneKey, p *AdaptedPayload, ttl time.Duration) FrozenPrefixResult {
	if c == nil || p == nil {
		return FrozenPrefixResult{}
	}

	systemHash, msgHashes := ComputeMessageHashes(p)

	c.mu.Lock()
	defer c.mu.Unlock()

	elem, ok := c.entries[key]
	if !ok {
		return FrozenPrefixResult{}
	}
	entry := elem.Value.(*liveZoneEntry)

	now := c.now()
	if (!entry.expiresAt.IsZero() && !now.Before(entry.expiresAt)) || (ttl > 0 && now.Sub(entry.storedAt) >= ttl) {
		c.removeElementLocked(elem)
		return FrozenPrefixResult{}
	}

	if entry.prefixLen <= 0 || len(p.Messages) <= entry.prefixLen {
		return FrozenPrefixResult{}
	}
	if entry.systemHash != systemHash {
		return FrozenPrefixResult{}
	}
	for i := 0; i < entry.prefixLen; i++ {
		if msgHashes[i] != entry.rawHashes[i] {
			return FrozenPrefixResult{}
		}
		if len(p.Messages[i].Slots) != len(entry.compressedPrefixSlots[i]) {
			return FrozenPrefixResult{}
		}
	}

	c.lru.MoveToFront(elem)

	restored := make(map[int][]string, entry.prefixLen)
	for i := 0; i < entry.prefixLen; i++ {
		saved := entry.compressedPrefixSlots[i]
		copied := make([]string, len(saved))
		for j, txt := range saved {
			slot := p.Messages[i].Slots[j]
			if slot != nil && !slot.HasCacheControl && !slot.IsToolError {
				slot.Text = txt
				copied[j] = txt
			} else if slot != nil {
				copied[j] = slot.Text
			}
		}
		restored[i] = copied
	}

	return FrozenPrefixResult{
		Hit:            true,
		FrozenCount:    entry.prefixLen,
		LiveStartIndex: entry.prefixLen,
		RestoredSlots:  restored,
	}
}

// StorePrefix records or refreshes a cached prefix entry, skipping oversized entries (>2 MiB)
// and evicting least-recently-used entries when maxEntries or maxTotalBytes is exceeded.
func (c *LiveZoneCache) StorePrefix(
	key LiveZoneKey,
	rawHashes []string,
	systemHash string,
	compressedPrefixSlots [][]string,
	ttl time.Duration,
) {
	if c == nil || len(rawHashes) == 0 || len(compressedPrefixSlots) != len(rawHashes) {
		return
	}

	sizeBytes := estimateLiveZoneEntryBytes(key, systemHash, rawHashes, compressedPrefixSlots)
	if sizeBytes > maxLiveZoneEntryBytes || sizeBytes > c.maxTotalBytes {
		return
	}

	copiedHashes := make([]string, len(rawHashes))
	copy(copiedHashes, rawHashes)

	copiedSlots := make([][]string, len(compressedPrefixSlots))
	for i, slots := range compressedPrefixSlots {
		row := make([]string, len(slots))
		copy(row, slots)
		copiedSlots[i] = row
	}

	c.mu.Lock()
	defer c.mu.Unlock()

	now := c.now()
	if existing, ok := c.entries[key]; ok {
		c.removeElementLocked(existing)
	}

	var expiresAt time.Time
	if ttl > 0 {
		expiresAt = now.Add(ttl)
	}

	entry := &liveZoneEntry{
		key:                   key,
		prefixLen:             len(copiedHashes),
		systemHash:            systemHash,
		rawHashes:             copiedHashes,
		compressedPrefixSlots: copiedSlots,
		storedAt:              now,
		expiresAt:             expiresAt,
		sizeBytes:             sizeBytes,
	}

	elem := c.lru.PushFront(entry)
	c.entries[key] = elem
	c.totalBytes += sizeBytes

	c.pruneExpiredLocked(now)
	for c.lru.Len() > c.maxEntries || c.totalBytes > c.maxTotalBytes {
		oldest := c.lru.Back()
		if oldest == nil {
			break
		}
		c.removeElementLocked(oldest)
	}
}

func (c *LiveZoneCache) pruneExpiredLocked(now time.Time) {
	for elem := c.lru.Back(); elem != nil; {
		prev := elem.Prev()
		entry := elem.Value.(*liveZoneEntry)
		if !entry.expiresAt.IsZero() && !now.Before(entry.expiresAt) {
			c.removeElementLocked(elem)
		}
		elem = prev
	}
}

func (c *LiveZoneCache) removeElementLocked(elem *list.Element) {
	entry := elem.Value.(*liveZoneEntry)
	delete(c.entries, entry.key)
	c.lru.Remove(elem)
	c.totalBytes -= entry.sizeBytes
	if c.totalBytes < 0 {
		c.totalBytes = 0
	}
}

func estimateLiveZoneEntryBytes(
	key LiveZoneKey,
	systemHash string,
	rawHashes []string,
	compressedPrefixSlots [][]string,
) int64 {
	total := int64(len(key.PrincipalID) + len(key.SessionID) + len(key.ProviderID) + len(key.Protocol) + len(key.VariantHash) + len(systemHash) + 128)
	for _, h := range rawHashes {
		total += int64(len(h)) + 16
	}
	for _, row := range compressedPrefixSlots {
		total += 24
		for _, s := range row {
			total += int64(len(s)) + 16
		}
	}
	return total
}
