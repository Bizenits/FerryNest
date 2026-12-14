//go:build !windows

package engine

import (
	"os/exec"
	"syscall"
)

// hideWindow puts the engine in its own process group so terminal signals
// (Ctrl+C) reach FoldFerry first, which then shuts the engine down cleanly.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func isEngineProcess(pid int) bool {
	out, err := exec.Command("ps", "-p", itoa(pid), "-o", "comm=").Output()
	return err == nil && containsFold(string(out), "syncthing")
}
