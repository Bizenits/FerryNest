package hubclient

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/devid"
	"github.com/Bizenits/FerryNest/internal/hub"
)

func fakeDevice(n byte) hub.DeviceInfo {
	b := make([]byte, 32)
	b[0] = n
	return hub.DeviceInfo{DeviceID: devid.ID(b).String(), Name: fmt.Sprintf("dev%d", n), Platform: "Linux"}
}

func TestLANHostPairing(t *testing.T) {
	t.Setenv("FERRYNEST_LAN_PORT", "0") // no UDP responder needed
	t.Setenv("FERRYNEST_LAN_HUB_PORT", "0")
	e, err := hub.StartEmbedded(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer e.Close()
	owner, err := e.Server.LocalLogin("alice", &hub.DeviceInfo{DeviceID: fakeDevice(1).DeviceID, Name: "host"})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	base := fmt.Sprintf("https://127.0.0.1:%d", e.Port)
	pin := e.Server.HubID.String()

	// Unpinned clients cannot talk to a self-signed LAN hub.
	if _, err := New(base, "").Info(ctx); err == nil {
		t.Fatal("expected certificate error without pin")
	}
	if id, err := PeekHubID(ctx, base); err != nil || id != pin {
		t.Fatalf("peek: %v %v", id, err)
	}
	ownerC := NewPinned(base, owner.Token, pin)
	var code struct{ Code string }
	if err := ownerC.Do(ctx, "POST", "/pair/codes", nil, &code); err != nil {
		t.Fatal(err)
	}

	newC := NewPinned(base, "", pin)
	// wrong code
	if _, err := newC.Pair(ctx, "000000", pin, fakeDevice(2)); err == nil && code.Code != "000000" {
		t.Fatal("wrong code accepted")
	}
	// right code, but bound to a different hub identity (impostor)
	if _, err := newC.Pair(ctx, code.Code, "SOMEONE-ELSE", fakeDevice(2)); err == nil {
		t.Fatal("pairing with mismatched hub identity succeeded")
	}
	lr, err := newC.Pair(ctx, code.Code, pin, fakeDevice(2))
	if err != nil {
		t.Fatal(err)
	}
	if lr.User.Username != "alice" || lr.Device == nil || lr.Token == "" {
		t.Fatalf("bad login %+v", lr)
	}
	// single use
	if _, err := newC.Pair(ctx, code.Code, pin, fakeDevice(3)); err == nil {
		t.Fatal("code reused")
	}
	var st struct{ Status, DeviceName string }
	if err := ownerC.Do(ctx, "GET", "/pair/codes/"+code.Code, nil, &st); err != nil || st.Status != "used" || st.DeviceName != "dev2" {
		t.Fatalf("status %+v %v", st, err)
	}
	// wrong pin is refused at the TLS layer
	if _, err := NewPinned(base, lr.Token, "AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA-AAAAAAA").Info(ctx); err == nil {
		t.Fatal("wrong pin accepted")
	}
}
