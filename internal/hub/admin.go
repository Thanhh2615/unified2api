package hub

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"maps"
	"mime"
	"net"
	"net/http"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"unified2api/internal/buildinfo"
	"unified2api/internal/compression"
	"unified2api/web"
)

type EffectiveListeners struct {
	GatewayListen string            `json:"gateway_listen"`
	WebUIListen   string            `json:"webui_listen"`
	WebUIEnabled  bool              `json:"webui_enabled"`
	Mirrors       map[string]string `json:"mirrors"`
}

type AdminServerOptions struct {
	Store          *ConfigStore
	Registry       *Registry
	Auth           *AuthManager
	Keys           *KeyStore
	Channel        ReleaseChannel
	Updates        UpdateService
	ReleaseApplier *ReleaseApplier
	Mirror         *MirrorBroker
	Tunnel         *TunnelService
	Pool           PoolAdminBackend
	Compression    *compression.Service
	Gateway        http.Handler
	Logger         *slog.Logger
	Effective      EffectiveListeners
	StartedAt      time.Time
	OnRestart      func()
}

type AdminServer struct {
	store               *ConfigStore
	registry            *Registry
	auth                *AuthManager
	keys                *KeyStore
	channel             ReleaseChannel
	updates             UpdateService
	releaseApplier      *ReleaseApplier
	mirror              *MirrorBroker
	tunnel              *TunnelService
	pool                PoolAdminBackend
	compression         *compression.Service
	poolUpdateMu        sync.Mutex
	poolProbeSem        chan struct{}
	compressionUpdateMu sync.Mutex
	bridge              *BridgeBroker
	localScanner        *LocalKeyScanner
	playground          *PlaygroundHandler
	logger              *slog.Logger
	startedAt           time.Time
	bootID              string
	onRestart           func()
	restarting          atomic.Bool
	effective           EffectiveListeners
	startupMirrors      map[ProviderID]MirrorConfig
	providerAdmins      map[ProviderID]http.Handler
	handler             http.Handler
}

type listenerSummary struct {
	GatewayListen    string `json:"gateway_listen"`
	WebUIListen      string `json:"webui_listen"`
	WebUIEnabled     bool   `json:"webui_enabled"`
	PublicGatewayURL string `json:"public_gateway_url,omitempty"`
	ActiveTunnelURL  string `json:"active_tunnel_url,omitempty"`
}

type sessionResponse struct {
	Authenticated          bool            `json:"authenticated"`
	Username               string          `json:"username"`
	CSRFToken              string          `json:"csrf_token"`
	ExpiresAt              time.Time       `json:"expires_at"`
	Version                string          `json:"version"`
	Channel                string          `json:"channel"`
	RestartSupported       bool            `json:"restart_supported"`
	RequireReauthForReveal bool            `json:"require_reauth_for_reveal"`
	Listeners              listenerSummary `json:"listeners"`
}

type providerSummaryView struct {
	ID           ProviderID     `json:"id"`
	Name         string         `json:"name"`
	Enabled      bool           `json:"enabled"`
	Status       string         `json:"status"`
	ModelsCount  int            `json:"models_count"`
	MaxBodyBytes int64          `json:"max_body_bytes"`
	HasMirror    bool           `json:"has_mirror"`
	MirrorListen string         `json:"mirror_listen,omitempty"`
	MirrorActive bool           `json:"mirror_enabled,omitempty"`
	Capabilities []string       `json:"capabilities,omitempty"`
	Summary      map[string]any `json:"summary,omitempty"`
}

type unifiedModelView struct {
	ID        string   `json:"id"`
	Name      string   `json:"name,omitempty"`
	OwnedBy   string   `json:"owned_by,omitempty"`
	Provider  string   `json:"provider"`
	Providers []string `json:"providers"`
}

type providerSettingsSummary struct {
	ID        string        `json:"id"`
	Name      string        `json:"name"`
	Enabled   bool          `json:"enabled"`
	HasMirror bool          `json:"has_mirror"`
	Mirror    *MirrorConfig `json:"mirror,omitempty"`
}

type hubSettingsView struct {
	GatewayListen          string                    `json:"gateway_listen"`
	WebUIListen            string                    `json:"webui_listen"`
	WebUIEnabled           bool                      `json:"webui_enabled"`
	PublicGatewayURL       string                    `json:"public_gateway_url"`
	DataDir                string                    `json:"data_dir"`
	RequireReauthForReveal bool                      `json:"require_reauth_for_reveal"`
	Routing                RoutingConfig             `json:"routing"`
	Search                 searchSettingsView        `json:"search"`
	Effective              EffectiveListeners        `json:"effective"`
	RestartRequired        bool                      `json:"restart_required"`
	RestartFields          []string                  `json:"restart_fields"`
	PoolSyncWarning        string                    `json:"pool_sync_warning,omitempty"`
	Providers              []providerSettingsSummary `json:"providers"`
}

func (s *AdminServer) writeReauthRateLimited(w http.ResponseWriter) {
	_, retryAfter := s.auth.ReauthRateLimitStatus()
	if retryAfter <= 0 {
		retryAfter = int(reauthWindow / time.Second)
	}
	w.Header().Set("Retry-After", strconv.Itoa(retryAfter))
	writeAuthError(w, http.StatusTooManyRequests, "rate_limited", "Too many failed admin password attempts.")
}

func (s *AdminServer) verifyReauthRequest(w http.ResponseWriter, password string, failStatus int, failCode, failMessage string) bool {
	ok, limited := s.auth.VerifyAdminPasswordChecked(password)
	if limited {
		s.writeReauthRateLimited(w)
		return false
	}
	if !ok {
		writeAuthError(w, failStatus, failCode, failMessage)
		return false
	}
	return true
}

// searchSettingsView exposes search configuration without echoing stored keys.
// The UI only learns whether a vendor key is present and replaces it on demand.
type searchSettingsView struct {
	Enabled      bool     `json:"enabled"`
	Order        []string `json:"order"`
	TimeoutSec   int      `json:"timeout_sec"`
	HasBraveKey  bool     `json:"has_brave_key"`
	HasExaKey    bool     `json:"has_exa_key"`
	HasTavilyKey bool     `json:"has_tavily_key"`
}

type hubOverviewResponse struct {
	Version          string                   `json:"version"`
	Channel          string                   `json:"channel"`
	Status           string                   `json:"status"`
	UptimeSeconds    int64                    `json:"uptime_seconds"`
	RestartSupported bool                     `json:"restart_supported"`
	Listeners        listenerSummary          `json:"listeners"`
	APIKeys          apiKeysSummary           `json:"api_keys"`
	ModelsTotal      int                      `json:"models_total"`
	Providers        []providerSummaryView    `json:"providers"`
	Updates          *UpstreamUpdatesSnapshot `json:"updates,omitempty"`
}

type apiKeysSummary struct {
	Total         int   `json:"total"`
	Enabled       int   `json:"enabled"`
	TotalRequests int64 `json:"total_requests"`
}

func NewAdminServer(opts AdminServerOptions) (*AdminServer, error) {
	if opts.Store == nil {
		return nil, errors.New("config store is required")
	}
	if opts.Registry == nil {
		return nil, errors.New("provider registry is required")
	}
	if opts.Auth == nil {
		return nil, errors.New("auth manager is required")
	}
	if opts.Keys == nil {
		return nil, errors.New("key store is required")
	}
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	channel := opts.Channel
	if channel == "" {
		if _, isRelease := opts.Updates.(*ReleaseUpdateChecker); isRelease {
			channel = ChannelProduction
		} else {
			channel = ChannelDev
		}
	}
	if opts.Updates == nil {
		opts.Updates = NewUpdateService(opts.Registry, channel, ReleaseUpdateOptions{
			Repo:           DefaultReleaseRepo,
			CurrentVersion: buildinfo.Version,
		})
	}
	applier := opts.ReleaseApplier
	if applier == nil && channel == ChannelProduction {
		if rc, ok := opts.Updates.(*ReleaseUpdateChecker); ok {
			applier = NewReleaseApplier(ReleaseApplierOptions{
				Checker: rc,
				DataDir: opts.Store.DataDir(),
			})
		}
	}
	if opts.Mirror == nil {
		opts.Mirror = NewMirrorBroker(opts.Auth.VerifyAdminPassword)
	}
	if opts.Gateway == nil {
		opts.Gateway = NewGatewayRouterWithExtras(opts.Store, opts.Registry, opts.Keys, opts.Logger, GatewayExtras{
			Compression: opts.Compression,
		})
	}
	if opts.StartedAt.IsZero() {
		opts.StartedAt = time.Now()
	}

	snap := opts.Store.Snapshot()
	effective := opts.Effective
	if strings.TrimSpace(effective.GatewayListen) == "" {
		effective.GatewayListen = snap.Hub.GatewayListen
	}
	if strings.TrimSpace(effective.WebUIListen) == "" {
		effective.WebUIListen = snap.Hub.WebUIListen
	}
	if effective.Mirrors == nil {
		effective.Mirrors = make(map[string]string)
	} else {
		effective.Mirrors = maps.Clone(effective.Mirrors)
	}

	startupMirrors := make(map[ProviderID]MirrorConfig)
	for _, mp := range opts.Registry.Mirrors() {
		var m MirrorConfig
		if entry, ok := opts.Store.ProviderEntry(mp.ID()); ok && entry.Mirror != nil {
			m = *entry.Mirror
		} else {
			m = MirrorConfig{Listen: mp.MirrorListenAddr()}
		}
		if strings.TrimSpace(m.Listen) == "" {
			m.Listen = mp.MirrorListenAddr()
		}
		if listen, ok := effective.Mirrors[string(mp.ID())]; ok && listen != "" {
			m.Listen = listen
		}
		m.Listen = strings.TrimSpace(m.Listen)
		startupMirrors[mp.ID()] = m
	}

	s := &AdminServer{
		store:          opts.Store,
		registry:       opts.Registry,
		auth:           opts.Auth,
		keys:           opts.Keys,
		channel:        channel,
		updates:        opts.Updates,
		releaseApplier: applier,
		mirror:         opts.Mirror,
		pool:           opts.Pool,
		poolProbeSem:   make(chan struct{}, 2),
		compression:    opts.Compression,
		bridge:         NewBridgeBroker(opts.Store.DataDir(), nil),
		localScanner:   NewLocalKeyScanner(),
		playground:     NewPlaygroundHandler(opts.Registry, opts.Gateway),
		logger:         opts.Logger,
		startedAt:      opts.StartedAt,
		bootID:         newAdminBootID(),
		onRestart:      opts.OnRestart,
		effective:      effective,
		startupMirrors: startupMirrors,
		providerAdmins: make(map[ProviderID]http.Handler),
	}

	if opts.Tunnel != nil {
		s.tunnel = opts.Tunnel
	} else {
		s.tunnel = NewTunnelService(opts.Store, opts.Keys, effective.GatewayListen, nil, opts.Logger)
	}

	for _, p := range opts.Registry.All() {
		providerID := p.ID()
		id := string(providerID)
		deps := AdminDeps{
			VerifyPassword:         s.auth.VerifyAdminPassword,
			RequireReauthForReveal: s.requireReauthForReveal,
			IssueMirrorTicket: func(target string) (string, error) {
				return s.mirror.IssueTicket(target)
			},
			MirrorLaunchURLs: func(r *http.Request, ticket string) (string, string) {
				return s.mirrorLaunchURLsFor(providerID, r, ticket)
			},
			MirrorListening: func() bool {
				_, active := s.effective.Mirrors[id]
				return active
			},
			RefreshSecrets: func() {
				s.refreshAllSecrets()
			},
		}
		s.providerAdmins[providerID] = http.StripPrefix("/api/providers/"+id, p.AdminHandler(deps))
	}

	s.handler = s.buildHandler()
	return s, nil
}

func (s *AdminServer) Handler() http.Handler { return s.handler }

// WebUIAllowedOrigins expands a WebUI listen address into HTTP origin candidates
// suitable for frame-ancestors CSP policies on embedded mirror listeners.
func WebUIAllowedOrigins(listenAddr string) []string {
	return expandLoopbackOrigins(listenAddr, false)
}

func (s *AdminServer) buildHandler() http.Handler {
	mux := http.NewServeMux()
	withCSRF := func(next http.HandlerFunc) http.Handler {
		return s.auth.RequireAuth(s.auth.RequireCSRF(next))
	}
	withAuth := func(next http.HandlerFunc) http.Handler {
		return s.auth.RequireAuth(next)
	}

	mux.HandleFunc("POST /api/hub/auth/login", s.handleLogin)
	mux.Handle("GET /api/hub/auth/session", withAuth(s.handleSession))
	mux.Handle("POST /api/hub/auth/logout", withCSRF(s.auth.HandleLogout))
	mux.Handle("PUT /api/hub/auth/reveal-policy", withCSRF(s.handlePutRevealPolicy))
	mux.Handle("PUT /api/hub/account", withCSRF(s.handleAccount))
	mux.Handle("GET /api/hub/overview", withAuth(s.handleOverview))
	mux.Handle("GET /api/hub/providers", withAuth(s.handleProviders))
	mux.Handle("GET /api/hub/models", withAuth(s.handleModels))
	mux.Handle("GET /api/hub/settings", withAuth(s.handleGetSettings))
	mux.Handle("PUT /api/hub/settings", withCSRF(s.handlePutSettings))
	mux.Handle("POST /api/hub/config/reload", withCSRF(s.handleReloadConfigWithPool))
	mux.Handle("POST /api/hub/data/export", withCSRF(s.handleDataExport))
	mux.Handle("POST /api/hub/data/import", withCSRF(s.handleDataImport))
	mux.Handle("POST /api/hub/restart", withCSRF(s.handleRestart))
	mux.Handle("GET /api/hub/pool/proxies", withAuth(s.handleGetPoolProxies))
	mux.Handle("PUT /api/hub/pool/proxies", withCSRF(s.handlePutPoolProxies))
	mux.Handle("POST /api/hub/pool/proxies/probe", withCSRF(s.handleProbePoolProxies))
	mux.Handle("POST /api/hub/pool/proxies/reveal", withCSRF(s.handleRevealPoolProxies))
	mux.Handle("POST /api/hub/pool/proxies/assign", withCSRF(s.handleAssignPoolProxies))
	mux.Handle("POST /api/hub/pool/proxies/sync/from-opencode", withCSRF(s.handleSyncPoolProxiesFromOpenCode))
	mux.Handle("POST /api/hub/pool/proxies/sync/to-opencode", withCSRF(s.handleSyncPoolProxiesToOpenCode))
	mux.Handle("GET /api/hub/pool/cooldowns", withAuth(s.handleGetPoolCooldowns))
	mux.Handle("POST /api/hub/pool/cooldowns/clear", withCSRF(s.handleClearPoolCooldowns))
	mux.Handle("GET /api/hub/pool/resilience", withAuth(s.handleGetPoolResilience))
	mux.Handle("PUT /api/hub/pool/resilience", withCSRF(s.handlePutPoolResilience))

	// Context compression settings, combos, Caveman rules, RTK tools, Studio & analytics.
	mux.Handle("GET /api/hub/compression/settings", withAuth(s.handleGetCompressionSettings))
	mux.Handle("PUT /api/hub/compression/settings", withCSRF(s.handlePutCompressionSettings))
	mux.Handle("GET /api/hub/compression/combos", withAuth(s.handleListCompressionCombos))
	mux.Handle("POST /api/hub/compression/combos", withCSRF(s.handleCreateCompressionCombo))
	mux.Handle("PUT /api/hub/compression/combos/{id}", withCSRF(s.handleUpdateCompressionCombo))
	mux.Handle("DELETE /api/hub/compression/combos/{id}", withCSRF(s.handleDeleteCompressionCombo))
	mux.Handle("POST /api/hub/compression/combos/{id}/activate", withCSRF(s.handleActivateCompressionCombo))
	mux.Handle("GET /api/hub/compression/caveman/rules", withAuth(s.handleGetCompressionCavemanRules))
	mux.Handle("GET /api/hub/compression/rtk/filters", withAuth(s.handleGetCompressionRtkFilters))
	mux.Handle("POST /api/hub/compression/rtk/test", withCSRF(s.handlePostCompressionRtkTest))
	mux.Handle("POST /api/hub/compression/rtk/import", withCSRF(s.handlePostCompressionRtkImport))
	mux.Handle("GET /api/hub/compression/rtk/discover", withAuth(s.handleGetCompressionRtkDiscover))
	mux.Handle("GET /api/hub/compression/rtk/learn", withAuth(s.handleGetCompressionRtkLearn))
	mux.Handle("GET /api/hub/compression/rtk/raw-output/{id}", withAuth(s.handleGetCompressionRtkRawOutput))
	mux.Handle("POST /api/hub/compression/preview", withCSRF(s.handlePostCompressionPreview))
	mux.Handle("POST /api/hub/compression/compare", withCSRF(s.handlePostCompressionCompare))
	mux.Handle("GET /api/hub/compression/analytics", withAuth(s.handleGetCompressionAnalytics))
	mux.Handle("GET /api/hub/compression/logs", withAuth(s.handleGetCompressionLogs))
	mux.Handle("DELETE /api/hub/compression/logs", withCSRF(s.handleDeleteCompressionLogs))
	mux.Handle("GET /api/hub/api-keys", withAuth(s.handleListKeys))
	mux.Handle("POST /api/hub/api-keys", withCSRF(s.handleCreateKey))
	mux.Handle("PATCH /api/hub/api-keys/{id}", withCSRF(s.handlePatchKey))
	mux.Handle("DELETE /api/hub/api-keys/{id}", withCSRF(s.handleDeleteKey))
	mux.Handle("POST /api/hub/api-keys/{id}/reveal", withCSRF(s.handleRevealKey))
	mux.Handle("POST /api/hub/playground/inference", withCSRF(s.playground.HandleInference))
	mux.HandleFunc("GET /api/hub/healthz", s.handleAdminHealthz)
	mux.Handle("GET /api/hub/updates", withAuth(s.handleGetUpdates))
	mux.Handle("POST /api/hub/updates/check", withCSRF(s.handleCheckUpdates))
	mux.Handle("POST /api/hub/updates/apply", withCSRF(s.handleApplyUpdate))

	// Gateway publishing: the tunnel controls exist on the WebUI listener only.
	mux.Handle("GET /api/hub/tunnel", withAuth(s.handleGetTunnel))
	mux.Handle("PUT /api/hub/tunnel/config", withCSRF(s.handlePutTunnelConfig))
	mux.Handle("POST /api/hub/tunnel/start", withCSRF(s.handleStartTunnel))
	mux.Handle("POST /api/hub/tunnel/stop", withCSRF(s.handleStopTunnel))

	// Local browser extension bridge & safe local key auto-scan.
	mux.Handle("GET /api/hub/bridge/status", withAuth(s.handleBridgeStatus))
	mux.Handle("POST /api/hub/bridge/pair-code", withCSRF(s.handleBridgeCreatePairCode))
	mux.Handle("POST /api/hub/bridge/disconnect", withCSRF(s.handleBridgeDisconnect))
	mux.Handle("POST /api/hub/bridge/scan-local", withCSRF(s.handleBridgeScanLocal))
	mux.HandleFunc("OPTIONS /api/hub/bridge/health", s.handleBridgePreflight)
	mux.HandleFunc("GET /api/hub/bridge/health", s.handleBridgeHealth)
	mux.HandleFunc("OPTIONS /api/hub/bridge/pair", s.handleBridgePreflight)
	mux.HandleFunc("POST /api/hub/bridge/pair", s.handleBridgePair)
	mux.HandleFunc("OPTIONS /api/hub/bridge/revoke", s.handleBridgePreflight)
	mux.HandleFunc("POST /api/hub/bridge/revoke", s.handleBridgeRevoke)
	mux.HandleFunc("OPTIONS /api/hub/bridge/sync", s.handleBridgePreflight)
	mux.HandleFunc("POST /api/hub/bridge/sync", s.handleBridgeSync)

	mux.Handle("/api/providers/", s.auth.RequireAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			s.auth.RequireCSRF(http.HandlerFunc(s.handleProviderAdmin)).ServeHTTP(w, r)
			return
		}
		s.handleProviderAdmin(w, r)
	})))

	mux.HandleFunc("/api/", func(w http.ResponseWriter, _ *http.Request) {
		writeAuthError(w, http.StatusNotFound, "not_found", "API endpoint not found.")
	})
	mux.HandleFunc("/", s.handleStaticSPA)

	return s.securityHeadersMiddleware(mux)
}

func (s *AdminServer) securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", s.buildCSP(r))
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

func (s *AdminServer) buildCSP(r *http.Request) string {
	frameSrc := s.buildFrameSrc(r)
	return "default-src 'self'; " +
		"style-src 'self'; " +
		"script-src 'self'; " +
		"font-src 'self' data:; " +
		"img-src 'self' data:; " +
		"connect-src 'self'; " +
		"frame-src " + frameSrc + "; " +
		"base-uri 'self'; " +
		"form-action 'self'; " +
		"frame-ancestors 'none'"
}

func (s *AdminServer) buildFrameSrc(r *http.Request) string {
	parts := []string{"'self'"}
	seen := map[string]struct{}{"'self'": {}}
	https := r != nil && requestHTTPS(r)

	addListen := func(listen string) {
		for _, rawOrigin := range expandLoopbackOrigins(listen, https) {
			normalized, ok := sanitizeOrigin(rawOrigin)
			if !ok {
				continue
			}
			if _, dup := seen[normalized]; dup {
				continue
			}
			seen[normalized] = struct{}{}
			parts = append(parts, normalized)
		}
	}

	for _, addr := range s.effective.Mirrors {
		addListen(addr)
	}
	for _, mp := range s.registry.Mirrors() {
		addListen(mp.MirrorListenAddr())
	}
	return strings.Join(parts, " ")
}

func (s *AdminServer) handleLogin(w http.ResponseWriter, r *http.Request) {
	cw := newMemoryWriter()
	s.auth.HandleLogin(cw, r)

	for k, vals := range cw.header {
		dst := w.Header()
		dst[k] = slices.Clone(vals)
	}
	if cw.status != http.StatusOK {
		w.WriteHeader(cw.status)
		_, _ = w.Write(cw.buf.Bytes())
		return
	}

	var base SessionInfo
	if err := json.Unmarshal(cw.buf.Bytes(), &base); err != nil {
		w.WriteHeader(cw.status)
		_, _ = w.Write(cw.buf.Bytes())
		return
	}
	writeAuthJSON(w, http.StatusOK, s.enrichSession(base))
}

func (s *AdminServer) handleSession(w http.ResponseWriter, r *http.Request) {
	session, ok := s.auth.SessionFromRequest(r)
	if !ok {
		writeAuthError(w, http.StatusUnauthorized, "authentication_required", "Admin authentication is required.")
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, s.enrichSession(session))
}

func (s *AdminServer) enrichSession(info SessionInfo) sessionResponse {
	return sessionResponse{
		Authenticated:          true,
		Username:               info.Username,
		CSRFToken:              info.CSRFToken,
		ExpiresAt:              info.ExpiresAt,
		Version:                buildinfo.Version,
		Channel:                string(s.channel),
		RestartSupported:       s.onRestart != nil,
		RequireReauthForReveal: s.requireReauthForReveal(),
		Listeners:              s.buildListenerSummary(),
	}
}

func newAdminBootID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return fmt.Sprintf("boot-%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(raw[:])
}

// buildListenerSummary renders the single listener view shared by login, session
// and overview so the WebUI always sees one consistent gateway origin.
func (s *AdminServer) buildListenerSummary() listenerSummary {
	return listenerSummary{
		GatewayListen:    s.effective.GatewayListen,
		WebUIListen:      s.effective.WebUIListen,
		WebUIEnabled:     s.effective.WebUIEnabled,
		PublicGatewayURL: strings.TrimSpace(s.store.Snapshot().Hub.PublicGatewayURL),
		ActiveTunnelURL:  s.tunnel.ActivePublicURL(),
	}
}

func (s *AdminServer) handleAccount(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read account payload.")
		return
	}
	var input struct {
		CurrentPassword string `json:"current_password"`
		Username        string `json:"username"`
		NewPassword     string `json:"new_password"`
	}
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	if input.CurrentPassword == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Current password is required.")
		return
	}
	newUsername := strings.TrimSpace(input.Username)
	if newUsername == "" && input.NewPassword == "" {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Provide a new username or password.")
		return
	}
	if input.NewPassword != "" && len(input.NewPassword) < 10 {
		writeAuthError(w, http.StatusBadRequest, "weak_password", "New password must contain at least 10 characters.")
		return
	}
	if !s.verifyReauthRequest(w, input.CurrentPassword, http.StatusUnauthorized, "invalid_credentials", "Current password is incorrect.") {
		return
	}

	var updatedUser string
	_, err = s.store.UpdateHub(func(cfg *HubConfig) error {
		if newUsername != "" {
			cfg.Auth.Username = newUsername
		}
		if input.NewPassword != "" {
			cfg.Auth.Password = input.NewPassword
		}
		updatedUser = cfg.Auth.Username
		return nil
	})
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "account_update_failed", err.Error())
		return
	}

	s.auth.InvalidateAll()
	cookie := adminCookie(r, "", time.Unix(1, 0).UTC())
	cookie.MaxAge = -1
	http.SetCookie(w, cookie)
	writeAuthJSON(w, http.StatusOK, map[string]any{
		"updated":  true,
		"username": updatedUser,
	})
}

func (s *AdminServer) handleStaticSPA(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	cleanPath := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if cleanPath == "" || cleanPath == "." {
		cleanPath = "index.html"
	}
	if cleanPath == ".gitkeep" || strings.HasPrefix(cleanPath, "api/") {
		http.NotFound(w, r)
		return
	}

	if data, err := fs.ReadFile(web.Assets, cleanPath); err == nil {
		writeEmbeddedAsset(w, r, cleanPath, data)
		return
	}
	if strings.HasPrefix(cleanPath, "assets/") || strings.HasPrefix(cleanPath, "fonts/") {
		http.NotFound(w, r)
		return
	}

	indexData, err := fs.ReadFile(web.Assets, "index.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	writeEmbeddedAsset(w, r, "index.html", indexData)
}

func writeEmbeddedAsset(w http.ResponseWriter, r *http.Request, assetPath string, data []byte) {
	ext := strings.ToLower(filepath.Ext(assetPath))
	ct := mime.TypeByExtension(ext)
	switch ext {
	case ".html":
		ct = "text/html; charset=utf-8"
	case ".js", ".mjs":
		ct = "application/javascript; charset=utf-8"
	case ".css":
		ct = "text/css; charset=utf-8"
	case ".svg":
		ct = "image/svg+xml"
	case ".woff2":
		ct = "font/woff2"
	case ".json":
		ct = "application/json; charset=utf-8"
	}
	if ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	if strings.HasPrefix(assetPath, "assets/") || strings.HasPrefix(assetPath, "fonts/") {
		w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func expandLoopbackOrigins(listenAddr string, https bool) []string {
	host, port, err := net.SplitHostPort(strings.TrimSpace(listenAddr))
	if err != nil || port == "" {
		return nil
	}
	scheme := "http"
	if https {
		scheme = "https"
	}
	if host == "" || host == "0.0.0.0" || host == "::" || host == "127.0.0.1" || strings.EqualFold(host, "localhost") {
		return []string{
			scheme + "://127.0.0.1:" + port,
			scheme + "://localhost:" + port,
		}
	}
	return []string{scheme + "://" + net.JoinHostPort(host, port)}
}
