//go:build windows

package hub

import (
	"os/exec"
	"syscall"
)

// configureTunnelCmd keeps the tunnel child process console window hidden on Windows.
func configureTunnelCmd(cmd *exec.Cmd) {
	if cmd == nil {
		return
	}
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
}
