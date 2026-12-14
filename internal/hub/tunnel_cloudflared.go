package hub

import (
	"context"
	"os"
	"strings"
)

// startCloudflaredTunnel supervises `cloudflared` in named or quick mode. The
// tunnel token is passed through TUNNEL_TOKEN only so it never appears in argv.
func (s *TunnelService) startCloudflaredTunnel(ctx context.Context, cfg TunnelConfig, target string) (tunnelRuntime, error) {
	binary, err := s.resolveTunnelBinary(tunnelProviderCloudflared, cfg.CloudflareBinary)
	if err != nil {
		return tunnelRuntime{}, err
	}

	var (
		args          []string
		secretEnv     []string
		parse         tunnelLineParser
		configuredURL string
	)

	if tunnelModeFor(cfg) == tunnelModeQuick {
		args = []string{"tunnel", "--no-autoupdate", "--url", target}
		parse = parseCloudflaredQuickURL
	} else {
		hostname, hostnameErr := cloudflareNamedHostname(cfg)
		if hostnameErr != nil {
			return tunnelRuntime{}, hostnameErr
		}
		configuredURL = "https://" + hostname
		switch {
		case cfg.CloudflareToken != "":
			args = []string{"tunnel", "--no-autoupdate", "run"}
			secretEnv = append(secretEnv, "TUNNEL_TOKEN="+cfg.CloudflareToken)
		case cfg.CloudflareConfigPath != "":
			info, statErr := os.Stat(cfg.CloudflareConfigPath)
			if statErr != nil || info.IsDir() {
				return tunnelRuntime{}, &tunnelError{
					code:    tunnelCodeInvalidConfig,
					message: "the configured Cloudflare config file was not found",
				}
			}
			args = []string{"tunnel", "--no-autoupdate", "--config", cfg.CloudflareConfigPath, "run"}
		default:
			return tunnelRuntime{}, &tunnelError{
				code:    tunnelCodeInvalidConfig,
				message: "a named Cloudflare tunnel requires a tunnel token or a config file path",
			}
		}
		parse = parseCloudflaredEdgeConnection
	}

	spec := tunnelCommandSpec{Binary: binary, Args: args, Env: whitelistedTunnelEnv(secretEnv...)}
	runtime, err := s.superviseStreamingTunnel(ctx, spec, parse)
	if err != nil {
		return tunnelRuntime{}, err
	}
	if configuredURL != "" {
		runtime.PublicURL = configuredURL
	}
	return runtime, nil
}

// cloudflareNamedHostname resolves the hostname a named tunnel serves.
func cloudflareNamedHostname(cfg TunnelConfig) (string, error) {
	if cfg.CloudflareHostname != "" {
		return cfg.CloudflareHostname, nil
	}
	if host := firstCloudflareConfigHostname(cfg.CloudflareConfigPath); host != "" {
		return host, nil
	}
	return "", &tunnelError{
		code:    tunnelCodeInvalidConfig,
		message: "cloudflare_hostname is required so the public URL can be reported",
	}
}

// firstCloudflareConfigHostname reads the first `hostname:` entry of a tunnel config.yml.
func firstCloudflareConfigHostname(path string) string {
	if strings.TrimSpace(path) == "" {
		return ""
	}
	info, err := os.Stat(path)
	if err != nil || info.IsDir() || info.Size() > 1<<20 {
		return ""
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(line), "- "))
		value, ok := strings.CutPrefix(trimmed, "hostname:")
		if !ok {
			continue
		}
		host, hostErr := normalizeTunnelHostname(strings.Trim(strings.TrimSpace(value), `"'`))
		if hostErr == nil && host != "" {
			return host
		}
	}
	return ""
}

// parseCloudflaredQuickURL extracts the assigned trycloudflare.com host, ignoring
// the `api.trycloudflare.com` banner that cloudflared also prints.
func parseCloudflaredQuickURL(line string) (tunnelEndpoint, bool) {
	for _, field := range strings.Fields(line) {
		candidate := strings.Trim(field, "|+*\t '\"")
		rest, ok := strings.CutPrefix(strings.ToLower(candidate), "https://")
		if !ok {
			continue
		}
		host := strings.TrimSuffix(rest, "/")
		if !strings.HasSuffix(host, ".trycloudflare.com") || host == "api.trycloudflare.com" {
			continue
		}
		return tunnelEndpoint{publicURL: "https://" + host}, true
	}
	return tunnelEndpoint{}, false
}

// parseCloudflaredEdgeConnection treats the first registered edge connection as
// readiness, because a named tunnel's URL comes from its configuration.
func parseCloudflaredEdgeConnection(line string) (tunnelEndpoint, bool) {
	lowered := strings.ToLower(line)
	if strings.Contains(lowered, "registered tunnel connection") || strings.Contains(lowered, "connection registered") {
		return tunnelEndpoint{}, true
	}
	return tunnelEndpoint{}, false
}
