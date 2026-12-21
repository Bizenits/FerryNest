package control

import "testing"

func TestFleetRules(t *testing.T) {
	a, h, _ := setup(t)
	level(t, a, "manage")
	const host = "127.0.0.1:1234"
	for _, x := range [][2]string{
		{"POST", "/api/spaces/S1/lease"}, {"DELETE", "/api/spaces/S1/lease"},
		{"POST", "/api/spaces/S1/hold"}, {"DELETE", "/api/spaces/S1/hold"}, {"POST", "/api/agent-links"},
	} {
		if c := do(h, x[0], x[1], host, "tok"); c != 200 {
			t.Errorf("%s %s: %d", x[0], x[1], c)
		}
	}
	// breaking another computer's lease is for the user only
	if c := do(h, "POST", "/api/spaces/S1/lease/break", host, "tok"); c != 403 {
		t.Fatalf("lease break via agent endpoint: %d", c)
	}
}
