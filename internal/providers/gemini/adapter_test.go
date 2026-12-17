package gemini

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"

	"unified2api/internal/hub"
	"unified2api/internal/providers/gemini/engine"
	"unified2api/internal/security"
)

// newGeminiTestStore creates a ConfigStore backed by a temp data directory, with
// the Gemini provider entry either enabled or disabled.
func newGeminiTestStore(t *testing.T, enabled bool) *hub.ConfigStore {
	t.Helper()
	dir := t.TempDir()
	store, err := hub.SaveInitialConfig(filepath.Join(dir, "config.json"), hub.RootConfig{
		Version: 1,
		Hub: hub.HubConfig{
			DataDir: dir,
			Auth:    hub.AuthConfig{Username: "admin", Password: "secret-password-123", SessionTTLMinutes: 60},
		},
		Providers: map[hub.ProviderID]hub.ProviderEntry{
			"gemini": {Enabled: enabled, Config: json.RawMessage(`{}`)},
		},
	}, security.NewRedactor())
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}
	return store
}

// openGeminiTestDB opens the engine's SQLite file with the same pragmas for
// seeding and asserting rows in integration-style tests.
func openGeminiTestDB(t *testing.T, path string) *sql.DB {
	t.Helper()
	dsn := fmt.Sprintf("file:%s?_pragma=journal_mode(WAL)&_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)", path)
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		t.Fatalf("open engine database: %v", err)
	}
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func shutdownGeminiProvider(t *testing.T, p *Provider) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := p.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
}

func TestProviderIdentityAndUpstreamRepoMetadata(t *testing.T) {
	store := newGeminiTestStore(t, false)
	p, err := NewProvider(store, nil)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}

	if p.ID() != "gemini" {
		t.Fatalf("ID() = %q, want gemini", p.ID())
	}
	if p.Name() != "Gemini" {
		t.Fatalf("Name() = %q, want \"Gemini\"", p.Name())
	}
	if p.MaxBodyBytes() != 64<<20 {
		t.Fatalf("MaxBodyBytes() = %d, want 64 MiB", p.MaxBodyBytes())
	}
	if p.Enabled() {
		t.Fatal("disabled provider entry must report Enabled() = false")
	}
	if secrets := p.Secrets(); len(secrets) != 0 {
		t.Fatalf("Secrets() before engine start = %v, want empty", secrets)
	}

	repo := p.UpstreamRepo()
	if repo.ProviderID != "gemini" || repo.ProviderName != "Gemini" {
		t.Fatalf("upstream repo provider = (%q, %q), want (gemini, Gemini)", repo.ProviderID, repo.ProviderName)
	}
	if repo.Repo != "zexadev/gemini-web2api-go" || repo.RepoURL != "https://github.com/zexadev/gemini-web2api-go" {
		t.Fatalf("upstream repo identity = (%q, %q)", repo.Repo, repo.RepoURL)
	}
	if repo.Branch != "main" {
		t.Fatalf("upstream repo branch = %q, want main", repo.Branch)
	}
	if repo.EmbeddedVersion != engine.Version || engine.Version != "4.36.0" {
		t.Fatalf("EmbeddedVersion = %q (engine.Version=%q), want 4.36.0", repo.EmbeddedVersion, engine.Version)
	}
	if repo.EmbeddedCommit != "5403f8acefb9413930d49c1d9e6affdba3fc916d" {
		t.Fatalf("EmbeddedCommit = %q, want pinned upstream commit", repo.EmbeddedCommit)
	}

	shutdownGeminiProvider(t, p)
}

// TestRegisterGatewayRoutesKeepsModelsCollection proves the provider never
// shadows the Hub's aggregated GET /v1/models while still claiming every
// Google-genai subtree route.
func TestRegisterGatewayRoutesKeepsModelsCollection(t *testing.T) {
	store := newGeminiTestStore(t, false)
	p, err := NewProvider(store, nil)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}

	mux := http.NewServeMux()
	sentinelHit := false
	mux.Handle("/v1/models", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		sentinelHit = true
		w.WriteHeader(http.StatusTeapot)
	}))
	p.RegisterGatewayRoutes(mux)

	cases := map[string]string{
		"/v1/models":     "/v1/models",
		"/v1beta/models": "/v1beta/models",
		"/v1beta/models/gemini-3-pro-preview:generateContent": "/v1beta/models/",
		"/v1/models/gemini-3-pro-preview:generateContent":     "/v1/models/",
		"/v1/videos":   "/v1/videos",
		"/v1/videos/1": "/v1/videos/",
		"/mcp":         "/mcp",
	}
	for path, wantPattern := range cases {
		_, pattern := mux.Handler(httptest.NewRequest(http.MethodPost, path, nil))
		if pattern != wantPattern {
			t.Fatalf("%s matched pattern %q, want %q", path, pattern, wantPattern)
		}
	}

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/models", nil))
	if !sentinelHit || rec.Code != http.StatusTeapot {
		t.Fatalf("exact /v1/models was shadowed by the provider (hit=%v code=%d)", sentinelHit, rec.Code)
	}

	shutdownGeminiProvider(t, p)
}

// TestLegacyAIStudioConfigBootsAndIgnoresOldKeys covers the migration path: an
// existing data/config.json that still holds the old AI Studio {"keys":[...]}
// payload must boot without error, and those keys must never reach the engine.
func TestLegacyAIStudioConfigBootsAndIgnoresOldKeys(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	legacy := `{
		"version": 1,
		"hub": {"data_dir": ".", "auth": {"username": "admin", "password": "secret-password-123", "session_ttl_minutes": 60}},
		"providers": {
			"gemini": {
				"enabled": false,
				"config": {
					"strategy": "fill_first",
					"keys": [{"id": "old", "name": "AI Studio", "api_key": "AIzaLegacyStudioKey1234567890"}]
				}
			}
		}
	}`
	if err := os.WriteFile(cfgPath, []byte(legacy), 0o600); err != nil {
		t.Fatalf("write legacy config: %v", err)
	}
	store, err := hub.NewConfigStore(cfgPath, security.NewRedactor())
	if err != nil {
		t.Fatalf("legacy config must load: %v", err)
	}

	p, err := NewProvider(store, nil)
	if err != nil {
		t.Fatalf("NewProvider on legacy config: %v", err)
	}
	if p.Enabled() {
		t.Fatal("legacy entry is disabled; Enabled() must stay false")
	}
	ctx := context.Background()
	if models, err := p.Models(ctx); err != nil || len(models) != 0 {
		t.Fatalf("disabled provider Models() = (%v, %v), want empty", models, err)
	}
	if p.HandlesModel(ctx, "gemini-3-pro-preview") {
		t.Fatal("disabled provider must not claim models")
	}
	for _, secret := range p.Secrets() {
		if strings.Contains(secret, "AIzaLegacyStudioKey") {
			t.Fatalf("legacy AI Studio key leaked into engine secrets: %q", secret)
		}
	}

	// Turning the provider on must boot a clean engine, not replay the old keys.
	if err := store.SetProviderEnabled("gemini", true); err != nil {
		t.Fatalf("SetProviderEnabled: %v", err)
	}
	if !p.Enabled() {
		t.Fatal("Enabled() must be true after the Hub toggle")
	}
	if p.engineOrNil() == nil {
		t.Fatal("engine was not started after enabling the provider")
	}
	stats := p.Status(ctx)
	if !stats.Enabled || stats.ModelsCount == 0 {
		t.Fatalf("Status() = %+v, want enabled with models", stats)
	}
	if got := stats.Summary["accounts_total"]; got != 0 {
		t.Fatalf("accounts_total = %v, want 0 (legacy keys must not become accounts)", got)
	}
	if secrets := p.Secrets(); len(secrets) != 0 {
		t.Fatalf("fresh engine Secrets() = %v, want empty", secrets)
	}

	shutdownGeminiProvider(t, p)
}

// TestEngineLifecycleCookieSyncSecretsAndAdminModels exercises the full embedded
// lifecycle plus the provider-relative admin surface the WebUI calls.
func TestEngineLifecycleCookieSyncSecretsAndAdminModels(t *testing.T) {
	store := newGeminiTestStore(t, true)
	var mutations atomic.Int32
	p, err := NewProvider(store, func() { mutations.Add(1) })
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	t.Cleanup(func() { shutdownGeminiProvider(t, p) })

	ctx := context.Background()
	if !p.Enabled() {
		t.Fatal("enabled provider entry must report Enabled() = true")
	}
	if !engine.Running() {
		t.Fatal("Enabled() must lazily start the embedded engine")
	}

	eng := p.engineOrNil()
	if eng == nil {
		t.Fatal("engine is nil after Enabled()")
	}
	wantDB := filepath.Join(store.DataDir(), "gemini", "gemini.db")
	if eng.DataPath() != wantDB {
		t.Fatalf("DataPath() = %q, want %q", eng.DataPath(), wantDB)
	}

	models, err := p.Models(ctx)
	if err != nil || len(models) == 0 {
		t.Fatalf("Models() = (%d, %v), want a non-empty catalog", len(models), err)
	}
	if !p.HandlesModel(ctx, models[0].ID) {
		t.Fatalf("HandlesModel(%q) = false, want true", models[0].ID)
	}
	if p.HandlesModel(ctx, "definitely-not-a-gemini-model") {
		t.Fatal("HandlesModel accepted an unknown model")
	}

	status := p.Status(ctx)
	if status.Status != "degraded" || len(status.Capabilities) == 0 {
		t.Fatalf("Status() = %+v, want degraded (anonymous tier) with capabilities", status)
	}
	if status.Summary["db_path"] != wantDB {
		t.Fatalf("Status().Summary[db_path] = %v, want %q", status.Summary["db_path"], wantDB)
	}
	for _, key := range []string{"requests_24h", "success_rate", "proxies_total", "proxies_healthy"} {
		if _, ok := status.Summary[key]; !ok {
			t.Fatalf("Status().Summary missing %q: %+v", key, status.Summary)
		}
	}
	if got := status.Summary["requests_24h"]; got != int64(0) {
		t.Fatalf("requests_24h = %v (%T), want 0 on a fresh engine", got, got)
	}

	sources := p.UpstreamSources(ctx)
	if len(sources) != 1 || sources[0].Provider != "gemini" || sources[0].Endpoint != "https://gemini.google.com" {
		t.Fatalf("UpstreamSources() = %+v", sources)
	}
	if sources[0].Configured {
		t.Fatal("Configured must be false while the cookie pool is empty")
	}

	admin := p.AdminHandler(hub.AdminDeps{})
	modelsRec := httptest.NewRecorder()
	admin.ServeHTTP(modelsRec, httptest.NewRequest(http.MethodGet, "/models", nil))
	if modelsRec.Code != http.StatusOK || !strings.Contains(modelsRec.Body.String(), `"items"`) {
		t.Fatalf("GET /models = %d %s", modelsRec.Code, modelsRec.Body.String())
	}

	apiKeyRec := httptest.NewRecorder()
	admin.ServeHTTP(apiKeyRec, httptest.NewRequest(http.MethodGet, "/apikey", nil))
	if apiKeyRec.Code != http.StatusNotFound {
		t.Fatalf("GET /apikey = %d %s, want 404 (the engine must not expose its local API key)", apiKeyRec.Code, apiKeyRec.Body.String())
	}

	cookieJar := "__Secure-1PSID=psid-value; __Secure-1PSIDTS=psidts-value; OSID=osid-value; SAPISID=sapisid-secret"
	syncBody := `{"cookie":"` + cookieJar + `","label":"work","authuser":1}`
	syncRec := httptest.NewRecorder()
	admin.ServeHTTP(syncRec, httptest.NewRequest(http.MethodPost, "/cookies/sync", strings.NewReader(syncBody)))
	if syncRec.Code != http.StatusOK {
		t.Fatalf("POST /cookies/sync = %d %s", syncRec.Code, syncRec.Body.String())
	}
	var syncRes struct {
		Success bool   `json:"success"`
		ID      int64  `json:"id"`
		Action  string `json:"action"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(syncRec.Body.Bytes(), &syncRes); err != nil {
		t.Fatalf("decode sync response: %v", err)
	}
	if !syncRes.Success || syncRes.ID <= 0 || syncRes.Action != "added" {
		t.Fatalf("cookie sync response = %+v, want success/added with an id", syncRes)
	}

	dupRec := httptest.NewRecorder()
	admin.ServeHTTP(dupRec, httptest.NewRequest(http.MethodPost, "/cookies/sync", strings.NewReader(syncBody)))
	var dupRes struct {
		Success bool   `json:"success"`
		ID      int64  `json:"id"`
		Action  string `json:"action"`
	}
	if err := json.Unmarshal(dupRec.Body.Bytes(), &dupRes); err != nil {
		t.Fatalf("decode duplicate sync response: %v", err)
	}
	if !dupRes.Success || dupRes.ID != syncRes.ID || dupRes.Action != "unchanged" {
		t.Fatalf("duplicate sync response = %+v, want unchanged for id %d", dupRes, syncRes.ID)
	}
	if mutations.Load() == 0 {
		t.Fatal("OnMutate was never invoked after a successful admin write")
	}

	secrets := p.Secrets()
	if !containsSubstring(secrets, "sapisid-secret") || !containsSubstring(secrets, cookieJar) {
		t.Fatalf("Secrets() = %v, want the full cookie and its SAPISID value", secrets)
	}
	if total, enabled, _, _ := eng.AccountStats(); total != 1 || enabled != 1 {
		t.Fatalf("AccountStats() = (%d, %d), want (1, 1)", total, enabled)
	}

	if err := p.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}
	if engine.Running() {
		t.Fatal("engine still reports Running() after Shutdown")
	}
	if err := p.Shutdown(ctx); err != nil {
		t.Fatalf("second Shutdown: %v", err)
	}
}

// createGeminiTestProxy posts a proxy through the provider-relative admin surface.
func createGeminiTestProxy(t *testing.T, admin http.Handler, name, url string) int64 {
	t.Helper()
	body := fmt.Sprintf(`{"name":%q,"url":%q,"weight":1}`, name, url)
	rec := httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/proxies", strings.NewReader(body)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /proxies %s = %d %s", name, rec.Code, rec.Body.String())
	}
	var res struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("decode POST /proxies response: %v", err)
	}
	if res.ID <= 0 {
		t.Fatalf("POST /proxies %s returned id %d", name, res.ID)
	}
	return res.ID
}

// TestDisabledProviderStaysLazyAndUsesGeminiName proves a disabled provider never
// boots the engine (no SQLite file, no scheduler) and that the upstream source is
// labelled exactly "Gemini", never "Gemini Web".
func TestDisabledProviderStaysLazyAndUsesGeminiName(t *testing.T) {
	store := newGeminiTestStore(t, false)
	p, err := NewProvider(store, nil)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	t.Cleanup(func() { shutdownGeminiProvider(t, p) })

	ctx := context.Background()
	sources := p.UpstreamSources(ctx)
	if len(sources) != 1 || sources[0].Name != "Gemini" {
		t.Fatalf("UpstreamSources() = %+v, want one source named Gemini", sources)
	}
	if status := p.Status(ctx); status.Enabled || status.Status != "disabled" {
		t.Fatalf("disabled Status() = %+v, want disabled", status)
	}
	if models, err := p.Models(ctx); err != nil || len(models) != 0 {
		t.Fatalf("disabled Models() = (%v, %v), want empty", models, err)
	}
	if p.HandlesModel(ctx, "gemini-3-pro-preview") {
		t.Fatal("disabled provider must not claim models")
	}

	if engine.Running() {
		t.Fatal("a disabled provider started the embedded engine")
	}
	if _, err := os.Stat(filepath.Join(store.DataDir(), "gemini", "gemini.db")); !os.IsNotExist(err) {
		t.Fatalf("a disabled provider created the engine database: %v", err)
	}
}

// TestStatusSummaryCounts24hRequestsAndHealthyProxies seeds the engine database
// directly: two successes and one failure inside the 24h window plus one old row,
// and two proxies of which one is disabled.
func TestStatusSummaryCounts24hRequestsAndHealthyProxies(t *testing.T) {
	store := newGeminiTestStore(t, true)
	p, err := NewProvider(store, nil)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	t.Cleanup(func() { shutdownGeminiProvider(t, p) })
	if !p.Enabled() {
		t.Fatal("enabled provider entry must report Enabled() = true")
	}

	admin := p.AdminHandler(hub.AdminDeps{})
	createGeminiTestProxy(t, admin, "healthy", "http://user:secret-one@127.0.0.1:9")
	disabledID := createGeminiTestProxy(t, admin, "disabled", "socks5://user:secret-two@127.0.0.1:9")
	toggleRec := httptest.NewRecorder()
	admin.ServeHTTP(toggleRec, httptest.NewRequest(http.MethodPost, fmt.Sprintf("/proxies/%d/toggle", disabledID), nil))
	if toggleRec.Code != http.StatusOK {
		t.Fatalf("POST /proxies/%d/toggle = %d %s", disabledID, toggleRec.Code, toggleRec.Body.String())
	}

	db := openGeminiTestDB(t, filepath.Join(store.DataDir(), "gemini", "gemini.db"))
	now := time.Now().Unix()
	for _, httpStatus := range []int{200, 200, 500} {
		if _, err := db.Exec(`INSERT INTO requests (ts, model, status, total_ms, prompt_chars, response_chars, prompt_tokens, output_tokens)
			VALUES (?,?,?,?,?,?,?,?)`, now, "gemini-3-pro-preview", httpStatus, 10, 2, 2, 2, 2); err != nil {
			t.Fatalf("insert request row: %v", err)
		}
	}
	if _, err := db.Exec(`INSERT INTO requests (ts, model, status, total_ms, prompt_chars, response_chars, prompt_tokens, output_tokens)
		VALUES (?,?,?,?,?,?,?,?)`, now-48*3600, "gemini-3-pro-preview", 200, 10, 2, 2, 2, 2); err != nil {
		t.Fatalf("insert old request row: %v", err)
	}

	status := p.Status(context.Background())
	if got, ok := status.Summary["requests_24h"].(int64); !ok || got != 3 {
		t.Fatalf("requests_24h = %v (%T), want int64(3)", status.Summary["requests_24h"], status.Summary["requests_24h"])
	}
	if rate, ok := status.Summary["success_rate"].(float64); !ok || math.Abs(rate-2.0/3.0) > 1e-9 {
		t.Fatalf("success_rate = %v (%T), want 2/3", status.Summary["success_rate"], status.Summary["success_rate"])
	}
	if got, ok := status.Summary["proxies_total"].(int); !ok || got != 2 {
		t.Fatalf("proxies_total = %v (%T), want 2", status.Summary["proxies_total"], status.Summary["proxies_total"])
	}
	if got, ok := status.Summary["proxies_healthy"].(int); !ok || got != 1 {
		t.Fatalf("proxies_healthy = %v (%T), want 1", status.Summary["proxies_healthy"], status.Summary["proxies_healthy"])
	}
}

// TestAdminProxyListMasksCredentials keeps proxy passwords out of the admin API,
// both in the proxy URL and in a stored error that quotes it.
func TestAdminProxyListMasksCredentials(t *testing.T) {
	store := newGeminiTestStore(t, true)
	p, err := NewProvider(store, nil)
	if err != nil {
		t.Fatalf("NewProvider: %v", err)
	}
	t.Cleanup(func() { shutdownGeminiProvider(t, p) })
	if !p.Enabled() {
		t.Fatal("enabled provider entry must report Enabled() = true")
	}

	const secret = "proxy-super-secret"
	admin := p.AdminHandler(hub.AdminDeps{})
	id := createGeminiTestProxy(t, admin, "masked", "http://user:"+secret+"@127.0.0.1:9")

	db := openGeminiTestDB(t, filepath.Join(store.DataDir(), "gemini", "gemini.db"))
	lastError := "dial http://user:" + secret + "@127.0.0.1:9 failed"
	if _, err := db.Exec(`UPDATE proxies SET last_error=? WHERE id=?`, lastError, id); err != nil {
		t.Fatalf("seed proxy last_error: %v", err)
	}
	// Creating another proxy reloads the in-memory pool, picking up the seeded error.
	createGeminiTestProxy(t, admin, "reload", "http://user:"+secret+"@127.0.0.1:10")

	rec := httptest.NewRecorder()
	admin.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/proxies", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /proxies = %d %s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("GET /proxies leaked a proxy credential: %s", rec.Body.String())
	}

	var out struct {
		Items []struct {
			ID        int64  `json:"id"`
			URL       string `json:"url"`
			LastError string `json:"last_error"`
		} `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode GET /proxies: %v", err)
	}
	var found bool
	for _, item := range out.Items {
		if item.ID != id {
			continue
		}
		found = true
		if item.URL != "http://***@127.0.0.1:9" {
			t.Fatalf("masked url = %q, want http://***@127.0.0.1:9", item.URL)
		}
		if !strings.Contains(item.LastError, "***@127.0.0.1:9") {
			t.Fatalf("masked last_error = %q, want credential replaced", item.LastError)
		}
	}
	if !found {
		t.Fatalf("proxy id %d missing from GET /proxies: %s", id, rec.Body.String())
	}
}

func containsSubstring(values []string, want string) bool {
	for _, v := range values {
		if strings.Contains(v, want) {
			return true
		}
	}
	return false
}

func TestBuildOpenAIChatRequestFromAnthropic(t *testing.T) {
	raw := `{
		"model": "claude-sonnet-4-5",
		"max_tokens": 256,
		"temperature": 0.2,
		"top_p": 0.9,
		"stop_sequences": ["END"],
		"stream": true,
		"system": [{"type": "text", "text": "You are helpful"}],
		"tools": [{
			"name": "lookup",
			"description": "look something up",
			"input_schema": {"type": "object", "properties": {"q": {"type": "string"}}}
		}],
		"tool_choice": {"type": "tool", "name": "lookup"},
		"metadata": {"user_id": "user-1"},
		"messages": [
			{"role": "user", "content": "hi"},
			{"role": "assistant", "content": [
				{"type": "text", "text": "let me check"},
				{"type": "tool_use", "id": "toolu_1", "name": "lookup", "input": {"q": "x"}}
			]},
			{"role": "user", "content": [
				{"type": "tool_result", "tool_use_id": "toolu_1", "content": [{"type": "text", "text": "result-text"}]},
				{"type": "text", "text": "thanks"}
			]}
		]
	}`
	var in anthropicRequest
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		t.Fatalf("decode anthropic request: %v", err)
	}
	payload, err := buildOpenAIChatRequest(&in, "gemini-3-pro-preview")
	if err != nil {
		t.Fatalf("buildOpenAIChatRequest: %v", err)
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	var got struct {
		Model      string         `json:"model"`
		Stream     bool           `json:"stream"`
		MaxTokens  int            `json:"max_tokens"`
		User       string         `json:"user"`
		Stop       []string       `json:"stop"`
		StreamOpts map[string]any `json:"stream_options"`
		ToolChoice map[string]any `json:"tool_choice"`
		Messages   []struct {
			Role       string          `json:"role"`
			Content    json.RawMessage `json:"content"`
			ToolCallID string          `json:"tool_call_id"`
			ToolCalls  []struct {
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"messages"`
		Tools []struct {
			Type     string `json:"type"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(encoded, &got); err != nil {
		t.Fatalf("decode payload: %v", err)
	}

	if got.Model != "gemini-3-pro-preview" || !got.Stream || got.MaxTokens != 256 || got.User != "user-1" {
		t.Fatalf("payload header mismatch: %+v", got)
	}
	if len(got.Stop) != 1 || got.Stop[0] != "END" {
		t.Fatalf("stop = %v, want [END]", got.Stop)
	}
	if got.StreamOpts["include_usage"] != true {
		t.Fatalf("stream_options = %v, want include_usage=true", got.StreamOpts)
	}
	if got.ToolChoice["type"] != "function" {
		t.Fatalf("tool_choice = %v, want a function choice", got.ToolChoice)
	}

	roles := make([]string, 0, len(got.Messages))
	for _, m := range got.Messages {
		roles = append(roles, m.Role)
	}
	wantRoles := []string{"system", "user", "assistant", "tool", "user"}
	if strings.Join(roles, ",") != strings.Join(wantRoles, ",") {
		t.Fatalf("roles = %v, want %v", roles, wantRoles)
	}

	var systemText, assistantText, toolResult, trailingText string
	_ = json.Unmarshal(got.Messages[0].Content, &systemText)
	_ = json.Unmarshal(got.Messages[2].Content, &assistantText)
	_ = json.Unmarshal(got.Messages[3].Content, &toolResult)
	_ = json.Unmarshal(got.Messages[4].Content, &trailingText)
	if systemText != "You are helpful" || assistantText != "let me check" || toolResult != "result-text" || trailingText != "thanks" {
		t.Fatalf("content mismatch: system=%q assistant=%q tool=%q trailing=%q", systemText, assistantText, toolResult, trailingText)
	}
	if got.Messages[3].ToolCallID != "toolu_1" {
		t.Fatalf("tool_call_id = %q, want toolu_1", got.Messages[3].ToolCallID)
	}
	if len(got.Messages[2].ToolCalls) != 1 || got.Messages[2].ToolCalls[0].Function.Name != "lookup" ||
		got.Messages[2].ToolCalls[0].Function.Arguments != `{"q": "x"}` {
		t.Fatalf("assistant tool_calls = %+v", got.Messages[2].ToolCalls)
	}
	if len(got.Tools) != 1 || got.Tools[0].Type != "function" || got.Tools[0].Function.Name != "lookup" {
		t.Fatalf("tools = %+v", got.Tools)
	}
}

func TestWriteAnthropicResponseFromOpenAI(t *testing.T) {
	body := []byte(`{
		"id": "chatcmpl-1",
		"model": "gemini-3-pro-preview",
		"choices": [{
			"message": {
				"content": "answer",
				"reasoning_content": "thinking text",
				"tool_calls": [{"id": "call_1", "type": "function", "function": {"name": "lookup", "arguments": "{\"q\":\"x\"}"}}]
			},
			"finish_reason": "tool_calls"
		}],
		"usage": {"prompt_tokens": 11, "completion_tokens": 7}
	}`)
	rec := httptest.NewRecorder()
	writeAnthropicFromOpenAI(rec, http.StatusOK, body, "fallback-model")

	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "application/json" {
		t.Fatalf("response = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	var out struct {
		Type    string `json:"type"`
		Role    string `json:"role"`
		Model   string `json:"model"`
		Content []struct {
			Type     string          `json:"type"`
			Text     string          `json:"text"`
			Thinking string          `json:"thinking"`
			ID       string          `json:"id"`
			Name     string          `json:"name"`
			Input    json.RawMessage `json:"input"`
		} `json:"content"`
		StopReason string `json:"stop_reason"`
		Usage      struct {
			InputTokens  int `json:"input_tokens"`
			OutputTokens int `json:"output_tokens"`
		} `json:"usage"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if out.Type != "message" || out.Role != "assistant" || out.Model != "gemini-3-pro-preview" {
		t.Fatalf("envelope = (%q, %q, %q)", out.Type, out.Role, out.Model)
	}
	if len(out.Content) != 3 {
		t.Fatalf("content blocks = %d, want thinking+text+tool_use: %s", len(out.Content), rec.Body.String())
	}
	if out.Content[0].Type != "thinking" || out.Content[0].Thinking != "thinking text" {
		t.Fatalf("block 0 = %+v, want thinking", out.Content[0])
	}
	if out.Content[1].Type != "text" || out.Content[1].Text != "answer" {
		t.Fatalf("block 1 = %+v, want text", out.Content[1])
	}
	if out.Content[2].Type != "tool_use" || out.Content[2].ID != "call_1" || out.Content[2].Name != "lookup" {
		t.Fatalf("block 2 = %+v, want tool_use", out.Content[2])
	}
	if string(out.Content[2].Input) != `{"q":"x"}` {
		t.Fatalf("tool input = %s, want {\"q\":\"x\"}", out.Content[2].Input)
	}
	if out.StopReason != "tool_use" {
		t.Fatalf("stop_reason = %q, want tool_use", out.StopReason)
	}
	if out.Usage.InputTokens != 11 || out.Usage.OutputTokens != 7 {
		t.Fatalf("usage = %+v, want 11/7", out.Usage)
	}
}

func TestWriteAnthropicErrorFromOpenAI(t *testing.T) {
	rec := httptest.NewRecorder()
	writeAnthropicFromOpenAI(rec, http.StatusTooManyRequests, []byte(`{"error":{"message":"rate limited","type":"rate_limit"}}`), "m")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}
	var out struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode error body: %v", err)
	}
	if out.Type != "error" || out.Error.Type != "rate_limit_error" || out.Error.Message != "rate limited" {
		t.Fatalf("error envelope = %+v", out)
	}
}

func TestStreamRelayEmitsAnthropicThinkingTextAndToolUse(t *testing.T) {
	rec := httptest.NewRecorder()
	relay := newStreamRelay(rec, "gemini-3-pro-preview")

	chunks := []string{
		`data: {"model":"gemini-3-pro-preview","choices":[{"delta":{"role":"assistant"}}]}` + "\n\n",
		`data: {"choices":[{"delta":{"reasoning_content":"think-1"}}]}` + "\n\n",
		`data: {"choices":[{"delta":{"content":"hello"}}]}` + "\n\n",
		`data: {"choices":[{"delta":{"tool_calls":[{"id":"call_9","type":"function","function":{"name":"do","arguments":"{\"a\":1}"}}]},"finish_reason":"tool_calls"}]}` + "\n\n",
		`data: {"choices":[],"usage":{"prompt_tokens":5,"completion_tokens":9}}` + "\n\n",
		"data: [DONE]\n\n",
	}
	for _, chunk := range chunks {
		if _, err := relay.Write([]byte(chunk)); err != nil {
			t.Fatalf("relay write: %v", err)
		}
	}
	relay.finish()

	if rec.Code != http.StatusOK || rec.Header().Get("Content-Type") != "text/event-stream" {
		t.Fatalf("stream header = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
	body := rec.Body.String()
	for _, want := range []string{
		"event: message_start",
		`"type":"thinking"`,
		`"type":"thinking_delta"`,
		`"thinking":"think-1"`,
		`"type":"text"`,
		`"type":"text_delta"`,
		`"text":"hello"`,
		`"type":"tool_use"`,
		`"id":"call_9"`,
		`"name":"do"`,
		`"type":"input_json_delta"`,
		`"partial_json":"{\"a\":1}"`,
		`"type":"content_block_stop"`,
		`"stop_reason":"tool_use"`,
		`"input_tokens":5`,
		`"output_tokens":9`,
		"event: message_stop",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("stream body missing %q:\n%s", want, body)
		}
	}
	if idxStart, idxStop := strings.Index(body, "event: message_start"), strings.LastIndex(body, "event: message_stop"); idxStart < 0 || idxStop < idxStart {
		t.Fatalf("message_start/message_stop order is wrong:\n%s", body)
	}
	if strings.Count(body, "event: message_stop") != 1 {
		t.Fatalf("message_stop emitted %d times, want 1:\n%s", strings.Count(body, "event: message_stop"), body)
	}
}

func TestAnthropicBridgeRejectsInvalidRequests(t *testing.T) {
	b := newAnthropicBridge(func() http.Handler { return http.NotFoundHandler() })

	methodRec := httptest.NewRecorder()
	b.serve(methodRec, httptest.NewRequest(http.MethodGet, "/v1/messages", nil), nil)
	if methodRec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET /v1/messages = %d, want 405", methodRec.Code)
	}

	emptyRec := httptest.NewRecorder()
	b.serve(emptyRec, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{"model":"claude-sonnet-4-5","messages":[]}`)), nil)
	if emptyRec.Code != http.StatusBadRequest || !strings.Contains(emptyRec.Body.String(), "messages must not be empty") {
		t.Fatalf("empty messages = %d %s", emptyRec.Code, emptyRec.Body.String())
	}

	badJSONRec := httptest.NewRecorder()
	b.serve(badJSONRec, httptest.NewRequest(http.MethodPost, "/gemini/v1/messages", strings.NewReader(`{`)), nil)
	if badJSONRec.Code != http.StatusBadRequest || !strings.Contains(badJSONRec.Body.String(), "invalid JSON") {
		t.Fatalf("bad JSON = %d %s", badJSONRec.Code, badJSONRec.Body.String())
	}
}

func TestAnthropicBridgeMapsThinkingToReasoningEffort(t *testing.T) {
	baseMsgs := []anthropicMessage{{Role: "user", Content: json.RawMessage(`"hello"`)}}
	for _, tc := range []struct {
		name     string
		thinking *anthropicThinking
		want     string
		wantSet  bool
	}{
		{"nil", nil, "", false},
		{"disabled", &anthropicThinking{Type: "disabled"}, "none", true},
		{"enabled_with_budget", &anthropicThinking{Type: "enabled", BudgetTokens: 2048}, "high", true},
		{"adaptive", &anthropicThinking{Type: "adaptive"}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req, err := buildOpenAIChatRequest(&anthropicRequest{
				Model:    "gemini-4-hydrogen",
				Messages: baseMsgs,
				Thinking: tc.thinking,
			}, "gemini-4-hydrogen")
			if err != nil {
				t.Fatalf("buildOpenAIChatRequest: %v", err)
			}
			got, ok := req["reasoning_effort"]
			if ok != tc.wantSet {
				t.Fatalf("reasoning_effort present=%v (val=%v), want present=%v", ok, got, tc.wantSet)
			}
			if tc.wantSet && got != tc.want {
				t.Fatalf("reasoning_effort = %q, want %q", got, tc.want)
			}
		})
	}
}
