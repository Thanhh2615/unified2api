package gateway

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	rand "math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"unified2api/internal/providers/opencode/config"
	"unified2api/internal/providers/opencode/httpx"
	"unified2api/internal/proxyintel"
)

// proxyTransport is one configured proxy route, or "direct", with its own HTTP
// clients: client for regular traffic and bun for the free-model traffic that
// goes out disguised as the Bun runtime (see Gateway.inferenceClient). pool
// marks a rotating proxy pool entry (#pool or pool+), whose health is never
// tracked. healthy is cleared by proxy-route failures and set again by
// upstream HTTP responses (see syncProxyResult) or a passing health check;
// checking claims the single health check allowed in flight.
type proxyTransport struct {
	index        int
	name         string
	host         string
	hostCached   bool
	pool         bool
	keysOnly     bool
	client       *http.Client
	bun          *http.Client
	healthy      atomic.Bool
	checking     atomic.Bool
	blockedUntil atomic.Int64
}

func (t *proxyTransport) proxyHostName() string {
	if t == nil {
		return ""
	}
	if t.hostCached {
		return t.host
	}
	return proxyHost(t.name)
}

// proxyTransports holds every configured proxy route, indexed by
// proxyTransport.index, shared by the key and anonymous node pools.
type proxyTransports struct {
	items []*proxyTransport
}

// blocked reports whether this exit is under the free tier's IP abuse block.
func (t *proxyTransport) blocked(now time.Time) bool {
	if t == nil {
		return false
	}
	return t.blockedUntil.Load() > now.UnixNano()
}

// markBlocked keeps this exit out of the anonymous cursor until until. The
// block is a property of the egress IP, so it is never cleared by a response
// from the same exit: only another exit can serve traffic in the meantime.
func (t *proxyTransport) markBlocked(until time.Time) {
	if t == nil {
		return
	}
	t.blockedUntil.Store(until.UnixNano())
}

// anonymousNodes gives the shared OpenCode "public" credential an independent
// cooldown per proxy. Unlike key nodes, anonymous nodes are never rebound:
// changing proxy is the failover mechanism because Zen rate-limits them by IP.
type anonymousNodes struct {
	nodes    []*anonymousNode
	next     atomic.Uint64
	cooldown time.Duration
	hasPool  bool
	// blacklist persists daily/long 429 exclusions across reloads/restarts;
	// resetLoc is the IANA timezone used for daily boundaries (default UTC).
	blacklist *proxyBlacklistStore
	resetLoc  *time.Location
	// breaker stops the whole lane after repeated failures or when every
	// exit is under the free tier's IP block: the lane then pauses for
	// backoff.base, doubling every further trip (one strike per trip) up to
	// backoff.max. A success closes the breaker. probing marks the single
	// half-open attempt allowed after the window expires.
	backoff        anonymousBackoff
	breakerMu      sync.Mutex
	breakerUntil   atomic.Int64
	breakerStrikes atomic.Int32
	consecutive    atomic.Int32
	probeSeq       atomic.Uint64
	probeOwner     atomic.Uint64
}

type anonymousBackoff struct {
	threshold int32
	base      time.Duration
	max       time.Duration
}

type anonymousNode struct {
	proxy                  *proxyTransport
	failures               atomic.Uint32
	cooldownUntil          atomic.Int64
	rateLimitCooldownUntil atomic.Int64
	rateLimitedUntil       atomic.Int64
	rateLimitStreak        atomic.Uint32
	last429Unix            atomic.Int64
	rateLimitReason        atomic.Value
	ewmaLatencyMs          atomic.Int64
	successStreak          atomic.Uint32
	lastSuccessUnix        atomic.Int64
}

func (n *anonymousNode) rateLimited(now time.Time) bool {
	if n == nil || (n.proxy != nil && n.proxy.pool) {
		return false
	}
	return n.rateLimitedUntil.Load() > now.UnixNano()
}

func (n *anonymousNode) rateLimitReasonText() string {
	if n == nil {
		return ""
	}
	if v, ok := n.rateLimitReason.Load().(string); ok {
		return v
	}
	return ""
}

// anonymousCursor walks the anonymous nodes for one request from start;
// offset counts the positions visited so far, used marks the nodes the
// first pass or the fallback of Next has already returned, and failedHosts
// tracks static proxy hosts that already failed in this walk so distinct hosts
// are tried before another port on the same IP.
type anonymousCursor struct {
	pool        *anonymousNodes
	start       int
	offset      int
	used        []bool
	failedHosts map[string]bool
	single      bool
}

func proxyHost(raw string) string {
	clean, isPool := config.ParseProxyEntry(raw)
	if isPool || config.DirectNetwork(clean) != "" {
		return ""
	}
	u, err := url.Parse(clean)
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(u.Hostname()))
}

// MarkHostFailed records the static proxy host behind node as failed for this
// cursor walk, so subsequent Next calls prefer other hosts before falling back
// to another port on the same host.
func (c *anonymousCursor) MarkHostFailed(node *anonymousNode) {
	if c == nil || node == nil || node.proxy == nil {
		return
	}
	host := node.proxy.proxyHostName()
	if host == "" {
		return
	}
	if c.failedHosts == nil {
		c.failedHosts = make(map[string]bool)
	}
	c.failedHosts[host] = true
}

// anonymousPool builds one anonymous node per proxy transport, or an empty
// pool when the anonymous tier is disabled.
func anonymousPool(enabled bool, transports *proxyTransports, cooldown time.Duration, backoff anonymousBackoff) *anonymousNodes {
	pool := &anonymousNodes{cooldown: cooldown, backoff: backoff, resetLoc: time.UTC}
	if !enabled || transports == nil {
		return pool
	}
	pool.nodes = make([]*anonymousNode, 0, len(transports.items))
	for _, proxy := range transports.items {
		if proxy.keysOnly {
			continue
		}
		if proxy.pool {
			pool.hasPool = true
		}
		pool.nodes = append(pool.nodes, &anonymousNode{proxy: proxy})
	}
	return pool
}

// AttachBlacklist binds a durable daily 429 store and reset timezone to p.
func (p *anonymousNodes) AttachBlacklist(store *proxyBlacklistStore, loc *time.Location) {
	if p == nil {
		return
	}
	if loc == nil {
		loc = time.UTC
	}
	p.blacklist = store
	p.resetLoc = loc
	if store != nil {
		store.SetTimezone(loc)
	}
}

func (p *anonymousNodes) isRateLimited(node *anonymousNode, now time.Time) bool {
	if p == nil || node == nil || node.proxy == nil || node.proxy.pool {
		return false
	}
	if node.rateLimited(now) {
		return true
	}
	if p.blacklist != nil {
		if _, ok := p.blacklist.IsBlacklisted(node.proxy.name, now); ok {
			return true
		}
	}
	return false
}

func (p *anonymousNodes) effectiveRateLimit(node *anonymousNode, now time.Time) (until time.Time, tier rateLimitTier, reason string, active bool) {
	if p == nil || node == nil || node.proxy == nil || node.proxy.pool {
		return time.Time{}, "", "", false
	}
	nowUTC := now.UTC()
	if p.blacklist != nil {
		if entry, ok := p.blacklist.IsBlacklisted(node.proxy.name, nowUTC); ok {
			until, tier, reason, active = entry.ExpiresAt.UTC(), rateLimitTierDaily, entry.Reason, true
		}
	}
	if raw := node.rateLimitedUntil.Load(); raw > nowUTC.UnixNano() {
		memUntil := time.Unix(0, raw).UTC()
		if !active || memUntil.After(until) {
			until = memUntil
			if !active {
				tier = rateLimitTierCooldown
				reason = node.rateLimitReasonText()
			}
			active = true
		}
	}
	return until, tier, reason, active
}

// HasAvailable reports whether at least one configured anonymous proxy is not
// IP-blocked (403) and not rate-limited/blacklisted (429).
func (p *anonymousNodes) HasAvailable(now time.Time) bool {
	if p == nil || len(p.nodes) == 0 {
		return false
	}
	nowUTC := now.UTC()
	for _, node := range p.nodes {
		if node == nil || node.proxy == nil {
			continue
		}
		if node.proxy.blocked(nowUTC) {
			continue
		}
		if node.proxy.pool {
			return true
		}
		if !p.isRateLimited(node, nowUTC) {
			return true
		}
	}
	return false
}

// AllRateLimited reports whether every configured static anonymous exit is
// excluded (429 rate-limited/blacklisted or 403 blocked), with at least one
// 429 exclusion active, and returns the earliest future 429 expiry timestamp.
func (p *anonymousNodes) AllRateLimited(now time.Time) (bool, time.Time) {
	if p == nil || len(p.nodes) == 0 || p.hasPool {
		return false, time.Time{}
	}
	nowUTC := now.UTC()
	var earliest time.Time
	saw429 := false
	for _, node := range p.nodes {
		if node == nil || node.proxy == nil {
			continue
		}
		if until, _, _, active := p.effectiveRateLimit(node, nowUTC); active {
			saw429 = true
			if earliest.IsZero() || until.Before(earliest) {
				earliest = until
			}
			continue
		}
		if node.proxy.blocked(nowUTC) {
			continue
		}
		return false, time.Time{}
	}
	return saw429, earliest
}

// ClearRateLimit clears in-memory 429 state (and persistent store entries if
// attached) for one proxy by fingerprint/redacted URL, or for all proxies when
// idOrRedacted is empty.
func (p *anonymousNodes) ClearRateLimit(idOrRedacted string, now time.Time) (int, error) {
	if p == nil {
		return 0, nil
	}
	target := strings.TrimSpace(idOrRedacted)
	clearedIDs := make(map[string]struct{})
	// Persist disk removal first so an atomic write failure does not leave RAM
	// and disk diverged.
	if p.blacklist != nil {
		var (
			storeIDs []string
			err      error
		)
		if target == "" {
			storeIDs, err = p.blacklist.clearAllIDs(now)
		} else {
			storeIDs, err = p.blacklist.removeIDs(target, now)
		}
		if err != nil {
			return 0, err
		}
		for _, id := range storeIDs {
			clearedIDs[id] = struct{}{}
		}
	}
	targetFP := config.Fingerprint(target)
	targetRedacted := config.RedactURL(target)
	cleanTarget, _ := config.ParseProxyEntry(target)
	cleanFP := config.Fingerprint(cleanTarget)
	cleanRedacted := config.RedactURL(cleanTarget)
	for _, node := range p.nodes {
		if node == nil || node.proxy == nil {
			continue
		}
		proxyID := config.Fingerprint(node.proxy.name)
		proxyRedacted := config.RedactURL(node.proxy.name)
		matched := target == "" ||
			proxyID == target ||
			proxyRedacted == target ||
			node.proxy.name == target ||
			(targetFP != "" && proxyID == targetFP) ||
			(targetRedacted != "" && proxyRedacted == targetRedacted) ||
			(cleanFP != "" && proxyID == cleanFP) ||
			(cleanRedacted != "" && proxyRedacted == cleanRedacted)
		if !matched {
			continue
		}
		prevRL := node.rateLimitedUntil.Swap(0)
		mirrored := node.rateLimitCooldownUntil.Swap(0)
		clearedCooldown := false
		if mirrored > 0 {
			clearedCooldown = node.cooldownUntil.CompareAndSwap(mirrored, 0)
		} else if prevRL > 0 {
			clearedCooldown = node.cooldownUntil.CompareAndSwap(prevRL, 0)
		}
		node.rateLimitStreak.Store(0)
		node.last429Unix.Store(0)
		node.rateLimitReason.Store("")
		if prevRL > 0 || clearedCooldown {
			clearedIDs[proxyID] = struct{}{}
		}
	}
	return len(clearedIDs), nil
}

func (p *anonymousNodes) Len() int {
	if p == nil {
		return 0
	}
	return len(p.nodes)
}

// blockedExits reports whether every configured exit is currently under the
// free tier's IP block, so no exit can serve the request.
func (p *anonymousNodes) blockedExits(now time.Time) bool {
	if p == nil || len(p.nodes) == 0 {
		return false
	}
	for _, node := range p.nodes {
		if node.proxy != nil && !node.proxy.blocked(now) {
			return false
		}
	}
	return true
}

// HasPool reports whether any node uses a rotating proxy pool (#pool), which
// lets callers make more attempts than there are nodes.
func (p *anonymousNodes) HasPool() bool {
	return p != nil && p.hasPool
}

// CursorForProxy returns a cursor whose first Next hands back the node that
// uses proxy and whose second returns nil, so a relay-pinned diagnostic
// attempts exactly one exit. A proxy outside the pool yields the same
// single-shot cursor over no node, which the caller reports as an error.
func (p *anonymousNodes) CursorForProxy(proxy *proxyTransport) anonymousCursor {
	c := anonymousCursor{pool: p, start: -1, single: true}
	if p == nil || proxy == nil {
		return c
	}
	c.offset = len(p.nodes)
	for i, node := range p.nodes {
		if node.proxy == proxy {
			c.start = i
			return c
		}
	}
	return c
}

// CursorFor returns a cursor whose first node is stable for a non-empty
// affinity key, keeping a conversation on one exit; an empty affinity rotates
// the starting node round-robin.
func (p *anonymousNodes) CursorFor(affinity string) anonymousCursor {
	if p == nil || len(p.nodes) == 0 {
		return anonymousCursor{pool: p}
	}
	start := 0
	if affinity == "" {
		start = int((p.next.Add(1) - 1) % uint64(len(p.nodes)))
	} else {
		hash := fnv.New64a()
		_, _ = hash.Write([]byte(affinity))
		start = int(hash.Sum64() % uint64(len(p.nodes)))
	}
	return anonymousCursor{pool: p, start: start}
}

// CursorForOffset is CursorFor shifted by offset nodes. A request that has
// already spent offset attempts starts on the next node instead of repeating
// the exit that just failed it.
func (p *anonymousNodes) CursorForOffset(affinity string, offset int) anonymousCursor {
	cursor := p.CursorFor(affinity)
	if p == nil || len(p.nodes) == 0 || offset <= 0 {
		return cursor
	}
	cursor.start = (cursor.start + offset) % len(p.nodes)
	return cursor
}

// AllowAttempt reports whether an anonymous attempt may run. An open breaker
// refuses every attempt. Once its window expires, exactly one caller wins the
// half-open probe, so the lane is not flooded before it is known to work
// again; every winner must release the probe through NoteSuccess, NoteFailure,
// NoteNeutral or ReleaseProbe.
func (p *anonymousNodes) AllowAttempt() (uint64, bool) {
	if p == nil || p.backoff.threshold < 1 {
		return 0, true
	}
	now := time.Now().UnixNano()
	until := p.breakerUntil.Load()
	if until == 0 && p.probeOwner.Load() == 0 {
		return 0, true
	}
	if until != 0 && now < until {
		return 0, false
	}
	p.breakerMu.Lock()
	defer p.breakerMu.Unlock()
	now = time.Now().UnixNano()
	until = p.breakerUntil.Load()
	if until == 0 {
		if p.probeOwner.Load() == 0 {
			return 0, true
		}
		return 0, false
	}
	if now < until || p.probeOwner.Load() != 0 {
		return 0, false
	}
	token := p.probeSeq.Add(1)
	p.probeOwner.Store(token)
	return token, true
}

// Open reports whether the breaker currently holds the lane shut. A half-open
// breaker whose window has expired reports false: the lane is being probed.
func (p *anonymousNodes) Open() bool {
	if p == nil {
		return false
	}
	until := p.breakerUntil.Load()
	return until != 0 && time.Now().UnixNano() < until
}

// ReleaseProbe returns an unused half-open probe slot only if token owns the
// active probe lease. Pre-trip callers (token == 0) and stale owners are ignored.
func (p *anonymousNodes) ReleaseProbe(token uint64) {
	if p == nil || token == 0 {
		return
	}
	p.breakerMu.Lock()
	defer p.breakerMu.Unlock()
	p.probeOwner.CompareAndSwap(token, 0)
}

// NoteSuccess closes the breaker and forgets the strikes when permitted by
// probe ownership (or when the breaker is closed and idle).
func (p *anonymousNodes) NoteSuccess(token uint64) {
	if p == nil {
		return
	}
	if token == 0 && p.breakerUntil.Load() == 0 && p.probeOwner.Load() == 0 && p.consecutive.Load() == 0 && p.breakerStrikes.Load() == 0 {
		return
	}
	p.breakerMu.Lock()
	defer p.breakerMu.Unlock()
	owner := p.probeOwner.Load()
	if owner != 0 {
		if token != owner {
			return
		}
	} else if p.breakerUntil.Load() != 0 {
		return
	}
	p.consecutive.Store(0)
	p.breakerStrikes.Store(0)
	p.probeOwner.Store(0)
	p.breakerUntil.Store(0)
}

// NoteNeutral releases a half-open probe and closes the breaker without
// counting a strike. Non-owners cannot disturb an active half-open probe or
// reopen an open breaker.
func (p *anonymousNodes) NoteNeutral(token uint64) {
	if p == nil {
		return
	}
	if token == 0 && p.breakerUntil.Load() == 0 && p.probeOwner.Load() == 0 && p.consecutive.Load() == 0 {
		return
	}
	p.breakerMu.Lock()
	defer p.breakerMu.Unlock()
	owner := p.probeOwner.Load()
	if owner != 0 {
		if token != owner {
			return
		}
	} else if p.breakerUntil.Load() != 0 {
		return
	}
	p.consecutive.Store(0)
	p.probeOwner.Store(0)
	p.breakerUntil.Store(0)
}

// NoteFailure records one failed attempt. It reports the pause window when the
// consecutive-failure threshold trips the breaker. A failure owned by the
// active half-open probe reopens the breaker immediately; stale non-owner
// failures cannot stomp an active probe or re-trip an open breaker.
func (p *anonymousNodes) NoteFailure(token uint64) (time.Duration, bool) {
	if p == nil || p.backoff.threshold < 1 {
		return 0, false
	}
	p.breakerMu.Lock()
	defer p.breakerMu.Unlock()
	owner := p.probeOwner.Load()
	until := p.breakerUntil.Load()
	if owner != 0 {
		if token != owner {
			return 0, false
		}
		return p.tripLocked()
	}
	if until != 0 {
		return 0, false
	}
	if p.consecutive.Add(1) < p.backoff.threshold {
		return 0, false
	}
	return p.tripLocked()
}

// ForceOpen trips the breaker immediately unless a different active half-open
// probe already holds ownership.
func (p *anonymousNodes) ForceOpen(token uint64) (time.Duration, bool) {
	if p == nil || p.backoff.threshold < 1 {
		return 0, false
	}
	p.breakerMu.Lock()
	defer p.breakerMu.Unlock()
	if owner := p.probeOwner.Load(); owner != 0 && token != owner {
		return 0, false
	}
	return p.tripLocked()
}

// tripLocked opens the breaker for the next backoff window and clears probeOwner.
func (p *anonymousNodes) tripLocked() (time.Duration, bool) {
	p.consecutive.Store(0)
	strike := p.breakerStrikes.Add(1)
	pause := p.backoff.base << min(strike-1, 30)
	if pause > p.backoff.max || pause <= 0 {
		pause = p.backoff.max
	}
	p.breakerUntil.Store(time.Now().Add(pause).UnixNano())
	p.probeOwner.Store(0)
	return pause, true
}

// Next returns the next eligible anonymous proxy to try.
//
// Exits currently blocked (403) or rate-limited/blacklisted (429) are strictly
// excluded from both the primary pass and the transient fallback pass.
// On the first pick for a cursor, the session's sticky start node wins when
// clean so prompt cache affinity is preserved. Subsequent picks prioritize
// healthy, uncooled exits on distinct hosts with the best EWMA latency (falling
// back to unexplored clean exits in cursor order), then same-host clean exits,
// and finally transient 5xx/unhealthy exits — never 429 or 403 exits.
func (c *anonymousCursor) Next() *anonymousNode {
	if c.pool == nil || len(c.pool.nodes) == 0 {
		return nil
	}
	n := len(c.pool.nodes)
	if c.used == nil {
		c.used = make([]bool, n)
	}
	if c.single {
		index := c.start
		c.start = -1
		if index < 0 || index >= n {
			return nil
		}
		return c.pool.nodes[index]
	}
	nowTime := time.Now().UTC()
	now := nowTime.UnixNano()
	isExcluded := func(node *anonymousNode) bool {
		if node == nil || node.proxy == nil {
			return true
		}
		if node.proxy.blockedUntil.Load() > now {
			return true
		}
		return c.pool.isRateLimited(node, nowTime)
	}
	hasFailedHost := func(node *anonymousNode) bool {
		if len(c.failedHosts) == 0 || node.proxy == nil {
			return false
		}
		host := node.proxy.proxyHostName()
		return host != "" && c.failedHosts[host]
	}

	// Pass 0: preserve sticky session affinity on the first pick when clean.
	if c.offset == 0 {
		idx := c.start % n
		if idx < 0 {
			idx += n
		}
		node := c.pool.nodes[idx]
		c.offset = 1
		if !c.used[idx] && !isExcluded(node) && (node.proxy.pool || (!hasFailedHost(node) && node.proxy.healthy.Load() && node.cooldownUntil.Load() <= now)) {
			c.used[idx] = true
			return node
		}
	}

	// Pass 1: score clean, healthy, uncooled static exits (distinct hosts first,
	// then same-host alternate ports) while returning #pool transports immediately.
	const slowEWMAThresholdMs = 5000
	candidateRank := func(node *anonymousNode) (rank int, score int64) {
		ewma := node.ewmaLatencyMs.Load()
		if ewma <= 0 {
			return 1, 0 // fresh or unmeasured clean exit (e.g. catalog refresh)
		}
		bonus := int64(min(node.successStreak.Load(), 5)) * 25
		if ewma <= slowEWMAThresholdMs {
			return 2, ewma - bonus // proven fast clean exit
		}
		return 0, ewma - bonus // proven slow exit
	}
	betterCandidate := func(curIdx int, curRank int, curScore int64, bestIdx int, bestRank int, bestScore int64) bool {
		if bestIdx < 0 {
			return true
		}
		if curRank != bestRank {
			return curRank > bestRank
		}
		if curRank != 1 && curScore != bestScore {
			return curScore < bestScore
		}
		return false // preserve cursor step order on ties
	}

	bestDiffIdx, bestDiffRank, bestDiffScore := -1, -1, int64(0)
	bestSameIdx, bestSameRank, bestSameScore := -1, -1, int64(0)
	for step := range n {
		idx := (c.start + step) % n
		if c.used[idx] {
			continue
		}
		node := c.pool.nodes[idx]
		if isExcluded(node) {
			c.used[idx] = true
			continue
		}
		if node.proxy.pool {
			c.used[idx] = true
			return node
		}
		if !node.proxy.healthy.Load() || node.cooldownUntil.Load() > now {
			continue
		}
		rank, score := candidateRank(node)
		if !hasFailedHost(node) {
			if betterCandidate(idx, rank, score, bestDiffIdx, bestDiffRank, bestDiffScore) {
				bestDiffIdx, bestDiffRank, bestDiffScore = idx, rank, score
			}
		} else if betterCandidate(idx, rank, score, bestSameIdx, bestSameRank, bestSameScore) {
			bestSameIdx, bestSameRank, bestSameScore = idx, rank, score
		}
	}
	if bestDiffIdx >= 0 {
		c.used[bestDiffIdx] = true
		return c.pool.nodes[bestDiffIdx]
	}
	if c.pool.hasPool {
		for range n {
			idx := (c.start + c.offset) % n
			c.offset++
			node := c.pool.nodes[idx]
			if node.proxy.pool && !isExcluded(node) {
				return node
			}
		}
	}
	if bestSameIdx >= 0 {
		c.used[bestSameIdx] = true
		return c.pool.nodes[bestSameIdx]
	}

	// Pass 2: transient fallback only for non-429, non-403 nodes (e.g. 5xx
	// cooldown or transiently unhealthy transport).
	choice := -1
	var earliest int64
	choiceHealthy := false
	for step := range n {
		idx := (c.start + step) % n
		if c.used[idx] {
			continue
		}
		node := c.pool.nodes[idx]
		if isExcluded(node) {
			c.used[idx] = true
			continue
		}
		healthy := node.proxy.healthy.Load()
		until := node.cooldownUntil.Load()
		if choice < 0 || (healthy && !choiceHealthy) || (healthy == choiceHealthy && until < earliest) {
			choice, earliest, choiceHealthy = idx, until, healthy
		}
	}
	if choice >= 0 {
		c.used[choice] = true
		return c.pool.nodes[choice]
	}
	return nil
}

func (p *anonymousNodes) MarkSuccess(node *anonymousNode) {
	p.MarkSuccessWithLatency(node, 0)
}

// MarkSuccessWithLatency resets failure/429 streaks and updates the node's
// EWMA latency (alpha = 0.25) so failover prefers fast, proven exits.
func (p *anonymousNodes) MarkSuccessWithLatency(node *anonymousNode, latency time.Duration) {
	if node == nil {
		return
	}
	node.failures.Store(0)
	node.rateLimitCooldownUntil.Store(0)
	node.cooldownUntil.Store(0)
	node.rateLimitedUntil.Store(0)
	node.rateLimitStreak.Store(0)
	node.last429Unix.Store(0)
	node.rateLimitReason.Store("")
	node.successStreak.Add(1)
	node.lastSuccessUnix.Store(time.Now().UTC().UnixNano())
	if latency > 0 {
		ms := max(latency.Milliseconds(), 1)
		prev := node.ewmaLatencyMs.Load()
		if prev <= 0 {
			node.ewmaLatencyMs.Store(ms)
		} else {
			node.ewmaLatencyMs.Store((prev*3 + ms) / 4)
		}
	}
}

// MarkRateLimited records an upstream 429 for node using upstream reset hints
// and two-stage escalation (15m RAM cooldown -> durable daily blacklist).
// Rotating #pool nodes are left unpenalized because each request draws a fresh
// egress connection.
func (p *anonymousNodes) MarkRateLimited(node *anonymousNode, signal rateLimitSignal, model string, now time.Time) rateLimitDecision {
	if p == nil || node == nil || node.proxy == nil || node.proxy.pool {
		return rateLimitDecision{}
	}
	nowUTC := now.UTC()
	prevAt := node.last429Unix.Swap(nowUTC.UnixNano())
	var streak uint32
	if prevAt > 0 && nowUTC.Sub(time.Unix(0, prevAt)) <= escalationWindow {
		streak = node.rateLimitStreak.Add(1)
	} else {
		node.rateLimitStreak.Store(1)
		streak = 1
	}
	loc := p.resetLoc
	if loc == nil {
		loc = time.UTC
	}
	proxyID := config.Fingerprint(node.proxy.name)
	decision := resolveRateLimitExpiry(nowUTC, signal, streak, loc, proxyID)
	untilNano := decision.Until.UTC().UnixNano()
	if existing := node.rateLimitedUntil.Load(); existing < untilNano {
		node.rateLimitedUntil.Store(untilNano)
	}
	node.rateLimitReason.Store(decision.Reason)
	node.successStreak.Store(0)
	if decision.Persist && p.blacklist != nil {
		if err := p.blacklist.Add(node.proxy.name, decision, model, nowUTC); err != nil && p.blacklist.logger != nil {
			p.blacklist.logger.Warn("proxy blacklist persist failed", "component", "upstream", "event", "proxy_blacklist_persist_failed", "proxy", config.RedactURL(node.proxy.name), "error", err)
		}
	}
	return decision
}

// RestoreProxy clears transient failure cooldowns for anonymous nodes bound to
// a recovered proxy. Active 429 rate-limit exclusions and daily blacklists are
// deliberately preserved.
func (p *anonymousNodes) RestoreProxy(proxy *proxyTransport) int {
	if p == nil || proxy == nil {
		return 0
	}
	cleared := 0
	for _, node := range p.nodes {
		if node.proxy != proxy {
			continue
		}
		if node.cooldownUntil.Load() == 0 && node.failures.Load() == 0 {
			continue
		}
		node.failures.Store(0)
		node.rateLimitCooldownUntil.Store(0)
		node.cooldownUntil.Store(0)
		cleared++
	}
	return cleared
}

// maxAnonymousRetryAfterMultiplier bounds transient non-429 backoff on the
// anonymous lane. Upstream 429 exclusions are handled via MarkRateLimited
// without the 5-minute truncation.
const maxAnonymousRetryAfterMultiplier = 8

// MarkFailure cools node down after an error or a 401, 403, 429 or 5xx
// response; any other response leaves it untouched, and #pool nodes are never
// cooled. A 429 delegates to MarkRateLimited while mirroring cooldownUntil for
// legacy callers that inspect it.
func (p *anonymousNodes) MarkFailure(node *anonymousNode, resp *http.Response, err error) {
	if node == nil || (node.proxy != nil && node.proxy.pool) {
		return
	}
	if err == nil && resp != nil && resp.StatusCode == http.StatusTooManyRequests {
		now := time.Now().UTC()
		sig := parseRateLimitSignal(resp, now)
		dec := p.MarkRateLimited(node, sig, "", now)
		if !dec.Until.IsZero() {
			untilNano := dec.Until.UnixNano()
			node.rateLimitCooldownUntil.Store(untilNano)
			node.cooldownUntil.Store(untilNano)
		}
		return
	}
	if err == nil && resp != nil && resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden && resp.StatusCode < 500 {
		return
	}
	failures := node.failures.Add(1)
	base := p.cooldown
	maxDelay := p.cooldown * maxAnonymousRetryAfterMultiplier
	delay := min(base*time.Duration(1<<min(failures-1, 3)), maxDelay)
	if resp != nil {
		if retryAfter := parseRetryAfter(resp.Header.Get("Retry-After")); retryAfter > delay {
			delay = min(retryAfter, maxDelay)
		}
	}
	node.rateLimitCooldownUntil.Store(0)
	node.cooldownUntil.Store(time.Now().Add(delay).UnixNano())
	node.successStreak.Store(0)
}

func (p *proxyTransports) hasHealthy() bool {
	for _, proxy := range p.items {
		if proxy.healthy.Load() {
			return true
		}
	}
	return false
}

func (p *proxyTransports) healthCounts() (total, healthy int) {
	if p == nil {
		return 0, 0
	}
	for _, proxy := range p.items {
		if proxy.healthy.Load() {
			healthy++
		}
	}
	return len(p.items), healthy
}

// transportPool builds the HTTP clients of every configured proxy entry, each
// entry starting healthy: a regular client and a Bun-disguised one
// (httpx.BunTransport) sharing the proxy, connect timeout, idle settings and
// responseHeaderTimeout as their header wait. A #pool entry gets HTTP/1.1
// transports without keep-alives, so every attempt opens a new connection
// through the pool; "direct" dials the upstream without any proxy, ignoring
// the proxy environment variables.
func transportPool(proxies []string, cfg config.PerformanceConfig, responseHeaderTimeout time.Duration) (*proxyTransports, error) {
	p := &proxyTransports{items: make([]*proxyTransport, 0, len(proxies))}
	for _, raw := range proxies {
		clean, isPool := config.ParseProxyEntry(raw)
		transport := http.DefaultTransport.(*http.Transport).Clone()
		transport.MaxIdleConns = cfg.MaxIdleConns
		transport.MaxIdleConnsPerHost = cfg.MaxIdleConnsPerHost
		transport.MaxConnsPerHost = cfg.MaxConnsPerHost
		transport.IdleConnTimeout = time.Duration(cfg.IdleConnTimeoutSeconds) * time.Second
		transport.ResponseHeaderTimeout = responseHeaderTimeout
		transport.ForceAttemptHTTP2 = !isPool
		transport.DisableKeepAlives = isPool
		if isPool {
			// Cloning DefaultTransport after its first dial inherits the
			// already-configured HTTP/2 ALPN and TLSNextProto map, which ignores
			// DisableKeepAlives and req.Close and multiplexes every request over
			// one CONNECT tunnel. An explicit empty TLSNextProto map and HTTP/1.1
			// ALPN force a brand-new TCP + CONNECT tunnel per attempt.
			transport.TLSNextProto = make(map[string]func(authority string, c *tls.Conn) http.RoundTripper)
			if transport.TLSClientConfig == nil {
				transport.TLSClientConfig = &tls.Config{NextProtos: []string{"http/1.1"}}
			} else {
				tlsCfg := transport.TLSClientConfig.Clone()
				tlsCfg.NextProtos = []string{"http/1.1"}
				transport.TLSClientConfig = tlsCfg
			}
		}
		dialer := &net.Dialer{
			Timeout:   time.Duration(cfg.ConnectTimeoutSeconds) * time.Second,
			KeepAlive: 30 * time.Second,
		}
		transport.DialContext = dialer.DialContext
		var proxyURL *url.URL
		var directDial func(context.Context, string, string) (net.Conn, error)
		if network := config.DirectNetwork(clean); network != "" {
			transport.Proxy = nil
			directDial = func(ctx context.Context, _ string, address string) (net.Conn, error) {
				return dialer.DialContext(ctx, network, address)
			}
			transport.DialContext = directDial
		} else {
			u, err := url.Parse(clean)
			if err != nil {
				return nil, fmt.Errorf("parse proxy %s: %w", config.RedactURL(raw), err)
			}
			transport.Proxy = http.ProxyURL(u)
			proxyintel.AttachConnectDiagnostics(transport)
			proxyURL = u
		}
		bun, err := httpx.NewBunTransport(httpx.BunOptions{
			Proxy:                 proxyURL,
			DialContext:           directDial,
			ConnectTimeout:        time.Duration(cfg.ConnectTimeoutSeconds) * time.Second,
			ResponseHeaderTimeout: responseHeaderTimeout,
			IdleConnTimeout:       transport.IdleConnTimeout,
			MaxIdleConnsPerHost:   cfg.MaxIdleConnsPerHost,
			DisableKeepAlives:     isPool,
		})
		if err != nil {
			return nil, fmt.Errorf("proxy %s: %w", config.RedactURL(raw), err)
		}
		// Redirects can forward x-api-key and replay an inference body to a
		// different origin. The configured endpoint owns the request directly.
		rejectRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		proxy := &proxyTransport{
			index: len(p.items), name: raw, host: proxyHost(raw), hostCached: true, pool: isPool,
			client: &http.Client{Transport: transport, CheckRedirect: rejectRedirect},
			bun:    &http.Client{Transport: bun, CheckRedirect: rejectRedirect},
		}
		proxy.healthy.Store(true)
		p.items = append(p.items, proxy)
	}
	return p, nil
}

// proxyHealthResult is the outcome of one health check. failed is set only
// for a proxy-route failure (see isProxyFailure), and wasHealthy is the
// healthy flag as it stood before the check updated it.
type proxyHealthResult struct {
	proxy      *proxyTransport
	err        error
	failed     bool
	wasHealthy bool
}

// CheckHealth concurrently rechecks only proxies already marked unhealthy and
// waits for every check to finish. Healthy proxies, #pool transports and
// proxies whose check is already in flight are skipped. Any HTTP response
// from the test URL proves that the route is reachable and restores the
// proxy; any error keeps it unhealthy.
func (p *proxyTransports) CheckHealth(ctx context.Context, target string, timeout time.Duration) []proxyHealthResult {
	results := make(chan proxyHealthResult, len(p.items))
	checks := 0
	for _, proxy := range p.items {
		if proxy.pool || proxy.healthy.Load() || !proxy.checking.CompareAndSwap(false, true) {
			continue
		}
		// A real request may have restored the proxy between the first health
		// read and claiming this check.
		if proxy.healthy.Load() {
			proxy.checking.Store(false)
			continue
		}
		checks++
		go func() {
			results <- p.checkClaimedProxy(ctx, proxy, target, timeout)
		}()
	}
	out := make([]proxyHealthResult, 0, checks)
	for range checks {
		out = append(out, <-results)
	}
	return out
}

// checkClaimedProxy sends one GET to target through proxy after the caller
// has acquired checking, and releases that claim when done. Any HTTP response
// marks the proxy healthy, a proxy-route failure marks it unhealthy, and any
// other error leaves the flag as it is.
func (p *proxyTransports) checkClaimedProxy(ctx context.Context, proxy *proxyTransport, target string, timeout time.Duration) proxyHealthResult {
	defer proxy.checking.Store(false)
	checkCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(checkCtx, http.MethodGet, target, nil)
	if err == nil {
		req.Header.Set("User-Agent", httpx.V2UserAgent())
		// Probe with the same client free-model traffic uses. The Bun client
		// reproduces the official OpenCode client's TLS fingerprint, so a probe
		// through it measures the path it judges instead of a plain Go TLS
		// handshake that some origins treat differently.
		probeClient := proxy.client
		if proxy.bun != nil {
			probeClient = proxy.bun
		}
		resp, requestErr := probeClient.Do(req)
		err = requestErr
		if resp != nil {
			_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
			_ = resp.Body.Close()
		}
	}
	result := proxyHealthResult{proxy: proxy, err: err, wasHealthy: proxy.healthy.Load()}
	if err == nil {
		result.wasHealthy = proxy.healthy.Swap(true)
	} else if !errors.Is(err, context.Canceled) {
		// A probe is a plain HTTP GET issued *through* the proxy. If it did not
		// return a response, this proxy cannot currently serve traffic — the
		// CONNECT was refused, the tunnel broke, the connection was reset, or it
		// timed out. Every such outcome must count as a failure.
		//
		// isProxyFailure() only recognized timeouts and ECONNREFUSED, so a proxy
		// whose CONNECT is rejected for any other reason (a provider refusing
		// with its own error, e.g. an exhausted-bandwidth response) was reported
		// as "inconclusive". It then stayed healthy forever: never taken out of
		// rotation, never re-bound for key traffic. Only cancellation is exempt,
		// because that says the *caller* gave up, not that the proxy is down.
		result.failed = true
		result.wasHealthy = proxy.healthy.Swap(false)
	}
	return result
}

// isProxyFailure deliberately recognizes only failures that say the proxy
// route is unavailable: a timeout or a connection refusal. HTTP responses,
// timeouts in the first-event wait (the upstream already answered with
// headers) and unrelated transport/protocol errors must not evict a proxy.
func isProxyFailure(err error) bool {
	if errors.Is(err, errFirstEventTimeout) || upstreamAccepted(err) {
		return false // The upstream accepted HTTP; slow generation is not a broken proxy.
	}
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	var timeout interface{ Timeout() bool }
	return errors.As(err, &timeout) && timeout.Timeout()
}

// upstreamNode keeps a key stable while allowing its proxy binding to change
// atomically when a proxy becomes unavailable.
type upstreamNode struct {
	key              string
	index            int
	preferredProxy   int
	bound            bool
	proxyIndex       atomic.Int64
	failures         atomic.Uint32
	cooldownUntil    atomic.Int64
	rateLimitedUntil atomic.Int64
}

// upstreamNodes is one tier's key pool. bindingsMu serializes rebinding and
// guards bindingCount, the number of keys bound to each proxy index; a node's
// proxyIndex is atomic, so reading a binding needs no lock.
type upstreamNodes struct {
	nodes        []*upstreamNode
	transports   *proxyTransports
	next         atomic.Uint64
	cooldown     time.Duration
	bindingsMu   sync.Mutex
	bindingCount []int
}

// nodePool distributes keys over proxies. When explicit proxy bindings are
// configured, bound keys are permanently pinned to their specified proxy and
// fail closed if that proxy fails. Unbound keys are distributed in round-robin
// order and can fail over to other proxies.
func nodePool(keys []string, transports *proxyTransports, cooldown time.Duration, bindings map[string]string, keysDirect bool) (*upstreamNodes, error) {
	if transports == nil || len(transports.items) == 0 {
		return nil, fmt.Errorf("at least one proxy transport is required")
	}
	pool := &upstreamNodes{
		nodes:        make([]*upstreamNode, 0, len(keys)),
		transports:   transports,
		cooldown:     cooldown,
		bindingCount: make([]int, len(transports.items)),
	}
	if len(keys) == 0 {
		return pool, nil
	}
	proxyMap := make(map[string]int, len(transports.items)*2)
	for i, t := range transports.items {
		proxyMap[t.name] = i
		clean, _ := config.ParseProxyEntry(t.name)
		proxyMap[clean] = i
	}

	for i, key := range keys {
		fp := config.Fingerprint(key)
		targetProxy, hasBinding := bindings[fp]
		if !hasBinding {
			targetProxy, hasBinding = bindings[key]
		}
		if !hasBinding && keysDirect {
			targetProxy, hasBinding = "direct", true
		}

		var proxyIndex int
		var bound bool
		if hasBinding {
			idx, ok := proxyMap[targetProxy]
			if !ok {
				cleanTarget, _ := config.ParseProxyEntry(targetProxy)
				idx, ok = proxyMap[cleanTarget]
			}
			if !ok {
				return nil, fmt.Errorf("bound proxy %q for key %s not found in transports", targetProxy, config.KeyDisplayID(key))
			}
			proxyIndex = idx
			bound = true
		} else {
			proxyIndex = i % len(transports.items)
			bound = false
		}

		node := &upstreamNode{
			key:            key,
			index:          i,
			preferredProxy: proxyIndex,
			bound:          bound,
		}
		node.proxyIndex.Store(int64(proxyIndex))
		pool.nodes = append(pool.nodes, node)
		pool.bindingCount[proxyIndex]++
	}
	return pool, nil
}

// RestoreProxy moves keys that were originally assigned to a recovered proxy
// back to it, clearing their failure counts and cooldowns, and returns how
// many keys moved. Proxies without an original key simply become healthy
// failover candidates again.
func (p *upstreamNodes) RestoreProxy(recoveredProxy int) int {
	if p == nil || p.transports == nil || recoveredProxy < 0 || recoveredProxy >= len(p.transports.items) {
		return 0
	}
	p.bindingsMu.Lock()
	defer p.bindingsMu.Unlock()

	moved := 0
	for _, node := range p.nodes {
		current := int(node.proxyIndex.Load())
		if node.preferredProxy != recoveredProxy {
			continue
		}
		if node.bound {
			// Clear transient proxy failures/cooldown so bound node resumes
			// traffic on recovered proxy, while preserving any active 429.
			node.failures.Store(0)
			if rl := node.rateLimitedUntil.Load(); rl > time.Now().UnixNano() {
				node.cooldownUntil.Store(rl)
			} else {
				node.cooldownUntil.Store(0)
			}
			continue
		}
		if current == recoveredProxy {
			continue
		}
		if current >= 0 && current < len(p.bindingCount) {
			p.bindingCount[current]--
		}
		p.bindingCount[recoveredProxy]++
		node.proxyIndex.Store(int64(recoveredProxy))
		node.failures.Store(0)
		if rl := node.rateLimitedUntil.Load(); rl > time.Now().UnixNano() {
			node.cooldownUntil.Store(rl)
		} else {
			node.cooldownUntil.Store(0)
		}
		moved++
	}
	return moved
}

func (p *upstreamNodes) Len() int { return len(p.nodes) }

// NodeByID resolves a node by its stable fingerprint. Callers only ever hold
// the fingerprint, never the key value, so the lookup cannot leak a secret.
func (p *upstreamNodes) NodeByID(id string) *upstreamNode {
	if p == nil || id == "" {
		return nil
	}
	for _, node := range p.nodes {
		if config.Fingerprint(node.key) == id {
			return node
		}
	}
	return nil
}

func (p *upstreamNodes) Proxy(node *upstreamNode) *proxyTransport {
	if p == nil || node == nil || p.transports == nil {
		return nil
	}
	index := int(node.proxyIndex.Load())
	if index < 0 || index >= len(p.transports.items) {
		return nil
	}
	return p.transports.items[index]
}

// RebindProxy moves every key currently using failedProxy to the least-loaded
// healthy proxy. Empty proxies are selected in configuration order; otherwise
// one of the least-loaded proxies is chosen at random. If every alternative is
// currently unhealthy, it still moves the key to the least-loaded alternative.
// Moved keys start with a clean failure count and cooldown. It returns how
// many keys moved; with a single proxy there is nowhere to move them.
func (p *upstreamNodes) RebindProxy(failedProxy int) int {
	if p == nil || p.transports == nil || len(p.transports.items) < 2 || failedProxy < 0 || failedProxy >= len(p.transports.items) {
		return 0
	}
	p.bindingsMu.Lock()
	defer p.bindingsMu.Unlock()

	moved := 0
	for _, node := range p.nodes {
		if int(node.proxyIndex.Load()) != failedProxy {
			continue
		}
		if node.bound {
			// Fail-closed: bound nodes never migrate to another proxy or direct route.
			continue
		}
		target := p.replacementLocked(failedProxy, true)
		if target < 0 {
			target = p.replacementLocked(failedProxy, false)
		}
		if target < 0 {
			continue
		}
		p.bindingCount[failedProxy]--
		p.bindingCount[target]++
		node.proxyIndex.Store(int64(target))
		node.failures.Store(0)
		if rl := node.rateLimitedUntil.Load(); rl > time.Now().UnixNano() {
			node.cooldownUntil.Store(rl)
		} else {
			node.cooldownUntil.Store(0)
		}
		moved++
	}
	return moved
}

// replacementLocked picks the proxy a key leaving failedProxy moves to: the
// first proxy in configuration order with no keys bound, otherwise a random
// one of the least-loaded, considering only healthy proxies when healthyOnly
// is set. It returns -1 when no proxy qualifies. The caller must hold
// bindingsMu.
func (p *upstreamNodes) replacementLocked(failedProxy int, healthyOnly bool) int {
	minimum := int(^uint(0) >> 1)
	candidates := make([]int, 0, len(p.transports.items)-1)
	for i := range p.transports.items {
		if i == failedProxy || healthyOnly && !p.transports.items[i].healthy.Load() {
			continue
		}
		count := p.bindingCount[i]
		if count == 0 {
			return i
		}
		if count < minimum {
			minimum = count
			candidates = candidates[:0]
			candidates = append(candidates, i)
		} else if count == minimum {
			candidates = append(candidates, i)
		}
	}
	if len(candidates) == 0 {
		return -1
	}
	return candidates[rand.IntN(len(candidates))]
}

type nodeCursor struct {
	pool      *upstreamNodes
	next      int
	triedMask uint64
	triedSet  map[int]struct{}
}

func (c *nodeCursor) isTried(i int) bool {
	if i < 64 {
		return (c.triedMask & (uint64(1) << i)) != 0
	}
	_, ok := c.triedSet[i]
	return ok
}

func (c *nodeCursor) markTried(i int) {
	if i < 64 {
		c.triedMask |= uint64(1) << i
		return
	}
	if c.triedSet == nil {
		c.triedSet = make(map[int]struct{})
	}
	c.triedSet[i] = struct{}{}
}

func (p *upstreamNodes) HasBound() bool {
	if p == nil {
		return false
	}
	for _, n := range p.nodes {
		if n.bound {
			return true
		}
	}
	return false
}

// Cursor reserves a different starting node for each concurrent request.
// Selection is delayed until Next, so a node marked failed by the preceding
// attempt is immediately skipped. Both Cursor and Next allocate no memory.
func (p *upstreamNodes) Cursor() nodeCursor {
	if len(p.nodes) == 0 {
		return nodeCursor{pool: p}
	}
	return nodeCursor{pool: p, next: int((p.next.Add(1) - 1) % uint64(len(p.nodes)))}
}

// CursorFor returns a cursor whose first choice is stable for the supplied
// affinity key. This keeps every turn in a conversation on the same upstream
// key while retaining Next's cooldown-aware failover behavior. Empty affinity
// keys keep the round-robin behavior used by background tasks.
func (p *upstreamNodes) CursorFor(affinity string) nodeCursor {
	if affinity == "" || len(p.nodes) == 0 {
		return p.Cursor()
	}
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(affinity))
	return nodeCursor{pool: p, next: int(hash.Sum64() % uint64(len(p.nodes)))}
}

// Next chooses an uncooled key on a healthy proxy first, then the earliest
// non-429 cooling key on any healthy proxy, then an uncooled key on an
// unhealthy proxy, then the earliest non-429 cooldown overall. Keys currently
// under an upstream 429 (rateLimitedUntil > now) are strictly skipped so
// callers fail fast instead of hammering rate-limited keys.
func (c *nodeCursor) Next() *upstreamNode {
	if c.pool == nil || len(c.pool.nodes) == 0 {
		return nil
	}
	now := time.Now().UnixNano()
	ready, healthyReady := -1, -1
	var earliest, healthyEarliest int64
	choice, healthyChoice := -1, -1
	for offset := range len(c.pool.nodes) {
		i := (c.next + offset) % len(c.pool.nodes)
		if c.isTried(i) {
			continue
		}
		node := c.pool.nodes[i]
		if node.rateLimitedUntil.Load() > now {
			continue
		}
		proxy := c.pool.Proxy(node)
		healthy := proxy != nil && proxy.healthy.Load()
		until := node.cooldownUntil.Load()
		if until <= now {
			if healthy {
				healthyReady = i
				break
			}
			if ready < 0 {
				ready = i
			}
			continue
		}
		if healthy && (healthyChoice < 0 || until < healthyEarliest) {
			healthyChoice, healthyEarliest = i, until
		}
		if choice < 0 || until < earliest {
			choice, earliest = i, until
		}
	}
	if healthyReady >= 0 {
		choice = healthyReady
	} else if healthyChoice >= 0 {
		choice = healthyChoice
	} else if ready >= 0 {
		choice = ready
	} else if choice < 0 {
		return nil
	}
	c.markTried(choice)
	c.next = (choice + 1) % len(c.pool.nodes)
	return c.pool.nodes[choice]
}

// NextAvailableAfter returns the earliest future 429 expiry across keys in p
// when all keys are currently rate-limited, or zero if any key is eligible.
func (p *upstreamNodes) NextAvailableAfter(now time.Time) time.Time {
	if p == nil || len(p.nodes) == 0 {
		return time.Time{}
	}
	nowNano := now.UTC().UnixNano()
	var earliest int64
	for _, node := range p.nodes {
		rl := node.rateLimitedUntil.Load()
		if rl <= nowNano {
			return time.Time{}
		}
		if earliest == 0 || rl < earliest {
			earliest = rl
		}
	}
	if earliest == 0 {
		return time.Time{}
	}
	return time.Unix(0, earliest).UTC()
}

func (p *upstreamNodes) MarkSuccess(node *upstreamNode) {
	node.failures.Store(0)
	node.cooldownUntil.Store(0)
	node.rateLimitedUntil.Store(0)
}

// MarkNeutral clears transient failures/cooldown after a client-level 4xx
// without wiping an active 429 rate-limit horizon.
func (p *upstreamNodes) MarkNeutral(node *upstreamNode) {
	if node == nil {
		return
	}
	node.failures.Store(0)
	if rl := node.rateLimitedUntil.Load(); rl > time.Now().UnixNano() {
		node.cooldownUntil.Store(rl)
	} else {
		node.cooldownUntil.Store(0)
	}
}

// MarkFailure cools node down after an error or a 401, 403, 429 or 5xx
// response; any other response leaves it untouched. The cooldown doubles with
// each consecutive failure, from the base cooldown up to 8x, and an upstream
// Retry-After or reset header longer than that is honored in full (capped at
// 48h). On 429, rateLimitedUntil is also set so nodeCursor.Next never falls
// back to a rate-limited key.
func (p *upstreamNodes) MarkFailure(node *upstreamNode, resp *http.Response, err error) {
	if err == nil && resp != nil &&
		resp.StatusCode != http.StatusUnauthorized &&
		resp.StatusCode != http.StatusForbidden &&
		resp.StatusCode != http.StatusPaymentRequired &&
		resp.StatusCode != http.StatusRequestTimeout &&
		resp.StatusCode != http.StatusTooManyRequests &&
		resp.StatusCode < 500 {
		return
	}
	now := time.Now().UTC()
	failures := node.failures.Add(1)
	multiplier := time.Duration(1 << min(failures-1, 3))
	delay := p.cooldown * multiplier
	if err == nil && resp != nil {
		switch resp.StatusCode {
		case http.StatusPaymentRequired:
			if delay < 30*time.Minute {
				delay = 30 * time.Minute
			}
		case http.StatusRequestTimeout:
			if delay < 15*time.Second {
				delay = 15 * time.Second
			}
		}
	}
	until := now.Add(delay)
	if resp != nil {
		sig := parseRateLimitSignal(resp, now)
		if sig.HasReset && sig.ResetAt.After(until) {
			until = sig.ResetAt
		}
	}
	untilNano := until.UnixNano()
	node.cooldownUntil.Store(untilNano)
	if err == nil && resp != nil && resp.StatusCode == http.StatusTooManyRequests {
		if existing := node.rateLimitedUntil.Load(); existing < untilNano {
			node.rateLimitedUntil.Store(untilNano)
		}
	}
}

// parseRetryAfter reads a Retry-After header in delta-seconds (integer or
// positive fractional seconds) or HTTP-date form. It returns 0 for an empty,
// non-positive or unparsable value and for a date already in the past.
func parseRetryAfter(value string) time.Duration {
	now := time.Now().UTC()
	when, _ := parseRetryAfterTime(strings.TrimSpace(value), now)
	if when.IsZero() {
		return 0
	}
	return max(when.Sub(now), 0)
}
