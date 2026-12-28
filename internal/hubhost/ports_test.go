package hubhost

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bizenits/FerryNest/internal/hub"
)

func TestPortsForNewAndExistingServers(t *testing.T) {
	fresh := t.TempDir()
	if p, err := PortsFor(Options{DataDir: fresh}); err != nil || p != (hub.Ports{Web: 22080, Disco: 22081, Relay: 22082, Stun: 22083}) {
		t.Fatalf("new server: %+v %v", p, err)
	}
	if HasData(fresh) {
		t.Fatal("PortsFor wrote data")
	}
	old := t.TempDir() // set up with 1.4.0: no ports in the data file
	if err := os.WriteFile(filepath.Join(old, "hub.json"), []byte(`{"version":1,"users":[{"id":"u"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if p, _ := PortsFor(Options{DataDir: old}); p != LegacyPorts {
		t.Fatalf("existing server must keep its ports: %+v", p)
	}
	if p, _ := PortsFor(Options{DataDir: old, BasePort: 30000, RelayAddr: ":9"}); p != (hub.Ports{Web: 30000, Disco: 30001, Relay: 9, Stun: 30003}) {
		t.Fatalf("base port with one override: %+v", p)
	}
	if p, _ := PortsFor(Options{DataDir: fresh, Domain: "x.example"}); p.Web != 443 || p.Disco != 22081 {
		t.Fatalf("domain: %+v", p)
	}
	if _, err := PortsFor(Options{DataDir: fresh, BasePort: 65535}); err == nil {
		t.Fatal("block beyond 65535 accepted")
	}
}

// Both kinds of server come back on the same ports after a restart.
func TestPortsAreRemembered(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		dir := t.TempDir()
		if legacy {
			if err := os.WriteFile(filepath.Join(dir, "hub.json"), []byte(`{"version":1}`), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		want, _ := PortsFor(Options{DataDir: dir})
		h, err := Start(opts(dir, t)) // listens on free test ports, remembers the defaults
		if err != nil {
			t.Fatal(err)
		}
		h.Close()
		b, _ := os.ReadFile(filepath.Join(dir, "hub.json"))
		if !strings.Contains(string(b), `"ports"`) {
			t.Fatal("ports not saved")
		}
		if got, _ := PortsFor(Options{DataDir: dir}); got != want {
			t.Fatalf("legacy=%v: %+v, want %+v", legacy, got, want)
		}
	}
}
