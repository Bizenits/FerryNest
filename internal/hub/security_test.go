package hub

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoginGuessingIsLimited(t *testing.T) {
	_, ts := testServer(t)
	call(t, ts, "POST", "/setup", "", map[string]any{"username": "ceo", "password": "secret1234"}, nil)
	login := func(user, pw string) int {
		return call(t, ts, "POST", "/auth/login", "", map[string]any{"username": user, "password": pw}, nil)
	}
	for i := 0; i < 5; i++ {
		if c := login("ceo", "wrong"); c != 401 {
			t.Fatalf("try %d: %d", i, c)
		}
	}
	if c := login("ceo", "secret1234"); c != 429 {
		t.Fatalf("no pause after 5 wrong passwords: %d", c)
	}
	if c := login("nobody", "wrong"); c != 401 { // another account is not affected
		t.Fatalf("other account: %d", c)
	}
}

func TestClientIP(t *testing.T) {
	for _, c := range []struct{ remote, xff, want string }{
		{"203.0.113.5:1000", "", "203.0.113.5"},
		{"203.0.113.5:1000", "1.2.3.4", "203.0.113.5"}, // not a proxy: header is ignored
		{"127.0.0.1:1000", "1.2.3.4", "1.2.3.4"},
		{"127.0.0.1:1000", "6.6.6.6, 1.2.3.4", "1.2.3.4"}, // the left part can be made up
		{"127.0.0.1:1000", "", "127.0.0.1"},
		{"[::1]:1000", "nonsense", "::1"},
	} {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = c.remote
		if c.xff != "" {
			r.Header.Set("X-Forwarded-For", c.xff)
		}
		if got := clientIP(r); got != c.want {
			t.Errorf("%+v: %s", c, got)
		}
	}
}

func TestPasswordRulesAndSessions(t *testing.T) {
	s, ts := testServer(t)
	if c := call(t, ts, "POST", "/setup", "", map[string]any{"username": "ceo", "password": "short9999"}, nil); c != 400 {
		t.Fatalf("9 characters accepted: %d", c)
	}
	var web, web2, pc LoginResponse
	call(t, ts, "POST", "/setup", "", map[string]any{"username": "ceo", "password": "secret1234"}, &web)
	login := map[string]any{"username": "ceo", "password": "secret1234"}
	call(t, ts, "POST", "/auth/login", "", login, &web2)
	login["device"] = DeviceInfo{DeviceID: fakeID(1), Name: "PC"}
	call(t, ts, "POST", "/auth/login", "", login, &pc)
	var link struct{ Code string }
	call(t, ts, "POST", "/links", web.Token, map[string]any{}, &link)

	if c := call(t, ts, "POST", "/account/password", web.Token, map[string]any{"old": "secret1234", "new": "secret1234-new"}, nil); c != 200 {
		t.Fatalf("change password: %d", c)
	}
	for _, x := range []struct {
		name, tok string
		want      int
	}{{"this session", web.Token, 200}, {"another browser", web2.Token, 401}, {"a connected computer", pc.Token, 200}} {
		if c := call(t, ts, "GET", "/me", x.tok, nil, nil); c != x.want {
			t.Errorf("%s: %d, want %d", x.name, c, x.want)
		}
	}
	if c := call(t, ts, "POST", "/join", "", map[string]any{"code": link.Code, "device": DeviceInfo{DeviceID: fakeID(2)}}, nil); c != 400 {
		t.Errorf("old connection link still works: %d", c)
	}
	if _, err := ResetPassword(s.Store, "ceo"); err != nil {
		t.Fatal(err)
	}
	if c := call(t, ts, "GET", "/me", web.Token, nil, nil); c != 401 {
		t.Errorf("web session survives a password reset: %d", c)
	}
}

func TestSetupCode(t *testing.T) {
	s, ts := testServer(t)
	dir := filepath.Dir(s.Store.path)
	code, err := EnsureSetupCode(s.Store, dir)
	if err != nil || len(code) != 12 {
		t.Fatal(code, err)
	}
	if again, _ := EnsureSetupCode(s.Store, dir); again != code {
		t.Fatal("the code changes on every start")
	}
	s.Cfg.SetupCode = code
	var info struct {
		NeedsSetup, SetupCode bool
	}
	if call(t, ts, "GET", "/hub/info", "", nil, &info); !info.NeedsSetup || !info.SetupCode {
		t.Fatalf("info %+v", info)
	}
	req := map[string]any{"username": "ceo", "password": "secret1234"}
	if c := call(t, ts, "POST", "/setup", "", req, nil); c != 403 {
		t.Fatalf("setup without the code: %d", c)
	}
	req["code"] = strings.ToLower(FormatSetupCode(code)) // as people type it
	if c := call(t, ts, "POST", "/setup", "", req, nil); c != 200 {
		t.Fatalf("setup with the code: %d", c)
	}
	if _, err := os.Stat(filepath.Join(dir, setupCodeFile)); !os.IsNotExist(err) {
		t.Fatal("the used code is still on disk")
	}
	if c, _ := EnsureSetupCode(s.Store, dir); c != "" {
		t.Fatal("a server with an account needs no code")
	}

	// a hub inside a desktop app is never set up over the network
	s2, ts2 := testServer(t)
	s2.Cfg.LAN = true
	if c := call(t, ts2, "POST", "/setup", "", req, nil); c != 403 {
		t.Fatalf("LAN host set up from outside: %d", c)
	}
}

func TestSetupCodeGuessing(t *testing.T) {
	s, ts := testServer(t)
	s.Cfg.SetupCode = "ABCDEFGHJKLM"
	req := map[string]any{"username": "ceo", "password": "secret1234", "code": "WRONG"}
	last := 0
	for i := 0; i < 6; i++ {
		last = call(t, ts, "POST", "/setup", "", req, nil)
	}
	if last != http.StatusTooManyRequests {
		t.Fatalf("guessing the setup code is not limited: %d", last)
	}
}
