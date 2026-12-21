package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/control"
)

// fakeClient stands in for the running FerryNest client's control endpoint.
type fakeClient struct {
	mu        sync.Mutex
	state     agent.AppState
	calls     []string
	actions   []string
	afterScan func(*agent.AppState)
	activity  []agent.Activity // newest first, like FerryNest
	headers   []http.Header    // request headers (not the ping)
	// extra answers requests before the defaults (tools_guard_test.go)
	extra func(w http.ResponseWriter, r *http.Request) bool
}

func (f *fakeClient) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r.Header.Get("Authorization") != "Bearer tok" {
		w.WriteHeader(401)
		return
	}
	f.calls = append(f.calls, r.Method+" "+r.URL.Path)
	if a := r.Header.Get("X-FerryNest-Action"); a != "" {
		f.actions = append(f.actions, a)
	}
	if r.URL.Path != "/api/control/ping" {
		f.headers = append(f.headers, r.Header.Clone())
	}
	if f.extra != nil && f.extra(w, r) {
		return
	}
	switch {
	case r.URL.Path == "/api/activity":
		out := []agent.Activity{}
		for _, a := range f.activity {
			if fid := r.URL.Query().Get("folder"); (fid == "" || a.FolderID == fid) && len(out) < 100 {
				out = append(out, a)
			}
		}
		json.NewEncoder(w).Encode(out)
	case r.URL.Path == "/api/control/ping":
		w.Write([]byte(`{"level":"manage"}`))
	case r.URL.Path == "/api/state":
		json.NewEncoder(w).Encode(f.state)
	case strings.HasSuffix(r.URL.Path, "/scan"):
		if f.afterScan != nil {
			f.afterScan(&f.state)
		}
		w.Write([]byte(`{"ok":true}`))
	case r.URL.Path == "/api/inspect":
		w.Write([]byte(`{"path":"/home/u/new","name":"new","templates":["node"]}`))
	case r.URL.Path == "/api/spaces" && r.Method == "POST":
		f.state.Spaces = append(f.state.Spaces, agent.SpaceView{ID: "S3", FolderID: "os-3", Name: "new", LocalPath: "/home/u/new", State: "synced", Progress: 100})
		w.Write([]byte(`{"id":"S3"}`))
	case strings.HasSuffix(r.URL.Path, "/versions"):
		w.Write([]byte(`[{"path":"a/config.yaml","versions":[{"versionTime":"2026-12-11T15:00:00Z","modTime":"2026-12-11T14:00:00Z","size":10}]}]`))
	default:
		w.Write([]byte(`{"ok":true}`))
	}
}

func baseState() agent.AppState {
	var s agent.AppState
	s.Connected = true
	s.Me.Name = "Mac"
	s.Overall.State = "syncing"
	s.Devices = []agent.DeviceItem{{ID: "D1", Name: "Mac", IsMe: true}, {ID: "D2", Name: "GPU", Connected: true, Online: true, Connection: "lan"}}
	s.Spaces = []agent.SpaceView{
		{ID: "S1", FolderID: "os-1", Name: "agent-x", LocalPath: "/home/u/code/agent-x", State: "synced", Progress: 100,
			Members: []agent.MemberView{{DeviceRowID: "D1", Name: "Mac", IsMe: true, Status: "joined"}, {DeviceRowID: "D2", Name: "GPU", Status: "joined", Connected: true, Completion: 40}}},
		{ID: "S2", FolderID: "os-2", Name: "docs", State: "notHere"},
	}
	return s
}

func connect(t *testing.T, f *fakeClient) *mcp.ClientSession {
	t.Helper()
	return connectWith(t, f, &Bridge{Version: "test"}, &mcp.Implementation{Name: "t"}, nil)
}

func connectWith(t *testing.T, f *fakeClient, b *Bridge, client *mcp.Implementation, opts *mcp.ClientOptions) *mcp.ClientSession {
	t.Helper()
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	info, _ := json.Marshal(control.Info{URL: srv.URL, Token: "tok"})
	os.WriteFile(filepath.Join(dir, "control.json"), info, 0o600)
	ct, st := mcp.NewInMemoryTransports()
	b.Dir = dir
	server := NewServer(b)
	t.Cleanup(b.stopSubscriptions)
	ctx := context.Background()
	if _, err := server.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(client, opts).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func callTool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any, out any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if out != nil && !res.IsError {
		b, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
	}
	return res
}

func text(r *mcp.CallToolResult) string {
	var sb strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			sb.WriteString(tc.Text)
		}
	}
	return sb.String()
}

func TestToolsListedWithAnnotations(t *testing.T) {
	cs := connect(t, &fakeClient{state: baseState()})
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]*mcp.Tool{}
	for _, tl := range res.Tools {
		got[tl.Name] = tl
	}
	for _, n := range []string{"sync_status", "list_spaces", "get_space", "list_devices", "recent_activity", "list_versions",
		"list_conflicts", "locate_path", "wait_for_sync", "create_space", "join_space", "leave_space", "pause_space",
		"resume_space", "rescan", "invite_device", "join_with_link", "syncthing_folders", "migrate_from_syncthing", "update_ignore", "restore_version", "resolve_conflict", "create_connection_link"} {
		if got[n] == nil {
			t.Errorf("missing tool %s", n)
		}
	}
	if !got["list_spaces"].Annotations.ReadOnlyHint || got["create_space"].Annotations.ReadOnlyHint {
		t.Error("read-only hints wrong")
	}
	if d := got["leave_space"].Annotations.DestructiveHint; d == nil || !*d {
		t.Error("leave_space must be marked destructive")
	}
	for _, n := range []string{"delete_space", "remove_device", "logout"} {
		if got[n] != nil {
			t.Errorf("tool %s must not exist", n)
		}
	}
}

func TestReadTools(t *testing.T) {
	f := &fakeClient{state: baseState()}
	cs := connect(t, f)
	var sp SpacesOut
	callTool(t, cs, "list_spaces", nil, &sp)
	if len(sp.Spaces) != 2 || sp.Spaces[0].LocalPath != "/home/u/code/agent-x" || len(sp.Spaces[0].SyncedOn) != 2 {
		t.Fatalf("list_spaces: %+v", sp)
	}
	var loc LocateOut
	callTool(t, cs, "locate_path", map[string]any{"path": "/home/u/code/agent-x/src/main.go"}, &loc)
	if !loc.InSpace || loc.Space != "agent-x" || loc.RelativePath != "src/main.go" || len(loc.OtherDevices) != 1 {
		t.Fatalf("locate: %+v", loc)
	}
	callTool(t, cs, "locate_path", map[string]any{"path": "/etc/hosts"}, &loc)
	if loc.InSpace {
		t.Fatal("unrelated path reported in space")
	}
	r := callTool(t, cs, "get_space", map[string]any{"space": "nope"}, nil)
	if !r.IsError || !strings.Contains(text(r), "agent-x") || !strings.Contains(text(r), "no space") {
		t.Fatalf("unknown space should list existing ones: %s", text(r))
	}
	var d SpaceDetail
	callTool(t, cs, "get_space", map[string]any{"space": "AGENT-X"}, &d) // case-insensitive
	if d.Name != "agent-x" || len(d.Members) != 2 {
		t.Fatalf("get_space: %+v", d)
	}
}

func TestWaitForSync(t *testing.T) {
	settleDelay, pollInterval = 100*time.Millisecond, 20*time.Millisecond
	f := &fakeClient{state: baseState()}
	scans := 0
	f.afterScan = func(s *agent.AppState) { scans++ }
	cs := connect(t, f)
	// peer stuck at 40% → times out with an explanation
	var w WaitOut
	callTool(t, cs, "wait_for_sync", map[string]any{"space": "agent-x", "timeoutSeconds": 1}, &w)
	if w.Synced || len(w.WaitingFor) != 1 || !strings.Contains(w.WaitingFor[0], "GPU (40.0%)") {
		t.Fatalf("expected timeout waiting for GPU: %+v", w)
	}
	// peer catches up shortly after
	go func() {
		time.Sleep(200 * time.Millisecond)
		f.mu.Lock()
		f.state.Spaces[0].Members[1].Completion = 100
		f.mu.Unlock()
	}()
	callTool(t, cs, "wait_for_sync", map[string]any{"path": "/home/u/code/agent-x/x.txt", "device": "gpu", "timeoutSeconds": 5}, &w)
	if !w.Synced || w.Space != "agent-x" {
		t.Fatalf("expected synced: %+v", w)
	}
	if scans != 2 {
		t.Fatalf("each wait should trigger a scan, got %d", scans)
	}
}

func TestManageToolsAudit(t *testing.T) {
	f := &fakeClient{state: baseState()}
	cs := connect(t, f)
	var s SpaceSummary
	callTool(t, cs, "create_space", map[string]any{"path": "/home/u/new", "devices": []string{"GPU"}}, &s)
	if s.Name != "new" {
		t.Fatalf("create_space: %+v", s)
	}
	callTool(t, cs, "restore_version", map[string]any{"space": "agent-x", "path": "a/config.yaml"}, nil)
	callTool(t, cs, "update_ignore", map[string]any{"space": "agent-x", "add": []string{"*.log", "*.log"}}, nil)
	r := callTool(t, cs, "invite_device", map[string]any{"space": "agent-x", "device": "Mac"}, nil)
	if !r.IsError {
		t.Fatal("inviting this computer should fail")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.actions) != 3 {
		t.Fatalf("every change must carry an audit description: %v", f.actions)
	}
}

func TestEditPatterns(t *testing.T) {
	got := editPatterns("a\n\nb\na", []string{"c", "b"}, []string{"a"})
	if got != "b\nc" {
		t.Fatalf("got %q", got)
	}
}
