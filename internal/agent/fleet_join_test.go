package agent

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/hubclient"
)

type quietShell struct{}

func (quietShell) Mode() string                      { return "headless" }
func (quietShell) PickFolder(string) (string, error) { return "", nil }
func (quietShell) Clipboard() string                 { return "" }
func (quietShell) Notify(string, string)             {}
func (quietShell) AutostartEnabled() bool            { return false }
func (quietShell) SetAutostart(bool) error           { return nil }
func (quietShell) StatusChanged(string, string)      {}
func (quietShell) Attention()                        {}

func testHub(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	dir := t.TempDir()
	st, err := hub.OpenStore(filepath.Join(dir, "hub.json"))
	if err != nil {
		t.Fatal(err)
	}
	cert, id, err := hub.LoadOrCreateCert(filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem"))
	if err != nil {
		t.Fatal(err)
	}
	s := &hub.Server{Store: st, HubID: id}
	s.Disco = hub.NewDiscovery(s.Registered)
	s.Relay = hub.NewRelay(cert, st.RelayToken(), 0, s.Registered)
	s.Stun = &hub.STUN{PublicIP: s.PublicIP}
	ts := httptest.NewServer(s.Handler(hub.WebHandler()))
	t.Cleanup(ts.Close)
	hc := hubclient.New(ts.URL, "")
	lr, err := hc.Setup(context.Background(), "ceo", "secret1", hub.DeviceInfo{DeviceID: strings.Repeat("A", 56), Name: "Mac"})
	if err != nil {
		t.Fatal(err)
	}
	return ts, lr.Token
}

func TestUnattendedJoinRefusesFullAccountLink(t *testing.T) {
	ts, tok := testHub(t)
	hc := hubclient.New(ts.URL, tok)
	link, err := hc.NewLink(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FERRYNEST_LISTEN_PORT", "40000")
	a, err := New("test", t.TempDir(), quietShell{})
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "sync")
	_, err = a.UnattendedJoin(context.Background(), link["url"].(string), JoinOptions{Root: root, Name: "runner", MCP: "manage"})
	if !errors.Is(err, ErrFullAccountLink) {
		t.Fatalf("a normal link must be refused without AllowFullAccount, got %v", err)
	}
	if a.cfg.LoggedIn() {
		t.Fatal("refused join must not connect")
	}
	if a.cfg.SyncRoot == root || a.cfg.DeviceName == "runner" || a.cfg.MCP == "manage" {
		t.Fatalf("a refused join must not change settings: %q %q %q", a.cfg.SyncRoot, a.cfg.DeviceName, a.cfg.MCP)
	}
	if _, err := a.UnattendedJoin(context.Background(), link["url"].(string), JoinOptions{MCP: "root"}); err == nil {
		t.Fatal("invalid agent access level must be refused")
	}
	if _, err := a.UnattendedJoin(context.Background(), ts.URL+"/i/ABCDEFGH", JoinOptions{}); err == nil || errors.Is(err, ErrFullAccountLink) {
		t.Fatalf("invite links are not join links: %v", err)
	}
}
