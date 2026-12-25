package hub

import (
	"strings"
	"testing"
	"time"
)

func TestHeartbeatKeepsAndRelaysDigests(t *testing.T) {
	_, ts := testServer(t)
	var a LoginResponse
	call(t, ts, "POST", "/setup", "", map[string]any{"username": "ceo", "password": "secret1234",
		"device": DeviceInfo{DeviceID: fakeID(1), Name: "A"}}, &a)
	var link map[string]any
	call(t, ts, "POST", "/links", a.Token, map[string]any{}, &link)
	var b LoginResponse
	call(t, ts, "POST", "/join", "", map[string]any{"code": link["code"], "device": DeviceInfo{DeviceID: fakeID(2), Name: "B"}}, &b)

	dg := strings.Repeat("ab", 32)
	at := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	beat := func(ss SpaceStatus) {
		t.Helper()
		if c := call(t, ts, "POST", "/heartbeat", a.Token, map[string]any{"status": DeviceStatus{Spaces: map[string]SpaceStatus{"os-1": ss}}}, nil); c != 200 {
			t.Fatalf("heartbeat %d", c)
		}
	}
	peerView := func() SpaceStatus {
		t.Helper()
		var st StateView
		call(t, ts, "GET", "/state", b.Token, nil, &st)
		for _, d := range st.Devices {
			if d.Name == "A" {
				return d.Status.Spaces["os-1"]
			}
		}
		t.Fatal("device A not listed")
		return SpaceStatus{}
	}

	beat(SpaceStatus{State: "idle", Digest: dg, DigestAt: at, DigestFiles: 7})
	if ss := peerView(); ss.Digest != dg || !ss.DigestAt.Equal(at) || ss.DigestFiles != 7 {
		t.Fatalf("digest not relayed: %+v", ss)
	}
	// busy heartbeat without a digest: the last one stays available
	beat(SpaceStatus{State: "syncing"})
	if ss := peerView(); ss.State != "syncing" || ss.Digest != dg {
		t.Fatalf("digest must be kept: %+v", ss)
	}
	// anything that is not a digest is never relayed
	beat(SpaceStatus{State: "idle", Digest: "secret/plan.docx", DigestAt: at, DigestFiles: 1})
	if ss := peerView(); ss.Digest != dg {
		t.Fatalf("invalid digest must be dropped: %+v", ss)
	}
	// a newer digest replaces the old one
	dg2 := strings.Repeat("cd", 32)
	beat(SpaceStatus{State: "idle", Digest: dg2, DigestAt: at.Add(time.Minute), DigestFiles: 8})
	if ss := peerView(); ss.Digest != dg2 || ss.DigestFiles != 8 {
		t.Fatalf("new digest not relayed: %+v", ss)
	}
}
