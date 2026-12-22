package legacy

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = `<configuration version="51">
    <folder id="abcd-1234" label="Photos" path="~/Pictures/photos" type="sendreceive" rescanIntervalS="3600">
        <device id="AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA" introducedBy=""></device>
        <device id="PHONE77-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA" introducedBy=""></device>
        <paused>false</paused>
    </folder>
    <folder id="work" label="" path="/data/work" type="receiveonly">
    </folder>
    <device id="PHONE77-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA" name="Pixel"></device>
    <gui enabled="true" tls="false"><address>127.0.0.1:1</address><apikey>k</apikey></gui>
    <defaults><folder id="" label="" path="~" type="sendreceive"></folder></defaults>
</configuration>`

func TestLoadAndPause(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "config.xml"), []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Folders) != 2 {
		t.Fatalf("defaults folder must be skipped: %+v", c.Folders)
	}
	home, _ := os.UserHomeDir()
	f := c.Folders[0]
	if f.Path != filepath.Join(home, "Pictures", "photos") || f.Label != "Photos" || len(f.Devices) != 2 {
		t.Fatalf("folder: %+v", f)
	}
	if c.Folders[1].Label != "work" || c.Folders[1].Type != "receiveonly" {
		t.Fatalf("label fallback/type: %+v", c.Folders[1])
	}
	if c.DeviceName(f.Devices[1]) != "Pixel" {
		t.Fatal("device name")
	}
	// not running (GUI on port 1) → config.xml is edited, with a backup
	ctx := context.Background()
	if c.Running(ctx) {
		t.Fatal("should not be running")
	}
	for _, id := range []string{"abcd-1234", "work"} {
		if err := c.SetPaused(ctx, id, true); err != nil {
			t.Fatal(err)
		}
	}
	c2, _ := Load(dir)
	if !c2.Folders[0].Paused || !c2.Folders[1].Paused {
		t.Fatalf("not paused: %+v", c2.Folders)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, "config.xml.ferrynest-backup")); !strings.Contains(string(b), "<paused>false</paused>") {
		t.Fatal("backup missing")
	}
}

func TestFnOSSyncthingIsFound(t *testing.T) {
	root := t.TempDir()
	old := nasRoot
	nasRoot = root
	defer func() { nasRoot = old }()
	dir := filepath.Join(root, "vol1", "@appdata", "syncthing")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	found := false
	for _, c := range nasCandidates() {
		if c == dir {
			found = true
		}
	}
	if !found {
		t.Fatalf("fnOS Syncthing directory not among %v", nasCandidates())
	}
	if u := (&Config{GUIAddress: "[::]:8384"}).baseURL(); u != "http://127.0.0.1:8384" {
		t.Fatalf("baseURL = %s", u)
	}
}
