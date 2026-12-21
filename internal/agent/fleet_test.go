package agent

import (
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/hub"
)

func TestEffectiveFolderType(t *testing.T) {
	now := time.Now()
	other := &hub.Lease{DeviceID: "B", ExpiresAt: now.Add(time.Minute)}
	mine := &hub.Lease{DeviceID: "A", ExpiresAt: now.Add(time.Minute)}
	expired := &hub.Lease{DeviceID: "B", ExpiresAt: now.Add(-time.Second)}
	held, notHeld := now.Add(time.Minute), now.Add(-time.Second)
	cases := []struct {
		name   string
		mode   string
		lease  *hub.Lease
		hold   time.Time
		want   string
		paused bool
	}{
		{"plain", hub.ModeSendReceive, nil, time.Time{}, hub.ModeSendReceive, false},
		{"empty mode", "", nil, time.Time{}, hub.ModeSendReceive, false},
		{"membership kept", hub.ModeSendOnly, nil, time.Time{}, hub.ModeSendOnly, false},
		{"lease by other", hub.ModeSendReceive, other, time.Time{}, hub.ModeReceiveOnly, false},
		{"lease by other beats hold", hub.ModeSendReceive, other, held, hub.ModeReceiveOnly, false},
		{"lease by other on send-only member", hub.ModeSendOnly, other, time.Time{}, hub.ModeReceiveOnly, false},
		{"own lease", hub.ModeSendReceive, mine, time.Time{}, hub.ModeSendReceive, false},
		{"own lease + hold", hub.ModeSendReceive, mine, held, hub.ModeSendOnly, false},
		{"expired lease", hub.ModeSendReceive, expired, time.Time{}, hub.ModeSendReceive, false},
		{"hold", hub.ModeSendReceive, nil, held, hub.ModeSendOnly, false},
		{"hold expired", hub.ModeSendReceive, nil, notHeld, hub.ModeSendReceive, false},
		{"hold never lets receive-only send", hub.ModeReceiveOnly, nil, held, hub.ModeReceiveOnly, true},
	}
	for _, c := range cases {
		got, paused := effectiveFolderType(c.mode, c.lease, "A", c.hold, now)
		if got != c.want || paused != c.paused {
			t.Errorf("%s: got %s/%v, want %s/%v", c.name, got, paused, c.want, c.paused)
		}
	}
}

func fleetAgent(t *testing.T) *Agent {
	t.Helper()
	a := &Agent{kick: make(chan struct{}, 1), cfg: &Config{Spaces: map[string]*LocalSpace{"os-1": {Path: t.TempDir()}}, HubURL: "x", Token: "y"}}
	a.hubState = &hub.StateView{Me: &hub.DeviceView{ID: "A"}, Spaces: []*hub.Space{
		{ID: "S1", FolderID: "os-1", Name: "proj", Members: []*hub.Member{{DeviceID: "A", Status: hub.MemberJoined, Mode: hub.ModeSendReceive}}},
		{ID: "S2", FolderID: "os-2", Name: "other"},
	}}
	return a
}

func drainKick(a *Agent) {
	select {
	case <-a.kick:
	default:
	}
}

func TestHoldIncoming(t *testing.T) {
	a := fleetAgent(t)
	if _, err := a.HoldIncoming("proj", 61); err == nil {
		t.Fatal("hold over 60 minutes must be refused")
	}
	if _, err := a.HoldIncoming("other", 5); err == nil {
		t.Fatal("hold on a space not synced here must be refused")
	}
	until, err := a.HoldIncoming("proj", 5)
	if err != nil || time.Until(until) < 4*time.Minute {
		t.Fatalf("hold: %v %v", until, err)
	}
	sp := a.hubState.Spaces[0]
	if m, p := a.effectiveMode(sp, hub.ModeSendReceive, "A"); m != hub.ModeSendOnly || p {
		t.Fatalf("held folder: %s %v", m, p)
	}
	var s AppState
	s.Connected = true
	s.Spaces = []SpaceView{{ID: "S1", FolderID: "os-1", Membership: "joined", Mode: hub.ModeSendReceive, LocalPath: "/x"}}
	a.fleetStateLocked(&s)
	if s.Spaces[0].Fleet.HoldUntil == nil || s.Spaces[0].Fleet.EffectiveMode != hub.ModeSendOnly {
		t.Fatalf("ui state: %+v", s.Spaces[0].Fleet)
	}
	if err := a.ReleaseIncoming("proj"); err != nil {
		t.Fatal(err)
	}
	if m, _ := a.effectiveMode(sp, hub.ModeSendReceive, "A"); m != hub.ModeSendReceive {
		t.Fatalf("released: %s", m)
	}
}

func TestLeaseExpiryKicksReconcile(t *testing.T) {
	a := fleetAgent(t)
	sp := a.hubState.Spaces[0]
	sp.Lease = &hub.Lease{DeviceID: "B", ExpiresAt: time.Now().Add(100 * time.Millisecond)}
	drainKick(a)
	if m, _ := a.effectiveMode(sp, hub.ModeSendReceive, "A"); m != hub.ModeReceiveOnly {
		t.Fatalf("leased by other: %s", m)
	}
	select {
	case <-a.kick:
	case <-time.After(2 * time.Second):
		t.Fatal("no reconcile scheduled at lease expiry")
	}
	if m, _ := a.effectiveMode(sp, hub.ModeSendReceive, "A"); m != hub.ModeSendReceive {
		t.Fatalf("after expiry: %s", m)
	}
}
