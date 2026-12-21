package mcpserver

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/hub"
)

func TestFleetTools(t *testing.T) {
	st := baseState()
	until := time.Now().Add(10 * time.Minute)
	st.Spaces[0].Fleet = agent.SpaceFleet{Lease: &hub.Lease{DeviceName: "GPU", Holder: "claude", ExpiresAt: until}, EffectiveMode: "receiveonly"}
	st.Spaces[0].Mode = "sendreceive"
	f := &fakeClient{state: st}
	cs := connect(t, f)

	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	have := map[string]bool{}
	for _, tl := range res.Tools {
		have[tl.Name] = true
		if tl.Name == "hold_incoming" && tl.Annotations.ReadOnlyHint {
			t.Error("hold_incoming must not be read-only")
		}
	}
	for _, n := range []string{"acquire_lease", "release_lease", "hold_incoming", "release_incoming", "create_agent_device_link"} {
		if !have[n] {
			t.Errorf("missing tool %s", n)
		}
	}
	if have["break_lease"] {
		t.Error("breaking a lease is for the user only")
	}

	var d SpaceDetail
	callTool(t, cs, "get_space", map[string]any{"space": "agent-x"}, &d)
	if d.Fleet == nil || d.Fleet.Lease == nil || d.Fleet.Lease.Device != "GPU" || d.Fleet.EffectiveMode != "receiveonly" {
		t.Fatalf("get_space must show the lease: %+v", d.Fleet)
	}
	var sp SpacesOut
	callTool(t, cs, "list_spaces", nil, &sp)
	if sp.Spaces[0].Fleet == nil || sp.Spaces[1].Fleet != nil {
		t.Fatalf("list_spaces lease: %+v %+v", sp.Spaces[0].Fleet, sp.Spaces[1].Fleet)
	}

	callTool(t, cs, "acquire_lease", map[string]any{"space": "agent-x", "minutes": 20, "reason": "refactor"}, nil)
	callTool(t, cs, "release_lease", map[string]any{"space": "agent-x"}, nil)
	callTool(t, cs, "hold_incoming", map[string]any{"space": "agent-x", "minutes": 30}, nil)
	callTool(t, cs, "release_incoming", map[string]any{"space": "agent-x"}, nil)
	if r := callTool(t, cs, "hold_incoming", map[string]any{"space": "agent-x", "minutes": 61}, nil); !r.IsError {
		t.Fatal("hold over 60 minutes must fail")
	}
	if r := callTool(t, cs, "hold_incoming", map[string]any{"space": "docs"}, nil); !r.IsError || !strings.Contains(text(r), "not synced") {
		t.Fatalf("space not synced here: %s", text(r))
	}
	var lo AgentLinkOut
	callTool(t, cs, "create_agent_device_link", map[string]any{"spaces": []string{"agent-x"}, "ttl": "2h"}, &lo)

	f.mu.Lock()
	defer f.mu.Unlock()
	want := []string{"POST /api/spaces/S1/lease", "DELETE /api/spaces/S1/lease", "POST /api/spaces/S1/hold", "DELETE /api/spaces/S1/hold", "POST /api/agent-links"}
	got := strings.Join(f.calls, "\n")
	for _, w := range want {
		if !strings.Contains(got, w) {
			t.Errorf("missing call %s in\n%s", w, got)
		}
	}
	if len(f.actions) != 5 {
		t.Fatalf("every fleet change must carry an audit description: %v", f.actions)
	}
}
