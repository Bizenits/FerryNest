package agent

import (
	"context"
	"errors"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bizenits/FerryNest/internal/devid"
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

func testHubEmpty(t *testing.T) (*httptest.Server, *hub.Server) {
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
	t.Cleanup(ts.CloseClientConnections)
	return ts, s
}

func testHub(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	ts, _ := testHubEmpty(t)
	hc := hubclient.New(ts.URL, "")
	lr, err := hc.Setup(context.Background(), "ceo", "secret1234", "", hub.DeviceInfo{DeviceID: strings.Repeat("A", 56), Name: "Mac"})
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

// An agent device has no one to pick spaces: its login must not wait for
// the first-run "choose spaces" step, while a full computer still does.
func TestAgentLinkLoginSkipsSetup(t *testing.T) {
	ts, tok := testHub(t)
	ctx := context.Background()
	hc := hubclient.New(ts.URL, tok)
	var sp hub.Space
	if err := hc.Do(ctx, "POST", "/spaces", map[string]any{"name": "proj"}, &sp); err != nil {
		t.Fatal(err)
	}
	var al hub.AgentLinkView
	if err := hc.Do(ctx, "POST", "/agent-links", map[string]any{"spaces": []string{"proj"}, "ttl": "2h"}, &al); err != nil {
		t.Fatal(err)
	}
	full, err := hc.NewLink(ctx)
	if err != nil {
		t.Fatal(err)
	}
	info, err := hubclient.New(ts.URL, "").Info(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FERRYNEST_LISTEN_PORT", "40001")
	for i, c := range []struct {
		code      string
		agent     bool
		wantSetup bool
	}{
		{al.Code, true, false},
		{full["code"].(string), false, true},
	} {
		a, err := New("test", t.TempDir(), quietShell{})
		if err != nil {
			t.Fatal(err)
		}
		rctx, cancel := context.WithCancel(ctx)
		a.rootCtx = rctx
		lr, err := hubclient.New(ts.URL, "").Join(ctx, c.code, hub.DeviceInfo{DeviceID: testDevID(byte(10 + i)), Name: "runner"})
		if err != nil {
			cancel()
			t.Fatalf("join %d: %v", i, err)
		}
		if (lr.Device.Agent != nil) != c.agent {
			cancel()
			t.Fatalf("join %d: agent scope %+v", i, lr.Device.Agent)
		}
		a.completeLogin(ts.URL, "", info, lr)
		a.mu.Lock()
		got := a.cfg.SetupPending
		a.mu.Unlock()
		cancel()
		if got != c.wantSetup {
			t.Errorf("join %d (agent=%v): SetupPending=%v, want %v", i, c.agent, got, c.wantSetup)
		}
	}
}

func testDevID(b byte) string {
	var id devid.ID
	for i := range id {
		id[i] = b
	}
	return id.String()
}
