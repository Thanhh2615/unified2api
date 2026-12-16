// Package proxyintel collects, caches, and persists redacted operational
// intelligence (exit IPv4/IPv6, region/ISP/ASN, cleanliness/risk score, and
// latency tier) for configured proxies across all Unified2API providers.
package proxyintel

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	xproxy "golang.org/x/net/proxy"

	"unified2api/internal/fsutil"
	"unified2api/internal/security"
)

const (
	defaultProbeIPv4URL   = "https://api4.ipify.org?format=json"
	defaultProbeIPv6URL   = "https://api6.ipify.org?format=json"
	defaultProbeTraceURL  = "https://cloudflare.com/cdn-cgi/trace"
	defaultIPQueryBaseURL = "https://api.ipquery.io"
	defaultIPWhoBaseURL   = "https://ipwho.is"
	maxIPCacheEntries     = 2000

	defaultProbeTimeout  = 5 * time.Second
	defaultEnrichTimeout = 4 * time.Second
	defaultEnrichTTL     = 6 * time.Hour
	maxResponseBytes     = 32 << 10
	maxPersistedEntries  = 2000
	probeUserAgent       = "Unified2API-Probe/1.0"
)

// Intel captures non-secret diagnostic and quality metadata for one proxy.
type Intel struct {
	ExitIP        string     `json:"exit_ip,omitempty"`
	ExitIPv4      string     `json:"exit_ipv4,omitempty"`
	ExitIPv6      string     `json:"exit_ipv6,omitempty"`
	IPVersion     string     `json:"ip_version,omitempty"`
	CountryCode   string     `json:"country_code,omitempty"`
	Country       string     `json:"country,omitempty"`
	Region        string     `json:"region,omitempty"`
	City          string     `json:"city,omitempty"`
	Timezone      string     `json:"timezone,omitempty"`
	ISP           string     `json:"isp,omitempty"`
	Org           string     `json:"org,omitempty"`
	ASN           string     `json:"asn,omitempty"`
	IPType        string     `json:"ip_type,omitempty"`
	CleanScore    *int       `json:"clean_score,omitempty"`
	CleanLevel    string     `json:"clean_level,omitempty"`
	RiskFlags     []string   `json:"risk_flags,omitempty"`
	LatencyMS     int64      `json:"latency_ms,omitempty"`
	IPv4LatencyMS int64      `json:"ipv4_latency_ms,omitempty"`
	IPv6LatencyMS int64      `json:"ipv6_latency_ms,omitempty"`
	SpeedTier     string     `json:"speed_tier,omitempty"`
	Source        string     `json:"intel_source,omitempty"`
	CheckedAt     *time.Time `json:"intel_checked_at,omitempty"`
	Error         string     `json:"error,omitempty"`
}

// Clone returns a deep copy safe for concurrent callers.
func (in Intel) Clone() Intel {
	cp := in
	if in.CleanScore != nil {
		v := *in.CleanScore
		cp.CleanScore = &v
	}
	if len(in.RiskFlags) > 0 {
		cp.RiskFlags = slices.Clone(in.RiskFlags)
	}
	if in.CheckedAt != nil {
		ts := *in.CheckedAt
		cp.CheckedAt = &ts
	}
	return cp
}

// Options configures a proxy intelligence store and its external/mock endpoints.
type Options struct {
	CachePath      string
	ProbeIPv4URL   string
	ProbeIPv6URL   string
	ProbeTraceURL  string
	IPQueryBaseURL string
	IPWhoBaseURL   string
	ProbeTimeout   time.Duration
	EnrichTimeout  time.Duration
	EnrichTTL      time.Duration
	ClientFactory  func(rawProxy string) (*http.Client, func(), error)
	EnrichClient   *http.Client
	NowFunc        func() time.Time
	Scrub          func(string) string
}

type ipCacheEntry struct {
	intel     Intel
	expiresAt time.Time
}

type ipFlight struct {
	done  chan struct{}
	intel Intel
}

type persistedDiskCache struct {
	Version int              `json:"version"`
	Entries map[string]Intel `json:"entries"`
}

// Store holds in-memory and optional on-disk fingerprint-keyed proxy intel.
type Store struct {
	mu             sync.RWMutex
	cachePath      string
	entries        map[string]Intel
	probeIPv4URL   string
	probeIPv6URL   string
	probeTraceURL  string
	ipQueryBaseURL string
	ipWhoBaseURL   string
	probeTimeout   time.Duration
	enrichTimeout  time.Duration
	enrichTTL      time.Duration
	clientFactory  func(rawProxy string) (*http.Client, func(), error)
	enrichClient   *http.Client
	nowFn          func() time.Time
	scrub          func(string) string

	ipMu      sync.Mutex
	ipCache   map[string]ipCacheEntry
	ipFlights map[string]*ipFlight

	saveMu sync.Mutex
}

// NewStore creates a Store and loads any existing fingerprint-keyed disk cache.
func NewStore(opts Options) *Store {
	s := &Store{
		cachePath:      strings.TrimSpace(opts.CachePath),
		entries:        make(map[string]Intel),
		probeIPv4URL:   firstNonEmpty(opts.ProbeIPv4URL, defaultProbeIPv4URL),
		probeIPv6URL:   firstNonEmpty(opts.ProbeIPv6URL, defaultProbeIPv6URL),
		probeTraceURL:  firstNonEmpty(opts.ProbeTraceURL, defaultProbeTraceURL),
		ipQueryBaseURL: strings.TrimRight(firstNonEmpty(opts.IPQueryBaseURL, defaultIPQueryBaseURL), "/"),
		ipWhoBaseURL:   strings.TrimRight(firstNonEmpty(opts.IPWhoBaseURL, defaultIPWhoBaseURL), "/"),
		probeTimeout:   opts.ProbeTimeout,
		enrichTimeout:  opts.EnrichTimeout,
		enrichTTL:      opts.EnrichTTL,
		clientFactory:  opts.ClientFactory,
		enrichClient:   opts.EnrichClient,
		nowFn:          opts.NowFunc,
		scrub:          opts.Scrub,
		ipCache:        make(map[string]ipCacheEntry),
		ipFlights:      make(map[string]*ipFlight),
	}
	if s.probeTimeout <= 0 {
		s.probeTimeout = defaultProbeTimeout
	}
	if s.enrichTimeout <= 0 {
		s.enrichTimeout = defaultEnrichTimeout
	}
	if s.enrichTTL <= 0 {
		s.enrichTTL = defaultEnrichTTL
	}
	if s.nowFn == nil {
		s.nowFn = time.Now
	}
	if s.enrichClient == nil {
		tr := http.DefaultTransport.(*http.Transport).Clone()
		tr.Proxy = nil
		s.enrichClient = &http.Client{
			Timeout:       s.enrichTimeout,
			Transport:     tr,
			CheckRedirect: rejectRedirects,
		}
	}
	if s.cachePath != "" {
		s.loadFromDisk()
	}
	return s
}

func rejectRedirects(*http.Request, []*http.Request) error {
	return http.ErrUseLastResponse
}

// ProxyKey computes an irreversible SHA-256 fingerprint for a canonicalized proxy
// entry so Shared Pool, OpenCode, and Gemini share cache entries safely without
// ever persisting raw proxy credentials.
func ProxyKey(rawProxy string) string {
	canonical := CanonicalProxyString(rawProxy)
	if canonical == "" {
		return ""
	}
	return security.Fingerprint(canonical)
}

// CanonicalProxyString strips rotating pool markers and normalizes scheme/host
// casing while preserving userinfo for exact identity matching.
func CanonicalProxyString(rawProxy string) string {
	trimmed := strings.TrimSpace(rawProxy)
	if trimmed == "" {
		return ""
	}
	lower := strings.ToLower(trimmed)
	switch lower {
	case "direct", "direct4", "direct6":
		return lower
	}
	if len(trimmed) >= 5 && strings.EqualFold(trimmed[:5], "pool+") {
		trimmed = strings.TrimSpace(trimmed[5:])
	}
	if len(trimmed) >= 5 && strings.EqualFold(trimmed[len(trimmed)-5:], "#pool") {
		trimmed = strings.TrimSpace(trimmed[:len(trimmed)-5])
	}
	u, err := url.Parse(trimmed)
	if err != nil || u == nil || u.Host == "" {
		return trimmed
	}
	scheme := strings.ToLower(strings.TrimSpace(u.Scheme))
	if scheme == "socks" || scheme == "socks5" {
		scheme = "socks5h"
	}
	u.Scheme = scheme
	u.Host = strings.ToLower(u.Host)
	u.Fragment = ""
	return u.String()
}

// AttachConnectDiagnostics wires OnProxyConnectResponse onto a proxied
// http.Transport so proxy-level CONNECT rejections (such as 502 TARGET_DNS_FAIL
// or 403 client_connect_invalid_ip) surface clear, credential-scrubbed errors
// instead of Go stdlib's bare status text.
func AttachConnectDiagnostics(tr *http.Transport) {
	if tr == nil {
		return
	}
	tr.OnProxyConnectResponse = func(_ context.Context, proxyURL *url.URL, connectReq *http.Request, connectRes *http.Response) error {
		if connectRes == nil || (connectRes.StatusCode >= 200 && connectRes.StatusCode < 300) {
			return nil
		}
		return FormatProxyConnectError(proxyURL, connectReq, connectRes)
	}
}

// FormatProxyConnectError produces a scrubbed diagnostic error for a non-2xx
// proxy CONNECT response.
func FormatProxyConnectError(proxyURL *url.URL, connectReq *http.Request, connectRes *http.Response) error {
	status := "proxy connect rejected"
	if connectRes != nil && strings.TrimSpace(connectRes.Status) != "" {
		status = strings.TrimSpace(connectRes.Status)
	}
	target := ""
	if connectReq != nil {
		target = strings.TrimSpace(connectReq.Host)
	}
	proxyLabel := ""
	if proxyURL != nil {
		proxyLabel = security.RedactURL(proxyURL.String())
	}
	reason := extractConnectReasonHeader(connectRes)
	detail := status
	if reason != "" {
		detail = status + ": " + reason
	}
	if proxyLabel != "" && target != "" {
		return fmt.Errorf("proxy %s rejected CONNECT %s (%s)", proxyLabel, target, detail)
	}
	if proxyLabel != "" {
		return fmt.Errorf("proxy %s rejected CONNECT (%s)", proxyLabel, detail)
	}
	return fmt.Errorf("proxy rejected CONNECT (%s)", detail)
}

func extractConnectReasonHeader(resp *http.Response) string {
	if resp == nil {
		return ""
	}
	for _, hdr := range []string{"X-Proxy-Error-Message", "X-Webshare-Reason", "X-Squid-Error", "X-Proxy-Error"} {
		if v := cleanReasonToken(resp.Header.Get(hdr)); v != "" {
			return v
		}
	}
	return ""
}

func cleanReasonToken(raw string) string {
	return cleanBoundedText(raw, 120, nil)
}

func cleanErrorText(raw string) string {
	return cleanBoundedText(raw, 320, nil)
}

func (s *Store) cleanErrorText(raw string) string {
	var scrub func(string) string
	if s != nil {
		scrub = s.scrub
	}
	return cleanBoundedText(raw, 320, scrub)
}

func cleanBoundedText(raw string, maxLen int, scrub func(string) string) string {
	cleaned := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(raw))
	cleaned = security.ScrubURLCredentials(cleaned)
	if scrub != nil {
		cleaned = scrub(cleaned)
	}
	if maxLen > 0 {
		if runes := []rune(cleaned); len(runes) > maxLen {
			cleaned = string(runes[:maxLen])
		}
	}
	return cleaned
}

// SpeedTierForMS maps RTT milliseconds into a human-friendly speed tier.
func SpeedTierForMS(latencyMS int64) string {
	if latencyMS <= 0 {
		return ""
	}
	switch {
	case latencyMS <= 300:
		return "fast"
	case latencyMS <= 900:
		return "medium"
	default:
		return "slow"
	}
}

// Lookup retrieves cached intel for rawProxy without performing network I/O.
func (s *Store) Lookup(rawProxy string) (Intel, bool) {
	if s == nil {
		return Intel{}, false
	}
	key := ProxyKey(rawProxy)
	if key == "" {
		return Intel{}, false
	}
	s.mu.RLock()
	in, ok := s.entries[key]
	s.mu.RUnlock()
	if !ok {
		return Intel{}, false
	}
	return in.Clone(), true
}

// Set stores intel for rawProxy in memory and persists the fingerprint-keyed
// cache to disk when configured.
func (s *Store) Set(rawProxy string, intel Intel) {
	if s == nil {
		return
	}
	key := ProxyKey(rawProxy)
	if key == "" {
		return
	}
	clean := intel.Clone()
	clean.Error = s.cleanErrorText(clean.Error)
	if clean.SpeedTier == "" && clean.LatencyMS > 0 {
		clean.SpeedTier = SpeedTierForMS(clean.LatencyMS)
	}
	s.mu.Lock()
	if len(s.entries) >= maxPersistedEntries {
		if _, exists := s.entries[key]; !exists {
			s.evictOldestLocked(len(s.entries) - maxPersistedEntries + 1)
		}
	}
	s.entries[key] = clean
	hasDisk := s.cachePath != ""
	s.mu.Unlock()
	if hasDisk {
		s.saveToDisk()
	}
}

func (s *Store) evictOldestLocked(count int) {
	if count <= 0 || len(s.entries) == 0 {
		return
	}
	type pair struct {
		key string
		ts  time.Time
	}
	list := make([]pair, 0, len(s.entries))
	for k, v := range s.entries {
		var ts time.Time
		if v.CheckedAt != nil {
			ts = *v.CheckedAt
		}
		list = append(list, pair{key: k, ts: ts})
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].ts.Before(list[j].ts)
	})
	for i := 0; i < count && i < len(list); i++ {
		delete(s.entries, list[i].key)
	}
}

// Inspect probes rawProxy (building an isolated fail-closed HTTP client),
// enriches its exit IP with geo/ISP/cleanliness signals, updates the cache, and
// returns the resulting Intel.
func (s *Store) Inspect(ctx context.Context, rawProxy string) Intel {
	if s == nil {
		return Intel{Error: "proxy intelligence store unavailable"}
	}
	client, cleanup, err := s.buildClient(rawProxy)
	if err != nil {
		now := s.nowFn().UTC()
		res := Intel{
			CheckedAt: &now,
			Error:     s.cleanErrorText(err.Error()),
		}
		if ctx.Err() == nil {
			s.Set(rawProxy, res)
		}
		return res
	}
	defer cleanup()
	return s.InspectWithClient(ctx, rawProxy, client)
}

// InspectWithClient runs Stage 1 (IPv4/IPv6 + latency) via the caller-provided
// proxy client and Stage 2 (geo/ISP/cleanliness enrichment), updating the cache.
func (s *Store) InspectWithClient(ctx context.Context, rawProxy string, client *http.Client) Intel {
	if s == nil {
		return Intel{Error: "proxy intelligence store unavailable"}
	}
	now := s.nowFn().UTC()
	if client == nil {
		res := Intel{CheckedAt: &now, Error: "nil proxy client"}
		s.Set(rawProxy, res)
		return res
	}

	probeCtx, cancel := context.WithTimeout(ctx, s.probeTimeout)
	defer cancel()

	canonicalLower := strings.ToLower(strings.TrimSpace(rawProxy))
	runV4 := canonicalLower != "direct6"
	runV6 := canonicalLower != "direct4"

	type probeOut struct {
		ip        string
		latencyMS int64
		err       error
	}
	var (
		v4Out probeOut
		v6Out probeOut
		wg    sync.WaitGroup
	)
	if runV4 && s.probeIPv4URL != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ip, ms, err := probeIPJSON(probeCtx, client, s.probeIPv4URL)
			v4Out = probeOut{ip: ip, latencyMS: ms, err: err}
		}()
	}
	if runV6 && s.probeIPv6URL != "" {
		wg.Add(1)
		go func() {
			defer wg.Done()
			ip, ms, err := probeIPJSON(probeCtx, client, s.probeIPv6URL)
			v6Out = probeOut{ip: ip, latencyMS: ms, err: err}
		}()
	}
	wg.Wait()

	res := Intel{CheckedAt: &now}
	if isIPv4(v4Out.ip) {
		res.ExitIPv4 = v4Out.ip
		res.IPv4LatencyMS = max(1, v4Out.latencyMS)
	}
	if isIPv6(v6Out.ip) {
		res.ExitIPv6 = v6Out.ip
		res.IPv6LatencyMS = max(1, v6Out.latencyMS)
	}

	// Fallback to dual-stack trace probe if both ipify checks failed.
	var traceErr error
	if res.ExitIPv4 == "" && res.ExitIPv6 == "" && s.probeTraceURL != "" {
		traceCtx, traceCancel := context.WithTimeout(ctx, s.probeTimeout)
		ip, loc, ms, err := probeCloudflareTrace(traceCtx, client, s.probeTraceURL)
		traceCancel()
		traceErr = err
		if err == nil && ip != "" {
			if isIPv4(ip) {
				res.ExitIPv4 = ip
				res.IPv4LatencyMS = max(1, ms)
			} else if isIPv6(ip) {
				res.ExitIPv6 = ip
				res.IPv6LatencyMS = max(1, ms)
			}
			res.CountryCode = strings.ToUpper(strings.TrimSpace(loc))
			res.Source = "cloudflare"
		}
	}

	switch {
	case res.ExitIPv4 != "" && res.ExitIPv6 != "":
		res.IPVersion = "dual"
		res.ExitIP = res.ExitIPv4
		res.LatencyMS = minPositive(res.IPv4LatencyMS, res.IPv6LatencyMS)
	case res.ExitIPv4 != "":
		res.IPVersion = "ipv4"
		res.ExitIP = res.ExitIPv4
		res.LatencyMS = res.IPv4LatencyMS
	case res.ExitIPv6 != "":
		res.IPVersion = "ipv6"
		res.ExitIP = res.ExitIPv6
		res.LatencyMS = res.IPv6LatencyMS
	default:
		firstErr := firstNonNilErr(v4Out.err, v6Out.err, traceErr)
		if firstErr == nil {
			firstErr = errors.New("proxy probe failed")
		}
		res.Error = s.cleanErrorText(firstErr.Error())
		if ctx.Err() == nil {
			s.Set(rawProxy, res)
		}
		return res
	}

	res.SpeedTier = SpeedTierForMS(res.LatencyMS)

	// Stage 2: Enrich discovered exit IP (cached by IP + singleflight).
	if res.ExitIP != "" {
		enrichCtx, enrichCancel := context.WithTimeout(ctx, s.enrichTimeout)
		enriched := s.EnrichExitIP(enrichCtx, res.ExitIP)
		enrichCancel()
		mergeGeoAndRisk(&res, enriched)
	}

	s.Set(rawProxy, res)
	return res
}

// EnrichExitIP resolves geo, ISP/ASN, and cleanliness metadata for an exit IP,
// deduplicating concurrent lookups via singleflight and caching for EnrichTTL.
func (s *Store) EnrichExitIP(ctx context.Context, exitIP string) Intel {
	ip := strings.TrimSpace(exitIP)
	parsedIP := net.ParseIP(ip)
	if s == nil || parsedIP == nil {
		return Intel{}
	}
	if !parsedIP.IsGlobalUnicast() || parsedIP.IsPrivate() || parsedIP.IsLoopback() || parsedIP.IsLinkLocalUnicast() {
		return Intel{}
	}

	now := s.nowFn()
	s.ipMu.Lock()
	if cached, ok := s.ipCache[ip]; ok && now.Before(cached.expiresAt) {
		s.ipMu.Unlock()
		return cached.intel.Clone()
	}
	if flight, ok := s.ipFlights[ip]; ok {
		s.ipMu.Unlock()
		select {
		case <-flight.done:
			return flight.intel.Clone()
		case <-ctx.Done():
			return Intel{}
		}
	}
	flight := &ipFlight{done: make(chan struct{})}
	s.ipFlights[ip] = flight
	s.ipMu.Unlock()

	var enriched Intel
	defer func() {
		s.ipMu.Lock()
		flight.intel = enriched.Clone()
		if enriched.CountryCode != "" || enriched.ISP != "" || enriched.CleanScore != nil {
			nowStore := s.nowFn()
			s.pruneIPCacheLocked(nowStore)
			s.ipCache[ip] = ipCacheEntry{
				intel:     enriched.Clone(),
				expiresAt: nowStore.Add(s.enrichTTL),
			}
		}
		delete(s.ipFlights, ip)
		close(flight.done)
		s.ipMu.Unlock()
	}()

	enriched = s.fetchIPIntelligence(ctx, ip)
	return enriched
}

func (s *Store) pruneIPCacheLocked(now time.Time) {
	if len(s.ipCache) < maxIPCacheEntries {
		return
	}
	for k, entry := range s.ipCache {
		if !now.Before(entry.expiresAt) {
			delete(s.ipCache, k)
		}
	}
	if len(s.ipCache) < maxIPCacheEntries {
		return
	}
	type pair struct {
		key string
		exp time.Time
	}
	list := make([]pair, 0, len(s.ipCache))
	for k, entry := range s.ipCache {
		list = append(list, pair{key: k, exp: entry.expiresAt})
	}
	sort.Slice(list, func(i, j int) bool {
		return list[i].exp.Before(list[j].exp)
	})
	evict := len(s.ipCache) - maxIPCacheEntries + 1
	for i := 0; i < evict && i < len(list); i++ {
		delete(s.ipCache, list[i].key)
	}
}

func (s *Store) fetchIPIntelligence(ctx context.Context, ip string) Intel {
	if s.ipQueryBaseURL != "" {
		if in, ok := s.fetchIPQuery(ctx, ip); ok {
			return in
		}
	}
	if s.ipWhoBaseURL != "" {
		if in, ok := s.fetchIPWho(ctx, ip); ok {
			return in
		}
	}
	return Intel{}
}

type riskSignals struct {
	Evaluated    bool
	IsMobile     bool
	IsVPN        bool
	IsTor        bool
	IsProxy      bool
	IsDatacenter bool
	IsAbuser     bool
	RiskScore    int
}

func computeCleanliness(sig riskSignals) (*int, string, string, []string) {
	if !sig.Evaluated {
		return nil, "", "", nil
	}
	var flags []string
	penalty := 0
	if sig.IsTor {
		flags = append(flags, "tor")
		penalty += 60
	}
	if sig.IsProxy {
		flags = append(flags, "proxy")
		penalty += 35
	}
	if sig.IsAbuser {
		flags = append(flags, "abuser")
		penalty += 35
	}
	if sig.IsVPN {
		flags = append(flags, "vpn")
		penalty += 25
	}
	if sig.IsDatacenter {
		flags = append(flags, "datacenter")
		penalty += 22
	}
	if sig.RiskScore > penalty {
		penalty = sig.RiskScore
	}
	if penalty > 100 {
		penalty = 100
	}
	if penalty < 0 {
		penalty = 0
	}
	score := 100 - penalty

	level := "clean"
	switch {
	case score < 50:
		level = "risky"
	case score < 80:
		level = "moderate"
	}

	ipType := "residential"
	switch {
	case sig.IsTor:
		ipType = "tor"
	case sig.IsProxy:
		ipType = "proxy"
	case sig.IsVPN:
		ipType = "vpn"
	case sig.IsDatacenter:
		ipType = "datacenter"
	case sig.IsMobile:
		ipType = "mobile"
	}
	return &score, level, ipType, flags
}

func (s *Store) fetchIPQuery(ctx context.Context, ip string) (Intel, bool) {
	endpoint := s.ipQueryBaseURL + "/" + url.PathEscape(ip) + "?format=json"
	body, err := doGetBody(ctx, s.enrichClient, endpoint)
	if err != nil {
		return Intel{}, false
	}
	var payload struct {
		IP  string `json:"ip"`
		ISP struct {
			ASN string `json:"asn"`
			Org string `json:"org"`
			ISP string `json:"isp"`
		} `json:"isp"`
		Location struct {
			Country     string `json:"country"`
			CountryCode string `json:"country_code"`
			City        string `json:"city"`
			State       string `json:"state"`
			Timezone    string `json:"timezone"`
		} `json:"location"`
		Risk *struct {
			IsMobile     bool `json:"is_mobile"`
			IsVPN        bool `json:"is_vpn"`
			IsTor        bool `json:"is_tor"`
			IsProxy      bool `json:"is_proxy"`
			IsDatacenter bool `json:"is_datacenter"`
			IsAbuser     bool `json:"is_abuser"`
			RiskScore    int  `json:"risk_score"`
		} `json:"risk"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return Intel{}, false
	}
	if strings.TrimSpace(payload.Location.CountryCode) == "" && strings.TrimSpace(payload.ISP.ISP) == "" && payload.Risk == nil {
		return Intel{}, false
	}
	in := Intel{
		CountryCode: strings.ToUpper(strings.TrimSpace(payload.Location.CountryCode)),
		Country:     strings.TrimSpace(payload.Location.Country),
		Region:      strings.TrimSpace(payload.Location.State),
		City:        strings.TrimSpace(payload.Location.City),
		Timezone:    strings.TrimSpace(payload.Location.Timezone),
		ISP:         firstNonEmpty(payload.ISP.ISP, payload.ISP.Org),
		Org:         strings.TrimSpace(payload.ISP.Org),
		ASN:         normalizeASN(payload.ISP.ASN),
		Source:      "ipquery.io",
	}
	if payload.Risk != nil {
		score, level, ipType, flags := computeCleanliness(riskSignals{
			Evaluated:    true,
			IsMobile:     payload.Risk.IsMobile,
			IsVPN:        payload.Risk.IsVPN,
			IsTor:        payload.Risk.IsTor,
			IsProxy:      payload.Risk.IsProxy,
			IsDatacenter: payload.Risk.IsDatacenter,
			IsAbuser:     payload.Risk.IsAbuser,
			RiskScore:    payload.Risk.RiskScore,
		})
		in.CleanScore = score
		in.CleanLevel = level
		in.IPType = ipType
		in.RiskFlags = flags
	}
	return in, true
}

func (s *Store) fetchIPWho(ctx context.Context, ip string) (Intel, bool) {
	endpoint := s.ipWhoBaseURL + "/" + url.PathEscape(ip)
	body, err := doGetBody(ctx, s.enrichClient, endpoint)
	if err != nil {
		return Intel{}, false
	}
	var payload struct {
		Success     bool   `json:"success"`
		Country     string `json:"country"`
		CountryCode string `json:"country_code"`
		Region      string `json:"region"`
		City        string `json:"city"`
		Connection  struct {
			ASN int    `json:"asn"`
			Org string `json:"org"`
			ISP string `json:"isp"`
		} `json:"connection"`
		Timezone struct {
			ID string `json:"id"`
		} `json:"timezone"`
	}
	if err := json.Unmarshal(body, &payload); err != nil || !payload.Success {
		return Intel{}, false
	}
	asn := ""
	if payload.Connection.ASN > 0 {
		asn = "AS" + strconv.Itoa(payload.Connection.ASN)
	}
	return Intel{
		CountryCode: strings.ToUpper(strings.TrimSpace(payload.CountryCode)),
		Country:     strings.TrimSpace(payload.Country),
		Region:      strings.TrimSpace(payload.Region),
		City:        strings.TrimSpace(payload.City),
		Timezone:    strings.TrimSpace(payload.Timezone.ID),
		ISP:         firstNonEmpty(payload.Connection.ISP, payload.Connection.Org),
		Org:         strings.TrimSpace(payload.Connection.Org),
		ASN:         asn,
		Source:      "ipwho.is",
	}, true
}

func mergeGeoAndRisk(dst *Intel, src Intel) {
	if dst == nil {
		return
	}
	if src.CountryCode != "" {
		dst.CountryCode = src.CountryCode
	}
	if src.Country != "" {
		dst.Country = src.Country
	}
	if src.Region != "" {
		dst.Region = src.Region
	}
	if src.City != "" {
		dst.City = src.City
	}
	if src.Timezone != "" {
		dst.Timezone = src.Timezone
	}
	if src.ISP != "" {
		dst.ISP = src.ISP
	}
	if src.Org != "" {
		dst.Org = src.Org
	}
	if src.ASN != "" {
		dst.ASN = src.ASN
	}
	if src.IPType != "" {
		dst.IPType = src.IPType
	}
	if src.CleanScore != nil {
		v := *src.CleanScore
		dst.CleanScore = &v
	}
	if src.CleanLevel != "" {
		dst.CleanLevel = src.CleanLevel
	}
	if len(src.RiskFlags) > 0 {
		dst.RiskFlags = slices.Clone(src.RiskFlags)
	}
	if src.Source != "" {
		dst.Source = src.Source
	}
}

func (s *Store) buildClient(rawProxy string) (*http.Client, func(), error) {
	if s.clientFactory != nil {
		return s.clientFactory(rawProxy)
	}
	trimmed := strings.TrimSpace(rawProxy)
	lower := strings.ToLower(trimmed)
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DisableKeepAlives = true
	tr.ForceAttemptHTTP2 = false
	tr.ResponseHeaderTimeout = s.probeTimeout

	dialer := &net.Dialer{Timeout: s.probeTimeout}
	safeDial := safeDialContext(dialer, "")
	switch lower {
	case "", "direct":
		tr.Proxy = nil
		tr.DialContext = safeDial
	case "direct4":
		tr.Proxy = nil
		tr.DialContext = safeDialContext(dialer, "tcp4")
	case "direct6":
		tr.Proxy = nil
		tr.DialContext = safeDialContext(dialer, "tcp6")
	default:
		clean := CanonicalProxyString(trimmed)
		parsed, err := url.Parse(clean)
		if err != nil || parsed == nil || parsed.Host == "" {
			return nil, nil, errors.New("invalid proxy URL")
		}
		switch strings.ToLower(parsed.Scheme) {
		case "http", "https":
			tr.Proxy = http.ProxyURL(parsed)
			tr.DialContext = safeDial
			AttachConnectDiagnostics(tr)
		case "socks5", "socks5h":
			var auth *xproxy.Auth
			if parsed.User != nil {
				pw, _ := parsed.User.Password()
				auth = &xproxy.Auth{User: parsed.User.Username(), Password: pw}
			}
			socksDialer, err := xproxy.SOCKS5("tcp", parsed.Host, auth, safeProxyForwardDialer{dialCtx: safeDial})
			if err != nil {
				return nil, nil, fmt.Errorf("configure socks5 dialer: %w", err)
			}
			tr.Proxy = nil
			tr.DialContext = func(ctx context.Context, network, addr string) (net.Conn, error) {
				if cd, ok := socksDialer.(xproxy.ContextDialer); ok {
					return cd.DialContext(ctx, network, addr)
				}
				return socksDialer.Dial(network, addr)
			}
		default:
			return nil, nil, fmt.Errorf("unsupported proxy scheme %q", parsed.Scheme)
		}
	}
	client := &http.Client{
		Timeout:       s.probeTimeout,
		Transport:     tr,
		CheckRedirect: rejectRedirects,
	}
	return client, tr.CloseIdleConnections, nil
}

func isBlockedDialAddr(addr netip.Addr) bool {
	if !addr.IsValid() {
		return true
	}
	unmapped := addr.Unmap()
	return unmapped.IsLinkLocalUnicast() ||
		unmapped.IsLinkLocalMulticast() ||
		unmapped.IsInterfaceLocalMulticast() ||
		unmapped.IsMulticast() ||
		unmapped.IsUnspecified()
}

func safeDialContext(baseDialer *net.Dialer, forcedNetwork string) func(ctx context.Context, network, addr string) (net.Conn, error) {
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialNet := network
		if forcedNetwork != "" {
			dialNet = forcedNetwork
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid dial address %q: %w", addr, err)
		}
		if parsed, parseErr := netip.ParseAddr(host); parseErr == nil {
			if isBlockedDialAddr(parsed) {
				return nil, fmt.Errorf("dial to blocked IP address %s is not permitted", parsed.String())
			}
			return baseDialer.DialContext(ctx, dialNet, net.JoinHostPort(parsed.String(), port))
		}
		lookupNet := "ip"
		switch dialNet {
		case "tcp4", "udp4":
			lookupNet = "ip4"
		case "tcp6", "udp6":
			lookupNet = "ip6"
		}
		addrs, err := net.DefaultResolver.LookupNetIP(ctx, lookupNet, host)
		if err != nil {
			return nil, err
		}
		if len(addrs) == 0 {
			return nil, fmt.Errorf("no IP addresses resolved for %s", host)
		}
		for _, candidate := range addrs {
			if isBlockedDialAddr(candidate) {
				return nil, fmt.Errorf("dial to blocked resolved IP %s is not permitted", candidate.String())
			}
		}
		var lastErr error
		for _, candidate := range addrs {
			conn, dialErr := baseDialer.DialContext(ctx, dialNet, net.JoinHostPort(candidate.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
			if ctx.Err() != nil {
				break
			}
		}
		return nil, lastErr
	}
}

type safeProxyForwardDialer struct {
	dialCtx func(ctx context.Context, network, addr string) (net.Conn, error)
}

func (d safeProxyForwardDialer) Dial(network, addr string) (net.Conn, error) {
	return d.dialCtx(context.Background(), network, addr)
}

func (d safeProxyForwardDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	return d.dialCtx(ctx, network, addr)
}

func probeIPJSON(ctx context.Context, client *http.Client, targetURL string) (string, int64, error) {
	start := time.Now()
	body, err := doGetBody(ctx, client, targetURL)
	elapsed := time.Since(start).Milliseconds()
	if err != nil {
		return "", elapsed, err
	}
	ip := extractIPFromBody(body)
	if ip == "" {
		return "", elapsed, errors.New("probe did not return a valid IP")
	}
	return ip, elapsed, nil
}

func probeCloudflareTrace(ctx context.Context, client *http.Client, targetURL string) (ip, loc string, elapsed int64, err error) {
	start := time.Now()
	body, err := doGetBody(ctx, client, targetURL)
	elapsed = time.Since(start).Milliseconds()
	if err != nil {
		return "", "", elapsed, err
	}
	for _, line := range strings.Split(string(body), "\n") {
		k, v, ok := strings.Cut(strings.TrimSpace(line), "=")
		if !ok {
			continue
		}
		switch k {
		case "ip":
			if parsed := net.ParseIP(strings.TrimSpace(v)); parsed != nil {
				ip = parsed.String()
			}
		case "loc":
			loc = strings.ToUpper(strings.TrimSpace(v))
		}
	}
	if ip == "" {
		return "", loc, elapsed, errors.New("trace did not return an IP")
	}
	return ip, loc, elapsed, nil
}

func doGetBody(ctx context.Context, client *http.Client, targetURL string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json, text/plain")
	req.Header.Set("User-Agent", probeUserAgent)
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("probe returned HTTP %d", resp.StatusCode)
	}
	return body, nil
}

func extractIPFromBody(body []byte) string {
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
			cand := firstNonEmpty(obj.IP, obj.Origin)
			if idx := strings.Index(cand, ","); idx >= 0 {
				cand = strings.TrimSpace(cand[:idx])
			}
			if parsed := net.ParseIP(cand); parsed != nil {
				return parsed.String()
			}
		}
	}
	if parsed := net.ParseIP(trimmed); parsed != nil {
		return parsed.String()
	}
	return ""
}

func (s *Store) loadFromDisk() {
	raw, err := os.ReadFile(s.cachePath)
	if err != nil || len(raw) == 0 {
		return
	}
	var disk persistedDiskCache
	if err := json.Unmarshal(raw, &disk); err != nil || len(disk.Entries) == 0 {
		return
	}
	s.mu.Lock()
	for k, v := range disk.Entries {
		if len(k) == 0 {
			continue
		}
		s.entries[k] = v.Clone()
	}
	s.mu.Unlock()
}

func (s *Store) saveToDisk() {
	s.saveMu.Lock()
	defer s.saveMu.Unlock()

	s.mu.RLock()
	cp := make(map[string]Intel, len(s.entries))
	for k, v := range s.entries {
		cp[k] = v.Clone()
	}
	path := s.cachePath
	s.mu.RUnlock()

	if path == "" {
		return
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return
	}
	data, err := json.Marshal(persistedDiskCache{Version: 1, Entries: cp})
	if err != nil {
		return
	}
	_ = fsutil.WriteFileAtomic(path, data, false)
}

func isIPv4(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.To4() != nil
}

func isIPv6(s string) bool {
	ip := net.ParseIP(strings.TrimSpace(s))
	return ip != nil && ip.To4() == nil
}

func minPositive(a, b int64) int64 {
	if a <= 0 {
		return b
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func firstNonNilErr(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func normalizeASN(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	upper := strings.ToUpper(trimmed)
	if strings.HasPrefix(upper, "AS") {
		if idx := strings.IndexByte(upper, ' '); idx > 0 {
			return upper[:idx]
		}
		return upper
	}
	if _, err := strconv.Atoi(trimmed); err == nil {
		return "AS" + trimmed
	}
	return trimmed
}
