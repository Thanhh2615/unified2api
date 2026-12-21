// Package claude adapts the embedded Claude2API engine to unified2api's hub contracts.
package claude

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"

	"unified2api/internal/hub"
	"unified2api/internal/providers/claude/adapter"
	claudeconfig "unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/meta"
	"unified2api/internal/providers/claude/middleware"
	"unified2api/internal/providers/claude/repository"
	"unified2api/internal/providers/claude/router"
	"unified2api/internal/providers/claude/service"
)

const (
	providerID          hub.ProviderID = "claude"
	defaultMirrorListen                = "127.0.0.1:8789"
	defaultUCHost                      = "uc.localhost"
	embeddedCommit                     = "34d9122f1265ed904cb9ee787612cf001b8ecc9b"
)

var (
	_ hub.Provider               = (*Provider)(nil)
	_ hub.MirrorProvider         = (*Provider)(nil)
	_ hub.SecretContributor      = (*Provider)(nil)
	_ hub.UpstreamSourceProvider = (*Provider)(nil)
	_ hub.UpstreamRepoProvider   = (*Provider)(nil)
)

// Provider exposes Claude gateway, admin, mirror, and telemetry capabilities to the Hub.
type Provider struct {
	store      *hub.ConfigStore
	apiHandler http.Handler

	mu     sync.Mutex
	cancel context.CancelFunc
	closed bool
}

// NewProvider initializes the embedded Claude engine against store and opens its SQLite DB.
func NewProvider(store *hub.ConfigStore) (*Provider, error) {
	if store == nil {
		return nil, errors.New("config store is required")
	}

	dataDir := filepath.Join(store.DataDir(), "claude")
	dbPath := filepath.Join(dataDir, "app.db")

	settings := defaultSettings()
	if entry, ok := store.ProviderEntry(providerID); ok && len(entry.Config) > 0 {
		var saved router.PersistedSettingsJSON
		if err := json.Unmarshal(entry.Config, &saved); err != nil {
			return nil, err
		}
		applySavedSettings(&settings, saved)
	}

	onSave := func(s claudeconfig.Settings) error {
		raw, err := router.MarshalPersistedSettings(s)
		if err != nil {
			return err
		}
		return store.SaveProviderConfig(providerID, raw)
	}
	claudeconfig.LoadEmbedded(dataDir, dbPath, settings, onSave)

	if err := repository.InitDB(dbPath); err != nil {
		return nil, err
	}

	ctx, cancel := context.WithCancel(context.Background())
	service.StartAccountStatusMonitor(ctx)

	return &Provider{
		store:      store,
		apiHandler: router.NewAPIHandler(),
		cancel:     cancel,
	}, nil
}

func defaultSettings() claudeconfig.Settings {
	return claudeconfig.Settings{
		WebHost:                    "127.0.0.1",
		WebPort:                    8789,
		WebUCHost:                  defaultUCHost,
		StatusCheckIntervalSeconds: 21600,
		RetryCount:                 3,
		ChatDelete:                 true,
		MaxChatHistoryLength:       12000,
	}
}

func applySavedSettings(dst *claudeconfig.Settings, saved router.PersistedSettingsJSON) {
	dst.Proxy = strings.TrimSpace(saved.Proxy)
	if host := strings.TrimSpace(saved.WebHost); host != "" {
		dst.WebHost = host
	}
	if saved.WebPort > 0 {
		dst.WebPort = saved.WebPort
	}
	if uc := strings.TrimSpace(saved.WebUCHost); uc != "" {
		dst.WebUCHost = uc
	}
	if saved.StatusCheckIntervalSeconds >= 21600 {
		dst.StatusCheckIntervalSeconds = saved.StatusCheckIntervalSeconds
	}
	dst.RetryCount = saved.RetryCount
	if dst.RetryCount < 0 {
		dst.RetryCount = 0
	} else if dst.RetryCount > 8 {
		dst.RetryCount = 8
	}
	dst.ChatDelete = saved.ChatDelete
	if saved.MaxChatHistoryLength >= 1000 {
		dst.MaxChatHistoryLength = saved.MaxChatHistoryLength
	}
	dst.RemoveInvalidAccount = saved.RemoveInvalidAccount
	dst.DetailedAPILog = saved.DetailedAPILog
}

func (p *Provider) ID() hub.ProviderID { return providerID }

// SetProxyResolver wires the Hub shared-proxy resolver for per-account Claude proxy overrides.
func (p *Provider) SetProxyResolver(resolver service.ProxyURLResolver) {
	service.SetAccountProxyResolver(resolver)
}

// AccountProxyCounts returns assigned account counts keyed by shared proxy_id.
func (p *Provider) AccountProxyCounts() map[string]int {
	return repository.AccountProxyCounts()
}

// AccountProxyMap returns current email -> proxy_id mapping for all Claude accounts.
func (p *Provider) AccountProxyMap() map[string]string {
	accounts := repository.LoadAccounts()
	out := make(map[string]string, len(accounts))
	for _, a := range accounts {
		out[a.Email] = a.ProxyID
	}
	return out
}

// UpdateAccountsProxyBatch atomically updates proxy_id for multiple Claude accounts.
func (p *Provider) UpdateAccountsProxyBatch(updates map[string]string) error {
	return repository.UpdateAccountsProxyBatch(updates)
}

func (p *Provider) Name() string { return "Claude" }

func (p *Provider) Enabled() bool {
	entry, ok := p.store.ProviderEntry(providerID)
	return ok && entry.Enabled
}

func (p *Provider) MaxBodyBytes() int64 { return adapter.MaxAPIBodyBytes }

func (p *Provider) Models(ctx context.Context) ([]hub.ProviderModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	apiKey := middleware.APIKeyFromHubContext(ctx)
	seen := make(map[string]struct{})
	out := make([]hub.ProviderModel, 0)
	for _, account := range repository.LoadAccounts() {
		if !service.AccountUsable(&account) || !apiKey.AllowsAccount(&account) {
			continue
		}
		for _, model := range service.AccountModels(&account) {
			variants := []struct {
				id       string
				thinking bool
			}{
				{id: model.ID, thinking: false},
			}
			if model.Thinking {
				variants = append(variants, struct {
					id       string
					thinking bool
				}{id: model.ID + "-thinking", thinking: true})
			}
			for _, v := range variants {
				if _, exists := seen[v.id]; exists {
					continue
				}
				seen[v.id] = struct{}{}
				out = append(out, hub.ProviderModel{
					ID:       v.id,
					Name:     model.Name,
					OwnedBy:  "anthropic",
					Provider: providerID,
					Raw: map[string]any{
						"context_window": model.ContextWindow,
						"thinking":       v.thinking,
					},
				})
			}
		}
	}
	return out, nil
}

func (p *Provider) HandlesModel(ctx context.Context, modelID string) bool {
	apiKey := middleware.APIKeyFromHubContext(ctx)
	for _, account := range repository.LoadAccounts() {
		if service.AccountUsable(&account) && apiKey.AllowsAccount(&account) && service.AccountSupportsModel(&account, modelID) {
			return true
		}
	}
	return false
}

func (p *Provider) Status(ctx context.Context) hub.ProviderStatus {
	enabled := p.Enabled()
	accounts := repository.LoadAccounts()
	usable := 0
	for i := range accounts {
		if service.AccountUsable(&accounts[i]) {
			usable++
		}
	}
	models, _ := p.Models(ctx)

	status := "disabled"
	if enabled {
		if usable > 0 {
			status = "ok"
		} else {
			status = "degraded"
		}
	}

	mirrorEnabled := false
	if entry, ok := p.store.ProviderEntry(providerID); ok && entry.Mirror != nil {
		mirrorEnabled = entry.Mirror.Enabled
	}

	return hub.ProviderStatus{
		ID:           providerID,
		Name:         p.Name(),
		Enabled:      enabled,
		Status:       status,
		ModelsCount:  len(models),
		MaxBodyBytes: p.MaxBodyBytes(),
		HasMirror:    true,
		MirrorListen: p.MirrorListenAddr(),
		Capabilities: []string{"openai_chat", "openai_responses", "anthropic_messages", "mirror"},
		Summary: map[string]any{
			"accounts_total":  len(accounts),
			"accounts_active": usable,
			"mirror_enabled":  mirrorEnabled,
		},
	}
}

func (p *Provider) GatewayHandler() http.Handler { return p.apiHandler }

func (p *Provider) AdminHandler(deps hub.AdminDeps) http.Handler {
	return router.NewAdminHandler(deps, p.store)
}

func (p *Provider) MirrorHandler(opts hub.MirrorOptions) (http.Handler, error) {
	return router.NewMirrorHandler(opts), nil
}

func (p *Provider) MirrorListenAddr() string {
	if entry, ok := p.store.ProviderEntry(providerID); ok && entry.Mirror != nil {
		if listen := strings.TrimSpace(entry.Mirror.Listen); listen != "" {
			return listen
		}
	}
	return defaultMirrorListen
}

func (p *Provider) Secrets() []string {
	var secrets []string
	if rawProxy := strings.TrimSpace(claudeconfig.Get().Proxy); rawProxy != "" {
		if u, err := url.Parse(rawProxy); err == nil && u.User != nil {
			secrets = append(secrets, rawProxy, u.User.String())
			if pw, ok := u.User.Password(); ok && pw != "" {
				secrets = append(secrets, pw)
			}
		}
	}
	for _, account := range repository.LoadAccounts() {
		for _, v := range account.Cookies {
			if strings.TrimSpace(v) != "" {
				secrets = append(secrets, v)
			}
		}
	}
	for _, key := range repository.ListAPIKeys() {
		if strings.TrimSpace(key.Key) != "" {
			secrets = append(secrets, key.Key)
		}
	}
	return secrets
}

func (p *Provider) UpstreamSources(_ context.Context) []hub.UpstreamInfo {
	accounts := repository.LoadAccounts()
	active, expired, errored := 0, 0, 0
	for i := range accounts {
		if service.AccountUsable(&accounts[i]) {
			active++
		}
		switch accounts[i].Status {
		case "expired":
			expired++
		case "error":
			errored++
		}
	}

	status := "disabled"
	if p.Enabled() {
		if active > 0 {
			status = "ok"
		} else {
			status = "degraded"
		}
	}

	return []hub.UpstreamInfo{
		{
			Provider:    providerID,
			Name:        "Claude.ai Account Pool",
			Endpoint:    "https://claude.ai",
			Status:      status,
			Configured:  len(accounts) > 0,
			ActiveCount: active,
			TotalCount:  len(accounts),
			Details: map[string]any{
				"expired": expired,
				"error":   errored,
			},
		},
	}
}

func (p *Provider) UpstreamRepo() hub.UpstreamRepoMeta {
	return hub.UpstreamRepoMeta{
		ProviderID:      providerID,
		ProviderName:    "Claude2API",
		Repo:            "basketikun/claude2api",
		RepoURL:         "https://github.com/basketikun/claude2api",
		Branch:          "main",
		EmbeddedVersion: strings.TrimSpace(meta.Version),
		EmbeddedCommit:  embeddedCommit,
		RawVersionURL:   "https://raw.githubusercontent.com/basketikun/claude2api/main/VERSION",
	}
}

func (p *Provider) Shutdown(_ context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	cancel := p.cancel
	p.mu.Unlock()

	if cancel != nil {
		cancel()
	}
	return repository.CloseDB()
}
