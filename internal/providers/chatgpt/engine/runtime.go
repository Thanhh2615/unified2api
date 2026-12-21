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
	}
	rt.proxy = NewProxyManager(rt.ConfigSnapshot, opts.HTTPClient, opts.TLSClient)
	rt.oauth = NewOAuthManager(rt.proxy)
	if trimmed := strings.TrimRight(strings.TrimSpace(opts.AuthBaseURL), "/"); trimmed != "" {
		rt.oauth.authBase = trimmed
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
			summary := rt.RefreshAllAccounts(ctx, false)
			if summary.Refreshed > 0 || summary.Failed > 0 {
				rt.logf("[ChatGPT] Auto-refresh sweep completed | Checked = %d, Refreshed = %d, Failed = %d, Removed = %d",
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

	cfg := rt.ConfigSnapshot()
	merged := map[string]ModelInfo{}
	planMap := map[string]map[string]bool{}

	var firstErr error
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
			client := NewBackendClient(acct, cfg.ThinkingEffort, rt.proxy, rt.boot)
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

func (rt *Runtime) TestAccount(ctx context.Context, id string) (string, error) {
	acct, err := rt.repo.GetAccount(ctx, id)
	if err != nil {
		return "", err
	}
	cfg := rt.ConfigSnapshot()
	client := NewBackendClient(acct, cfg.ThinkingEffort, rt.proxy, rt.boot)
	email, err := client.Me(ctx)
	if err != nil {
		status := ""
		if IsInvalidTokenError(err) {
			status = StatusError
		} else if IsRateLimitError(err) {
			status = StatusRateLimited
		}
		rt.repo.RecordFailure(ctx, acct.ID, status, err.Error())
		if status == StatusRateLimited {
			rt.logWarnf("[ChatGPT] Account probe rate-limited | Account = %s | Error = %v", accountDisplayLabel(acct), err)
		} else {
			rt.logErrf("[ChatGPT] Account probe failed | Account = %s | Error = %v", accountDisplayLabel(acct), err)
		}
		return "", err
	}
	_, _ = rt.repo.UpdateAccountFields(ctx, acct.ID, map[string]any{
		"status":     StatusActive,
		"fail_count": 0,
		"last_error": "",
	})
	resolvedEmail := firstNonEmpty(email, acct.Email)
	rt.logf("[ChatGPT] Account probe passed | Account = %s", firstNonEmpty(resolvedEmail, accountDisplayLabel(acct)))
	return resolvedEmail, nil
}

func (rt *Runtime) RefreshAccount(ctx context.Context, id string, force bool) (Account, bool, error) {
	acct, err := rt.repo.GetAccount(ctx, id)
	if err != nil {
		return Account{}, false, err
	}
	if strings.TrimSpace(acct.RefreshToken) == "" {
		return acct, false, errors.New("account has no refresh_token")
	}
	refreshed, changed, err := rt.oauth.RefreshAccountToken(ctx, acct, force)
	if err != nil {
		if ctx.Err() != nil || errors.Is(err, context.Canceled) {
			rt.logWarnf("[ChatGPT] Token refresh canceled; account kept | Account = %s", accountDisplayLabel(acct))
		} else if isTransientError(err) {
			rt.repo.MarkCooldown(acct.ID, time.Now().UTC().Add(2*time.Minute))
			rt.repo.RecordFailure(ctx, acct.ID, "", err.Error())
		} else {
			rt.repo.RecordFailure(ctx, acct.ID, StatusError, err.Error())
		}
		rt.logErrf("[ChatGPT] Token refresh failed | Account = %s | Error = %v", accountDisplayLabel(acct), err)
		return acct, false, err
	}
	if !changed {
		return acct, false, nil
	}
	updated, uerr := rt.repo.UpdateAccountFields(ctx, acct.ID, map[string]any{
		"access_token":    refreshed.AccessToken,
		"refresh_token":   refreshed.RefreshToken,
		"id_token":        refreshed.IDToken,
		"plan":            refreshed.Plan,
		"user_id":         refreshed.UserID,
		"account_id":      refreshed.AccountID,
		"expires_at":      refreshed.ExpiresAt,
		"status":          StatusActive,
		"fail_count":      0,
		"last_error":      "",
		"last_refresh_at": refreshed.LastRefreshAt,
	})
	if uerr != nil {
		rt.logErrf("[ChatGPT] Token persistence failed | Account = %s | Error = %v", accountDisplayLabel(acct), uerr)
		return refreshed, true, uerr
	}
	rt.logf("[ChatGPT] Token refreshed | Account = %s | Plan = %s", accountDisplayLabel(updated), firstNonEmpty(updated.Plan, "unknown"))
	rt.notifySecretsChanged()
	return updated, true, nil
}

func (rt *Runtime) RefreshAllAccounts(ctx context.Context, force bool) RefreshSummary {
	var summary RefreshSummary
	accts, err := rt.repo.ListAccounts(ctx)
	if err != nil {
		summary.Errors = append(summary.Errors, err.Error())
		return summary
	}
	cfg := rt.ConfigSnapshot()
	for _, a := range accts {
		if !a.Enabled || strings.TrimSpace(a.RefreshToken) == "" {
			continue
		}
		summary.Checked++
		_, changed, rerr := rt.RefreshAccount(ctx, a.ID, force)
		if rerr != nil {
			summary.Failed++
			summary.Errors = append(summary.Errors, fmt.Sprintf("%s: %v", a.Email, rerr))
			if cfg.AutoRemoveInvalid && strings.Contains(strings.ToLower(rerr.Error()), "invalid_grant") {
				if rt.repo.DeleteAccount(ctx, a.ID) == nil {
					summary.Removed++
					rt.notifySecretsChanged()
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
