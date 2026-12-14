package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"unified2api/internal/security"
)

const (
	defaultCatalogInterval = 15 * time.Minute
	defaultCheckinInterval = 30 * time.Minute
)

// RuntimeOptions configures one isolated CodeBuddy provider runtime.
type RuntimeOptions struct {
	DataDir          string
	InitialConfig    PersistedConfig
	OnSave           func(PersistedConfig) error
	OnSecretsChanged func()
	IsEnabled        func() bool
	Logger           *slog.Logger
	HTTPClient       *http.Client
	CatalogInterval  time.Duration
}

// Runtime owns all mutable state for one CodeBuddy provider instance.
type Runtime struct {
	dataDir          string
	onSave           func(PersistedConfig) error
	onSecretsChanged func()
	isEnabled        func() bool
	slog             *slog.Logger
	startedAt        time.Time
	catalogInterval  time.Duration

	customHTTPClient *http.Client

	settingsMu sync.Mutex
	persistMu  sync.Mutex
	cfgMu      sync.RWMutex
	cfg        PersistedConfig
	httpMu     sync.RWMutex
	baseHTTP   *http.Client
	chatHTTP   *http.Client

	proxyClientsMu sync.Mutex
	proxyClients   map[proxyClientKey]*http.Client

	invalidMu            sync.Mutex
	invalidByTest        map[string]bool
	invalidCredentials   map[string]Account
	revokedRefreshTokens map[string]string

	wtMu     sync.RWMutex
	webTools WebToolsCallbacks

	ring    *LogRing
	pool    *AccountPool
	catalog *CatalogStore
	oauth   *OAuthManager
	quotas  *QuotaClient

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	stateMu sync.Mutex
	started bool
	closed  bool
}

func NewRuntime(opts RuntimeOptions) (*Runtime, error) {
	cfg := opts.InitialConfig
	cfg.Normalize()

	ctx, cancel := context.WithCancel(context.Background())
	catInterval := opts.CatalogInterval
	if catInterval <= 0 {
		catInterval = defaultCatalogInterval
	}

	rt := &Runtime{
		dataDir:              strings.TrimSpace(opts.DataDir),
		onSave:               opts.OnSave,
		onSecretsChanged:     opts.OnSecretsChanged,
		isEnabled:            opts.IsEnabled,
		slog:                 opts.Logger,
		startedAt:            time.Now().UTC(),
		catalogInterval:      catInterval,
		customHTTPClient:     opts.HTTPClient,
		cfg:                  cfg,
		ring:                 NewLogRing(),
		pool:                 NewAccountPool(cfg.Accounts),
		proxyClients:         make(map[proxyClientKey]*http.Client),
		invalidByTest:        make(map[string]bool),
		invalidCredentials:   make(map[string]Account),
		revokedRefreshTokens: make(map[string]string),
		ctx:                  ctx,
		cancel:               cancel,
	}

	rt.rebuildClientsLocked(cfg.ProxyURL)
	rt.catalog = NewCatalogStore(rt.baseClient())
	rt.catalog.SetAccountClientResolver(func(a Account) *http.Client {
		return rt.httpClientForAccount(a, 15*time.Second)
	})
	rt.oauth = NewOAuthManager(rt.baseClient())
	rt.oauth.SetAccountClientResolver(func(a Account) *http.Client {
		return rt.httpClientForAccount(a, 20*time.Second)
	})
	rt.quotas = NewQuotaClient(rt.baseClient())
	rt.quotas.SetAccountClientResolver(func(a Account) *http.Client {
		return rt.httpClientForAccount(a, 15*time.Second)
	})

	return rt, nil
}

type proxyClientKey struct {
	proxyURL string
	timeout  time.Duration
}

func (rt *Runtime) rebuildClientsLocked(proxyURL string) {
	if rt.customHTTPClient != nil {
		rt.httpMu.Lock()
		rt.baseHTTP = rt.customHTTPClient
		rt.chatHTTP = rt.customHTTPClient
		rt.httpMu.Unlock()
		return
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if trimmed := NormalizeProxyURL(proxyURL); trimmed != "" {
		transport.Proxy = configuredProxy(trimmed)
	} else {
		transport.Proxy = nil
	}
	rt.httpMu.Lock()
	base := &http.Client{Timeout: 20 * time.Second, Transport: transport}
	rt.baseHTTP = base
	rt.chatHTTP = &http.Client{Timeout: 10 * time.Minute, Transport: transport}
	rt.httpMu.Unlock()

	rt.proxyClientsMu.Lock()
	for _, c := range rt.proxyClients {
		if c != nil {
			c.CloseIdleConnections()
		}
	}
	rt.proxyClients = make(map[proxyClientKey]*http.Client)
	rt.proxyClientsMu.Unlock()

	if rt.catalog != nil {
		rt.catalog.SetHTTPClient(base)
	}
	if rt.oauth != nil {
		rt.oauth.SetHTTPClient(base)
	}
	if rt.quotas != nil {
		rt.quotas.SetHTTPClient(base)
	}
}

func parseConfiguredProxy(raw string) (*url.URL, error) {
	parsed, err := url.Parse(NormalizeProxyURL(raw))
	if err != nil || parsed == nil || parsed.Hostname() == "" {
		return nil, fmt.Errorf("invalid proxy URL")
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
	case "socks":
		parsed.Scheme = "socks5h"
	default:
		return nil, fmt.Errorf("unsupported proxy scheme")
	}
	return parsed, nil
}

func configuredProxy(raw string) func(*http.Request) (*url.URL, error) {
	parsed, err := parseConfiguredProxy(raw)
	if err != nil {
		return func(*http.Request) (*url.URL, error) { return nil, err }
	}
	return http.ProxyURL(parsed)
}

func (rt *Runtime) httpClientForProxy(proxyURL string, timeout time.Duration) *http.Client {
	if rt.customHTTPClient != nil {
		return rt.customHTTPClient
	}
	norm := NormalizeProxyURL(proxyURL)
	if norm == "" {
		if timeout >= time.Minute {
			return rt.streamClient()
		}
		return rt.baseClient()
	}
	key := proxyClientKey{proxyURL: norm, timeout: timeout}
	rt.proxyClientsMu.Lock()
	defer rt.proxyClientsMu.Unlock()
	if existing := rt.proxyClients[key]; existing != nil {
		return existing
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = configuredProxy(norm)
	cl := &http.Client{Timeout: timeout, Transport: transport}
	rt.proxyClients[key] = cl
	return cl
}

func (rt *Runtime) httpClientForAccount(acct Account, timeout time.Duration) *http.Client {
	effective := strings.TrimSpace(acct.Proxy)
	if effective == "" {
		effective = rt.ConfigSnapshot().ProxyURL
	}
	return rt.httpClientForProxy(effective, timeout)
}

func (rt *Runtime) baseClient() *http.Client {
	rt.httpMu.RLock()
	defer rt.httpMu.RUnlock()
	return rt.baseHTTP
}

func (rt *Runtime) streamClient() *http.Client {
	rt.httpMu.RLock()
	defer rt.httpMu.RUnlock()
	return rt.chatHTTP
}

// SetWebTools wires Hub's SearchService and webtools.Fetcher callbacks.
func (rt *Runtime) SetWebTools(cb WebToolsCallbacks) {
	rt.wtMu.Lock()
	rt.webTools = cb
	rt.wtMu.Unlock()
}

// WebTools returns a snapshot of the injected web tools callbacks.
func (rt *Runtime) WebTools() WebToolsCallbacks {
	rt.wtMu.RLock()
	defer rt.wtMu.RUnlock()
	return rt.webTools
}

func (rt *Runtime) Enabled() bool {
	if rt.isEnabled == nil {
		return true
	}
	return rt.isEnabled()
}

func (rt *Runtime) UptimeSeconds() int64 {
	return int64(time.Since(rt.startedAt).Seconds())
}

func (rt *Runtime) ConfigSnapshot() PersistedConfig {
	rt.cfgMu.RLock()
	defer rt.cfgMu.RUnlock()
	cp := rt.cfg
	cp.Accounts = rt.pool.SnapshotAccounts()
	return cp
}

func (rt *Runtime) Pool() *AccountPool { return rt.pool }

func (rt *Runtime) Catalog() *CatalogStore { return rt.catalog }

// PersistConfig writes the latest settings + accounts into Hub's ConfigStore.
func (rt *Runtime) PersistConfig() error {
	if rt.onSave == nil {
		return nil
	}
	rt.persistMu.Lock()
	defer rt.persistMu.Unlock()
	snap := rt.ConfigSnapshot()
	return rt.onSave(snap)
}

func (rt *Runtime) notifySecretsChanged() {
	if rt.onSecretsChanged != nil {
		rt.onSecretsChanged()
	}
}

func (rt *Runtime) logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	rt.ring.Add("info", msg)
	if rt.slog != nil {
		rt.slog.Info(msg)
	}
}

// EnsureStarted launches background catalog refresh and daily check-in loops once.
func (rt *Runtime) EnsureStarted() {
	rt.stateMu.Lock()
	if rt.started || rt.closed {
		rt.stateMu.Unlock()
		return
	}
	rt.started = true
	rt.stateMu.Unlock()

	rt.wg.Add(1)
	go func() {
		defer rt.wg.Done()
		rt.backgroundLoop()
	}()
}

func (rt *Runtime) backgroundLoop() {
	catTicker := time.NewTicker(rt.catalogInterval)
	checkinTicker := time.NewTicker(defaultCheckinInterval)
	defer catTicker.Stop()
	defer checkinTicker.Stop()

	// Initial non-blocking catalog refresh if enabled accounts exist.
	if rt.Enabled() && rt.pool.Len() > 0 {
		refreshCtx, cancel := context.WithTimeout(rt.ctx, 15*time.Second)
		_, _ = rt.catalog.Refresh(refreshCtx, rt.pool.SnapshotAccounts())
		cancel()
	}

	for {
		select {
		case <-rt.ctx.Done():
			return
		case <-catTicker.C:
			if !rt.Enabled() || rt.pool.Len() == 0 {
				continue
			}
			refreshCtx, cancel := context.WithTimeout(rt.ctx, 15*time.Second)
			_, _ = rt.catalog.Refresh(refreshCtx, rt.pool.SnapshotAccounts())
			cancel()
		case <-checkinTicker.C:
			if !rt.Enabled() {
				continue
			}
			cfg := rt.ConfigSnapshot()
			if !cfg.AutoCheckin {
				continue
			}
			now := time.Now()
			if now.Hour() < cfg.AutoCheckinHour {
				continue
			}
			today := now.UTC().Format("2006-01-02")
			rt.runScheduledCheckin(today)
		}
	}
}

func (rt *Runtime) runScheduledCheckin(today string) {
	accounts := rt.pool.SnapshotAccounts()
	changed := false
	for _, acct := range accounts {
		if !acct.Enabled || acct.AuthKind != AuthKindOAuth {
			continue
		}
		if acct.Checkin != nil && acct.Checkin.Date == today && (acct.Checkin.State == "success" || acct.Checkin.State == "already") {
			continue
		}
		ctx, cancel := context.WithTimeout(rt.ctx, 15*time.Second)
		rec := rt.quotas.PerformCheckin(ctx, acct)
		cancel()
		rt.pool.Update(acct.ID, func(a *Account) {
			cp := rec
			a.Checkin = &cp
		})
		changed = true
		rt.logf("[CodeBuddy] Auto check-in for %s: %s (%s)", acct.Name, rec.State, rec.Message)
	}
	if changed {
		_ = rt.PersistConfig()
	}
}

func isRestrictiveCodeBuddyScope(scope AccountScope) bool {
	mode := strings.ToLower(strings.TrimSpace(scope.Mode))
	return scope.PinnedID != "" || (mode != "" && mode != "all") || len(scope.Accounts) > 0 || len(scope.Plans) > 0
}

// Models returns exposed models matching active account regions and scope.
// When thinking ladder is enabled, models advertise their base IDs cleanly while
// HandlesModel also accepts -low/-medium/-high/-max/-xhigh suffix variants.
func (rt *Runtime) Models(scope AccountScope) []ModelInfo {
	cfg := rt.ConfigSnapshot()
	catalog := rt.catalog.Get()

	// Determine which regions have eligible accounts (if any accounts exist).
	activeRegions := map[string]bool{}
	matchedAccounts := 0
	for _, a := range rt.pool.SnapshotAccounts() {
		if !a.Enabled {
			continue
		}
		if !MatchScope(a, scope) {
			continue
		}
		matchedAccounts++
		activeRegions[a.Region] = true
	}
	// Fail closed when a restrictive API key scope matches zero active accounts.
	if isRestrictiveCodeBuddyScope(scope) && matchedAccounts == 0 {
		return nil
	}

	out := make([]ModelInfo, 0, len(catalog))
	for _, m := range catalog {
		if !IsModelExposed(m.ID, cfg) {
			continue
		}
		if len(activeRegions) > 0 && m.Region != "" && m.Region != "both" {
			if !activeRegions[m.Region] {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

// HandlesModel reports whether modelID (or a thinking-effort suffix variant) is exposed.
func (rt *Runtime) HandlesModel(modelID string, scope AccountScope) bool {
	trimmed := strings.TrimSpace(modelID)
	if trimmed == "" {
		return false
	}
	exposed := rt.Models(scope)
	known := make(map[string]bool, len(exposed))
	for _, m := range exposed {
		known[m.ID] = true
		if strings.EqualFold(m.ID, trimmed) {
			return true
		}
	}
	cfg := rt.ConfigSnapshot()
	if cfg.ThinkingLadderActive() {
		base, effort := SplitModelEffortSuffix(trimmed, known)
		if effort != "" && known[base] {
			return true
		}
	}
	return false
}

// UsageTotals aggregates total request and token metrics across all accounts.
func (rt *Runtime) UsageTotals() (requests, promptTokens, completionTokens int64) {
	for _, a := range rt.pool.SnapshotAccounts() {
		requests += a.TotalRequests
		promptTokens += a.PromptTokens
		completionTokens += a.CompletionTokens
	}
	return requests, promptTokens, completionTokens
}

func extractProxySecrets(proxyURL string) []string {
	trimmed := strings.TrimSpace(proxyURL)
	if trimmed == "" {
		return nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.User == nil {
		return nil
	}
	var out []string
	if pass, ok := parsed.User.Password(); ok && pass != "" {
		out = append(out, pass)
	}
	if userinfo := parsed.User.String(); userinfo != "" {
		out = append(out, userinfo)
	}
	return out
}

func (rt *Runtime) Secrets() []string {
	out := rt.pool.Secrets()
	cfg := rt.ConfigSnapshot()
	out = append(out, extractProxySecrets(cfg.ProxyURL)...)
	return out
}

func (rt *Runtime) AccountProxyCountsByURL() map[string]int {
	return rt.pool.ProxyCountsByURL()
}

func (rt *Runtime) AccountProxyURLMap() map[string]string {
	return rt.pool.ProxyURLMap()
}

func (rt *Runtime) AccountLabels() map[string]string {
	return rt.pool.Labels()
}

func (rt *Runtime) BindAccountsProxyBatch(updates map[string]string) error {
	for _, proxy := range updates {
		if strings.TrimSpace(proxy) == "" {
			continue
		}
		if IsMaskedProxyPlaceholder(proxy) {
			return fmt.Errorf("masked proxy cannot be used for binding")
		}
		if _, err := parseConfiguredProxy(proxy); err != nil {
			return err
		}
	}
	rt.pool.BindProxyBatch(updates)
	if err := rt.PersistConfig(); err != nil {
		return err
	}
	rt.notifySecretsChanged()
	return nil
}

func (rt *Runtime) setInvalidByTest(id string, invalid bool) {
	rt.invalidMu.Lock()
	if invalid {
		rt.invalidByTest[id] = true
	} else {
		delete(rt.invalidByTest, id)
		delete(rt.invalidCredentials, id)
		delete(rt.revokedRefreshTokens, id)
	}
	rt.invalidMu.Unlock()
}

func (rt *Runtime) isInvalidByTest(id string) bool {
	rt.invalidMu.Lock()
	defer rt.invalidMu.Unlock()
	return rt.invalidByTest[id]
}

// TestAccount probes one CodeBuddy account via live model catalog lookup and tracks credential validity.
func (rt *Runtime) TestAccount(ctx context.Context, id string) (map[string]any, error) {
	acct, ok := rt.pool.Get(strings.TrimSpace(id))
	if !ok {
		return nil, fmt.Errorf("account not found")
	}
	started := time.Now()
	refreshAccount := func() error {
		refreshed, err := rt.oauth.RefreshAccount(ctx, acct)
		if err != nil {
			return err
		}
		updated, applied := rt.pool.ApplyRefreshedAccount(acct, refreshed)
		if !applied {
			return errors.New("account credentials changed during refresh")
		}
		acct = updated
		_ = rt.PersistConfig()
		rt.notifySecretsChanged()
		return nil
	}
	var err error
	if NeedsRefresh(acct, time.Now().UTC()) {
		err = refreshAccount()
	}
	var models []ModelInfo
	if err == nil {
		models, err = rt.catalog.FetchForAccount(ctx, acct)
		var statusErr catalogHTTPStatusError
		if errors.As(err, &statusErr) && statusErr.status == http.StatusUnauthorized && acct.AuthKind == AuthKindOAuth && acct.RefreshToken != "" {
			if err = refreshAccount(); err == nil {
				models, err = rt.catalog.FetchForAccount(ctx, acct)
			}
		}
	}
	latency := time.Since(started).Milliseconds()
	if err != nil {
		if errors.Is(err, errRefreshTokenRevoked) {
			rt.invalidMu.Lock()
			rt.invalidByTest[acct.ID] = true
			rt.revokedRefreshTokens[acct.ID] = acct.RefreshToken
			rt.invalidMu.Unlock()
		}
		msg := err.Error()
		statusCode := http.StatusBadGateway
		var statusErr catalogHTTPStatusError
		if errors.As(err, &statusErr) {
			statusCode = statusErr.status
			if statusCode == http.StatusUnauthorized && (acct.AuthKind != AuthKindOAuth || acct.RefreshToken == "") {
				rt.invalidMu.Lock()
				rt.invalidByTest[acct.ID] = true
				rt.invalidCredentials[acct.ID] = acct
				rt.invalidMu.Unlock()
			}
		}
		rt.pool.RecordFailure(acct.ID, statusCode, msg, 0)
		_ = rt.PersistConfig()
		return map[string]any{
			"id":         acct.ID,
			"name":       acct.Name,
			"ok":         false,
			"latency_ms": latency,
			"error":      msg,
		}, nil
	}
	rt.setInvalidByTest(acct.ID, false)
	rt.pool.Update(acct.ID, func(a *Account) {
		a.LastError = ""
		a.FailCount = 0
		a.CooldownUntil = nil
	})
	_ = rt.PersistConfig()
	return map[string]any{
		"id":         acct.ID,
		"name":       acct.Name,
		"ok":         true,
		"latency_ms": latency,
		"models":     len(models),
	}, nil
}

// TestAllAccounts validates all enabled CodeBuddy accounts sequentially.
func (rt *Runtime) TestAllAccounts(ctx context.Context) map[string]any {
	accts := rt.pool.SnapshotAccounts()
	results := make([]map[string]any, 0, len(accts))
	total, healthy, failed := 0, 0, 0
	for _, a := range accts {
		if !a.Enabled {
			continue
		}
		total++
		res, err := rt.TestAccount(ctx, a.ID)
		if err != nil {
			failed++
			results = append(results, map[string]any{
				"id":    a.ID,
				"name":  a.Name,
				"ok":    false,
				"error": err.Error(),
			})
			continue
		}
		if ok, _ := res["ok"].(bool); ok {
			healthy++
		} else {
			failed++
		}
		results = append(results, res)
	}
	return map[string]any{
		"total":   total,
		"healthy": healthy,
		"failed":  failed,
		"results": results,
	}
}

// DeleteInvalidAccounts removes accounts confirmed invalid or in auth_error state.
func (rt *Runtime) DeleteInvalidAccounts() (int, error) {
	accts := rt.pool.SnapshotAccounts()
	now := time.Now().UTC()
	removed := 0
	for _, a := range accts {
		st := accountStatus(&a, now)
		if a.AuthKind == AuthKindOAuth && strings.TrimSpace(a.RefreshToken) != "" {
			rt.invalidMu.Lock()
			revoked := rt.revokedRefreshTokens[a.ID]
			rt.invalidMu.Unlock()
			if revoked != "" && rt.pool.RemoveIfRefreshToken(a.ID, revoked) {
				rt.setInvalidByTest(a.ID, false)
				removed++
			}
			continue
		}
		rt.invalidMu.Lock()
		tested, confirmed := rt.invalidCredentials[a.ID]
		rt.invalidMu.Unlock()
		if (st == "auth_error" || rt.isInvalidByTest(a.ID)) && confirmed {
			if rt.pool.RemoveIfCredentialMatches(a.ID, tested) {
				rt.setInvalidByTest(a.ID, false)
				removed++
			}
		}
	}
	if removed > 0 {
		if err := rt.PersistConfig(); err != nil {
			return removed, err
		}
		rt.notifySecretsChanged()
	}
	return removed, nil
}

// TestProxyConnection verifies upstream reachability through a candidate or saved proxy URL.
func (rt *Runtime) TestProxyConnection(ctx context.Context, rawProxy string) map[string]any {
	started := time.Now()
	effective := strings.TrimSpace(rawProxy)
	if IsMaskedProxyPlaceholder(effective) || effective == "" {
		effective = strings.TrimSpace(rt.ConfigSnapshot().ProxyURL)
	}
	effective = NormalizeProxyURL(effective)
	if effective == "" {
		return map[string]any{
			"ok":         false,
			"status":     0,
			"latency_ms": time.Since(started).Milliseconds(),
			"error":      "proxy_url is required",
		}
	}
	parsed, err := url.Parse(effective)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return map[string]any{
			"ok":         false,
			"status":     0,
			"latency_ms": time.Since(started).Milliseconds(),
			"error":      "invalid proxy URL",
		}
	}
	if strings.EqualFold(parsed.Scheme, "socks") {
		parsed.Scheme = "socks5h"
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(parsed)
	defer transport.CloseIdleConnections()
	client := &http.Client{Timeout: 8 * time.Second, Transport: transport}
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, EndpointIntlCLI, nil)
	if err != nil {
		return map[string]any{
			"ok":         false,
			"status":     0,
			"latency_ms": time.Since(started).Milliseconds(),
			"error":      err.Error(),
		}
	}
	resp, err := client.Do(req)
	latency := time.Since(started).Milliseconds()
	if err != nil {
		return map[string]any{
			"ok":         false,
			"status":     0,
			"latency_ms": latency,
			"error":      security.RedactURL(err.Error()),
		}
	}
	defer resp.Body.Close()
	return map[string]any{
		"ok":         resp.StatusCode < 500,
		"status":     resp.StatusCode,
		"latency_ms": latency,
	}
}

func (rt *Runtime) Shutdown(ctx context.Context) error {
	rt.stateMu.Lock()
	if rt.closed {
		rt.stateMu.Unlock()
		return nil
	}
	rt.closed = true
	rt.stateMu.Unlock()

	rt.cancel()
	done := make(chan struct{})
	go func() {
		rt.wg.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
