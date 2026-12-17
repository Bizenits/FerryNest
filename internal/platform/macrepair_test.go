package platform

import (
	"errors"
	"strings"
	"testing"
)

func TestBundleOf(t *testing.T) {
	if app, ok := bundleOf("/Applications/FerryNest.app/Contents/MacOS/FerryNest"); !ok || app != "/Applications/FerryNest.app" {
		t.Fatalf("got %q %v", app, ok)
	}
	if _, ok := bundleOf("/usr/local/bin/ferrynest"); ok {
		t.Fatal("plain binary is not a bundle")
	}
}

func TestRepairScriptQuoting(t *testing.T) {
	s := repairScript("/Users/x/My Apps/Ferry'Nest.app")
	if !strings.Contains(s, `'/Users/x/My Apps/Ferry'\''Nest.app'`) {
		t.Fatalf("path not quoted: %s", s)
	}
	if !strings.Contains(s, "xattr -dr com.apple.quarantine") || !strings.Contains(s, "codesign --force --sign -") {
		t.Fatal("missing steps")
	}
}

func TestCheckMacAppNotApplicableElsewhere(t *testing.T) {
	old := goos
	goos = "linux"
	defer func() { goos = old }()
	if CheckMacApp().Applicable || RepairMacApp() != ErrNotMacApp {
		t.Fatal("must be a no-op outside macOS")
	}
}

func TestNeedsAdmin(t *testing.T) {
	if !needsAdmin("FerryNest.app: Permission denied") || needsAdmin("resource fork, Finder information, or similar detritus not allowed") {
		t.Fatal("needsAdmin")
	}
	_ = errors.New
}
