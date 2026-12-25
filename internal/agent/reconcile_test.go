package agent

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Bizenits/FerryNest/internal/stclient"
)

func TestFolderDiff(t *testing.T) {
	spec := folderSpec{ID: "os-a", Label: "A", Path: "/x/a", Mode: "sendreceive", Devices: []string{"ME", "B"}, VersioningDays: 30}
	f := stclient.Obj{}
	applyFolderSpec(f, spec)
	// simulate the JSON round trip Syncthing does
	f["devices"] = []any{map[string]any{"deviceID": "B"}, map[string]any{"deviceID": "ME"}}
	f["versioning"] = map[string]any{"type": "staggered", "params": map[string]any{"maxAge": "2592000"}}
	if folderDiffers(f, spec) {
		t.Fatal("identical folder reported as different")
	}
	spec.Devices = []string{"ME"}
	if !folderDiffers(f, spec) {
		t.Fatal("device change not detected")
	}
	spec.Devices = []string{"ME", "B"}
	spec.VersioningDays = 7
	if !folderDiffers(f, spec) {
		t.Fatal("versioning change not detected")
	}
}

func TestChooseDefaultPath(t *testing.T) {
	root := t.TempDir()
	if p := chooseDefaultPath(root, "a/b"); p != filepath.Join(root, "a_b") {
		t.Fatalf("got %s", p)
	}
	_ = os.MkdirAll(filepath.Join(root, "proj"), 0o755)
	_ = os.WriteFile(filepath.Join(root, "proj", "x"), nil, 0o644)
	if p := chooseDefaultPath(root, "proj"); p != filepath.Join(root, "proj (2)") {
		t.Fatalf("non-empty unrelated dir must not be reused: %s", p)
	}
	_ = os.MkdirAll(filepath.Join(root, "proj", ".stfolder"), 0o755)
	if p := chooseDefaultPath(root, "proj"); p != filepath.Join(root, "proj") {
		t.Fatalf("existing sync folder should be reused: %s", p)
	}
}

func TestIsUnder(t *testing.T) {
	if !isUnder("/a/b/c", "/a/b") || isUnder("/a/bc", "/a/b") || !isUnder("/a/b", "/a/b") {
		t.Fatal("isUnder")
	}
}

// A computer that was removed and joins again continues in its old folder.
func TestRejoinTakesOldFolder(t *testing.T) {
	p := newPC(t, "A")
	p.cfg.SyncRoot = t.TempDir()
	old := filepath.Join(t.TempDir(), "work", "demo")
	if err := os.MkdirAll(old, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(old, "a.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	p.cfg.Spaces["os-1"] = &LocalSpace{Path: old}
	p.handleRevoked()
	if got := p.defaultPath("os-1", "demo"); got != old {
		t.Fatalf("got %s", got)
	}
	if got := p.defaultPath("os-2", "demo"); got != filepath.Join(p.cfg.SyncRoot, "demo") {
		t.Fatalf("another space: %s", got)
	}
	p.cfg.Spaces["os-3"] = &LocalSpace{Path: old} // used by something else now
	if got := p.defaultPath("os-1", "demo"); got == old {
		t.Fatal("folder of another space suggested")
	}
	delete(p.cfg.Spaces, "os-3")
	if err := os.RemoveAll(old); err != nil {
		t.Fatal(err)
	}
	if got := p.defaultPath("os-1", "demo"); got == old {
		t.Fatal("missing folder suggested")
	}
}
