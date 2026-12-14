package hub

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"unified2api/internal/security"
)

const (
	tunnelTestCloudflareToken = "cf-secret-xyz"
	tunnelTestNgrokToken      = "ng-secret-abc"
)

// tunnelFakeProcess is a deterministic stand-in for a tunnel child process.
type tunnelFakeProcess struct {
	reader *io.PipeReader
	writer *io.PipeWriter
	done   chan struct{}
	once   sync.Once
	err    error
}

func newTunnelFakeProcess(lines ...string) *tunnelFakeProcess {
	return startTunnelFakeProcess(false, lines)
}

func newTunnelFakeOneShot(lines ...string) *tunnelFakeProcess {
	return startTunnelFakeProcess(true, lines)
}

func startTunnelFakeProcess(autoExit bool, lines []string) *tunnelFakeProcess {
	reader, writer := io.Pipe()
	proc := &tunnelFakeProcess{reader: reader, writer: writer, done: make(chan struct{})}
	go func() {
		buffered := bufio.NewWriter(writer)
		for _, line := range lines {
			if _, err := buffered.WriteString(line + "\n"); err != nil {
				return
			}
			if err := buffered.Flush(); err != nil {
				return
			}
		}
		if autoExit {
			proc.finish(nil)
		}
	}()
	return proc
}

func (p *tunnelFakeProcess) finish(err error) {
	p.once.Do(func() {
		p.err = err
		_ = p.writer.Close()
		close(p.done)
	})
}

func (p *tunnelFakeProcess) Read(b []byte) (int, error) { return p.reader.Read(b) }

func (p *tunnelFakeProcess) Kill() error {
	p.finish(nil)
	return nil
}

func (p *tunnelFakeProcess) Wait() error {
	<-p.done
	return p.err
}

// tunnelLaunchRecorder captures every child process spec and returns fake
// processes so no real binary is ever spawned.
type tunnelLaunchRecorder struct {
	mu    sync.Mutex
	specs []tunnelCommandSpec
	build func(spec tunnelCommandSpec) tunnelProcess
	err   error
}

func (r *tunnelLaunchRecorder) launch(spec tunnelCommandSpec) (tunnelProcess, error) {
	r.mu.Lock()
	r.specs = append(r.specs, spec)
	build := r.build
	failure := r.err
	r.mu.Unlock()
	if failure != nil {
		return nil, failure
	}
	if build == nil {
		return nil, errors.New("no tunnel process factory configured")
	}
	proc := build(spec)
	if proc == nil {
		return nil, errors.New("no fake tunnel process for " + spec.Binary + " " + strings.Join(spec.Args, " "))
	}
	return proc, nil
}

func (r *tunnelLaunchRecorder) setBuild(build func(spec tunnelCommandSpec) tunnelProcess) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.build = build
}

func (r *tunnelLaunchRecorder) setError(err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.err = err
}

func (r *tunnelLaunchRecorder) reset() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.specs = nil
	r.err = nil
	r.build = nil
}

func (r *tunnelLaunchRecorder) recorded() []tunnelCommandSpec {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]tunnelCommandSpec(nil), r.specs...)
}

type tunnelTestHarness struct {
	service  *TunnelService
	store    *ConfigStore
	redactor *security.Redactor
	launcher *tunnelLaunchRecorder
	handler  http.Handler
	logs     *bytes.Buffer
}

func tunnelTestEnabledKeys() []APIKeyRecord {
	return []APIKeyRecord{{ID: "key-all", Name: "all", Key: "sk-u2a-all-0001", Scopes: []string{"*"}, Enabled: true}}
}

func newTunnelTestHarness(t *testing.T, hubCfg HubConfig) *tunnelTestHarness {
	t.Helper()
	hubCfg.Auth = AuthConfig{Username: "admin", Password: "correct-horse-battery"}
	hubCfg.GatewayListen = "127.0.0.1:18080"
	hubCfg.WebUIListen = "127.0.0.1:18081"
	hubCfg.WebUIEnabled = true

	redactor := security.NewRedactor()
	store, err := SaveInitialConfig(filepath.Join(t.TempDir(), "config.json"), RootConfig{Hub: hubCfg}, redactor)
	if err != nil {
		t.Fatalf("SaveInitialConfig: %v", err)
	}
	logs := &bytes.Buffer{}
	logger := slog.New(slog.NewTextHandler(logs, nil))

	keys := NewKeyStore(store)
	service := NewTunnelService(store, keys, hubCfg.GatewayListen, redactor, logger)
	launcher := &tunnelLaunchRecorder{}
	service.launch = launcher.launch
	service.lookPath = func(name string) (string, error) {
		if strings.TrimSpace(name) == "" {
			return "", errors.New("empty binary name")
		}
		return name, nil
	}
	service.readyTimeout = 3 * time.Second
	service.stopTimeout = 3 * time.Second

	reg := NewRegistry()
	provider := &adminTestProvider{
		mockGatewayProvider: &mockGatewayProvider{id: "claude", name: "Claude", enabled: true},
	}
	if err := reg.Register(provider); err != nil {
		t.Fatalf("register provider: %v", err)
	}
	server, err := NewAdminServer(AdminServerOptions{
		Store:    store,
		Registry: reg,
		Auth:     NewAuthManager(store, nil),
		Keys:     keys,
		Tunnel:   service,
		Logger:   logger,
		Effective: EffectiveListeners{
			GatewayListen: hubCfg.GatewayListen,
			WebUIListen:   hubCfg.WebUIListen,
			WebUIEnabled:  true,
		},
	})
	if err != nil {
		t.Fatalf("NewAdminServer: %v", err)
	}
	return &tunnelTestHarness{
		service:  service,
		store:    store,
		redactor: redactor,
		launcher: launcher,
		handler:  server.Handler(),
		logs:     logs,
	}
}

func (h *tunnelTestHarness) login(t *testing.T) (*http.Cookie, string) {
	t.Helper()
	loginReq := httptest.NewRequest(http.MethodPost, "/api/hub/auth/login",
		strings.NewReader(`{"username":"admin","password":"correct-horse-battery"}`))
	loginReq.RemoteAddr = "127.0.0.1:41030"
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, loginReq)
	if rec.Code != http.StatusOK {
		t.Fatalf("login = %d: %s", rec.Code, rec.Body.String())
	}
	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("expected session cookie")
	}
	var payload struct {
		CSRFToken string `json:"csrf_token"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode login: %v", err)
	}
	return cookies[0], payload.CSRFToken
}

func (h *tunnelTestHarness) do(t *testing.T, method, target, body string, cookie *http.Cookie, csrf string) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	req.RemoteAddr = "127.0.0.1:41031"
	if cookie != nil {
		req.AddCookie(cookie)
	}
	if csrf != "" {
		req.Header.Set("X-CSRF-Token", csrf)
	}
	rec := httptest.NewRecorder()
	h.handler.ServeHTTP(rec, req)
	return rec
}

func (h *tunnelTestHarness) updateTunnel(t *testing.T, mutate func(*TunnelConfig)) {
	t.Helper()
	if _, err := h.store.UpdateHub(func(cfg *HubConfig) error {
		next := TunnelConfig{}
		if cfg.Tunnel != nil {
			next = *cfg.Tunnel
		}
		mutate(&next)
		cfg.Tunnel = &next
		return nil
	}); err != nil {
		t.Fatalf("update tunnel config: %v", err)
	}
}

func decodeTunnelStatus(t *testing.T, rec *httptest.ResponseRecorder) TunnelStatus {
	t.Helper()
	var status TunnelStatus
	if err := json.Unmarshal(rec.Body.Bytes(), &status); err != nil {
		t.Fatalf("decode TunnelStatus: %v (%s)", err, rec.Body.String())
	}
	return status
}

func assertNotContains(t *testing.T, haystack, needle string) {
	t.Helper()
	if strings.Contains(haystack, needle) {
		t.Fatalf("unexpected %q leaked into %q", needle, haystack)
	}
}

func assertEnvContains(t *testing.T, env []string, want string) {
	t.Helper()
	for _, entry := range env {
		if entry == want {
			return
		}
	}
	t.Fatalf("expected env entry %q in %v", want, env)
}

func TestDeriveGatewayTargetURL(t *testing.T) {
	for listen, want := range map[string]string{
		"127.0.0.1:8080":    "http://127.0.0.1:8080",
		"0.0.0.0:8080":      "http://127.0.0.1:8080",
		":8080":             "http://127.0.0.1:8080",
		"[::]:9090":         "http://127.0.0.1:9090",
		"localhost:18080":   "http://127.0.0.1:18080",
		"192.168.1.50:8080": "http://192.168.1.50:8080",
	} {
		got, err := deriveTunnelTargetURL(listen)
		if err != nil {
			t.Fatalf("deriveTunnelTargetURL(%q) error: %v", listen, err)
		}
		if got != want {
			t.Fatalf("deriveTunnelTargetURL(%q) = %q, want %q", listen, got, want)
		}
	}
	// A caller can never inject an external target or another listener: only a
	// host:port listen address is accepted, so WebUI (8081) and mirror (8789)
	// ports are unreachable unless they are the gateway itself.
	for _, bad := range []string{"", "8080", "http://evil.example.com", "127.0.0.1:8080/v1", "127.0.0.1:abc", ":::"} {
		if got, err := deriveTunnelTargetURL(bad); err == nil {
			t.Fatalf("deriveTunnelTargetURL(%q) = %q, want error", bad, got)
		}
	}
}

func TestTunnelStatusDerivesTargetAndProbesBackends(t *testing.T) {
	h := newTunnelTestHarness(t, HubConfig{
		APIKeys: tunnelTestEnabledKeys(),
		Tunnel:  &TunnelConfig{Provider: "cloudflared", CloudflareMode: "quick"},
	})
	h.service.lookPath = func(name string) (string, error) {
		if strings.Contains(name, "ngrok") {
			return "", errors.New("not installed")
		}
		return "C:/tools/" + filepath.Base(name), nil
	}
	status := h.service.Status()
	if status.TargetURL != "http://127.0.0.1:18080" {
		t.Fatalf("target_url = %q, want http://127.0.0.1:18080", status.TargetURL)
	}
	if !status.HasEnabledAPIKeys {
		t.Fatal("expected has_enabled_api_keys")
	}
	if status.Running || status.Phase != tunnelPhaseStopped {
		t.Fatalf("fresh service = running:%v phase:%q, want stopped", status.Running, status.Phase)
	}
	if !status.Backends["cloudflared"].Installed || status.Backends["ngrok"].Installed {
		t.Fatalf("unexpected backend probe result: %+v", status.Backends)
	}
	if status.Backends["ngrok"].InstallURL == "" {
		t.Fatal("expected an install URL for a missing backend")
	}
}

func TestTunnelStartBlocksWithoutEnabledAPIKey(t *testing.T) {
	h := newTunnelTestHarness(t, HubConfig{
		Tunnel: &TunnelConfig{Provider: "cloudflared", CloudflareMode: "quick"},
	})
	cookie, csrf := h.login(t)
	rec := h.do(t, http.MethodPost, "/api/hub/tunnel/start", "", cookie, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("start without API keys = %d, want 400: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatalf("decode error payload: %v", err)
	}
	if payload.Error.Code != tunnelCodeNoAPIKeys {
		t.Fatalf("error code = %q, want %q", payload.Error.Code, tunnelCodeNoAPIKeys)
	}
	if specs := h.launcher.recorded(); len(specs) != 0 {
		t.Fatalf("no tunnel process may be started without keys, got %v", specs)
	}
}

func TestTunnelSecretsNeverInArgvOrStatusOrLogs(t *testing.T) {
	h := newTunnelTestHarness(t, HubConfig{
		APIKeys: tunnelTestEnabledKeys(),
		Tunnel: &TunnelConfig{
			Provider:           "cloudflared",
			CloudflareMode:     "named",
			CloudflareToken:    tunnelTestCloudflareToken,
			CloudflareHostname: "api.example.com",
			NgrokAuthToken:     tunnelTestNgrokToken,
		},
	})
	t.Setenv("U2A_TUNNEL_TEST_LEAK", "leak-value")

	h.launcher.setBuild(func(tunnelCommandSpec) tunnelProcess {
		return newTunnelFakeProcess("2026-12-11T00:00:00Z INF Registered tunnel connection connIndex=0 connection=abcd")
	})
	status, err := h.service.Start(context.Background())
	if err != nil {
		t.Fatalf("Start cloudflared named: %v", err)
	}
	if status.PublicURL != "https://api.example.com" {
		t.Fatalf("public_url = %q, want https://api.example.com", status.PublicURL)
	}
	specs := h.launcher.recorded()
	if len(specs) != 1 {
		t.Fatalf("expected one launched process, got %d", len(specs))
	}
	argv := strings.Join(append([]string{specs[0].Binary}, specs[0].Args...), " ")
	assertNotContains(t, argv, tunnelTestCloudflareToken)
	assertEnvContains(t, specs[0].Env, "TUNNEL_TOKEN="+tunnelTestCloudflareToken)
	for _, entry := range specs[0].Env {
		assertNotContains(t, entry, "leak-value")
	}

	cookie, _ := h.login(t)
	rec := h.do(t, http.MethodGet, "/api/hub/tunnel", "", cookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/hub/tunnel = %d: %s", rec.Code, rec.Body.String())
	}
	body := rec.Body.String()
	assertNotContains(t, body, tunnelTestCloudflareToken)
	assertNotContains(t, body, tunnelTestNgrokToken)
	view := decodeTunnelStatus(t, rec)
	if !view.HasCloudflareToken || !view.HasNgrokAuthToken {
		t.Fatalf("has_cloudflare_token=%v has_ngrok_authtoken=%v, want true", view.HasCloudflareToken, view.HasNgrokAuthToken)
	}
	if view.Config.CloudflareHostname != "api.example.com" || view.Config.CloudflareMode != tunnelModeNamed {
		t.Fatalf("unexpected public tunnel config view: %+v", view.Config)
	}
	if _, err := h.service.Stop(context.Background()); err != nil {
		t.Fatalf("Stop cascaded tunnel: %v", err)
	}

	// ngrok keeps its authtoken in the environment only as well.
	h.updateTunnel(t, func(cfg *TunnelConfig) { cfg.Provider = "ngrok" })
	h.launcher.reset()
	h.launcher.setBuild(func(tunnelCommandSpec) tunnelProcess {
		return newTunnelFakeProcess(`{"msg":"started tunnel","url":"https://my.ngrok-free.app"}`)
	})
	if _, err := h.service.Start(context.Background()); err != nil {
		t.Fatalf("Start ngrok: %v", err)
	}
	specs = h.launcher.recorded()
	if len(specs) != 1 {
		t.Fatalf("expected one launched ngrok process, got %d", len(specs))
	}
	argv = strings.Join(append([]string{specs[0].Binary}, specs[0].Args...), " ")
	assertNotContains(t, argv, tunnelTestNgrokToken)
	assertEnvContains(t, specs[0].Env, "NGROK_AUTHTOKEN="+tunnelTestNgrokToken)
	if _, err := h.service.Stop(context.Background()); err != nil {
		t.Fatalf("Stop ngrok: %v", err)
	}

	// A failing backend must surface a redacted last_error and log line.
	h.updateTunnel(t, func(cfg *TunnelConfig) {
		cfg.Provider = "cloudflared"
		cfg.CloudflareMode = "named"
	})
	h.launcher.reset()
	h.launcher.setError(errors.New("spawn rejected for token " + tunnelTestCloudflareToken))
	if _, err := h.service.Start(context.Background()); err == nil {
		t.Fatal("expected Start to fail when the launcher rejects the command")
	}
	status = h.service.Status()
	if status.LastError == "" {
		t.Fatal("expected last_error to be reported")
	}
	assertNotContains(t, status.LastError, tunnelTestCloudflareToken)
	assertNotContains(t, h.logs.String(), tunnelTestCloudflareToken)
	assertNotContains(t, h.logs.String(), tunnelTestNgrokToken)
	if got := h.redactor.Scrub(tunnelTestCloudflareToken + " " + tunnelTestNgrokToken); strings.Contains(got, "secret") {
		t.Fatalf("redactor did not register tunnel tokens: %q", got)
	}
}

func TestTunnelCloudflaredQuickReportsSSENotSupported(t *testing.T) {
	h := newTunnelTestHarness(t, HubConfig{
		APIKeys: tunnelTestEnabledKeys(),
		Tunnel:  &TunnelConfig{Provider: "cloudflared", CloudflareMode: "quick"},
	})
	h.launcher.setBuild(func(tunnelCommandSpec) tunnelProcess {
		return newTunnelFakeProcess(
			"2026-12-11T00:00:00Z INF Thank you for trying Cloudflare Tunnel",
			"2026-12-11T00:00:01Z INF |  https://api.trycloudflare.com  |",
			"2026-12-11T00:00:02Z INF +--------------------------------+",
			"2026-12-11T00:00:03Z INF |  https://abc-123.trycloudflare.com  |",
		)
	})
	status, err := h.service.Start(context.Background())
	if err != nil {
		t.Fatalf("Start cloudflared quick: %v", err)
	}
	if status.PublicURL != "https://abc-123.trycloudflare.com" {
		t.Fatalf("public_url = %q, want the quick tunnel host", status.PublicURL)
	}
	if status.APIURL != "https://abc-123.trycloudflare.com/v1" {
		t.Fatalf("api_url = %q, want the /v1 base", status.APIURL)
	}
	if status.SSESupported {
		t.Fatal("quick tunnel must report sse_supported=false")
	}
	if status.SSEWarning == "" {
		t.Fatal("quick tunnel must report an sse warning")
	}
	if !status.Running || status.Phase != tunnelPhaseRunning {
		t.Fatalf("running=%v phase=%q, want running", status.Running, status.Phase)
	}
	if argv := strings.Join(h.launcher.recorded()[0].Args, " "); !strings.Contains(argv, "http://127.0.0.1:18080") {
		t.Fatalf("quick tunnel must target the derived gateway URL, got %q", argv)
	}
	if _, err := h.service.Stop(context.Background()); err != nil {
		t.Fatalf("Stop: %v", err)
	}
}

func TestTunnelCloudflaredNamedNgrokTailscaleParseAndStop(t *testing.T) {
	t.Run("cloudflared named", func(t *testing.T) {
		h := newTunnelTestHarness(t, HubConfig{
			APIKeys: tunnelTestEnabledKeys(),
			Tunnel: &TunnelConfig{
				Provider:           "cloudflared",
				CloudflareMode:     "named",
				CloudflareToken:    tunnelTestCloudflareToken,
				CloudflareHostname: "gateway.example.com",
			},
		})
		h.launcher.setBuild(func(tunnelCommandSpec) tunnelProcess {
			return newTunnelFakeProcess("2026-12-11T00:00:00Z INF Registered tunnel connection connIndex=0 connection=abcd")
		})
		status, err := h.service.Start(context.Background())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if status.PublicURL != "https://gateway.example.com" || !status.SSESupported {
			t.Fatalf("public_url=%q sse_supported=%v, want the configured hostname with SSE", status.PublicURL, status.SSESupported)
		}
		if argv := strings.Join(h.launcher.recorded()[0].Args, " "); strings.Contains(argv, "--url") {
			t.Fatalf("named tunnel must not pass --url, got %q", argv)
		}
		if _, err := h.service.Stop(context.Background()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if after := h.service.Status(); after.Phase != tunnelPhaseStopped || after.Running || h.service.ActivePublicURL() != "" {
			t.Fatalf("after Stop = phase:%q running:%v url:%q", after.Phase, after.Running, h.service.ActivePublicURL())
		}
	})

	t.Run("ngrok", func(t *testing.T) {
		h := newTunnelTestHarness(t, HubConfig{
			APIKeys: tunnelTestEnabledKeys(),
			Tunnel:  &TunnelConfig{Provider: "ngrok", NgrokAuthToken: tunnelTestNgrokToken, NgrokDomain: "my.ngrok-free.app"},
		})
		h.launcher.setBuild(func(tunnelCommandSpec) tunnelProcess {
			return newTunnelFakeProcess(`{"msg":"started tunnel","url":"https://my.ngrok-free.app"}`)
		})
		status, err := h.service.Start(context.Background())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if status.PublicURL != "https://my.ngrok-free.app" || !status.SSESupported {
			t.Fatalf("public_url=%q sse_supported=%v", status.PublicURL, status.SSESupported)
		}
		if argv := strings.Join(h.launcher.recorded()[0].Args, " "); !strings.Contains(argv, "--url my.ngrok-free.app") {
			t.Fatalf("expected the reserved domain in ngrok argv, got %q", argv)
		}
		if _, err := h.service.Stop(context.Background()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		if h.service.ActivePublicURL() != "" {
			t.Fatalf("ActivePublicURL = %q after Stop", h.service.ActivePublicURL())
		}
	})

	t.Run("tailscale", func(t *testing.T) {
		h := newTunnelTestHarness(t, HubConfig{
			APIKeys: tunnelTestEnabledKeys(),
			Tunnel:  &TunnelConfig{Provider: "tailscale"},
		})
		h.launcher.setBuild(func(spec tunnelCommandSpec) tunnelProcess {
			switch strings.Join(spec.Args, " ") {
			case "funnel --bg 18080":
				return newTunnelFakeOneShot("Available on the internet: https://host.tailnet.ts.net")
			case "status --json":
				return newTunnelFakeOneShot(`{"Self":{"DNSName":"host.tailnet.ts.net."}}`)
			case "funnel --bg off":
				return newTunnelFakeOneShot("funnel disabled")
			default:
				return nil
			}
		})
		status, err := h.service.Start(context.Background())
		if err != nil {
			t.Fatalf("Start: %v", err)
		}
		if status.PublicURL != "https://host.tailnet.ts.net" || !status.SSESupported {
			t.Fatalf("public_url=%q sse_supported=%v", status.PublicURL, status.SSESupported)
		}
		if _, err := h.service.Stop(context.Background()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
		var sawFunnelOff bool
		for _, spec := range h.launcher.recorded() {
			if strings.Join(spec.Args, " ") == "funnel --bg off" {
				sawFunnelOff = true
			}
		}
		if !sawFunnelOff {
			t.Fatalf("Stop must run `tailscale funnel --bg off`, recorded %+v", h.launcher.recorded())
		}
		if h.service.ActivePublicURL() != "" {
			t.Fatalf("ActivePublicURL = %q after Stop", h.service.ActivePublicURL())
		}
	})
}

func TestTunnelAdminStartStopContract(t *testing.T) {
	h := newTunnelTestHarness(t, HubConfig{
		APIKeys: tunnelTestEnabledKeys(),
		Tunnel:  &TunnelConfig{Provider: "cloudflared", CloudflareMode: "quick"},
	})
	h.launcher.setBuild(func(tunnelCommandSpec) tunnelProcess {
		return newTunnelFakeProcess("2026-12-11T00:00:00Z INF |  https://abc-123.trycloudflare.com  |")
	})
	cookie, csrf := h.login(t)

	rec := h.do(t, http.MethodPost, "/api/hub/tunnel/start", "", cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("start = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	started := decodeTunnelStatus(t, rec)
	if !started.Running || started.PublicURL != "https://abc-123.trycloudflare.com" {
		t.Fatalf("start status = running:%v url:%q", started.Running, started.PublicURL)
	}

	// The response must keep the exact field names the WebUI types are locked to.
	var contractFields map[string]json.RawMessage
	if err := json.Unmarshal(rec.Body.Bytes(), &contractFields); err != nil {
		t.Fatalf("decode contract fields: %v", err)
	}
	for _, field := range []string{
		"provider", "mode", "phase", "running", "public_url", "api_url", "target_url",
		"sse_supported", "sse_warning", "has_enabled_api_keys", "has_cloudflare_token",
		"has_ngrok_authtoken", "config", "backends",
	} {
		if _, ok := contractFields[field]; !ok {
			t.Fatalf("TunnelStatus JSON is missing locked field %q: %s", field, rec.Body.String())
		}
	}
	var configFields map[string]json.RawMessage
	if err := json.Unmarshal(contractFields["config"], &configFields); err != nil {
		t.Fatalf("decode config view: %v", err)
	}
	if _, ok := configFields["provider"]; !ok {
		t.Fatalf("config view is missing provider: %s", contractFields["config"])
	}
	var backends map[string]map[string]json.RawMessage
	if err := json.Unmarshal(contractFields["backends"], &backends); err != nil {
		t.Fatalf("decode backends: %v", err)
	}
	for _, provider := range []string{"cloudflared", "tailscale", "ngrok"} {
		if _, ok := backends[provider]; !ok {
			t.Fatalf("backends is missing %q: %s", provider, contractFields["backends"])
		}
	}

	rec = h.do(t, http.MethodPost, "/api/hub/tunnel/start", "", cookie, csrf)
	if rec.Code != http.StatusConflict {
		t.Fatalf("second start = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	var conflict struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &conflict); err != nil {
		t.Fatalf("decode conflict: %v", err)
	}
	if conflict.Error.Code != tunnelCodeAlreadyRunning {
		t.Fatalf("conflict code = %q, want %q", conflict.Error.Code, tunnelCodeAlreadyRunning)
	}

	var overview struct {
		Listeners listenerSummary `json:"listeners"`
	}
	rec = h.do(t, http.MethodGet, "/api/hub/overview", "", cookie, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("overview = %d: %s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &overview); err != nil {
		t.Fatalf("decode overview: %v", err)
	}
	if overview.Listeners.ActiveTunnelURL != "https://abc-123.trycloudflare.com" {
		t.Fatalf("listeners.active_tunnel_url = %q", overview.Listeners.ActiveTunnelURL)
	}

	rec = h.do(t, http.MethodPost, "/api/hub/tunnel/stop", "", cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("stop = %d, want 200: %s", rec.Code, rec.Body.String())
	}
	stopped := decodeTunnelStatus(t, rec)
	if stopped.Running || stopped.Phase != tunnelPhaseStopped || stopped.PublicURL != "" {
		t.Fatalf("stop status = running:%v phase:%q url:%q", stopped.Running, stopped.Phase, stopped.PublicURL)
	}
	if h.service.ActivePublicURL() != "" {
		t.Fatalf("ActivePublicURL = %q after stop", h.service.ActivePublicURL())
	}
}

func TestTunnelConfigUpdateValidatesAndNeverEchoesSecrets(t *testing.T) {
	h := newTunnelTestHarness(t, HubConfig{
		APIKeys: tunnelTestEnabledKeys(),
		Tunnel:  &TunnelConfig{Provider: "cloudflared", CloudflareMode: "quick"},
	})
	cookie, csrf := h.login(t)

	rec := h.do(t, http.MethodPut, "/api/hub/tunnel/config",
		`{"provider":"ngrok","ngrok_authtoken":"`+tunnelTestNgrokToken+`","ngrok_domain":"my.ngrok-free.app"}`, cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT tunnel config = %d: %s", rec.Code, rec.Body.String())
	}
	assertNotContains(t, rec.Body.String(), tunnelTestNgrokToken)
	view := decodeTunnelStatus(t, rec)
	if view.Provider != "ngrok" || !view.HasNgrokAuthToken || view.Config.NgrokDomain != "my.ngrok-free.app" {
		t.Fatalf("unexpected status after config update: %+v", view)
	}

	rec = h.do(t, http.MethodPut, "/api/hub/tunnel/config", `{"clear_ngrok_authtoken":true}`, cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT clear token = %d: %s", rec.Code, rec.Body.String())
	}
	if decodeTunnelStatus(t, rec).HasNgrokAuthToken {
		t.Fatal("clear_ngrok_authtoken did not remove the stored token")
	}

	rec = h.do(t, http.MethodPut, "/api/hub/tunnel/config", `{"cloudflare_mode":"bogus"}`, cookie, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("invalid mode = %d, want 400: %s", rec.Code, rec.Body.String())
	}

	rec = h.do(t, http.MethodPut, "/api/hub/tunnel/config", `{"unknown_field":true}`, cookie, csrf)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown field = %d, want 400: %s", rec.Code, rec.Body.String())
	}
}

func TestTunnelEarlyExitSurfacesRedactedDetail(t *testing.T) {
	t.Run("cloudflared 429 detail", func(t *testing.T) {
		h := newTunnelTestHarness(t, HubConfig{
			APIKeys: tunnelTestEnabledKeys(),
			Tunnel:  &TunnelConfig{Provider: "cloudflared", CloudflareMode: "quick"},
		})
		h.launcher.setBuild(func(tunnelCommandSpec) tunnelProcess {
			return newTunnelFakeOneShot(
				"2026-12-11T08:16:27Z INF Requesting new quick Tunnel on trycloudflare.com...\n" +
					"quick tunnel provisioning failed with status 429: [10000] Tunnelstore request failed\n",
			)
		})
		status, err := h.service.Start(context.Background())
		if err == nil {
			t.Fatal("expected Start to fail on early exit")
		}
		if !strings.Contains(err.Error(), "status 429") || !strings.Contains(status.LastError, "[10000] Tunnelstore request failed") {
			t.Fatalf("expected cloudflared failure detail, err=%q last_error=%q", err.Error(), status.LastError)
		}
	})

	t.Run("ngrok json auth error redacted", func(t *testing.T) {
		h := newTunnelTestHarness(t, HubConfig{
			APIKeys: tunnelTestEnabledKeys(),
			Tunnel:  &TunnelConfig{Provider: "ngrok", NgrokAuthToken: tunnelTestNgrokToken},
		})
		h.launcher.setBuild(func(tunnelCommandSpec) tunnelProcess {
			return newTunnelFakeOneShot(
				`{"lvl":"info","msg":"no configuration paths supplied"}` + "\n" +
					`{"lvl":"crit","msg":"command failed","err":"authentication failed: invalid token ` + tunnelTestNgrokToken + `\n\nERR_NGROK_4018\r\n"}` + "\n",
			)
		})
		status, err := h.service.Start(context.Background())
		if err == nil {
			t.Fatal("expected Start to fail on ngrok auth error")
		}
		if !strings.Contains(status.LastError, "authentication failed:") || !strings.Contains(status.LastError, "ERR_NGROK_4018") {
			t.Fatalf("expected ngrok auth error + code, got %q", status.LastError)
		}
		assertNotContains(t, err.Error(), tunnelTestNgrokToken)
		assertNotContains(t, status.LastError, tunnelTestNgrokToken)
	})
}

// tunnelStreamingProcess emulates a real child process whose stdout is a
// kernel-buffered pipe: the writer fills the buffer up front and then parks
// until it is killed, so only Kill/Wait can end it. Reads are deliberately
// slow, so a caller that samples the output without waiting for the reader
// goroutine both loses data and races that goroutine.
type tunnelStreamingProcess struct {
	mu        sync.Mutex
	cond      *sync.Cond
	buffer    bytes.Buffer
	closed    bool
	readDelay time.Duration
	written   atomic.Int64
	stop      chan struct{}
	stopOnce  sync.Once
	wrote     chan struct{}
}

func newTunnelStreamingProcess(chunk []byte, repeats int, readDelay time.Duration) *tunnelStreamingProcess {
	proc := &tunnelStreamingProcess{
		readDelay: readDelay,
		stop:      make(chan struct{}),
		wrote:     make(chan struct{}),
	}
	proc.cond = sync.NewCond(&proc.mu)
	go func() {
		defer close(proc.wrote)
		for i := 0; i < repeats; i++ {
			proc.mu.Lock()
			n, _ := proc.buffer.Write(chunk)
			proc.written.Add(int64(n))
			proc.cond.Broadcast()
			proc.mu.Unlock()
		}
		<-proc.stop
	}()
	return proc
}

func (p *tunnelStreamingProcess) Read(b []byte) (int, error) {
	// The delay sits outside the lock: a slow drain must never block Kill or
	// the writer goroutine, which is what makes the assertion below exact.
	if p.readDelay > 0 {
		time.Sleep(p.readDelay)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for p.buffer.Len() == 0 && !p.closed {
		p.cond.Wait()
	}
	if p.buffer.Len() == 0 {
		return 0, io.EOF
	}
	return p.buffer.Read(b)
}

func (p *tunnelStreamingProcess) Kill() error {
	p.stopOnce.Do(func() { close(p.stop) })
	return nil
}

// Wait releases the buffered output and returns only once the writer has
// emitted the whole payload, like a kernel pipe that keeps data after exit.
func (p *tunnelStreamingProcess) Wait() error {
	<-p.stop
	<-p.wrote
	p.mu.Lock()
	p.closed = true
	p.cond.Broadcast()
	p.mu.Unlock()
	return nil
}

// TestRunTunnelCommandTimeoutReturnsCompleteOutputWithoutRace pins H7: a
// one-shot tunnel command that times out while streaming must return every
// byte the child wrote, without the reader goroutine racing the caller.
func TestRunTunnelCommandTimeoutReturnsCompleteOutputWithoutRace(t *testing.T) {
	h := newTunnelTestHarness(t, HubConfig{})
	chunk := bytes.Repeat([]byte("x"), 4096)
	const repeats = 100
	proc := newTunnelStreamingProcess(chunk, repeats, 20*time.Millisecond)
	h.launcher.setBuild(func(tunnelCommandSpec) tunnelProcess { return proc })

	start := time.Now()
	out, err := h.service.runTunnelCommand(context.Background(), tunnelCommandSpec{
		Binary: "cloudflared",
		Args:   []string{"tunnel", "--url", "http://127.0.0.1:18080"},
	}, time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "did not finish in time") {
		t.Fatalf("runTunnelCommand error = %v, want timeout", err)
	}
	if elapsed := time.Since(start); elapsed > 10*time.Second {
		t.Fatalf("runTunnelCommand took %s, want a bounded wait", elapsed)
	}

	want := int64(len(chunk) * repeats)
	if written := proc.written.Load(); written != want {
		t.Fatalf("streaming process wrote %d bytes, want %d", written, want)
	}
	if int64(len(out)) != want {
		t.Fatalf("timeout output = %d bytes, want all %d bytes captured after Kill/Wait", len(out), want)
	}
}

func TestTunnelConfigUpdateClearsStaleErrorPhase(t *testing.T) {
	h := newTunnelTestHarness(t, HubConfig{
		APIKeys: tunnelTestEnabledKeys(),
		Tunnel:  &TunnelConfig{Provider: "cloudflared", CloudflareMode: "quick"},
	})
	h.launcher.setBuild(func(tunnelCommandSpec) tunnelProcess {
		return newTunnelFakeOneShot("quick tunnel provisioning failed with status 429: [10000] Tunnelstore request failed\n")
	})
	cookie, csrf := h.login(t)

	rec := h.do(t, http.MethodPost, "/api/hub/tunnel/start", "{}", cookie, csrf)
	if rec.Code == http.StatusOK {
		t.Fatal("expected failed start")
	}
	if failed := h.service.Status(); failed.Phase != tunnelPhaseError || failed.LastError == "" {
		t.Fatalf("expected error phase before config change, got %+v", failed)
	}

	rec = h.do(t, http.MethodPut, "/api/hub/tunnel/config", `{"provider":"tailscale"}`, cookie, csrf)
	if rec.Code != http.StatusOK {
		t.Fatalf("PUT tunnel config = %d: %s", rec.Code, rec.Body.String())
	}
	after := decodeTunnelStatus(t, rec)
	if after.Phase != tunnelPhaseStopped || after.LastError != "" {
		t.Fatalf("config update should clear stale error phase/message, got phase=%q last_error=%q", after.Phase, after.LastError)
	}
}

type staleWatcherTunnelProcess struct {
	*tunnelFakeProcess
	waitCalls   atomic.Int32
	watcherGate chan struct{}
	watcherErr  error
}

func (p *staleWatcherTunnelProcess) Wait() error {
	call := p.waitCalls.Add(1)
	if call == 1 {
		<-p.watcherGate
		return p.watcherErr
	}
	return p.tunnelFakeProcess.Wait()
}

func TestStaleTunnelWatcherDoesNotClobberRestartedTunnel(t *testing.T) {
	h := newTunnelTestHarness(t, HubConfig{
		APIKeys: tunnelTestEnabledKeys(),
		Tunnel:  &TunnelConfig{Provider: "cloudflared", CloudflareMode: "quick"},
	})
	watcherGate := make(chan struct{})
	procA := &staleWatcherTunnelProcess{
		tunnelFakeProcess: newTunnelFakeProcess("https://alpha.trycloudflare.com"),
		watcherGate:       watcherGate,
		watcherErr:        errors.New("stale process A exited"),
	}
	procB := newTunnelFakeProcess("https://beta.trycloudflare.com")
	var launches atomic.Int32
	h.launcher.setBuild(func(tunnelCommandSpec) tunnelProcess {
		if launches.Add(1) == 1 {
			return procA
		}
		return procB
	})

	statusA, err := h.service.Start(context.Background())
	if err != nil || !statusA.Running || statusA.PublicURL != "https://alpha.trycloudflare.com" {
		t.Fatalf("Start(A) = (%+v, %v)", statusA, err)
	}

	// Ensure watcher goroutine for A is already parked in procA.Wait() before Stop().
	deadline := time.Now().Add(time.Second)
	for procA.waitCalls.Load() < 1 && time.Now().Before(deadline) {
		time.Sleep(2 * time.Millisecond)
	}

	if _, err := h.service.Stop(context.Background()); err != nil {
		t.Fatalf("Stop(A): %v", err)
	}

	statusB, err := h.service.Start(context.Background())
	if err != nil || !statusB.Running || statusB.PublicURL != "https://beta.trycloudflare.com" {
		t.Fatalf("Start(B) = (%+v, %v)", statusB, err)
	}

	// Now release stale watcher A after tunnel B is running.
	close(watcherGate)
	time.Sleep(30 * time.Millisecond)

	cur := h.service.Status()
	if cur.Phase != tunnelPhaseRunning || !cur.Running || cur.PublicURL != "https://beta.trycloudflare.com" || cur.LastError != "" {
		t.Fatalf("stale watcher A clobbered tunnel B: %+v", cur)
	}

	// Stop(B) must still cleanly terminate procB.
	if _, err := h.service.Stop(context.Background()); err != nil {
		t.Fatalf("Stop(B): %v", err)
	}
	select {
	case <-procB.done:
	case <-time.After(time.Second):
		t.Fatal("Stop(B) did not kill procB because stopFn was lost")
	}
}
