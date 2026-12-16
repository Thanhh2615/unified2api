// Package cmdcode adapts the embedded Command Code (cmdcode2api) engine to unified2api's hub contracts.
package cmdcode

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"path/filepath"
	"strings"
	"sync"

	"unified2api/internal/hub"
	"unified2api/internal/providers/cmdcode/app"
)

const (
	providerID      hub.ProviderID = "cmdcode"
	embeddedVersion                = app.Version
	embeddedCommit                 = "da1ed1d0e3afcf6b41ddd9e1bc0d1f245d304d02"
)

var (
	_ hub.Provider               = (*Provider)(nil)
	_ hub.SecretContributor      = (*Provider)(nil)
	_ hub.ExtraGatewayRoutes     = (*Provider)(nil)
	_ hub.UpstreamSourceProvider = (*Provider)(nil)
	_ hub.UpstreamRepoProvider   = (*Provider)(nil)
)

// Provider exposes Command Code gateway, multi-protocol bridges, web tools,
// quota/boosted telemetry, OAuth, and admin API to the unified2api Hub.
type Provider struct {
	store            *hub.ConfigStore
	rt               *app.Runtime
	onSecretsChanged func()
	gatewayHandler   http.Handler

	mu     sync.Mutex
	closed bool
}

// NewProvider initializes the embedded Command Code runtime against store.
// When disabled at startup, background catalog and quota loops stay idle until enabled live.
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

func (p *Provider) ID() hub.ProviderID { return providerID }

func (p *Provider) Name() string { return "Command Code" }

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

func (p *Provider) MaxBodyBytes() int64 { return app.MaxChatRequestBytes }

func scopeFromContext(ctx context.Context) (app.AccountScope, string) {
	rec, ok := hub.GatewayAPIKeyFromContext(ctx)
	if !ok {
		return app.AccountScope{}, ""
	}
	var scope app.AccountScope
	if ps, hasScope := rec.ProviderScopes[providerID]; hasScope {
		scope = app.AccountScope{
			Mode:     ps.Mode,
			Accounts: ps.Accounts,
			Plans:    ps.Plans,
		}
	}
	return scope, rec.ID
}

func (p *Provider) Models(ctx context.Context) ([]hub.ProviderModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if p.Enabled() {
		p.ensureActive()
	}
	scope, _ := scopeFromContext(ctx)
	entries := p.rt.Models(scope)
	out := make([]hub.ProviderModel, 0, len(entries))
	for _, m := range entries {
		raw := map[string]any{}
		if m.ContextWindow > 0 {
			raw["context_window"] = m.ContextWindow
		}
		if m.MaxOutputTokens > 0 {
			raw["max_output_tokens"] = m.MaxOutputTokens
		}
		if m.Category != "" {
			raw["category"] = m.Category
		}
		out = append(out, hub.ProviderModel{
			ID:       m.ID,
			Name:     m.Name,
			OwnedBy:  "commandcode",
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

func (p *Provider) Status(ctx context.Context) hub.ProviderStatus {
	enabled := p.Enabled()
	poolStats := p.rt.Pool().DetailedStats()
	qSum := p.rt.QuotaSummaryStats()
	usageSnap := p.rt.UsageSnapshot()
	catalog := p.rt.Catalog().Get()
	exposedModels := p.rt.Models(app.AccountScope{})

	status := "disabled"
	if enabled {
		if poolStats.Active > 0 {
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
		ModelsCount:  len(exposedModels),
		MaxBodyBytes: p.MaxBodyBytes(),
		Capabilities: []string{"openai_chat", "openai_responses", "anthropic_messages", "web_tools", "oauth"},
		Summary: map[string]any{
			"accounts_total":        poolStats.Total,
			"accounts_active":       poolStats.Active,
			"accounts_enabled":      poolStats.Enabled,
			"accounts_rate_limited": poolStats.RateLimited,
			"accounts_paused":       poolStats.Paused,
			"quotas_synced":         qSum.Synced,
			"quotas_exceeded":       qSum.Exceeded,
			"quotas_low_balance":    qSum.LowBalance,
			"requests_total":        usageSnap.TotalRequests,
			"models_loaded":         len(catalog),
			"models_available":      len(exposedModels),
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
	mux.HandleFunc("/v1/web-search", withScope(p.rt.HandleWebSearch))
	mux.HandleFunc("/v1/web-fetch", withScope(p.rt.HandleWebFetch))
	return mux
}

func (p *Provider) GatewayHandler() http.Handler {
	return p.gatewayHandler
}

func (p *Provider) RegisterGatewayRoutes(mux *http.ServeMux) {
	h := p.GatewayHandler()
	mux.Handle("POST /v1/web-search", h)
	mux.Handle("POST /v1/web-fetch", h)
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
	poolStats := p.rt.Pool().DetailedStats()
	qSum := p.rt.QuotaSummaryStats()

	status := "disabled"
	if enabled {
		if poolStats.Active > 0 {
			status = "ok"
		} else {
			status = "degraded"
		}
	}

	return []hub.UpstreamInfo{
		{
			Provider:    providerID,
			Name:        "Command Code API Pool",
			Endpoint:    strings.TrimSpace(p.rt.Config().UpstreamBaseURL()),
			Status:      status,
			Configured:  poolStats.Total > 0,
			ActiveCount: poolStats.Active,
			TotalCount:  poolStats.Total,
			Details: map[string]any{
				"enabled":      poolStats.Enabled,
				"rate_limited": poolStats.RateLimited,
				"paused":       poolStats.Paused,
				"auth_error":   poolStats.AuthError,
				"quotas_sync":  qSum.Synced,
			},
		},
	}
}

func (p *Provider) UpstreamRepo() hub.UpstreamRepoMeta {
	return hub.UpstreamRepoMeta{
		ProviderID:      providerID,
		ProviderName:    p.Name(),
		Repo:            "peach0x33a/cmdcode2api",
		RepoURL:         "https://github.com/peach0x33a/cmdcode2api",
		Branch:          "master",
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
