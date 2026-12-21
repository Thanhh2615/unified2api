package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const defaultCatalogRefreshInterval = 15 * time.Minute

var errOAuthPersist = errors.New("persist oauth account failed")

// RuntimeOptions configures one isolated Command Code provider runtime.
type RuntimeOptions struct {
	DataDir          string
	InitialConfig    PersistedConfig
	OnSave           func(PersistedConfig) error
	OnSecretsChanged func()
	IsEnabled        func() bool
	Logger           *slog.Logger
	HTTPClient       *http.Client
	CatalogInterval  time.Duration
	QuotaInterval    time.Duration
}

// OAuthStatusView is the JSON payload returned by GET /oauth/status.
type OAuthStatusView struct {
	State       string `json:"state"`
	AuthURL     string `json:"auth_url,omitempty"`
	AccountID   string `json:"account_id,omitempty"`
	AccountName string `json:"account_name,omitempty"`
	Error       string `json:"error,omitempty"`
}

// Runtime owns all mutable state for one Command Code provider instance.
// Zero package-level mutable state is shared across Runtime instances.
type Runtime struct {
	dataDir          string
	onSave           func(PersistedConfig) error
	onSecretsChanged func()
	isEnabled        func() bool
	slog             *slog.Logger
	startedAt        time.Time

	catalogInterval time.Duration
	quotaInterval   time.Duration

	ring    *LogRing
	catalog *CatalogStore
	cfg     *Config
	pool    *AccountPool
	usage   *UsageTracker
	cc      *CCClient
	quotas  *QuotaService

	ctx    context.Context
	cancel context.CancelFunc
	wg     sync.WaitGroup

	stateMu sync.Mutex
	started bool
	closed  bool

	oauthMu          sync.Mutex
	oauthFinalizeMu  sync.Mutex
	oauthFlow        *OAuthFlow
	oauthAccountID   string
	oauthAccountName string
	oauthError       string
	oauthFinalized   bool
}

func NewRuntime(opts RuntimeOptions) (*Runtime, error) {
	ctx, cancel := context.WithCancel(context.Background())

	ring := NewLogRing()
	catInterval := opts.CatalogInterval
	if catInterval <= 0 {
		catInterval = defaultCatalogRefreshInterval
	}
	quotaInterval := opts.QuotaInterval
	if quotaInterval <= 0 {
		quotaInterval = defaultQuotaRefreshInterval
	}

	rt := &Runtime{
		dataDir:          strings.TrimSpace(opts.DataDir),
		onSave:           opts.OnSave,
		onSecretsChanged: opts.OnSecretsChanged,
		isEnabled:        opts.IsEnabled,
		slog:             opts.Logger,
		startedAt:        time.Now(),
		catalogInterval:  catInterval,
		quotaInterval:    quotaInterval,
		ring:             ring,
		ctx:              ctx,
		cancel:           cancel,
	}

	var catClient, ccClient, quotaClient *http.Client
	if opts.HTTPClient != nil {
		catClient = opts.HTTPClient
		ccClient = opts.HTTPClient
		quotaClient = opts.HTTPClient
	} else {
		catClient = &http.Client{Timeout: 15 * time.Second}
		ccClient = &http.Client{Timeout: 600 * time.Second}
		quotaClient = &http.Client{Timeout: quotaRequestTimeout}
	}

	rt.catalog = NewCatalogStore(catClient, rt.logf)
	rt.cfg = NewConfig(opts.InitialConfig, rt.catalog)
	rt.pool = NewAccountPool(opts.InitialConfig.Accounts)

	usagePath := ""
	if rt.dataDir != "" {
		usagePath = filepath.Join(rt.dataDir, "usage.json")
	}
	rt.usage = LoadUsage(usagePath)
	rt.pool.RestoreCooldowns(rt.usage.Cooldowns(time.Now()), time.Now())
	rt.pool.SetOnCooldownChange(func(id string, until time.Time) {
		rt.usage.SetCooldown(id, until)
		_ = rt.usage.Save()
	})

	rt.cc = NewCCClientWithPool(rt.pool, rt.cfg.UpstreamBaseURL())
	rt.cc.Client = ccClient
	rt.cc.Catalog = rt.catalog
	rt.cc.Logf = rt.logf
	rt.cc.SetZDRMode(rt.cfg.ZDRMode())
	rt.cc.SetMoatCreditsMode(rt.cfg.MoatCreditsMode())
	rt.cc.SetSessionIDDisabled(rt.cfg.SessionIdentityDisabled())

	rt.quotas = NewQuotaService(ctx, rt.cc, rt.pool, rt.usage, quotaClient, quotaInterval, rt.logf)
	rt.quotas.SetIsEnabled(opts.IsEnabled)
	rt.cc.Quota = rt.quotas
	rt.quotas.ApplyCached()

	return rt, nil
}

func (rt *Runtime) scrubSecret(s string) string {
	if rt == nil || rt.pool == nil || s == "" {
		return s
	}
	out := s
	for _, sec := range rt.pool.Secrets() {
		if sec != "" {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
	}
	return out
}

func (rt *Runtime) resolveAndValidateModel(rawModel string) (string, bool) {
	model := strings.TrimSpace(rawModel)
	if model == "" {
		return "", false
	}
	model = strings.TrimSpace(strings.TrimPrefix(model, "cmdcode/"))
	if model == "" {
		return "", false
	}
	if rt.cfg != nil && !rt.cfg.IsModelExposed(model) {
		return "", false
	}
	if rt.catalog != nil {
		canonical := rt.catalog.ResolveCanonical(model)
		if canonical != "" && canonical != model && rt.cfg != nil && !rt.cfg.IsModelExposed(canonical) {
			return "", false
		}
		if info, ok := rt.catalog.Lookup(model); ok && info.ID != "" && rt.cfg != nil && !rt.cfg.IsModelExposed(info.ID) {
			return "", false
		}
	}
	return model, true
}

func (rt *Runtime) logf(format string, args ...any) {
	if rt == nil {
		return
	}
	line := rt.scrubSecret(fmt.Sprintf(format, args...))
	rt.ring.Append(line)
	if rt.slog != nil {
		rt.slog.Info(line)
	}
}

func (rt *Runtime) Config() *Config        { return rt.cfg }
func (rt *Runtime) Pool() *AccountPool     { return rt.pool }
func (rt *Runtime) Usage() *UsageTracker   { return rt.usage }
func (rt *Runtime) Quotas() *QuotaService  { return rt.quotas }
func (rt *Runtime) Catalog() *CatalogStore { return rt.catalog }
func (rt *Runtime) Logs() *LogRing         { return rt.ring }
func (rt *Runtime) CC() *CCClient          { return rt.cc }

func (rt *Runtime) UsageSnapshot() UsageSnapshot {
	return rt.usage.Snapshot()
}

func (rt *Runtime) UptimeSeconds() int64 {
	return int64(time.Since(rt.startedAt).Seconds())
}

func (rt *Runtime) Enabled() bool {
	if rt.isEnabled != nil {
		return rt.isEnabled()
	}
	return true
}

func (rt *Runtime) Secrets() []string {
	return rt.pool.Secrets()
}

func (rt *Runtime) notifySecretsChanged() {
	if rt.onSecretsChanged != nil {
		rt.onSecretsChanged()
	}
}

func (rt *Runtime) PersistConfig() error {
	if rt.onSave == nil {
		return nil
	}
	return rt.onSave(rt.cfg.Snapshot(rt.pool.Config()))
}

// EnsureStarted idempotently starts background catalog and quota refresh loops.
// Call this only when the provider is enabled so disabled boot performs zero network I/O.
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
		if rt.Enabled() {
			rt.RefreshCatalog(rt.ctx)
		}
		ticker := time.NewTicker(rt.catalogInterval)
		defer ticker.Stop()
		for {
			select {
			case <-rt.ctx.Done():
				return
			case <-ticker.C:
				if rt.Enabled() {
					rt.RefreshCatalog(rt.ctx)
				}
			}
		}
	}()

	rt.wg.Add(1)
	go func() {
		defer rt.wg.Done()
		rt.quotas.Run(rt.ctx)
	}()
}

// StartBackground is an alias for EnsureStarted.
func (rt *Runtime) StartBackground() {
	rt.EnsureStarted()
}

// RefreshCatalog fetches the upstream model catalog rotating across healthy accounts with failover.
func (rt *Runtime) RefreshCatalog(ctx context.Context) int {
	count, _ := rt.RefreshCatalogWithErr(ctx)
	return count
}

// RefreshCatalogWithErr fetches the upstream model catalog and returns the loaded count and any terminal error.
// Note: catalog metadata does not consume inference quota, so quota-exceeded accounts remain eligible candidates;
// only disabled, rate-limited, paused, or auth-errored accounts are skipped first.
func (rt *Runtime) RefreshCatalogWithErr(ctx context.Context) (int, error) {
	baseURL := rt.cfg.UpstreamBaseURL()
	candidates := rt.pool.AcquireOrderScoped("", AccountScope{}, nil)
	if len(candidates) == 0 {
		// Fallback to public/unauthenticated catalog view when all accounts are cooling, paused, or absent.
		count, err := rt.catalog.fetchWithErr(ctx, baseURL, "")
		return count, err
	}
	var lastErr error
	for _, acct := range candidates {
		count, err := rt.catalog.fetchWithErr(ctx, baseURL, acct.KeyValue())
		if err == nil {
			acct.RecordSuccess()
			return count, nil
		}
		lastErr = err
		if shouldFailover(err) {
			acct.RecordFailure(err)
			continue
		}
		break
	}
	return len(rt.catalog.Get()), lastErr
}

func (rt *Runtime) firstEnabledAccount() *Account {
	for _, a := range rt.pool.List() {
		if a.IsEnabled() {
			return a
		}
	}
	return nil
}

func (rt *Runtime) poolAllowedModelsScoped(scope AccountScope, catalog []ModelInfo) (map[string]bool, bool) {
	qLookup := rt.cc.quotaLookup()
	enabled := rt.pool.EnabledAccountsScoped(scope, qLookup)
	if len(enabled) == 0 {
		// Fail closed when zero enabled accounts match scope (or overall pool is empty/disabled).
		return map[string]bool{}, true
	}
	if rt.quotas == nil || rt.usage == nil {
		return nil, false
	}
	snaps := make([]*QuotaSnapshot, 0, len(enabled))
	for _, a := range enabled {
		snaps = append(snaps, rt.usage.Quota(a.IDValue()))
	}
	return PoolUnionModels(snaps, catalog), false
}

// Models returns the non-hidden, exposed catalog models allowed under scope.
func (rt *Runtime) Models(scope AccountScope) []ModelInfo {
	if rt.pool.EnabledCountScoped(scope, rt.cc.quotaLookup()) == 0 {
		return []ModelInfo{}
	}
	catalog := rt.catalog.Get()
	allowed, emptyScope := rt.poolAllowedModelsScoped(scope, catalog)
	if emptyScope {
		return []ModelInfo{}
	}
	filtered := make([]ModelInfo, 0, len(catalog))
	for _, m := range catalog {
		if m.Hidden {
			continue
		}
		if rt.cfg != nil && !rt.cfg.IsModelExposed(m.ID) {
			continue
		}
		if allowed != nil && !allowed[m.ID] {
			continue
		}
		filtered = append(filtered, m)
	}
	return filtered
}

// HandlesModel reports whether modelID resolves to a routable model under scope.
func (rt *Runtime) HandlesModel(modelID string, scope AccountScope) bool {
	modelID, ok := rt.resolveAndValidateModel(modelID)
	if !ok {
		return false
	}
	if rt.pool.EnabledCountScoped(scope, rt.cc.quotaLookup()) == 0 {
		return false
	}
	models := rt.Models(scope)
	if len(models) == 0 {
		return false
	}
	canonical := rt.catalog.ResolveCanonical(modelID)
	for _, m := range models {
		if m.ID == modelID || m.ID == canonical {
			return true
		}
		if !strings.Contains(modelID, "/") && strings.HasSuffix(m.ID, "/"+modelID) {
			return true
		}
		for _, alias := range m.Aliases {
			if alias == modelID || (!strings.Contains(modelID, "/") && strings.HasSuffix(alias, "/"+modelID)) {
				return true
			}
		}
	}
	return false
}

// StartOAuth begins an instance-scoped OAuth authorization flow.
func (rt *Runtime) StartOAuth(callbackURL string) (authURL string, alreadyRunning bool, err error) {
	callbackURL = strings.TrimSpace(callbackURL)
	opts := OAuthOptions{}
	if callbackURL != "" {
		if err := validateCallbackURL(callbackURL); err != nil {
			return "", false, err
		}
		opts.CallbackURL = callbackURL
		opts.NoLocalListener = true
	}

	rt.oauthMu.Lock()
	if rt.oauthFlow != nil && rt.oauthFlow.StateName() == "pending" {
		existingURL := rt.oauthFlow.AuthURL
		rt.oauthMu.Unlock()
		return existingURL, true, nil
	}
	flow, err := StartOAuthFlow(opts)
	if err != nil {
		rt.oauthMu.Unlock()
		return "", false, err
	}
	rt.oauthFlow = flow
	rt.oauthAccountID = ""
	rt.oauthAccountName = ""
	rt.oauthError = ""
	rt.oauthFinalized = false
	rt.oauthMu.Unlock()

	rt.wg.Add(1)
	go func(f *OAuthFlow) {
		defer rt.wg.Done()
		cb, waitErr := f.Wait(rt.ctx, oauthTimeout)
		if waitErr != nil {
			rt.oauthMu.Lock()
			if rt.oauthFlow == f && !rt.oauthFinalized {
				rt.oauthError = waitErr.Error()
				rt.oauthFinalized = true
			}
			rt.oauthMu.Unlock()
			rt.logf("[CmdCode] OAuth flow ended: %v", waitErr)
			return
		}
		acct, addErr := rt.finalizeOAuthAccount(f, cb)
		if addErr != nil {
			rt.oauthMu.Lock()
			if rt.oauthFlow == f {
				rt.oauthError = addErr.Error()
				rt.oauthFinalized = true
			}
			rt.oauthMu.Unlock()
			rt.logf("[CmdCode] OAuth account registration failed: %v", addErr)
			return
		}
		rt.logf("[CmdCode] OAuth account %q connected", sanitizeLogField(acct.NameValue()))
	}(flow)

	return flow.AuthURL, false, nil
}

// CompleteOAuth finishes a pending OAuth flow using a pasted callback URL.
func (rt *Runtime) CompleteOAuth(rawCallbackURL string) (*Account, error) {
	cb, err := ParseCallbackURL(rawCallbackURL)
	if err != nil {
		return nil, err
	}
	rt.oauthMu.Lock()
	flow := rt.oauthFlow
	rt.oauthMu.Unlock()
	if flow == nil {
		return nil, errors.New("no pending OAuth flow")
	}
	if flow.StateName() != "pending" {
		return nil, errors.New("OAuth flow is no longer pending")
	}
	if err := flow.deliver(cb); err != nil {
		return nil, err
	}
	acct, err := rt.finalizeOAuthAccount(flow, cb)
	if err != nil {
		return nil, err
	}
	rt.logf("[CmdCode] OAuth account %q connected via manual callback URL", sanitizeLogField(acct.NameValue()))
	return acct, nil
}

func (rt *Runtime) finalizeOAuthAccount(flow *OAuthFlow, cb oauthCallback) (*Account, error) {
	rt.oauthFinalizeMu.Lock()
	defer rt.oauthFinalizeMu.Unlock()

	rt.oauthMu.Lock()
	if rt.oauthFlow == flow && rt.oauthFinalized {
		acctID := rt.oauthAccountID
		storedErr := rt.oauthError
		rt.oauthMu.Unlock()
		if storedErr != "" {
			return nil, fmt.Errorf("%w: %s", errOAuthPersist, storedErr)
		}
		if existing := rt.pool.Get(acctID); existing != nil {
			return existing, nil
		}
	} else {
		rt.oauthMu.Unlock()
	}

	name := cb.displayName()
	if name == "" {
		name = fmt.Sprintf("oauth-%d", rt.pool.Len()+1)
	}
	acct, err := rt.pool.Add(name, cb.APIKey, true)
	if errors.Is(err, errDuplicateAccount) {
		acct = rt.pool.Get(accountID(cb.APIKey))
		if acct == nil {
			return nil, err
		}
	} else if err != nil {
		rt.oauthMu.Lock()
		if rt.oauthFlow == flow {
			rt.oauthError = err.Error()
			rt.oauthFinalized = true
		}
		rt.oauthMu.Unlock()
		return nil, err
	} else {
		if err := rt.PersistConfig(); err != nil {
			rt.pool.Remove(acct.IDValue())
			rt.oauthMu.Lock()
			if rt.oauthFlow == flow {
				rt.oauthError = err.Error()
				rt.oauthFinalized = true
			}
			rt.oauthMu.Unlock()
			return nil, fmt.Errorf("%w: %v", errOAuthPersist, err)
		}
		rt.notifySecretsChanged()
		if rt.Enabled() {
			if len(rt.catalog.Get()) == 0 && acct.IsEnabled() {
				rt.catalog.Fetch(rt.ctx, rt.cfg.UpstreamBaseURL(), acct.KeyValue())
			}
			rt.quotas.RefreshAsync(acct)
		}
	}

	rt.oauthMu.Lock()
	if rt.oauthFlow == flow {
		rt.oauthAccountID = acct.IDValue()
		rt.oauthAccountName = acct.NameValue()
		rt.oauthError = ""
		rt.oauthFinalized = true
	}
	rt.oauthMu.Unlock()
	return acct, nil
}

func (rt *Runtime) OAuthStatus() OAuthStatusView {
	rt.oauthMu.Lock()
	flow := rt.oauthFlow
	finalized := rt.oauthFinalized
	acctID := rt.oauthAccountID
	acctName := rt.oauthAccountName
	oauthErr := rt.oauthError
	rt.oauthMu.Unlock()

	if flow == nil {
		return OAuthStatusView{State: "idle"}
	}
	if oauthErr != "" {
		return OAuthStatusView{
			State:   "failed",
			AuthURL: flow.AuthURL,
			Error:   oauthErr,
		}
	}
	state := flow.StateName()
	view := OAuthStatusView{
		State:   state,
		AuthURL: flow.AuthURL,
	}
	switch state {
	case "success":
		if !finalized && acctID == "" {
			view.State = "pending"
			return view
		}
		if acctID != "" {
			view.AccountID = acctID
			view.AccountName = acctName
		} else if cb, ok := flow.Result(); ok {
			if acct := rt.pool.Get(accountID(cb.APIKey)); acct != nil {
				view.AccountID = acct.IDValue()
				view.AccountName = acct.NameValue()
			}
		}
	case "failed":
		if err := flow.Err(); err != nil {
			view.Error = err.Error()
		}
	}
	return view
}

func (rt *Runtime) CancelOAuth() {
	rt.oauthMu.Lock()
	flow := rt.oauthFlow
	rt.oauthMu.Unlock()
	if flow != nil && flow.StateName() == "pending" {
		flow.Cancel()
	}
}

// Shutdown cancels background refresh loops, closes any active OAuth listener,
// waits for goroutines to finish, and flushes usage persistence.
func (rt *Runtime) Shutdown(ctx context.Context) error {
	rt.stateMu.Lock()
	if rt.closed {
		rt.stateMu.Unlock()
		return nil
	}
	rt.closed = true
	rt.stateMu.Unlock()

	rt.CancelOAuth()
	rt.cancel()

	done := make(chan struct{})
	go func() {
		rt.wg.Wait()
		rt.quotas.Wait()
		close(done)
	}()

	if ctx == nil {
		ctx = context.Background()
	}
	select {
	case <-done:
	case <-ctx.Done():
		return ctx.Err()
	}
	return rt.usage.Save()
}
