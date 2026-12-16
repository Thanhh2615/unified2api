package freekit

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/tidwall/gjson"

	"unified2api/internal/hub"
	"unified2api/internal/security"
)

const (
	trafficBucketWindow = 60

	// refreshModelsTimeout bounds every background model sync so a hung upstream
	// can never keep Shutdown(ctx) waiting for the full request timeout.
	refreshModelsTimeout = 2 * time.Minute
)

// UpstreamCallError binds a ClassifiedError with a client-safe SanitizedError.
type UpstreamCallError struct {
	Classified ClassifiedError
	Sanitized  *SanitizedError
	Cause      error
}

func (e *UpstreamCallError) Error() string {
	if e == nil {
		return ""
	}
	if e.Sanitized != nil {
		return e.Sanitized.Error()
	}
	return e.Classified.Message
}

func (e *UpstreamCallError) Unwrap() error {
	if e == nil {
		return nil
	}
	return e.Cause
}

// DoRequestAndPeek executes req through client, peeks the response before committing 200 OK,
// and returns either a ready-to-read *http.Response or an *UpstreamCallError.
func DoRequestAndPeek(
	ctx context.Context,
	client *http.Client,
	req *http.Request,
	providerID string,
	expectSSE bool,
	redactor *security.Redactor,
	maxRetryCap time.Duration,
) (*http.Response, error) {
	if client == nil {
		client = http.DefaultClient
	}
	if ctx != nil && req.Context() != ctx {
		req = req.WithContext(ctx)
	}
	resp, err := client.Do(req)
	if err != nil {
		if errors.Is(err, context.Canceled) || (ctx != nil && errors.Is(ctx.Err(), context.Canceled)) {
			return nil, context.Canceled
		}
		ce := ClassifyTransportError(err)
		se := sanitizeClassifiedError(ce, http.StatusBadGateway, redactor)
		return nil, &UpstreamCallError{Classified: ce, Sanitized: se, Cause: err}
	}
	checked, ce, se := PeekResponseForError(resp, providerID, expectSSE, redactor, maxRetryCap)
	if ce != nil {
		return nil, &UpstreamCallError{Classified: *ce, Sanitized: se}
	}
	return checked, nil
}

// KeyTestResult captures live validation output for a single API key.
type KeyTestResult struct {
	KeyID     string   `json:"key_id,omitempty"`
	KeyName   string   `json:"key_name,omitempty"`
	OK        bool     `json:"ok"`
	Status    int      `json:"status,omitempty"`
	LatencyMS int64    `json:"latency_ms"`
	Models    int      `json:"models,omitempty"`
	TierInfo  string   `json:"tier_info,omitempty"`
	Credits   *float64 `json:"credits_usd,omitempty"`
	DailyCap  int      `json:"-"`
	Error     string   `json:"error,omitempty"`
}

type keyMetaStats struct {
	Requests       int64
	Errors         int64
	AuthFailures   int
	InvalidByTest  bool
	LastUsedAt     time.Time
	TierInfo       string
	CreditsUSD     *float64
	LastTestResult *KeyTestResult
}

type trafficMinuteSlot struct {
	minute           time.Time
	requests         int
	success          int
	errors           int
	failovers        int
	promptTokens     int64
	completionTokens int64
	cachedTokens     int64
	totalLatencyMS   int64
}

// RuntimeOptions configures one provider's freekit.Runtime.
type RuntimeOptions struct {
	Spec               ProviderSpec
	SharedHub          *SharedHub
	DataDir            string
	InitialRawConfig   json.RawMessage
	InitialConfig      *ProviderConfig
	Executor           UpstreamExecutor
	Redactor           *security.Redactor
	Logger             *slog.Logger
	WarnLogWriter      io.Writer
	OnSave             func(ProviderConfig) error
	OnSecretsChanged   func()
	IsEnabled          func() bool
	SetEnabled         func(bool) error
	DailyLimit         int
	ResetTimezone      string
	ExtraAdminRoutes   func(mux *http.ServeMux, deps hub.AdminDeps)
	ValidateKeyFunc    func(ctx context.Context, client *http.Client, baseURL string, key KeyConfig) KeyTestResult
	ResolveAccountID   func(ctx context.Context, client *http.Client, baseURL string, key KeyConfig) (string, error)
	NormalizeModelHook func(rawModel string, cfg ProviderConfig) (upstreamModel string, reqModifier func(*ChatRequest), err error)
	AllowModelHook     func(modelID string, cfg ProviderConfig) bool
	Now                func() time.Time
}

// Runtime encapsulates zero-global-state lifecycle, pool, catalog, logs, and handlers
// for a single free-tier provider.
type Runtime struct {
	spec      ProviderSpec
	sharedHub *SharedHub
	executor  UpstreamExecutor
	redactor  *security.Redactor
	logger    *slog.Logger
	opts      RuntimeOptions
	nowFn     func() time.Time

	pool    *KeyPool
	catalog *CatalogStore
	logs    *LogBuffer

	configSyncMu  sync.Mutex
	mu            sync.RWMutex
	cfg           ProviderConfig
	forceDisabled bool
	keyMeta       map[string]*keyMetaStats
	traffic       map[int64]*trafficMinuteSlot
	started       bool
	closed        bool
	bgCtx         context.Context
	bgCancel      context.CancelFunc
	refreshActive bool
	wg            sync.WaitGroup

	gatewayHandler http.Handler
}

// NewRuntime initializes a per-provider Runtime. Corrupt persisted configuration
// logs one concise English warning and boots the provider disabled with defaults
// instead of failing startup.
func NewRuntime(opts RuntimeOptions) (*Runtime, error) {
	if strings.TrimSpace(opts.Spec.ID) == "" {
		return nil, errors.New("provider spec id is required")
	}
	if opts.Executor == nil {
		return nil, errors.New("upstream executor is required")
	}

	nowFn := opts.Now
	if nowFn == nil {
		nowFn = time.Now
	}

	var cfg ProviderConfig
	forceDisabled := false
	var bootWarn string

	if opts.InitialConfig != nil {
		cfg = opts.InitialConfig.Normalized(opts.Spec)
		if err := cfg.Validate(opts.Spec); err != nil {
			bootWarn = fmt.Sprintf("[FreeKit/%s] invalid configuration (%s); starting disabled with defaults", opts.Spec.ID, err.Error())
			cfg = DefaultProviderConfig(opts.Spec)
			forceDisabled = true
		}
	} else {
		decoded, err := DecodeProviderConfig(opts.Spec, opts.InitialRawConfig)
		if err != nil {
			bootWarn = fmt.Sprintf("[FreeKit/%s] corrupt persisted config (%s); starting disabled with defaults", opts.Spec.ID, err.Error())
			cfg = DefaultProviderConfig(opts.Spec)
			forceDisabled = true
		} else if err := decoded.Validate(opts.Spec); err != nil {
			bootWarn = fmt.Sprintf("[FreeKit/%s] invalid persisted config (%s); starting disabled with defaults", opts.Spec.ID, err.Error())
			cfg = DefaultProviderConfig(opts.Spec)
			forceDisabled = true
		} else {
			cfg = decoded
		}
	}

	// Ensure every configured key has a stable non-empty ID.
	for i := range cfg.Keys {
		if cfg.Keys[i].ID == "" {
			cfg.Keys[i].ID = security.Fingerprint(cfg.Keys[i].APIKey)
		}
	}

	if forceDisabled && opts.SetEnabled != nil {
		_ = opts.SetEnabled(false)
	}

	logger := opts.Logger
	if logger == nil {
		if opts.WarnLogWriter != nil {
			logger = slog.New(slog.NewTextHandler(opts.WarnLogWriter, &slog.HandlerOptions{Level: slog.LevelInfo}))
		} else {
			logger = slog.Default()
		}
	}

	redactor := opts.Redactor
	if redactor == nil {
		redactor = security.NewRedactor()
		redactor.ReplaceValues(cfg.Secrets())
	}

	logs := NewLogBuffer(opts.Spec.ID, defaultLogRingCapacity, redactor)
	var catalogPath string
	if strings.TrimSpace(opts.DataDir) != "" {
		catalogPath = filepath.Join(opts.DataDir, "freekit", opts.Spec.ID+"_catalog.json")
	}
	catalog := NewCatalogStoreWithCache(opts.Spec.ID, catalogPath)

	var statePath string
	if strings.TrimSpace(opts.DataDir) != "" {
		statePath = filepath.Join(opts.DataDir, "freekit", opts.Spec.ID+"_state.json")
	}
	var getResilience func() ResilienceConfig
	var initialRes *ResilienceConfig
	if opts.SharedHub != nil {
		sh := opts.SharedHub
		getResilience = sh.Resilience
		r := sh.Resilience()
		initialRes = &r
	}

	pool := NewKeyPool(KeyPoolOptions{
		ProviderID:     opts.Spec.ID,
		Strategy:       cfg.Strategy,
		Keys:           cfg.Keys,
		DefaultRPM:     cfg.DefaultRPM,
		MaxConcurrency: cfg.MaxConcurrency,
		DailyLimit:     opts.DailyLimit,
		ResetTimezone:  opts.ResetTimezone,
		Resilience:     initialRes,
		GetResilience:  getResilience,
		StatePath:      statePath,
		Now:            nowFn,
	})

	rt := &Runtime{
		spec:          opts.Spec,
		sharedHub:     opts.SharedHub,
		executor:      opts.Executor,
		redactor:      redactor,
		logger:        logger,
		opts:          opts,
		nowFn:         nowFn,
		pool:          pool,
		catalog:       catalog,
		logs:          logs,
		cfg:           cfg,
		forceDisabled: forceDisabled,
		keyMeta:       make(map[string]*keyMetaStats),
		traffic:       make(map[int64]*trafficMinuteSlot),
	}
	rt.gatewayHandler = rt.buildGatewayHandler()

	if opts.SharedHub != nil {
		opts.SharedHub.RegisterPool(opts.Spec.ID, pool)
	}

	if bootWarn != "" {
		scrubbedWarn := SanitizeLogText(bootWarn, redactor)
		logger.Warn(scrubbedWarn)
		if opts.WarnLogWriter != nil && opts.Logger != nil {
			_, _ = fmt.Fprintln(opts.WarnLogWriter, scrubbedWarn)
		}
		logs.Append(LogEntry{
			ProviderID: opts.Spec.ID,
			Model:      "-",
			Status:     0,
			Detail:     scrubbedWarn,
		})
	}

	return rt, nil
}

// EnsureStarted starts idle background maintenance once when the provider is
// enabled or publishes a keyless model catalog. When the runtime is allowed to
// sync it first runs one immediate, bounded RefreshModels so a restart does not
// serve a stale catalog until the next periodic tick.
func (rt *Runtime) EnsureStarted() {
	rt.mu.Lock()
	if rt.closed || rt.started {
		rt.mu.Unlock()
		return
	}
	rt.started = true
	ctx, cancel := context.WithCancel(context.Background())
	rt.bgCtx = ctx
	rt.bgCancel = cancel
	rt.wg.Add(1)
	rt.mu.Unlock()

	go func() {
		defer rt.wg.Done()
		if rt.shouldSyncModels() {
			if ctx, release, ok := rt.startModelRefresh(); ok {
				rt.runModelRefresh(ctx)
				release()
			}
		}
		ticker := time.NewTicker(6 * time.Hour)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				if rt.shouldSyncModels() {
					if ctx, release, ok := rt.startModelRefresh(); ok {
						rt.runModelRefresh(ctx)
						release()
					}
				}
			}
		}
	}()
}

// shouldSyncModels reports whether a catalog refresh is allowed. Keyless
// providers publish their model list publicly, so they keep the catalog fresh
// even while the provider is disabled or holds no key; keyed providers only sync
// when they are enabled and hold a usable key.
func (rt *Runtime) shouldSyncModels() bool {
	if rt.spec.KeylessModels {
		return true
	}
	return rt.Enabled() && rt.hasEnabledKeys()
}

// TriggerRefreshModelsAsync kicks one background model sync after a key mutation.
// It is coalesced (a pending refresh absorbs further calls), tracked by rt.wg and
// canceled by Shutdown; it is a no-op while closed or when shouldSyncModels denies
// the refresh.
func (rt *Runtime) TriggerRefreshModelsAsync() {
	if !rt.shouldSyncModels() {
		return
	}
	ctx, release, ok := rt.startModelRefresh()
	if !ok {
		return
	}
	rt.wg.Add(1)

	go func() {
		defer rt.wg.Done()
		defer release()
		rt.runModelRefresh(ctx)
	}()
}

// startModelRefresh claims the single refresh slot. ok is false when the runtime is
// closed, not started yet, or a refresh is already in flight.
func (rt *Runtime) startModelRefresh() (context.Context, func(), bool) {
	rt.mu.Lock()
	defer rt.mu.Unlock()
	if rt.closed || rt.bgCtx == nil || rt.refreshActive {
		return nil, nil, false
	}
	rt.refreshActive = true
	release := func() {
		rt.mu.Lock()
		rt.refreshActive = false
		rt.mu.Unlock()
	}
	return rt.bgCtx, release, true
}

// runModelRefresh performs one bounded sync on the runtime context.
func (rt *Runtime) runModelRefresh(ctx context.Context) {
	refreshCtx, cancel := context.WithTimeout(ctx, refreshModelsTimeout)
	defer cancel()
	_, _ = rt.RefreshModels(refreshCtx)
}

// hasEnabledKeys reports whether the pool holds at least one usable key.
func (rt *Runtime) hasEnabledKeys() bool {
	if rt.pool == nil {
		return false
	}
	for _, snap := range rt.pool.KeySnapshots() {
		if snap.Enabled {
			return true
		}
	}
	return false
}

// Shutdown stops all background loops, unregisters from SharedHub, flushes pool state, and closes logs.
func (rt *Runtime) Shutdown(ctx context.Context) error {
	if rt == nil {
		return nil
	}
	rt.mu.Lock()
	if rt.closed {
		rt.mu.Unlock()
		return nil
	}
	rt.closed = true
	cancel := rt.bgCancel
	rt.mu.Unlock()

	if cancel != nil {
		cancel()
	}

	done := make(chan struct{})
	go func() {
		rt.wg.Wait()
		close(done)
	}()

	var waitErr error
	if ctx == nil {
		<-done
	} else {
		select {
		case <-done:
		case <-ctx.Done():
			waitErr = ctx.Err()
		}
	}

	if rt.sharedHub != nil {
		rt.sharedHub.UnregisterPool(rt.spec.ID)
	}
	if rt.pool != nil {
		rt.pool.Close()
	}
	if rt.logs != nil {
		rt.logs.Close()
	}
	return waitErr
}

// Spec returns the immutable ProviderSpec.
func (rt *Runtime) Spec() ProviderSpec { return rt.spec }

// Pool returns the provider's KeyPool.
func (rt *Runtime) Pool() *KeyPool { return rt.pool }

// Catalog returns the provider's CatalogStore.
func (rt *Runtime) Catalog() *CatalogStore { return rt.catalog }

// Logs returns the provider's LogBuffer.
func (rt *Runtime) Logs() *LogBuffer { return rt.logs }

// SharedHub returns the attached SharedHub, if any.
func (rt *Runtime) SharedHub() *SharedHub { return rt.sharedHub }

// Redactor returns the Redactor instance.
func (rt *Runtime) Redactor() *security.Redactor { return rt.redactor }

// MaxBodyBytes returns the effective gateway body cap (provider override if > 0, else spec default 8 MiB).
func (rt *Runtime) MaxBodyBytes() int64 {
	rt.mu.RLock()
	override := rt.cfg.MaxBodyBytes
	rt.mu.RUnlock()
	if override > 0 {
		return override
	}
	return rt.spec.EffectiveMaxBodyBytes()
}

// Enabled reports whether this provider is currently enabled.
func (rt *Runtime) Enabled() bool {
	rt.mu.RLock()
	forcedOff := rt.forceDisabled
	closed := rt.closed
	rt.mu.RUnlock()
	if forcedOff || closed {
		return false
	}
	enabled := true
	if rt.opts.IsEnabled != nil {
		enabled = rt.opts.IsEnabled()
	}
	if enabled {
		rt.EnsureStarted()
	}
	return enabled
}

// Config returns a deep copy of the current ProviderConfig.
func (rt *Runtime) Config() ProviderConfig {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	return CloneConfig(rt.cfg)
}

// Secrets returns all sensitive values (API keys) held by this provider.
func (rt *Runtime) Secrets() []string {
	rt.mu.RLock()
	cfg := CloneConfig(rt.cfg)
	rt.mu.RUnlock()
	return cfg.Secrets()
}

// Models returns visible hub.ProviderModel items strictly from in-memory state.
func (rt *Runtime) Models(scope hub.ProviderKeyScope, hasScope bool) []hub.ProviderModel {
	if hasScope && !rt.hasEligibleScopedKey(scope) {
		return nil
	}
	cfg := rt.Config()
	visible := rt.catalog.Visible(cfg)
	out := make([]hub.ProviderModel, 0, len(visible))
	for _, m := range visible {
		raw := map[string]any{
			"free":               m.Free,
			"supports_reasoning": m.SupportsReasoning,
			"supports_tools":     m.SupportsTools,
		}
		if m.ContextWindow > 0 {
			raw["context_window"] = m.ContextWindow
		}
		if m.MaxOutput > 0 {
			raw["max_output"] = m.MaxOutput
		}
		if m.RateLimitHint != "" {
			raw["rate_limit_hint"] = m.RateLimitHint
		}
		if len(m.Modalities) > 0 {
			raw["modalities"] = slices.Clone(m.Modalities)
		}
		if m.Task != "" {
			raw["task"] = m.Task
		}
		out = append(out, hub.ProviderModel{
			ID:       m.ID,
			Name:     m.Name,
			OwnedBy:  rt.spec.ID,
			Provider: hub.ProviderID(rt.spec.ID),
			Raw:      raw,
		})
	}
	return out
}

// HandlesModel checks strictly in-memory whether modelID is handled under cfg and scope.
func (rt *Runtime) HandlesModel(modelID string, scope hub.ProviderKeyScope, hasScope bool) bool {
	if !rt.Enabled() {
		return false
	}
	if hasScope && !rt.hasEligibleScopedKey(scope) {
		return false
	}
	cfg := rt.Config()
	if rt.opts.AllowModelHook != nil && rt.opts.AllowModelHook(modelID, cfg) {
		return true
	}
	if rt.opts.NormalizeModelHook != nil {
		if norm, _, err := rt.opts.NormalizeModelHook(modelID, cfg); err == nil && norm != "" {
			if rt.catalog.HandlesModel(norm, cfg) {
				return true
			}
		}
	}
	return rt.catalog.HandlesModel(modelID, cfg)
}

// HandlesTask reports whether the provider can serve a non-chat task for
// modelID under scope. Chat falls back to HandlesModel. Embeddings and rerank
// accept any model id because the seeded catalog only lists chat models and the
// upstream rejects ids it does not host.
func (rt *Runtime) HandlesTask(modelID string, task string, scope hub.ProviderKeyScope, hasScope bool) bool {
	switch task {
	case TaskEmbedding:
		if _, ok := rt.executor.(EmbeddingsExecutor); !ok {
			return false
		}
	case TaskRerank:
		if _, ok := rt.executor.(RerankExecutor); !ok {
			return false
		}
	default:
		return rt.HandlesModel(modelID, scope, hasScope)
	}
	if !rt.Enabled() {
		return false
	}
	if hasScope && !rt.hasEligibleScopedKey(scope) {
		return false
	}
	return true
}

func (rt *Runtime) hasEligibleScopedKey(scope hub.ProviderKeyScope) bool {
	mode := strings.ToLower(strings.TrimSpace(scope.Mode))
	switch mode {
	case "", "all":
		return true
	case "accounts":
		cfg := rt.Config()
		return len(resolveScopedKeyIDs(cfg.Keys, scope.Accounts)) > 0
	default:
		return false
	}
}

// Status builds hub.ProviderStatus strictly from in-memory caches.
func (rt *Runtime) Status(_ context.Context) hub.ProviderStatus {
	ov := rt.OverviewSnapshot()
	capabilities := []string{"openai_chat", "openai_responses", "anthropic_messages"}
	if _, ok := rt.executor.(EmbeddingsExecutor); ok {
		capabilities = append(capabilities, "embeddings")
	}
	if _, ok := rt.executor.(RerankExecutor); ok {
		capabilities = append(capabilities, "rerank")
	}
	return hub.ProviderStatus{
		ID:           hub.ProviderID(rt.spec.ID),
		Name:         rt.spec.DisplayName,
		Enabled:      ov.Enabled,
		Status:       ov.Status,
		ModelsCount:  ov.ModelsCount,
		MaxBodyBytes: rt.MaxBodyBytes(),
		Capabilities: capabilities,
		Summary: map[string]any{
			"keys_total":          ov.KeysTotal,
			"keys_active":         ov.KeysActive,
			"keys_cooldown":       ov.KeysCooldown,
			"keys_auth_error":     ov.KeysAuthError,
			"requests_last_hour":  ov.RequestsLastHour,
			"failovers_last_hour": ov.FailoversLastHour,
			"daily_used":          ov.DailyUsed,
			"daily_limit":         ov.DailyLimit,
		},
	}
}

// OverviewSnapshot returns the current overview telemetry snapshot.
func (rt *Runtime) OverviewSnapshot() OverviewSnapshot {
	now := rt.nowFn()
	cfg := rt.Config()
	enabled := rt.Enabled()
	keySnaps := rt.pool.KeySnapshots()
	cooldowns := rt.pool.CooldownSnapshot()
	visibleModels := rt.catalog.Visible(cfg)

	active, cooling, authErr, enabledKeys := 0, 0, 0, 0
	dailyUsed, dailyLimit := 0, 0
	seenGroups := make(map[string]struct{})
	for _, ks := range keySnaps {
		if ks.Enabled {
			enabledKeys++
		}
		switch ks.Status {
		case "ok":
			active++
		case "cooldown", "circuit_open", "capped":
			cooling++
		case "auth_error":
			authErr++
		}
		if _, seen := seenGroups[ks.QuotaGroup]; !seen {
			seenGroups[ks.QuotaGroup] = struct{}{}
			dailyUsed += ks.DailyUsed
			dailyLimit += ks.DailyLimit
		}
	}

	status := "disabled"
	if enabled {
		switch {
		case active > 0:
			status = "ok"
		default:
			status = "degraded"
		}
	}

	buckets, reqs, succ, errs, failovers, promptTok, compTok, cachedTok, _ := rt.snapshotTrafficLocked(now)

	return OverviewSnapshot{
		ProviderID:               rt.spec.ID,
		DisplayName:              rt.spec.DisplayName,
		Enabled:                  enabled,
		Status:                   status,
		BaseURL:                  cfg.BaseURL,
		Strategy:                 cfg.Strategy,
		ProxyMode:                cfg.ProxyMode,
		FreeOnly:                 cfg.FreeOnly,
		DefaultRPM:               cfg.DefaultRPM,
		MaxConcurrency:           cfg.MaxConcurrency,
		KeysTotal:                len(keySnaps),
		KeysEnabled:              enabledKeys,
		KeysActive:               active,
		KeysCooldown:             cooling,
		KeysAuthError:            authErr,
		ModelsCount:              len(visibleModels),
		RequestsLastHour:         reqs,
		SuccessLastHour:          succ,
		ErrorsLastHour:           errs,
		FailoversLastHour:        failovers,
		PromptTokensLastHour:     promptTok,
		CompletionTokensLastHour: compTok,
		CachedTokensLastHour:     cachedTok,
		DailyUsed:                dailyUsed,
		DailyLimit:               dailyLimit,
		Cooldowns:                cooldowns,
		Buckets:                  buckets,
		UpdatedAt:                now.UTC(),
	}
}

// AddKeyFromOAuth persists an OAuth-acquired key (e.g. OpenRouter PKCE) into the pool and config.
func (rt *Runtime) AddKeyFromOAuth(key KeyConfig) (KeySnapshot, error) {
	key.APIKey = strings.TrimSpace(key.APIKey)
	if key.APIKey == "" {
		return KeySnapshot{}, errors.New("api_key is required")
	}
	if key.ID == "" {
		key.ID = security.Fingerprint(key.APIKey)
	}
	if key.Name == "" {
		key.Name = rt.spec.ID + "-" + security.KeyDisplayID(key.APIKey)
	}
	if key.Weight <= 0 {
		key.Weight = 1
	}

	rt.configSyncMu.Lock()
	rt.mu.Lock()
	next := CloneConfig(rt.cfg)
	fp := security.Fingerprint(key.APIKey)
	foundIdx := -1
	for i, existing := range next.Keys {
		if security.Fingerprint(existing.APIKey) == fp || existing.ID == key.ID {
			foundIdx = i
			break
		}
	}
	if foundIdx >= 0 {
		key.ID = next.Keys[foundIdx].ID
		next.Keys[foundIdx] = key
	} else {
		next.Keys = append(next.Keys, key)
	}
	next = next.Normalized(rt.spec)
	if err := next.Validate(rt.spec); err != nil {
		rt.mu.Unlock()
		rt.configSyncMu.Unlock()
		return KeySnapshot{}, err
	}
	if rt.opts.OnSave != nil {
		if err := rt.opts.OnSave(CloneConfig(next)); err != nil {
			rt.mu.Unlock()
			rt.configSyncMu.Unlock()
			return KeySnapshot{}, err
		}
	}
	rt.cfg = next
	rt.forceDisabled = false
	rt.mu.Unlock()

	rt.pool.UpdateConfig(next)
	rt.configSyncMu.Unlock()
	rt.pool.ReenableKey(key.ID)
	rt.notifySecretsChanged()
	rt.TriggerRefreshModelsAsync()

	for _, snap := range rt.pool.KeySnapshots() {
		if snap.ID == key.ID {
			return snap, nil
		}
	}
	return KeySnapshot{ID: key.ID, Name: key.Name, MaskedKey: security.MaskValue(key.APIKey)}, nil
}

// TestKey validates a configured key by ID against upstream.
func (rt *Runtime) TestKey(ctx context.Context, keyID string) (KeyTestResult, error) {
	cfg := rt.Config()
	var target *KeyConfig
	for i := range cfg.Keys {
		if cfg.Keys[i].ID == keyID {
			k := cfg.Keys[i]
			target = &k
			break
		}
	}
	if target == nil {
		return KeyTestResult{}, errors.New("key not found")
	}
	res := rt.testKeyConfig(ctx, cfg, *target)
	rt.recordKeyTestResult(target.ID, *target, res)
	return res, nil
}

// TestAllKeys validates all configured keys concurrently (bounded at 8 workers).
func (rt *Runtime) TestAllKeys(ctx context.Context) []KeyTestResult {
	cfg := rt.Config()
	if len(cfg.Keys) == 0 {
		return []KeyTestResult{}
	}
	results := make([]KeyTestResult, len(cfg.Keys))
	sem := make(chan struct{}, 8)
	var wg sync.WaitGroup
	for i, k := range cfg.Keys {
		wg.Add(1)
		go func(idx int, key KeyConfig) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				results[idx] = KeyTestResult{KeyID: key.ID, KeyName: key.Name, Error: ctx.Err().Error()}
				return
			}
			res := rt.testKeyConfig(ctx, cfg, key)
			rt.recordKeyTestResult(key.ID, key, res)
			results[idx] = res
		}(i, k)
	}
	wg.Wait()
	return results
}

func (rt *Runtime) testKeyConfig(ctx context.Context, cfg ProviderConfig, key KeyConfig) KeyTestResult {
	start := time.Now()
	client, _, err := rt.proxyClient(ctx, cfg.ProxyMode, key.ProxyID, key.ID)
	if err != nil {
		return KeyTestResult{
			KeyID:     key.ID,
			KeyName:   key.Name,
			OK:        false,
			LatencyMS: time.Since(start).Milliseconds(),
			Error:     SanitizeLogText(err.Error(), rt.redactor),
		}
	}

	baseURL := strings.TrimRight(cfg.BaseURL, "/")
	if rt.opts.ValidateKeyFunc != nil {
		res := rt.opts.ValidateKeyFunc(ctx, client, baseURL, key)
		res.KeyID = key.ID
		res.KeyName = key.Name
		if res.LatencyMS == 0 {
			res.LatencyMS = time.Since(start).Milliseconds()
		}
		res.Error = SanitizeLogText(strings.ReplaceAll(res.Error, key.APIKey, "***"), rt.redactor)
		if res.OK {
			// A validation probe only proves the key works; refreshing the catalog here
			// is what stops a freshly added key from serving only curated seeds.
			if models, fetchErr := rt.fetchModelsBestEffort(ctx, client, baseURL, key); len(models) > 0 && fetchErr == nil {
				rt.catalog.MergeUpstream(models, rt.nowFn().UTC())
				if res.Models == 0 {
					res.Models = len(models)
				}
			}
		}
		return res
	}

	models, err := rt.executor.FetchModels(ctx, client, baseURL, key)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		status := 0
		var uce *UpstreamCallError
		if errors.As(err, &uce) && uce.Sanitized != nil {
			status = uce.Sanitized.StatusCode
		}
		errMsg := SanitizeLogText(strings.ReplaceAll(err.Error(), key.APIKey, "***"), rt.redactor)
		return KeyTestResult{
			KeyID:     key.ID,
			KeyName:   key.Name,
			OK:        false,
			Status:    status,
			LatencyMS: latency,
			Error:     errMsg,
		}
	}
	if len(models) > 0 {
		rt.catalog.MergeUpstream(models, rt.nowFn().UTC())
	}
	return KeyTestResult{
		KeyID:     key.ID,
		KeyName:   key.Name,
		OK:        true,
		Status:    http.StatusOK,
		LatencyMS: latency,
		Models:    len(models),
	}
}

func (rt *Runtime) recordKeyTestResult(keyID string, key KeyConfig, res KeyTestResult) {
	rt.mu.Lock()
	st := rt.ensureKeyMetaLocked(keyID)
	copyRes := res
	st.LastTestResult = &copyRes
	if res.OK {
		st.InvalidByTest = false
		if res.TierInfo != "" {
			st.TierInfo = res.TierInfo
		}
		if res.Credits != nil {
			c := *res.Credits
			st.CreditsUSD = &c
		}
	} else if res.Status == http.StatusUnauthorized || res.Status == http.StatusForbidden || res.Status == http.StatusBadRequest {
		st.InvalidByTest = true
	}
	rt.mu.Unlock()

	if res.OK {
		if res.DailyCap > 0 {
			rt.pool.SetQuotaGroupLimit(key.EffectiveQuotaGroup(), res.DailyCap)
		}
		rt.pool.ReenableAuthOnly(keyID)
	}
}

// fetchModelsBestEffort fetches /models without failing the caller: key validation
// already succeeded, so a catalog refresh is an enhancement, not a requirement.
func (rt *Runtime) fetchModelsBestEffort(ctx context.Context, client *http.Client, baseURL string, key KeyConfig) ([]ModelEntry, error) {
	fetchCtx, cancel := context.WithTimeout(ctx, refreshModelsTimeout)
	defer cancel()
	return rt.executor.FetchModels(fetchCtx, client, baseURL, key)
}

// RefreshModels fetches live models from upstream using the first healthy active key.
func (rt *Runtime) RefreshModels(ctx context.Context) ([]ModelEntry, error) {
	cfg := rt.Config()
	cands, _ := rt.pool.AcquireOrder(AcquireOptions{})
	if len(cands) == 0 {
		if !rt.spec.KeylessModels {
			return rt.catalog.Visible(cfg), nil
		}
		client, _, err := rt.proxyClient(ctx, cfg.ProxyMode, "", "")
		if err != nil {
			return rt.catalog.Visible(cfg), err
		}
		models, err := rt.executor.FetchModels(ctx, client, cfg.BaseURL, KeyConfig{})
		if err != nil {
			return rt.catalog.Visible(cfg), err
		}
		if len(models) > 0 {
			rt.catalog.MergeUpstream(models, rt.nowFn().UTC())
		}
		return rt.catalog.Visible(cfg), nil
	}
	var lastErr error
	for _, k := range cands {
		client, _, err := rt.proxyClient(ctx, cfg.ProxyMode, k.ProxyID, k.ID)
		if err != nil {
			lastErr = err
			continue
		}
		models, err := rt.executor.FetchModels(ctx, client, cfg.BaseURL, k)
		if err != nil {
			lastErr = err
			continue
		}
		if len(models) > 0 {
			rt.catalog.MergeUpstream(models, rt.nowFn().UTC())
		}
		return rt.catalog.Visible(cfg), nil
	}
	if lastErr != nil {
		return rt.catalog.Visible(cfg), lastErr
	}
	return rt.catalog.Visible(cfg), nil
}

// ProxyClientFor returns an HTTP client honoring either an explicit per-key proxy override
// or the runtime's configured ProxyMode, failing closed if a requested proxy is unavailable.
func (rt *Runtime) ProxyClientFor(ctx context.Context, keyProxyID, stickyKey string) (*http.Client, error) {
	cfg := rt.Config()
	client, _, err := rt.proxyClient(ctx, cfg.ProxyMode, strings.TrimSpace(keyProxyID), stickyKey)
	if err != nil {
		return nil, err
	}
	return client, nil
}

func (rt *Runtime) proxyClient(ctx context.Context, mode, keyProxyID, stickyKey string) (*http.Client, string, error) {
	if rt.sharedHub != nil && rt.sharedHub.ProxyManager() != nil {
		return rt.sharedHub.ProxyManager().ClientForContext(ctx, mode, keyProxyID, stickyKey)
	}
	if strings.TrimSpace(keyProxyID) != "" {
		return nil, "", fmt.Errorf("%w: %s", ErrProxyUnavailable, strings.TrimSpace(keyProxyID))
	}
	return http.DefaultClient, "", nil
}

func (rt *Runtime) currentResilience() ResilienceConfig {
	if rt.sharedHub != nil {
		return rt.sharedHub.Resilience()
	}
	return DefaultResilienceConfig()
}

func (rt *Runtime) notifySecretsChanged() {
	if rt.redactor != nil {
		rt.redactor.ReplaceValues(rt.Secrets())
	}
	if rt.opts.OnSecretsChanged != nil {
		rt.opts.OnSecretsChanged()
	}
}

func (rt *Runtime) ensureKeyMetaLocked(keyID string) *keyMetaStats {
	st, ok := rt.keyMeta[keyID]
	if !ok {
		st = &keyMetaStats{}
		rt.keyMeta[keyID] = st
	}
	return st
}

func (rt *Runtime) recordKeySuccess(keyID string) {
	now := rt.nowFn().UTC()
	rt.mu.Lock()
	st := rt.ensureKeyMetaLocked(keyID)
	st.Requests++
	st.AuthFailures = 0
	st.InvalidByTest = false
	st.LastUsedAt = now
	rt.mu.Unlock()
}

func (rt *Runtime) recordKeyFailure(keyID string, ce ClassifiedError) {
	now := rt.nowFn().UTC()
	rt.mu.Lock()
	st := rt.ensureKeyMetaLocked(keyID)
	st.Requests++
	st.Errors++
	st.LastUsedAt = now
	if ce.Class == ErrClassAuth {
		st.AuthFailures++
	}
	rt.mu.Unlock()
}

func (rt *Runtime) recordTraffic(ok bool, failovers int, latencyMS int64, usage *UsageInfo) {
	now := rt.nowFn().UTC().Truncate(time.Minute)
	key := now.Unix()

	rt.mu.Lock()
	defer rt.mu.Unlock()

	slot, exists := rt.traffic[key]
	if !exists {
		slot = &trafficMinuteSlot{minute: now}
		rt.traffic[key] = slot
	}
	slot.requests++
	if ok {
		slot.success++
	} else {
		slot.errors++
	}
	slot.failovers += failovers
	slot.totalLatencyMS += latencyMS
	if usage != nil {
		slot.promptTokens += int64(usage.PromptTokens)
		slot.completionTokens += int64(usage.CompletionTokens)
		slot.cachedTokens += int64(usage.CachedTokens)
	}

	cutoff := now.Add(-trafficBucketWindow * time.Minute)
	for k, s := range rt.traffic {
		if s.minute.Before(cutoff) {
			delete(rt.traffic, k)
		}
	}
}

func (rt *Runtime) snapshotTrafficLocked(now time.Time) (
	buckets []TrafficBucket,
	reqs, succ, errs, failovers int,
	promptTok, compTok, cachedTok, avgLatency int64,
) {
	rt.mu.RLock()
	defer rt.mu.RUnlock()

	curMin := now.UTC().Truncate(time.Minute)
	startMin := curMin.Add(-(trafficBucketWindow - 1) * time.Minute)
	buckets = make([]TrafficBucket, 0, trafficBucketWindow)
	var totalLat int64

	for i := 0; i < trafficBucketWindow; i++ {
		m := startMin.Add(time.Duration(i) * time.Minute)
		slot := rt.traffic[m.Unix()]
		tb := TrafficBucket{Minute: m}
		if slot != nil {
			tb.Requests = slot.requests
			tb.Errors = slot.errors
			tb.Failovers = slot.failovers
			tb.PromptTokens = slot.promptTokens
			tb.CompletionTokens = slot.completionTokens
			tb.CachedTokens = slot.cachedTokens
			reqs += slot.requests
			succ += slot.success
			errs += slot.errors
			failovers += slot.failovers
			promptTok += slot.promptTokens
			compTok += slot.completionTokens
			cachedTok += slot.cachedTokens
			totalLat += slot.totalLatencyMS
		}
		buckets = append(buckets, tb)
	}
	if reqs > 0 {
		avgLatency = totalLat / int64(reqs)
	}
	return buckets, reqs, succ, errs, failovers, promptTok, compTok, cachedTok, avgLatency
}

func resolveScopedKeyIDs(keys []KeyConfig, allowed []string) []string {
	if len(allowed) == 0 {
		return nil
	}
	allowSet := make(map[string]struct{}, len(allowed))
	for _, a := range allowed {
		if trimmed := strings.TrimSpace(a); trimmed != "" {
			allowSet[trimmed] = struct{}{}
		}
	}
	var out []string
	for _, k := range keys {
		if _, ok := allowSet[k.ID]; ok {
			out = append(out, k.ID)
			continue
		}
		if k.Name != "" {
			if _, ok := allowSet[k.Name]; ok {
				out = append(out, k.ID)
				continue
			}
		}
		if k.AccountID != "" {
			if _, ok := allowSet[k.AccountID]; ok {
				out = append(out, k.ID)
			}
		}
	}
	return out
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, code, message string) {
	writeJSON(w, status, map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}

// NewStoreRuntime wires a provider Runtime directly to hub.ConfigStore so
// corrupt persisted config boots disabled with defaults rather than aborting main.
func NewStoreRuntime(store *hub.ConfigStore, shared *SharedHub, opts RuntimeOptions, onSecretsChanged func()) (*Runtime, error) {
	if store == nil {
		return nil, errors.New("config store is required")
	}
	pid := hub.ProviderID(opts.Spec.ID)
	entry, hasEntry := store.ProviderEntry(pid)
	opts.SharedHub = shared
	opts.DataDir = store.DataDir()
	opts.InitialRawConfig = entry.Config
	opts.OnSave = func(next ProviderConfig) error {
		raw, err := json.Marshal(next)
		if err != nil {
			return err
		}
		return store.SaveProviderConfig(pid, raw)
	}
	opts.OnSecretsChanged = onSecretsChanged
	opts.IsEnabled = func() bool {
		e, ok := store.ProviderEntry(pid)
		return ok && e.Enabled
	}
	opts.SetEnabled = func(v bool) error {
		return store.SetProviderEnabled(pid, v)
	}

	rt, err := NewRuntime(opts)
	if err != nil {
		return nil, err
	}
	if !rt.forceDisabled && ((hasEntry && entry.Enabled) || opts.Spec.KeylessModels) {
		rt.EnsureStarted()
	}
	return rt, nil
}

// HubAdapter adapts *Runtime to hub.Provider, hub.SecretContributor, and
// hub.UpstreamSourceProvider (intentionally omitting hub.UpstreamRepoProvider).
type HubAdapter struct {
	rt *Runtime
}

// KeyProxyCounts returns assigned key counts keyed by non-empty proxy_id.
func (rt *Runtime) KeyProxyCounts() map[string]int {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	counts := make(map[string]int)
	for _, k := range rt.cfg.Keys {
		if id := strings.TrimSpace(k.ProxyID); id != "" {
			counts[id]++
		}
	}
	return counts
}

// KeyProxyMap returns key_id -> proxy_id for all configured keys.
func (rt *Runtime) KeyProxyMap() map[string]string {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	out := make(map[string]string, len(rt.cfg.Keys))
	for _, k := range rt.cfg.Keys {
		out[k.ID] = strings.TrimSpace(k.ProxyID)
	}
	return out
}

// KeyNameMap returns key_id -> display name for all configured keys.
func (rt *Runtime) KeyNameMap() map[string]string {
	rt.mu.RLock()
	defer rt.mu.RUnlock()
	out := make(map[string]string, len(rt.cfg.Keys))
	for _, k := range rt.cfg.Keys {
		name := strings.TrimSpace(k.Name)
		if name == "" {
			name = k.ID
		}
		out[k.ID] = name
	}
	return out
}

// UpdateKeysProxyBatch atomically updates ProxyID across multiple keys and persists the provider config.
func (rt *Runtime) UpdateKeysProxyBatch(updates map[string]string) error {
	if len(updates) == 0 {
		return nil
	}
	rt.configSyncMu.Lock()
	defer rt.configSyncMu.Unlock()

	rt.mu.Lock()
	next := CloneConfig(rt.cfg)
	changed := false
	for i := range next.Keys {
		if newProxyID, ok := updates[next.Keys[i].ID]; ok {
			trimmed := strings.TrimSpace(newProxyID)
			if next.Keys[i].ProxyID != trimmed {
				next.Keys[i].ProxyID = trimmed
				changed = true
			}
		}
	}
	if !changed {
		rt.mu.Unlock()
		return nil
	}
	next = next.Normalized(rt.spec)
	if err := next.Validate(rt.spec); err != nil {
		rt.mu.Unlock()
		return err
	}
	if rt.opts.OnSave != nil {
		if err := rt.opts.OnSave(CloneConfig(next)); err != nil {
			rt.mu.Unlock()
			return err
		}
	}
	rt.cfg = next
	rt.mu.Unlock()

	rt.pool.UpdateConfig(next)
	return nil
}

// NewHubAdapter wraps rt as a hub.Provider adapter.
func NewHubAdapter(rt *Runtime) *HubAdapter {
	return &HubAdapter{rt: rt}
}

func (a *HubAdapter) Runtime() *Runtime { return a.rt }

func (a *HubAdapter) ID() hub.ProviderID { return hub.ProviderID(a.rt.Spec().ID) }

func (a *HubAdapter) Name() string { return a.rt.Spec().DisplayName }

func (a *HubAdapter) Enabled() bool { return a.rt.Enabled() }

func (a *HubAdapter) MaxBodyBytes() int64 { return a.rt.MaxBodyBytes() }

func (a *HubAdapter) Models(ctx context.Context) ([]hub.ProviderModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	scope, hasScope := scopeFromContext(ctx, a.rt.Spec().ID)
	return a.rt.Models(scope, hasScope), nil
}

func (a *HubAdapter) HandlesModel(ctx context.Context, modelID string) bool {
	scope, hasScope := scopeFromContext(ctx, a.rt.Spec().ID)
	return a.rt.HandlesModel(modelID, scope, hasScope)
}

// HandlesTask forwards non-chat task routing to the runtime.
func (a *HubAdapter) HandlesTask(ctx context.Context, modelID, task string) bool {
	scope, hasScope := scopeFromContext(ctx, a.rt.Spec().ID)
	return a.rt.HandlesTask(modelID, task, scope, hasScope)
}

func (a *HubAdapter) Status(ctx context.Context) hub.ProviderStatus {
	return a.rt.Status(ctx)
}

func (a *HubAdapter) GatewayHandler() http.Handler {
	return a.rt.GatewayHandler()
}

func (a *HubAdapter) AdminHandler(deps hub.AdminDeps) http.Handler {
	return a.rt.AdminHandler(deps)
}

func (a *HubAdapter) Secrets() []string {
	return a.rt.Secrets()
}

func (a *HubAdapter) UpstreamSources(_ context.Context) []hub.UpstreamInfo {
	ov := a.rt.OverviewSnapshot()
	return []hub.UpstreamInfo{
		{
			Provider:    hub.ProviderID(a.rt.Spec().ID),
			Name:        a.rt.Spec().DisplayName + " API Pool",
			Endpoint:    ov.BaseURL,
			Status:      ov.Status,
			Configured:  ov.KeysTotal > 0,
			ActiveCount: ov.KeysActive,
			TotalCount:  ov.KeysTotal,
			Details: map[string]any{
				"enabled":     ov.Enabled,
				"cooldown":    ov.KeysCooldown,
				"auth_error":  ov.KeysAuthError,
				"daily_used":  ov.DailyUsed,
				"daily_limit": ov.DailyLimit,
			},
		},
	}
}

func (a *HubAdapter) Shutdown(ctx context.Context) error {
	return a.rt.Shutdown(ctx)
}

// BuildOpenAIChatPayload encodes ChatRequest into a mutable map[string]any for
// OpenAI-compatible upstream customization without double marshaling boilerplate.
func BuildOpenAIChatPayload(req *ChatRequest) (map[string]any, error) {
	if req == nil {
		return nil, errors.New("request is required")
	}
	raw, err := json.Marshal(req)
	if err != nil {
		return nil, err
	}
	var payload map[string]any
	if err := json.Unmarshal(raw, &payload); err != nil {
		return nil, err
	}
	return payload, nil
}

// SendOpenAIChat dispatches a prepared OpenAI-compatible JSON body, peeks before
// committing 200 OK, and decodes either SSE or JSON response plus rate-limit headers.
type retryAfterMaxCapCtxKey struct{}

func withRetryAfterMaxCap(ctx context.Context, maxCap time.Duration) context.Context {
	if ctx == nil || maxCap <= 0 {
		return ctx
	}
	return context.WithValue(ctx, retryAfterMaxCapCtxKey{}, maxCap)
}

func retryAfterMaxCapFromContext(ctx context.Context) time.Duration {
	if ctx != nil {
		if d, ok := ctx.Value(retryAfterMaxCapCtxKey{}).(time.Duration); ok && d > 0 {
			return d
		}
	}
	return 5 * time.Minute
}

func minPositiveDuration(a, b time.Duration) time.Duration {
	if a <= 0 {
		if b > 0 {
			return b
		}
		return 0
	}
	if b <= 0 {
		return a
	}
	if a < b {
		return a
	}
	return b
}

func (rt *Runtime) retryAfterMaxCap() time.Duration {
	res := rt.currentResilience()
	maxWait := time.Duration(res.RetryAfterMaxSec) * time.Second
	if maxWait <= 0 {
		return 5 * time.Minute
	}
	return maxWait
}

func SendOpenAIChat(
	ctx context.Context,
	client *http.Client,
	endpointURL string,
	headers http.Header,
	body []byte,
	providerID string,
	model string,
	stream bool,
	redactor *security.Redactor,
) (*SendResult, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpointURL, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if stream {
		httpReq.Header.Set("Accept", "text/event-stream")
	} else {
		httpReq.Header.Set("Accept", "application/json")
	}
	for k, vals := range headers {
		for _, v := range vals {
			httpReq.Header.Set(k, v)
		}
	}

	resp, err := DoRequestAndPeek(ctx, client, httpReq, providerID, stream, redactor, retryAfterMaxCapFromContext(ctx))
	if err != nil {
		return nil, err
	}
	rl := ParseRateLimitHeaders(resp.Header, time.Now().UTC())

	if stream {
		return &SendResult{
			StatusCode: resp.StatusCode,
			Headers:    resp.Header.Clone(),
			RateLimit:  rl,
			Stream:     NewOpenAISSEStream(resp.Body, providerID, redactor),
		}, nil
	}

	defer resp.Body.Close()
	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		ce := ClassifyTransportError(err)
		return nil, &UpstreamCallError{
			Classified: ce,
			Sanitized:  sanitizeClassifiedError(ce, http.StatusBadGateway, redactor),
			Cause:      err,
		}
	}
	parsed, err := DecodeOpenAIChatResponse(respBytes, model)
	if err != nil {
		return nil, &UpstreamCallError{
			Classified: ClassifiedError{Class: ErrClassUnavailable, StatusCode: http.StatusBadGateway, Retryable: true, PenalizeKey: true, Message: err.Error()},
			Sanitized:  &SanitizedError{StatusCode: http.StatusBadGateway, Class: ErrClassUnavailable, Message: SanitizeLogText(err.Error(), redactor)},
			Cause:      err,
		}
	}
	return &SendResult{
		StatusCode: resp.StatusCode,
		Headers:    resp.Header.Clone(),
		RateLimit:  rl,
		Response:   parsed,
	}, nil
}

// FetchOpenAIModels fetches a standard OpenAI GET /models list into []ModelEntry.
func FetchOpenAIModels(
	ctx context.Context,
	client *http.Client,
	modelsURL string,
	headers http.Header,
	providerID string,
	redactor *security.Redactor,
	isFree func(item gjson.Result) bool,
) ([]ModelEntry, error) {
	return FetchOpenAIModelsFiltered(ctx, client, modelsURL, headers, providerID, redactor, isFree, nil)
}

// FetchOpenAIModelsFiltered is FetchOpenAIModels with an optional keep predicate.
// Providers whose /models endpoint also lists embeddings, rerankers or audio models
// use it to keep those out of the chat catalog.
func FetchOpenAIModelsFiltered(
	ctx context.Context,
	client *http.Client,
	modelsURL string,
	headers http.Header,
	providerID string,
	redactor *security.Redactor,
	isFree func(item gjson.Result) bool,
	keep func(item gjson.Result) bool,
) ([]ModelEntry, error) {
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, modelsURL, nil)
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Accept", "application/json")
	for k, vals := range headers {
		for _, v := range vals {
			httpReq.Header.Set(k, v)
		}
	}
	resp, err := DoRequestAndPeek(ctx, client, httpReq, providerID, false, redactor, time.Minute)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	data := gjson.GetBytes(raw, "data")
	if !data.IsArray() {
		return nil, errors.New("models response missing data array")
	}
	out := make([]ModelEntry, 0, len(data.Array()))
	for _, item := range data.Array() {
		if keep != nil && !keep(item) {
			continue
		}
		id := strings.TrimSpace(item.Get("id").String())
		if id == "" {
			continue
		}
		name := strings.TrimSpace(item.Get("name").String())
		if name == "" {
			name = id
		}
		cw := int(item.Get("context_window").Int())
		if cw == 0 {
			cw = int(item.Get("context_length").Int())
		}
		mo := int(item.Get("max_output").Int())
		if mo == 0 {
			mo = int(item.Get("max_completion_tokens").Int())
		}
		if cw > 0 && mo >= cw {
			mo = 0
		}
		free := true
		if isFree != nil {
			free = isFree(item)
		}
		out = append(out, ModelEntry{
			ID:            id,
			ProviderID:    providerID,
			Name:          name,
			ContextWindow: cw,
			MaxOutput:     mo,
			Free:          free,
			Source:        "upstream",
		})
	}
	return out, nil
}
