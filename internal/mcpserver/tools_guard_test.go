package mcpserver

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/guard"
)

const cpList = `[{"id":"20261221T100000.000-aaaaaa","time":"2026-12-21T10:00:00Z","label":"before refactor","origin":"agent:t","files":3,"checkpoint":true},
{"id":"20261221T090000.000-bbbbbb","time":"2026-12-21T09:00:00Z","origin":"auto","files":2,"checkpoint":false}]`

// guardClient answers the guard endpoints and records request bodies.
func guardClient(state agent.AppState) (*fakeClient, map[string]string) {
	bodies := map[string]string{}
	f := &fakeClient{state: state}
	f.extra = func(w http.ResponseWriter, r *http.Request) bool {
		p := r.URL.Path
		if !strings.Contains(p, "/checkpoints") && !strings.HasSuffix(p, "/restore") {
			return false
		}
		b, _ := io.ReadAll(r.Body)
		bodies[r.Method+" "+p] = string(b)
		switch {
		case r.Method == "GET" && strings.HasSuffix(p, "/checkpoints"):
			w.Write([]byte(cpList))
		case r.Method == "POST" && strings.HasSuffix(p, "/checkpoints"):
			w.Write([]byte(`{"id":"20261221T110000.000-cccccc","label":"x","origin":"agent:t","files":3,"unprotected":1,"checkpoint":true}`))
		case strings.HasSuffix(p, "/diff"):
			var d agent.CheckpointDiff
			for i := 0; i < 250; i++ {
				d.Added = append(d.Added, "n/"+itoa(i))
			}
			d.Modified, d.Deleted = []string{"a.txt"}, []string{}
			json.NewEncoder(w).Encode(d)
		case strings.HasSuffix(p, "/checkpoints/20261221T100000.000-aaaaaa/restore"):
			json.NewEncoder(w).Encode(guard.RestoreResult{Generation: "20261221T100000.000-aaaaaa", BeforeRestore: "20261221T120000.000-dddddd",
				Restored: []string{"a.txt"}, Removed: []string{"new.txt"}})
		case p == "/api/spaces/S1/restore":
			w.Write([]byte(`{"ok":true}`))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"no checkpoint"}`))
		}
		return true
	}
	return f, bodies
}

func itoa(i int) string { b, _ := json.Marshal(i); return string(b) }

func TestGuardToolsListed(t *testing.T) {
	cs := connect(t, &fakeClient{state: baseState()})
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tl := range res.Tools {
		got[tl.Name] = true
		switch tl.Name {
		case "list_checkpoints", "diff_checkpoint", "verify_sync":
			if !tl.Annotations.ReadOnlyHint {
				t.Errorf("%s must be read-only", tl.Name)
			}
		case "create_checkpoint":
			if tl.Annotations.ReadOnlyHint {
				t.Errorf("%s is not read-only", tl.Name)
			}
		case "restore_checkpoint":
			if d := tl.Annotations.DestructiveHint; d == nil || !*d {
				t.Error("restore_checkpoint must be marked destructive")
			}
		}
		// hold_incoming / release_incoming (fleet) pause the agent's own
		// incoming changes; what must never exist is a tool that releases
		// deletions held by the delete brake
		if (strings.Contains(tl.Name, "hold") && tl.Name != "hold_incoming") || strings.Contains(tl.Name, "brake") || tl.Name == "delete_checkpoint" {
			t.Errorf("agents must not be able to release holds or delete checkpoints: %s", tl.Name)
		}
	}
	for _, n := range []string{"create_checkpoint", "list_checkpoints", "diff_checkpoint", "restore_checkpoint", "verify_sync"} {
		if !got[n] {
			t.Errorf("missing tool %s", n)
		}
	}
}

func TestCheckpointTools(t *testing.T) {
	f, bodies := guardClient(baseState())
	cs := connect(t, f)

	var cp CheckpointOut
	callTool(t, cs, "create_checkpoint", map[string]any{"space": "agent-x", "label": "x"}, &cp)
	if cp.Checkpoint.ID == "" || !strings.Contains(cp.Message, "1 large file") {
		t.Fatalf("create: %+v", cp)
	}
	var body map[string]string
	json.Unmarshal([]byte(bodies["POST /api/spaces/S1/checkpoints"]), &body)
	if body["label"] != "x" || body["agent"] != "t" {
		t.Fatalf("checkpoint must name the agent: %v", body)
	}

	var list CheckpointsOut
	callTool(t, cs, "list_checkpoints", map[string]any{"space": "agent-x"}, &list)
	if list.Total != 2 || list.Checkpoints[0].Label != "before refactor" {
		t.Fatalf("list: %+v", list)
	}

	var d DiffOut
	callTool(t, cs, "diff_checkpoint", map[string]any{"space": "agent-x", "checkpoint": "before refactor"}, &d)
	if !d.Truncated || len(d.Added) != maxDiffList || d.Counts["added"] != 250 || len(d.Modified) != 1 {
		t.Fatalf("diff: %+v", d.Counts)
	}
	if _, ok := bodies["GET /api/spaces/S1/checkpoints/20261221T100000.000-aaaaaa/diff"]; !ok {
		t.Fatalf("label must resolve to the checkpoint id: %v", bodies)
	}

	var rr RestoreCheckpointOut
	callTool(t, cs, "restore_checkpoint", map[string]any{"space": "agent-x", "checkpoint": "before refactor", "paths": []string{"a.txt"}, "removeNew": true}, &rr)
	if len(rr.Restored) != 1 || rr.BeforeRestore == "" || !strings.Contains(rr.Message, rr.BeforeRestore) {
		t.Fatalf("restore: %+v", rr)
	}
	var rb struct {
		Paths     []string `json:"paths"`
		RemoveNew bool     `json:"removeNew"`
	}
	json.Unmarshal([]byte(bodies["POST /api/spaces/S1/checkpoints/20261221T100000.000-aaaaaa/restore"]), &rb)
	if len(rb.Paths) != 1 || !rb.RemoveNew {
		t.Fatalf("restore body: %+v", rb)
	}

	r := callTool(t, cs, "restore_checkpoint", map[string]any{"space": "agent-x", "checkpoint": "nope"}, nil)
	if !r.IsError || !strings.Contains(text(r), "no checkpoint") {
		t.Fatalf("unknown checkpoint must fail: %s", text(r))
	}
	r = callTool(t, cs, "create_checkpoint", map[string]any{"space": "docs"}, nil)
	if !r.IsError || !strings.Contains(text(r), "not synced on this computer") {
		t.Fatalf("space not here must fail: %s", text(r))
	}

	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.actions) != 3 { // the failed restore is described too
		t.Fatalf("create and restore must carry an audit description: %v", f.actions)
	}
}

func TestRestoreGuardVersion(t *testing.T) {
	f, bodies := guardClient(baseState())
	base := f.extra
	f.extra = func(w http.ResponseWriter, r *http.Request) bool {
		if strings.HasSuffix(r.URL.Path, "/versions") {
			w.Write([]byte(`[{"path":"a.txt","versions":[{"versionTime":"2026-12-21T10:00:00Z","source":"guard","generation":"G1"},{"versionTime":"2026-12-20T10:00:00Z","source":"syncthing"}]}]`))
			return true
		}
		return base(w, r)
	}
	cs := connect(t, f)
	callTool(t, cs, "restore_version", map[string]any{"space": "agent-x", "path": "a.txt"}, nil)
	if !strings.Contains(bodies["POST /api/spaces/S1/restore"], `"generation":"G1"`) {
		t.Fatalf("newest guard version must be restored by generation: %v", bodies)
	}
}

func heldState() agent.AppState {
	s := baseState()
	s.Spaces[0].Members[1].Completion = 100
	s.Spaces[0].Guard = &agent.GuardView{Enabled: true, Active: true, Status: guard.Status{Held: true, HoldCount: 60}}
	return s
}

func TestHoldsReported(t *testing.T) {
	settleDelay, pollInterval = 100*time.Millisecond, 20*time.Millisecond
	cs := connect(t, &fakeClient{state: heldState()})
	var st StatusOut
	callTool(t, cs, "sync_status", nil, &st)
	if st.Spaces[0].DeletesHeld != 60 || !st.Spaces[0].Guarded {
		t.Fatalf("sync_status must report the hold: %+v", st.Spaces[0])
	}
	start := time.Now()
	var w WaitOut
	callTool(t, cs, "wait_for_sync", map[string]any{"space": "agent-x", "timeoutSeconds": 30}, &w)
	if w.Synced || w.DeletesHeld != 60 || !strings.Contains(w.Message, "user") || time.Since(start) > 5*time.Second {
		t.Fatalf("wait_for_sync must return at once and point to the user: %+v", w)
	}
}

func TestJudge(t *testing.T) {
	now := time.Now()
	d1, d2 := strings.Repeat("a", 64), strings.Repeat("b", 64)
	v := &agent.VerifyView{LastChange: now.Add(-time.Minute),
		Local: agent.DigestView{Device: "Mac", Digest: d1, ComputedAt: now, Files: 3, State: "synced"},
		Peers: []agent.DigestView{
			{Device: "GPU", Online: true, Digest: d1, ComputedAt: now, Files: 3, State: "synced"},
			{Device: "NAS", Online: true, Digest: d2, ComputedAt: now, Files: 2, State: "synced"},
			{Device: "Old", Online: true, State: "synced"},
			{Device: "Laptop", Online: false, Digest: d2, ComputedAt: now.Add(-time.Hour)},
			{Device: "Busy", Online: true, Digest: d2, ComputedAt: now.Add(-2 * time.Minute), State: "synced"},
		}}
	out, done := judge("x", v)
	want := map[string]string{"Mac": "match", "GPU": "match", "NAS": "mismatch", "Old": "notComputed", "Laptop": "offline", "Busy": "pending"}
	for _, c := range out.Computers {
		if want[c.Device] != c.Result {
			t.Errorf("%s: got %s want %s", c.Device, c.Result, want[c.Device])
		}
	}
	if done || out.Verified {
		t.Fatalf("must keep waiting for Old and Busy: %+v", out)
	}
	v.Peers = v.Peers[:2]
	out, done = judge("x", v)
	if !done || out.Verified || !strings.Contains(out.Message, "NAS") {
		t.Fatalf("a fresh mismatch is final: %+v", out)
	}
	v.Peers = v.Peers[:1]
	out, done = judge("x", v)
	if !done || !out.Verified {
		t.Fatalf("all match: %+v", out)
	}
	// this computer changed after its digest: not final
	v.LastChange = now.Add(time.Second)
	if _, done = judge("x", v); done {
		t.Fatal("stale local digest must not be final")
	}
}

func TestVerifySyncWaitsForFreshDigests(t *testing.T) {
	pollInterval = 20 * time.Millisecond
	d1 := strings.Repeat("a", 64)
	now := time.Now()
	calls := 0
	f := &fakeClient{state: baseState()}
	f.extra = func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasSuffix(r.URL.Path, "/verify") {
			return false
		}
		calls++
		v := agent.VerifyView{Space: "agent-x", LastChange: now.Add(-time.Minute),
			Local: agent.DigestView{Device: "Mac", ThisDevice: true, Online: true, Digest: d1, ComputedAt: now, State: "synced"},
			Peers: []agent.DigestView{{Device: "GPU", Online: true, State: "synced"}}}
		if calls >= 3 { // the peer publishes its digest
			v.Peers[0].Digest, v.Peers[0].ComputedAt = d1, now
		}
		json.NewEncoder(w).Encode(v)
		return true
	}
	cs := connect(t, f)
	var out VerifyOut
	callTool(t, cs, "verify_sync", map[string]any{"space": "agent-x", "timeoutSeconds": 10}, &out)
	if !out.Verified || calls < 3 || out.Computers[1].Result != "match" {
		t.Fatalf("verify: %+v (calls %d)", out, calls)
	}
	// timeout with an explanation
	f.mu.Lock()
	calls = -1000
	f.mu.Unlock()
	callTool(t, cs, "verify_sync", map[string]any{"space": "agent-x", "timeoutSeconds": 1}, &out)
	if out.Verified || !strings.Contains(out.Message, "Timed out") || !strings.Contains(out.Message, "GPU") {
		t.Fatalf("timeout: %+v", out)
	}
}
