package agent

import (
	"context"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/hubclient"
)

// pc is a client with a real device key but without a sync engine.
type pc struct {
	*Agent
	t    *testing.T
	name string
}

func newPC(t *testing.T, name string) *pc {
	t.Helper()
	t.Setenv("FERRYNEST_LISTEN_PORT", "40002")
	a, err := New("test", t.TempDir(), quietShell{})
	if err != nil {
		t.Fatal(err)
	}
	home := filepath.Join(a.dir, "engine")
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	_, id, err := hub.LoadOrCreateCert(filepath.Join(home, "cert.pem"), filepath.Join(home, "key.pem"))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(func() {
		a.mu.Lock()
		a.stopHubLocked()
		a.mu.Unlock()
		cancel()
		time.Sleep(20 * time.Millisecond) // let loops write their last state
	})
	a.rootCtx, a.myID, a.cfg.DeviceName = ctx, id.String(), name
	return &pc{a, t, name}
}

// sync does what the reconcile loop does with the hub's current state and
// returns the names of the computers p syncs with.
func (p *pc) sync(known ...*pc) []string {
	p.t.Helper()
	var names []string
	for range 6 { // confirmations need a few rounds to travel
		st, err := p.hubClient().State(p.rootCtx, 0, 0)
		if err != nil {
			p.t.Fatal(err)
		}
		k := map[string]bool{}
		for _, x := range known {
			k[x.myID] = true
		}
		names = nil
		got := p.updateTrust(st, p.myID, k)
		for _, d := range st.Devices {
			if got[d.DeviceID] != nil {
				names = append(names, d.Name)
			}
		}
		slices.Sort(names)
		for range 100 {
			p.mu.Lock()
			busy := p.publishing
			p.mu.Unlock()
			if !busy {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	return names
}

func (p *pc) want(names ...string) {
	p.t.Helper()
	if got := p.sync(); !slices.Equal(got, names) {
		p.t.Fatalf("%s syncs with %v, want %v", p.name, got, names)
	}
}

func (p *pc) asks() []NewDevice {
	p.sync()
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]NewDevice{}, p.waiting...)
}

func (p *pc) confirm(name string) {
	p.t.Helper()
	for _, n := range p.asks() {
		if n.Name == name {
			if err := p.ConfirmDevice(n.ID); err != nil {
				p.t.Fatal(err)
			}
			p.sync()
			return
		}
	}
	p.t.Fatalf("%s does not ask about %s", p.name, name)
}

func trustHub(t *testing.T) (*httptest.Server, *pc) {
	t.Helper()
	ts, _ := testHubEmpty(t)
	a := newPC(t, "A")
	if err := a.ConnectWithAccount(context.Background(), "setup", ts.URL, "", "ceo", "secret1234", "", ""); err != nil {
		t.Fatal(err)
	}
	a.want()
	return ts, a
}

func (p *pc) join(from *pc) {
	p.t.Helper()
	l, err := from.NewLink(context.Background())
	if err != nil {
		p.t.Fatal(err)
	}
	if _, err := p.Connect(context.Background(), l["url"].(string)); err != nil {
		p.t.Fatal(err)
	}
	p.sync()
}

func TestNewComputerNeedsConfirmation(t *testing.T) {
	_, a := trustHub(t)
	b := newPC(t, "B")
	b.join(a)
	b.want("A") // the user chose this server and account on B
	a.want()    // but nobody confirmed B yet
	if n := a.asks(); len(n) != 1 || n[0].Unknown != 0 || n[0].Old || n[0].Fingerprint != Fingerprint(b.myID) {
		t.Fatalf("A asks %+v", n)
	}
	if s := b.State(); !s.Me.Unconfirmed {
		t.Fatal("B should say that it waits for confirmation")
	}
	a.confirm("B")
	a.want("B")
	b.want("A")
	if s := b.State(); s.Me.Unconfirmed {
		b.refreshState(context.Background())
		if b.State().Me.Unconfirmed {
			t.Fatal("B still says that it waits")
		}
	}

	// a third computer: confirmed on B, A takes B's word
	c := newPC(t, "C")
	c.join(a)
	a.want("B")
	b.want("A")
	b.confirm("C")
	b.want("A", "C")
	a.want("B", "C")
	c.want("A", "B")

	// removed and back again (a stolen laptop with a saved link): asks again
	if err := a.RemoveDevice(context.Background(), c.cfg.DeviceRowID); err != nil {
		t.Fatal(err)
	}
	a.want("B")
	b.want("A")
	c.handleRevoked()
	c.join(a)
	a.want("B")
	b.want("A")
	a.confirm("C")
	a.want("B", "C")
	b.want("A", "C")
}

// A computer that was offline during a removal passes its old confirmation
// on; that must not let the removed computer back in on the others.
func TestOldConfirmationDoesNotUndoRemoval(t *testing.T) {
	_, a := trustHub(t)
	b, c := newPC(t, "B"), newPC(t, "C")
	b.join(a)
	a.confirm("B")
	c.join(a)
	a.confirm("C")
	b.want("A", "C")
	time.Sleep(5 * time.Millisecond)
	if err := a.RemoveDevice(context.Background(), c.cfg.DeviceRowID); err != nil {
		t.Fatal(err)
	}
	a.want("B") // B is offline now and does not see it
	c.handleRevoked()
	c.join(a)
	b.sync() // B still knows C and sends a confirmation for its new entry
	a.want("B")
}

// The hub (or someone with the password) adds a computer the user does not
// have. Nobody syncs with it, and a computer that joins now is reported.
func TestForeignComputerIsNotTrusted(t *testing.T) {
	ts, a := trustHub(t)
	b := newPC(t, "B")
	b.join(a)
	a.confirm("B")
	evil := newPC(t, "evil")
	if err := evil.ConnectWithAccount(context.Background(), "login", ts.URL, "", "ceo", "secret1234", "", ""); err != nil {
		t.Fatal(err)
	}
	evil.want("A", "B")
	a.want("B")
	b.want("A")

	// it cannot confirm itself or others
	c := newPC(t, "C")
	c.join(evil)
	evil.mu.Lock()
	evil.cfg.Trust[c.myID] = &TrustEntry{How: trustMe, At: time.Now().UnixMilli()}
	evil.mu.Unlock()
	evil.sync()
	a.want("B")
	b.want("A")

	// C accepted the foreign computer as well: A warns before confirming C
	c.mu.Lock()
	c.cfg.Trust[evil.myID] = &TrustEntry{How: trustFirst, At: time.Now().UnixMilli()}
	c.mu.Unlock()
	var got NewDevice
	st, _ := a.hubClient().State(context.Background(), 0, 0)
	for i := range st.Devices {
		if d := &st.Devices[i]; d.Name == "C" {
			key, _ := c.deviceKey()
			p := &hub.PeerList{Peers: []string{a.myID, evil.myID}, At: 1}
			p.Sig, _ = key.Sign(hub.PeersMessage(a.cfg.HubID, c.myID, p))
			d.Trust.Peers, d.Trust.Cert = p, key.Cert
		}
	}
	a.updateTrust(st, a.myID, nil)
	for _, n := range a.waiting {
		if n.Name == "C" {
			got = n
		}
	}
	if got.Unknown != 1 {
		t.Fatalf("A should warn about one unknown computer: %+v", got)
	}
}

func TestForgedConfirmations(t *testing.T) {
	_, a := trustHub(t)
	b := newPC(t, "B")
	b.join(a)
	a.confirm("B")
	x := newPC(t, "X")
	x.join(a)
	st, err := a.hubClient().State(context.Background(), 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	var dx *hub.DeviceView
	for i := range st.Devices {
		if st.Devices[i].Name == "X" {
			dx = &st.Devices[i]
		}
	}
	kx, _ := x.deviceKey()
	kb, _ := b.deviceKey()
	now := time.Now().UnixMilli()
	hubID := a.cfg.HubID
	try := func(why string, v *hub.Vouch) {
		t.Helper()
		dx.Trust.Vouches = []*hub.Vouch{v}
		if a.updateTrust(st, a.myID, nil)[x.myID] != nil {
			t.Errorf("accepted: %s", why)
		}
	}
	v := &hub.Vouch{By: b.myID, At: now}
	v.Sig, _ = kx.Sign(hub.VouchMessage(hubID, x.myID, v))
	try("signed by X in the name of B", v)
	v = &hub.Vouch{By: x.myID, At: now}
	v.Sig, _ = kx.Sign(hub.VouchMessage(hubID, x.myID, v))
	try("X confirms itself", v)
	v = &hub.Vouch{By: b.myID, At: now}
	v.Sig, _ = kb.Sign(hub.VouchMessage("OTHER-HUB", x.myID, v))
	try("made for another hub", v)
	v = &hub.Vouch{By: b.myID, At: now}
	v.Sig, _ = kb.Sign(hub.VouchMessage(hubID, b.myID, v))
	try("made for another device", v)
	v = &hub.Vouch{By: b.myID, At: now, Folders: []string{"os-1"}, Until: now + 1000}
	v.Sig, _ = kb.Sign(hub.VouchMessage(hubID, x.myID, v))
	v.Folders = nil
	try("scope removed after signing", v)
	v = &hub.Vouch{By: b.myID, At: now - 10, Until: now - 1}
	v.Sig, _ = kb.Sign(hub.VouchMessage(hubID, x.myID, v))
	try("expired", v)
	v = &hub.Vouch{By: b.myID, At: now}
	v.Sig, _ = kb.Sign(hub.VouchMessage(hubID, x.myID, v))
	dx.Trust.Vouches = []*hub.Vouch{v}
	if a.updateTrust(st, a.myID, nil)[x.myID] == nil {
		t.Error("a correct confirmation is refused")
	}
}

func TestAgentLinkConfirmsInAdvance(t *testing.T) {
	_, a := trustHub(t)
	ctx := context.Background()
	b := newPC(t, "B")
	b.join(a)
	a.confirm("B")
	var s1, s2 hub.Space
	for n, sp := range map[string]*hub.Space{"one": &s1, "two": &s2} {
		if err := a.hubDo(ctx, "POST", "/spaces", map[string]any{"name": n, "devices": []string{"*"}}, sp); err != nil {
			t.Fatal(err)
		}
	}
	l, err := a.CreateAgentLink(ctx, AgentLinkReq{Spaces: []string{"one"}, MaxUses: 2})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(l.Command, "#k=") {
		t.Fatalf("command %q", l.Command)
	}
	c := newPC(t, "runner")
	if _, err := c.Connect(ctx, l.URL); err != nil {
		t.Fatal(err)
	}
	c.sync()
	for _, p := range []*pc{a, b} {
		st, _ := p.hubClient().State(ctx, 0, 0)
		e := p.updateTrust(st, p.myID, nil)[c.myID]
		if e == nil || !e.allows(s1.FolderID) || e.allows(s2.FolderID) || e.Until == 0 {
			t.Fatalf("%s: runner %+v", p.name, e)
		}
		if e.full(time.Now().UnixMilli()) {
			t.Fatal("an agent device must not confirm others")
		}
	}

	// the same link without its key (what the hub knows): needs a click
	d := newPC(t, "nokey")
	if _, err := d.Connect(ctx, strings.SplitN(l.URL, "#", 2)[0]); err != nil {
		t.Fatal(err)
	}
	a.want("B", "runner")
	n := a.asks()
	if len(n) != 1 || !n[0].Agent || !slices.Equal(n[0].Spaces, []string{"one"}) {
		t.Fatalf("A asks %+v", n)
	}
	a.confirm("nokey")
	a.mu.Lock()
	e := *a.cfg.Trust[d.myID]
	a.mu.Unlock()
	if e.allows(s2.FolderID) || !e.allows(s1.FolderID) || e.Until == 0 {
		t.Fatalf("confirmed by hand: %+v", e)
	}
}

func TestUpdateKeepsKnownComputers(t *testing.T) {
	_, a := trustHub(t)
	b, c := newPC(t, "B"), newPC(t, "C")
	b.join(a)
	c.join(a)
	// A comes from a version without trust records; its engine knows B
	a.mu.Lock()
	a.cfg.Trust, a.cfg.TrustHub = nil, ""
	a.mu.Unlock()
	if got := a.sync(b); !slices.Equal(got, []string{"B"}) {
		t.Fatalf("after the update A syncs with %v", got)
	}
	if n := a.asks(); len(n) != 1 || n[0].Name != "C" {
		t.Fatalf("A asks %+v", n)
	}
	// and with confirming switched off, C comes in as well
	on := true
	if err := a.UpdateSettings(context.Background(), SettingsReq{TrustNew: &on}); err != nil {
		t.Fatal(err)
	}
	a.want("B", "C")
}

func TestDeviceProofMovesOnlyOwnDevice(t *testing.T) {
	ts, a := trustHub(t)
	ctx := context.Background()
	var inv struct{ Code string }
	if err := a.hubDo(ctx, "POST", "/admin/invites", nil, &inv); err != nil {
		t.Fatal(err)
	}
	// a second user claims the admin's computer: refused, A stays connected
	hc := hubclient.New(ts.URL, "")
	if _, err := hc.Register(ctx, "mallory", "secret1234", inv.Code, hub.DeviceInfo{DeviceID: a.myID, Name: "x"}); err == nil {
		t.Fatal("took over a computer without its key")
	}
	m := newPC(t, "M")
	dev, err := m.signedDevice(ctx, hc, a.cfg.HubID, "")
	if err != nil || dev.Proof == nil {
		t.Fatal("no proof", err)
	}
	dev.DeviceID = a.myID
	if _, err := hc.Register(ctx, "mallory", "secret1234", inv.Code, dev); err == nil {
		t.Fatal("proof of another device accepted")
	}
	if _, err := a.hubClient().State(ctx, 0, 0); err != nil {
		t.Fatalf("A was signed out: %v", err)
	}
	// the owner of the computer may switch accounts with it
	if err := a.ConnectWithAccount(ctx, "register", ts.URL, "", "alice", "secret1234", inv.Code, ""); err != nil {
		t.Fatal(err)
	}
	// a proof works once
	dev, _ = m.signedDevice(ctx, hc, a.cfg.HubID, "")
	if _, err := hc.Login(ctx, "alice", "secret1234", dev); err != nil {
		t.Fatal(err)
	}
	if _, err := hc.Login(ctx, "alice", "secret1234", dev); err == nil {
		t.Fatal("proof accepted twice")
	}
}

func TestInsecureHub(t *testing.T) {
	for u, want := range map[string]bool{
		"http://8.8.8.8:8080": true, "http://sync.example.com": true, "https://sync.example.com": false,
		"http://192.168.1.5:8080": false, "http://nas:8080": false, "http://nas.local": false, "http://127.0.0.1": false,
		"http://100.101.1.2:8080": false, "http://[2001:4860:4860::8888]:8080": true, "http://[fd00::1]": false,
	} {
		if insecureHub(u) != want {
			t.Errorf("%s: want %v", u, want)
		}
	}
}
