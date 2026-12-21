package agent

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/guard"
	"github.com/Bizenits/FerryNest/internal/stclient"
)

type testShell struct{ attention int }

func (*testShell) Mode() string                      { return "headless" }
func (*testShell) PickFolder(string) (string, error) { return "", nil }
func (*testShell) Clipboard() string                 { return "" }
func (*testShell) Notify(string, string)             {}
func (*testShell) AutostartEnabled() bool            { return false }
func (*testShell) SetAutostart(bool) error           { return nil }
func (*testShell) StatusChanged(string, string)      {}
func (s *testShell) Attention()                      { s.attention++ }

func guardAgent(t *testing.T, level string) (*Agent, string, *testShell) {
	t.Helper()
	t.Setenv("FERRYNEST_LISTEN_PORT", "40001")
	sh := &testShell{}
	a, err := New("test", t.TempDir(), sh)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	a.rootCtx = ctx
	a.cfg.MCP = level
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".stfolder"), 0o755)
	os.WriteFile(filepath.Join(root, "a.txt"), []byte("a"), 0o644)
	a.cfg.Spaces["os-1"] = &LocalSpace{Path: root}
	return a, root, sh
}

func guarded(a *Agent, root string) folderSpec {
	specs := map[string]folderSpec{"os-1": {ID: "os-1", Label: "x", Path: root, Mode: "sendreceive", Devices: []string{"ME"}}}
	a.applyGuards(specs)
	return specs["os-1"]
}

func TestGuardDefaultAndWatcherHandOver(t *testing.T) {
	guard.MinInterval = 10 * time.Millisecond
	defer func() { guard.MinInterval = 5 * time.Second }()

	// agents off: the engine's watcher does the work
	a, root, _ := guardAgent(t, MCPOff)
	if guarded(a, root).Guarded {
		t.Fatal("guard must be off while agents have no access")
	}
	// agents allowed: guarded by default; FerryNest drives scanning
	a.cfg.MCP = MCPManage
	spec := guarded(a, root)
	if !spec.Guarded {
		t.Fatal("guard must be on by default while agents have access")
	}
	f := stclient.Obj{}
	applyFolderSpec(f, spec)
	if f["fsWatcherEnabled"] != false || f["rescanIntervalS"] != 0 {
		t.Fatalf("guarded folder must not be scanned by the engine itself: %v %v", f["fsWatcherEnabled"], f["rescanIntervalS"])
	}
	if !folderDiffers(stclient.Obj{"fsWatcherEnabled": true, "label": "x", "path": root, "type": "sendreceive", "paused": false}, spec) {
		t.Fatal("switching the watcher must count as a change")
	}

	// the guard fails (folder marker gone): scanning goes back to the engine
	os.RemoveAll(filepath.Join(root, ".stfolder"))
	deadline := time.Now().Add(5 * time.Second)
	for a.activeGuard("os-1") != nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if a.activeGuard("os-1") != nil {
		t.Fatal("guard did not stop")
	}
	spec = guarded(a, root)
	if spec.Guarded {
		t.Fatal("a failed guard must hand scanning back to the engine")
	}
	applyFolderSpec(f, spec)
	if f["fsWatcherEnabled"] != true || f["rescanIntervalS"] != 3600 {
		t.Fatal("engine watcher not re-enabled")
	}
	st := a.State()
	_ = st
	a.mu.Lock()
	v := a.guardViewLocked("os-1", a.cfg.Spaces["os-1"])
	a.mu.Unlock()
	if !v.Enabled || v.Active || v.Failed == "" {
		t.Fatalf("view must show the failure: %+v", v)
	}

	// the user switches the guard off for this space
	off := false
	a.cfg.Spaces["os-1"].Guard = &off
	if guarded(a, root).Guarded || a.guardFor("os-1") != nil {
		t.Fatal("guard must stop when switched off")
	}
}

func TestBrakeApprovalFlow(t *testing.T) {
	a, root, sh := guardAgent(t, MCPManage)
	if !guarded(a, root).Guarded {
		t.Fatal("not guarded")
	}
	g := a.guardFor("os-1")
	ctx := context.Background()
	g.Poll(ctx)
	for i := 0; i < 60; i++ {
		os.WriteFile(filepath.Join(root, "f"+itoa(i)), []byte("x"), 0o644)
	}
	g.Poll(ctx)
	for i := 0; i < 60; i++ {
		os.Remove(filepath.Join(root, "f"+itoa(i)))
	}
	g.Poll(ctx)
	st := a.State()
	if len(st.Approvals) != 1 || st.Approvals[0].Kind != "brake" || st.Approvals[0].Count != 60 || sh.attention == 0 {
		t.Fatalf("brake must ask the user: %+v", st.Approvals)
	}
	// "restore these files" = deny
	if err := a.ResolveApproval(st.Approvals[0].ID, false, false); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "f0")); err != nil {
		t.Fatal("files not restored")
	}
	if st := a.State(); len(st.Approvals) != 0 {
		t.Fatal("approval not closed")
	}
	if err := a.ResolveHold("os-1", "sync"); err == nil {
		t.Fatal("nothing is held any more")
	}
}
