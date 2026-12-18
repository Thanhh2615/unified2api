package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"

	"unified2api/internal/proxyintel"
	"unified2api/internal/security"
)

const (
	defaultCatalogInterval   = 15 * time.Minute
	defaultCheckinInterval   = 30 * time.Minute
	defaultBatchAccountDelay = 1500 * time.Millisecond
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
	logMu            sync.RWMutex
	slog             *slog.Logger
	startedAt        time.Time
	catalogInterval   time.Duration
	retryBaseDelay    time.Duration
	maxRetries        int
	batchAccountDelay time.Duration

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

	stateMu       sync.Mutex
	catalogInitMu sync.Mutex
	started       bool
	closed        bool
}

func NewRuntime(opts RuntimeOptions) (*Runtime, error) {
	cfg := opts.InitialConfig
	cfg.Normalize()

	ctx, cancel := context.WithCancel(context.Background())
	catInterval := opts.CatalogInterval
	if catInterval <= 0 {
		catInterval = defaultCatalogInterval
	}

	batchDelay := defaultBatchAccountDelay
	if opts.HTTPClient != nil {
		// Custom test clients bypass artificial pacing unless explicitly configured.
		batchDelay = 0
	}

	rt := &Runtime{
		dataDir:              strings.TrimSpace(opts.DataDir),
		onSave:               opts.OnSave,
		onSecretsChanged:     opts.OnSecretsChanged,
		isEnabled:            opts.IsEnabled,
		slog:                 opts.Logger,
		startedAt:            time.Now().UTC(),
		catalogInterval:      catInterval,
		retryBaseDelay:       250 * time.Millisecond,
		maxRetries:           2,
		batchAccountDelay:    batchDelay,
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
	rt.pool.SetLogRing(rt.ring)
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
		transport.ForceAttemptHTTP2 = false
		transport.Proxy = configuredProxy(trimmed)
		proxyintel.AttachConnectDiagnostics(transport)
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
	transport.ForceAttemptHTTP2 = false
	transport.Proxy = configuredProxy(norm)
	proxyintel.AttachConnectDiagnostics(transport)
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

var zeroFailedPattern = regexp.MustCompile(`\bfailed\s*=\s*0\b`)

func classifyCodeBuddyLogLevel(msg string) string {
	lower := strings.ToLower(strings.TrimSpace(msg))
	if lower == "" {
		return "info"
	}
	// Strip zero-failure summary counters ("Failed = 0") before failure keyword checks.
	normalized := zeroFailedPattern.ReplaceAllString(lower, "")
	for _, kw := range []string{
		" failed", "failure", "error", "unauthorized", "revoked", "panicked", "panic",
		"http 401", "http 403", "http 500", "http 502", "http 503",
		"status = 401", "status = 403", "status = 500", "status = 502", "status = 503",
		"status=401", "status=403", "status=500", "status=502", "status=503",
	} {
		if strings.Contains(normalized, kw) {
			return "error"
		}
	}
	for _, kw := range []string{
		"warn", "rate-limit", "rate limit", "rate_limit", "cooldown", "throttl",
		"retrying", "rejection", "http 429", "status = 429", "status=429",
	} {
		if strings.Contains(normalized, kw) {
			return "warn"
		}
	}
	return "info"
}

// SetLogger attaches or replaces the structured logger used to mirror provider events.
func (rt *Runtime) SetLogger(logger *slog.Logger) {
	if rt == nil {
		return
	}
	rt.logMu.Lock()
	rt.slog = logger
	rt.logMu.Unlock()
}

func (rt *Runtime) logger() *slog.Logger {
	rt.logMu.RLock()
	l := rt.slog
	rt.logMu.RUnlock()
	return l
}

func (rt *Runtime) logWithLevel(level, format string, args ...any) {
	msg := security.ScrubURLCredentials(fmt.Sprintf(format, args...))
	lvl := normalizeCodeBuddyLogLevel(level)
	rt.ring.Add(lvl, msg)
	if l := rt.logger(); l != nil {
		switch lvl {
		case "error":
			l.Error(msg)
		case "warn":
			l.Warn(msg)
		default:
			l.Info(msg)
		}
	}
}

func (rt *Runtime) logf(format string, args ...any) {
	msg := fmt.Sprintf(format, args...)
	rt.logWithLevel(classifyCodeBuddyLogLevel(msg), "%s", msg)
}

func (rt *Runtime) logWarnf(format string, args ...any) {
	rt.logWithLevel("warn", format, args...)
}

func (rt *Runtime) logErrf(format string, args ...any) {
	rt.logWithLevel("error", format, args...)
}

func codeBuddyAccountLabel(acct Account) string {
	return firstNonEmpty(strings.TrimSpace(acct.Name), strings.TrimSpace(acct.Email), strings.TrimSpace(acct.ID), "unknown")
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

func (rt *Runtime) fetchModelsForAccount(ctx context.Context, acct Account) (Account, []ModelInfo, error) {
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
	if NeedsRefresh(acct, time.Now().UTC()) {
		if err := refreshAccount(); err != nil {
			return acct, nil, err
		}
	}
	models, err := rt.catalog.FetchForAccount(ctx, acct)
	var statusErr catalogHTTPStatusError
	if errors.As(err, &statusErr) && statusErr.status == http.StatusUnauthorized && acct.AuthKind == AuthKindOAuth && acct.RefreshToken != "" {
		if rerr := refreshAccount(); rerr != nil {
			return acct, nil, rerr
		}
		models, err = rt.catalog.FetchForAccount(ctx, acct)
	}
	return acct, models, err
}

// HasEnabledAccount reports whether at least one enabled CodeBuddy account is present.
func (rt *Runtime) HasEnabledAccount() bool {
	for _, a := range rt.pool.SnapshotAccounts() {
		if a.Enabled {
			return true
		}
	}
	return false
}

// EnsureCatalogLoaded runs a single deduplicated bounded catalog refresh when live models
// have not yet been loaded and at least one enabled account exists.
func (rt *Runtime) EnsureCatalogLoaded(ctx context.Context) {
	if rt.catalog.DynamicCount() > 0 || rt.catalog.LastError() != "" || !rt.HasEnabledAccount() {
		return
	}
	rt.catalogInitMu.Lock()
	defer rt.catalogInitMu.Unlock()
	if rt.catalog.DynamicCount() > 0 || rt.catalog.LastError() != "" || !rt.HasEnabledAccount() {
		return
	}
	if ctx == nil {
		ctx = rt.ctx
	}
	refreshCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	_, _ = rt.RefreshCatalog(refreshCtx)
}

// RefreshCatalog refreshes the live model catalog across all regions with per-region failover
// and proactive/reactive OAuth token refresh.
func (rt *Runtime) RefreshCatalog(ctx context.Context) (int, error) {
	return rt.catalog.RefreshWithAccountFetch(ctx, rt.pool.SnapshotAccounts(), func(c context.Context, acct Account) ([]ModelInfo, error) {
		_, models, err := rt.fetchModelsForAccount(c, acct)
		return models, err
	})
}

func (rt *Runtime) triggerCatalogRefreshAsync() {
	if rt.pool.Len() == 0 {
		return
	}
	rt.stateMu.Lock()
	if rt.closed {
		rt.stateMu.Unlock()
		return
	}
	rt.wg.Add(1)
	rt.stateMu.Unlock()
	go func() {
		defer rt.wg.Done()
		refreshCtx, cancel := context.WithTimeout(rt.ctx, 15*time.Second)
		defer cancel()
		_, _ = rt.RefreshCatalog(refreshCtx)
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
		_, _ = rt.RefreshCatalog(refreshCtx)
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
			_, _ = rt.RefreshCatalog(refreshCtx)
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

func (rt *Runtime) waitBatchJitter(ctx context.Context) bool {
	if rt == nil || rt.batchAccountDelay <= 0 {
		return ctx == nil || ctx.Err() == nil
	}
	return waitWithContext(ctx, jitteredDuration(rt.batchAccountDelay))
}

func (rt *Runtime) runScheduledCheckin(today string) {
	accounts := rt.pool.SnapshotAccounts()
	changed := false
	processed := 0
	for _, acct := range accounts {
		if !acct.Enabled || acct.AuthKind != AuthKindOAuth {
			continue
		}
		if acct.Checkin != nil && acct.Checkin.Date == today && (acct.Checkin.State == "success" || acct.Checkin.State == "already") {
			continue
		}
		if processed > 0 && !rt.waitBatchJitter(rt.ctx) {
			break
		}
		processed++
		ctx, cancel := context.WithTimeout(rt.ctx, 15*time.Second)
		rec := rt.quotas.PerformCheckin(ctx, acct)
		cancel()
		rt.pool.Update(acct.ID, func(a *Account) {
			cp := rec
			a.Checkin = &cp
		})
		changed = true
		if rec.State == "error" || rec.State == "failed" {
			rt.logWarnf("[CodeBuddy] Auto check-in failed | Account = %s | State = %s | Message = %s", codeBuddyAccountLabel(acct), rec.State, rec.Message)
		} else {
			rt.logf("[CodeBuddy] Auto check-in | Account = %s | State = %s | Message = %s", codeBuddyAccountLabel(acct), rec.State, rec.Message)
		}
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
		rt.logErrf("[CodeBuddy] Failed to persist proxy batch binding | Error = %v", err)
		return err
	}
	rt.logf("[CodeBuddy] Updated account proxy bindings | Count = %d", len(updates))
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
	acct, models, err := rt.fetchModelsForAccount(ctx, acct)
	latency := time.Since(started).Milliseconds()
	if err != nil {
		if errors.Is(err, errRefreshTokenRevoked) {
			rt.invalidMu.Lock()
			rt.invalidByTest[acct.ID] = true
			rt.revokedRefreshTokens[acct.ID] = acct.RefreshToken
			rt.invalidMu.Unlock()
		}
		msg := security.ScrubURLCredentials(err.Error())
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
		if !IsAccountRestrictedError(0, acct.LastError) || statusCode == http.StatusUnauthorized {
			rt.pool.RecordFailure(acct.ID, statusCode, msg, 0)
			_ = rt.PersistConfig()
		}
		if statusCode == http.StatusTooManyRequests {
			rt.logWarnf("[CodeBuddy] Account probe rate-limited | Account = %s | Latency = %dms | Error = %s", codeBuddyAccountLabel(acct), latency, msg)
		} else {
			rt.logErrf("[CodeBuddy] Account probe failed | Account = %s | Status = %d | Latency = %dms | Error = %s", codeBuddyAccountLabel(acct), statusCode, latency, msg)
		}
		return map[string]any{
			"id":         acct.ID,
			"name":       acct.Name,
			"ok":         false,
			"latency_ms": latency,
			"error":      msg,
		}, nil
	}
	rt.setInvalidByTest(acct.ID, false)
	if len(models) > 0 {
		rt.catalog.ApplyDiscoveredForRegion(acct.Region, models)
	}
	if IsAccountRestrictedError(0, acct.LastError) {
		msg := "catalog reachable, but chat access is still restricted by upstream (code 11140); submit an appeal or re-enable after resolution"
		rt.logWarnf("[CodeBuddy] Account probe reached catalog while 11140 restriction remains active | Account = %s | Models = %d | Latency = %dms",
			codeBuddyAccountLabel(acct), len(models), latency)
		return map[string]any{
			"id":         acct.ID,
			"name":       acct.Name,
			"ok":         false,
			"restricted": true,
			"latency_ms": latency,
			"models":     len(models),
			"error":      msg,
		}, nil
	}
	rt.pool.Update(acct.ID, func(a *Account) {
		a.LastError = ""
		a.FailCount = 0
		a.CooldownUntil = nil
	})
	_ = rt.PersistConfig()
	rt.logf("[CodeBuddy] Account probe passed | Account = %s | Models = %d | Latency = %dms", codeBuddyAccountLabel(acct), len(models), latency)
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
	if failed > 0 {
		rt.logWarnf("[CodeBuddy] Account probe sweep completed | Total = %d | Healthy = %d | Failed = %d", total, healthy, failed)
	} else {
		rt.logf("[CodeBuddy] Account probe sweep completed | Total = %d | Healthy = %d | Failed = %d", total, healthy, failed)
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
			rt.logErrf("[CodeBuddy] Failed saving config after deleting invalid accounts | Error = %v", err)
			return removed, err
		}
		rt.notifySecretsChanged()
	}
	rt.logf("[CodeBuddy] Deleted invalid accounts | Removed = %d", removed)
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
	parsed, err := parseConfiguredProxy(effective)
	if err != nil {
		return map[string]any{
			"ok":         false,
			"status":     0,
			"latency_ms": time.Since(started).Milliseconds(),
			"error":      err.Error(),
		}
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ForceAttemptHTTP2 = false
	transport.Proxy = http.ProxyURL(parsed)
	proxyintel.AttachConnectDiagnostics(transport)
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
	redactedProxy := security.RedactURL(effective)
	if err != nil {
		errStr := security.ScrubURLCredentials(err.Error())
		rt.logWarnf("[CodeBuddy] Proxy test failed | Proxy = %s | Latency = %dms | Error = %s", redactedProxy, latency, errStr)
		return map[string]any{
			"ok":         false,
			"status":     0,
			"latency_ms": latency,
			"error":      errStr,
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 {
		rt.logWarnf("[CodeBuddy] Proxy test degraded | Proxy = %s | Status = %d | Latency = %dms", redactedProxy, resp.StatusCode, latency)
	} else {
		rt.logf("[CodeBuddy] Proxy test passed | Proxy = %s | Status = %d | Latency = %dms", redactedProxy, resp.StatusCode, latency)
	}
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
