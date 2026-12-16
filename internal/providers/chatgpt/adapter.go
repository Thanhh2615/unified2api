// Package chatgpt adapts the embedded text-only ChatGPT Web engine (ported from MIT-licensed
// basketikun/chatgpt2api) to unified2api's hub contracts.
package chatgpt

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"sync"

	"unified2api/internal/hub"
	"unified2api/internal/providers/chatgpt/engine"
)

const (
	providerID      hub.ProviderID = "chatgpt"
	embeddedVersion                = "v2.1.0"
	embeddedCommit                 = "4b99d6435bcad15217e8a4dc5e5764b9aa30b3d7"
)

var (
	_ hub.Provider               = (*Provider)(nil)
	_ hub.SecretContributor      = (*Provider)(nil)
	_ hub.UpstreamSourceProvider = (*Provider)(nil)
	_ hub.UpstreamRepoProvider   = (*Provider)(nil)
)

// Provider exposes ChatGPT text/chat endpoints (/v1/models, /v1/chat/completions,
// /v1/responses, /v1/messages) and admin management to the unified2api Hub.
// Image generation and audio transcription/speech endpoints are intentionally omitted.
type Provider struct {
	store            *hub.ConfigStore
	onSecretsChanged func()
	initCfg          engine.PersistedConfig
	gatewayHandler   http.Handler

	mu     sync.Mutex
	rt     *engine.Runtime
	closed bool
}

// NewProvider initializes the ChatGPT text-only provider. When disabled at startup,
// SQLite opening and background goroutines are deferred until first enable or admin access.
func NewProvider(store *hub.ConfigStore, onSecretsChanged func()) (*Provider, error) {
	if store == nil {
		return nil, errors.New("config store is required")
	}
	entry, hasEntry := store.ProviderEntry(providerID)
	cfg, err := engine.DecodePersistedConfig(entry.Config)
	if err != nil {
		return nil, err
	}

	p := &Provider{
		store:            store,
		onSecretsChanged: onSecretsChanged,
		initCfg:          cfg,
	}
	p.gatewayHandler = p.buildGatewayHandler()

	if hasEntry && entry.Enabled {
		rt, err := p.ensureRuntime(true)
		if err != nil {
			return nil, err
		}
		rt.EnsureStarted()
	}
	return p, nil
}

func (p *Provider) getRuntime() *engine.Runtime {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.rt
}

func (p *Provider) ensureRuntime(startBackground bool) (*engine.Runtime, error) {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil, errors.New("chatgpt provider is shut down")
	}
	if p.rt != nil {
		rt := p.rt
		p.mu.Unlock()
		if startBackground {
			rt.EnsureStarted()
		}
		return rt, nil
	}
	cfg := p.initCfg
	if entry, ok := p.store.ProviderEntry(providerID); ok {
		if decoded, err := engine.DecodePersistedConfig(entry.Config); err == nil {
			cfg = decoded
		}
	}
	rt, err := engine.NewRuntime(engine.RuntimeOptions{
		DataDir:       p.store.DataDir(),
		InitialConfig: cfg,
		OnSave: func(next engine.PersistedConfig) error {
			raw, err := json.Marshal(next)
			if err != nil {
				return err
			}
			return p.store.SaveProviderConfig(providerID, raw)
		},
		OnSecretsChanged: func() {
			if p.onSecretsChanged != nil {
				p.onSecretsChanged()
			}
		},
		IsEnabled: func() bool {
			e, ok := p.store.ProviderEntry(providerID)
			return ok && e.Enabled
		},
	})
	if err != nil {
		p.mu.Unlock()
		return nil, err
	}
	p.rt = rt
	p.mu.Unlock()

	if startBackground {
		rt.EnsureStarted()
	}
	if p.onSecretsChanged != nil {
		p.onSecretsChanged()
	}
	return rt, nil
}

func (p *Provider) ID() hub.ProviderID { return providerID }

func (p *Provider) Name() string { return "ChatGPT" }

func (p *Provider) Enabled() bool {
	entry, ok := p.store.ProviderEntry(providerID)
	enabled := ok && entry.Enabled
	if enabled {
		p.ensureActive()
	}
	return enabled
}

func (p *Provider) ensureActive() {
	_, _ = p.ensureRuntime(true)
}

// AccountProxyCountsByURL returns assigned ChatGPT account counts keyed by unredacted proxy URL.
func (p *Provider) AccountProxyCountsByURL() map[string]int {
	rt := p.getRuntime()
	if rt == nil && p.Enabled() {
		var err error
		rt, err = p.ensureRuntime(false)
		if err != nil {
			rt = nil
		}
	}
	if rt == nil {
		return map[string]int{}
	}
	return rt.AccountProxyCountsByURL(context.Background())
}

// AccountProxyURLMap returns account_id -> bound unredacted proxy URL for all ChatGPT accounts.
func (p *Provider) AccountProxyURLMap() map[string]string {
	rt, err := p.ensureRuntime(p.Enabled())
	if err != nil || rt == nil {
		return map[string]string{}
	}
	return rt.AccountProxyURLMap(context.Background())
}

// AccountLabels returns account_id -> display label for all ChatGPT accounts.
func (p *Provider) AccountLabels() map[string]string {
	rt, err := p.ensureRuntime(p.Enabled())
	if err != nil || rt == nil {
		return map[string]string{}
	}
	return rt.AccountLabels(context.Background())
}

// BindAccountsProxyBatch atomically updates the per-account proxy URL on multiple ChatGPT accounts.
func (p *Provider) BindAccountsProxyBatch(updates map[string]string) error {
	rt, err := p.ensureRuntime(p.Enabled())
	if err != nil || rt == nil {
		if err != nil {
			return err
		}
		return errors.New("chatgpt runtime unavailable")
	}
	return rt.BindAccountsProxyBatch(context.Background(), updates)
}

func (p *Provider) MaxBodyBytes() int64 { return engine.MaxChatRequestBytes }

func scopeFromContext(ctx context.Context) engine.AccountScope {
	scope := engine.AccountScope{PinnedID: hub.GatewayAccountPinFromContext(ctx)}
	rec, ok := hub.GatewayAPIKeyFromContext(ctx)
	if !ok {
		return scope
	}
	if ps, hasScope := rec.ProviderScopes[providerID]; hasScope {
		scope.Mode = ps.Mode
		scope.Accounts = ps.Accounts
		scope.Plans = ps.Plans
	}
	return scope
}

func (p *Provider) Models(ctx context.Context) ([]hub.ProviderModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.Enabled() {
		p.ensureActive()
	}
	scope := scopeFromContext(ctx)
	var entries []engine.ModelInfo
	if rt := p.getRuntime(); rt != nil {
		if p.Enabled() {
			rt.EnsureCatalogLoaded(ctx)
		}
		entries = rt.Models(scope)
	} else {
		mode := scope.Mode
		if scope.PinnedID != "" || (mode != "" && mode != "all") || len(scope.Accounts) > 0 || len(scope.Plans) > 0 {
			return nil, nil
		}
		for _, m := range engine.StaticFallbackModels() {
			if engine.IsModelExposed(m.ID, p.initCfg) {
				entries = append(entries, m)
			}
		}
	}
	out := make([]hub.ProviderModel, 0, len(entries))
	for _, m := range entries {
		raw := map[string]any{
			"category": m.Category,
		}
		if m.ContextWindow > 0 {
			raw["context_window"] = m.ContextWindow
		}
		if len(m.Plans) > 0 {
			raw["plans"] = m.Plans
		}
		out = append(out, hub.ProviderModel{
			ID:       m.ID,
			Name:     m.Name,
			OwnedBy:  "openai",
			Provider: providerID,
			Raw:      raw,
		})
	}
	return out, nil
}

func (p *Provider) HandlesModel(ctx context.Context, modelID string) bool {
	if !p.Enabled() {
		return false
	}
	rt, err := p.ensureRuntime(true)
	if err != nil || rt == nil {
		return false
	}
	return rt.HandlesModel(modelID, scopeFromContext(ctx))
}

func (p *Provider) Status(ctx context.Context) hub.ProviderStatus {
	enabled := p.Enabled()
	var (
		stats   engine.PoolStats
		reqs    int64
		exposed []engine.ModelInfo
	)
	if rt := p.getRuntime(); rt != nil {
		stats, reqs, _, _ = rt.Stats(ctx)
		exposed = rt.Models(engine.AccountScope{})
	} else {
		stats.ByPlan = map[string]int{}
		for _, m := range engine.StaticFallbackModels() {
			if engine.IsModelExposed(m.ID, p.initCfg) {
				exposed = append(exposed, m)
			}
		}
	}

	status := "disabled"
	if enabled {
		if stats.Active > 0 {
			status = "ok"
		} else {
			status = "degraded"
		}
	}

	return hub.ProviderStatus{
		ID:           providerID,
		Name:         p.Name(),
		Enabled:      enabled,
		Status:       status,
		ModelsCount:  len(exposed),
		MaxBodyBytes: p.MaxBodyBytes(),
		Capabilities: []string{"openai_chat", "openai_responses", "anthropic_messages", "oauth"},
		Summary: map[string]any{
			"accounts_total":        stats.Total,
			"accounts_active":       stats.Active,
			"accounts_enabled":      stats.Enabled,
			"accounts_rate_limited": stats.RateLimited,
			"accounts_error":        stats.ErrorCount,
			"plans":                 stats.ByPlan,
			"requests_total":        reqs,
			"models_available":      len(exposed),
		},
	}
}

func (p *Provider) buildGatewayHandler() http.Handler {
	mux := http.NewServeMux()
	withScope := func(fn func(*engine.Runtime, http.ResponseWriter, *http.Request, engine.AccountScope)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			rt, err := p.ensureRuntime(true)
			if err != nil || rt == nil {
				http.Error(w, "chatgpt runtime unavailable", http.StatusServiceUnavailable)
				return
			}
			fn(rt, w, r, scopeFromContext(r.Context()))
		}
	}
	mux.HandleFunc("GET /v1/models", withScope(func(rt *engine.Runtime, w http.ResponseWriter, r *http.Request, s engine.AccountScope) {
		rt.HandleModels(w, r, s)
	}))
	mux.HandleFunc("POST /v1/chat/completions", withScope(func(rt *engine.Runtime, w http.ResponseWriter, r *http.Request, s engine.AccountScope) {
		rt.HandleChatCompletions(w, r, s)
	}))
	mux.HandleFunc("POST /v1/responses", withScope(func(rt *engine.Runtime, w http.ResponseWriter, r *http.Request, s engine.AccountScope) {
		rt.HandleResponses(w, r, s)
	}))
	mux.HandleFunc("POST /v1/messages", withScope(func(rt *engine.Runtime, w http.ResponseWriter, r *http.Request, s engine.AccountScope) {
		rt.HandleAnthropicMessages(w, r, s)
	}))
	return mux
}

func (p *Provider) GatewayHandler() http.Handler {
	return p.gatewayHandler
}

func (p *Provider) AdminHandler(deps hub.AdminDeps) http.Handler {
	cb := engine.AdminCallbacks{
		VerifyPassword:         deps.VerifyPassword,
		RequireReauthForReveal: deps.RequireReauthForReveal,
		RefreshSecrets:         deps.RefreshSecrets,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rt, err := p.ensureRuntime(p.Enabled())
		if err != nil || rt == nil {
			http.Error(w, "chatgpt runtime unavailable", http.StatusServiceUnavailable)
			return
		}
		rt.AdminHandler(cb).ServeHTTP(w, r)
	})
}

func (p *Provider) Secrets() []string {
	if rt := p.getRuntime(); rt != nil {
		return rt.Secrets()
	}
	var out []string
	if p.initCfg.CFClearance != "" {
		out = append(out, p.initCfg.CFClearance)
	}
	if p.initCfg.CFCookies != "" {
		out = append(out, p.initCfg.CFCookies)
	}
	out = append(out, engine.ExtractProxySecrets(p.initCfg.ProxyURL)...)
	return out
}

func (p *Provider) UpstreamSources(ctx context.Context) []hub.UpstreamInfo {
	enabled := p.Enabled()
	var stats engine.PoolStats
	cfg := p.initCfg
	if rt := p.getRuntime(); rt != nil {
		stats, _, _, _ = rt.Stats(ctx)
		cfg = rt.ConfigSnapshot()
	} else {
		stats.ByPlan = map[string]int{}
	}

	status := "disabled"
	if enabled {
		if stats.Active > 0 {
			status = "ok"
		} else {
			status = "degraded"
		}
	}

	return []hub.UpstreamInfo{
		{
			Provider:    providerID,
			Name:        "ChatGPT Web Pool",
			Endpoint:    "https://chatgpt.com/backend-api/f/conversation",
			Status:      status,
			Configured:  stats.Total > 0,
			ActiveCount: stats.Active,
			TotalCount:  stats.Total,
			Details: map[string]any{
				"plans":          stats.ByPlan,
				"clearance_mode": cfg.ClearanceMode,
				"rate_limited":   stats.RateLimited,
			},
		},
	}
}

func (p *Provider) UpstreamRepo() hub.UpstreamRepoMeta {
	return hub.UpstreamRepoMeta{
		ProviderID:      providerID,
		ProviderName:    p.Name(),
		Repo:            "basketikun/chatgpt2api",
		RepoURL:         "https://github.com/basketikun/chatgpt2api",
		Branch:          "main",
		EmbeddedVersion: embeddedVersion,
		EmbeddedCommit:  embeddedCommit,
	}
}

func (p *Provider) Shutdown(ctx context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	rt := p.rt
	p.mu.Unlock()
	if rt != nil {
		return rt.Shutdown(ctx)
	}
	return nil
}
