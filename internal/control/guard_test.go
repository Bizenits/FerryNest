package control

import (
	"testing"

	"github.com/Bizenits/FerryNest/internal/agent"
)

// Agent guard endpoints: agents may read and create/restore checkpoints,
// never release held deletions, change guard settings or delete checkpoints.
func TestGuardGating(t *testing.T) {
	a, h, _ := setup(t)
	const host = "127.0.0.1:1234"
	level(t, a, agent.MCPRead)
	for _, ok := range [][2]string{{"GET", "/api/spaces/x/checkpoints"}, {"GET", "/api/spaces/x/checkpoints/g1/diff"}, {"GET", "/api/spaces/x/verify"}} {
		if c := do(h, ok[0], ok[1], host, "tok"); c != 200 {
			t.Fatalf("read level should allow %v: %d", ok, c)
		}
	}
	level(t, a, agent.MCPManage)
	for _, ok := range [][2]string{{"POST", "/api/spaces/x/checkpoints"}, {"POST", "/api/spaces/x/checkpoints/g1/restore"}} {
		if c := do(h, ok[0], ok[1], host, "tok"); c != 200 {
			t.Fatalf("manage level should allow %v: %d", ok, c)
		}
	}
	for _, deny := range [][2]string{{"POST", "/api/spaces/x/guard/hold"}, {"PATCH", "/api/spaces/x/guard"},
		{"DELETE", "/api/spaces/x/checkpoints/g1"}, {"POST", "/api/approvals/x"}} {
		if c := do(h, deny[0], deny[1], host, "tok"); c != 403 {
			t.Fatalf("%v must always be denied to agents: %d", deny, c)
		}
	}
}
