//go:build windows

package engine

import (
	"os/exec"
	"syscall"
)

func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}

func isEngineProcess(pid int) bool {
	out, err := exec.Command("tasklist", "/FI", "PID eq "+itoa(pid), "/NH").Output()
	return err == nil && containsFold(string(out), "syncthing")
}
