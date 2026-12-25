package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Bizenits/FerryNest/internal/devid"
)

func testServer(t *testing.T) (*Server, *httptest.Server) {
	t.Helper()
	dir := t.TempDir()
	st, err := OpenStore(filepath.Join(dir, "hub.json"))
	if err != nil {
		t.Fatal(err)
	}
	cert, id, err := LoadOrCreateCert(filepath.Join(dir, "c.pem"), filepath.Join(dir, "k.pem"))
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{Store: st, HubID: id, Cfg: Config{DiscoPort: 8443, RelayPort: 22067, StunPort: 3478}}
	s.Disco = NewDiscovery(s.Registered)
	s.Relay = NewRelay(cert, st.RelayToken(), 22067, s.Registered)
	s.Stun = &STUN{PublicIP: s.PublicIP}
	ts := httptest.NewServer(s.Handler(WebHandler()))
	t.Cleanup(ts.Close)
	return s, ts
}

func call(t *testing.T, ts *httptest.Server, method, path, token string, body any, out any) int {
	t.Helper()
	var r *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = bytes.NewReader(b)
	} else {
		r = bytes.NewReader(nil)
	}
	req, _ := http.NewRequest(method, ts.URL+"/api/v1"+path, r)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func fakeID(b byte) string {
	var id devid.ID
	for i := range id {
		id[i] = b
	}
	return id.String()
}

func TestFullFlow(t *testing.T) {
	s, ts := testServer(t)
	var lr LoginResponse
	if c := call(t, ts, "POST", "/setup", "", map[string]any{"username": "ceo", "password": "secret1234",
		"device": DeviceInfo{DeviceID: fakeID(1), Name: "Mac"}}, &lr); c != 200 || !lr.User.IsAdmin {
		t.Fatalf("setup: %d %+v", c, lr)
	}
	if c := call(t, ts, "POST", "/setup", "", map[string]any{"username": "other", "password": "secret1234"}, nil); c != 409 {
		t.Fatalf("second setup must fail, got %d", c)
	}
	// create a space from device A
	var sp Space
	call(t, ts, "POST", "/spaces", lr.Token, map[string]any{"name": "proj", "devices": []string{"*"}}, &sp)
	if !strings.HasPrefix(sp.FolderID, "os-") || len(sp.Members) != 1 || sp.Members[0].Status != MemberJoined {
		t.Fatalf("space: %+v", sp)
	}
	// connection link → device B joins and is invited to existing spaces
	var link map[string]any
	call(t, ts, "POST", "/links", lr.Token, map[string]any{}, &link)
	code := link["code"].(string)
	var lb LoginResponse
	if c := call(t, ts, "POST", "/join", "", map[string]any{"code": code, "device": DeviceInfo{DeviceID: fakeID(2), Name: "Mac"}}, &lb); c != 200 {
		t.Fatalf("join %d", c)
	}
	if lb.Device.Name != "Mac (2)" {
		t.Fatalf("duplicate names should be suffixed, got %q", lb.Device.Name)
	}
	var st StateView
	call(t, ts, "GET", "/state", lb.Token, nil, &st)
	if len(st.Devices) != 2 || len(st.Spaces) != 1 || len(st.Spaces[0].Members) != 2 || st.Spaces[0].Members[1].Status != MemberInvited {
		t.Fatalf("state for B: %+v", st)
	}
	if !strings.Contains(st.Network.Discovery[0], s.HubID.String()) || !strings.Contains(st.Network.Relays[0], "token=") {
		t.Fatalf("network: %+v", st.Network)
	}
	// B cannot mark A as joined
	if c := call(t, ts, "PUT", "/spaces/"+sp.ID+"/members/"+lr.Device.ID, lb.Token, map[string]string{"status": "joined"}, nil); c != 400 {
		t.Fatalf("expected 400, got %d", c)
	}
	call(t, ts, "PUT", "/spaces/"+sp.ID+"/members/me", lb.Token, map[string]string{"status": "joined", "mode": "receiveonly"}, nil)
	call(t, ts, "GET", "/state", lb.Token, nil, &st)
	if m := st.Spaces[0].Members[1]; m.Status != MemberJoined || m.Mode != ModeReceiveOnly {
		t.Fatalf("member: %+v", m)
	}
	// discovery only knows registered devices
	if !s.Registered(fakeID(2)) || s.Registered(fakeID(3)) {
		t.Fatal("registered check")
	}
	// A removes B → B's token stops working
	call(t, ts, "DELETE", "/devices/"+lb.Device.ID, lr.Token, nil, nil)
	if c := call(t, ts, "GET", "/state", lb.Token, nil, nil); c != 401 {
		t.Fatalf("revoked device must get 401, got %d", c)
	}
	if s.Registered(fakeID(2)) {
		t.Fatal("revoked device still registered")
	}
	// invite-only registration
	if c := call(t, ts, "POST", "/auth/register", "", map[string]any{"username": "kid", "password": "secret1234"}, nil); c != 403 {
		t.Fatalf("register without invite should be 403, got %d", c)
	}
	var inv map[string]any
	call(t, ts, "POST", "/admin/invites", lr.Token, map[string]any{}, &inv)
	if c := call(t, ts, "POST", "/auth/register", "", map[string]any{"username": "kid", "password": "secret1234", "invite": inv["code"]}, nil); c != 200 {
		t.Fatalf("register with invite: %d", c)
	}
}

func TestLongPollWakes(t *testing.T) {
	_, ts := testServer(t)
	var lr LoginResponse
	call(t, ts, "POST", "/setup", "", map[string]any{"username": "ceo", "password": "secret1234", "device": DeviceInfo{DeviceID: fakeID(1)}}, &lr)
	var st StateView
	call(t, ts, "GET", "/state", lr.Token, nil, &st)
	done := make(chan uint64)
	go func() {
		var s2 StateView
		call(t, ts, "GET", "/state?wait=20&rev="+itoa(st.Rev), lr.Token, nil, &s2)
		done <- s2.Rev
	}()
	call(t, ts, "POST", "/spaces", lr.Token, map[string]any{"name": "x"}, nil)
	if r := <-done; r <= st.Rev {
		t.Fatalf("long poll returned stale rev %d", r)
	}
}

func itoa(u uint64) string { b, _ := json.Marshal(u); return string(b) }
