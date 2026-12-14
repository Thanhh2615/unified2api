package hub

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
)

// startTailscaleTunnel enables `tailscale funnel --bg <gateway port>` and reports
// the node's public DNS name. Tailscale daemonizes, so stopping runs
// `tailscale funnel --bg off` instead of signalling a child process.
func (s *TunnelService) startTailscaleTunnel(ctx context.Context, cfg TunnelConfig, target string) (tunnelRuntime, error) {
	binary, err := s.resolveTunnelBinary(tunnelProviderTailscale, cfg.TailscaleBinary)
	if err != nil {
		return tunnelRuntime{}, err
	}
	port, err := tunnelTargetPort(target)
	if err != nil {
		return tunnelRuntime{}, &tunnelError{code: tunnelCodeInvalidConfig, message: err.Error()}
	}
	env := whitelistedTunnelEnv()
	funnelOff := tunnelCommandSpec{Binary: binary, Args: []string{"funnel", "--bg", "off"}, Env: env}

	output, err := s.runTunnelCommand(ctx, tunnelCommandSpec{Binary: binary, Args: []string{"funnel", "--bg", port}, Env: env}, s.readyTimeout)
	if err != nil {
		return tunnelRuntime{}, &tunnelError{
			code:    tunnelCodeStartFailed,
			message: "tailscale funnel failed: " + tunnelCommandFailure(output, err),
		}
	}

	statusOutput, err := s.runTunnelCommand(ctx, tunnelCommandSpec{Binary: binary, Args: []string{"status", "--json"}, Env: env}, s.readyTimeout)
	if err != nil {
		_, _ = s.runTunnelCommand(context.Background(), funnelOff, s.stopTimeout)
		return tunnelRuntime{}, &tunnelError{
			code:    tunnelCodeStartFailed,
			message: "tailscale status failed: " + tunnelCommandFailure(statusOutput, err),
		}
	}
	host, err := tailscaleDNSName(statusOutput)
	if err != nil {
		_, _ = s.runTunnelCommand(context.Background(), funnelOff, s.stopTimeout)
		return tunnelRuntime{}, err
	}

	return tunnelRuntime{
		PublicURL: "https://" + host,
		stop: func(stopCtx context.Context) error {
			stopOutput, stopErr := s.runTunnelCommand(stopCtx, funnelOff, s.stopTimeout)
			if stopErr != nil {
				return errors.New("tailscale funnel off failed: " + tunnelCommandFailure(stopOutput, stopErr))
			}
			return nil
		},
	}, nil
}

// tailscaleDNSName extracts Self.DNSName from `tailscale status --json`.
func tailscaleDNSName(output string) (string, error) {
	start := strings.Index(output, "{")
	if start < 0 {
		return "", &tunnelError{code: tunnelCodeStartFailed, message: "tailscale status returned no JSON node state"}
	}
	var status struct {
		Self struct {
			DNSName string `json:"DNSName"`
		} `json:"Self"`
	}
	if err := json.Unmarshal([]byte(output[start:]), &status); err != nil {
		return "", &tunnelError{code: tunnelCodeStartFailed, message: "tailscale status returned unreadable JSON"}
	}
	host, err := normalizeTunnelHostname(status.Self.DNSName)
	if err != nil || host == "" {
		return "", &tunnelError{code: tunnelCodeStartFailed, message: "tailscale status reported no node DNS name"}
	}
	return host, nil
}

// tunnelCommandFailure renders the last output line of a failed command.
func tunnelCommandFailure(output string, err error) string {
	if err == nil {
		return ""
	}
	lines := strings.Split(strings.TrimSpace(output), "\n")
	last := strings.TrimSpace(lines[len(lines)-1])
	if last == "" {
		return err.Error()
	}
	return last + " (" + err.Error() + ")"
}
