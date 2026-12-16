package freekit

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	xproxy "golang.org/x/net/proxy"

	"unified2api/internal/proxyintel"
	"unified2api/internal/security"
)

const (
	defaultProbeTimeout = 5 * time.Second
	maxProbeBodyBytes   = 8 << 10
	autoPauseFailures   = 2
)

var (
	ErrNoHealthyProxy    = errors.New("no healthy proxy available")
	ErrProxyUnavailable  = errors.New("configured proxy is unavailable or paused")
	ErrInvalidProxyMode  = errors.New("unsupported proxy mode")
	defaultProxyProbeURL = []string{
		"https://api.ipify.org?format=json",
		"https://httpbin.org/ip",
	}
)

// ScrubURLCredentials replaces the userinfo of every "scheme://user:pass@host"
// token with "***" so proxy credentials embedded in transport error strings can
// never reach an operator-facing payload such as GET /api/hub/pool/proxies.
// It splits userinfo at the LAST "@" of the authority, so a password containing
// a literal "@" cannot leave its tail visible. Linear scan, no backtracking.
func ScrubURLCredentials(text string) string {
	return security.ScrubURLCredentials(text)
}

// SanitizeProxyErrorText strips URL credentials plus ANSI/control/emoji noise
// from a proxy transport error, optionally applying the shared secret redactor.
// Idempotent: safe to call again on already-sanitized text.
func SanitizeProxyErrorText(text string, redactor *security.Redactor) string {
	return SanitizeLogText(ScrubURLCredentials(text), redactor)
}

func sanitizeProxyErrorText(text string) string {
	return SanitizeProxyErrorText(text, nil)
}

type inFlightProbe struct {
	done chan struct{}
	ok   bool
	err  error
}

type cachedProxyTransport struct {
	key       string
	proxyID   string
	transport *http.Transport
	client    *http.Client
}

type proxyNode struct {
	profile             ProxyProfile
	cleanURL            string
	kind                string
	cacheKey            string
	client              *http.Client
	transport           *http.Transport
	paused              bool
	consecutiveFailures int
	latencyMS           int64
	exitIP              string
	lastProbedAt        *time.Time
	lastRecoveryAt      time.Time
	lastError           string
	intel               *proxyintel.Intel
	probeFlight         *inFlightProbe
}

// ProxyManager manages direct, sticky, rotating, and per-key fail-closed
// HTTP/HTTPS/SOCKS5 transports with zero connection leaks and bounded probing.
type ProxyManager struct {
	mu              sync.Mutex
	closed          bool
	resilience      ResilienceConfig
	nodes           []*proxyNode
	healthyNodes    []*proxyNode
	byID            map[string]*proxyNode
	transports      map[string]*cachedProxyTransport
	stickyPins      map[string]string
	lastFailedPin   map[string]string
	rrCursor        uint64
	directTransport *http.Transport
	directClient    *http.Client
	probeURLs       []string
	customProbeURLs bool
	intelStore      *proxyintel.Store
	probeTimeout    time.Duration
	nowFn           func() time.Time
	onEvict         func(proxyID string)
}

// NewProxyManager builds a ProxyManager from profiles and resilience defaults.
func NewProxyManager(profiles []ProxyProfile, resilience ResilienceConfig) (*ProxyManager, error) {
	directTr := newBaseTransport(false)
	directTr.Proxy = nil
	rejectRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

	m := &ProxyManager{
		resilience:      resilience.Normalized(),
		byID:            make(map[string]*proxyNode),
		transports:      make(map[string]*cachedProxyTransport),
		stickyPins:      make(map[string]string),
		lastFailedPin:   make(map[string]string),
		directTransport: directTr,
		directClient:    &http.Client{Transport: directTr, CheckRedirect: rejectRedirect},
		probeURLs:       slices.Clone(defaultProxyProbeURL),
		probeTimeout:    defaultProbeTimeout,
		nowFn:           time.Now,
	}
	if err := m.UpdateProfiles(profiles); err != nil {
		m.Close()
		return nil, err
	}
	return m, nil
}

// SetProbeURLs overrides probe target URLs (used for tests or custom environments).
func (m *ProxyManager) SetProbeURLs(urls []string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cleaned := DedupeStrings(urls)
	if len(cleaned) == 0 {
		m.probeURLs = slices.Clone(defaultProxyProbeURL)
		m.customProbeURLs = false
		return
	}
	m.probeURLs = cleaned
	m.customProbeURLs = true
}

// SetIntelStore wires the shared proxy intelligence store for rich IPv4/IPv6,
// region, ISP, cleanliness, and speed diagnostics.
func (m *ProxyManager) SetIntelStore(store *proxyintel.Store) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.intelStore = store
}

// SetProbeTimeout sets the per-probe timeout (capped at 5s).
func (m *ProxyManager) SetProbeTimeout(d time.Duration) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if d <= 0 || d > defaultProbeTimeout {
		d = defaultProbeTimeout
	}
	m.probeTimeout = d
}

// SetNowFunc injects a clock source for deterministic unit testing.
func (m *ProxyManager) SetNowFunc(fn func() time.Time) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if fn == nil {
		m.nowFn = time.Now
		return
	}
	m.nowFn = fn
}

// SetOnTransportEvict registers an optional callback invoked whenever a cached
// transport is evicted and CloseIdleConnections is called.
func (m *ProxyManager) SetOnTransportEvict(fn func(proxyID string)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onEvict = fn
}

// UpdateResilience updates resilience thresholds (e.g. RecoveryProbeSec) live.
func (m *ProxyManager) UpdateResilience(resilience ResilienceConfig) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.resilience = resilience.Normalized()
}

// UpdateProfiles atomically reconciles configured proxy profiles, reusing
// unchanged transports and evicting + closing idle connections on removed/edited nodes.
func (m *ProxyManager) UpdateProfiles(profiles []ProxyProfile) error {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return errors.New("proxy manager is closed")
	}

	nextNodes := make([]*proxyNode, 0, len(profiles))
	nextByID := make(map[string]*proxyNode, len(profiles))
	nextTransports := make(map[string]*cachedProxyTransport, len(profiles))
	seenIDs := make(map[string]struct{}, len(profiles))

	for _, rawProfile := range profiles {
		profile := rawProfile
		profile.ID = strings.TrimSpace(profile.ID)
		profile.Name = strings.TrimSpace(profile.Name)
		profile.URL = strings.TrimSpace(profile.URL)
		if profile.ID == "" {
			returnErr := errors.New("proxy profile id is required")
			m.mu.Unlock()
			return returnErr
		}
		if _, dup := seenIDs[profile.ID]; dup {
			m.mu.Unlock()
			return fmt.Errorf("duplicate proxy profile id %q", profile.ID)
		}
		seenIDs[profile.ID] = struct{}{}

		if err := ValidateProxyURL(profile.URL); err != nil {
			m.mu.Unlock()
			return fmt.Errorf("proxy %q: %w", profile.ID, err)
		}
		cleanURL, rotating := ParseProxyEntry(profile.URL)
		kind := ProxyKindStatic
		if rotating {
			kind = ProxyKindRotating
		}
		cacheKey := profile.ID + "\x00" + cleanURL + "\x00" + kind

		var (
			nodeClient    *http.Client
			nodeTransport *http.Transport
		)
		if !profile.Trashed {
			cached, ok := m.transports[cacheKey]
			if !ok {
				tr, client, err := buildProxyTransport(cleanURL, rotating)
				if err != nil {
					m.mu.Unlock()
					return fmt.Errorf("proxy %q: %w", profile.ID, err)
				}
				cached = &cachedProxyTransport{
					key:       cacheKey,
					proxyID:   profile.ID,
					transport: tr,
					client:    client,
				}
			}
			nextTransports[cacheKey] = cached
			nodeClient = cached.client
			nodeTransport = cached.transport
		}

		node := &proxyNode{
			profile:   profile,
			cleanURL:  cleanURL,
			kind:      kind,
			cacheKey:  cacheKey,
			client:    nodeClient,
			transport: nodeTransport,
			paused:    profile.Paused,
		}
		if prev, exists := m.byID[profile.ID]; exists && prev.cacheKey == cacheKey {
			if prev.profile.Trashed && !profile.Trashed {
				node.paused = profile.Paused
				node.consecutiveFailures = 0
				node.lastError = ""
			} else {
				node.paused = profile.Paused || prev.paused
				node.consecutiveFailures = prev.consecutiveFailures
				node.lastError = prev.lastError
			}
			node.latencyMS = prev.latencyMS
			node.exitIP = prev.exitIP
			node.lastProbedAt = prev.lastProbedAt
			node.lastRecoveryAt = prev.lastRecoveryAt
			if prev.intel != nil {
				cp := prev.intel.Clone()
				node.intel = &cp
			}
		}
		nextNodes = append(nextNodes, node)
		nextByID[profile.ID] = node
	}

	var evicted []*cachedProxyTransport
	for key, old := range m.transports {
		if _, keep := nextTransports[key]; !keep {
			evicted = append(evicted, old)
		}
	}

	// Clean sticky pins pointing to removed, disabled, or trashed nodes.
	for sk, pid := range m.stickyPins {
		if n, ok := nextByID[pid]; !ok || !n.profile.Enabled || n.profile.Trashed {
			delete(m.stickyPins, sk)
		}
	}

	m.nodes = nextNodes
	m.byID = nextByID
	m.transports = nextTransports
	m.rebuildHealthyNodesLocked()
	evictHook := m.onEvict
	m.mu.Unlock()

	for _, old := range evicted {
		old.transport.CloseIdleConnections()
		if evictHook != nil {
			evictHook(old.proxyID)
		}
	}
	return nil
}

// ClientFor selects an HTTP client according to mode ("direct", "sticky", "rotate")
// and optional fail-closed per-key proxy override keyProxyID.
func (m *ProxyManager) ClientFor(mode, keyProxyID, stickyKey string) (*http.Client, string, error) {
	return m.ClientForContext(context.Background(), mode, keyProxyID, stickyKey)
}

// ClientForContext behaves like ClientFor while bounding any single-flight recovery
// probe by ctx.
func (m *ProxyManager) ClientForContext(ctx context.Context, mode, keyProxyID, stickyKey string) (*http.Client, string, error) {
	keyProxyID = strings.TrimSpace(keyProxyID)
	stickyKey = strings.TrimSpace(stickyKey)
	normalizedMode := strings.ToLower(strings.TrimSpace(mode))
	if normalizedMode == "" {
		normalizedMode = ProxyModeDirect
	}

	if keyProxyID != "" {
		return m.clientForOverride(ctx, keyProxyID)
	}

	switch normalizedMode {
	case ProxyModeDirect:
		m.mu.Lock()
		closed := m.closed
		client := m.directClient
		m.mu.Unlock()
		if closed || client == nil {
			return nil, "", errors.New("proxy manager is closed")
		}
		return client, "", nil

	case ProxyModeSticky:
		return m.clientForSticky(ctx, stickyKey)

	case ProxyModeRotate:
		return m.clientForRotate(ctx)

	default:
		return nil, "", fmt.Errorf("%w: %q", ErrInvalidProxyMode, mode)
	}
}

func (m *ProxyManager) clientForOverride(ctx context.Context, proxyID string) (*http.Client, string, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, "", errors.New("proxy manager is closed")
	}
	node, ok := m.byID[proxyID]
	if !ok || !node.profile.Enabled || node.profile.Trashed || node.client == nil {
		m.mu.Unlock()
		return nil, "", fmt.Errorf("%w: %s", ErrProxyUnavailable, proxyID)
	}
	if !node.paused {
		client := node.client
		m.mu.Unlock()
		return client, node.profile.ID, nil
	}
	eligible := m.canAttemptRecoveryLocked(node)
	m.mu.Unlock()

	if !eligible {
		return nil, "", fmt.Errorf("%w: %s", ErrProxyUnavailable, proxyID)
	}
	if recovered, _ := m.trySingleFlightRecovery(ctx, node); recovered {
		return node.client, node.profile.ID, nil
	}
	return nil, "", fmt.Errorf("%w: %s", ErrProxyUnavailable, proxyID)
}

func (m *ProxyManager) clientForSticky(ctx context.Context, stickyKey string) (*http.Client, string, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, "", errors.New("proxy manager is closed")
	}
	if stickyKey != "" {
		if pinnedID, ok := m.stickyPins[stickyKey]; ok {
			if node, exists := m.byID[pinnedID]; exists && node.profile.Enabled && !node.profile.Trashed && !node.paused && node.client != nil {
				client := node.client
				m.mu.Unlock()
				return client, node.profile.ID, nil
			}
			delete(m.stickyPins, stickyKey)
		}
	}
	healthy := m.healthyNodesLocked()
	if len(healthy) > 0 {
		idx := int(atomic.AddUint64(&m.rrCursor, 1)-1) % len(healthy)
		chosen := healthy[idx]
		if stickyKey != "" && len(healthy) > 1 {
			if failedID := m.lastFailedPin[stickyKey]; failedID != "" && chosen.profile.ID == failedID {
				chosen = healthy[(idx+1)%len(healthy)]
			}
		}
		if stickyKey != "" {
			rememberProxyPin(m.stickyPins, stickyKey, chosen.profile.ID)
			delete(m.lastFailedPin, stickyKey)
		}
		client := chosen.client
		id := chosen.profile.ID
		m.mu.Unlock()
		return client, id, nil
	}
	recoveryCandidate := m.firstRecoverableNodeLocked()
	m.mu.Unlock()

	if recoveryCandidate != nil {
		if recovered, _ := m.trySingleFlightRecovery(ctx, recoveryCandidate); recovered {
			m.mu.Lock()
			if stickyKey != "" && !m.closed && recoveryCandidate.profile.Enabled && !recoveryCandidate.paused {
				rememberProxyPin(m.stickyPins, stickyKey, recoveryCandidate.profile.ID)
			}
			m.mu.Unlock()
			return recoveryCandidate.client, recoveryCandidate.profile.ID, nil
		}
	}
	return nil, "", ErrNoHealthyProxy
}

func (m *ProxyManager) clientForRotate(ctx context.Context) (*http.Client, string, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil, "", errors.New("proxy manager is closed")
	}
	healthy := m.healthyNodesLocked()
	if len(healthy) > 0 {
		idx := int(atomic.AddUint64(&m.rrCursor, 1)-1) % len(healthy)
		chosen := healthy[idx]
		client := chosen.client
		id := chosen.profile.ID
		m.mu.Unlock()
		return client, id, nil
	}
	recoveryCandidate := m.firstRecoverableNodeLocked()
	m.mu.Unlock()

	if recoveryCandidate != nil {
		if recovered, _ := m.trySingleFlightRecovery(ctx, recoveryCandidate); recovered {
			return recoveryCandidate.client, recoveryCandidate.profile.ID, nil
		}
	}
	return nil, "", ErrNoHealthyProxy
}

func (m *ProxyManager) healthyNodesLocked() []*proxyNode {
	return m.healthyNodes
}

func (m *ProxyManager) rebuildHealthyNodesLocked() {
	if cap(m.healthyNodes) < len(m.nodes) {
		m.healthyNodes = make([]*proxyNode, 0, len(m.nodes))
	} else {
		m.healthyNodes = m.healthyNodes[:0]
	}
	for _, n := range m.nodes {
		if n.profile.Enabled && !n.profile.Trashed && !n.paused && n.client != nil {
			m.healthyNodes = append(m.healthyNodes, n)
		}
	}
}

func (m *ProxyManager) firstRecoverableNodeLocked() *proxyNode {
	for _, n := range m.nodes {
		if n.profile.Enabled && n.paused && m.canAttemptRecoveryLocked(n) {
			return n
		}
	}
	return nil
}

func (m *ProxyManager) canAttemptRecoveryLocked(node *proxyNode) bool {
	if node == nil || !node.profile.Enabled || node.profile.Trashed || !node.paused || node.client == nil {
		return false
	}
	if node.probeFlight != nil {
		return true
	}
	if !m.resilience.SingleFlightEnabled() {
		return false
	}
	recoveryInterval := time.Duration(m.resilience.RecoveryProbeSec) * time.Second
	if recoveryInterval <= 0 {
		return false
	}
	now := m.nowFn()
	ref := node.lastRecoveryAt
	if node.lastProbedAt != nil && node.lastProbedAt.After(ref) {
		ref = *node.lastProbedAt
	}
	if ref.IsZero() {
		return true
	}
	return now.Sub(ref) >= recoveryInterval
}

func (m *ProxyManager) trySingleFlightRecovery(ctx context.Context, node *proxyNode) (bool, error) {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return false, errors.New("proxy manager is closed")
	}
	if !node.paused {
		m.mu.Unlock()
		return true, nil
	}
	if flight := node.probeFlight; flight != nil {
		m.mu.Unlock()
		select {
		case <-flight.done:
			return flight.ok, flight.err
		case <-ctx.Done():
			return false, ctx.Err()
		}
	}
	if !m.resilience.SingleFlightEnabled() {
		m.mu.Unlock()
		return false, ErrProxyUnavailable
	}

	flight := &inFlightProbe{done: make(chan struct{})}
	node.probeFlight = flight
	node.lastRecoveryAt = m.nowFn()
	probeURLs := slices.Clone(m.probeURLs)
	customProbe := m.customProbeURLs
	intelStore := m.intelStore
	rawProxyURL := node.profile.URL
	timeout := m.probeTimeout
	if timeout <= 0 || timeout > defaultProbeTimeout {
		timeout = defaultProbeTimeout
	}
	m.mu.Unlock()

	probeCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	latencyMS, exitIP, intel, err := probeProxyNode(probeCtx, rawProxyURL, node.client, probeURLs, customProbe, intelStore)
	now := m.nowFn()

	m.mu.Lock()
	node.lastProbedAt = &now
	node.latencyMS = latencyMS
	if intel != nil {
		cp := intel.Clone()
		node.intel = &cp
	}
	wasPaused := node.paused
	if err == nil {
		node.paused = false
		node.consecutiveFailures = 0
		node.lastError = ""
		if exitIP != "" {
			node.exitIP = exitIP
		}
		flight.ok = true
	} else {
		node.consecutiveFailures++
		node.lastError = sanitizeProxyErrorText(err.Error())
		node.paused = true
		flight.err = errors.New(sanitizeProxyErrorText(err.Error()))
	}
	if node.paused != wasPaused {
		m.rebuildHealthyNodesLocked()
	}
	node.probeFlight = nil
	close(flight.done)
	m.mu.Unlock()

	return flight.ok, flight.err
}

// maxProxyPins bounds the per-session pin maps: X-Session-Id comes from the
// caller, so rotating it on every request must not grow memory without limit.
// At the cap half the entries are dropped; a lost pin costs one fresh pick.
const maxProxyPins = 4096

func rememberProxyPin(pins map[string]string, key, value string) {
	if _, exists := pins[key]; !exists && len(pins) >= maxProxyPins {
		drop := len(pins) / 2
		for candidate := range pins {
			if drop == 0 {
				break
			}
			delete(pins, candidate)
			drop--
		}
	}
	pins[key] = value
}

// ReportFailure records a transport failure on proxyID, unpins stickyKey in
// sticky mode, and auto-pauses the proxy after 2 consecutive failures.
func (m *ProxyManager) ReportFailure(proxyID, stickyKey, errMsg string) {
	proxyID = strings.TrimSpace(proxyID)
	stickyKey = strings.TrimSpace(stickyKey)
	if proxyID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if stickyKey != "" {
		if m.stickyPins[stickyKey] == proxyID {
			delete(m.stickyPins, stickyKey)
		}
		rememberProxyPin(m.lastFailedPin, stickyKey, proxyID)
	}
	node, ok := m.byID[proxyID]
	if !ok {
		return
	}
	node.consecutiveFailures++
	node.lastError = sanitizeProxyErrorText(errMsg)
	if m.resilience.AutoPauseEnabled() && node.consecutiveFailures >= autoPauseFailures && !node.paused {
		node.paused = true
		node.lastRecoveryAt = m.nowFn()
		m.rebuildHealthyNodesLocked()
	}
}

// ReportSuccess resets failure streaks and clears pause on proxyID.
func (m *ProxyManager) ReportSuccess(proxyID string) {
	proxyID = strings.TrimSpace(proxyID)
	if proxyID == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	node, ok := m.byID[proxyID]
	if !ok {
		return
	}
	wasPaused := node.paused
	node.consecutiveFailures = 0
	node.paused = false
	node.lastError = ""
	if wasPaused {
		m.rebuildHealthyNodesLocked()
	}
}

// ProbeAll runs bounded concurrent health checks against all enabled proxy nodes.
func (m *ProxyManager) ProbeAll(ctx context.Context, concurrency int) []ProxySnapshot {
	return m.ProbeIDs(ctx, nil, concurrency)
}

// ProbeIDs runs bounded concurrent health checks against the specified proxy IDs
// (or all enabled proxies when ids is empty) and returns the full updated snapshots.
func (m *ProxyManager) ProbeIDs(ctx context.Context, ids []string, concurrency int) []ProxySnapshot {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return nil
	}
	var idSet map[string]struct{}
	if len(ids) > 0 {
		idSet = make(map[string]struct{}, len(ids))
		for _, rawID := range ids {
			if trimmed := strings.TrimSpace(rawID); trimmed != "" {
				idSet[trimmed] = struct{}{}
			}
		}
	}
	var targets []*proxyNode
	for _, n := range m.nodes {
		if n.profile.Trashed || n.client == nil {
			continue
		}
		if len(idSet) > 0 {
			if _, ok := idSet[n.profile.ID]; ok {
				targets = append(targets, n)
			}
			continue
		}
		if n.profile.Enabled {
			targets = append(targets, n)
		}
	}
	probeURLs := slices.Clone(m.probeURLs)
	customProbe := m.customProbeURLs
	intelStore := m.intelStore
	timeout := m.probeTimeout
	if timeout <= 0 || timeout > defaultProbeTimeout {
		timeout = defaultProbeTimeout
	}
	m.mu.Unlock()

	if len(targets) == 0 {
		return m.Snapshots()
	}
	if concurrency <= 0 {
		concurrency = 4
	}
	if concurrency > len(targets) {
		concurrency = len(targets)
	}

	jobs := make(chan *proxyNode, len(targets))
	for _, t := range targets {
		jobs <- t
	}
	close(jobs)

	var wg sync.WaitGroup
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case node, ok := <-jobs:
					if !ok {
						return
					}
					probeBudget := timeout
					if !customProbe && intelStore != nil && probeBudget < 9*time.Second {
						probeBudget = 9 * time.Second
					}
					probeCtx, cancel := context.WithTimeout(ctx, probeBudget)
					latencyMS, exitIP, intel, err := probeProxyNode(probeCtx, node.profile.URL, node.client, probeURLs, customProbe, intelStore)
					cancel()

					if ctx.Err() != nil {
						return
					}
					now := m.nowFn()
					m.mu.Lock()
					wasPaused := node.paused
					node.lastProbedAt = &now
					node.latencyMS = latencyMS
					if intel != nil {
						cp := intel.Clone()
						node.intel = &cp
					}
					if err == nil {
						node.consecutiveFailures = 0
						node.paused = false
						node.lastError = ""
						if exitIP != "" {
							node.exitIP = exitIP
						}
					} else {
						node.consecutiveFailures++
						node.lastError = sanitizeProxyErrorText(err.Error())
						if m.resilience.AutoPauseEnabled() && node.consecutiveFailures >= autoPauseFailures {
							node.paused = true
							node.lastRecoveryAt = now
						}
					}
					if node.paused != wasPaused {
						m.rebuildHealthyNodesLocked()
					}
					m.mu.Unlock()
				}
			}
		}()
	}

	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-ctx.Done():
	}
	return m.Snapshots()
}

// ResolveRawProxyURL resolves a shared proxy ID into its usable clean URL fail-closed.
// Returns ErrProxyUnavailable if the manager is closed or the proxy is missing, disabled, or paused.
func (m *ProxyManager) ResolveRawProxyURL(proxyID string) (string, error) {
	id := strings.TrimSpace(proxyID)
	if id == "" {
		return "", nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return "", fmt.Errorf("%w: proxy manager closed", ErrProxyUnavailable)
	}
	node, ok := m.byID[id]
	if !ok {
		return "", fmt.Errorf("%w: proxy %q not found", ErrProxyUnavailable, id)
	}
	if !node.profile.Enabled {
		return "", fmt.Errorf("%w: proxy %q is disabled", ErrProxyUnavailable, id)
	}
	if node.profile.Trashed {
		return "", fmt.Errorf("%w: proxy %q is in trash", ErrProxyUnavailable, id)
	}
	if node.paused {
		return "", fmt.Errorf("%w: proxy %q is paused", ErrProxyUnavailable, id)
	}
	return node.cleanURL, nil
}

// Snapshots returns redacted canonical proxy snapshots for Admin GET /proxies.
func (m *ProxyManager) Snapshots() []ProxySnapshot {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ProxySnapshot, 0, len(m.nodes))
	for _, n := range m.nodes {
		var probedCopy *time.Time
		if n.lastProbedAt != nil {
			ts := *n.lastProbedAt
			probedCopy = &ts
		}
		var intel *proxyintel.Intel
		if n.intel != nil {
			cp := n.intel.Clone()
			intel = &cp
		} else if m.intelStore != nil {
			if cached, ok := m.intelStore.Lookup(n.profile.URL); ok {
				intel = &cached
			}
		}
		snap := ProxySnapshot{
			ID:                  n.profile.ID,
			Name:                n.profile.Name,
			URL:                 security.RedactURL(n.profile.URL),
			Kind:                n.kind,
			Enabled:             n.profile.Enabled,
			Paused:              n.paused,
			Trashed:             n.profile.Trashed,
			TrashedAt:           n.profile.TrashedAt,
			ConsecutiveFailures: n.consecutiveFailures,
			LatencyMS:           n.latencyMS,
			ExitIP:              n.exitIP,
			LastProbedAt:        probedCopy,
			LastError:           sanitizeProxyErrorText(n.lastError),
		}
		if intel != nil {
			if snap.ExitIP == "" {
				snap.ExitIP = intel.ExitIP
			}
			if snap.LatencyMS == 0 && intel.LatencyMS > 0 {
				snap.LatencyMS = intel.LatencyMS
			}
			if snap.LastProbedAt == nil && intel.CheckedAt != nil {
				ts := *intel.CheckedAt
				snap.LastProbedAt = &ts
			}
			snap.ExitIPv4 = intel.ExitIPv4
			snap.ExitIPv6 = intel.ExitIPv6
			snap.IPVersion = intel.IPVersion
			snap.CountryCode = intel.CountryCode
			snap.Country = intel.Country
			snap.Region = intel.Region
			snap.City = intel.City
			snap.Timezone = intel.Timezone
			snap.ISP = intel.ISP
			snap.Org = intel.Org
			snap.ASN = intel.ASN
			snap.IPType = intel.IPType
			snap.CleanScore = intel.CleanScore
			snap.CleanLevel = intel.CleanLevel
			snap.RiskFlags = intel.RiskFlags
			snap.IPv4LatencyMS = intel.IPv4LatencyMS
			snap.IPv6LatencyMS = intel.IPv6LatencyMS
			snap.SpeedTier = intel.SpeedTier
			snap.IntelSource = intel.Source
			snap.IntelCheckedAt = intel.CheckedAt
		}
		if snap.SpeedTier == "" && snap.LatencyMS > 0 {
			snap.SpeedTier = proxyintel.SpeedTierForMS(snap.LatencyMS)
		}
		out = append(out, snap)
	}
	return out
}

// Close closes idle connections on every cached transport and marks the manager closed.
func (m *ProxyManager) Close() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true
	evicted := make([]*cachedProxyTransport, 0, len(m.transports))
	for _, tr := range m.transports {
		evicted = append(evicted, tr)
	}
	m.transports = make(map[string]*cachedProxyTransport)
	m.nodes = nil
	m.healthyNodes = nil
	m.byID = make(map[string]*proxyNode)
	m.stickyPins = make(map[string]string)
	m.lastFailedPin = make(map[string]string)
	directTr := m.directTransport
	evictHook := m.onEvict
	m.mu.Unlock()

	if directTr != nil {
		directTr.CloseIdleConnections()
	}
	for _, tr := range evicted {
		tr.transport.CloseIdleConnections()
		if evictHook != nil {
			evictHook(tr.proxyID)
		}
	}
}

func newBaseTransport(rotating bool) *http.Transport {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxIdleConns = 64
	tr.MaxIdleConnsPerHost = 16
	tr.IdleConnTimeout = 90 * time.Second
	tr.ResponseHeaderTimeout = 60 * time.Second
	tr.DisableKeepAlives = rotating
	tr.ForceAttemptHTTP2 = !rotating
	if rotating {
		tr.TLSNextProto = make(map[string]func(authority string, c *tls.Conn) http.RoundTripper)
		if tr.TLSClientConfig == nil {
			tr.TLSClientConfig = &tls.Config{NextProtos: []string{"http/1.1"}}
		} else {
			tlsCfg := tr.TLSClientConfig.Clone()
			tlsCfg.NextProtos = []string{"http/1.1"}
			tr.TLSClientConfig = tlsCfg
		}
	}
	dialer := &net.Dialer{
		Timeout:   15 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	tr.DialContext = dialer.DialContext
	return tr
}

func buildProxyTransport(cleanURL string, rotating bool) (*http.Transport, *http.Client, error) {
	u, err := url.Parse(cleanURL)
	if err != nil || u.Host == "" {
		return nil, nil, errors.New("invalid proxy URL")
	}
	tr := newBaseTransport(rotating)
	switch strings.ToLower(u.Scheme) {
	case "http":
		tr.Proxy = http.ProxyURL(u)
		proxyintel.AttachConnectDiagnostics(tr)
	case "https":
		tr.ForceAttemptHTTP2 = false
		tr.Proxy = http.ProxyURL(u)
		proxyintel.AttachConnectDiagnostics(tr)
	case "socks5", "socks5h":
		var auth *xproxy.Auth
		if u.User != nil {
			pw, _ := u.User.Password()
			auth = &xproxy.Auth{
				User:     u.User.Username(),
				Password: pw,
			}
		}
		baseDialer := &net.Dialer{
			Timeout:   15 * time.Second,
			KeepAlive: 30 * time.Second,
		}
		socksDialer, err := xproxy.SOCKS5("tcp", u.Host, auth, baseDialer)
		if err != nil {
			return nil, nil, fmt.Errorf("configure socks5 dialer: %w", err)
		}
		tr.Proxy = nil
		tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
			if cd, ok := socksDialer.(xproxy.ContextDialer); ok {
				return cd.DialContext(ctx, network, addr)
			}
			type result struct {
				conn net.Conn
				err  error
			}
			ch := make(chan result, 1)
			go func() {
				conn, err := socksDialer.Dial(network, addr)
				ch <- result{conn: conn, err: err}
			}()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case res := <-ch:
				return res.conn, res.err
			}
		}
	default:
		return nil, nil, fmt.Errorf("unsupported proxy scheme %q", u.Scheme)
	}
	rejectRedirect := func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	return tr, &http.Client{Transport: tr, CheckRedirect: rejectRedirect}, nil
}

func probeProxyNode(
	ctx context.Context,
	rawProxyURL string,
	client *http.Client,
	probeURLs []string,
	customProbe bool,
	intelStore *proxyintel.Store,
) (int64, string, *proxyintel.Intel, error) {
	if !customProbe && intelStore != nil {
		intel := intelStore.InspectWithClient(ctx, rawProxyURL, client)
		if intel.Error != "" {
			return intel.LatencyMS, intel.ExitIP, &intel, errors.New(intel.Error)
		}
		return intel.LatencyMS, intel.ExitIP, &intel, nil
	}
	latencyMS, exitIP, err := probeProxyClient(ctx, client, probeURLs)
	return latencyMS, exitIP, nil, err
}

func probeProxyClient(ctx context.Context, client *http.Client, probeURLs []string) (int64, string, error) {
	if client == nil {
		return 0, "", errors.New("nil proxy client")
	}
	var lastErr error
	for _, target := range probeURLs {
		start := time.Now()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
		if err != nil {
			lastErr = err
			continue
		}
		req.Header.Set("Accept", "application/json, text/plain")
		resp, err := client.Do(req)
		elapsed := time.Since(start).Milliseconds()
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxProbeBodyBytes))
		resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 400 {
			lastErr = fmt.Errorf("probe returned HTTP %d", resp.StatusCode)
			continue
		}
		return elapsed, extractExitIP(body), nil
	}
	if lastErr == nil {
		lastErr = errors.New("no probe URLs succeeded")
	}
	return 0, "", lastErr
}

func extractExitIP(body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "{") {
		var obj struct {
			IP     string `json:"ip"`
			Origin string `json:"origin"`
		}
		if json.Unmarshal([]byte(trimmed), &obj) == nil {
			candidate := strings.TrimSpace(obj.IP)
			if candidate == "" {
				candidate = strings.TrimSpace(obj.Origin)
			}
			if idx := strings.Index(candidate, ","); idx >= 0 {
				candidate = strings.TrimSpace(candidate[:idx])
			}
			if net.ParseIP(candidate) != nil {
				return candidate
			}
		}
	}
	if net.ParseIP(trimmed) != nil {
		return trimmed
	}
	return ""
}
