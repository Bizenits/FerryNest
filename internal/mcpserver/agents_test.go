package mcpserver

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/control"
)

func lastHeader(f *fakeClient, path string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for i := len(f.calls) - 1; i >= 0; i-- {
		if strings.HasSuffix(f.calls[i], path) {
			// headers skip the ping; calls include it
			n := 0
			for _, c := range f.calls[:i] {
				if !strings.HasSuffix(c, "/api/control/ping") {
					n++
				}
			}
			for _, k := range []string{control.HeaderAgentName, control.HeaderAgentVersion, control.HeaderAgentToken, control.HeaderSpaceHint, control.HeaderIntent} {
				out[k] = f.headers[n].Get(k)
			}
			return out
		}
	}
	return out
}

func TestIdentityHeaders(t *testing.T) {
	f := &fakeClient{state: baseState()}
	cs := connectWith(t, f, &Bridge{Version: "test", Token: "fna_secret"}, &mcp.Implementation{Name: "claude code", Version: "2.1"}, nil)
	callTool(t, cs, "get_space", map[string]any{"space": "agent-x"}, nil)
	h := lastHeader(f, "/api/state")
	if h[control.HeaderAgentName] != "claude%20code" || h[control.HeaderAgentVersion] != "2.1" || h[control.HeaderAgentToken] != "fna_secret" {
		t.Fatalf("identity headers: %v", h)
	}
	if h[control.HeaderSpaceHint] != "agent-x" || h[control.HeaderIntent] != "" {
		t.Fatalf("space hint / intent: %v", h)
	}
	callTool(t, cs, "create_space", map[string]any{"path": "/home/u/new"}, nil)
	if h := lastHeader(f, "/api/inspect"); h[control.HeaderIntent] != agent.MCPManage || h[control.HeaderSpaceHint] != "%2Fhome%2Fu%2Fnew" {
		t.Fatalf("create_space should announce manage intent and its path: %v", h)
	}
}

func TestNoTokenNoTokenHeader(t *testing.T) {
	f := &fakeClient{state: baseState()}
	cs := connect(t, f)
	callTool(t, cs, "list_spaces", nil, nil)
	if h := lastHeader(f, "/api/state"); h[control.HeaderAgentToken] != "" || h[control.HeaderAgentName] != "t" {
		t.Fatalf("headers: %v", h)
	}
}

func readJSON(t *testing.T, cs *mcp.ClientSession, uri string, out any) {
	t.Helper()
	res, err := cs.ReadResource(context.Background(), &mcp.ReadResourceParams{URI: uri})
	if err != nil {
		t.Fatalf("read %s: %v", uri, err)
	}
	if len(res.Contents) != 1 || res.Contents[0].MIMEType != "application/json" {
		t.Fatalf("contents: %+v", res.Contents)
	}
	if err := json.Unmarshal([]byte(res.Contents[0].Text), out); err != nil {
		t.Fatal(err)
	}
}

func TestResources(t *testing.T) {
	f := &fakeClient{state: baseState()}
	f.state.Spaces[0].Conflicts = 2
	f.activity = []agent.Activity{
		{Time: time.Now(), FolderID: "os-1", Path: "b.txt", Action: "update", Dir: "down"},
		{Time: time.Now().Add(-time.Minute), FolderID: "os-1", Path: "mine.txt", Action: "update", Dir: "up"},
	}
	cs := connect(t, f)
	ctx := context.Background()
	rl, err := cs.ListResources(ctx, nil)
	if err != nil || len(rl.Resources) != 1 || rl.Resources[0].URI != statusURI {
		t.Fatalf("resources: %+v %v", rl, err)
	}
	tl, err := cs.ListResourceTemplates(ctx, nil)
	if err != nil || len(tl.ResourceTemplates) != 1 || tl.ResourceTemplates[0].URITemplate != "ferrynest://spaces/{id}" {
		t.Fatalf("templates: %+v %v", tl, err)
	}
	var st StatusState
	readJSON(t, cs, statusURI, &st)
	if len(st.Spaces) != 2 || st.Conflicts != 2 || st.State != "syncing" {
		t.Fatalf("status: %+v", st)
	}
	var sp SpaceState
	readJSON(t, cs, "ferrynest://spaces/S1", &sp)
	if sp.Name != "agent-x" || sp.Conflicts != 2 || len(sp.RemoteChanges) != 1 || sp.RemoteChanges[0].Path != "b.txt" {
		t.Fatalf("space: %+v", sp)
	}
	readJSON(t, cs, "ferrynest://spaces/agent-x", &sp) // by name too
	if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ferrynest://spaces/nope"}); err == nil {
		t.Fatal("unknown space should be not found")
	}
}

func TestSubscribeNotifiesOnMeaningfulChange(t *testing.T) {
	old := subscribePoll
	subscribePoll = 20 * time.Millisecond
	t.Cleanup(func() { subscribePoll = old })
	f := &fakeClient{state: baseState()}
	f.state.Spaces[0].State, f.state.Spaces[0].Progress = "syncing", 41
	var mu sync.Mutex
	var got []string
	updated := make(chan string, 10)
	opts := &mcp.ClientOptions{ResourceUpdatedHandler: func(_ context.Context, req *mcp.ResourceUpdatedNotificationRequest) {
		mu.Lock()
		got = append(got, req.Params.URI)
		mu.Unlock()
		updated <- req.Params.URI
	}}
	cs := connectWith(t, f, &Bridge{Version: "test"}, &mcp.Implementation{Name: "t"}, opts)
	ctx := context.Background()
	if err := cs.Subscribe(ctx, &mcp.SubscribeParams{URI: "ferrynest://spaces/S1"}); err != nil {
		t.Fatal(err)
	}
	if err := cs.Subscribe(ctx, &mcp.SubscribeParams{URI: statusURI}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	// a progress tick is not worth a notification
	f.mu.Lock()
	f.state.Spaces[0].Progress = 42
	f.mu.Unlock()
	time.Sleep(150 * time.Millisecond)
	mu.Lock()
	if len(got) != 0 {
		t.Fatalf("progress tick notified: %v", got)
	}
	mu.Unlock()
	// a change in another space only notifies the status subscription
	f.mu.Lock()
	f.state.Spaces[1].Conflicts = 1
	f.mu.Unlock()
	if u := <-updated; u != statusURI {
		t.Fatalf("expected status update, got %s", u)
	}
	// finishing the space notifies both
	f.mu.Lock()
	f.state.Spaces[0].State, f.state.Spaces[0].Progress = "synced", 100
	f.mu.Unlock()
	seen := map[string]bool{}
	timeout := time.After(3 * time.Second)
	for len(seen) < 2 {
		select {
		case u := <-updated:
			seen[u] = true
		case <-timeout:
			t.Fatalf("missing notifications: %v", seen)
		}
	}
	// remote changes notify too; after unsubscribing nothing more arrives
	if err := cs.Unsubscribe(ctx, &mcp.UnsubscribeParams{URI: statusURI}); err != nil {
		t.Fatal(err)
	}
	f.mu.Lock()
	f.activity = append([]agent.Activity{{Time: time.Now(), FolderID: "os-1", Path: "x", Action: "update", Dir: "down"}}, f.activity...)
	f.mu.Unlock()
	select {
	case u := <-updated:
		if u != "ferrynest://spaces/S1" {
			t.Fatalf("unexpected update for %s", u)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("remote change did not notify")
	}
	select {
	case u := <-updated:
		t.Fatalf("no more updates expected, got %s", u)
	case <-time.After(150 * time.Millisecond):
	}
	// (the new protocol subscribes in the background, so check the handler)
	if err := (&Bridge{}).subscribe("ferrynest://other"); err == nil {
		t.Fatal("subscribing to an unknown URI should fail")
	}
}

func TestPrompts(t *testing.T) {
	cs := connect(t, &fakeClient{state: baseState()})
	ctx := context.Background()
	pl, err := cs.ListPrompts(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, p := range pl.Prompts {
		names[p.Name] = true
	}
	for _, n := range []string{"sync-project", "check-before-shutdown", "recover-file"} {
		if !names[n] {
			t.Errorf("missing prompt %s", n)
		}
	}
	res, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "recover-file", Arguments: map[string]string{"path": "/home/u/code/agent-x/a.txt", "when": "yesterday"}})
	if err != nil {
		t.Fatal(err)
	}
	txt := res.Messages[0].Content.(*mcp.TextContent).Text
	if !strings.Contains(txt, "/home/u/code/agent-x/a.txt") || !strings.Contains(txt, "yesterday") || !strings.Contains(txt, "restore_version") {
		t.Fatalf("recover-file: %s", txt)
	}
	if _, err := cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "recover-file"}); err == nil {
		t.Fatal("recover-file needs a path")
	}
	res, err = cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "check-before-shutdown"})
	if err != nil || !strings.Contains(res.Messages[0].Content.(*mcp.TextContent).Text, "wait_for_sync") {
		t.Fatalf("check-before-shutdown: %v", err)
	}
	res, err = cs.GetPrompt(ctx, &mcp.GetPromptParams{Name: "sync-project", Arguments: map[string]string{"path": "/p"}})
	if err != nil || !strings.Contains(res.Messages[0].Content.(*mcp.TextContent).Text, "create_space") {
		t.Fatalf("sync-project: %v", err)
	}
}

func TestWaitForSyncProgressAndTimeout(t *testing.T) {
	settleDelay, pollInterval = 50*time.Millisecond, 20*time.Millisecond
	f := &fakeClient{state: baseState()}
	var mu sync.Mutex
	var prog []*mcp.ProgressNotificationParams
	opts := &mcp.ClientOptions{ProgressNotificationHandler: func(_ context.Context, req *mcp.ProgressNotificationClientRequest) {
		mu.Lock()
		prog = append(prog, req.Params)
		mu.Unlock()
	}}
	cs := connectWith(t, f, &Bridge{Version: "test"}, &mcp.Implementation{Name: "t"}, opts)
	go func() {
		time.Sleep(150 * time.Millisecond)
		f.mu.Lock()
		f.state.Spaces[0].Members[1].Completion = 70
		f.mu.Unlock()
		time.Sleep(150 * time.Millisecond)
		f.mu.Lock()
		f.state.Spaces[0].Members[1].Completion = 100
		f.mu.Unlock()
	}()
	params := &mcp.CallToolParams{Name: "wait_for_sync", Arguments: map[string]any{"space": "agent-x", "timeoutSeconds": 5}}
	params.SetProgressToken("p1")
	res, err := cs.CallTool(context.Background(), params)
	if err != nil || res.IsError {
		t.Fatalf("wait: %v %s", err, text(res))
	}
	var w WaitOut
	b, _ := json.Marshal(res.StructuredContent)
	json.Unmarshal(b, &w)
	if !w.Synced || w.StillSyncing {
		t.Fatalf("expected synced: %+v", w)
	}
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(prog) < 3 {
		t.Fatalf("expected several progress notifications, got %d", len(prog))
	}
	last := -1.0
	for _, p := range prog {
		if p.ProgressToken != "p1" || p.Total != 100 || p.Progress < last {
			t.Fatalf("bad progress sequence: %+v", p)
		}
		last = p.Progress
	}
	if prog[0].Progress != 40 || last != 100 {
		t.Fatalf("progress should go 40 → 100, got %v … %v", prog[0].Progress, last)
	}

	// without a progress token nothing is sent; a timeout says "call again"
	f.mu.Lock()
	f.state.Spaces[0].Members[1].Completion = 10
	f.mu.Unlock()
	n := len(prog)
	mu.Unlock()
	callTool(t, cs, "wait_for_sync", map[string]any{"space": "agent-x", "timeoutSeconds": 1}, &w)
	mu.Lock()
	if w.Synced || !w.StillSyncing || !strings.Contains(w.Message, "call wait_for_sync again") {
		t.Fatalf("timeout result: %+v", w)
	}
	if len(prog) != n {
		t.Fatal("progress sent without a token")
	}
	if defaultWait != 2*time.Minute {
		t.Fatal("default wait must be 120s")
	}
}

func TestChangesSince(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	f := &fakeClient{state: baseState()}
	at := func(min int, path, dir string) agent.Activity {
		return agent.Activity{Time: base.Add(time.Duration(min) * time.Minute), FolderID: "os-1", Path: path, Action: "update", Dir: dir}
	}
	f.activity = []agent.Activity{at(3, "c.txt", "down"), at(2, "mine.txt", "up"), at(1, "b.txt", "down"), at(0, "a.txt", "down"),
		{Time: base, FolderID: "os-2", Path: "other", Dir: "down"}}
	cs := connect(t, f)
	var c ChangesOut
	callTool(t, cs, "changes_since", map[string]any{"space": "agent-x"}, &c)
	if len(c.Changes) != 3 || c.Changes[0].Path != "a.txt" || c.Changes[2].Path != "c.txt" || c.Cursor == "" || c.MayHaveMissed {
		t.Fatalf("first call: %+v", c)
	}
	cur := c.Cursor
	callTool(t, cs, "changes_since", map[string]any{"space": "agent-x", "cursor": cur}, &c)
	if len(c.Changes) != 0 || c.Cursor != cur {
		t.Fatalf("nothing new expected: %+v", c)
	}
	f.mu.Lock()
	f.activity = append([]agent.Activity{at(5, "e.txt", "down"), at(4, "d.txt", "down")}, f.activity...)
	f.mu.Unlock()
	callTool(t, cs, "changes_since", map[string]any{"space": "agent-x", "cursor": cur, "limit": 1}, &c)
	if len(c.Changes) != 1 || c.Changes[0].Path != "d.txt" || !c.More {
		t.Fatalf("paging: %+v", c)
	}
	callTool(t, cs, "changes_since", map[string]any{"space": "agent-x", "cursor": c.Cursor}, &c)
	if len(c.Changes) != 1 || c.Changes[0].Path != "e.txt" || c.More {
		t.Fatalf("second page: %+v", c)
	}
	// the feed no longer reaches back to an old cursor
	f.mu.Lock()
	f.activity = nil
	for i := 0; i < 120; i++ {
		f.activity = append([]agent.Activity{at(100+i, "f.txt", "down")}, f.activity...)
	}
	f.mu.Unlock()
	callTool(t, cs, "changes_since", map[string]any{"space": "agent-x", "cursor": cur}, &c)
	if !c.MayHaveMissed || c.Hint == "" {
		t.Fatalf("expected mayHaveMissed: %+v", c.MayHaveMissed)
	}
	if r := callTool(t, cs, "changes_since", map[string]any{"space": "agent-x", "cursor": "garbage"}, nil); !r.IsError {
		t.Fatal("bad cursor must be an error")
	}
}

func TestResourceReadCarriesSpaceHint(t *testing.T) {
	f := &fakeClient{state: baseState()}
	cs := connect(t, f)
	var sp SpaceState
	readJSON(t, cs, "ferrynest://spaces/agent-x", &sp)
	if h := lastHeader(f, "/api/state"); h[control.HeaderSpaceHint] != "agent-x" {
		t.Fatalf("space hint: %v", h)
	}
}
