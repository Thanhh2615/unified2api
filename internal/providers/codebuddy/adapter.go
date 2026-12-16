// Package codebuddy adapts the native CodeBuddy (CN + International) provider runtime
// to unified2api's hub contracts.
package codebuddy

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"sync"

	"unified2api/internal/hub"
	"unified2api/internal/providers/codebuddy/app"
	"unified2api/internal/search"
	"unified2api/internal/webtools"
)

const (
	providerID      hub.ProviderID = "codebuddy"
	embeddedVersion                = "v1.4.3"
	embeddedCommit                 = "2e15ef2b255b80d4f555a043067212ca3803f3c0"
)

var (
	_ hub.Provider               = (*Provider)(nil)
	_ hub.SecretContributor      = (*Provider)(nil)
	_ hub.UpstreamSourceProvider = (*Provider)(nil)
	_ hub.UpstreamRepoProvider   = (*Provider)(nil)
)

// Provider exposes CodeBuddy gateway, multi-protocol bridges, OAuth, quota/check-in,
// and server-side web tools integration to the unified2api Hub.
type Provider struct {
	store            *hub.ConfigStore
	rt               *app.Runtime
	onSecretsChanged func()
	gatewayHandler   http.Handler

	mu     sync.Mutex
	closed bool
}

// NewProvider initializes the native CodeBuddy runtime against store.
func NewProvider(store *hub.ConfigStore, onSecretsChanged func()) (*Provider, error) {
	if store == nil {
		return nil, errors.New("config store is required")
	}

	entry, hasEntry := store.ProviderEntry(providerID)
	cfg, err := app.DecodePersistedConfig(entry.Config)
	if err != nil {
		return nil, err
	}

	dataDir := filepath.Join(store.DataDir(), string(providerID))
	p := &Provider{
		store:            store,
		onSecretsChanged: onSecretsChanged,
	}

	rt, err := app.NewRuntime(app.RuntimeOptions{
		DataDir:       dataDir,
		InitialConfig: cfg,
		OnSave: func(next app.PersistedConfig) error {
			raw, err := json.Marshal(next)
			if err != nil {
				return err
			}
			return store.SaveProviderConfig(providerID, raw)
		},
		OnSecretsChanged: func() {
			if p.onSecretsChanged != nil {
				p.onSecretsChanged()
			}
		},
		IsEnabled: func() bool {
			e, ok := store.ProviderEntry(providerID)
			return ok && e.Enabled
		},
	})
	if err != nil {
		return nil, err
	}
	p.rt = rt
	p.gatewayHandler = p.buildGatewayHandler()

	if hasEntry && entry.Enabled {
		p.rt.EnsureStarted()
	}
	return p, nil
}

// SetWebTools wires Hub's hosted SearchService and webtools.Fetcher into CodeBuddy's
// server-side web_search / web_fetch tool loop without introducing an import cycle.
func (p *Provider) SetWebTools(searchSvc *hub.SearchService, fetcher *webtools.Fetcher) {
	if p == nil || p.rt == nil {
		return
	}
	cb := app.WebToolsCallbacks{}
	if searchSvc != nil {
		cb.SearchEnabled = searchSvc.Enabled
		cb.Search = func(ctx context.Context, req search.Request) ([]search.Result, error) {
			mgr := searchSvc.Manager()
			if mgr == nil {
				return nil, errors.New("no web search backend configured in Hub")
			}
			return mgr.Search(ctx, req)
		}
	}
	if fetcher != nil {
		cb.Fetch = fetcher.Fetch
		cb.FetchWithURLCheck = fetcher.FetchWithCheck
	}
	p.rt.SetWebTools(cb)
}

// SetLogger wires Hub's redacting structured logger into the CodeBuddy runtime so
// warnings and errors are mirrored to process logs in addition to the admin ring buffer.
func (p *Provider) SetLogger(logger *slog.Logger) {
	if p == nil || p.rt == nil {
		return
	}
	p.rt.SetLogger(logger)
}

func (p *Provider) ID() hub.ProviderID { return providerID }

func (p *Provider) Name() string { return "CodeBuddy" }

func (p *Provider) Enabled() bool {
	entry, ok := p.store.ProviderEntry(providerID)
	enabled := ok && entry.Enabled
	if enabled {
		p.ensureActive()
	}
	return enabled
}

func (p *Provider) ensureActive() {
	p.mu.Lock()
	closed := p.closed
	p.mu.Unlock()
	if !closed && p.rt != nil {
		p.rt.EnsureStarted()
	}
}

// AccountProxyCountsByURL returns assigned CodeBuddy account counts keyed by unredacted proxy URL.
func (p *Provider) AccountProxyCountsByURL() map[string]int {
	if p.rt == nil {
		return map[string]int{}
	}
	return p.rt.AccountProxyCountsByURL()
}

// AccountProxyURLMap returns account_id -> bound unredacted proxy URL for all CodeBuddy accounts.
func (p *Provider) AccountProxyURLMap() map[string]string {
	if p.rt == nil {
		return map[string]string{}
	}
	return p.rt.AccountProxyURLMap()
}

// AccountLabels returns account_id -> display label for all CodeBuddy accounts.
func (p *Provider) AccountLabels() map[string]string {
	if p.rt == nil {
		return map[string]string{}
	}
	return p.rt.AccountLabels()
}

// BindAccountsProxyBatch updates per-account proxy URLs atomically across the CodeBuddy pool.
func (p *Provider) BindAccountsProxyBatch(updates map[string]string) error {
	if p.rt == nil {
		return nil
	}
	return p.rt.BindAccountsProxyBatch(updates)
}

func (p *Provider) MaxBodyBytes() int64 { return app.MaxChatRequestBytes }

func scopeFromContext(ctx context.Context) (app.AccountScope, string) {
	scope := app.AccountScope{PinnedID: hub.GatewayAccountPinFromContext(ctx)}
	rec, ok := hub.GatewayAPIKeyFromContext(ctx)
	if !ok {
		return scope, ""
	}
	if ps, hasScope := rec.ProviderScopes[providerID]; hasScope {
		scope.Mode = ps.Mode
		scope.Accounts = ps.Accounts
		scope.Plans = ps.Plans
	}
	return scope, rec.ID
}

func (p *Provider) Models(ctx context.Context) ([]hub.ProviderModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.Enabled() {
		p.ensureActive()
		p.rt.EnsureCatalogLoaded(ctx)
	}
	scope, _ := scopeFromContext(ctx)
	entries := p.rt.Models(scope)
	out := make([]hub.ProviderModel, 0, len(entries))
	for _, m := range entries {
		raw := map[string]any{
			"region":             m.Region,
			"supports_reasoning": m.SupportsReasoning,
			"supports_images":    m.SupportsImages,
			"supports_tools":     m.SupportsTools,
		}
		if m.ContextWindow > 0 {
			raw["context_window"] = m.ContextWindow
		}
		if m.MaxOutputTokens > 0 {
			raw["max_output_tokens"] = m.MaxOutputTokens
		}
		if len(m.SupportedEfforts) > 0 {
			raw["supported_efforts"] = m.SupportedEfforts
		}
		out = append(out, hub.ProviderModel{
			ID:       m.ID,
			Name:     m.Name,
			OwnedBy:  "codebuddy",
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
	scope, _ := scopeFromContext(ctx)
	return p.rt.HandlesModel(modelID, scope)
}

func (p *Provider) Status(_ context.Context) hub.ProviderStatus {
	enabled := p.Enabled()
	stats := p.rt.Pool().DetailedStats()
	reqs, _, _ := p.rt.UsageTotals()
	exposed := p.rt.Models(app.AccountScope{})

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
		Capabilities: []string{"openai_chat", "openai_responses", "anthropic_messages", "web_tools", "oauth"},
		Summary: map[string]any{
			"accounts_total":        stats.Total,
			"accounts_active":       stats.Active,
			"accounts_enabled":      stats.Enabled,
			"accounts_rate_limited": stats.RateLimited,
			"accounts_intl":         stats.IntlCount,
			"accounts_cn":           stats.CNCount,
			"requests_total":        reqs,
			"models_available":      len(exposed),
		},
	}
}

func (p *Provider) buildGatewayHandler() http.Handler {
	mux := http.NewServeMux()
	withScope := func(fn func(http.ResponseWriter, *http.Request, app.AccountScope)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			p.ensureActive()
			scope, keyID := scopeFromContext(r.Context())
			if keyID != "" {
				r = r.WithContext(app.WithClientKeyID(r.Context(), keyID))
			}
			fn(w, r, scope)
		}
	}
	mux.HandleFunc("GET /v1/models", withScope(p.rt.HandleModels))
	mux.HandleFunc("POST /v1/chat/completions", withScope(p.rt.HandleChatCompletions))
	mux.HandleFunc("POST /v1/responses", withScope(p.rt.HandleResponses))
	mux.HandleFunc("POST /v1/messages", withScope(p.rt.HandleAnthropicMessages))
	return mux
}

func (p *Provider) GatewayHandler() http.Handler {
	return p.gatewayHandler
}

func (p *Provider) AdminHandler(deps hub.AdminDeps) http.Handler {
	return p.rt.AdminHandler(app.AdminCallbacks{
		VerifyPassword:         deps.VerifyPassword,
		RequireReauthForReveal: deps.RequireReauthForReveal,
		RefreshSecrets:         deps.RefreshSecrets,
	})
}

func (p *Provider) Secrets() []string {
	if p.rt == nil {
		return nil
	}
	return p.rt.Secrets()
}

func (p *Provider) UpstreamSources(_ context.Context) []hub.UpstreamInfo {
	enabled := p.Enabled()
	stats := p.rt.Pool().DetailedStats()
	cfg := p.rt.ConfigSnapshot()

	status := "disabled"
	if enabled {
		if stats.Active > 0 {
			status = "ok"
		} else {
			status = "degraded"
		}
	}
	endpoint := app.EndpointIntlCLI
	if cfg.DefaultRegion == app.RegionCN {
		endpoint = app.EndpointCNCLI
	}

	return []hub.UpstreamInfo{
		{
			Provider:    providerID,
			Name:        "CodeBuddy Multi-Region Pool",
			Endpoint:    endpoint,
			Status:      status,
			Configured:  stats.Total > 0,
			ActiveCount: stats.Active,
			TotalCount:  stats.Total,
			Details: map[string]any{
				"default_region": cfg.DefaultRegion,
				"intl_accounts":  stats.IntlCount,
				"cn_accounts":    stats.CNCount,
				"rate_limited":   stats.RateLimited,
			},
		},
	}
}

func (p *Provider) UpstreamRepo() hub.UpstreamRepoMeta {
	return hub.UpstreamRepoMeta{
		ProviderID:      providerID,
		ProviderName:    p.Name(),
		Repo:            "orangeboyChen/codebuddy2api",
		RepoURL:         "https://github.com/orangeboyChen/codebuddy2api",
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
	p.mu.Unlock()
	if p.rt != nil {
		return p.rt.Shutdown(ctx)
	}
	return nil
}
