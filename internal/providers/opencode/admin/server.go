// Package admin serves configuration, authentication, diagnostics, and the WebUI.
package admin

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"unified2api/internal/buildinfo"
	"unified2api/internal/hub"
	"unified2api/internal/providers/opencode/config"
	"unified2api/internal/providers/opencode/gateway"
	"unified2api/internal/providers/opencode/httpx"
	"unified2api/internal/providers/opencode/oauth"
	"unified2api/internal/providers/opencode/telemetry"
	"unified2api/internal/proxyintel"
)

// Server serves the management API and the embedded WebUI. All mutable state
// here is guarded by mu; quotaCache has its own quotaMu because a quota
// refresh holds it across network calls.
type Server struct {
	manager                *gateway.RuntimeController
	monitor                *telemetry.Metrics
	logs                   *telemetry.LogBroker
	logger                 *slog.Logger
	mu                     sync.Mutex
	embedded               bool
	verifyPassword         func(string) bool
	requireReauthForReveal func() bool
	sessions               map[string]adminSession
	attempts               map[string]loginWindow
	loginChecks            int
	debugAttempts          map[string]loginWindow
	lastInference          *DebugInferenceResult
	quotaMu                sync.Mutex
	quotaCache             map[string]quotaCacheEntry
	oauthMu                sync.Mutex
	oauth                  map[oauthKey]*oauthAttempt
	oauthClient            *oauth.Client
	proxyChecks            chan struct{}
}

// New returns a Server for manager, reporting to monitor and logs.
func New(manager *gateway.RuntimeController, monitor *telemetry.Metrics, logs *telemetry.LogBroker, logger *slog.Logger) *Server {
	return &Server{
		manager: manager, monitor: monitor, logs: logs, logger: logger, sessions: make(map[string]adminSession),
		attempts: make(map[string]loginWindow), debugAttempts: make(map[string]loginWindow),
		oauth: make(map[oauthKey]*oauthAttempt), oauthClient: oauth.NewClient(nil),
		proxyChecks: make(chan struct{}, 8),
	}
}

// Handler returns the management routes: the API under /api/ and the embedded
// WebUI for anything else. Every API route except login requires a session,
// and every mutating one also requires a CSRF token. Unknown /api/ paths
// answer 404 as JSON, and a path that is not an embedded asset falls back to
// index.html so the single-page app can route it.
func (a *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/auth/login", a.handleLogin)
	mux.Handle("GET /api/auth/session", a.authenticate(http.HandlerFunc(a.handleSession)))
	mux.Handle("POST /api/auth/logout", a.authenticate(a.csrf(http.HandlerFunc(a.handleLogout))))
	mux.Handle("PUT /api/account", a.authenticate(a.csrf(http.HandlerFunc(a.handleAccount))))
	mux.Handle("GET /api/api-keys", a.authenticate(http.HandlerFunc(a.handleListAPIKeys)))
	mux.Handle("POST /api/api-keys", a.authenticate(a.csrf(http.HandlerFunc(a.handleCreateAPIKey))))
	mux.Handle("PATCH /api/api-keys/{id}", a.authenticate(a.csrf(http.HandlerFunc(a.handleUpdateAPIKey))))
	mux.Handle("DELETE /api/api-keys/{id}", a.authenticate(a.csrf(http.HandlerFunc(a.handleDeleteAPIKey))))
	a.registerProviderRoutes(mux, "/api", a.authenticate, func(next http.Handler) http.Handler {
		return a.authenticate(a.csrf(next))
	})
	mux.Handle("/", a.staticHandler())
	return a.securityHeaders(telemetry.Recover(a.logger, mux))
}

// APIHandler mounts OpenCode's provider management routes stripped of any
// /api/providers/opencode prefix for unified Hub control-plane routing. Auth,
// CSRF, and CSP headers are enforced upstream by Hub AdminServer.
func (a *Server) APIHandler(deps hub.AdminDeps) http.Handler {
	a.mu.Lock()
	a.embedded = true
	a.verifyPassword = deps.VerifyPassword
	a.requireReauthForReveal = deps.RequireReauthForReveal
	a.mu.Unlock()

	passthrough := func(next http.Handler) http.Handler { return next }
	mux := http.NewServeMux()
	a.registerProviderRoutes(mux, "", passthrough, passthrough)
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		writeAdminError(w, http.StatusNotFound, "not_found", "management endpoint not found")
	})
	return telemetry.Recover(a.logger, mux)
}

func (a *Server) registerProviderRoutes(mux *http.ServeMux, prefix string, wrapAuth, wrapCSRF func(http.Handler) http.Handler) {
	mux.Handle("GET "+prefix+"/config", wrapAuth(http.HandlerFunc(a.handleGetConfig)))
	mux.Handle("PUT "+prefix+"/config", wrapCSRF(http.HandlerFunc(a.handlePutConfig)))
	mux.Handle("POST "+prefix+"/config/reload", wrapCSRF(http.HandlerFunc(a.handleReload)))
	mux.Handle("POST "+prefix+"/config/reveal", wrapCSRF(http.HandlerFunc(a.handleReveal)))
	mux.Handle("POST "+prefix+"/proxies/check", wrapCSRF(http.HandlerFunc(a.handleCheckProxy)))
	mux.Handle("GET "+prefix+"/proxies/blacklist", wrapAuth(http.HandlerFunc(a.handleGetProxyBlacklist)))
	mux.Handle("DELETE "+prefix+"/proxies/blacklist", wrapCSRF(http.HandlerFunc(a.handleDeleteProxyBlacklist)))
	mux.Handle("GET "+prefix+"/monitor", wrapAuth(http.HandlerFunc(a.handleMonitor)))
	mux.Handle("GET "+prefix+"/debug/models", wrapAuth(http.HandlerFunc(a.handleDebugModels)))
	mux.Handle("GET "+prefix+"/models/availability", wrapAuth(http.HandlerFunc(a.handleAvailability)))
	mux.Handle("POST "+prefix+"/models/restore", wrapCSRF(http.HandlerFunc(a.handleRestoreModel)))
	mux.Handle("POST "+prefix+"/models/manual", wrapCSRF(http.HandlerFunc(a.handleManualModel)))
	mux.Handle("POST "+prefix+"/models/probe", wrapCSRF(http.HandlerFunc(a.handleProbeModels)))
	mux.Handle("GET "+prefix+"/rotation", wrapAuth(http.HandlerFunc(a.handleRotation)))
	mux.Handle("PUT "+prefix+"/rotation", wrapCSRF(http.HandlerFunc(a.handleSaveRotation)))
	mux.Handle("POST "+prefix+"/rotation/current", wrapCSRF(http.HandlerFunc(a.handleSelectRotation)))
	mux.Handle("GET "+prefix+"/model-quotas", wrapAuth(http.HandlerFunc(a.handleModelQuotas)))
	mux.Handle("GET "+prefix+"/go/auth", wrapAuth(http.HandlerFunc(a.handleGoOAuthStatus)))
	mux.Handle("POST "+prefix+"/go/auth/start", wrapCSRF(http.HandlerFunc(a.handleGoOAuthStart)))
	mux.Handle("POST "+prefix+"/go/auth/poll", wrapCSRF(http.HandlerFunc(a.handleGoOAuthPoll)))
	mux.Handle("DELETE "+prefix+"/go/auth", wrapCSRF(http.HandlerFunc(a.handleGoOAuthCancel)))
	mux.Handle("DELETE "+prefix+"/go/connection", wrapCSRF(http.HandlerFunc(a.handleGoOAuthDisconnect)))
	mux.Handle("GET "+prefix+"/zen/auth", wrapAuth(http.HandlerFunc(a.handleZenOAuthStatus)))
	mux.Handle("POST "+prefix+"/zen/auth/start", wrapCSRF(http.HandlerFunc(a.handleZenOAuthStart)))
	mux.Handle("POST "+prefix+"/zen/auth/poll", wrapCSRF(http.HandlerFunc(a.handleZenOAuthPoll)))
	mux.Handle("DELETE "+prefix+"/zen/auth", wrapCSRF(http.HandlerFunc(a.handleZenOAuthCancel)))
	mux.Handle("DELETE "+prefix+"/zen/connection", wrapCSRF(http.HandlerFunc(a.handleZenOAuthDisconnect)))
	mux.Handle("POST "+prefix+"/debug/inference", wrapCSRF(http.HandlerFunc(a.handleDebugInference)))
	mux.Handle("GET "+prefix+"/logs", wrapAuth(http.HandlerFunc(a.handleLogs)))
	mux.Handle("GET "+prefix+"/logs/stream", wrapAuth(http.HandlerFunc(a.handleLogStream)))
}

// staticHandler is temporarily stubbed until Task 5/6 wires the unified WebUI.
func (a *Server) staticHandler() http.Handler {
	notFound := http.NotFoundHandler()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			writeAdminError(w, http.StatusNotFound, "not_found", "management endpoint not found")
			return
		}
		notFound.ServeHTTP(w, r)
	})
}

// securityHeaders sets the CSP and the other hardening headers the WebUI
// relies on: no inline or third-party scripts or styles, no referrer, no
// framing and no embedding.
func (a *Server) securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self'; script-src 'self'; connect-src 'self'; img-src 'self' data:")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Cross-Origin-Opener-Policy", "same-origin")
		next.ServeHTTP(w, r)
	})
}

// SecretView is a configured secret as the config page shows it: the
// fingerprint to send back when the value is unchanged, and the masked display
// text.
type SecretView struct {
	ID      string            `json:"id"`
	Display string            `json:"display"`
	Intel   *proxyintel.Intel `json:"intel,omitempty"`
}

// ConfigView is the configuration as GET /api/config returns it: every secret
// masked, plus the listeners that are actually in effect and the fields whose
// change needs a restart.
type ConfigView struct {
	Listen         string                   `json:"listen"`
	ServerKeys     []SecretView             `json:"server_keys"`
	ZenKeys        []SecretView             `json:"zen_keys"`
	GoKeys         []SecretView             `json:"go_keys"`
	Anonymous      bool                     `json:"anonymous"`
	KeysDirect     bool                     `json:"keys_direct"`
	Warp           config.WarpConfig        `json:"warp"`
	Proxies        []SecretView             `json:"proxies"`
	TrashedProxies []SecretView             `json:"trashed_proxies,omitempty"`
	ProxyFile      string                   `json:"proxyfile"`
	ProxyBindings  map[string]string        `json:"proxy_bindings,omitempty"`
	Upstream       config.UpstreamConfig    `json:"upstream"`
	Retry          config.RetryConfig       `json:"retry"`
	Models         config.ModelsConfig      `json:"models"`
	Performance    config.PerformanceConfig `json:"performance"`
	Logging        config.LoggingConfig     `json:"logging"`
	Prefer         config.Tier              `json:"prefer"`
	Reasoning      config.ReasoningConfig   `json:"reasoning"`
	WebUI          WebUIView                `json:"webui"`
	Effective      EffectiveView            `json:"effective"`
	Restart        []string                 `json:"restart_required_fields,omitempty"`
}

// EffectiveView is the set of listeners the running process actually bound,
// which may differ from the configured ones until a restart.
type EffectiveView struct {
	Listen       string `json:"listen"`
	WebUIListen  string `json:"webui_listen"`
	WebUIEnabled bool   `json:"webui_enabled"`
}

// WebUIView is the writable part of the WebUI configuration; the password and
// its hash are never exposed.
type WebUIView struct {
	Enabled           bool   `json:"enabled"`
	Listen            string `json:"listen"`
	Username          string `json:"username"`
	SessionTTLMinutes int    `json:"session_ttl_minutes"`
}

// SecretInput is one secret in a configuration update: a new Value, or the ID
// of an existing secret to keep unchanged.
type SecretInput struct {
	ID    string `json:"id,omitempty"`
	Value string `json:"value,omitempty"`
}

type optionalAnonymousBackoff struct {
	set   bool
	value *config.AnonymousBackoffConfig
}

func (o *optionalAnonymousBackoff) UnmarshalJSON(data []byte) error {
	o.set = true
	trimmed := bytes.TrimSpace(data)
	if bytes.Equal(trimmed, []byte("null")) {
		o.value = nil
		return nil
	}
	var cfg config.AnonymousBackoffConfig
	decoder := json.NewDecoder(bytes.NewReader(trimmed))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&cfg); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	o.value = &cfg
	return nil
}

type ModelsUpdate struct {
	config.ModelsConfig
	Aliases          *map[string]string       `json:"aliases,omitempty"`
	StripFreeSuffix  *bool                    `json:"strip_free_suffix,omitempty"`
	AnonymousBackoff optionalAnonymousBackoff `json:"anonymous_backoff,omitempty"`
}

type PerformanceUpdate struct {
	config.PerformanceConfig
	FirstEventTimeoutSeconds *int    `json:"first_event_timeout_seconds,omitempty"`
	StreamIdleTimeoutSeconds *int    `json:"stream_idle_timeout_seconds,omitempty"`
	MaxAnonymousExits        *int    `json:"max_anonymous_exits,omitempty"`
	FreeTierBlockSeconds     *int    `json:"free_tier_block_seconds,omitempty"`
	RateLimitResetTimezone   *string `json:"rate_limit_reset_timezone,omitempty"`
}

type LoggingUpdate struct {
	config.LoggingConfig
	FilePath *string `json:"file_path,omitempty"`
}

type WarpUpdate struct {
	config.WarpConfig
	ProxyFallback *bool `json:"proxy_fallback,omitempty"`
}

type RetryUpdate struct {
	config.RetryConfig
	StreamResumeEnabled     *bool `json:"stream_resume_enabled,omitempty"`
	StreamResumeMaxAttempts *int  `json:"stream_resume_max_attempts,omitempty"`
	StreamResumeTimeout     *int  `json:"stream_resume_timeout,omitempty"`
}

// ConfigUpdate is the body of PUT /api/config. Secrets carry either a new
// value or the ID of the existing one. The WebUI username and password are
// not changed here; they go through /api/account.
type ConfigUpdate struct {
	Listen         string                `json:"listen"`
	ServerKeys     []SecretInput         `json:"server_keys"`
	ZenKeys        []SecretInput         `json:"zen_keys"`
	GoKeys         []SecretInput         `json:"go_keys"`
	Anonymous      bool                  `json:"anonymous"`
	KeysDirect     *bool                 `json:"keys_direct,omitempty"`
	Warp           WarpUpdate            `json:"warp"`
	Proxies        []SecretInput         `json:"proxies"`
	TrashedProxies []SecretInput         `json:"trashed_proxies,omitempty"`
	ProxyFile      string                `json:"proxyfile"`
	ProxyBindings  map[string]string     `json:"proxy_bindings,omitempty"`
	Upstream       config.UpstreamConfig `json:"upstream"`
	Retry          RetryUpdate           `json:"retry"`
	Models         ModelsUpdate          `json:"models"`
	Performance    PerformanceUpdate     `json:"performance"`
	Logging        LoggingUpdate         `json:"logging"`
	Prefer         config.Tier           `json:"prefer"`
	// A pointer distinguishes an omitted field (legacy clients should keep the
	// current reasoning configuration) from an explicit empty object (clear it).
	Reasoning *config.ReasoningConfig `json:"reasoning,omitempty"`
	WebUI     WebUIView               `json:"webui"`
}

// handleGetConfig answers with the current configuration, secrets masked.
func (a *Server) handleGetConfig(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	httpx.WriteJSON(w, http.StatusOK, a.configView())
}

// handlePutConfig resolves the submitted secrets against the current ones,
// keeps what the update omits (rotation, server key metadata, the WebUI
// username and password hash, and reasoning when the field is absent), and
// hands the result to the runtime, which validates, applies and persists it.
func (a *Server) handlePutConfig(w http.ResponseWriter, r *http.Request) {
	var update ConfigUpdate
	if err := decodeAdminJSON(w, r, &update); err != nil {
		writeAdminError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	current := a.manager.Config()
	embedded := a.isEmbedded()
	var serverKeys []string
	var err error
	if embedded && update.ServerKeys == nil {
		serverKeys = append([]string(nil), current.ServerKeys...)
	} else {
		serverKeys, err = resolveSecrets(update.ServerKeys, current.ServerKeys)
		if err != nil {
			writeAdminError(w, http.StatusBadRequest, "invalid_server_keys", err.Error())
			return
		}
	}
	zenKeys, err := resolveSecrets(update.ZenKeys, current.ZenKeys)
	if err != nil {
		writeAdminError(w, http.StatusBadRequest, "invalid_zen_keys", err.Error())
		return
	}
	goKeys, err := resolveSecrets(update.GoKeys, current.GoKeys)
	if err != nil {
		writeAdminError(w, http.StatusBadRequest, "invalid_go_keys", err.Error())
		return
	}
	allKnownProxies := make([]string, 0, len(current.Proxies)+len(current.TrashedProxies))
	allKnownProxies = append(allKnownProxies, current.Proxies...)
	allKnownProxies = append(allKnownProxies, current.TrashedProxies...)
	proxies, err := resolveSecrets(update.Proxies, allKnownProxies)
	if err != nil {
		writeAdminError(w, http.StatusBadRequest, "invalid_proxies", err.Error())
		return
	}
	trashedProxies := append([]string(nil), current.TrashedProxies...)
	if update.TrashedProxies != nil {
		trashedProxies, err = resolveSecrets(update.TrashedProxies, allKnownProxies)
		if err != nil {
			writeAdminError(w, http.StatusBadRequest, "invalid_trashed_proxies", err.Error())
			return
		}
	}
	reasoning := current.Reasoning
	if update.Reasoning != nil {
		reasoning = *update.Reasoning
	}
	proxyBindings := current.ProxyBindings
	if update.ProxyBindings != nil {
		proxyBindings = update.ProxyBindings
	}
	listen := update.Listen
	if embedded && listen == "" {
		listen = current.Listen
	}
	webuiCfg := config.WebUIConfig{
		Enabled:           update.WebUI.Enabled,
		Listen:            update.WebUI.Listen,
		Username:          current.WebUI.Username,
		PasswordHash:      current.WebUI.PasswordHash,
		SessionTTLMinutes: update.WebUI.SessionTTLMinutes,
	}
	if embedded && update.WebUI.Listen == "" && update.WebUI.SessionTTLMinutes == 0 {
		webuiCfg = current.WebUI
	}
	upstream := update.Upstream
	upstream.PromptEnvironment = normalizeEmptyPromptEnvironment(update.Upstream.PromptEnvironment)
	candidate := config.Config{
		ServerKeyMetadata: current.ServerKeyMetadata,
		Rotation:          current.Rotation,
		GoOAuth:           current.GoOAuth,
		ZenOAuth:          current.ZenOAuth,
		Listen:            listen, ServerKeys: serverKeys, ZenKeys: zenKeys, GoKeys: goKeys, Anonymous: update.Anonymous, Warp: update.Warp.WarpConfig, Proxies: proxies, TrashedProxies: trashedProxies, ProxyFile: update.ProxyFile,
		ProxyBindings: proxyBindings,
		KeysDirect:    current.KeysDirect,
		Upstream:      upstream, Retry: update.Retry.RetryConfig, Models: update.Models.ModelsConfig, Performance: update.Performance.PerformanceConfig, Logging: update.Logging.LoggingConfig, Prefer: update.Prefer,
		Reasoning: reasoning,
		WebUI:     webuiCfg,
	}
	sessOwner := a.requestSessionID(r)
	result, err := a.manager.Update(func(latest *config.Config) error {
		if !a.sessionValid(sessOwner, *latest) {
			return errors.New("management session is no longer active")
		}
		candidate.GoOAuth = latest.GoOAuth
		candidate.ZenOAuth = latest.ZenOAuth
		candidate.ServerKeyMetadata = latest.ServerKeyMetadata
		candidate.Rotation = latest.Rotation
		candidate.Warp.ProxyFallback = latest.Warp.ProxyFallback
		if update.Warp.ProxyFallback != nil {
			candidate.Warp.ProxyFallback = *update.Warp.ProxyFallback
		}
		candidate.Retry.StreamResumeEnabled = latest.Retry.StreamResumeEnabled
		if update.Retry.StreamResumeEnabled != nil {
			candidate.Retry.StreamResumeEnabled = *update.Retry.StreamResumeEnabled
		}
		candidate.Retry.StreamResumeMaxAttempts = latest.Retry.StreamResumeMaxAttempts
		if update.Retry.StreamResumeMaxAttempts != nil {
			candidate.Retry.StreamResumeMaxAttempts = *update.Retry.StreamResumeMaxAttempts
		}
		candidate.Retry.StreamResumeTimeout = latest.Retry.StreamResumeTimeout
		if update.Retry.StreamResumeTimeout != nil {
			candidate.Retry.StreamResumeTimeout = *update.Retry.StreamResumeTimeout
		}
		candidate.KeysDirect = latest.KeysDirect
		if update.KeysDirect != nil {
			candidate.KeysDirect = *update.KeysDirect
		}
		candidate.Models.Aliases = latest.Models.Aliases
		if update.Models.Aliases != nil {
			candidate.Models.Aliases = *update.Models.Aliases
		}
		candidate.Models.StripFreeSuffix = latest.Models.StripFreeSuffix
		if update.Models.StripFreeSuffix != nil {
			candidate.Models.StripFreeSuffix = *update.Models.StripFreeSuffix
		}
		if update.Models.AnonymousBackoff.set {
			candidate.Models.AnonymousBackoff = cloneAnonymousBackoff(update.Models.AnonymousBackoff.value)
		} else {
			candidate.Models.AnonymousBackoff = cloneAnonymousBackoff(latest.Models.AnonymousBackoff)
		}
		candidate.Performance.FirstEventTimeoutSeconds = latest.Performance.FirstEventTimeoutSeconds
		if update.Performance.FirstEventTimeoutSeconds != nil {
			candidate.Performance.FirstEventTimeoutSeconds = *update.Performance.FirstEventTimeoutSeconds
		}
		candidate.Performance.StreamIdleTimeoutSeconds = latest.Performance.StreamIdleTimeoutSeconds
		if update.Performance.StreamIdleTimeoutSeconds != nil {
			candidate.Performance.StreamIdleTimeoutSeconds = *update.Performance.StreamIdleTimeoutSeconds
		}
		candidate.Performance.MaxAnonymousExits = latest.Performance.MaxAnonymousExits
		if update.Performance.MaxAnonymousExits != nil {
			candidate.Performance.MaxAnonymousExits = *update.Performance.MaxAnonymousExits
		}
		candidate.Performance.FreeTierBlockSeconds = latest.Performance.FreeTierBlockSeconds
		if update.Performance.FreeTierBlockSeconds != nil {
			candidate.Performance.FreeTierBlockSeconds = *update.Performance.FreeTierBlockSeconds
		}
		candidate.Performance.RateLimitResetTimezone = latest.Performance.RateLimitResetTimezone
		if update.Performance.RateLimitResetTimezone != nil {
			candidate.Performance.RateLimitResetTimezone = *update.Performance.RateLimitResetTimezone
		}
		candidate.Logging.FilePath = latest.Logging.FilePath
		if update.Logging.FilePath != nil {
			candidate.Logging.FilePath = *update.Logging.FilePath
		}
		if embedded && update.Listen == "" {
			candidate.Listen = latest.Listen
		}
		if embedded && update.ServerKeys == nil {
			candidate.ServerKeys = append([]string(nil), latest.ServerKeys...)
		}
		if embedded && update.WebUI.Listen == "" && update.WebUI.SessionTTLMinutes == 0 {
			candidate.WebUI = latest.WebUI
		} else {
			candidate.WebUI.Username = latest.WebUI.Username
			candidate.WebUI.PasswordHash = latest.WebUI.PasswordHash
		}
		if update.Reasoning == nil {
			candidate.Reasoning = latest.Reasoning
		}
		if update.ProxyBindings == nil {
			candidate.ProxyBindings = latest.ProxyBindings
		} else {
			for key, proxy := range candidate.ProxyBindings {
				if existing, ok := latest.ProxyBindings[key]; ok && proxy == config.RedactURL(existing) {
					candidate.ProxyBindings[key] = existing
				}
			}
		}
		// A masked URL returned by GET must preserve its original userinfo
		// when an operator edits unrelated settings.
		if candidate.Upstream.Zen == config.RedactURL(latest.Upstream.Zen) {
			candidate.Upstream.Zen = latest.Upstream.Zen
		}
		if candidate.Upstream.Go == config.RedactURL(latest.Upstream.Go) {
			candidate.Upstream.Go = latest.Upstream.Go
		}
		if candidate.Upstream.Anonymous == config.RedactURL(latest.Upstream.Anonymous) {
			candidate.Upstream.Anonymous = latest.Upstream.Anonymous
		}
		*latest = candidate
		return nil
	})
	if err != nil {
		a.logger.Warn("configuration update rejected", "component", "config", "event", "config_rejected", "error", err)
		writeAdminError(w, http.StatusBadRequest, "configuration_rejected", err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"result": result, "config": a.configView()})
}

// handleReload re-reads config.json and applies it, so an edit made on disk
// takes effect without a restart.
func (a *Server) handleReload(w http.ResponseWriter, _ *http.Request) {
	result, err := a.manager.Reload()
	if err != nil {
		writeAdminError(w, http.StatusBadRequest, "reload_failed", err.Error())
		return
	}
	httpx.WriteJSON(w, http.StatusOK, result)
}

// handleReveal returns the plaintext server, Zen, Go and proxy secrets after
// verifying the current WebUI password, and logs that it happened.
func (a *Server) handleReveal(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Password string `json:"password"`
	}
	if err := decodeAdminJSON(w, r, &input); err != nil {
		writeAdminError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}
	cfg := a.manager.Config()
	a.mu.Lock()
	verifyFn := a.verifyPassword
	requireReauthFn := a.requireReauthForReveal
	embedded := a.embedded
	a.mu.Unlock()
	if requireReauthFn == nil || requireReauthFn() {
		verified := false
		if verifyFn != nil {
			verified = verifyFn(input.Password)
		} else if !embedded {
			verified = config.VerifyPassword(cfg.WebUI.PasswordHash, input.Password)
		}
		if !verified {
			writeAdminError(w, http.StatusForbidden, "verification_failed", "password verification failed")
			return
		}
	}
	w.Header().Set("Cache-Control", "no-store")
	a.logger.Info("sensitive configuration revealed", "component", "auth", "event", "secrets_revealed", "client_ip", clientIP(r))
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"server_keys": cfg.ServerKeys, "zen_keys": cfg.ZenKeys, "go_keys": cfg.GoKeys, "proxies": cfg.Proxies})
}

// handleMonitor answers with the build version, the metrics snapshot and the
// current resource counts.
func (a *Server) handleMonitor(w http.ResponseWriter, _ *http.Request) {
	metrics := a.monitor.Snapshot()
	httpx.WriteJSON(w, http.StatusOK, map[string]any{
		"version": buildinfo.Version, "metrics": metrics, "usage": metrics.Usage, "upstream": metrics.Upstream, "resources": a.manager.Resources(),
	})
}

// normalizeLogAfter resets a cursor left over from a previous process once the
// broker sequence has restarted below it; otherwise a reconnecting client
// would skip every new event until the sequence passed the old cursor.
// It also reports whether a non-zero cursor was reset.
func (a *Server) normalizeLogAfter(after uint64) (uint64, bool) {
	if after == 0 {
		return 0, false
	}
	latest := a.logs.LatestSequence()
	if latest == 0 || latest < after {
		return 0, true
	}
	return after, false
}

// handleLogs returns the buffered log events after the "after" sequence,
// newest "limit" of them, and whether older events have already expired.
func (a *Server) handleLogs(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64)
	after, _ = a.normalizeLogAfter(after)
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	events, gap := a.logs.Recent(after, limit)
	httpx.WriteJSON(w, http.StatusOK, map[string]any{"events": events, "gap": gap})
}

// handleLogStream streams log events as server-sent events, starting after the
// Last-Event-ID header or the "after" query parameter. A gap event marks a
// cursor that has already expired, and a keepalive is sent every 20 seconds;
// a keepalive that finds the session no longer valid ends the stream, since
// nothing re-authenticates it mid-stream.
func (a *Server) handleLogStream(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeAdminError(w, http.StatusInternalServerError, "stream_unsupported", "streaming is unavailable")
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache, no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	after, _ := strconv.ParseUint(r.Header.Get("Last-Event-ID"), 10, 64)
	if queryAfter, err := strconv.ParseUint(r.URL.Query().Get("after"), 10, 64); err == nil && queryAfter > after {
		after = queryAfter
	}
	after, reset := a.normalizeLogAfter(after)
	// Subscribe before taking the snapshot so an event published during replay
	// is queued. The live loop skips events already included in the snapshot.
	stream, unsubscribe := a.logs.Subscribe()
	defer unsubscribe()
	if reset {
		_ = httpx.WriteSSE(w, "reset", 0, map[string]any{"message": "log sequence restarted"})
	}
	replayLimit := 2000
	if after == 0 {
		replayLimit = 500
	}
	recent, gap := a.logs.Recent(after, replayLimit)
	if gap {
		_ = httpx.WriteSSE(w, "gap", 0, map[string]any{"message": "older log events have expired"})
	}
	for _, event := range recent {
		if err := httpx.WriteSSE(w, "log", event.Sequence, event); err != nil {
			return
		}
		after = event.Sequence
	}
	flusher.Flush()
	sessOwner := a.requestSessionID(r)
	keepAlive := time.NewTicker(20 * time.Second)
	defer keepAlive.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case event := <-stream:
			if event.Sequence <= after {
				continue
			}
			if !a.sessionValid(sessOwner, a.manager.Config()) {
				return
			}
			if after > 0 && event.Sequence > after+1 {
				_ = httpx.WriteSSE(w, "gap", 0, map[string]any{"message": "slow client missed log events", "after": after, "next": event.Sequence})
			}
			if err := httpx.WriteSSE(w, "log", event.Sequence, event); err != nil {
				return
			}
			after = event.Sequence
			flusher.Flush()
		case <-keepAlive.C:
			if !a.sessionValid(sessOwner, a.manager.Config()) {
				return
			}
			_, _ = io.WriteString(w, ": keepalive\n\n")
			flusher.Flush()
		}
	}
}

// sessionTokenValid reports whether token still names a live session that
// belongs to the current username and password hash.
func (a *Server) sessionTokenValid(token string) bool {
	return a.sessionValid(tokenDigest(token), a.manager.Config())
}

// configView builds the masked view of the current configuration.
func (a *Server) configView() ConfigView {
	cfg := a.manager.Config()
	effective, restart := a.manager.RestartStatus()
	proxyBindings := make(map[string]string, len(cfg.ProxyBindings))
	for key, proxy := range cfg.ProxyBindings {
		proxyBindings[key] = config.RedactURL(proxy)
	}
	upstream := cfg.Upstream
	upstream.Zen = config.RedactURL(upstream.Zen)
	upstream.Go = config.RedactURL(upstream.Go)
	upstream.Anonymous = config.RedactURL(upstream.Anonymous)
	upstream.PromptEnvironment = normalizeEmptyPromptEnvironment(upstream.PromptEnvironment)
	models := cfg.Models
	models.AnonymousBackoff = cloneAnonymousBackoff(cfg.Models.AnonymousBackoff)
	proxies := maskSecrets(cfg.Proxies, true)
	trashedProxies := maskSecrets(cfg.TrashedProxies, true)
	if a.manager != nil {
		for i, raw := range cfg.Proxies {
			if i < len(proxies) {
				proxies[i].Intel = a.manager.LookupProxyIntel(raw)
			}
		}
		for i, raw := range cfg.TrashedProxies {
			if i < len(trashedProxies) {
				trashedProxies[i].Intel = a.manager.LookupProxyIntel(raw)
			}
		}
	}
	return ConfigView{
		Listen: cfg.Listen, ServerKeys: maskSecrets(cfg.ServerKeys, false), ZenKeys: maskSecrets(cfg.ZenKeys, false), GoKeys: maskSecrets(cfg.GoKeys, false), Anonymous: cfg.Anonymous, Warp: cfg.Warp,
		Proxies: proxies, TrashedProxies: trashedProxies, ProxyFile: cfg.ProxyFile, ProxyBindings: proxyBindings, KeysDirect: cfg.KeysDirect, Upstream: upstream, Retry: cfg.Retry, Models: models,
		Performance: cfg.Performance, Logging: cfg.Logging, Prefer: cfg.Prefer, Reasoning: cfg.Reasoning,
		WebUI:     WebUIView{Enabled: cfg.WebUI.Enabled, Listen: cfg.WebUI.Listen, Username: cfg.WebUI.Username, SessionTTLMinutes: cfg.WebUI.SessionTTLMinutes},
		Effective: EffectiveView{Listen: effective.API, WebUIListen: effective.WebUI, WebUIEnabled: effective.WebUIEnabled},
		Restart:   restart,
	}
}

func cloneAnonymousBackoff(src *config.AnonymousBackoffConfig) *config.AnonymousBackoffConfig {
	if src == nil {
		return nil
	}
	cp := *src
	return &cp
}

func normalizeEmptyPromptEnvironment(env *config.PromptEnvironmentConfig) *config.PromptEnvironmentConfig {
	if env == nil {
		return nil
	}
	cp := *env
	if err := cp.Normalize(); err != nil {
		return &cp
	}
	if cp.WorkingDirectory == "" && cp.WorkspaceRoot == "" && cp.Platform == "" && cp.IsGitRepo == nil {
		return nil
	}
	if env.IsGitRepo != nil {
		v := *env.IsGitRepo
		cp.IsGitRepo = &v
	}
	return &cp
}

// maskSecrets turns secrets into views carrying their fingerprint and either
// the masked value or, for proxies, the URL with its credentials redacted.
func maskSecrets(values []string, proxy bool) []SecretView {
	result := make([]SecretView, 0, len(values))
	for _, value := range values {
		display := config.MaskValue(value)
		if proxy {
			display = config.RedactURL(value)
		}
		result = append(result, SecretView{ID: config.Fingerprint(value), Display: display})
	}
	return result
}

// resolveSecrets rebuilds a secret list from the update: an item with a value
// supplies it, an item with only an ID keeps the existing secret it names. An
// unknown ID is an error, which is how a stale page is detected.
func resolveSecrets(inputs []SecretInput, existing []string) ([]string, error) {
	known := make(map[string]string, len(existing))
	for _, value := range existing {
		known[config.Fingerprint(value)] = value
	}
	result := make([]string, 0, len(inputs))
	for _, input := range inputs {
		switch {
		case strings.TrimSpace(input.Value) != "":
			result = append(result, strings.TrimSpace(input.Value))
		case input.ID != "":
			value, ok := known[input.ID]
			if !ok {
				return nil, fmt.Errorf("unknown or stale secret id %q", input.ID)
			}
			result = append(result, value)
		default:
			return nil, errors.New("each item must contain id or value")
		}
	}
	return result, nil
}

// decodeAdminJSON decodes one JSON value of at most 2 MiB into target,
// rejecting unknown fields and any trailing value.
func decodeAdminJSON(w http.ResponseWriter, r *http.Request, target any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return err
	}
	var extra any
	if err := decoder.Decode(&extra); err != io.EOF {
		if err == nil {
			return errors.New("multiple JSON values")
		}
		return err
	}
	return nil
}

// writeAdminError answers with {"error":{"code":...,"message":...}}.
func writeAdminError(w http.ResponseWriter, status int, code, message string) {
	httpx.WriteJSON(w, status, map[string]any{"error": map[string]string{"code": code, "message": message}})
}
