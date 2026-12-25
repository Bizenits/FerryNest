package hub

import "testing"

func TestDeviceAdmission(t *testing.T) {
	s, ts := testServer(t)
	cl := func(m, p, tok string, b, o any) int { return call(t, ts, m, p, tok, b, o) }
	var a LoginResponse
	cl("POST", "/setup", "", map[string]any{"username": "admin", "password": "secret1234", "device": DeviceInfo{DeviceID: fakeID(1), Name: "Admin PC"}}, &a)
	var acc map[string]any
	if c := cl("PATCH", "/admin/access", a.Token, map[string]any{"requireApproval": true}, &acc); c != 200 || acc["requireApproval"] != true {
		t.Fatalf("enable approval: %d %v", c, acc)
	}
	bob := newUser(t, cl, a.Token, "bob")
	var sp Space
	cl("POST", "/spaces", bob, map[string]any{"name": "work", "devices": []string{"*"}}, &sp)
	var link struct{ Code string }
	cl("POST", "/links", bob, map[string]any{}, &link)

	// bob's new computer waits
	var b LoginResponse
	if c := cl("POST", "/join", "", map[string]any{"code": link.Code, "device": DeviceInfo{DeviceID: fakeID(2), Name: "Laptop"}}, &b); c != 200 {
		t.Fatalf("join: %d", c)
	}
	var st StateView
	cl("GET", "/state", b.Token, nil, &st)
	if !st.Pending || len(st.Spaces) != 0 || len(st.Network.Relays) != 0 || len(st.Network.Discovery) != 0 || len(st.Devices) != 1 {
		t.Fatalf("pending state: %+v", st)
	}
	if s.Registered(fakeID(2)) {
		t.Fatal("pending computer must not use discovery/relay")
	}
	if c := cl("POST", "/spaces", b.Token, map[string]any{"name": "x"}, nil); c != 403 {
		t.Fatalf("pending computer created a space: %d", c)
	}
	if c := cl("POST", "/heartbeat", b.Token, map[string]any{"status": DeviceStatus{}}, nil); c != 200 {
		t.Fatalf("heartbeat: %d", c)
	}
	if c := cl("PUT", "/spaces/"+sp.ID+"/members/"+b.Device.ID, bob, map[string]any{"status": "invited"}, nil); c != 409 {
		t.Fatalf("inviting a pending computer: %d", c)
	}
	var web StateView
	cl("GET", "/state", bob, nil, &web)
	if len(web.Devices) != 1 || !web.Devices[0].Pending {
		t.Fatalf("web view of pending computer: %+v", web.Devices)
	}

	// the admin's own computers are never held back
	var al struct{ Code string }
	cl("POST", "/links", a.Token, map[string]any{}, &al)
	var a2 LoginResponse
	cl("POST", "/join", "", map[string]any{"code": al.Code, "device": DeviceInfo{DeviceID: fakeID(3), Name: "Admin Mac"}}, &a2)
	var st2 StateView
	cl("GET", "/state", a2.Token, nil, &st2)
	if st2.Pending || !s.Registered(fakeID(3)) {
		t.Fatal("admin computer must not wait")
	}

	var pend struct{ Devices []pendingDeviceView }
	cl("GET", "/admin/devices/pending", a.Token, nil, &pend)
	if len(pend.Devices) != 1 || pend.Devices[0].Username != "bob" || pend.Devices[0].Name != "Laptop" {
		t.Fatalf("pending list: %+v", pend)
	}
	if c := cl("POST", "/admin/devices/"+b.Device.ID+"/approve", bob, nil, nil); c != 403 {
		t.Fatalf("non-admin approve: %d", c)
	}
	if c := cl("POST", "/admin/devices/"+b.Device.ID+"/approve", a.Token, nil, nil); c != 200 {
		t.Fatalf("approve: %d", c)
	}
	st = StateView{}
	cl("GET", "/state", b.Token, nil, &st)
	if st.Pending || len(st.Spaces) != 1 || st.Spaces[0].member(b.Device.ID) == nil || len(st.Network.Relays) == 0 || !s.Registered(fakeID(2)) {
		t.Fatalf("approved state: %+v", st)
	}

	// a rejected computer is removed
	var c LoginResponse
	cl("POST", "/join", "", map[string]any{"code": link.Code, "device": DeviceInfo{DeviceID: fakeID(4), Name: "Unknown"}}, &c)
	cl("GET", "/state", b.Token, nil, &st)
	for _, d := range st.Devices {
		if d.ID == c.Device.ID {
			t.Fatal("approved computers must not see pending ones as peers")
		}
	}
	if code := cl("POST", "/admin/devices/"+c.Device.ID+"/reject", a.Token, nil, nil); code != 200 {
		t.Fatalf("reject: %d", code)
	}
	if code := cl("GET", "/state", c.Token, nil, nil); code != 401 {
		t.Fatalf("rejected computer still signed in: %d", code)
	}
	if code := cl("POST", "/admin/devices/"+b.Device.ID+"/reject", a.Token, nil, nil); code != 404 {
		t.Fatalf("approved computers cannot be rejected here: %d", code)
	}
}
