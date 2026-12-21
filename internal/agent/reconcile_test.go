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
