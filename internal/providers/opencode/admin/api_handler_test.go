package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"unified2api/internal/hub"
	"unified2api/internal/providers/opencode/config"
	"unified2api/internal/providers/opencode/gateway"
	"unified2api/internal/providers/opencode/telemetry"
	"unified2api/internal/proxyintel"
)

func TestAPIHandlerStrippedRoutesAndRevealVerification(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "opencode", "config.json")
	cfg := config.DefaultConfig()
	cfg.Anonymous = true
	cfg.ZenKeys = []string{"sk-zen-secret-123456"}
	cfg.WebUI.Enabled = false

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	monitor := telemetry.Monitor()
	logs := telemetry.LogHub(100)
	ctl, err := gateway.RuntimeManagerWithOptions(ctx, gateway.RuntimeOptions{
		SidecarPrefix: prefix,
		Persist:       func(config.Config) error { return nil },
		Reload:        func() (config.Config, error) { return cfg, nil },
	}, cfg, logger, monitor, logs, config.SecretRedactor(), &slog.LevelVar{}, nil)
	if err != nil {
		t.Fatalf("RuntimeManagerWithOptions: %v", err)
	}
	defer ctl.Shutdown()

	srv := New(ctl, monitor, logs, logger)
	handler := srv.APIHandler(hub.AdminDeps{
		VerifyPassword: func(pw string) bool { return pw == "hub-master-password" },
	})

	// Stripped /config works without standalone opencode cookie.
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/config", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /config = %d, want 200: %s", rec.Code, rec.Body.String())
	}

	// Reveal rejects wrong password via deps.VerifyPassword and accepts correct one.
	badRec := httptest.NewRecorder()
	badReq := httptest.NewRequest(http.MethodPost, "/config/reveal", bytes.NewReader([]byte(`{"password":"wrong"}`)))
	handler.ServeHTTP(badRec, badReq)
	if badRec.Code != http.StatusForbidden {
		t.Fatalf("POST /config/reveal wrong password = %d, want 403", badRec.Code)
	}

	okRec := httptest.NewRecorder()
	okReq := httptest.NewRequest(http.MethodPost, "/config/reveal", bytes.NewReader([]byte(`{"password":"hub-master-password"}`)))
	handler.ServeHTTP(okRec, okReq)
	if okRec.Code != http.StatusOK {
		t.Fatalf("POST /config/reveal = %d, want 200: %s", okRec.Code, okRec.Body.String())
	}
	var revealed struct {
		ZenKeys []string `json:"zen_keys"`
	}
	if err := json.Unmarshal(okRec.Body.Bytes(), &revealed); err != nil || len(revealed.ZenKeys) != 1 || revealed.ZenKeys[0] != "sk-zen-secret-123456" {
		t.Fatalf("unexpected reveal payload: %s", okRec.Body.String())
	}

	// Unknown route returns JSON 404 without setting conflicting CSP header.
	nfRec := httptest.NewRecorder()
	handler.ServeHTTP(nfRec, httptest.NewRequest(http.MethodGet, "/missing", nil))
	if nfRec.Code != http.StatusNotFound || nfRec.Header().Get("Content-Security-Policy") != "" {
		t.Fatalf("expected JSON 404 without CSP override, got code=%d csp=%q", nfRec.Code, nfRec.Header().Get("Content-Security-Policy"))
	}
}

func TestEmbeddedPutConfigPreservesListenServerKeysWebUIAndRedactedURLs(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "opencode", "config.json")
	cfg := config.DefaultConfig()
	cfg.Listen = "127.0.0.1:9090"
	cfg.ServerKeys = []string{"sk-embedded-preserved-key"}
	cfg.ZenKeys = []string{"sk-zen-secret-123456"}
	cfg.Anonymous = false
	cfg.Proxies = []string{"http://alice:bob@127.0.0.1:8888"}
	zenFP := config.Fingerprint("sk-zen-secret-123456")
	cfg.ProxyBindings = map[string]string{zenFP: "http://alice:bob@127.0.0.1:8888"}
	cfg.Upstream.Zen = "https://u:p@zen.example.test/zen"
	cfg.WebUI = config.WebUIConfig{
		Enabled:           false,
		Listen:            "127.0.0.1:9091",
		Username:          "admin",
		SessionTTLMinutes: 720,
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var persisted config.Config
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	monitor := telemetry.Monitor()
	logs := telemetry.LogHub(100)
	ctl, err := gateway.RuntimeManagerWithOptions(ctx, gateway.RuntimeOptions{
		SidecarPrefix: prefix,
		Persist: func(next config.Config) error {
			persisted = next
			return nil
		},
		Reload: func() (config.Config, error) { return cfg, nil },
	}, cfg, logger, monitor, logs, config.SecretRedactor(), &slog.LevelVar{}, nil)
	if err != nil {
		t.Fatalf("RuntimeManagerWithOptions: %v", err)
	}
	defer ctl.Shutdown()

	srv := New(ctl, monitor, logs, logger)
	handler := srv.APIHandler(hub.AdminDeps{})

	// GET /config renders redacted URLs with ://***@
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/config", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /config = %d: %s", getRec.Code, getRec.Body.String())
	}
	var view ConfigView
	if err := json.Unmarshal(getRec.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode ConfigView: %v", err)
	}
	if len(view.Proxies) != 1 || view.Proxies[0].Display != "http://***@127.0.0.1:8888" {
		t.Fatalf("unexpected redacted proxies: %+v", view.Proxies)
	}
	if view.Upstream.Zen != "https://***@zen.example.test/zen" {
		t.Fatalf("upstream.zen = %q, want https://***@zen.example.test/zen", view.Upstream.Zen)
	}
	if view.ProxyBindings[zenFP] != "http://***@127.0.0.1:8888" {
		t.Fatalf("proxy_bindings[%s] = %q, want http://***@127.0.0.1:8888", zenFP, view.ProxyBindings[zenFP])
	}

	// PUT /config omitting listen, server_keys, and webui preserves them in embedded mode
	putBody, err := json.Marshal(map[string]any{
		"zen_keys":       []SecretInput{{ID: view.ZenKeys[0].ID}},
		"go_keys":        []SecretInput{},
		"anonymous":      true,
		"warp":           view.Warp,
		"proxies":        []SecretInput{{ID: view.Proxies[0].ID}},
		"proxyfile":      view.ProxyFile,
		"proxy_bindings": view.ProxyBindings,
		"upstream":       view.Upstream,
		"retry":          view.Retry,
		"models":         view.Models,
		"performance":    view.Performance,
		"logging":        view.Logging,
		"prefer":         view.Prefer,
	})
	if err != nil {
		t.Fatalf("marshal PUT body: %v", err)
	}
	putRec := httptest.NewRecorder()
	handler.ServeHTTP(putRec, httptest.NewRequest(http.MethodPut, "/config", bytes.NewReader(putBody)))
	if putRec.Code != http.StatusOK {
		t.Fatalf("PUT /config = %d, want 200: %s", putRec.Code, putRec.Body.String())
	}

	got := ctl.Config()
	if got.Listen != "127.0.0.1:9090" {
		t.Fatalf("Listen = %q, want 127.0.0.1:9090", got.Listen)
	}
	if !slices.Equal(got.ServerKeys, []string{"sk-embedded-preserved-key"}) {
		t.Fatalf("ServerKeys = %v, want preserved [sk-embedded-preserved-key]", got.ServerKeys)
	}
	if got.WebUI.Listen != "127.0.0.1:9091" || got.WebUI.SessionTTLMinutes != 720 {
		t.Fatalf("WebUI = %+v, want Listen=127.0.0.1:9091 SessionTTLMinutes=720", got.WebUI)
	}
	if got.Upstream.Zen != "https://u:p@zen.example.test/zen" {
		t.Fatalf("Upstream.Zen = %q, want original credentials preserved", got.Upstream.Zen)
	}
	if got.ProxyBindings[zenFP] != "http://alice:bob@127.0.0.1:8888" {
		t.Fatalf("ProxyBindings[%s] = %q, want original proxy preserved", zenFP, got.ProxyBindings[zenFP])
	}
	if !got.Anonymous || !persisted.Anonymous {
		t.Fatalf("expected Anonymous=true in runtime and persisted config")
	}
}

func TestEmbeddedDebugInferenceWorksWithEmptyServerKeys(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "opencode", "config.json")
	cfg := config.DefaultConfig()
	cfg.ServerKeys = nil
	cfg.Anonymous = true
	cfg.WebUI.Enabled = false

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	monitor := telemetry.Monitor()
	logs := telemetry.LogHub(100)
	ctl, err := gateway.RuntimeManagerWithOptions(ctx, gateway.RuntimeOptions{
		SidecarPrefix: prefix,
		Persist:       func(config.Config) error { return nil },
		Reload:        func() (config.Config, error) { return cfg, nil },
	}, cfg, logger, monitor, logs, config.SecretRedactor(), &slog.LevelVar{}, nil)
	if err != nil {
		t.Fatalf("RuntimeManagerWithOptions: %v", err)
	}
	defer ctl.Shutdown()

	srv := New(ctl, monitor, logs, logger)
	handler := srv.APIHandler(hub.AdminDeps{})

	body := `{"protocol":"chat","request":{"model":"nonexistent-debug-model","messages":[{"role":"user","content":"ping"}]}}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/debug/inference", bytes.NewBufferString(body))
	req.RemoteAddr = "127.0.0.1:42001"
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("POST /debug/inference = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	var result DebugInferenceResult
	if err := json.Unmarshal(rec.Body.Bytes(), &result); err != nil {
		t.Fatalf("decode DebugInferenceResult: %v", err)
	}
	if result.HTTPStatus == http.StatusUnauthorized || result.HTTPStatus == http.StatusInternalServerError {
		t.Fatalf("debug inference failed with auth/server error when server_keys is empty: %+v", result)
	}
	if result.HTTPStatus != http.StatusBadRequest || result.Route.RouteError == "" {
		t.Fatalf("expected routed 400 with route error for unknown model, got %+v", result)
	}
}

func TestPutConfigPreservesAndUpdatesBackoffPerformanceAndPromptEnvironment(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "opencode", "config.json")
	cfg := config.DefaultConfig()
	cfg.Anonymous = true
	cfg.WebUI.Enabled = false
	cfg.Models.AnonymousBackoff = &config.AnonymousBackoffConfig{
		Threshold: 8,
		BaseHours: 2,
		MaxHours:  48,
	}
	cfg.Performance.FirstEventTimeoutSeconds = 15
	cfg.Performance.StreamIdleTimeoutSeconds = 90
	cfg.Performance.MaxAnonymousExits = 7
	cfg.Performance.FreeTierBlockSeconds = 1800
	cfg.Upstream.PromptEnvironment = nil

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	var persisted config.Config
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	monitor := telemetry.Monitor()
	logs := telemetry.LogHub(100)
	ctl, err := gateway.RuntimeManagerWithOptions(ctx, gateway.RuntimeOptions{
		SidecarPrefix: prefix,
		Persist: func(next config.Config) error {
			persisted = next
			return nil
		},
		Reload: func() (config.Config, error) { return cfg, nil },
	}, cfg, logger, monitor, logs, config.SecretRedactor(), &slog.LevelVar{}, nil)
	if err != nil {
		t.Fatalf("RuntimeManagerWithOptions: %v", err)
	}
	defer ctl.Shutdown()

	srv := New(ctl, monitor, logs, logger)
	handler := srv.APIHandler(hub.AdminDeps{})

	// 1. GET /config exposes anonymous_backoff, max_anonymous_exits, free_tier_block_seconds and omits nil prompt_environment.
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/config", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /config = %d, want 200: %s", getRec.Code, getRec.Body.String())
	}
	var rawGet map[string]any
	if err := json.Unmarshal(getRec.Body.Bytes(), &rawGet); err != nil {
		t.Fatalf("decode raw GET /config: %v", err)
	}
	upstreamMap, _ := rawGet["upstream"].(map[string]any)
	if _, exists := upstreamMap["prompt_environment"]; exists {
		t.Fatalf("GET /config should omit nil prompt_environment, got: %v", upstreamMap["prompt_environment"])
	}
	var view ConfigView
	if err := json.Unmarshal(getRec.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode ConfigView: %v", err)
	}
	if view.Models.AnonymousBackoff == nil ||
		view.Models.AnonymousBackoff.Threshold != 8 ||
		view.Models.AnonymousBackoff.BaseHours != 2 ||
		view.Models.AnonymousBackoff.MaxHours != 48 {
		t.Fatalf("GET /config models.anonymous_backoff = %+v, want {8 2 48}", view.Models.AnonymousBackoff)
	}
	if view.Performance.MaxAnonymousExits != 7 || view.Performance.FreeTierBlockSeconds != 1800 {
		t.Fatalf("GET /config performance = (%d, %d), want (7, 1800)", view.Performance.MaxAnonymousExits, view.Performance.FreeTierBlockSeconds)
	}

	// 2. Partial PUT omitting anonymous_backoff and performance anonymous/timeout fields preserves existing values,
	//    and an empty prompt_environment object stays nil/omitted cleanly.
	partialBody, err := json.Marshal(map[string]any{
		"zen_keys":  []SecretInput{},
		"go_keys":   []SecretInput{},
		"anonymous": true,
		"warp":      view.Warp,
		"proxies":   []SecretInput{},
		"proxyfile": view.ProxyFile,
		"upstream": map[string]any{
			"zen":                view.Upstream.Zen,
			"go":                 view.Upstream.Go,
			"anonymous":          view.Upstream.Anonymous,
			"prompt_environment": map[string]any{},
		},
		"retry": view.Retry,
		"models": map[string]any{
			"refresh_seconds": view.Models.RefreshSeconds,
			"protocols":       view.Models.Protocols,
			"free_only":       view.Models.FreeOnly,
		},
		"performance": map[string]any{
			"max_idle_conns":            view.Performance.MaxIdleConns,
			"max_idle_conns_per_host":   view.Performance.MaxIdleConnsPerHost,
			"max_conns_per_host":        view.Performance.MaxConnsPerHost,
			"idle_conn_timeout_seconds": view.Performance.IdleConnTimeoutSeconds,
			"connect_timeout_seconds":   view.Performance.ConnectTimeoutSeconds,
			"failure_cooldown_seconds":  view.Performance.FailureCooldownSeconds,
			"attempt_timeout_seconds":   view.Performance.AttemptTimeoutSeconds,
		},
		"logging": view.Logging,
		"prefer":  view.Prefer,
	})
	if err != nil {
		t.Fatalf("marshal partial PUT: %v", err)
	}
	putRec := httptest.NewRecorder()
	handler.ServeHTTP(putRec, httptest.NewRequest(http.MethodPut, "/config", bytes.NewReader(partialBody)))
	if putRec.Code != http.StatusOK {
		t.Fatalf("partial PUT /config = %d, want 200: %s", putRec.Code, putRec.Body.String())
	}

	got := ctl.Config()
	if got.Models.AnonymousBackoff == nil ||
		got.Models.AnonymousBackoff.Threshold != 8 ||
		got.Models.AnonymousBackoff.BaseHours != 2 ||
		got.Models.AnonymousBackoff.MaxHours != 48 {
		t.Fatalf("partial PUT wiped models.anonymous_backoff: got=%+v persisted=%+v", got.Models.AnonymousBackoff, persisted.Models.AnonymousBackoff)
	}
	if got.Performance.MaxAnonymousExits != 7 || got.Performance.FreeTierBlockSeconds != 1800 {
		t.Fatalf("partial PUT wiped performance anonymous fields: got=(%d, %d) want=(7, 1800)", got.Performance.MaxAnonymousExits, got.Performance.FreeTierBlockSeconds)
	}
	if got.Performance.FirstEventTimeoutSeconds != 15 || got.Performance.StreamIdleTimeoutSeconds != 90 {
		t.Fatalf("partial PUT wiped performance timeout fields: got=(%d, %d) want=(15, 90)", got.Performance.FirstEventTimeoutSeconds, got.Performance.StreamIdleTimeoutSeconds)
	}
	if got.Upstream.PromptEnvironment != nil || persisted.Upstream.PromptEnvironment != nil {
		t.Fatalf("empty prompt_environment should collapse to nil, got=%+v persisted=%+v", got.Upstream.PromptEnvironment, persisted.Upstream.PromptEnvironment)
	}
	var partialResp struct {
		Config map[string]any `json:"config"`
	}
	if err := json.Unmarshal(putRec.Body.Bytes(), &partialResp); err != nil {
		t.Fatalf("decode partial PUT response: %v", err)
	}
	if respUp, _ := partialResp.Config["upstream"].(map[string]any); respUp != nil {
		if _, exists := respUp["prompt_environment"]; exists {
			t.Fatalf("partial PUT response should omit empty prompt_environment, got: %v", respUp["prompt_environment"])
		}
	}

	// 3. Explicit PUT updates anonymous_backoff, max_anonymous_exits, free_tier_block_seconds, and prompt_environment.
	updateBody, err := json.Marshal(map[string]any{
		"zen_keys":  []SecretInput{},
		"go_keys":   []SecretInput{},
		"anonymous": true,
		"warp":      view.Warp,
		"proxies":   []SecretInput{},
		"proxyfile": view.ProxyFile,
		"upstream": map[string]any{
			"zen":       view.Upstream.Zen,
			"go":        view.Upstream.Go,
			"anonymous": view.Upstream.Anonymous,
			"prompt_environment": map[string]any{
				"platform":          "linux",
				"working_directory": "/work",
			},
		},
		"retry": view.Retry,
		"models": map[string]any{
			"refresh_seconds": view.Models.RefreshSeconds,
			"protocols":       view.Models.Protocols,
			"free_only":       view.Models.FreeOnly,
			"anonymous_backoff": map[string]any{
				"threshold":  5,
				"base_hours": 3,
				"max_hours":  12,
			},
		},
		"performance": map[string]any{
			"max_idle_conns":            view.Performance.MaxIdleConns,
			"max_idle_conns_per_host":   view.Performance.MaxIdleConnsPerHost,
			"max_conns_per_host":        view.Performance.MaxConnsPerHost,
			"idle_conn_timeout_seconds": view.Performance.IdleConnTimeoutSeconds,
			"connect_timeout_seconds":   view.Performance.ConnectTimeoutSeconds,
			"failure_cooldown_seconds":  view.Performance.FailureCooldownSeconds,
			"attempt_timeout_seconds":   view.Performance.AttemptTimeoutSeconds,
			"max_anonymous_exits":       4,
			"free_tier_block_seconds":   600,
		},
		"logging": view.Logging,
		"prefer":  view.Prefer,
	})
	if err != nil {
		t.Fatalf("marshal explicit PUT: %v", err)
	}
	updateRec := httptest.NewRecorder()
	handler.ServeHTTP(updateRec, httptest.NewRequest(http.MethodPut, "/config", bytes.NewReader(updateBody)))
	if updateRec.Code != http.StatusOK {
		t.Fatalf("explicit PUT /config = %d, want 200: %s", updateRec.Code, updateRec.Body.String())
	}

	got = ctl.Config()
	if got.Models.AnonymousBackoff == nil ||
		got.Models.AnonymousBackoff.Threshold != 5 ||
		got.Models.AnonymousBackoff.BaseHours != 3 ||
		got.Models.AnonymousBackoff.MaxHours != 12 {
		t.Fatalf("explicit PUT did not update anonymous_backoff: got=%+v", got.Models.AnonymousBackoff)
	}
	if got.Performance.MaxAnonymousExits != 4 || got.Performance.FreeTierBlockSeconds != 600 {
		t.Fatalf("explicit PUT did not update performance: got=(%d, %d) want=(4, 600)", got.Performance.MaxAnonymousExits, got.Performance.FreeTierBlockSeconds)
	}
	if got.Upstream.PromptEnvironment == nil || got.Upstream.PromptEnvironment.Platform != "linux" || got.Upstream.PromptEnvironment.WorkingDirectory != "/work" {
		t.Fatalf("explicit PUT did not update prompt_environment: got=%+v", got.Upstream.PromptEnvironment)
	}

	// 4. Explicit null / zero values clear anonymous_backoff, zero out performance fields, and omit prompt_environment.
	clearBody, err := json.Marshal(map[string]any{
		"zen_keys":  []SecretInput{},
		"go_keys":   []SecretInput{},
		"anonymous": true,
		"warp":      view.Warp,
		"proxies":   []SecretInput{},
		"proxyfile": view.ProxyFile,
		"upstream": map[string]any{
			"zen":       view.Upstream.Zen,
			"go":        view.Upstream.Go,
			"anonymous": view.Upstream.Anonymous,
		},
		"retry": view.Retry,
		"models": map[string]any{
			"refresh_seconds":   view.Models.RefreshSeconds,
			"protocols":         view.Models.Protocols,
			"free_only":         view.Models.FreeOnly,
			"anonymous_backoff": nil,
		},
		"performance": map[string]any{
			"max_idle_conns":            view.Performance.MaxIdleConns,
			"max_idle_conns_per_host":   view.Performance.MaxIdleConnsPerHost,
			"max_conns_per_host":        view.Performance.MaxConnsPerHost,
			"idle_conn_timeout_seconds": view.Performance.IdleConnTimeoutSeconds,
			"connect_timeout_seconds":   view.Performance.ConnectTimeoutSeconds,
			"failure_cooldown_seconds":  view.Performance.FailureCooldownSeconds,
			"attempt_timeout_seconds":   view.Performance.AttemptTimeoutSeconds,
			"max_anonymous_exits":       0,
			"free_tier_block_seconds":   0,
		},
		"logging": view.Logging,
		"prefer":  view.Prefer,
	})
	if err != nil {
		t.Fatalf("marshal clear PUT: %v", err)
	}
	clearRec := httptest.NewRecorder()
	handler.ServeHTTP(clearRec, httptest.NewRequest(http.MethodPut, "/config", bytes.NewReader(clearBody)))
	if clearRec.Code != http.StatusOK {
		t.Fatalf("clear PUT /config = %d, want 200: %s", clearRec.Code, clearRec.Body.String())
	}

	got = ctl.Config()
	if got.Models.AnonymousBackoff != nil {
		t.Fatalf("explicit null should clear anonymous_backoff, got=%+v", got.Models.AnonymousBackoff)
	}
	if got.Performance.MaxAnonymousExits != 0 || got.Performance.FreeTierBlockSeconds != 0 {
		t.Fatalf("explicit 0 should reset performance fields, got=(%d, %d)", got.Performance.MaxAnonymousExits, got.Performance.FreeTierBlockSeconds)
	}
	if got.Upstream.PromptEnvironment != nil {
		t.Fatalf("omitted prompt_environment should be nil, got=%+v", got.Upstream.PromptEnvironment)
	}
}

func TestPutConfigTrashedProxiesMoveRestoreAndHydrateIntel(t *testing.T) {
	prefix := filepath.Join(t.TempDir(), "opencode", "config.json")
	p1 := "http://u1:SecretOne@127.0.0.1:8881"
	p2 := "http://u2:SecretTwo@127.0.0.1:8882"
	cfg := config.DefaultConfig()
	cfg.Anonymous = true
	cfg.WebUI.Enabled = false
	cfg.Proxies = []string{p1, p2}

	intelStore := proxyintel.NewStore(proxyintel.Options{})
	intelStore.Set(p1, proxyintel.Intel{
		ExitIP:      "14.224.147.195",
		IPVersion:   "ipv4",
		CountryCode: "VN",
		City:        "Hanoi",
		ISP:         "VNPT",
		CleanScore:  func() *int { v := 100; return &v }(),
		CleanLevel:  "clean",
		IPType:      "residential",
		LatencyMS:   120,
	})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	redactor := config.SecretRedactor()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	monitor := telemetry.Monitor()
	logs := telemetry.LogHub(100)
	ctl, err := gateway.RuntimeManagerWithOptions(ctx, gateway.RuntimeOptions{
		SidecarPrefix: prefix,
		Persist:       func(config.Config) error { return nil },
		Reload:        func() (config.Config, error) { return cfg, nil },
	}, cfg, logger, monitor, logs, redactor, &slog.LevelVar{}, nil)
	if err != nil {
		t.Fatalf("RuntimeManagerWithOptions: %v", err)
	}
	defer ctl.Shutdown()
	ctl.SetProxyIntelStore(intelStore)

	srv := New(ctl, monitor, logs, logger)
	handler := srv.APIHandler(hub.AdminDeps{})

	// 1. GET /config exposes redacted proxies + cached intel.
	getRec := httptest.NewRecorder()
	handler.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/config", nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("GET /config = %d: %s", getRec.Code, getRec.Body.String())
	}
	var view ConfigView
	if err := json.Unmarshal(getRec.Body.Bytes(), &view); err != nil {
		t.Fatalf("decode ConfigView: %v", err)
	}
	if len(view.Proxies) != 2 || view.Proxies[0].Intel == nil || view.Proxies[0].Intel.CountryCode != "VN" {
		t.Fatalf("expected intel hydrated on proxy 0, got %+v", view.Proxies)
	}
	id1 := view.Proxies[0].ID
	id2 := view.Proxies[1].ID

	// 2. Move p1 into trashed_proxies using ID only (no credentials resent).
	moveToTrashBody, _ := json.Marshal(map[string]any{
		"zen_keys":        []SecretInput{},
		"go_keys":         []SecretInput{},
		"anonymous":       true,
		"warp":            view.Warp,
		"proxies":         []SecretInput{{ID: id2}},
		"trashed_proxies": []SecretInput{{ID: id1}},
		"proxyfile":       view.ProxyFile,
		"upstream":        view.Upstream,
		"retry":           view.Retry,
		"models":          view.Models,
		"performance":     view.Performance,
		"logging":         view.Logging,
		"prefer":          view.Prefer,
	})
	trashRec := httptest.NewRecorder()
	handler.ServeHTTP(trashRec, httptest.NewRequest(http.MethodPut, "/config", bytes.NewReader(moveToTrashBody)))
	if trashRec.Code != http.StatusOK {
		t.Fatalf("PUT trash = %d: %s", trashRec.Code, trashRec.Body.String())
	}
	if strings.Contains(trashRec.Body.String(), "SecretOne") {
		t.Fatalf("PUT trash leaked credentials: %s", trashRec.Body.String())
	}
	afterTrash := ctl.Config()
	if !slices.Equal(afterTrash.Proxies, []string{p2}) {
		t.Fatalf("active proxies after trash = %v, want [%s]", afterTrash.Proxies, p2)
	}
	if !slices.Equal(afterTrash.TrashedProxies, []string{p1}) {
		t.Fatalf("trashed proxies after trash = %v, want [%s]", afterTrash.TrashedProxies, p1)
	}
	if len(afterTrash.RuntimeProxies()) != 1 || afterTrash.RuntimeProxies()[0] != p2 {
		t.Fatalf("RuntimeProxies must exclude trashed proxy, got %v", afterTrash.RuntimeProxies())
	}
	if scrubbed := redactor.String("dial SecretOne err"); strings.Contains(scrubbed, "SecretOne") {
		t.Fatalf("trashed proxy secret must remain redacted: %q", scrubbed)
	}

	// 3. GET /config exposes trashed proxy with cached intel and redacted display.
	getAfterTrash := httptest.NewRecorder()
	handler.ServeHTTP(getAfterTrash, httptest.NewRequest(http.MethodGet, "/config", nil))
	var trashedView ConfigView
	_ = json.Unmarshal(getAfterTrash.Body.Bytes(), &trashedView)
	if len(trashedView.TrashedProxies) != 1 || trashedView.TrashedProxies[0].Intel == nil || trashedView.TrashedProxies[0].Intel.ISP != "VNPT" {
		t.Fatalf("expected trashed proxy view with cached intel, got %+v", trashedView.TrashedProxies)
	}

	// 4. Restore p1 back to active proxies by ID only -> original credentials restored!
	restoreBody, _ := json.Marshal(map[string]any{
		"zen_keys":        []SecretInput{},
		"go_keys":         []SecretInput{},
		"anonymous":       true,
		"warp":            view.Warp,
		"proxies":         []SecretInput{{ID: id2}, {ID: id1}},
		"trashed_proxies": []SecretInput{},
		"proxyfile":       view.ProxyFile,
		"upstream":        view.Upstream,
		"retry":           view.Retry,
		"models":          view.Models,
		"performance":     view.Performance,
		"logging":         view.Logging,
		"prefer":          view.Prefer,
	})
	restoreRec := httptest.NewRecorder()
	handler.ServeHTTP(restoreRec, httptest.NewRequest(http.MethodPut, "/config", bytes.NewReader(restoreBody)))
	if restoreRec.Code != http.StatusOK {
		t.Fatalf("PUT restore = %d: %s", restoreRec.Code, restoreRec.Body.String())
	}
	afterRestore := ctl.Config()
	if !slices.Equal(afterRestore.Proxies, []string{p2, p1}) || len(afterRestore.TrashedProxies) != 0 {
		t.Fatalf("restore failed: active=%v trashed=%v", afterRestore.Proxies, afterRestore.TrashedProxies)
	}
}
