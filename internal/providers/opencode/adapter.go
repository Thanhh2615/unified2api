// Package opencode adapts the embedded OpenCode2API engine to unified2api's hub contracts.
package opencode

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"sync"

	"unified2api/internal/hub"
	"unified2api/internal/providers/opencode/admin"
	opencodeconfig "unified2api/internal/providers/opencode/config"
	"unified2api/internal/providers/opencode/gateway"
	"unified2api/internal/providers/opencode/oauth"
	"unified2api/internal/providers/opencode/telemetry"
	"unified2api/internal/proxyintel"
)

const (
	providerID          hub.ProviderID = "opencode"
	defaultMaxBodyBytes int64          = 32 << 20
	embeddedVersion                    = "v1.5.2"
	embeddedCommit                     = "2e938ef0e3d030ceee7036a4cec8ee44d859d959"
	embeddedForkCommit                 = "389637e2ab2551cb1ce4ace28e44b7dff425a298"
)

var (
	_ hub.Provider               = (*Provider)(nil)
	_ hub.SecretContributor      = (*Provider)(nil)
	_ hub.ExtraGatewayRoutes     = (*Provider)(nil)
	_ hub.UpstreamSourceProvider = (*Provider)(nil)
	_ hub.UpstreamRepoProvider   = (*Provider)(nil)
)

// Provider exposes OpenCode2API gateway, admin, rotation, OAuth, and telemetry capabilities to the Hub.
type Provider struct {
	store         *hub.ConfigStore
	sidecarPrefix string

	mu         sync.Mutex
	ctl        *gateway.RuntimeController
	adminSrv   *admin.Server
	proxyIntel *proxyintel.Store
	cancel     context.CancelFunc
	logFile    *telemetry.LogFile
	monitor    *telemetry.Metrics
	logs       *telemetry.LogBroker
	redactor   *opencodeconfig.Redactor
	level      *slog.LevelVar
	logger     *slog.Logger
	closed     bool
}

// NewProvider initializes the embedded OpenCode engine against store.
// When the provider is disabled with an empty configuration, runtime startup is deferred until configured.
func NewProvider(store *hub.ConfigStore) (*Provider, error) {
	if store == nil {
		return nil, errors.New("config store is required")
	}

	sidecarPrefix := filepath.Join(store.DataDir(), string(providerID), "config.json")
	entry, hasEntry := store.ProviderEntry(providerID)
	cfg, err := decodeProviderConfig(entry.Config)
	if err != nil {
		return nil, err
	}

	logHub := telemetry.LogHub(cfg.Logging.RingSize)
	monitor := telemetry.Monitor()
	redactor := opencodeconfig.SecretRedactor()
	level := &slog.LevelVar{}
	telemetry.SetLogLevel(level, cfg.Logging.Level)
	logFile := telemetry.NewLogFile()
	logger := telemetry.StructuredLogger(level, logHub, redactor, logFile)

	p := &Provider{
		store:         store,
		sidecarPrefix: sidecarPrefix,
		logFile:       logFile,
		monitor:       monitor,
		logs:          logHub,
		redactor:      redactor,
		level:         level,
		logger:        logger,
	}

	shouldStart := hasEntry && (entry.Enabled || hasUpstreamCredentials(cfg))
	if shouldStart {
		if err := p.initControllerLocked(cfg); err != nil {
			_ = logFile.Close()
			return nil, err
		}
	}
	return p, nil
}

func (p *Provider) initControllerLocked(cfg opencodeconfig.Config) error {
	if p.ctl != nil {
		return nil
	}
	cfg.ServerKeys = nil
	cfg.ServerKeyMetadata = nil
	cfg.WebUI.Enabled = false
	cfg.WebUI.Password = ""
	cfg.WebUI.PasswordHash = ""

	opts := gateway.RuntimeOptions{
		SidecarPrefix: p.sidecarPrefix,
		Persist: func(next opencodeconfig.Config) error {
			next.ServerKeys = nil
			next.ServerKeyMetadata = nil
			next.WebUI.Enabled = false
			next.WebUI.Password = ""
			next.WebUI.PasswordHash = ""
			raw, err := json.Marshal(next)
			if err != nil {
				return err
			}
			if err := p.store.SaveProviderConfig(providerID, raw); err != nil {
				return err
			}
			p.store.RefreshRedactor(p.Secrets()...)
			return nil
		},
		Reload: func() (opencodeconfig.Config, error) {
			if _, err := p.store.Reload(); err != nil {
				return opencodeconfig.Config{}, err
			}
			entry, _ := p.store.ProviderEntry(providerID)
			next, err := decodeProviderConfig(entry.Config)
			if err != nil {
				return opencodeconfig.Config{}, err
			}
			return opencodeconfig.NormalizeEmbedded(p.sidecarPrefix, next)
		},
	}

	ctx, cancel := context.WithCancel(context.Background())
	ctl, err := gateway.RuntimeManagerWithOptions(ctx, opts, cfg, p.logger, p.monitor, p.logs, p.redactor, p.level, p.logFile)
	if err != nil {
		cancel()
		return err
	}
	p.cancel = cancel
	p.ctl = ctl
	if p.proxyIntel != nil {
		ctl.SetProxyIntelStore(p.proxyIntel)
	}
	p.adminSrv = admin.New(ctl, p.monitor, p.logs, p.logger)
	return nil
}

// SetProxyIntelStore attaches the shared proxy intelligence store to OpenCode.
func (p *Provider) SetProxyIntelStore(store *proxyintel.Store) {
	if p == nil {
		return
	}
	p.mu.Lock()
	p.proxyIntel = store
	ctl := p.ctl
	p.mu.Unlock()
	if ctl != nil {
		ctl.SetProxyIntelStore(store)
	}
}

func (p *Provider) controller() (*gateway.RuntimeController, *admin.Server) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return nil, nil
	}
	if p.ctl == nil {
		entry, ok := p.store.ProviderEntry(providerID)
		if ok {
			if cfg, err := decodeProviderConfig(entry.Config); err == nil && (entry.Enabled || hasUpstreamCredentials(cfg)) {
				_ = p.initControllerLocked(cfg)
			}
		}
	}
	return p.ctl, p.adminSrv
}

func decodeProviderConfig(raw json.RawMessage) (opencodeconfig.Config, error) {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "{}" || trimmed == "null" {
		return opencodeconfig.DefaultConfig(), nil
	}
	return opencodeconfig.DecodeJSONC(raw)
}

func hasUpstreamCredentials(cfg opencodeconfig.Config) bool {
	return cfg.Anonymous || len(cfg.ZenKeys) > 0 || len(cfg.GoKeys) > 0 || cfg.GoOAuth != nil || cfg.ZenOAuth != nil
}

func (p *Provider) ID() hub.ProviderID { return providerID }

func (p *Provider) Name() string { return "OpenCode2API" }

func (p *Provider) Enabled() bool {
	entry, ok := p.store.ProviderEntry(providerID)
	return ok && entry.Enabled
}

func (p *Provider) MaxBodyBytes() int64 { return defaultMaxBodyBytes }

func (p *Provider) Models(ctx context.Context) ([]hub.ProviderModel, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ctl, _ := p.controller()
	if ctl == nil {
		return nil, nil
	}
	entries := ctl.ListModelsSnapshot(ctx)
	out := make([]hub.ProviderModel, 0, len(entries))
	for _, entry := range entries {
		out = append(out, hub.ProviderModel{
			ID:       entry.ID,
			Name:     entry.ID,
			OwnedBy:  entry.OwnedBy,
			Provider: providerID,
			Raw: map[string]any{
				"native_protocol": entry.NativeProtocol,
			},
		})
	}
	return out, nil
}

func (p *Provider) HandlesModel(ctx context.Context, modelID string) bool {
	ctl, _ := p.controller()
	if ctl == nil {
		return false
	}
	return ctl.HasModel(ctx, modelID)
}

func (p *Provider) Status(ctx context.Context) hub.ProviderStatus {
	enabled := p.Enabled()
	ctl, _ := p.controller()
	modelsCount := 0
	var summary map[string]any

	status := "disabled"
	if ctl != nil {
		res := ctl.Resources()
		modelsCount = len(ctl.ListModelsSnapshot(ctx))
		healthyProxies := 0
		for _, px := range res.Proxies {
			if px.Healthy {
				healthyProxies++
			}
		}
		summary = map[string]any{
			"keys_count":      len(res.Keys),
			"proxies_healthy": healthyProxies,
			"proxies_total":   len(res.Proxies),
			"anonymous":       res.Anonymous,
		}
		if enabled {
			if modelsCount > 0 && (healthyProxies > 0 || (res.Warp != nil && res.Warp.Active > 0)) {
				status = "ok"
			} else if modelsCount > 0 || len(res.Keys) > 0 || res.Anonymous {
				status = "degraded"
			} else {
				status = "error"
			}
		}
	} else if enabled {
		status = "degraded"
	}

	return hub.ProviderStatus{
		ID:           providerID,
		Name:         p.Name(),
		Enabled:      enabled,
		Status:       status,
		ModelsCount:  modelsCount,
		MaxBodyBytes: p.MaxBodyBytes(),
		Capabilities: []string{"openai_chat", "openai_responses", "anthropic_messages", "systemone", "oauth_device_flow"},
		Summary:      summary,
	}
}

func (p *Provider) GatewayHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctl, _ := p.controller()
		if ctl == nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"opencode provider is not configured","type":"service_unavailable_error","code":"provider_unconfigured"}}`))
			return
		}
		callerID := hub.GatewayCallerIDFromRequest(r)
		if callerID == "" {
			callerID = "hub-gateway"
		}
		ctx := gateway.WithAuthenticatedCaller(r.Context(), callerID)
		ctl.TrustedHandler().ServeHTTP(w, r.WithContext(ctx))
	})
}

func (p *Provider) RegisterGatewayRoutes(mux *http.ServeMux) {
	mux.Handle("POST /v1/systemone", p.GatewayHandler())
}

func (p *Provider) AdminHandler(deps hub.AdminDeps) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, adminSrv := p.controller()
		if adminSrv != nil {
			adminSrv.APIHandler(deps).ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/config" && r.Method == http.MethodPut {
			rawBody, err := readConfigPutBody(r)
			if err != nil {
				writeProviderAdminError(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
			cfg, err := decodeProviderConfig(rawBody)
			if err != nil {
				writeProviderAdminError(w, http.StatusBadRequest, "invalid_request", err.Error())
				return
			}
			p.mu.Lock()
			initErr := p.initControllerLocked(cfg)
			ctl := p.ctl
			adm := p.adminSrv
			p.mu.Unlock()
			if initErr != nil {
				writeProviderAdminError(w, http.StatusBadRequest, "configuration_rejected", initErr.Error())
				return
			}
			if ctl == nil || adm == nil {
				writeProviderAdminError(w, http.StatusServiceUnavailable, "provider_unconfigured", "opencode provider is not configured yet")
				return
			}
			normalized := ctl.Config()
			encoded, _ := json.Marshal(normalized)
			_ = p.store.SaveProviderConfig(providerID, encoded)
			capW := newMemoryResponseWriter()
			getReq := r.Clone(r.Context())
			getReq.Method = http.MethodGet
			getReq.Body = nil
			getReq.ContentLength = 0
			adm.APIHandler(deps).ServeHTTP(capW, getReq)
			var cfgView any = map[string]any{}
			if len(capW.buf) > 0 {
				_ = json.Unmarshal(capW.buf, &cfgView)
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			_ = json.NewEncoder(w).Encode(map[string]any{
				"result": map[string]any{"applied": true},
				"config": cfgView,
			})
			return
		}
		writeProviderAdminError(w, http.StatusServiceUnavailable, "provider_unconfigured", "opencode provider is not configured yet")
	})
}

func (p *Provider) Secrets() []string {
	var cfg opencodeconfig.Config
	p.mu.Lock()
	ctl := p.ctl
	p.mu.Unlock()
	if ctl != nil {
		cfg = ctl.Config()
	} else if entry, ok := p.store.ProviderEntry(providerID); ok {
		cfg, _ = decodeProviderConfig(entry.Config)
	}

	var secrets []string
	secrets = append(secrets, cfg.ZenKeys...)
	secrets = append(secrets, cfg.GoKeys...)
	for _, conn := range []*oauth.Connection{cfg.GoOAuth, cfg.ZenOAuth} {
		if conn == nil {
			continue
		}
		if conn.Credential.AccessToken != "" {
			secrets = append(secrets, conn.Credential.AccessToken)
		}
		if conn.Credential.RefreshToken != "" {
			secrets = append(secrets, conn.Credential.RefreshToken)
		}
	}
	allProxies := make([]string, 0, len(cfg.Proxies)+len(cfg.TrashedProxies))
	allProxies = append(allProxies, cfg.Proxies...)
	allProxies = append(allProxies, cfg.TrashedProxies...)
	for _, rawProxy := range allProxies {
		trimmed := strings.TrimSpace(rawProxy)
		if trimmed == "" || strings.HasPrefix(strings.ToLower(trimmed), "direct") {
			continue
		}
		secrets = append(secrets, trimmed)
		clean, _ := opencodeconfig.ParseProxyEntry(trimmed)
		if u, err := url.Parse(clean); err == nil && u.User != nil {
			if u.User.Username() != "" {
				secrets = append(secrets, u.User.Username())
			}
			if pw, ok := u.User.Password(); ok && pw != "" {
				secrets = append(secrets, pw)
			}
		}
	}
	return secrets
}

func (p *Provider) UpstreamSources(ctx context.Context) []hub.UpstreamInfo {
	ctl, _ := p.controller()
	enabled := p.Enabled()
	if ctl == nil {
		return []hub.UpstreamInfo{
			{
				Provider:   providerID,
				Name:       "OpenCode Upstream Tiers",
				Endpoint:   opencodeconfig.DefaultConfig().Upstream.Zen,
				Status:     "disabled",
				Configured: false,
			},
		}
	}

	cfg := ctl.Config()
	res := ctl.Resources()
	healthyProxies := 0
	for _, px := range res.Proxies {
		if px.Healthy {
			healthyProxies++
		}
	}

	keyCount := len(cfg.ZenKeys) + len(cfg.GoKeys)
	if cfg.GoOAuth != nil {
		keyCount++
	}
	if cfg.ZenOAuth != nil {
		keyCount++
	}
	configured := cfg.Anonymous || keyCount > 0

	status := "disabled"
	if enabled {
		if configured && (healthyProxies > 0 || (res.Warp != nil && res.Warp.Active > 0)) {
			status = "ok"
		} else if configured {
			status = "degraded"
		} else {
			status = "error"
		}
	}

	return []hub.UpstreamInfo{
		{
			Provider:    providerID,
			Name:        "OpenCode Upstream Pool",
			Endpoint:    opencodeconfig.RedactURL(cfg.Upstream.Zen),
			Status:      status,
			Configured:  configured,
			ActiveCount: healthyProxies,
			TotalCount:  len(res.Proxies),
			Details: map[string]any{
				"zen_keys":   len(cfg.ZenKeys),
				"go_keys":    len(cfg.GoKeys),
				"anonymous":  cfg.Anonymous,
				"go_oauth":   cfg.GoOAuth != nil,
				"zen_oauth":  cfg.ZenOAuth != nil,
				"models_exp": len(ctl.ListModelsSnapshot(ctx)),
			},
		},
	}
}

func (p *Provider) UpstreamRepo() hub.UpstreamRepoMeta {
	return hub.UpstreamRepoMeta{
		ProviderID:         providerID,
		ProviderName:       p.Name(),
		Repo:               "jasonxu114514/opencode2api",
		RepoURL:            "https://github.com/jasonxu114514/opencode2api",
		ForkRepo:           "Thanhh2615/opencode2api",
		Branch:             "main",
		EmbeddedVersion:    embeddedVersion,
		EmbeddedCommit:     embeddedCommit,
		EmbeddedForkCommit: embeddedForkCommit,
	}
}

func (p *Provider) Shutdown(_ context.Context) error {
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return nil
	}
	p.closed = true
	ctl := p.ctl
	cancel := p.cancel
	logFile := p.logFile
	p.mu.Unlock()

	if ctl != nil {
		ctl.Shutdown()
	}
	if cancel != nil {
		cancel()
	}
	if logFile != nil {
		return logFile.Close()
	}
	return nil
}

func readConfigPutBody(r *http.Request) ([]byte, error) {
	if r.Body == nil {
		return nil, errors.New("request body is required")
	}
	defer r.Body.Close()
	const maxBody = 2 << 20
	data, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxBody {
		return nil, errors.New("request body exceeds 2 MiB")
	}
	return data, nil
}

type memoryResponseWriter struct {
	header http.Header
	status int
	buf    []byte
}

func newMemoryResponseWriter() *memoryResponseWriter {
	return &memoryResponseWriter{header: make(http.Header), status: http.StatusOK}
}

func (m *memoryResponseWriter) Header() http.Header { return m.header }
func (m *memoryResponseWriter) WriteHeader(code int) {
	m.status = code
}
func (m *memoryResponseWriter) Write(p []byte) (int, error) {
	m.buf = append(m.buf, p...)
	return len(p), nil
}

func writeProviderAdminError(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"error": map[string]string{
			"code":    code,
			"message": message,
		},
	})
}
