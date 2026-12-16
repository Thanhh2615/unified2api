// Package gemini embeds zexadev/gemini-web2api-go (MIT, v4.35.0) as a unified2api
// provider named "Gemini". It replaces the previous Google AI Studio (API key)
// integration: the upstream engine signs into gemini.google.com with a cookie
// pool and speaks the web protocol, the Hub owns authentication and routing.
package gemini

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"unified2api/internal/hub"
	"unified2api/internal/providers/gemini/engine"
	"unified2api/internal/proxyintel"
)

const (
	providerID hub.ProviderID = "gemini"

	// Upstream identity is pinned verbatim: the Hub update checker compares these
	// values against zexadev/gemini-web2api-go releases and main-branch commits.
	upstreamRepo   = "zexadev/gemini-web2api-go"
	upstreamRepoUL = "https://github.com/zexadev/gemini-web2api-go"
	upstreamBranch = "main"
	embeddedCommit = "325faba1732658d86664843c525b43b1d0677639"

	// maxBodyBytes is much larger than the free-tier providers' 8 MiB because
	// vision and file inputs travel inline as base64 data URLs.
	maxBodyBytes int64 = 64 << 20
)

var (
	_ hub.Provider               = (*Provider)(nil)
	_ hub.MirrorProvider         = (*Provider)(nil)
	_ hub.SecretContributor      = (*Provider)(nil)
	_ hub.ExtraGatewayRoutes     = (*Provider)(nil)
	_ hub.UpstreamSourceProvider = (*Provider)(nil)
	_ hub.UpstreamRepoProvider   = (*Provider)(nil)
)

// Provider adapts the embedded Gemini engine to unified2api's Hub contracts.
type Provider struct {
	store            *hub.ConfigStore
	onSecretsChanged func()

	mu       sync.Mutex
	eng      *engine.Engine
	closed   bool
	gateway  http.Handler
	admin    http.Handler
	bridges  *anthropicBridge
	lastBoot error
}

// NewProvider builds the Gemini provider.
//
// The engine itself starts lazily, on the first call that needs it while the
// provider is enabled. That keeps start-up cheap when the provider is disabled
// and, more importantly, never mistakes the legacy AI Studio config for engine
// state: only ProviderEntry("gemini").Enabled is read, the old
// {"keys": [...]} payload in data/config.json is never parsed, so an existing
// deployment boots cleanly and its real accounts live in data/gemini/gemini.db.
func NewProvider(store *hub.ConfigStore, onSecretsChanged func()) (*Provider, error) {
	if store == nil {
		return nil, errors.New("gemini: config store is required")
	}
	p := &Provider{
		store:            store,
		onSecretsChanged: onSecretsChanged,
	}
	p.bridges = newAnthropicBridge(p.gatewayHandler)
	p.gateway = p.gatewayHandler()
	p.admin = p.buildAdminHandler()
	return p, nil
}

// SetProxyIntelStore wires the shared proxy intelligence store into Gemini's embedded engine.
func (p *Provider) SetProxyIntelStore(store *proxyintel.Store) {
	if p == nil {
		return
	}
	engine.SetProxyIntelStore(store)
}

func (p *Provider) ID() hub.ProviderID { return providerID }

// Name is strictly "Gemini": it is the label shown in the sidebar, the overview
// cards, the extension popup and UpstreamRepoMeta.ProviderName.
func (p *Provider) Name() string { return "Gemini" }

// Enabled reports the Hub toggle and makes sure the engine is running while it is
// on, so a provider enabled from the WebUI starts without a restart.
func (p *Provider) Enabled() bool {
	entry, ok := p.store.ProviderEntry(providerID)
	enabled := ok && entry.Enabled
	if enabled {
		_ = p.ensureStarted()
	}
	return enabled
}

// ensureStarted boots the embedded engine once. A boot failure is reported to the
// caller and retried on the next call rather than cached forever, because the
// usual causes (data directory permissions, a locked SQLite file) are fixed while
// the process keeps running.
func (p *Provider) ensureStarted() error {
	p.mu.Lock()
	defer p.mu.Unlock()

	if p.closed {
		return errors.New("gemini: provider is shut down")
	}
	if p.store == nil {
		return errors.New("gemini: config store is unavailable")
	}
	if p.eng != nil {
		return nil
	}
	if engine.Running() {
		// The engine is a process-wide singleton bound to package globals; a second
		// StartEmbedded would refuse. Adopt the running instance without booting
		// anything here, so a disabled provider keeps its hands off the database.
		if cur := engine.Current(); cur != nil {
			p.eng = cur
			p.lastBoot = nil
			return nil
		}
	}
	eng, err := engine.StartEmbedded(engine.EmbeddedOptions{
		DataDir:  p.store.DataDir(),
		OnMutate: p.refreshSecrets,
	})
	if err != nil {
		p.lastBoot = err
		return fmt.Errorf("gemini: start embedded engine: %w", err)
	}
	p.lastBoot = nil
	p.eng = eng
	return nil
}

// refreshSecrets rebuilds the Hub redactor after a cookie/proxy/config write.
func (p *Provider) refreshSecrets() {
	if p.onSecretsChanged == nil {
		return
	}
	func() {
		defer func() { _ = recover() }()
		p.onSecretsChanged()
	}()
}

// engineOrNil returns the started engine without booting it.
func (p *Provider) engineOrNil() *engine.Engine {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.eng
}

// activeEngine returns the started engine, booting it if needed.
func (p *Provider) activeEngine() *engine.Engine {
	if err := p.ensureStarted(); err != nil {
		return nil
	}
	return p.engineOrNil()
}

// EnsureProxyByURL idempotently bridges a Hub shared proxy URL into Gemini's SQLite proxy pool.
func (p *Provider) EnsureProxyByURL(name, rawURL string, enabled bool) (int64, error) {
	eng := p.activeEngine()
	if eng == nil {
		return 0, errors.New("gemini engine is not available")
	}
	return eng.EnsureProxyByURL(name, rawURL, enabled)
}

// BindAccountsProxyBatch atomically updates proxy_id on multiple Gemini cookie accounts.
func (p *Provider) BindAccountsProxyBatch(updates map[int64]int64) error {
	eng := p.activeEngine()
	if eng == nil {
		return errors.New("gemini engine is not available")
	}
	return eng.BindAccountsProxyBatch(updates)
}

// AccountProxyCountsByURL returns assigned Gemini account counts keyed by unredacted proxy URL.
func (p *Provider) AccountProxyCountsByURL() map[string]int {
	eng := p.engineOrNil()
	if eng == nil && p.Enabled() {
		eng = p.activeEngine()
	}
	if eng == nil {
		return map[string]int{}
	}
	return eng.AccountProxyCountsByURL()
}

// AccountProxyURLMap returns account_id -> bound unredacted proxy URL for all Gemini accounts.
func (p *Provider) AccountProxyURLMap() map[int64]string {
	eng := p.activeEngine()
	if eng == nil {
		return map[int64]string{}
	}
	return eng.AccountProxyURLMap()
}

// AccountLabels returns account_id -> display label for all Gemini accounts.
func (p *Provider) AccountLabels() map[int64]string {
	eng := p.activeEngine()
	if eng == nil {
		return map[int64]string{}
	}
	return eng.AccountLabels()
}

// HasProxies reports whether Gemini's SQLite proxy pool currently has at least one proxy.
func (p *Provider) HasProxies() bool {
	eng := p.engineOrNil()
	if eng == nil && p.Enabled() {
		eng = p.activeEngine()
	}
	if eng == nil {
		return false
	}
	return eng.ProxyCount() > 0
}

func (p *Provider) MaxBodyBytes() int64 { return maxBodyBytes }

func (p *Provider) Models(ctx context.Context) ([]hub.ProviderModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !p.Enabled() {
		return nil, nil
	}
	eng := p.activeEngine()
	if eng == nil {
		return nil, nil
	}
	infos := eng.Models()
	out := make([]hub.ProviderModel, 0, len(infos))
	for _, m := range infos {
		raw := map[string]any{
			"capability":  m.Capability,
			"needs_login": m.NeedsLogin,
		}
		if m.Description != "" {
			raw["description"] = m.Description
		}
		out = append(out, hub.ProviderModel{
			ID:       m.ID,
			Name:     m.Name,
			OwnedBy:  "google",
			Provider: providerID,
			Raw:      raw,
		})
	}
	return out, nil
}

func (p *Provider) HandlesModel(ctx context.Context, modelID string) bool {
	if err := ctx.Err(); err != nil {
		return false
	}
	if !p.Enabled() {
		return false
	}
	eng := p.activeEngine()
	if eng == nil {
		return false
	}
	return eng.HandlesModel(modelID)
}

func (p *Provider) Status(ctx context.Context) hub.ProviderStatus {
	if err := ctx.Err(); err != nil {
		return hub.ProviderStatus{ID: providerID, Name: p.Name(), Status: "error", ModelsCount: 0}
	}
	enabled := p.Enabled()
	status := "disabled"
	summary := map[string]any{}

	var modelsCount int
	var total, enabledAccounts, healthy, dead, proxies int
	var requests24h int64
	var successRate float64
	var proxiesTotal, proxiesHealthy int
	eng := p.engineOrNil()
	if enabled {
		eng = p.activeEngine()
	}
	if eng != nil {
		modelsCount = len(eng.Models())
		total, enabledAccounts, healthy, dead = eng.AccountStats()
		proxiesTotal, proxiesHealthy = eng.ProxyStats()
		proxies = proxiesTotal
		requests24h, successRate = eng.Stats24h()
		summary["db_path"] = eng.DataPath()
	}
	if enabled {
		switch {
		case healthy > 0:
			status = "ok"
		default:
			// No cookie pool (or only failing accounts): the anonymous tier still
			// works, so this is degraded rather than error, but paid and media
			// models stay unavailable.
			status = "degraded"
		}
	}
	summary["accounts_total"] = total
	summary["accounts_enabled"] = enabledAccounts
	summary["accounts_healthy"] = healthy
	summary["accounts_dead"] = dead
	summary["proxies"] = proxies
	summary["proxies_total"] = proxiesTotal
	summary["proxies_healthy"] = proxiesHealthy
	summary["requests_24h"] = requests24h
	summary["success_rate"] = successRate
	summary["models_available"] = modelsCount
	summary["anonymous_ready"] = total == 0
	if p.lastBoot != nil {
		summary["last_boot_error"] = p.lastBoot.Error()
	}

	mirrorCfg := p.mirrorConfig()
	summary["mirror_enabled"] = mirrorCfg.Enabled

	return hub.ProviderStatus{
		ID:           providerID,
		Name:         p.Name(),
		Enabled:      enabled,
		Status:       status,
		ModelsCount:  modelsCount,
		MaxBodyBytes: p.MaxBodyBytes(),
		HasMirror:    true,
		MirrorListen: p.MirrorListenAddr(),
		Capabilities: []string{
			"openai_chat",
			"openai_responses",
			"anthropic_messages",
			"google_genai",
			"video",
			"mcp",
			"image_generation",
			"cookie_pool",
			"mirror",
		},
		Summary: summary,
	}
}

// gatewayHandler forwards to the embedded engine. It also terminates
// POST /v1/messages with the Anthropic bridge, which the engine does not speak.
func (p *Provider) gatewayHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		eng := p.activeEngine()
		if eng == nil {
			writeGeminiGatewayError(w, r.URL.Path, http.StatusServiceUnavailable,
				"gemini engine is not available; enable the provider and check the data directory")
			return
		}
		if isAnthropicMessagesPath(r.URL.Path) {
			p.bridges.serve(w, r, eng)
			return
		}
		eng.GatewayHandler().ServeHTTP(w, r)
	})
}

func (p *Provider) GatewayHandler() http.Handler { return p.gateway }

// RegisterGatewayRoutes mounts the non-standard gateway paths.
//
// /v1/models/ carries the trailing slash on purpose: the Hub answers the exact
// GET /v1/models by aggregating every provider, so registering "/v1/models" here
// would shadow it. The subtree pattern keeps Google GenAI 3.x action routes
// (/v1/models/{model}:generateContent) working.
func (p *Provider) RegisterGatewayRoutes(mux *http.ServeMux) {
	h := p.GatewayHandler()
	for _, pattern := range []string{
		"/v1beta/models",
		"/v1beta/models/",
		"/v1/models/",
		"/v1/videos",
		"/v1/videos/",
		"/mcp",
	} {
		mux.Handle(pattern, h)
	}
}

// buildAdminHandler forwards provider-relative admin paths to the engine, which
// rewrites them onto upstream's /admin/api/* routes.
func (p *Provider) buildAdminHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		eng := p.activeEngine()
		if eng == nil {
			writeGeminiGatewayError(w, r.URL.Path, http.StatusServiceUnavailable,
				"gemini engine is not available; enable the provider and check the data directory")
			return
		}
		eng.AdminHandler().ServeHTTP(w, r)
	})
}

func (p *Provider) AdminHandler(deps hub.AdminDeps) http.Handler {
	poolHandler := p.handleAdminMirrorPool(deps)
	launchHandler := p.handleAdminMirrorLaunch(deps)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/mirror/pool":
			poolHandler(w, r)
			return
		case "/mirror/launch":
			launchHandler(w, r)
			return
		case "/config":
			eng := p.activeEngine()
			if eng == nil {
				writeGeminiGatewayError(w, r.URL.Path, http.StatusServiceUnavailable,
					"gemini engine is not available; enable the provider and check the data directory")
				return
			}
			p.handleAdminConfigWithMirror(w, r, eng)
			return
		default:
			p.admin.ServeHTTP(w, r)
		}
	})
}

func (p *Provider) Secrets() []string {
	eng := p.engineOrNil()
	if eng == nil {
		return nil
	}
	return eng.Secrets()
}

func (p *Provider) UpstreamSources(_ context.Context) []hub.UpstreamInfo {
	enabled := p.Enabled()
	status := "disabled"
	total, enabledAccounts, healthy, dead, proxies := 0, 0, 0, 0, 0
	eng := p.engineOrNil()
	if enabled {
		eng = p.activeEngine()
	}
	if eng != nil {
		total, enabledAccounts, healthy, dead = eng.AccountStats()
		proxies = eng.ProxyCount()
	}
	if enabled {
		if healthy > 0 {
			status = "ok"
		} else {
			status = "degraded"
		}
	}
	return []hub.UpstreamInfo{{
		Provider:    providerID,
		Name:        p.Name(),
		Endpoint:    "https://gemini.google.com",
		Status:      status,
		Configured:  total > 0,
		ActiveCount: healthy,
		TotalCount:  total,
		Details: map[string]any{
			"enabled_accounts": enabledAccounts,
			"dead_accounts":    dead,
			"proxies":          proxies,
			"anonymous":        total == 0,
		},
	}}
}

// UpstreamRepo feeds the Hub "Check for updates" dialog.
func (p *Provider) UpstreamRepo() hub.UpstreamRepoMeta {
	return hub.UpstreamRepoMeta{
		ProviderID:      providerID,
		ProviderName:    p.Name(),
		Repo:            upstreamRepo,
		RepoURL:         upstreamRepoUL,
		Branch:          upstreamBranch,
		EmbeddedVersion: engine.Version,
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
	eng := p.eng
	p.mu.Unlock()
	if eng != nil {
		return eng.Shutdown(ctx)
	}
	return nil
}

func isAnthropicMessagesPath(path string) bool {
	return path == "/v1/messages" || strings.HasSuffix(path, "/v1/messages")
}

// writeGeminiGatewayError emits an Anthropic-shaped error for /v1/messages and an
// OpenAI-shaped one everywhere else, matching the Hub's convention.
func writeGeminiGatewayError(w http.ResponseWriter, path string, status int, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if isAnthropicMessagesPath(path) {
		fmt.Fprintf(w, `{"type":"error","error":{"type":"api_error","message":%q}}`, message)
		return
	}
	fmt.Fprintf(w, `{"error":{"message":%q,"type":"api_error","code":"gemini_unavailable"}}`, message)
}
