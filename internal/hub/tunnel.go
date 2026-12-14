package hub

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"unified2api/internal/security"
)

var ngrokErrorCodePattern = regexp.MustCompile(`ERR_NGROK_[0-9]+`)

const (
	tunnelProviderCloudflared = "cloudflared"
	tunnelProviderTailscale   = "tailscale"
	tunnelProviderNgrok       = "ngrok"

	tunnelModeNamed = "named"
	tunnelModeQuick = "quick"

	tunnelPhaseStopped  = "stopped"
	tunnelPhaseStarting = "starting"
	tunnelPhaseRunning  = "running"
	tunnelPhaseError    = "error"

	tunnelCodeNoAPIKeys      = "no_enabled_api_keys"
	tunnelCodeInvalidConfig  = "invalid_tunnel_config"
	tunnelCodeBinaryNotFound = "binary_not_found"
	tunnelCodeAlreadyRunning = "tunnel_already_running"
	tunnelCodeNotReady       = "tunnel_not_ready"
	tunnelCodeStartFailed    = "tunnel_start_failed"

	tunnelReadyTimeout = 20 * time.Second
	tunnelStopTimeout  = 10 * time.Second

	// tunnelQuickSSEWarning states the Cloudflare limitation honestly instead of
	// letting a streamed request fail behind a quick tunnel.
	tunnelQuickSSEWarning = "Cloudflare Quick Tunnel does not support SSE streaming; use a named Cloudflare tunnel, Tailscale Funnel or ngrok for stream: true."

	tunnelCloudflaredInstallURL = "https://developers.cloudflare.com/cloudflare-one/connections/connect-networks/downloads/"
	tunnelTailscaleInstallURL   = "https://tailscale.com/download"
	tunnelNgrokInstallURL       = "https://ngrok.com/download"

	windowsTailscaleBinary = `C:\Program Files\Tailscale\tailscale.exe`
)

// TunnelConfig holds the gateway tunnel settings. Secret fields never leave the
// host: they are passed to the child process environment only.
type TunnelConfig struct {
	Provider             string `json:"provider,omitempty"`               // cloudflared | tailscale | ngrok
	CloudflareMode       string `json:"cloudflare_mode,omitempty"`        // named | quick
	CloudflareToken      string `json:"cloudflare_token,omitempty"`       // secret; TUNNEL_TOKEN only
	CloudflareConfigPath string `json:"cloudflare_config_path,omitempty"` // optional local config.yml for a named tunnel
	CloudflareHostname   string `json:"cloudflare_hostname,omitempty"`    // reported https://<hostname> for a named tunnel
	CloudflareBinary     string `json:"cloudflare_binary,omitempty"`
	NgrokAuthToken       string `json:"ngrok_authtoken,omitempty"` // secret; NGROK_AUTHTOKEN only
	NgrokDomain          string `json:"ngrok_domain,omitempty"`    // optional reserved static domain
	NgrokBinary          string `json:"ngrok_binary,omitempty"`
	TailscaleBinary      string `json:"tailscale_binary,omitempty"`
}

// TunnelPublicConfigView is the secret-free subset of TunnelConfig exposed to the WebUI.
type TunnelPublicConfigView struct {
	Provider             string `json:"provider"`
	CloudflareMode       string `json:"cloudflare_mode,omitempty"`
	CloudflareConfigPath string `json:"cloudflare_config_path,omitempty"`
	CloudflareHostname   string `json:"cloudflare_hostname,omitempty"`
	CloudflareBinary     string `json:"cloudflare_binary,omitempty"`
	NgrokDomain          string `json:"ngrok_domain,omitempty"`
	NgrokBinary          string `json:"ngrok_binary,omitempty"`
	TailscaleBinary      string `json:"tailscale_binary,omitempty"`
}

// TunnelBackendProbe reports whether a tunnel binary is available locally.
type TunnelBackendProbe struct {
	Installed  bool   `json:"installed"`
	BinaryPath string `json:"binary_path,omitempty"`
	InstallURL string `json:"install_url"`
}

// TunnelStatus is the state snapshot returned by GET /api/hub/tunnel.
type TunnelStatus struct {
	Provider           string                        `json:"provider"`
	Mode               string                        `json:"mode,omitempty"`
	Phase              string                        `json:"phase"`
	Running            bool                          `json:"running"`
	PublicURL          string                        `json:"public_url,omitempty"`
	APIURL             string                        `json:"api_url,omitempty"`
	TargetURL          string                        `json:"target_url"`
	SSESupported       bool                          `json:"sse_supported"`
	SSEWarning         string                        `json:"sse_warning,omitempty"`
	HasEnabledAPIKeys  bool                          `json:"has_enabled_api_keys"`
	HasCloudflareToken bool                          `json:"has_cloudflare_token"`
	HasNgrokAuthToken  bool                          `json:"has_ngrok_authtoken"`
	Config             TunnelPublicConfigView        `json:"config"`
	Backends           map[string]TunnelBackendProbe `json:"backends"`
	LastError          string                        `json:"last_error,omitempty"`
}

// tunnelError carries the machine-readable code the Admin API returns.
type tunnelError struct {
	code    string
	message string
}

func (e *tunnelError) Error() string { return e.message }

func tunnelErrorCode(err error) string {
	var target *tunnelError
	if errors.As(err, &target) && target.code != "" {
		return target.code
	}
	return tunnelCodeStartFailed
}

func tunnelHTTPStatus(code string) int {
	if code == tunnelCodeAlreadyRunning {
		return http.StatusConflict
	}
	return http.StatusBadRequest
}

// tunnelCommandSpec is a fully resolved child process launch.
type tunnelCommandSpec struct {
	Binary string
	Args   []string
	Env    []string
}

// tunnelProcess is the subset of *exec.Cmd behaviour the service relies on.
type tunnelProcess interface {
	io.Reader
	Kill() error
	Wait() error
}

// tunnelLauncher starts one child process; tests replace it with a fake.
type tunnelLauncher func(spec tunnelCommandSpec) (tunnelProcess, error)

// tunnelEndpoint is what a backend reports once it is reachable publicly.
type tunnelEndpoint struct {
	publicURL string
}

// tunnelLineParser inspects one output line and reports readiness.
type tunnelLineParser func(line string) (tunnelEndpoint, bool)

type tunnelRuntime struct {
	PublicURL string
	proc      tunnelProcess
	binary    string
	stop      func(context.Context) error
}

// TunnelService supervises exactly one gateway tunnel process. The target URL is
// always derived from the gateway listen address, never from user input.
type TunnelService struct {
	store    *ConfigStore
	keys     *KeyStore
	gateway  string
	redactor *security.Redactor
	logger   *slog.Logger

	lookPath     func(string) (string, error)
	launch       tunnelLauncher
	readyTimeout time.Duration
	stopTimeout  time.Duration

	mu         sync.Mutex
	generation uint64
	phase      string
	publicURL  string
	apiURL     string
	lastErr    string
	stopFn     func(context.Context) error
}

// NewTunnelService builds the tunnel supervisor for the effective gateway listener.
func NewTunnelService(store *ConfigStore, keys *KeyStore, gatewayListen string, redactor *security.Redactor, logger *slog.Logger) *TunnelService {
	if logger == nil {
		logger = slog.Default()
	}
	return &TunnelService{
		store:        store,
		keys:         keys,
		gateway:      strings.TrimSpace(gatewayListen),
		redactor:     redactor,
		logger:       logger,
		lookPath:     exec.LookPath,
		launch:       startTunnelProcess,
		readyTimeout: tunnelReadyTimeout,
		stopTimeout:  tunnelStopTimeout,
		phase:        tunnelPhaseStopped,
	}
}

// ActivePublicURL reports the live public origin of a running tunnel.
func (s *TunnelService) ActivePublicURL() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase != tunnelPhaseRunning {
		return ""
	}
	return s.publicURL
}

// Status renders the current tunnel state without ever echoing a secret.
func (s *TunnelService) Status() TunnelStatus {
	cfg := s.tunnelConfig()
	status := TunnelStatus{
		Provider:           cfg.Provider,
		Mode:               tunnelModeFor(cfg),
		Phase:              tunnelPhaseStopped,
		TargetURL:          tunnelTargetOrEmpty(s.gateway),
		SSESupported:       tunnelSSESupported(cfg),
		HasEnabledAPIKeys:  s.hasEnabledAPIKeys(),
		HasCloudflareToken: cfg.CloudflareToken != "",
		HasNgrokAuthToken:  cfg.NgrokAuthToken != "",
		Config:             tunnelPublicConfigView(cfg),
		Backends:           s.probeTunnelBackends(cfg),
	}
	if !status.SSESupported && cfg.Provider == tunnelProviderCloudflared && tunnelModeFor(cfg) == tunnelModeQuick {
		status.SSEWarning = tunnelQuickSSEWarning
	}

	s.mu.Lock()
	if s.phase != "" {
		status.Phase = s.phase
	}
	status.Running = s.phase == tunnelPhaseRunning
	status.PublicURL = s.publicURL
	status.APIURL = s.apiURL
	status.LastError = s.lastErr
	s.mu.Unlock()
	return status
}

// Start launches the configured backend pointed at the derived gateway URL.
func (s *TunnelService) Start(ctx context.Context) (TunnelStatus, error) {
	if err := s.beginStart(); err != nil {
		return s.Status(), err
	}
	cfg, target, err := s.prepareStart()
	if err != nil {
		sealed := s.sealFailure(err, tunnelPhaseStopped)
		return s.Status(), sealed
	}
	runtime, err := s.launchBackend(ctx, cfg, target)
	if err != nil {
		sealed := s.sealFailure(err, tunnelPhaseError)
		return s.Status(), sealed
	}

	s.mu.Lock()
	s.generation++
	gen := s.generation
	s.phase = tunnelPhaseRunning
	s.publicURL = runtime.PublicURL
	s.apiURL = strings.TrimSuffix(runtime.PublicURL, "/") + "/v1"
	s.stopFn = runtime.stop
	s.lastErr = ""
	s.mu.Unlock()
	if runtime.proc != nil {
		go s.watchTunnelProcess(runtime.proc, runtime.binary, gen)
	}

	s.logger.Info("gateway tunnel running",
		"component", "tunnel",
		"provider", cfg.Provider,
		"mode", tunnelModeFor(cfg),
		"public_url", runtime.PublicURL,
		"target_url", target,
	)
	return s.Status(), nil
}

// Stop terminates the supervised backend and always returns to a stopped phase.
func (s *TunnelService) Stop(ctx context.Context) (TunnelStatus, error) {
	s.mu.Lock()
	s.generation++
	stop := s.stopFn
	s.stopFn = nil
	s.phase = tunnelPhaseStopped
	s.publicURL = ""
	s.apiURL = ""
	s.mu.Unlock()

	if stop == nil {
		return s.Status(), nil
	}
	stopCtx, cancel := context.WithTimeout(tunnelContext(ctx), s.stopTimeout)
	defer cancel()
	if err := stop(stopCtx); err != nil {
		sealed := s.sealFailure(err, tunnelPhaseError)
		return s.Status(), sealed
	}
	s.mu.Lock()
	s.lastErr = ""
	s.mu.Unlock()
	s.logger.Info("gateway tunnel stopped", "component", "tunnel")
	return s.Status(), nil
}

// ResetError clears a stale error phase and message after configuration changes.
func (s *TunnelService) ResetError() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase == tunnelPhaseError {
		s.phase = tunnelPhaseStopped
	}
	if s.phase != tunnelPhaseRunning && s.phase != tunnelPhaseStarting {
		s.lastErr = ""
	}
}

func (s *TunnelService) beginStart() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.phase == tunnelPhaseStarting || s.phase == tunnelPhaseRunning {
		return &tunnelError{code: tunnelCodeAlreadyRunning, message: "a gateway tunnel is already running"}
	}
	s.generation++
	s.phase = tunnelPhaseStarting
	s.publicURL = ""
	s.apiURL = ""
	s.lastErr = ""
	return nil
}

func (s *TunnelService) prepareStart() (TunnelConfig, string, error) {
	if !s.hasEnabledAPIKeys() {
		return TunnelConfig{}, "", &tunnelError{
			code:    tunnelCodeNoAPIKeys,
			message: "enable at least one Hub API key before publishing the gateway",
		}
	}
	cfg, err := normalizeTunnelConfig(s.tunnelConfigRaw())
	if err != nil {
		return TunnelConfig{}, "", &tunnelError{code: tunnelCodeInvalidConfig, message: err.Error()}
	}
	if cfg.Provider == tunnelProviderCloudflared && tunnelModeFor(cfg) == tunnelModeNamed &&
		cfg.CloudflareToken == "" && cfg.CloudflareConfigPath == "" {
		return TunnelConfig{}, "", &tunnelError{
			code:    tunnelCodeInvalidConfig,
			message: "a named Cloudflare tunnel requires a tunnel token or a config file path",
		}
	}
	target, err := deriveTunnelTargetURL(s.gateway)
	if err != nil {
		return TunnelConfig{}, "", &tunnelError{code: tunnelCodeInvalidConfig, message: err.Error()}
	}
	return cfg, target, nil
}

func (s *TunnelService) launchBackend(ctx context.Context, cfg TunnelConfig, target string) (tunnelRuntime, error) {
	switch cfg.Provider {
	case tunnelProviderCloudflared:
		return s.startCloudflaredTunnel(ctx, cfg, target)
	case tunnelProviderTailscale:
		return s.startTailscaleTunnel(ctx, cfg, target)
	case tunnelProviderNgrok:
		return s.startNgrokTunnel(ctx, cfg, target)
	default:
		return tunnelRuntime{}, &tunnelError{
			code:    tunnelCodeInvalidConfig,
			message: "provider must be cloudflared, tailscale or ngrok",
		}
	}
}

// sealFailure records a redacted failure message and returns the sealed error so
// no caller can echo a secret back to a client or into a log line.
func (s *TunnelService) sealFailure(err error, phase string) *tunnelError {
	sealed := &tunnelError{code: tunnelErrorCode(err), message: s.scrub(err.Error())}
	s.mu.Lock()
	s.generation++
	s.phase = phase
	s.publicURL = ""
	s.apiURL = ""
	s.stopFn = nil
	s.lastErr = sealed.message
	s.mu.Unlock()
	s.logger.Warn("gateway tunnel start failed", "component", "tunnel", "phase", phase, "error", sealed.message)
	return sealed
}

func (s *TunnelService) scrub(value string) string {
	if s.redactor == nil {
		return value
	}
	return s.redactor.Scrub(value)
}

func (s *TunnelService) tunnelConfigRaw() TunnelConfig {
	if s.store == nil {
		return TunnelConfig{}
	}
	if current := s.store.Snapshot().Hub.Tunnel; current != nil {
		return *current
	}
	return TunnelConfig{}
}

func (s *TunnelService) tunnelConfig() TunnelConfig {
	raw := s.tunnelConfigRaw()
	normalized, err := normalizeTunnelConfig(raw)
	if err != nil {
		if raw.Provider == "" {
			raw.Provider = tunnelProviderCloudflared
		}
		return raw
	}
	return normalized
}

func (s *TunnelService) hasEnabledAPIKeys() bool {
	if s.keys != nil {
		for _, key := range s.keys.ListMasked() {
			if key.Enabled {
				return true
			}
		}
		return false
	}
	if s.store == nil {
		return false
	}
	for _, key := range s.store.Snapshot().Hub.APIKeys {
		if key.Enabled {
			return true
		}
	}
	return false
}

func (s *TunnelService) probeTunnelBackends(cfg TunnelConfig) map[string]TunnelBackendProbe {
	providers := []string{tunnelProviderCloudflared, tunnelProviderTailscale, tunnelProviderNgrok}
	out := make(map[string]TunnelBackendProbe, len(providers))
	for _, provider := range providers {
		path, err := s.resolveTunnelBinary(provider, tunnelConfiguredBinary(cfg, provider))
		probe := TunnelBackendProbe{InstallURL: tunnelInstallURL(provider)}
		if err == nil {
			probe.Installed = true
			probe.BinaryPath = path
		}
		out[provider] = probe
	}
	return out
}

func (s *TunnelService) resolveTunnelBinary(provider, configured string) (string, error) {
	candidates := make([]string, 0, 2)
	if trimmed := strings.TrimSpace(configured); trimmed != "" {
		candidates = append(candidates, trimmed)
	} else {
		candidates = append(candidates, defaultTunnelBinaries(provider)...)
	}
	for _, candidate := range candidates {
		if s.lookPath == nil {
			return candidate, nil
		}
		if path, err := s.lookPath(candidate); err == nil && strings.TrimSpace(path) != "" {
			return path, nil
		}
	}
	return "", &tunnelError{
		code:    tunnelCodeBinaryNotFound,
		message: provider + " binary was not found on PATH; install it first",
	}
}

// superviseStreamingTunnel launches a long-running backend and waits until it
// reports a public URL.
func (s *TunnelService) superviseStreamingTunnel(ctx context.Context, spec tunnelCommandSpec, parse tunnelLineParser) (tunnelRuntime, error) {
	proc, err := s.launch(spec)
	if err != nil {
		return tunnelRuntime{}, &tunnelError{
			code:    tunnelCodeStartFailed,
			message: "could not start " + spec.Binary + ": " + err.Error(),
		}
	}
	endpoint, err := s.waitForTunnelReady(ctx, proc, parse)
	if err != nil {
		_ = proc.Kill()
		_ = proc.Wait()
		return tunnelRuntime{}, err
	}
	return tunnelRuntime{
		PublicURL: endpoint.publicURL,
		proc:      proc,
		binary:    spec.Binary,
		stop: func(stopCtx context.Context) error {
			return stopTunnelProcess(stopCtx, proc)
		},
	}, nil
}

func (s *TunnelService) waitForTunnelReady(ctx context.Context, proc tunnelProcess, parse tunnelLineParser) (tunnelEndpoint, error) {
	timeout := s.readyTimeout
	if timeout <= 0 {
		timeout = tunnelReadyTimeout
	}
	reader := bufio.NewReaderSize(proc, 64<<10)
	type ready struct {
		endpoint tunnelEndpoint
		err      error
	}
	results := make(chan ready, 1)
	go func() {
		var (
			bestError string
			lastLine  string
		)
		for {
			line, readErr := reader.ReadString('\n')
			if trimmed := strings.TrimSpace(line); trimmed != "" {
				if endpoint, ok := parse(trimmed); ok {
					results <- ready{endpoint: endpoint}
					go func() { _, _ = io.Copy(io.Discard, reader) }()
					return
				}
				if detail, isErr := extractTunnelOutputDetail(trimmed); detail != "" {
					if isErr {
						bestError = detail
					} else {
						lastLine = detail
					}
				}
			}
			if readErr != nil {
				msg := "the tunnel process exited before it reported a public URL"
				detail := bestError
				if detail == "" {
					detail = lastLine
				}
				if detail = truncateTunnelError(s.scrub(detail), 240); detail != "" {
					msg += ": " + detail
				}
				results <- ready{err: &tunnelError{
					code:    tunnelCodeNotReady,
					message: msg,
				}}
				return
			}
		}
	}()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case result := <-results:
		return result.endpoint, result.err
	case <-timer.C:
		return tunnelEndpoint{}, &tunnelError{
			code:    tunnelCodeNotReady,
			message: fmt.Sprintf("the tunnel did not report a public URL within %s", timeout),
		}
	case <-tunnelContext(ctx).Done():
		return tunnelEndpoint{}, &tunnelError{code: tunnelCodeNotReady, message: "the tunnel start was cancelled"}
	}
}

// watchTunnelProcess moves the service into the error phase when a backend dies
// on its own, so the WebUI never shows a stale public URL. It verifies the
// generation token under s.mu so a stale watcher from a stopped or replaced
// tunnel can never clobber a newer runtime.
func (s *TunnelService) watchTunnelProcess(proc tunnelProcess, binary string, gen uint64) {
	waitErr := proc.Wait()

	message := "the tunnel process exited unexpectedly"
	if waitErr != nil {
		message += ": " + s.scrub(waitErr.Error())
	}
	s.mu.Lock()
	if s.phase != tunnelPhaseRunning || s.generation != gen {
		s.mu.Unlock()
		return
	}
	s.phase = tunnelPhaseError
	s.publicURL = ""
	s.apiURL = ""
	s.stopFn = nil
	s.lastErr = message
	s.mu.Unlock()
	s.logger.Warn("gateway tunnel exited", "component", "tunnel", "binary", binary, "error", message)
}

// runTunnelCommand runs a one-shot tunnel command and returns its combined output.
func (s *TunnelService) runTunnelCommand(ctx context.Context, spec tunnelCommandSpec, timeout time.Duration) (string, error) {
	proc, err := s.launch(spec)
	if err != nil {
		return "", err
	}
	if timeout <= 0 {
		timeout = s.readyTimeout
	}

	// Capture the output on one goroutine and hand it over through a buffered
	// channel: Kill releases the child's pipe, so the reader always reaches EOF
	// and the caller never samples a buffer the reader is still writing.
	outCh := make(chan string, 1)
	go func() {
		data, _ := io.ReadAll(io.LimitReader(proc, 1<<20))
		_, _ = io.Copy(io.Discard, proc)
		outCh <- string(data)
	}()
	waitDone := make(chan error, 1)
	go func() { waitDone <- proc.Wait() }()

	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case waitErr := <-waitDone:
		output := <-outCh
		if waitErr != nil {
			return output, waitErr
		}
		return output, nil
	case <-timer.C:
		_ = proc.Kill()
		<-waitDone
		return <-outCh, errors.New("the tunnel command did not finish in time")
	case <-tunnelContext(ctx).Done():
		_ = proc.Kill()
		<-waitDone
		return <-outCh, errors.New("the tunnel command was cancelled")
	}
}

func stopTunnelProcess(ctx context.Context, proc tunnelProcess) error {
	_ = proc.Kill()
	waitDone := make(chan struct{})
	go func() {
		_ = proc.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
		return nil
	case <-tunnelContext(ctx).Done():
		return errors.New("the tunnel process did not exit within the stop timeout")
	}
}

// startTunnelProcess launches a real child process with merged stdout/stderr.
func startTunnelProcess(spec tunnelCommandSpec) (tunnelProcess, error) {
	reader, writer := io.Pipe()
	cmd := exec.Command(spec.Binary, spec.Args...)
	cmd.Env = spec.Env
	cmd.Stdout = writer
	cmd.Stderr = writer
	configureTunnelCmd(cmd)
	if err := cmd.Start(); err != nil {
		_ = writer.Close()
		_ = reader.Close()
		return nil, err
	}
	child := &execTunnelProcess{cmd: cmd, reader: reader, writer: writer, done: make(chan struct{})}
	go func() {
		child.waitErr = cmd.Wait()
		_ = writer.Close()
		close(child.done)
	}()
	return child, nil
}

type execTunnelProcess struct {
	cmd     *exec.Cmd
	reader  *io.PipeReader
	writer  *io.PipeWriter
	done    chan struct{}
	waitErr error
}

func (p *execTunnelProcess) Read(b []byte) (int, error) { return p.reader.Read(b) }

func (p *execTunnelProcess) Kill() error {
	if p.cmd.Process == nil {
		return nil
	}
	return p.cmd.Process.Kill()
}

func (p *execTunnelProcess) Wait() error {
	<-p.done
	return p.waitErr
}

func tunnelContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	if ctx.Err() == nil {
		return ctx
	}
	return context.Background()
}

// whitelistedTunnelEnv passes only the OS variables a tunnel binary needs plus
// the backend's explicit secret, never the whole host environment.
func whitelistedTunnelEnv(extra ...string) []string {
	keys := []string{
		"PATH", "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA", "SYSTEMROOT", "TEMP", "TMP",
		"XDG_CONFIG_HOME", "XDG_CACHE_HOME", "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY",
		"http_proxy", "https_proxy", "no_proxy",
	}
	env := make([]string, 0, len(keys)+len(extra))
	for _, key := range keys {
		if value, ok := os.LookupEnv(key); ok && value != "" {
			env = append(env, key+"="+value)
		}
	}
	return append(env, extra...)
}

// deriveTunnelTargetURL turns the effective gateway listener into the only URL a
// tunnel may ever target, normalizing wildcard binds to loopback.
func deriveTunnelTargetURL(listen string) (string, error) {
	trimmed := strings.TrimSpace(listen)
	if trimmed == "" || strings.Contains(trimmed, "://") {
		return "", errors.New("gateway listen address must be host:port")
	}
	host, port, err := net.SplitHostPort(trimmed)
	if err != nil || port == "" {
		return "", fmt.Errorf("gateway listen address %q must be host:port", trimmed)
	}
	if _, err := strconv.Atoi(port); err != nil {
		return "", fmt.Errorf("gateway listen address %q has an invalid port", trimmed)
	}
	switch host {
	case "", "0.0.0.0", "::", "0:0:0:0:0:0:0:0", "localhost":
		host = "127.0.0.1"
	}
	return "http://" + net.JoinHostPort(host, port), nil
}

func tunnelTargetOrEmpty(listen string) string {
	target, err := deriveTunnelTargetURL(listen)
	if err != nil {
		return ""
	}
	return target
}

func tunnelTargetListen(target string) (string, error) {
	hostPort := strings.TrimPrefix(target, "http://")
	if hostPort == target {
		return "", errors.New("tunnel target must be an http URL")
	}
	if _, _, err := net.SplitHostPort(hostPort); err != nil {
		return "", err
	}
	return hostPort, nil
}

func tunnelTargetPort(target string) (string, error) {
	hostPort, err := tunnelTargetListen(target)
	if err != nil {
		return "", err
	}
	_, port, err := net.SplitHostPort(hostPort)
	if err != nil {
		return "", err
	}
	if port == "" {
		return "", errors.New("tunnel target has no port")
	}
	return port, nil
}

func normalizeTunnelConfig(cfg TunnelConfig) (TunnelConfig, error) {
	out := TunnelConfig{
		Provider:             strings.ToLower(strings.TrimSpace(cfg.Provider)),
		CloudflareMode:       strings.ToLower(strings.TrimSpace(cfg.CloudflareMode)),
		CloudflareToken:      strings.TrimSpace(cfg.CloudflareToken),
		CloudflareConfigPath: strings.TrimSpace(cfg.CloudflareConfigPath),
		CloudflareBinary:     strings.TrimSpace(cfg.CloudflareBinary),
		NgrokAuthToken:       strings.TrimSpace(cfg.NgrokAuthToken),
		NgrokBinary:          strings.TrimSpace(cfg.NgrokBinary),
		TailscaleBinary:      strings.TrimSpace(cfg.TailscaleBinary),
	}
	if out.Provider == "" {
		out.Provider = tunnelProviderCloudflared
	}
	switch out.Provider {
	case tunnelProviderCloudflared, tunnelProviderTailscale, tunnelProviderNgrok:
	default:
		return TunnelConfig{}, errors.New("provider must be cloudflared, tailscale or ngrok")
	}

	hostname, err := normalizeTunnelHostname(cfg.CloudflareHostname)
	if err != nil {
		return TunnelConfig{}, fmt.Errorf("cloudflare_hostname %w", err)
	}
	out.CloudflareHostname = hostname
	domain, err := normalizeTunnelHostname(cfg.NgrokDomain)
	if err != nil {
		return TunnelConfig{}, fmt.Errorf("ngrok_domain %w", err)
	}
	out.NgrokDomain = domain

	if out.CloudflareMode == "" {
		if out.CloudflareToken != "" || out.CloudflareConfigPath != "" {
			out.CloudflareMode = tunnelModeNamed
		} else {
			out.CloudflareMode = tunnelModeQuick
		}
	}
	switch out.CloudflareMode {
	case tunnelModeNamed, tunnelModeQuick:
	default:
		return TunnelConfig{}, errors.New("cloudflare_mode must be named or quick")
	}
	return out, nil
}

func normalizeTunnelHostname(raw string) (string, error) {
	trimmed := strings.ToLower(strings.TrimSpace(raw))
	if trimmed == "" {
		return "", nil
	}
	candidate := strings.TrimSuffix(trimmed, ".")
	if candidate == "" || !strings.Contains(candidate, ".") || strings.HasPrefix(candidate, ".") ||
		strings.HasSuffix(candidate, ".") || strings.ContainsAny(candidate, " \t/\\?#@:;,*") {
		return "", errors.New("must be a bare hostname such as api.example.com")
	}
	return candidate, nil
}

func tunnelModeFor(cfg TunnelConfig) string {
	if cfg.Provider != tunnelProviderCloudflared {
		return ""
	}
	if cfg.CloudflareMode == "" {
		return tunnelModeQuick
	}
	return cfg.CloudflareMode
}

func tunnelSSESupported(cfg TunnelConfig) bool {
	if cfg.Provider != tunnelProviderCloudflared {
		return cfg.Provider != ""
	}
	return tunnelModeFor(cfg) != tunnelModeQuick
}

func tunnelPublicConfigView(cfg TunnelConfig) TunnelPublicConfigView {
	return TunnelPublicConfigView{
		Provider:             cfg.Provider,
		CloudflareMode:       tunnelModeFor(cfg),
		CloudflareConfigPath: cfg.CloudflareConfigPath,
		CloudflareHostname:   cfg.CloudflareHostname,
		CloudflareBinary:     cfg.CloudflareBinary,
		NgrokDomain:          cfg.NgrokDomain,
		NgrokBinary:          cfg.NgrokBinary,
		TailscaleBinary:      cfg.TailscaleBinary,
	}
}

func tunnelConfiguredBinary(cfg TunnelConfig, provider string) string {
	switch provider {
	case tunnelProviderCloudflared:
		return cfg.CloudflareBinary
	case tunnelProviderTailscale:
		return cfg.TailscaleBinary
	case tunnelProviderNgrok:
		return cfg.NgrokBinary
	default:
		return ""
	}
}

func defaultTunnelBinaries(provider string) []string {
	switch provider {
	case tunnelProviderCloudflared:
		return []string{"cloudflared", "cloudflared.exe"}
	case tunnelProviderNgrok:
		return []string{"ngrok", "ngrok.exe"}
	case tunnelProviderTailscale:
		return []string{"tailscale", "tailscale.exe", windowsTailscaleBinary}
	default:
		return nil
	}
}

func tunnelInstallURL(provider string) string {
	switch provider {
	case tunnelProviderCloudflared:
		return tunnelCloudflaredInstallURL
	case tunnelProviderTailscale:
		return tunnelTailscaleInstallURL
	default:
		return tunnelNgrokInstallURL
	}
}

// Admin handlers. They live on the WebUI listener only; the gateway listener
// never mounts them.

func (s *AdminServer) handleGetTunnel(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeAuthJSON(w, http.StatusOK, s.tunnel.Status())
}

func (s *AdminServer) handlePutTunnelConfig(w http.ResponseWriter, r *http.Request) {
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 64<<10))
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", "Could not read tunnel settings payload.")
		return
	}
	var input struct {
		Provider             *string `json:"provider"`
		CloudflareMode       *string `json:"cloudflare_mode"`
		CloudflareToken      *string `json:"cloudflare_token"`
		ClearCloudflareToken bool    `json:"clear_cloudflare_token"`
		CloudflareConfigPath *string `json:"cloudflare_config_path"`
		CloudflareHostname   *string `json:"cloudflare_hostname"`
		CloudflareBinary     *string `json:"cloudflare_binary"`
		NgrokAuthToken       *string `json:"ngrok_authtoken"`
		ClearNgrokAuthToken  bool    `json:"clear_ngrok_authtoken"`
		NgrokDomain          *string `json:"ngrok_domain"`
		NgrokBinary          *string `json:"ngrok_binary"`
		TailscaleBinary      *string `json:"tailscale_binary"`
	}
	if err := decodeStrictObject(body, &input); err != nil {
		writeAuthError(w, http.StatusBadRequest, "invalid_request", err.Error())
		return
	}

	_, err = s.store.UpdateHub(func(cfg *HubConfig) error {
		next := TunnelConfig{}
		if cfg.Tunnel != nil {
			next = *cfg.Tunnel
		}
		if input.Provider != nil {
			next.Provider = *input.Provider
		}
		if input.CloudflareMode != nil {
			next.CloudflareMode = *input.CloudflareMode
		}
		if input.CloudflareConfigPath != nil {
			next.CloudflareConfigPath = *input.CloudflareConfigPath
		}
		if input.CloudflareHostname != nil {
			next.CloudflareHostname = *input.CloudflareHostname
		}
		if input.CloudflareBinary != nil {
			next.CloudflareBinary = *input.CloudflareBinary
		}
		if input.NgrokDomain != nil {
			next.NgrokDomain = *input.NgrokDomain
		}
		if input.NgrokBinary != nil {
			next.NgrokBinary = *input.NgrokBinary
		}
		if input.TailscaleBinary != nil {
			next.TailscaleBinary = *input.TailscaleBinary
		}
		// An empty secret field preserves the saved secret; an explicit clear
		// flag is the only way to remove one.
		if input.CloudflareToken != nil && strings.TrimSpace(*input.CloudflareToken) != "" {
			next.CloudflareToken = *input.CloudflareToken
		}
		if input.NgrokAuthToken != nil && strings.TrimSpace(*input.NgrokAuthToken) != "" {
			next.NgrokAuthToken = *input.NgrokAuthToken
		}
		if input.ClearCloudflareToken {
			next.CloudflareToken = ""
		}
		if input.ClearNgrokAuthToken {
			next.NgrokAuthToken = ""
		}
		normalized, err := normalizeTunnelConfig(next)
		if err != nil {
			return err
		}
		cfg.Tunnel = &normalized
		return nil
	})
	if err != nil {
		writeAuthError(w, http.StatusBadRequest, tunnelCodeInvalidConfig, s.tunnel.scrub(err.Error()))
		return
	}

	s.refreshAllSecrets()
	s.tunnel.ResetError()
	writeAuthJSON(w, http.StatusOK, s.tunnel.Status())
}

// extractTunnelOutputDetail distills a concise diagnostic reason from a tunnel
// binary's stdout/stderr line (including ngrok JSON logs and cloudflared errors).
func extractTunnelOutputDetail(line string) (string, bool) {
	trimmed := strings.TrimSpace(line)
	if trimmed == "" || strings.Trim(trimmed, "+-|*= ") == "" {
		return "", false
	}
	if strings.HasPrefix(trimmed, "{") {
		var entry struct {
			Level   string `json:"lvl"`
			Message string `json:"msg"`
			Err     string `json:"err"`
		}
		if json.Unmarshal([]byte(trimmed), &entry) == nil {
			lvl := strings.ToLower(strings.TrimSpace(entry.Level))
			isErr := lvl == "eror" || lvl == "error" || lvl == "crit" || lvl == "fatal"
			if isErr {
				text := strings.TrimSpace(entry.Err)
				if text == "" {
					text = strings.TrimSpace(entry.Message)
				}
				if text != "" {
					firstLine := strings.TrimSpace(strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")[0])
					if code := ngrokErrorCodePattern.FindString(text); code != "" && !strings.Contains(firstLine, code) {
						firstLine += " (" + code + ")"
					}
					return firstLine, true
				}
			}
			return "", false
		}
	}
	cleaned := strings.TrimSpace(strings.TrimPrefix(trimmed, "ERROR:"))
	if cleaned == "" {
		return "", false
	}
	lower := strings.ToLower(cleaned)
	isErr := strings.HasPrefix(trimmed, "ERROR:") ||
		strings.Contains(lower, " err ") ||
		strings.Contains(lower, "failed") ||
		strings.Contains(lower, "unauthorized") ||
		strings.Contains(lower, "status 429") ||
		strings.Contains(lower, "err_ngrok_")
	return cleaned, isErr
}

func truncateTunnelError(value string, maxRunes int) string {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || maxRunes <= 0 {
		return ""
	}
	runes := []rune(trimmed)
	if len(runes) <= maxRunes {
		return trimmed
	}
	return strings.TrimSpace(string(runes[:maxRunes])) + "..."
}

func (s *AdminServer) handleStartTunnel(w http.ResponseWriter, r *http.Request) {
	status, err := s.tunnel.Start(context.WithoutCancel(r.Context()))
	if err != nil {
		writeAuthError(w, tunnelHTTPStatus(tunnelErrorCode(err)), tunnelErrorCode(err), err.Error())
		return
	}
	writeAuthJSON(w, http.StatusOK, status)
}

func (s *AdminServer) handleStopTunnel(w http.ResponseWriter, r *http.Request) {
	// A failed stop is surfaced as phase=error plus last_error in the payload, so
	// the response stays a status document as the WebUI expects.
	status, _ := s.tunnel.Stop(context.WithoutCancel(r.Context()))
	writeAuthJSON(w, http.StatusOK, status)
}
