package devid

import "testing"

// Known value produced by `syncthing generate` (v2.1.7) is verified in e2e;
// here we check round-trips and check-character validation.
func TestRoundTrip(t *testing.T) {
	var id ID
	for i := range id {
		id[i] = byte(i * 7)
	}
	s := id.String()
	if len(s) != 63 {
		t.Fatalf("unexpected length %d: %s", len(s), s)
	}
	back, err := Parse(s)
	if err != nil || back != id {
		t.Fatalf("round trip failed: %v", err)
	}
	bad := []byte(s)
	if bad[0] == 'A' {
		bad[0] = 'B'
	} else {
		bad[0] = 'A'
	}
	if _, err := Parse(string(bad)); err == nil {
		t.Fatal("expected check failure")
	}
}

func TestKnownID(t *testing.T) {
	// Device ID string printed by syncthing for a generated key; must parse cleanly.
	const s = "WFEPGYX-GBUIWBE-RR27FD5-NIHJNYA-JZVWXDX-MA3KTOA-XDKSXFL-E6RA7AA"
	id, err := Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	if id.String() != s {
		t.Fatalf("got %s", id.String())
	}
}
