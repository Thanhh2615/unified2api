package hub

import (
	"context"
	"encoding/json"
	"strings"
)

// startNgrokTunnel supervises `ngrok http <gateway>` and reports the URL from its
// JSON log stream. The authtoken is passed through NGROK_AUTHTOKEN only.
func (s *TunnelService) startNgrokTunnel(ctx context.Context, cfg TunnelConfig, target string) (tunnelRuntime, error) {
	binary, err := s.resolveTunnelBinary(tunnelProviderNgrok, cfg.NgrokBinary)
	if err != nil {
		return tunnelRuntime{}, err
	}
	address, err := tunnelTargetListen(target)
	if err != nil {
		return tunnelRuntime{}, &tunnelError{code: tunnelCodeInvalidConfig, message: err.Error()}
	}

	args := []string{"http", address, "--log", "stdout", "--log-format", "json"}
	if cfg.NgrokDomain != "" {
		args = append(args, "--url", cfg.NgrokDomain)
	}
	var secretEnv []string
	if cfg.NgrokAuthToken != "" {
		secretEnv = append(secretEnv, "NGROK_AUTHTOKEN="+cfg.NgrokAuthToken)
	}

	spec := tunnelCommandSpec{Binary: binary, Args: args, Env: whitelistedTunnelEnv(secretEnv...)}
	return s.superviseStreamingTunnel(ctx, spec, parseNgrokTunnelURL)
}

// parseNgrokTunnelURL accepts the `started tunnel` record whose URL is https.
func parseNgrokTunnelURL(line string) (tunnelEndpoint, bool) {
	if !strings.HasPrefix(line, "{") {
		return tunnelEndpoint{}, false
	}
	var entry struct {
		Message string `json:"msg"`
		URL     string `json:"url"`
	}
	if err := json.Unmarshal([]byte(line), &entry); err != nil {
		return tunnelEndpoint{}, false
	}
	if !strings.Contains(strings.ToLower(entry.Message), "started tunnel") {
		return tunnelEndpoint{}, false
	}
	url := strings.TrimSuffix(strings.TrimSpace(entry.URL), "/")
	if !strings.HasPrefix(strings.ToLower(url), "https://") {
		return tunnelEndpoint{}, false
	}
	return tunnelEndpoint{publicURL: url}, true
}
