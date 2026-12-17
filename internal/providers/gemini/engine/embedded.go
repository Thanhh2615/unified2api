package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"unified2api/internal/proxyintel"
	"unified2api/internal/security"
)

// Embedded façade for the ported gemini-web2api-go application.
//
// Upstream internal/app is a whole process: package-level globals, a mux built in
// Run(), os.Exit on any boot failure and background goroutines nobody owns. This
// file keeps that business code verbatim while giving unified2api a lifecycle it
// can start, route to and stop without taking the host process down.
//
// Invariants:
//   - SQLite lives at <DataDir>/gemini/gemini.db and is closed by Shutdown.
//   - GatewayHandler and AdminHandler carry NO authentication: the Hub already
//     enforces gateway API keys (with provider scope) and admin session + CSRF.
//     They must never be mounted on a public listener directly.
//   - AdminHandler receives provider-relative paths (/stats, /cookies/{id}/toggle,
//     ...) and rewrites them onto upstream's /admin/api/* routes, because the
//     upstream handlers parse their ids by stripping that prefix verbatim.
//   - Every write through AdminHandler invokes OnMutate so the Hub can rebuild its
//     secret redactor from Secrets().

// EmbeddedOptions configures StartEmbedded.
type EmbeddedOptions struct {
	// DataDir is the unified2api data root; SQLite is created in <DataDir>/gemini.
	DataDir string
	// Logger receives engine logs at debug level. Nil keeps stderr-only output.
	Logger *slog.Logger
	// OnMutate runs after every successful admin write (cookies, proxies, config)
	// so the Hub can refresh its secret redactor.
	OnMutate func()
}

// ModelInfo is one entry of the model catalog exposed to the Hub.
type ModelInfo struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Upstream    string `json:"upstream,omitempty"`
	// Capability is "text", "thinking", "image", "gif", "music", "video" or "canvas".
	Capability string `json:"capability"`
	// NeedsLogin reports models that only work with a signed-in Google account.
	NeedsLogin bool `json:"needs_login"`
	// Available is true when the current cookie pool can actually serve it.
	Available bool `json:"available"`
}

// Engine owns the embedded gemini-web2api-go instance.
type Engine struct {
	mu       sync.Mutex
	opts     EmbeddedOptions
	sched    *scheduler
	closed   bool
	gen      uint64
	gateway  http.Handler
	admin    http.Handler
	started  time.Time
	dataPath string
}

var (
	engineMu     sync.Mutex
	engineGen    uint64
	globalEngine *Engine

	engineLogMu sync.RWMutex
	engineLog   *slog.Logger
)

// logf is upstream app.go's logger: stderr when log_requests is on, always into
// the admin ring buffer, and additionally into the host slog.Logger when set.
func logf(format string, args ...interface{}) {
	now := time.Now()
	msg := fmt.Sprintf(format, args...)
	raw := fmt.Sprintf("[%s] %s", now.Format("15:04:05"), msg)
	if rtCfg().LogRequests {
		fmt.Fprintln(os.Stderr, raw)
	}
	globalLogBuffer.Add(now, msg, raw)
	source, level, cleanMsg := parseLogMeta(msg)
	engineLogMu.RLock()
	logger := engineLog
	engineLogMu.RUnlock()
	if logger != nil {
		switch level {
		case "ERROR":
			logger.Error("gemini engine", "source", source, "message", cleanMsg)
		case "WARN":
			logger.Warn("gemini engine", "source", source, "message", cleanMsg)
		default:
			logger.Debug("gemini engine", "source", source, "message", cleanMsg)
		}
	}
}

// StartEmbedded boots the engine: opens SQLite, loads the proxy and cookie pools
// from the database, seeds them from the (empty) embedded config and starts the
// background scheduler.
func StartEmbedded(opts EmbeddedOptions) (*Engine, error) {
	engineMu.Lock()
	defer engineMu.Unlock()

	if globalEngine != nil {
		return nil, errors.New("gemini engine: already started")
	}
	if strings.TrimSpace(opts.DataDir) == "" {
		return nil, errors.New("gemini engine: DataDir is required")
	}

	engineLogMu.Lock()
	engineLog = opts.Logger
	engineLogMu.Unlock()

	// Deployment-time config is owned by the Hub: no listener, no admin token (the
	// Hub authenticates admin calls), no cookie file and no static proxy. Only the
	// tunables in RuntimeConfig stay reachable through the admin panel.
	cfg = defaultConfig()
	cfg.AdminToken = ""
	cfg.AdminEnabled = true
	cfg.CookieFile = ""
	cfg.Proxy = ""
	cfg.DBPath = filepath.Join(opts.DataDir, "gemini", "gemini.db")

	if err := openDB(); err != nil {
		return nil, err
	}
	initRuntimeConfig()
	loadProxies()
	seedProxiesFromConfig()
	seedCookiesFromConfig()
	initTokenizer()

	engineGen++
	e := &Engine{
		opts:     opts,
		sched:    startScheduler(),
		gen:      engineGen,
		started:  time.Now(),
		dataPath: cfg.DBPath,
	}
	e.gateway = e.buildGatewayHandler()
	e.admin = e.buildAdminHandler()
	globalEngine = e

	logf("[engine] started version=%s db=%s", Version, cfg.DBPath)
	return e, nil
}

// Shutdown stops the background loops and closes SQLite.
//
// The scheduler is given until ctx expires to finish its current step. If it does
// not, Shutdown reports the timeout and closes the database later from a watcher
// goroutine instead of pulling the file from under a running query.
func (e *Engine) Shutdown(ctx context.Context) error {
	if e == nil {
		return nil
	}
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		return nil
	}
	e.closed = true
	sched := e.sched
	gen := e.gen
	e.mu.Unlock()

	engineMu.Lock()
	if globalEngine == e {
		globalEngine = nil
	}
	engineMu.Unlock()

	if ctx == nil {
		ctx = context.Background()
	}
	if sched != nil {
		if err := sched.shutdown(ctx); err != nil {
			go func() {
				<-sched.doneCh
				engineMu.Lock()
				defer engineMu.Unlock()
				if engineGen == gen {
					_ = closeDB()
				}
			}()
			return err
		}
	}
	logf("[engine] stopped")
	return closeDB()
}

// Running reports whether an engine is currently started in this process.
//
// The engine binds package-level state, so only one instance can exist at a time;
// adapters use this to avoid a second StartEmbedded (which would be refused).
func Running() bool {
	engineMu.Lock()
	defer engineMu.Unlock()
	return globalEngine != nil
}

// Current returns the engine started in this process, or nil when none is running.
//
// It never boots an engine; adapters use it to adopt the singleton that another
// caller already started instead of leaving their own handle nil.
func Current() *Engine {
	engineMu.Lock()
	defer engineMu.Unlock()
	return globalEngine
}

// DefaultModel returns the model used when a caller names one the catalog does
// not know (for example an Anthropic client sending claude-sonnet-4-5 to the
// /v1/messages bridge).
func (e *Engine) DefaultModel() string { return rtCfg().DefaultModel }

// DataPath returns the absolute SQLite path backing this engine.
func (e *Engine) DataPath() string {
	if e == nil {
		return ""
	}
	return e.dataPath
}

// GatewayHandler serves the OpenAI / Responses / Google / Video / MCP gateway
// surface with no API key check (the Hub already authenticated the caller).
func (e *Engine) GatewayHandler() http.Handler {
	if e == nil || e.gateway == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gemini engine is not started"})
		})
	}
	return e.gateway
}

// AdminHandler serves the provider-relative admin surface. It carries no auth of
// its own and must stay behind the Hub admin session + CSRF gate.
func (e *Engine) AdminHandler() http.Handler {
	if e == nil || e.admin == nil {
		return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "gemini engine is not started"})
		})
	}
	return e.admin
}

// Models returns the catalog the current cookie pool can serve.
func (e *Engine) Models() []ModelInfo {
	available := availableModels()
	out := make([]ModelInfo, 0, len(available))
	for id, mc := range available {
		out = append(out, ModelInfo{
			ID:          id,
			Name:        mc.Upstream,
			Description: mc.Desc,
			Upstream:    mc.Upstream,
			Capability:  modelCapability(mc),
			NeedsLogin:  modelNeedsLogin(mc),
			Available:   true,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// HandlesModel reports whether the model id resolves against the catalog.
func (e *Engine) HandlesModel(modelID string) bool {
	id := strings.TrimSpace(modelID)
	if id == "" {
		return false
	}
	_, _, err := resolveModel(id)
	return err == nil
}

// AccountStats reports cookie pool health: total, enabled, healthy (enabled and
// not currently failing auth) and dead (fail_count > 0).
func (e *Engine) AccountStats() (total, enabled, healthy, dead int) {
	total, enabled = accountCount()
	for _, a := range accountList() {
		switch {
		case a.FailCount > 0:
			dead++
		case a.Status == "enabled":
			healthy++
		}
	}
	return total, enabled, healthy, dead
}

// ProxyCount reports how many active (non-trashed) proxies are in the pool.
func (e *Engine) ProxyCount() int {
	n := 0
	for _, p := range listProxies() {
		if !p.Trashed {
			n++
		}
	}
	return n
}

// ProxyStats reports how many active (non-trashed) proxies exist and how many
// are usable right now (enabled and not tripped the failure circuit breaker).
func (e *Engine) ProxyStats() (total, healthy int) {
	for _, p := range listProxies() {
		if p.Trashed {
			continue
		}
		total++
		if p.Enabled && p.FailCount < proxyFailThreshold {
			healthy++
		}
	}
	return total, healthy
}

// EnsureProxyByURL idempotently ensures rawURL exists in Gemini's SQLite proxies table.
func (e *Engine) EnsureProxyByURL(name, rawURL string, enabled bool) (int64, error) {
	if e == nil {
		return 0, errors.New("gemini engine is not started")
	}
	id, err := ensureProxyByURL(name, rawURL, enabled)
	if err != nil {
		return 0, err
	}
	e.notifyMutated()
	return id, nil
}

// BindAccountsProxyBatch atomically binds multiple Gemini cookie accounts to proxy IDs.
func (e *Engine) BindAccountsProxyBatch(updates map[int64]int64) error {
	if e == nil {
		return errors.New("gemini engine is not started")
	}
	if err := bindAccountsProxyBatch(updates); err != nil {
		return err
	}
	e.notifyMutated()
	return nil
}

// AccountProxyCountsByURL returns assigned Gemini account counts keyed by unredacted proxy URL.
func (e *Engine) AccountProxyCountsByURL() map[string]int {
	if e == nil {
		return map[string]int{}
	}
	return accountProxyCountsByURL()
}

// AccountProxyURLMap returns account_id -> bound unredacted proxy URL for all Gemini accounts.
func (e *Engine) AccountProxyURLMap() map[int64]string {
	if e == nil {
		return map[int64]string{}
	}
	return accountProxyURLMap()
}

// AccountLabels returns account_id -> display label for all Gemini accounts.
func (e *Engine) AccountLabels() map[int64]string {
	if e == nil {
		return map[int64]string{}
	}
	return accountLabelMap()
}

// Stats24h reports the request count and success rate over the last 24 hours.
//
// Success follows upstream's admin stats definition: HTTP status 200. The query
// is skipped when no database handle is open so a status poll during shutdown
// can never reopen SQLite.
func (e *Engine) Stats24h() (int64, float64) {
	if e == nil {
		return 0, 0
	}
	dbMu.RLock()
	ready, handle := dbReady, dbw
	dbMu.RUnlock()
	if !ready || handle == nil {
		return 0, 0
	}
	since := time.Now().Unix() - 24*60*60
	var total, success int64
	err := handle.QueryRow(`SELECT COUNT(*),
        COALESCE(SUM(CASE WHEN status=200 THEN 1 ELSE 0 END),0)
        FROM requests WHERE ts >= ?`, since).Scan(&total, &success)
	if err != nil || total == 0 {
		return 0, 0
	}
	return total, float64(success) / float64(total)
}

// Secrets returns every credential the engine stores, for Hub log redaction:
// full account cookie strings and proxy URLs that embed a password.
func (e *Engine) Secrets() []string {
	out := make([]string, 0, 16)
	seen := make(map[string]struct{}, 16)
	add := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		if _, dup := seen[v]; dup {
			return
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	for _, a := range accountList() {
		add(a.Cookie)
		for _, part := range strings.Split(a.Cookie, ";") {
			if _, value, ok := strings.Cut(part, "="); ok {
				if len(strings.TrimSpace(value)) >= 8 {
					add(strings.TrimSpace(value))
				}
			}
		}
	}
	for _, p := range listProxies() {
		if strings.Contains(p.URL, "@") {
			add(p.URL)
			if _, cred, ok := strings.Cut(p.URL, "://"); ok {
				if userinfo, _, ok := strings.Cut(cred, "@"); ok {
					if _, pass, ok := strings.Cut(userinfo, ":"); ok && pass != "" {
						add(pass)
					}
				}
			}
		}
	}
	add(kvGet("google_cookie"))
	return out
}

// modelCapability classifies a model for the Hub model listing.
func modelCapability(mc ModelConfig) string {
	switch mc.Tool {
	case toolImage:
		if mc.ToolOption == toolOptionGIF {
			return "gif"
		}
		return "image"
	case toolMusic:
		return "music"
	case toolVideo:
		return "video"
	case toolCanvas:
		return "canvas"
	}
	if mc.Thinking || mc.ThinkWire > 0 {
		return "thinking"
	}
	return "text"
}

// buildGatewayHandler mirrors upstream app.go's mux minus requireAPIKey: the Hub
// authenticated the caller and applied its provider scope before forwarding.
func (e *Engine) buildGatewayHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodOptions:
			handleOptions(w, r)
		case http.MethodGet:
			handleModels(w, r)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodOptions:
			handleOptions(w, r)
		case http.MethodPost:
			handleChatCompletions(w, r)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})
	mux.HandleFunc("/v1/responses", func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodOptions:
			handleOptions(w, r)
		case http.MethodPost:
			handleResponses(w, r)
		default:
			writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		}
	})
	// OpenAI(Sora)-shaped async video generation.
	mux.HandleFunc("/v1/videos", handleCreateVideo)
	mux.HandleFunc("/v1/videos/", handleVideoItem)
	// Google native Gemini API shape (/v1beta/models/{model}:generateContent ...).
	mux.HandleFunc("/v1beta/models", handleGeminiModels)
	mux.HandleFunc("/v1beta/models/", handleGeminiModelItem)
	mux.HandleFunc("/v1/models/", handleV1GeminiAction) // google-genai 3.x defaults to v1
	// MCP over HTTP (Streamable HTTP), same process and port.
	mux.HandleFunc("/mcp", handleMCPHTTP)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			handleRoot(w, r)
			return
		}
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "not found"})
	})
	return mux
}

// adminRoute maps a provider-relative admin path onto upstream's /admin/api/*
// route and reports which write operations must refresh the Hub redactor.
func adminRoute(path string) (rewritten string, handler http.HandlerFunc, write bool, ok bool) {
	switch {
	case path == "/models":
		// Upstream has no /admin/api/models: the catalog is served from /v1/models,
		// but the Hub admin surface expects a provider-relative /models.
		return path, handleAdminModels, false, true
	case path == "/cookies/sync":
		return "/admin/api/cookies/sync", handleAdminCookieSync, true, true
	case path == "/cookies/check-all":
		return "/admin/api/cookies/check-all", handleAdminCookieCheckAll, true, true
	case path == "/cookies/dead":
		return "/admin/api/cookies/dead", handleAdminCookieDead, true, true
	case path == "/cookies" || strings.HasPrefix(path, "/cookies/"):
		rewritten = "/admin/api" + path
		if len(path) > len("/cookies") {
			return rewritten, handleAdminCookieItem, true, true
		}
		return rewritten, handleAdminCookies, true, true
	case path == "/proxies":
		return "/admin/api" + path, handleAdminProxiesEmbedded, true, true
	case path == "/proxies/probe":
		return "/admin/api" + path, handleAdminProxiesProbeEmbedded, false, true
	case strings.HasPrefix(path, "/proxies/"):
		return "/admin/api" + path, handleAdminProxyItem, true, true
	}

	exact := map[string]struct {
		handler http.HandlerFunc
		write   bool
	}{
		"/stats":       {handleAdminStats, false},
		"/timeseries":  {handleAdminTimeseries, false},
		"/requests":    {handleAdminRequests, false},
		"/usage":       {handleAdminUsage, false},
		"/config":      {handleAdminConfig, true},
		"/test":        {handleAdminTest, false},
		"/video-quota": {handleAdminVideoQuota, false},
		"/quota":       {handleAdminQuota, false},
		"/logs":        {handleAdminLogs, true},
	}
	route, found := exact[path]
	if !found {
		return "", nil, false, false
	}
	return "/admin/api" + path, route.handler, route.write, true
}

// handleAdminModels answers the provider-relative /models route.
func handleAdminModels(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	if globalEngine == nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "engine is not started"})
		return
	}
	models := globalEngine.Models()
	writeJSON(w, http.StatusOK, map[string]interface{}{
		"items": models,
		"total": len(models),
	})
}

var geminiProxyProbeSem = make(chan struct{}, 2)

func maskProxyUserinfo(s string) string {
	return security.ScrubURLCredentials(s)
}

func maskedGeminiProxiesWithIntel() []Proxy {
	proxies := listProxies()
	items := make([]Proxy, 0, len(proxies))
	for _, p := range proxies {
		p.Intel = lookupGeminiProxyIntel(p.URL)
		p.URL = security.ScrubURLCredentials(p.URL)
		p.LastError = security.ScrubURLCredentials(p.LastError)
		items = append(items, p)
	}
	return items
}

// handleAdminProxiesEmbedded answers GET /proxies with proxy credentials masked;
// every other method is delegated to the upstream handler unchanged.
func handleAdminProxiesEmbedded(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		handleAdminProxies(w, r)
		return
	}
	writeJSON(w, http.StatusOK, map[string]interface{}{"items": maskedGeminiProxiesWithIntel()})
}

// handleAdminProxiesProbeEmbedded probes one, selected, or all enabled Gemini
// proxies concurrently through proxyintel and returns the updated masked list.
func handleAdminProxiesProbeEmbedded(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "method not allowed"})
		return
	}
	var input struct {
		IDs []int64 `json:"ids"`
	}
	if r.Body != nil {
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
		if err != nil {
			var maxErr *http.MaxBytesError
			if errors.As(err, &maxErr) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]string{"error": "request body exceeds 64 KiB"})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "failed reading request body"})
			return
		}
		if len(strings.TrimSpace(string(body))) > 0 {
			if err := json.Unmarshal(body, &input); err != nil {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "bad json"})
				return
			}
		}
	}

	select {
	case geminiProxyProbeSem <- struct{}{}:
		defer func() { <-geminiProxyProbeSem }()
	default:
		writeJSON(w, http.StatusTooManyRequests, map[string]string{"error": "too many concurrent proxy probes"})
		return
	}

	var idSet map[int64]struct{}
	if len(input.IDs) > 0 {
		idSet = make(map[int64]struct{}, len(input.IDs))
		for _, id := range input.IDs {
			if id > 0 {
				idSet[id] = struct{}{}
			}
		}
	}

	var targets []Proxy
	for _, p := range listProxies() {
		if p.Trashed {
			continue
		}
		if len(idSet) > 0 {
			if _, ok := idSet[p.ID]; ok {
				targets = append(targets, p)
			}
			continue
		}
		if p.Enabled {
			targets = append(targets, p)
		}
	}

	store := proxyIntelStore.Load()
	if store == nil {
		store = proxyintel.NewStore(proxyintel.Options{})
		proxyIntelStore.CompareAndSwap(nil, store)
		store = proxyIntelStore.Load()
	}

	if len(targets) > 0 && store != nil {
		concurrency := min(8, len(targets))
		jobs := make(chan Proxy, len(targets))
		for _, t := range targets {
			jobs <- t
		}
		close(jobs)

		var wg sync.WaitGroup
		for i := 0; i < concurrency; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for p := range jobs {
					if r.Context().Err() != nil {
						return
					}
					probeCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
					_ = store.Inspect(probeCtx, p.URL)
					cancel()
				}
			}()
		}
		wg.Wait()
	}

	writeJSON(w, http.StatusOK, map[string]interface{}{"items": maskedGeminiProxiesWithIntel()})
}

func (e *Engine) buildAdminHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		rewritten, handler, write, ok := adminRoute(path)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "admin endpoint not found"})
			return
		}
		// The upstream handlers parse ids by stripping "/admin/api/cookies/" and
		// "/admin/api/proxies/", so the path must be rewritten before the call.
		r2 := r.Clone(r.Context())
		r2.URL.Path = rewritten
		r2.URL.RawPath = ""

		if !write {
			handler(w, r2)
			return
		}
		rec := &mutationRecorder{ResponseWriter: w, status: http.StatusOK}
		handler(rec, r2)
		if rec.status < http.StatusBadRequest {
			e.notifyMutated()
		}
	})
}

// notifyMutated invokes the Hub callback after a successful write.
func (e *Engine) notifyMutated() {
	if e == nil || e.opts.OnMutate == nil {
		return
	}
	func() {
		defer func() {
			if rec := recover(); rec != nil {
				logf("[engine] OnMutate panicked: %v", rec)
			}
		}()
		e.opts.OnMutate()
	}()
}

// mutationRecorder captures the status code of a write without buffering the body.
type mutationRecorder struct {
	http.ResponseWriter
	status int
}

func (m *mutationRecorder) WriteHeader(code int) {
	m.status = code
	m.ResponseWriter.WriteHeader(code)
}

func (m *mutationRecorder) Write(p []byte) (int, error) {
	return m.ResponseWriter.Write(p)
}

func (m *mutationRecorder) Flush() {
	if fl, ok := m.ResponseWriter.(http.Flusher); ok {
		fl.Flush()
	}
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (m *mutationRecorder) Unwrap() http.ResponseWriter { return m.ResponseWriter }

// MarshalModels is a small helper for callers that need the raw JSON payload.
func (e *Engine) MarshalModels() ([]byte, error) {
	return json.Marshal(e.Models())
}
