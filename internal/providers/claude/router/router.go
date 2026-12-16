package router

import (
	"encoding/json"
	"html"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"

	"unified2api/internal/hub"
	"unified2api/internal/providers/claude/adapter"
	claudeconfig "unified2api/internal/providers/claude/config"
	"unified2api/internal/providers/claude/handler"
	"unified2api/internal/providers/claude/middleware"
	"unified2api/internal/providers/claude/repository"
	"unified2api/internal/providers/claude/service"

	"github.com/gin-gonic/gin"
)

// NewAPIHandler returns the HTTP handler for Claude gateway /v1/* endpoints.
// Hub handles API-key authentication, scope verification, and body-size caps upstream.
func NewAPIHandler() http.Handler {
	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())

	v1 := r.Group("/v1")
	v1.Use(func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, adapter.MaxAPIBodyBytes)
		c.Next()
	})
	v1.GET("/models", adapter.ListModels)
	v1.POST("/chat/completions", adapter.OpenAIChat)
	v1.POST("/responses", adapter.OpenAIResponses)
	v1.POST("/messages", adapter.AnthropicMessages)

	return r
}

// NewAdminHandler returns the HTTP handler mounted by the Hub under /api/providers/claude/*.
func NewAdminHandler(deps hub.AdminDeps, store ...*hub.ConfigStore) http.Handler {
	var cfgStore *hub.ConfigStore
	if len(store) > 0 {
		cfgStore = store[0]
	}

	gin.SetMode(gin.ReleaseMode)
	r := gin.New()
	r.Use(gin.Recovery())

	r.GET("/usage", handler.AdminUsage)
	r.GET("/accounts", handler.AdminAccounts)
	r.POST("/accounts/export", adminExportAccountsHandler(deps))
	r.POST("/accounts/import", handler.AdminImportAccounts)
	r.POST("/accounts/refresh", handler.AdminRefreshAccount)
	r.PATCH("/accounts/proxy", handler.AdminUpdateAccountProxy)
	r.POST("/accounts/delete", handler.AdminDeleteAccount)
	r.POST("/accounts/delete-expired", handler.AdminDeleteExpired)

	r.GET("/pool", poolListHandler(deps, cfgStore))
	r.POST("/pool/launch", poolLaunchHandler(deps, cfgStore))

	r.GET("/logs", handler.AdminListLogs)
	r.GET("/logs/:id", handler.AdminGetLog)
	r.POST("/logs/delete", handler.AdminDeleteLogs)

	r.GET("/config", adminGetConfigHandler(cfgStore))
	r.PUT("/config", adminUpdateConfigHandler(cfgStore))

	r.GET("/version", handler.AppVersion)
	r.GET("/changelog", handler.AppChangelog)

	return r
}

// NewMirrorHandler returns the isolated Claude web mirror and uc.localhost
// sandbox handler protected by mirror launch tickets and frame-ancestors CSP.
func NewMirrorHandler(opts hub.MirrorOptions) http.Handler {
	mainMux := http.NewServeMux()
	mainMux.HandleFunc("/__hub_launch", mirrorLaunchHandler(opts))
	mainMux.HandleFunc("/pool", mirrorPoolPageHandler(opts))
	mainMux.HandleFunc("/pool/select", mirrorPoolSelectHandler(opts))
	mainMux.HandleFunc("/v1", mirrorLegacyAPIHandler(opts))
	mainMux.HandleFunc("/v1/", mirrorLegacyAPIHandler(opts))
	rootRedirect := mirrorRootRedirectHandler(opts)
	mainMux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
			rootRedirect(w, r)
			return
		}
		handler.ServeMirrorReverseProxy(w, r, true, opts)
	})

	dispatcher := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if handler.IsUCHost(r.Host) {
			handler.ServeMirrorReverseProxy(w, r, false, opts)
			return
		}
		mainMux.ServeHTTP(w, r)
	})

	return hub.FrameAncestorsMiddleware(opts.WebUIOrigins)(dispatcher)
}

func mirrorLaunchHandler(opts hub.MirrorOptions) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		if opts.ConsumeTicket == nil {
			http.Error(w, "mirror launch unavailable", http.StatusServiceUnavailable)
			return
		}
		ticket := strings.TrimSpace(r.URL.Query().Get("ticket"))
		email, sessionToken, ok := opts.ConsumeTicket(ticket)
		if !ok || sessionToken == "" {
			if opts.ValidateCredential != nil && opts.ValidateCredential(middleware.RequestMirrorCredential(r)) {
				target := "/pool"
				if c, err := r.Cookie("pool_acct"); err == nil && strings.TrimSpace(c.Value) != "" {
					target = "/new"
				}
				http.Redirect(w, r, target, http.StatusFound)
				return
			}
			http.Error(w, "invalid or expired launch ticket", http.StatusUnauthorized)
			return
		}

		middleware.SetMirrorSessionCookie(w, r, sessionToken)
		if email != "" {
			http.SetCookie(w, &http.Cookie{
				Name:     "pool_acct",
				Value:    email,
				Path:     "/",
				MaxAge:   31536000,
				SameSite: http.SameSiteLaxMode,
				Secure:   r.TLS != nil,
			})
			http.Redirect(w, r, "/new", http.StatusFound)
			return
		}
		http.SetCookie(w, &http.Cookie{
			Name:     "pool_acct",
			Value:    "",
			Path:     "/",
			MaxAge:   -1,
			SameSite: http.SameSiteLaxMode,
			Secure:   r.TLS != nil,
		})
		http.Redirect(w, r, "/pool", http.StatusFound)
	}
}

func mirrorRootRedirectHandler(opts hub.MirrorOptions) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		// ServeMux matches "GET /" as a subtree fallback when no more specific
		// pattern matches; only redirect the exact root path "/".
		if r.URL.Path != "/" {
			handler.ServeMirrorReverseProxy(w, r, true, opts)
			return
		}
		target := "/#claude/pool"
		if primary := handler.PrimaryWebUIOrigin(opts.WebUIOrigins); primary != "" {
			target = primary + "/#claude/pool"
		}
		http.Redirect(w, r, target, http.StatusFound)
	}
}

func mirrorPoolPageHandler(opts hub.MirrorOptions) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		apiKey, valid := handler.ResolveMirrorCredential(middleware.RequestMirrorCredential(r), opts)
		if !valid {
			handler.WriteMirrorAuthNeeded(w, r, "", opts.WebUIOrigins)
			return
		}

		var items strings.Builder
		for _, account := range repository.LoadAccounts() {
			if !service.AccountUsable(&account) || !apiKey.AllowsAccount(&account) {
				continue
			}
			escaped := html.EscapeString(account.Email)
			items.WriteString(`<li><a href="/pool/select?email=` + url.QueryEscape(account.Email) + `">` + escaped + `</a></li>`)
		}
		poolURL := "/#claude/pool"
		if primary := handler.PrimaryWebUIOrigin(opts.WebUIOrigins); primary != "" {
			poolURL = primary + "/#claude/pool"
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write([]byte(`<!doctype html><html><body><h3>Claude Account Pool</h3><ul>` + items.String() + `</ul><p><a href="` + html.EscapeString(poolURL) + `" target="_top">Manage pool in dashboard</a></p></body></html>`))
	}
}

func mirrorPoolSelectHandler(opts hub.MirrorOptions) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		apiKey, valid := handler.ResolveMirrorCredential(middleware.RequestMirrorCredential(r), opts)
		if !valid {
			handler.WriteMirrorAuthNeeded(w, r, "", opts.WebUIOrigins)
			return
		}
		email := strings.TrimSpace(r.URL.Query().Get("email"))
		if acct := service.AccountByEmail(email); acct != nil && apiKey.AllowsAccount(acct) {
			http.SetCookie(w, &http.Cookie{
				Name:     "pool_acct",
				Value:    email,
				Path:     "/",
				MaxAge:   31536000,
				SameSite: http.SameSiteLaxMode,
				Secure:   r.TLS != nil,
			})
			http.Redirect(w, r, "/new", http.StatusFound)
			return
		}
		http.Redirect(w, r, "/pool", http.StatusFound)
	}
}

func mirrorLegacyAPIHandler(opts hub.MirrorOptions) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if opts.LegacyAPIEnabled && opts.APIHandler != nil {
			if opts.ResolveAPIKey != nil {
				token, headerOK := extractLegacyAPIToken(r)
				var rec hub.APIKeyRecord
				var valid bool
				if headerOK {
					rec, valid = opts.ResolveAPIKey(token)
				}
				if !headerOK || !valid {
					w.Header().Set("Content-Type", "application/json")
					w.WriteHeader(http.StatusUnauthorized)
					if strings.HasSuffix(r.URL.Path, "/messages") {
						_, _ = w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"invalid API key"}}`))
					} else {
						_, _ = w.Write([]byte(`{"error":{"message":"invalid API key","type":"authentication_error"}}`))
					}
					return
				}
				r = r.WithContext(hub.WithGatewayAPIKey(r.Context(), rec))
			}
			opts.APIHandler.ServeHTTP(w, r)
			return
		}
		http.NotFound(w, r)
	}
}

func extractLegacyAPIToken(r *http.Request) (string, bool) {
	if r == nil {
		return "", true
	}
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	authToken := auth
	if len(auth) >= 7 && strings.EqualFold(auth[:7], "Bearer ") {
		authToken = strings.TrimSpace(auth[7:])
	}
	apiKey := strings.TrimSpace(r.Header.Get("x-api-key"))
	if authToken != "" && apiKey != "" && authToken != apiKey {
		return "", false
	}
	if authToken != "" {
		return authToken, true
	}
	return apiKey, true
}

type claudeConfigView struct {
	Proxy                      string           `json:"proxy"`
	WebUCHost                  string           `json:"web_uc_host"`
	StatusCheckIntervalSeconds int              `json:"status_check_interval_seconds"`
	RetryCount                 int              `json:"retry_count"`
	ChatDelete                 bool             `json:"chat_delete"`
	MaxChatHistoryLength       int              `json:"max_chat_history_length"`
	RemoveInvalidAccount       bool             `json:"remove_invalid_account"`
	DetailedAPILog             bool             `json:"detailed_api_log"`
	Mirror                     hub.MirrorConfig `json:"mirror"`
}

// PersistedSettingsJSON is the JSON representation stored in providers.claude.config.
type PersistedSettingsJSON struct {
	Proxy                      string `json:"proxy"`
	WebHost                    string `json:"web_host,omitempty"`
	WebPort                    int    `json:"web_port,omitempty"`
	WebUCHost                  string `json:"web_uc_host"`
	StatusCheckIntervalSeconds int    `json:"status_check_interval_seconds"`
	RetryCount                 int    `json:"retry_count"`
	ChatDelete                 bool   `json:"chat_delete"`
	MaxChatHistoryLength       int    `json:"max_chat_history_length"`
	RemoveInvalidAccount       bool   `json:"remove_invalid_account"`
	DetailedAPILog             bool   `json:"detailed_api_log"`
}

// MarshalPersistedSettings serializes claude settings including web_uc_host.
func MarshalPersistedSettings(s claudeconfig.Settings) (json.RawMessage, error) {
	payload := PersistedSettingsJSON{
		Proxy:                      s.Proxy,
		WebHost:                    s.WebHost,
		WebPort:                    s.WebPort,
		WebUCHost:                  s.WebUCHost,
		StatusCheckIntervalSeconds: s.StatusCheckIntervalSeconds,
		RetryCount:                 s.RetryCount,
		ChatDelete:                 s.ChatDelete,
		MaxChatHistoryLength:       s.MaxChatHistoryLength,
		RemoveInvalidAccount:       s.RemoveInvalidAccount,
		DetailedAPILog:             s.DetailedAPILog,
	}
	b, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return json.RawMessage(b), nil
}

func buildClaudeConfigView(s claudeconfig.Settings, store *hub.ConfigStore) claudeConfigView {
	mirror := hub.MirrorConfig{
		Enabled:          false,
		Listen:           "127.0.0.1:8789",
		LegacyAPIEnabled: false,
	}
	if store != nil {
		if entry, ok := store.ProviderEntry("claude"); ok && entry.Mirror != nil {
			mirror = *entry.Mirror
		}
	}
	if strings.TrimSpace(mirror.Listen) == "" {
		mirror.Listen = "127.0.0.1:8789"
	}
	return claudeConfigView{
		Proxy:                      s.Proxy,
		WebUCHost:                  s.WebUCHost,
		StatusCheckIntervalSeconds: s.StatusCheckIntervalSeconds,
		RetryCount:                 s.RetryCount,
		ChatDelete:                 s.ChatDelete,
		MaxChatHistoryLength:       s.MaxChatHistoryLength,
		RemoveInvalidAccount:       s.RemoveInvalidAccount,
		DetailedAPILog:             s.DetailedAPILog,
		Mirror:                     mirror,
	}
}

func adminGetConfigHandler(store *hub.ConfigStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"config": buildClaudeConfigView(claudeconfig.Get(), store)})
	}
}

func adminUpdateConfigHandler(store *hub.ConfigStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		var patch struct {
			Proxy                      *string           `json:"proxy"`
			WebUCHost                  *string           `json:"web_uc_host"`
			StatusCheckIntervalSeconds *int              `json:"status_check_interval_seconds"`
			RetryCount                 *int              `json:"retry_count"`
			ChatDelete                 *bool             `json:"chat_delete"`
			MaxChatHistoryLength       *int              `json:"max_chat_history_length"`
			RemoveInvalidAccount       *bool             `json:"remove_invalid_account"`
			DetailedAPILog             *bool             `json:"detailed_api_log"`
			Mirror                     *hub.MirrorConfig `json:"mirror"`
		}
		if err := c.ShouldBindJSON(&patch); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid configuration payload"})
			return
		}

		next := claudeconfig.Get()
		if patch.Proxy != nil {
			next.Proxy = strings.TrimSpace(*patch.Proxy)
		}
		if patch.WebUCHost != nil {
			uc := strings.TrimSpace(*patch.WebUCHost)
			if uc == "" {
				uc = "uc.localhost"
			}
			next.WebUCHost = uc
		}
		if patch.StatusCheckIntervalSeconds != nil {
			if *patch.StatusCheckIntervalSeconds < 21600 {
				next.StatusCheckIntervalSeconds = 21600
			} else {
				next.StatusCheckIntervalSeconds = *patch.StatusCheckIntervalSeconds
			}
		}
		if patch.RetryCount != nil {
			rc := *patch.RetryCount
			if rc < 0 {
				rc = 0
			} else if rc > 8 {
				rc = 8
			}
			next.RetryCount = rc
		}
		if patch.ChatDelete != nil {
			next.ChatDelete = *patch.ChatDelete
		}
		if patch.MaxChatHistoryLength != nil {
			if *patch.MaxChatHistoryLength < 1000 {
				next.MaxChatHistoryLength = 1000
			} else {
				next.MaxChatHistoryLength = *patch.MaxChatHistoryLength
			}
		}
		if patch.RemoveInvalidAccount != nil {
			next.RemoveInvalidAccount = *patch.RemoveInvalidAccount
		}
		if patch.DetailedAPILog != nil {
			next.DetailedAPILog = *patch.DetailedAPILog
		}

		if patch.Mirror != nil {
			m := *patch.Mirror
			m.Listen = strings.TrimSpace(m.Listen)
			if m.Enabled && m.Listen == "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "mirror listen address is required"})
				return
			}
			if m.Listen != "" {
				if _, _, err := net.SplitHostPort(m.Listen); err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": "invalid mirror listen address"})
					return
				}
			}
			if store != nil {
				if err := store.SaveProviderMirror("claude", m); err != nil {
					c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
					return
				}
			}
		}

		var onSave func(claudeconfig.Settings) error
		if store != nil {
			onSave = func(s claudeconfig.Settings) error {
				raw, err := MarshalPersistedSettings(s)
				if err != nil {
					return err
				}
				return store.SaveProviderConfig("claude", raw)
			}
			if err := onSave(next); err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
		}
		claudeconfig.LoadEmbedded(claudeconfig.DataDir(), claudeconfig.DBPath(), next, onSave)

		slog.Info("updated claude provider configuration")
		c.JSON(http.StatusOK, gin.H{"config": buildClaudeConfigView(claudeconfig.Get(), store)})
	}
}

func adminExportAccountsHandler(deps hub.AdminDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		requireReauth := deps.ShouldRequireRevealReauth()
		if requireReauth && deps.VerifyPassword == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "password verification unavailable"})
			return
		}
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1<<20)
		var body struct {
			Password string   `json:"password"`
			Emails   []string `json:"emails"`
		}
		if err := c.ShouldBindJSON(&body); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid export request payload"})
			return
		}
		if requireReauth {
			if strings.TrimSpace(body.Password) == "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "admin password is required"})
				return
			}
			if !deps.VerifyPassword(body.Password) {
				c.JSON(http.StatusForbidden, gin.H{"error": "password verification failed"})
				return
			}
		}

		type exportedAccount struct {
			Email            string `json:"email"`
			SessionKey       string `json:"session_key"`
			Status           string `json:"status"`
			SubscriptionPlan string `json:"subscription_plan"`
		}

		loaded := repository.LoadAccounts()
		out := make([]exportedAccount, 0, len(loaded))
		if len(body.Emails) > 0 {
			byEmail := make(map[string]repository.Account, len(loaded))
			for _, acct := range loaded {
				byEmail[acct.Email] = acct
			}
			seen := make(map[string]struct{}, len(body.Emails))
			for _, rawEmail := range body.Emails {
				email := strings.TrimSpace(rawEmail)
				if email == "" {
					continue
				}
				if _, dup := seen[email]; dup {
					continue
				}
				seen[email] = struct{}{}
				acct, ok := byEmail[email]
				if !ok {
					continue
				}
				out = append(out, exportedAccount{
					Email:            acct.Email,
					SessionKey:       strings.TrimSpace(acct.Cookies["sessionKey"]),
					Status:           acct.Status,
					SubscriptionPlan: acct.SubscriptionPlan,
				})
			}
		} else {
			for _, acct := range loaded {
				out = append(out, exportedAccount{
					Email:            acct.Email,
					SessionKey:       strings.TrimSpace(acct.Cookies["sessionKey"]),
					Status:           acct.Status,
					SubscriptionPlan: acct.SubscriptionPlan,
				})
			}
		}

		c.Header("Cache-Control", "no-store")
		slog.Info("exported claude account credentials", "count", len(out))
		c.JSON(http.StatusOK, gin.H{"accounts": out})
	}
}

func claudeMirrorConfigFromStore(store *hub.ConfigStore) (enabled bool, listen string) {
	listen = "127.0.0.1:8789"
	if store == nil {
		return true, listen
	}
	entry, ok := store.ProviderEntry("claude")
	if !ok || entry.Mirror == nil {
		return false, listen
	}
	if trimmed := strings.TrimSpace(entry.Mirror.Listen); trimmed != "" {
		listen = trimmed
	}
	return entry.Mirror.Enabled, listen
}

func poolListHandler(deps hub.AdminDeps, store *hub.ConfigStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		current, _ := c.Cookie("pool_acct")
		apiKey := middleware.CurrentAPIKey(c)
		items := []gin.H{}
		for _, account := range repository.LoadAccounts() {
			if !service.AccountUsable(&account) || !apiKey.AllowsAccount(&account) {
				continue
			}
			status := account.Status
			if status == "" {
				status = "unknown"
			}
			items = append(items, gin.H{
				"email":             account.Email,
				"status":            status,
				"subscription_plan": account.SubscriptionPlan,
				"usage":             account.Usage,
				"usage_updated_at":  account.UsageUpdatedAt,
			})
		}
		mirrorEnabled, mirrorListen := claudeMirrorConfigFromStore(store)
		mirrorListening := mirrorEnabled
		if deps.MirrorListening != nil {
			mirrorListening = deps.MirrorListening()
		}
		c.JSON(http.StatusOK, gin.H{
			"accounts":         items,
			"current":          current,
			"mirror_enabled":   mirrorEnabled,
			"mirror_listen":    mirrorListen,
			"mirror_listening": mirrorListening,
			"restart_required": mirrorEnabled && !mirrorListening,
		})
	}
}

func poolLaunchHandler(deps hub.AdminDeps, store *hub.ConfigStore) gin.HandlerFunc {
	return func(c *gin.Context) {
		mirrorEnabled, mirrorListen := claudeMirrorConfigFromStore(store)
		if store != nil && !mirrorEnabled {
			c.JSON(http.StatusConflict, gin.H{"error": "claude mirror is disabled"})
			return
		}
		if deps.MirrorListening != nil && !deps.MirrorListening() {
			c.JSON(http.StatusServiceUnavailable, gin.H{
				"error":            "claude mirror is enabled in config; restart Unified2API to start listening on " + mirrorListen,
				"code":             "mirror_restart_required",
				"restart_required": true,
				"mirror_listen":    mirrorListen,
			})
			return
		}
		if deps.IssueMirrorTicket == nil {
			c.JSON(http.StatusServiceUnavailable, gin.H{"error": "mirror ticket broker unavailable"})
			return
		}

		var body struct {
			Email string `json:"email"`
		}
		_ = c.ShouldBindJSON(&body)
		email := strings.TrimSpace(body.Email)

		ticket, err := deps.IssueMirrorTicket(email)
		if err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
			return
		}

		var embeddedURL, directURL string
		if deps.MirrorLaunchURLs != nil {
			embeddedURL, directURL = deps.MirrorLaunchURLs(c.Request, ticket)
		} else {
			listen := "127.0.0.1:8789"
			if store != nil {
				if entry, ok := store.ProviderEntry("claude"); ok && entry.Mirror != nil && strings.TrimSpace(entry.Mirror.Listen) != "" {
					listen = strings.TrimSpace(entry.Mirror.Listen)
				}
			}
			embeddedURL = "http://" + listen + "/__hub_launch?ticket=" + url.QueryEscape(ticket)
			directURL = embeddedURL
		}

		mirrorOrigin := extractOrigin(embeddedURL)
		if mirrorOrigin == "" {
			mirrorOrigin = extractOrigin(directURL)
		}

		c.JSON(http.StatusOK, gin.H{
			"ticket":        ticket,
			"launch_url":    embeddedURL,
			"direct_url":    directURL,
			"mirror_origin": mirrorOrigin,
		})
	}
}

func extractOrigin(rawURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return strings.ToLower(u.Scheme) + "://" + u.Host
}
