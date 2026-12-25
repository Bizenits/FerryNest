package hub

import (
	"net/http/httptest"
	"testing"
	"time"
)

// fleetSetup creates an account with one full device (A) and two spaces.
func fleetSetup(t *testing.T) (*Server, *httptest.Server, LoginResponse, Space, Space) {
	t.Helper()
	s, ts := testServer(t)
	var a LoginResponse
	call(t, ts, "POST", "/setup", "", map[string]any{"username": "ceo", "password": "secret1234",
		"device": DeviceInfo{DeviceID: fakeID(1), Name: "Mac"}}, &a)
	var p, q Space
	call(t, ts, "POST", "/spaces", a.Token, map[string]any{"name": "proj"}, &p)
	call(t, ts, "POST", "/spaces", a.Token, map[string]any{"name": "secret"}, &q)
	return s, ts, a, p, q
}

func TestAgentLinkScope(t *testing.T) {
	s, ts, a, proj, secret := fleetSetup(t)

	// validation
	if c := call(t, ts, "POST", "/agent-links", a.Token, map[string]any{"spaces": []string{"proj"}, "ttl": "10m"}, nil); c != 400 {
		t.Fatalf("ttl below 1h must be refused, got %d", c)
	}
	if c := call(t, ts, "POST", "/agent-links", a.Token, map[string]any{"spaces": []string{"nope"}}, nil); c != 404 {
		t.Fatalf("unknown space: %d", c)
	}
	var link AgentLinkView
	if c := call(t, ts, "POST", "/agent-links", a.Token, map[string]any{"spaces": []string{"proj"}, "ttl": "2h", "maxUses": 1, "label": "ci"}, &link); c != 200 {
		t.Fatalf("create agent link: %d", c)
	}
	if link.Mode != ModeReceiveOnly || link.TTLSeconds != 7200 || len(link.Spaces) != 1 || link.Command == "" {
		t.Fatalf("link: %+v", link)
	}
	var info map[string]any
	if c := call(t, ts, "GET", "/links/"+link.Code, "", nil, &info); c != 200 || info["agent"] == nil {
		t.Fatalf("link info must describe the scope: %d %v", c, info)
	}

	// join
	var b LoginResponse
	if c := call(t, ts, "POST", "/join", "", map[string]any{"code": link.Code, "device": DeviceInfo{DeviceID: fakeID(2), Name: "runner"}}, &b); c != 200 {
		t.Fatalf("join: %d", c)
	}
	if b.Device.Agent == nil || b.Device.Agent.Mode != ModeReceiveOnly || b.Device.Agent.ExpiresAt.Before(time.Now().Add(time.Hour)) {
		t.Fatalf("device must carry its scope: %+v", b.Device)
	}
	if c := call(t, ts, "POST", "/join", "", map[string]any{"code": link.Code, "device": DeviceInfo{DeviceID: fakeID(3)}}, nil); c != 400 {
		t.Fatalf("link was single-use, got %d", c)
	}

	// the agent sees only its space and its peers
	var st StateView
	call(t, ts, "GET", "/state", b.Token, nil, &st)
	if len(st.Spaces) != 1 || st.Spaces[0].ID != proj.ID || len(st.Devices) != 2 {
		t.Fatalf("agent state not scoped: spaces=%d devices=%d", len(st.Spaces), len(st.Devices))
	}
	if m := st.Spaces[0].member(b.Device.ID); m == nil || m.Mode != ModeReceiveOnly || m.Status != MemberInvited {
		t.Fatalf("agent membership: %+v", m)
	}
	// the owner sees the agent device with its expiry
	call(t, ts, "GET", "/state", a.Token, nil, &st)
	found := false
	for _, d := range st.Devices {
		if d.ID == b.Device.ID && d.Agent != nil {
			found = true
		}
	}
	if !found {
		t.Fatal("agent device not marked in the owner's device list")
	}

	// scope enforcement
	if c := call(t, ts, "PUT", "/spaces/"+proj.ID+"/members/me", b.Token, map[string]string{"status": "joined", "mode": "sendreceive"}, nil); c != 403 {
		t.Fatalf("receive-only agent must not escalate, got %d", c)
	}
	if c := call(t, ts, "PUT", "/spaces/"+proj.ID+"/members/me", b.Token, map[string]string{"status": "joined", "mode": "receiveonly"}, nil); c != 200 {
		t.Fatalf("agent joins its space: %d", c)
	}
	if c := call(t, ts, "PUT", "/spaces/"+secret.ID+"/members/"+b.Device.ID, a.Token, map[string]string{"status": "invited"}, nil); c != 403 {
		t.Fatalf("owner must not invite agent device to another space, got %d", c)
	}
	var sp2 Space
	call(t, ts, "POST", "/spaces", a.Token, map[string]any{"name": "later", "devices": []string{"*"}}, &sp2)
	if sp2.member(b.Device.ID) != nil {
		t.Fatal("new spaces must not invite agent devices")
	}
	for _, x := range []struct{ m, p string }{
		{"POST", "/spaces"}, {"POST", "/links"}, {"POST", "/agent-links"}, {"POST", "/pair/codes"},
		{"PATCH", "/spaces/" + proj.ID}, {"DELETE", "/spaces/" + proj.ID}, {"DELETE", "/devices/" + a.Device.ID},
		{"POST", "/spaces/" + proj.ID + "/lease/break"},
	} {
		if c := call(t, ts, x.m, x.p, b.Token, map[string]any{"name": "x", "spaces": []string{"proj"}}, nil); c != 403 {
			t.Errorf("agent %s %s: want 403, got %d", x.m, x.p, c)
		}
	}
	if c := call(t, ts, "GET", "/state", b.Token, nil, nil); c != 200 {
		t.Fatal("agent still works")
	}

	// expiry: the hub removes the device like a manual removal
	if !s.Registered(fakeID(2)) {
		t.Fatal("agent device should be registered")
	}
	s.SweepFleet(time.Now().Add(3 * time.Hour))
	if s.Registered(fakeID(2)) {
		t.Fatal("expired agent device still registered")
	}
	if c := call(t, ts, "GET", "/state", b.Token, nil, nil); c != 401 {
		t.Fatalf("expired agent token must be refused, got %d", c)
	}
	st = StateView{}
	call(t, ts, "GET", "/state", a.Token, nil, &st)
	if len(st.Devices) != 1 || st.Spaces[0].member(b.Device.ID) != nil {
		t.Fatal("expired agent device not removed from account and spaces")
	}
}

func TestAgentDeviceExpiredBeforeSweep(t *testing.T) {
	s, ts, a, _, _ := fleetSetup(t)
	var link AgentLinkView
	call(t, ts, "POST", "/agent-links", a.Token, map[string]any{"spaces": []string{"proj"}, "mode": "sendreceive"}, &link)
	var b LoginResponse
	call(t, ts, "POST", "/join", "", map[string]any{"code": link.Code, "device": DeviceInfo{DeviceID: fakeID(2)}}, &b)
	if b.Device.Agent.Mode != ModeSendReceive {
		t.Fatalf("mode: %+v", b.Device.Agent)
	}
	s.Store.Write(func(d *data) ([]string, error) {
		d.device(b.Device.ID).Agent.ExpiresAt = time.Now().Add(-time.Second)
		return nil, nil
	})
	if s.Registered(fakeID(2)) {
		t.Fatal("expired device must be refused by discovery/relay even before the sweep")
	}
	if c := call(t, ts, "GET", "/state", b.Token, nil, nil); c != 401 {
		t.Fatalf("expired agent token: %d", c)
	}
}

func TestFullDeviceCannotBecomeAgent(t *testing.T) {
	_, ts, a, _, _ := fleetSetup(t)
	var link AgentLinkView
	call(t, ts, "POST", "/agent-links", a.Token, map[string]any{"spaces": []string{"proj"}}, &link)
	if c := call(t, ts, "POST", "/join", "", map[string]any{"code": link.Code, "device": DeviceInfo{DeviceID: fakeID(1)}}, nil); c != 409 {
		t.Fatalf("full device joining with agent link: %d", c)
	}
}

func TestLeases(t *testing.T) {
	s, ts, a, proj, _ := fleetSetup(t)
	// second full device B joins proj
	var l map[string]any
	call(t, ts, "POST", "/links", a.Token, map[string]any{}, &l)
	var b LoginResponse
	call(t, ts, "POST", "/join", "", map[string]any{"code": l["code"], "device": DeviceInfo{DeviceID: fakeID(2), Name: "PC"}}, &b)
	call(t, ts, "PUT", "/spaces/"+proj.ID+"/members/me", b.Token, map[string]string{"status": "joined"}, nil)

	if c := call(t, ts, "POST", "/spaces/"+proj.ID+"/lease", a.Token, map[string]any{"minutes": 121}, nil); c != 400 {
		t.Fatalf("lease longer than 2h: %d", c)
	}
	var lease Lease
	if c := call(t, ts, "POST", "/spaces/"+proj.ID+"/lease", a.Token, map[string]any{"minutes": 30, "reason": "refactor", "holder": "claude"}, &lease); c != 200 {
		t.Fatalf("acquire: %d", c)
	}
	if lease.DeviceID != a.Device.ID || lease.Holder != "claude" {
		t.Fatalf("lease: %+v", lease)
	}
	var st StateView
	call(t, ts, "GET", "/state", b.Token, nil, &st)
	if st.Spaces[0].Lease == nil || st.Spaces[0].Lease.DeviceID != a.Device.ID {
		t.Fatal("lease must be in the state of other devices")
	}
	// conflict
	if c := call(t, ts, "POST", "/spaces/"+proj.ID+"/lease", b.Token, map[string]any{"minutes": 10}, nil); c != 409 {
		t.Fatalf("second holder: %d", c)
	}
	if c := call(t, ts, "PATCH", "/spaces/"+proj.ID+"/lease", b.Token, map[string]any{"minutes": 10}, nil); c != 409 {
		t.Fatalf("renew by non-holder: %d", c)
	}
	if c := call(t, ts, "DELETE", "/spaces/"+proj.ID+"/lease", b.Token, nil, nil); c != 409 {
		t.Fatalf("release by non-holder: %d", c)
	}
	// renew keeps the start, moves the end
	var renewed Lease
	if c := call(t, ts, "PATCH", "/spaces/"+proj.ID+"/lease", a.Token, map[string]any{"minutes": 90}, &renewed); c != 200 {
		t.Fatalf("renew: %d", c)
	}
	if !renewed.AcquiredAt.Equal(lease.AcquiredAt) || !renewed.ExpiresAt.After(lease.ExpiresAt) || renewed.Reason != "refactor" {
		t.Fatalf("renewed: %+v", renewed)
	}
	// break by the user from any of their devices
	if c := call(t, ts, "POST", "/spaces/"+proj.ID+"/lease/break", b.Token, nil, nil); c != 200 {
		t.Fatalf("break: %d", c)
	}
	if c := call(t, ts, "POST", "/spaces/"+proj.ID+"/lease", b.Token, map[string]any{"minutes": 1}, nil); c != 200 {
		t.Fatalf("acquire after break: %d", c)
	}
	// expiry
	s.SweepFleet(time.Now().Add(2 * time.Minute))
	st = StateView{}
	call(t, ts, "GET", "/state", a.Token, nil, &st)
	if st.Spaces[0].Lease != nil {
		t.Fatalf("expired lease not cleared: %+v now=%v", st.Spaces[0].Lease, time.Now())
	}
	if c := call(t, ts, "POST", "/spaces/"+proj.ID+"/lease", a.Token, nil, nil); c != 200 {
		t.Fatalf("acquire after expiry: %d", c)
	}
	if c := call(t, ts, "DELETE", "/spaces/"+proj.ID+"/lease", a.Token, nil, nil); c != 200 {
		t.Fatalf("release: %d", c)
	}
	// receive-only members cannot hold a lease
	call(t, ts, "PUT", "/spaces/"+proj.ID+"/members/me", b.Token, map[string]string{"status": "joined", "mode": "receiveonly"}, nil)
	if c := call(t, ts, "POST", "/spaces/"+proj.ID+"/lease", b.Token, nil, nil); c != 400 {
		t.Fatalf("receive-only lease: %d", c)
	}
}

func TestParseTTL(t *testing.T) {
	for in, want := range map[string]time.Duration{"90m": 90 * time.Minute, "7d": 7 * 24 * time.Hour, "1d12h": 36 * time.Hour, "3600": time.Hour} {
		if got, err := ParseTTL(in); err != nil || got != want {
			t.Errorf("%s: %v %v", in, got, err)
		}
	}
}
