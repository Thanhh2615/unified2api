package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

type RuntimeOptions struct {
	DataDir          string
	InitialConfig    PersistedConfig
	OnSave           func(PersistedConfig) error
	OnSecretsChanged func()
	IsEnabled        func() bool
	HTTPClient       *http.Client
	TLSClient        FHTTPDoer
	AuthBaseURL      string
	BackendBaseURL   string
}

type RefreshSummary struct {
	Checked   int      `json:"checked"`
	Refreshed int      `json:"refreshed"`
	Failed    int      `json:"failed"`
	Removed   int      `json:"removed"`
	Errors    []string `json:"errors,omitempty"`
}

// Runtime owns the SQLite repository, TLS/proxy manager, OAuth sessions,
// dynamic text-only model catalog, and background token refresh loop.
type Runtime struct {
	repo  *Repository
	proxy *ProxyManager
	oauth *OAuthManager
	boot  *BootstrapCache
	logs  *LogRing

	onSave           func(PersistedConfig) error
	onSecretsChanged func()
	isEnabled        func() bool
	backendBaseURL   string

	refreshLocksMu sync.Mutex
	refreshLocks   map[string]*sync.Mutex
	planSyncMu     sync.Mutex
	planSyncCursor int

	cfgMu sync.RWMutex
	cfg   PersistedConfig

	catInitMu         sync.Mutex
	catMu             sync.RWMutex
	catalog           []ModelInfo
	planMap           map[string]map[string]bool
	catalogUpdatedAt  *time.Time
	catalogRetryAfter time.Time

	bgMu      sync.Mutex
	bgStarted bool
	bgClosed  bool
	bgCtx     context.Context
	bgCancel  context.CancelFunc
	bgWG      sync.WaitGroup
}

func NewRuntime(opts RuntimeOptions) (*Runtime, error) {
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, errors.New("chatgpt data_dir is required")
	}
	repo, err := OpenRepository(opts.DataDir)
	if err != nil {
		return nil, err
	}
	cfg := opts.InitialConfig
	cfg.Normalize()

	rt := &Runtime{
		repo:             repo,
		boot:             NewBootstrapCache(),
		logs:             NewLogRing(),
		onSave:           opts.OnSave,
		onSecretsChanged: opts.OnSecretsChanged,
		isEnabled:        opts.IsEnabled,
		cfg:              cfg,
		catalog:          StaticFallbackModels(),
		planMap:          map[string]map[string]bool{},
		refreshLocks:     map[string]*sync.Mutex{},
	}
	rt.proxy = NewProxyManager(rt.ConfigSnapshot, opts.HTTPClient, opts.TLSClient)
	rt.oauth = NewOAuthManager(rt.proxy)
	if trimmed := strings.TrimRight(strings.TrimSpace(opts.AuthBaseURL), "/"); trimmed != "" {
		rt.oauth.authBase = trimmed
	}
	if trimmed := strings.TrimRight(strings.TrimSpace(opts.BackendBaseURL), "/"); trimmed != "" {
		rt.backendBaseURL = trimmed
	}
	rt.logf("[ChatGPT] Runtime initialized [DB = %s]", repo.Path())
	return rt, nil
}

func (rt *Runtime) Repo() *Repository    { return rt.repo }
func (rt *Runtime) Proxy() *ProxyManager { return rt.proxy }
func (rt *Runtime) OAuth() *OAuthManager { return rt.oauth }
func (rt *Runtime) Logs() *LogRing       { return rt.logs }
func (rt *Runtime) IsEnabled() bool      { return rt.isEnabled != nil && rt.isEnabled() }

func (rt *Runtime) ConfigSnapshot() PersistedConfig {
	rt.cfgMu.RLock()
	defer rt.cfgMu.RUnlock()
	cp := rt.cfg
	cp.ExcludeModels = append([]string(nil), rt.cfg.ExcludeModels...)
	cp.ExposeModels = append([]string(nil), rt.cfg.ExposeModels...)
	return cp
}

func (rt *Runtime) UpdateConfig(mutator func(*PersistedConfig)) (PersistedConfig, error) {
	rt.cfgMu.Lock()
	next := rt.cfg
	next.ExcludeModels = append([]string(nil), rt.cfg.ExcludeModels...)
	next.ExposeModels = append([]string(nil), rt.cfg.ExposeModels...)
	mutator(&next)
	next.Normalize()
	if rt.onSave != nil {
		if err := rt.onSave(next); err != nil {
			rt.cfgMu.Unlock()
			return PersistedConfig{}, err
		}
	}
	rt.cfg = next
	rt.cfgMu.Unlock()
	return next, nil
}

func (rt *Runtime) notifySecretsChanged() {
	if rt.onSecretsChanged != nil {
		rt.onSecretsChanged()
	}
}

func (rt *Runtime) logf(format string, args ...any) {
	rt.logs.Add("info", fmt.Sprintf(format, args...))
}

func (rt *Runtime) logWarnf(format string, args ...any) {
	rt.logs.Add("warn", fmt.Sprintf(format, args...))
}

func (rt *Runtime) logErrf(format string, args ...any) {
	rt.logs.Add("error", fmt.Sprintf(format, args...))
}

func accountDisplayLabel(acct Account) string {
	return firstNonEmpty(strings.TrimSpace(acct.Email), strings.TrimSpace(acct.Name), strings.TrimSpace(acct.ID), "unknown")
}

func (rt *Runtime) EnsureStarted() {
	rt.bgMu.Lock()
	if rt.bgStarted || rt.bgClosed {
		rt.bgMu.Unlock()
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	rt.bgCtx = ctx
	rt.bgCancel = cancel
	rt.bgStarted = true
	rt.bgWG.Add(1)
	rt.bgMu.Unlock()

	go rt.backgroundLoop(ctx)
	rt.runBackgroundTask(20*time.Second, func(bgCtx context.Context) {
		if !rt.IsEnabled() {
			return
		}
		_, _ = rt.RefreshCatalog(bgCtx)
	})
}

func (rt *Runtime) runBackgroundTask(timeout time.Duration, fn func(context.Context)) {
	rt.bgMu.Lock()
	if rt.bgClosed {
		rt.bgMu.Unlock()
		return
	}
	parent := rt.bgCtx
	if parent == nil {
		parent, rt.bgCancel = context.WithCancel(context.Background())
		rt.bgCtx = parent
	}
	rt.bgWG.Add(1)
	rt.bgMu.Unlock()

	go func() {
		defer rt.bgWG.Done()
		taskCtx, cancel := context.WithTimeout(parent, timeout)
		defer cancel()
		fn(taskCtx)
	}()
}

func (rt *Runtime) backgroundLoop(ctx context.Context) {
	defer rt.bgWG.Done()
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()

	lastRefresh := time.Now()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if !rt.IsEnabled() {
				continue
			}
			cfg := rt.ConfigSnapshot()
			if !cfg.AutoRefreshEnabled() {
				continue
			}
			interval := time.Duration(cfg.RefreshIntervalMin) * time.Minute
			if interval < time.Minute {
				interval = 30 * time.Minute
			}
			if time.Since(lastRefresh) < interval {
				continue
			}
			lastRefresh = time.Now()
			summary := rt.RefreshScheduled(ctx)
			if summary.Refreshed > 0 || summary.Failed > 0 || summary.Removed > 0 {
				rt.logf("[ChatGPT] Scheduled refresh sweep completed | Checked = %d, Refreshed = %d, Failed = %d, Removed = %d",
					summary.Checked, summary.Refreshed, summary.Failed, summary.Removed)
			}
			_, _ = rt.RefreshCatalog(ctx)
		}
	}
}

func (rt *Runtime) Shutdown(ctx context.Context) error {
	rt.bgMu.Lock()
	if rt.bgClosed {
		rt.bgMu.Unlock()
		return nil
	}
	rt.bgClosed = true
	cancel := rt.bgCancel
	rt.bgMu.Unlock()

	if cancel != nil {
		cancel()
	}
	done := make(chan struct{})
	go func() {
		rt.bgWG.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
	}
	rt.proxy.ResetClients()
	return rt.repo.Close()
}

func (rt *Runtime) Secrets() []string {
	out := rt.repo.AllSecrets(context.Background())
	cfg := rt.ConfigSnapshot()
	if cfg.CFClearance != "" {
		out = append(out, cfg.CFClearance)
	}
	if cfg.CFCookies != "" {
		out = append(out, cfg.CFCookies)
	}
	out = append(out, ExtractProxySecrets(cfg.ProxyURL)...)
	return out
}

func (rt *Runtime) Stats(ctx context.Context) (PoolStats, int64, int64, int64) {
	return rt.repo.Stats(ctx)
}

func (rt *Runtime) AccountProxyCountsByURL(ctx context.Context) map[string]int {
	return rt.repo.AccountProxyCountsByURL(ctx)
}

func (rt *Runtime) AccountProxyURLMap(ctx context.Context) map[string]string {
	return rt.repo.AccountProxyURLMap(ctx)
}

func (rt *Runtime) AccountLabels(ctx context.Context) map[string]string {
	return rt.repo.AccountLabels(ctx)
}

func (rt *Runtime) BindAccountsProxyBatch(ctx context.Context, updates map[string]string) error {
	normalized := make(map[string]string, len(updates))
	for id, raw := range updates {
		norm, _, err := validateAndNormalizeProxyURL(raw)
		if err != nil {
			return err
		}
		normalized[id] = norm
	}
	if err := rt.repo.BindAccountsProxyBatch(ctx, normalized); err != nil {
		rt.logErrf("[ChatGPT] Failed to bind account proxies | Error = %v", err)
		return err
	}
	rt.logf("[ChatGPT] Updated account proxy bindings | Count = %d", len(normalized))
	rt.notifySecretsChanged()
	return nil
}

func (rt *Runtime) PlansForModel(model string) map[string]bool {
	rt.catMu.RLock()
	defer rt.catMu.RUnlock()
	plans, ok := rt.planMap[strings.ToLower(strings.TrimSpace(model))]
	if !ok || len(plans) == 0 {
		return nil
	}
	cp := make(map[string]bool, len(plans))
	for k, v := range plans {
		cp[k] = v
	}
	return cp
}

func (rt *Runtime) AllModels() []ModelInfo {
	cfg := rt.ConfigSnapshot()
	rt.catMu.RLock()
	base := make([]ModelInfo, len(rt.catalog))
	copy(base, rt.catalog)
	rt.catMu.RUnlock()

	out := make([]ModelInfo, 0, len(base))
	for _, m := range base {
		if isDisallowedMediaModel(m.ID) {
			continue
		}
		m.Exposed = IsModelExposed(m.ID, cfg)
		out = append(out, m)
	}
	sortModels(out)
	return out
}

func isRestrictiveChatGPTScope(scope AccountScope) bool {
	mode := strings.ToLower(strings.TrimSpace(scope.Mode))
	return scope.PinnedID != "" || (mode != "" && mode != "all") || len(scope.Accounts) > 0 || len(scope.Plans) > 0
}

func (rt *Runtime) Models(scope AccountScope) []ModelInfo {
	all := rt.AllModels()
	restrictive := isRestrictiveChatGPTScope(scope)
	var activePlans map[string]bool
	matchedAccounts := 0
	if restrictive {
		if accts, err := rt.repo.ListAccounts(context.Background()); err == nil {
			activePlans = map[string]bool{}
			for _, a := range accts {
				if a.Enabled && a.Status != StatusDisabled && a.Status != StatusError && scope.Allows(a) {
					matchedAccounts++
					activePlans[strings.ToLower(a.Plan)] = true
				}
			}
		}
		if matchedAccounts == 0 {
			return nil
		}
	}

	out := make([]ModelInfo, 0, len(all))
	for _, m := range all {
		if !m.Exposed {
			continue
		}
		if len(activePlans) > 0 && len(m.Plans) > 0 {
			matched := false
			for _, p := range m.Plans {
				if activePlans[strings.ToLower(p)] {
					matched = true
					break
				}
			}
			if !matched {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

func (rt *Runtime) HandlesModel(modelID string, scope AccountScope) bool {
	trimmed := strings.TrimSpace(modelID)
	if trimmed == "" || isDisallowedMediaModel(trimmed) {
		return false
	}
	for _, m := range rt.Models(scope) {
		if strings.EqualFold(m.ID, trimmed) {
			return true
		}
	}
	return false
}

func (rt *Runtime) CatalogUpdatedAt() *time.Time {
	rt.catMu.RLock()
	defer rt.catMu.RUnlock()
	if rt.catalogUpdatedAt == nil {
		return nil
	}
	t := *rt.catalogUpdatedAt
	return &t
}

// EnsureCatalogLoaded performs a singleflight initial live catalog refresh before
// serving /v1/models when active accounts exist and no live refresh has completed yet.
// Caller cancellation is detached so one aborted client request never poisons catalog init,
// and transient upstream failures use a short retry cooldown instead of latching forever.
func (rt *Runtime) EnsureCatalogLoaded(ctx context.Context) {
	rt.catMu.RLock()
	ready := rt.catalogUpdatedAt != nil || time.Now().Before(rt.catalogRetryAfter)
	rt.catMu.RUnlock()
	if ready {
		return
	}
	rt.catInitMu.Lock()
	defer rt.catInitMu.Unlock()
	rt.catMu.RLock()
	ready = rt.catalogUpdatedAt != nil || time.Now().Before(rt.catalogRetryAfter)
	rt.catMu.RUnlock()
	if ready {
		return
	}
	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	refreshCtx, cancel := context.WithTimeout(baseCtx, 8*time.Second)
	defer cancel()
	accts, err := rt.repo.ListAccounts(refreshCtx)
	if err != nil {
		return
	}
	hasActive := false
	for _, a := range accts {
		if a.Enabled && a.Status != StatusDisabled && a.Status != StatusError {
			hasActive = true
			break
		}
	}
	if !hasActive {
		return
	}
	_, _ = rt.RefreshCatalog(refreshCtx)
}

// RefreshCatalog queries /backend-api/models across active accounts per plan (with per-plan
// failover) and replaces the catalog with live text-only models once discovery succeeds.
func (rt *Runtime) RefreshCatalog(ctx context.Context) (int, error) {
	accts, err := rt.repo.ListAccounts(ctx)
	if err != nil {
		return 0, err
	}
	byPlan := map[string][]Account{}
	planOrder := make([]string, 0, 4)
	for _, a := range accts {
		if !a.Enabled || a.Status == StatusDisabled || a.Status == StatusError {
			continue
		}
		plan := strings.ToLower(strings.TrimSpace(a.Plan))
		if plan == "" {
			plan = "free"
		}
		if _, exists := byPlan[plan]; !exists {
			planOrder = append(planOrder, plan)
		}
		byPlan[plan] = append(byPlan[plan], a)
	}
	if len(byPlan) == 0 {
		return 0, errors.New("no active ChatGPT account available to query upstream models")
	}

	var firstErr error
	merged := map[string]ModelInfo{}
	planMap := map[string]map[string]bool{}
	liveCount := 0
	for _, plan := range planOrder {
		if ctx.Err() != nil {
			if firstErr == nil {
				firstErr = ctx.Err()
			}
			break
		}
		candidates := byPlan[plan]
		var planErr error
		planSucceeded := false
		for _, acct := range candidates {
			if ctx.Err() != nil {
				planErr = ctx.Err()
				break
			}
			if strings.TrimSpace(acct.Email) != "" {
				_, _, _ = rt.refreshTokenForEmail(ctx, acct.Email, "", false, proactiveRefreshWindow)
				if latest, gerr := rt.repo.GetAccount(ctx, acct.ID); gerr == nil {
					acct = latest
				}
			}
			client := rt.newBackendClient(acct, acct.AccessToken)
			rawModels, merr := client.ListModels(ctx)
			if merr != nil {
				planErr = merr
				rt.logErrf("[ChatGPT] Catalog refresh failed for plan %s (%s): %v", plan, acct.Email, merr)
				continue
			}
			addedForAccount := 0
			for _, item := range rawModels {
				slug := firstNonEmpty(strField(item, "slug"), strField(item, "id"))
				if slug == "" || isDisallowedMediaModel(slug) || hasHiddenModelTag(item) {
					continue
				}
				addedForAccount++
				key := strings.ToLower(slug)
				title := firstNonEmpty(strField(item, "title"), strField(item, "name"), slug)
				category := firstNonEmpty(strField(item, "category"), "chat")
				maxTok := 0
				if v, ok := item["max_tokens"].(float64); ok && v > 0 {
					maxTok = int(v)
				}
				if planMap[key] == nil {
					planMap[key] = map[string]bool{}
				}
				planMap[key][plan] = true
				existing, exists := merged[key]
				if !exists {
					existing = ModelInfo{
						ID:            slug,
						Name:          title,
						Category:      category,
						ContextWindow: maxTok,
					}
				} else {
					if title != "" {
						existing.Name = title
					}
					if maxTok > existing.ContextWindow {
						existing.ContextWindow = maxTok
					}
				}
				merged[key] = existing
			}
			if addedForAccount > 0 {
				liveCount += addedForAccount
				planSucceeded = true
				break
			}
		}
		if !planSucceeded && planErr != nil && firstErr == nil {
			firstErr = planErr
		}
	}

	if liveCount == 0 {
		if firstErr == nil {
			firstErr = errors.New("upstream ChatGPT models catalog returned no usable text models")
		}
		if !errors.Is(firstErr, context.Canceled) {
			rt.catMu.Lock()
			rt.catalogRetryAfter = time.Now().Add(30 * time.Second)
			rt.catMu.Unlock()
		}
		return 0, firstErr
	}

	list := make([]ModelInfo, 0, len(merged))
	for key, m := range merged {
		if pm := planMap[key]; len(pm) > 0 {
			plans := make([]string, 0, len(pm))
			for p := range pm {
				plans = append(plans, p)
			}
			sort.Strings(plans)
			m.Plans = plans
		}
		list = append(list, m)
	}
	sortModels(list)
	now := time.Now().UTC()

	rt.catMu.Lock()
	rt.catalog = list
	rt.planMap = planMap
	rt.catalogUpdatedAt = &now
	rt.catalogRetryAfter = time.Time{}
	rt.catMu.Unlock()

	rt.logf("[ChatGPT] Catalog refreshed | Models = %d", len(list))
	return len(list), nil
}

const proactiveRefreshWindow = 24 * time.Hour

func tokenAccountID(token string) string {
	claims := DecodeJWTClaims(token)
	auth, _ := claims["https://api.openai.com/auth"].(map[string]any)
	accountID, _ := auth["chatgpt_account_id"].(string)
	return strings.TrimSpace(accountID)
}

func (rt *Runtime) newBackendClient(acct Account, token string) *BackendClient {
	if strings.TrimSpace(token) == "" {
		token = acct.AccessToken
	}
	acct.AccessToken = token
	if strings.TrimSpace(acct.AccountID) == "" {
		acct.AccountID = tokenAccountID(token)
	}
	client := NewBackendClient(acct, rt.ConfigSnapshot().ThinkingEffort, rt.proxy, rt.boot)
	if rt.backendBaseURL != "" {
		client.WithBaseURL(rt.backendBaseURL)
	}
	return client
}

func (rt *Runtime) accountRefreshLock(email string) *sync.Mutex {
	key := strings.ToLower(strings.TrimSpace(email))
	rt.refreshLocksMu.Lock()
	defer rt.refreshLocksMu.Unlock()
	if rt.refreshLocks == nil {
		rt.refreshLocks = map[string]*sync.Mutex{}
	}
	lock, ok := rt.refreshLocks[key]
	if !ok {
		lock = &sync.Mutex{}
		rt.refreshLocks[key] = lock
	}
	return lock
}

func (rt *Runtime) recordRefreshError(ctx context.Context, id string, message string) {
	if id == "" || strings.TrimSpace(message) == "" {
		return
	}
	_, _ = rt.repo.UpdateAccountFields(ctx, id, map[string]any{"last_error": message})
}

func isDefinitiveRefreshAuthFailure(err error) bool {
	var oauthErr *OAuthRefreshError
	return errors.As(err, &oauthErr) && oauthErr.Definitive
}

func (rt *Runtime) handleDefinitiveRefreshFailure(ctx context.Context, acct Account, rerr error) (removed bool) {
	if !isDefinitiveRefreshAuthFailure(rerr) {
		return false
	}
	if rt.ConfigSnapshot().AutoRemoveInvalid {
		if deleted, derr := rt.repo.DeleteAccountIfTokenMatches(ctx, acct.ID, acct.AccessToken); derr == nil && deleted {
			rt.logWarnf("[ChatGPT] Invalid account removed | Account = %s", accountDisplayLabel(acct))
			rt.notifySecretsChanged()
			return true
		}
		return false
	}
	_, _ = rt.repo.MarkInvalidIfTokenMatches(ctx, acct.ID, acct.AccessToken, rerr.Error())
	return false
}

func (rt *Runtime) markInvalidIfTokenMatches(ctx context.Context, id string, failedToken string, reason string) bool {
	if id == "" {
		return false
	}
	current, err := rt.repo.GetAccount(ctx, id)
	if err != nil || current.Status == StatusDisabled || !current.Enabled || current.AccessToken != failedToken {
		return false
	}
	if rt.ConfigSnapshot().AutoRemoveInvalid {
		deleted, derr := rt.repo.DeleteAccountIfTokenMatches(ctx, id, failedToken)
		if derr == nil && deleted {
			rt.logWarnf("[ChatGPT] Invalid account removed | Account = %s", accountDisplayLabel(current))
			rt.notifySecretsChanged()
			return true
		}
		return false
	}
	marked, merr := rt.repo.MarkInvalidIfTokenMatches(ctx, id, failedToken, reason)
	if merr == nil && marked {
		rt.logWarnf("[ChatGPT] Account token invalidated | Account = %s | Error = %s",
			accountDisplayLabel(current), truncateRunes(reason, 300))
	}
	return marked
}

// refreshTokenForEmail serializes OAuth refresh-token rotation per account email
// so concurrent requests cannot replay a rotated refresh token. authFailed is
// true only for definitive authentication failures (missing refresh token when
// forced, or explicit 400/401/403 token rejection); network, proxy, timeout, and
// upstream 5xx failures must never invalidate or delete an account.
func (rt *Runtime) refreshTokenForEmail(ctx context.Context, email string, failedToken string, force bool, expiryWindow time.Duration) (string, bool, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return "", false, ErrNotFound
	}
	lock := rt.accountRefreshLock(email)
	lock.Lock()
	defer lock.Unlock()

	current, err := rt.repo.GetAccountByEmail(ctx, email)
	if err != nil {
		return "", false, err
	}
	if failedToken != "" && current.AccessToken != failedToken {
		return current.AccessToken, false, nil
	}
	if !force && expiryWindow > 0 && !tokenExpiresWithin(current.AccessToken, expiryWindow) {
		return current.AccessToken, false, nil
	}
	if strings.TrimSpace(current.RefreshToken) == "" {
		errMsg := "refresh token failed: account has no refresh_token"
		rt.recordRefreshError(ctx, current.ID, errMsg)
		return current.AccessToken, force, errors.New(errMsg)
	}
	refreshed, changed, err := rt.oauth.RefreshAccountToken(ctx, current, true)
	if err != nil {
		authFailed := false
		if errors.Is(err, errOAuthMissingClientID) {
			authFailed = force
		} else if isDefinitiveRefreshAuthFailure(err) {
			authFailed = true
		}
		if !errors.Is(err, context.Canceled) && ctx.Err() == nil {
			rt.recordRefreshError(ctx, current.ID, err.Error())
			if !authFailed && isTransientError(err) {
				_ = rt.repo.SetCooldown(ctx, current.ID, time.Now().UTC().Add(2*time.Minute), err.Error())
			}
		}
		return current.AccessToken, authFailed, err
	}
	if !changed {
		return current.AccessToken, false, nil
	}
	saved, replaced, serr := rt.repo.ReplaceAccountTokenIfMatches(ctx, current.ID, current.AccessToken, refreshed)
	if serr != nil {
		rt.recordRefreshError(ctx, current.ID, serr.Error())
		return current.AccessToken, false, serr
	}
	if replaced {
		rt.logf("[ChatGPT] Token refreshed | Account = %s | Plan = %s",
			accountDisplayLabel(saved), firstNonEmpty(saved.Plan, "unknown"))
		rt.notifySecretsChanged()
	}
	return saved.AccessToken, false, nil
}

func (rt *Runtime) withAccountBackend(ctx context.Context, id string, fn func(client *BackendClient) error) (Account, error) {
	item, err := rt.repo.GetAccount(ctx, id)
	if err != nil {
		return Account{}, err
	}
	if strings.TrimSpace(item.Email) != "" {
		_, _, _ = rt.refreshTokenForEmail(ctx, item.Email, "", false, proactiveRefreshWindow)
		if latest, gerr := rt.repo.GetAccount(ctx, id); gerr == nil {
			item = latest
		}
	}
	activeToken := item.AccessToken
	client := rt.newBackendClient(item, activeToken)
	err = fn(client)
	if err != nil && IsInvalidTokenError(err) {
		if strings.TrimSpace(item.Email) == "" {
			rt.markInvalidIfTokenMatches(ctx, item.ID, activeToken, err.Error())
			return item, err
		}
		refreshed, authFailed, refreshErr := rt.refreshTokenForEmail(ctx, item.Email, activeToken, true, 0)
		if refreshErr == nil && refreshed != "" && refreshed != activeToken {
			if latest, gerr := rt.repo.GetAccount(ctx, id); gerr == nil {
				item = latest
			} else {
				item.AccessToken = refreshed
			}
			activeToken = refreshed
			client = rt.newBackendClient(item, activeToken)
			err = fn(client)
		} else if refreshErr != nil && (!authFailed || errors.Is(refreshErr, context.Canceled)) {
			// Network, proxy, timeout, or canceled refresh: keep the account intact.
			return item, err
		}
	}
	if err != nil {
		if IsInvalidTokenError(err) {
			rt.markInvalidIfTokenMatches(ctx, item.ID, activeToken, err.Error())
		}
		return item, err
	}
	return item, nil
}

func (rt *Runtime) QueryMemory(ctx context.Context, id string) (MemorySettings, Account, error) {
	var settings MemorySettings
	item, err := rt.withAccountBackend(ctx, id, func(client *BackendClient) error {
		var callErr error
		settings, callErr = client.MemorySettings(ctx)
		return callErr
	})
	return settings, item, err
}

func (rt *Runtime) SetMemoryEnabled(ctx context.Context, id string, enabled bool) (MemorySettings, Account, error) {
	var settings MemorySettings
	item, err := rt.withAccountBackend(ctx, id, func(client *BackendClient) error {
		if setErr := client.SetMemoryEnabled(ctx, enabled); setErr != nil {
			return setErr
		}
		var readErr error
		settings, readErr = client.MemorySettings(ctx)
		if readErr != nil {
			return fmt.Errorf("failed to read back memory state: %w", readErr)
		}
		return nil
	})
	return settings, item, err
}

func (rt *Runtime) ClearConversations(ctx context.Context, id string) (Account, error) {
	return rt.withAccountBackend(ctx, id, func(client *BackendClient) error {
		return client.ClearConversations(ctx)
	})
}

func (rt *Runtime) TestAccount(ctx context.Context, id string) (string, error) {
	var email string
	item, err := rt.withAccountBackend(ctx, id, func(client *BackendClient) error {
		var callErr error
		email, callErr = client.Me(ctx)
		return callErr
	})
	if err != nil {
		if errors.Is(err, ErrNotFound) {
			return "", err
		}
		if IsRateLimitError(err) {
			now := time.Now().UTC()
			wait := 60 * time.Second
			if d, ok := ParseRateLimitRetryAfter(err, now); ok {
				wait = d
			}
			_ = rt.repo.SetCooldown(ctx, item.ID, now.Add(wait), err.Error())
			rt.repo.RecordFailure(ctx, item.ID, "", err.Error())
			rt.logWarnf("[ChatGPT] Account probe rate-limited | Account = %s | Cooldown = %s | Error = %v",
				accountDisplayLabel(item), wait.Round(time.Second), err)
		} else {
			if !IsInvalidTokenError(err) {
				rt.repo.RecordFailure(ctx, item.ID, "", err.Error())
			}
			rt.logErrf("[ChatGPT] Account probe failed | Account = %s | Error = %v", accountDisplayLabel(item), err)
		}
		return "", err
	}
	if item.Enabled && item.Status != StatusDisabled {
		_, _ = rt.repo.UpdateAccountFields(ctx, item.ID, map[string]any{
			"status":     StatusActive,
			"fail_count": 0,
			"last_error": "",
		})
	}
	plan, planAccountID, planErr := rt.newBackendClient(item, item.AccessToken).AccountPlan(ctx)
	if planErr == nil && plan != "" && (plan != strings.ToLower(strings.TrimSpace(item.Plan)) || (planAccountID != "" && item.AccountID == "")) {
		if updated, uerr := rt.repo.UpdateAccountPlanIfTokenMatches(ctx, item.ID, item.AccessToken, plan, planAccountID); uerr == nil && updated {
			rt.logf("[ChatGPT] Account plan synced | Account = %s | Plan = %s", accountDisplayLabel(item), plan)
		}
	}
	resolvedEmail := firstNonEmpty(email, item.Email)
	rt.logf("[ChatGPT] Account probe passed | Account = %s", firstNonEmpty(resolvedEmail, accountDisplayLabel(item)))
	return resolvedEmail, nil
}

func sameTimePtr(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return a.Equal(*b)
}

func (rt *Runtime) RefreshAccount(ctx context.Context, id string, force bool) (Account, bool, error) {
	before, err := rt.repo.GetAccount(ctx, id)
	if err != nil {
		return Account{}, false, err
	}
	if strings.TrimSpace(before.RefreshToken) == "" {
		return before, false, errors.New("account has no refresh_token")
	}
	failedToken := ""
	window := proactiveRefreshWindow
	if force {
		failedToken = before.AccessToken
		window = 0
	}
	_, _, rerr := rt.refreshTokenForEmail(ctx, before.Email, failedToken, force, window)
	latest, gerr := rt.repo.GetAccount(ctx, id)
	if gerr != nil {
		latest = before
	}
	if rerr != nil {
		if errors.Is(rerr, context.Canceled) || ctx.Err() != nil {
			rt.logWarnf("[ChatGPT] Token refresh canceled; account kept | Account = %s", accountDisplayLabel(before))
		} else {
			rt.logErrf("[ChatGPT] Token refresh failed | Account = %s | Error = %v", accountDisplayLabel(before), rerr)
			if isDefinitiveRefreshAuthFailure(rerr) {
				rt.handleDefinitiveRefreshFailure(ctx, before, rerr)
				if refreshedAcct, gerr := rt.repo.GetAccount(ctx, id); gerr == nil {
					latest = refreshedAcct
				}
			}
		}
		return latest, false, rerr
	}
	changed := latest.AccessToken != before.AccessToken ||
		latest.RefreshToken != before.RefreshToken ||
		latest.IDToken != before.IDToken ||
		!sameTimePtr(latest.LastRefreshAt, before.LastRefreshAt)
	return latest, changed, nil
}

func (rt *Runtime) RefreshAllAccounts(ctx context.Context, force bool) RefreshSummary {
	var summary RefreshSummary
	accts, err := rt.repo.ListAccounts(ctx)
	if err != nil {
		summary.Errors = append(summary.Errors, err.Error())
		return summary
	}
	for _, a := range accts {
		if !a.Enabled || strings.TrimSpace(a.RefreshToken) == "" {
			continue
		}
		summary.Checked++
		_, changed, rerr := rt.RefreshAccount(ctx, a.ID, force)
		if rerr != nil {
			summary.Failed++
			summary.Errors = append(summary.Errors, fmt.Sprintf("%s: %v", a.Email, rerr))
			if isDefinitiveRefreshAuthFailure(rerr) {
				// RefreshAccount already called handleDefinitiveRefreshFailure; count removal if gone.
				if _, gerr := rt.repo.GetAccount(ctx, a.ID); errors.Is(gerr, ErrNotFound) {
					summary.Removed++
				}
			}
			continue
		}
		if changed {
			summary.Refreshed++
		}
	}
	return summary
}

func refreshKeepaliveAnchor(item Account) time.Time {
	if item.LastRefreshAt != nil && !item.LastRefreshAt.IsZero() {
		return *item.LastRefreshAt
	}
	if item.LastUsedAt != nil && !item.LastUsedAt.IsZero() {
		return *item.LastUsedAt
	}
	return item.CreatedAt
}

func refreshKeepaliveDue(item Account, now time.Time) bool {
	anchor := refreshKeepaliveAnchor(item)
	return anchor.IsZero() || now.Sub(anchor) >= 3*24*time.Hour
}

// RefreshScheduled is the low-noise background maintenance sweep: refresh OAuth
// accounts expiring within 24 hours, keepalive at most three oldest idle OAuth
// accounts every three days, and opportunistically sync one free-plan account's
// real subscription plan. It never whole-pool refreshes healthy accounts.
func (rt *Runtime) RefreshScheduled(ctx context.Context) RefreshSummary {
	var summary RefreshSummary
	accts, err := rt.repo.ListAccounts(ctx)
	if err != nil {
		summary.Errors = append(summary.Errors, err.Error())
		return summary
	}
	now := time.Now().UTC()
	var expiring []Account
	var keepalive []Account
	var planSync []Account
	expiringEmails := map[string]bool{}
	for _, item := range accts {
		if !item.Enabled || item.Status == StatusDisabled || strings.TrimSpace(item.Email) == "" {
			continue
		}
		emailKey := strings.ToLower(strings.TrimSpace(item.Email))
		if strings.TrimSpace(item.RefreshToken) != "" && tokenExpiresWithin(item.AccessToken, proactiveRefreshWindow) {
			expiring = append(expiring, item)
			expiringEmails[emailKey] = true
		} else if strings.TrimSpace(item.RefreshToken) != "" && refreshKeepaliveDue(item, now) {
			keepalive = append(keepalive, item)
		}
		plan := strings.ToLower(strings.TrimSpace(item.Plan))
		cooling := rt.repo.IsCooling(item.ID, now) || (item.CooldownUntil != nil && item.CooldownUntil.After(now))
		if item.Status == StatusActive && !cooling && (plan == "" || plan == "free") {
			planSync = append(planSync, item)
		}
	}
	for _, item := range expiring {
		if ctx.Err() != nil {
			return summary
		}
		summary.Checked++
		_, changed, rerr := rt.RefreshAccount(ctx, item.ID, false)
		if rerr != nil {
			summary.Failed++
			summary.Errors = append(summary.Errors, fmt.Sprintf("%s: %v", item.Email, rerr))
			continue
		}
		if changed {
			summary.Refreshed++
		}
	}
	sort.Slice(keepalive, func(i, j int) bool {
		return refreshKeepaliveAnchor(keepalive[i]).Before(refreshKeepaliveAnchor(keepalive[j]))
	})
	keepaliveCount := 0
	for _, item := range keepalive {
		if ctx.Err() != nil || keepaliveCount == 3 {
			break
		}
		if expiringEmails[strings.ToLower(strings.TrimSpace(item.Email))] {
			continue
		}
		summary.Checked++
		keepaliveCount++
		_, changed, rerr := rt.RefreshAccount(ctx, item.ID, true)
		if rerr != nil {
			summary.Failed++
			summary.Errors = append(summary.Errors, fmt.Sprintf("%s: %v", item.Email, rerr))
			continue
		}
		if changed {
			summary.Refreshed++
		}
	}
	if len(planSync) > 0 && ctx.Err() == nil {
		rt.planSyncMu.Lock()
		idx := rt.planSyncCursor % len(planSync)
		rt.planSyncCursor++
		rt.planSyncMu.Unlock()
		target := planSync[idx]
		var plan, accountID string
		latest, perr := rt.withAccountBackend(ctx, target.ID, func(client *BackendClient) error {
			var callErr error
			plan, accountID, callErr = client.AccountPlan(ctx)
			return callErr
		})
		if perr == nil && plan != "" {
			currentPlan := strings.ToLower(strings.TrimSpace(latest.Plan))
			if plan != currentPlan || (accountID != "" && latest.AccountID == "") {
				if updated, uerr := rt.repo.UpdateAccountPlanIfTokenMatches(ctx, latest.ID, latest.AccessToken, plan, accountID); uerr == nil && updated {
					rt.logf("[ChatGPT] Account plan synced | Account = %s | Plan = %s", accountDisplayLabel(latest), plan)
				}
			}
		}
	}
	return summary
}

// TestAllAccounts probes all enabled ChatGPT accounts against /backend-api/me.
func (rt *Runtime) TestAllAccounts(ctx context.Context) map[string]any {
	accts, err := rt.repo.ListAccounts(ctx)
	if err != nil {
		rt.logErrf("[ChatGPT] Account probe sweep failed | Error = %v", err)
		return map[string]any{
			"total":   0,
			"healthy": 0,
			"failed":  0,
			"results": []map[string]any{},
			"error":   err.Error(),
		}
	}
	results := make([]map[string]any, 0, len(accts))
	total, healthy, failed := 0, 0, 0
	for _, a := range accts {
		if !a.Enabled {
			continue
		}
		total++
		email, testErr := rt.TestAccount(ctx, a.ID)
		if testErr != nil {
			failed++
			results = append(results, map[string]any{
				"id":    a.ID,
				"email": a.Email,
				"ok":    false,
				"error": testErr.Error(),
			})
			continue
		}
		healthy++
		results = append(results, map[string]any{
			"id":    a.ID,
			"email": firstNonEmpty(email, a.Email),
			"ok":    true,
		})
	}
	if failed > 0 {
		rt.logWarnf("[ChatGPT] Account probe sweep completed | Total = %d | Healthy = %d | Failed = %d", total, healthy, failed)
	} else {
		rt.logf("[ChatGPT] Account probe sweep completed | Total = %d | Healthy = %d | Failed = %d", total, healthy, failed)
	}
	return map[string]any{
		"total":   total,
		"healthy": healthy,
		"failed":  failed,
		"results": results,
	}
}

// DeleteInvalidAccounts deletes all ChatGPT accounts currently in StatusError.
func (rt *Runtime) DeleteInvalidAccounts(ctx context.Context) (int, error) {
	accts, err := rt.repo.ListAccounts(ctx)
	if err != nil {
		rt.logErrf("[ChatGPT] Failed to delete invalid accounts | Error = %v", err)
		return 0, err
	}
	removed := 0
	for _, a := range accts {
		if a.Status != StatusError {
			continue
		}
		if derr := rt.repo.DeleteAccount(ctx, a.ID); derr == nil {
			removed++
		}
	}
	if removed > 0 {
		rt.notifySecretsChanged()
	}
	rt.logf("[ChatGPT] Deleted invalid accounts | Removed = %d", removed)
	return removed, nil
}

func (rt *Runtime) triggerCatalogRefreshAsync() {
	if !rt.IsEnabled() {
		return
	}
	rt.runBackgroundTask(20*time.Second, func(bgCtx context.Context) {
		_, _ = rt.RefreshCatalog(bgCtx)
	})
}

func hasHiddenModelTag(item map[string]any) bool {
	rawTags, ok := item["tags"].([]any)
	if !ok {
		return false
	}
	for _, t := range rawTags {
		if s, ok := t.(string); ok && strings.EqualFold(strings.TrimSpace(s), "hidden") {
			return true
		}
	}
	return false
}
