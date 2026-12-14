// Package platform holds small OS integrations.
package platform

import (
	"github.com/opensync/opensync/internal/i18n"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// Name is a human readable platform name.
func Name() string {
	switch runtime.GOOS {
	case "darwin":
		return "macOS"
	case "windows":
		return "Windows"
	case "linux":
		return "Linux"
	}
	return runtime.GOOS
}

// DeviceName suggests a friendly device name from the host name.
func DeviceName() string {
	h, err := os.Hostname()
	if err != nil || h == "" {
		return i18n.T(i18n.App(), "我的电脑")
	}
	h = strings.TrimSuffix(h, ".local")
	h = strings.TrimSuffix(h, ".lan")
	return h
}

// ConfigDir is where FoldFerry keeps its state.
func ConfigDir() string {
	if v := os.Getenv("FOLDFERRY_HOME"); v != "" {
		return v
	}
	d, err := os.UserConfigDir()
	if err != nil {
		d = filepath.Join(HomeDir(), ".config")
	}
	dir := filepath.Join(d, "FoldFerry")
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		if old := filepath.Join(d, "OpenSync"); dirExists(old) {
			_ = os.Rename(old, dir) // product was renamed from OpenSync
		}
	}
	return dir
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func HomeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// DefaultSyncRoot is where spaces joined from other devices land.
func DefaultSyncRoot() string { return filepath.Join(HomeDir(), "FoldFerry") }

// Open opens a folder or URL with the system default application.
func Open(target string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", target)
	case "windows":
		cmd = exec.Command("explorer", target)
	default:
		cmd = exec.Command("xdg-open", target)
	}
	return cmd.Start()
}

// Reveal shows a file in the file manager.
func Reveal(path string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", "-R", path).Start()
	case "windows":
		return exec.Command("explorer", "/select,", path).Start()
	}
	return Open(filepath.Dir(path))
}
