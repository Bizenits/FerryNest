package platform

import (
	"errors"

	"fmt"
	"github.com/Bizenits/FerryNest/internal/i18n"
	"os"
	"path/filepath"
	"runtime"
)

// Headless autostart (Linux servers/NAS): a systemd user unit is the most
// reliable option; desktop builds use the Wails autostart manager instead.
func systemdUnitPath() string {
	return filepath.Join(HomeDir(), ".config", "systemd", "user", "ferrynest.service")
}

func HeadlessAutostartEnabled() bool {
	if runtime.GOOS != "linux" {
		return false
	}
	_, err := os.Stat(systemdUnitPath())
	return err == nil
}

// SetHeadlessAutostart writes or removes the systemd user unit. The user
// still has to run `systemctl --user enable --now ferrynest` once, which the
// UI shows.
func SetHeadlessAutostart(on bool) error {
	if runtime.GOOS != "linux" {
		return errors.New(i18n.T(i18n.App(), "无界面模式的开机自启仅支持 Linux"))
	}
	p := systemdUnitPath()
	if !on {
		return os.Remove(p)
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	unit := fmt.Sprintf(`[Unit]
Description=FerryNest folder sync
After=network-online.target

[Service]
ExecStart=%s --headless
Restart=on-failure

[Install]
WantedBy=default.target
`, exe)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	return os.WriteFile(p, []byte(unit), 0o644)
}
