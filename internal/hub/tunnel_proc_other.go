//go:build !windows

package hub

import "os/exec"

// configureTunnelCmd is a no-op outside Windows, where no console window is spawned.
func configureTunnelCmd(cmd *exec.Cmd) {
	_ = cmd
}
