package agent

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/Bizenits/FerryNest/internal/hubhost"
)

func TestDiagnoseRefusedOnThisComputer(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close() // nothing listens there now
	a := &Agent{cfg: &Config{HubURL: "http://127.0.0.1:" + strconv.Itoa(port), Token: "t", HubID: "X"}, hubErr: "connection refused"}
	d := a.DiagnoseHub(context.Background())
	if d.Kind != "refused" || !d.Local || !d.CanHost || d.Port != port {
		t.Fatalf("diagnosis = %+v", d)
	}
	// a pinned LAN host is not a standalone server this app can run
	a.cfg.HubPin = "X"
	if d := a.DiagnoseHub(context.Background()); d.CanHost {
		t.Fatalf("pinned hub must not offer hosting: %+v", d)
	}
}

func TestDiagnoseOnline(t *testing.T) {
	a := &Agent{cfg: &Config{HubURL: "http://192.0.2.1:8080", Token: "t"}, hubOnline: true}
	if d := a.DiagnoseHub(context.Background()); d.Kind != "ok" || d.Local {
		t.Fatalf("diagnosis = %+v", d)
	}
}

func TestFindAndHostServerData(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	dir := filepath.Join(home, "ferrynest", "data")
	free := func() string {
		l, _ := net.Listen("tcp", "127.0.0.1:0")
		defer l.Close()
		return l.Addr().String()
	}
	h, err := hubhost.Start(hubhost.Options{DataDir: dir, HTTPAddr: free(), DiscoAddr: free(), RelayAddr: free(), StunAddr: "127.0.0.1:0"})
	if err != nil {
		t.Fatal(err)
	}
	id := h.Server.HubID.String()
	h.Close()
	// noise: a folder that only looks similar
	_ = os.MkdirAll(filepath.Join(home, "Library", "x", "data"), 0o755)
	_ = os.WriteFile(filepath.Join(home, "Library", "x", "data", "hub.json"), []byte("{}"), 0o600)

	a := &Agent{cfg: &Config{HubID: id}, dir: t.TempDir()}
	got := a.FindServerData(context.Background())
	if len(got) != 1 || got[0].Path != dir || !got[0].Ours || got[0].HubID != id {
		t.Fatalf("found %+v", got)
	}
	if err := a.HostServer(context.Background(), filepath.Join(home, "nothing")); err == nil {
		t.Fatal("hosting a folder without data must fail")
	}
}
