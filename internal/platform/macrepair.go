package platform

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
)

// macOS refuses to run apps that were downloaded or copied from another
// computer when they are not signed by a paid Apple developer certificate
// ("FerryNest is damaged and can't be opened", or the bundled sync engine
// is silently blocked). RepairMacApp fixes this on the user's own Mac in
// one click: it removes the "downloaded from the internet" quarantine mark
// and signs the app locally (ad-hoc).

// MacStatus is the result of CheckMacApp.
type MacStatus struct {
	Applicable  bool   `json:"applicable"` // running from a .app bundle on macOS
	Bundle      string `json:"bundle,omitempty"`
	Quarantined bool   `json:"quarantined"`
	SignatureOK bool   `json:"signatureOk"`
	Detail      string `json:"detail,omitempty"`
}

// Needed reports whether a repair is recommended.
func (s MacStatus) Needed() bool { return s.Applicable && !s.SignatureOK }

// run executes a command; replaced in tests.
var run = func(name string, args ...string) (string, error) {
	out, err := exec.Command(name, args...).CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

var goos = runtime.GOOS

// bundleOf returns the .app directory containing exe (…/X.app/Contents/MacOS/x).
func bundleOf(exe string) (string, bool) {
	macos := filepath.Dir(exe)
	contents := filepath.Dir(macos)
	app := filepath.Dir(contents)
	if filepath.Base(macos) == "MacOS" && filepath.Base(contents) == "Contents" && strings.HasSuffix(app, ".app") {
		return app, true
	}
	return "", false
}

// MacBundle returns the .app bundle FerryNest is running from.
func MacBundle() (string, bool) {
	if goos != "darwin" {
		return "", false
	}
	exe, err := os.Executable()
	if err != nil {
		return "", false
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return bundleOf(exe)
}

// CheckMacApp inspects the quarantine mark and the code signature.
func CheckMacApp() MacStatus {
	app, ok := MacBundle()
	if !ok {
		return MacStatus{}
	}
	st := MacStatus{Applicable: true, Bundle: app}
	if _, err := run("xattr", "-p", "com.apple.quarantine", app); err == nil {
		st.Quarantined = true
	}
	if out, err := run("codesign", "--verify", "--deep", "--strict", app); err == nil {
		st.SignatureOK = true
	} else {
		st.Detail = lastLine(out)
	}
	return st
}

func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// repairScript returns the shell commands that fix a bundle. It is also
// shipped in the .dmg as a double-clickable script.
func repairScript(app string) string {
	q := shellQuote(app)
	engine := shellQuote(filepath.Join(app, "Contents", "Resources", "syncthing"))
	return strings.Join([]string{
		"xattr -dr com.apple.quarantine " + q + " 2>/dev/null",
		// keep the engine's own (Syncthing) signature when it is intact
		"(codesign --verify " + engine + " 2>/dev/null || codesign --force --sign - " + engine + ")",
		"codesign --force --sign - " + q,
		"codesign --verify --deep --strict " + q,
	}, " ; ") + " && echo OK"
}

func needsAdmin(out string) bool {
	l := strings.ToLower(out)
	return strings.Contains(l, "permission denied") || strings.Contains(l, "operation not permitted") ||
		strings.Contains(l, "read-only")
}

// ErrNotMacApp is returned when FerryNest does not run from a .app bundle.
var ErrNotMacApp = errors.New("not running from a macOS application bundle")

// RepairMacApp removes the quarantine mark and re-signs the app locally.
// When the app is not writable for the user (installed by another
// account), macOS asks for an administrator password in its own dialog.
func RepairMacApp() error {
	app, ok := MacBundle()
	if !ok {
		return ErrNotMacApp
	}
	if strings.HasPrefix(app, "/Volumes/") {
		return errors.New("dmg")
	}
	script := repairScript(app)
	out, err := run("/bin/sh", "-c", script)
	if err == nil && strings.HasSuffix(out, "OK") {
		return nil
	}
	if needsAdmin(out) {
		as := fmt.Sprintf("do shell script %q with administrator privileges", script)
		out, err = run("osascript", "-e", as)
		if err == nil && strings.HasSuffix(out, "OK") {
			return nil
		}
		if strings.Contains(out, "-128") { // user cancelled the password dialog
			return errors.New("cancelled")
		}
	}
	if err == nil {
		err = errors.New("verification failed")
	}
	return fmt.Errorf("%v: %s", err, lastLine(out))
}
