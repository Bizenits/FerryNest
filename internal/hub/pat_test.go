package hub

import (
	"os"
	"strings"
	"testing"
	"time"
)

// adminWeb creates the admin account and returns a web session token.
func adminWeb(t *testing.T, call func(method, path, tok string, body, out any) int) string {
	t.Helper()
	var lr LoginResponse
	if c := call("POST", "/setup", "", map[string]any{"username": "admin", "password": "secret1234"}, &lr); c != 200 {
		t.Fatalf("setup: %d", c)
	}
	return lr.Token
}

// newUser invites and registers a second user, returning a web session token.
func newUser(t *testing.T, cl func(method, path, tok string, body, out any) int, admin, name string) string {
	t.Helper()
	var inv struct{ Code string }
	if c := cl("POST", "/admin/invites", admin, map[string]any{}, &inv); c != 200 {
		t.Fatalf("invite: %d", c)
	}
	var lr LoginResponse
	if c := cl("POST", "/auth/register", "", map[string]any{"username": name, "password": "secret1234", "invite": inv.Code}, &lr); c != 200 {
		t.Fatalf("register: %d", c)
	}
	return lr.Token
}

type patResp struct {
	Token string    `json:"token"`
	Info  tokenView `json:"info"`
}

func TestPATLifecycle(t *testing.T) {
	s, ts := testServer(t)
	cl := func(m, p, tok string, b, o any) int { return call(t, ts, m, p, tok, b, o) }
	admin := adminWeb(t, cl)
	bob := newUser(t, cl, admin, "bob")

	for _, bad := range []map[string]any{
		{"name": "", "scope": "read", "days": 30},
		{"name": "x", "scope": "write", "days": 30},
		{"name": "x", "scope": "read", "days": 10},
	} {
		if c := cl("POST", "/tokens", bob, bad, nil); c != 400 {
			t.Fatalf("bad token request %v: %d", bad, c)
		}
	}
	var pr patResp
	if c := cl("POST", "/tokens", bob, map[string]any{"name": "ci", "scope": "manage", "days": 7}, &pr); c != 200 {
		t.Fatalf("create: %d", c)
	}
	if !strings.HasPrefix(pr.Token, "fnp_") || pr.Info.Scope != "manage" || pr.Info.ExpiresAt.IsZero() {
		t.Fatalf("token: %+v", pr)
	}
	var never patResp
	cl("POST", "/tokens", bob, map[string]any{"name": "forever", "scope": "read", "days": 0}, &never)
	if !never.Info.ExpiresAt.IsZero() {
		t.Fatal("days 0 must never expire")
	}

	// only the hash is stored
	b, _ := os.ReadFile(s.Store.path)
	if strings.Contains(string(b), pr.Token) || !strings.Contains(string(b), hashToken(pr.Token)) {
		t.Fatal("token secret must not be stored, only its hash")
	}

	var list struct {
		Tokens []tokenView `json:"tokens"`
		Apps   []appView   `json:"apps"`
	}
	cl("GET", "/tokens", bob, nil, &list)
	if len(list.Tokens) != 2 || !strings.HasSuffix(list.Tokens[1].Prefix, "…") || strings.Contains(list.Tokens[0].Prefix, pr.Token) {
		t.Fatalf("list: %+v", list.Tokens)
	}
	// the token works on /mcp and records last use
	if id := s.verifyAgentToken(pr.Token); id == nil || id.Scope != ScopeManage {
		t.Fatal("PAT must verify")
	}
	cl("GET", "/tokens", bob, nil, &list)
	used := false
	for _, x := range list.Tokens {
		used = used || !x.LastUsed.IsZero()
	}
	if !used {
		t.Fatal("last used not recorded")
	}

	// the admin sees and the other user cannot revoke
	var all struct{ Tokens []tokenView }
	if c := cl("GET", "/admin/tokens", admin, nil, &all); c != 200 || len(all.Tokens) != 2 || all.Tokens[0].Username != "bob" {
		t.Fatalf("admin list: %d %+v", c, all)
	}
	if c := cl("GET", "/admin/tokens", bob, nil, nil); c != 403 {
		t.Fatalf("non-admin list: %d", c)
	}
	if c := cl("DELETE", "/tokens/"+pr.Info.ID, admin, nil, nil); c != 404 {
		t.Fatalf("revoking someone else's token via /tokens: %d", c)
	}
	if c := cl("DELETE", "/tokens/"+pr.Info.ID, bob, nil, nil); c != 200 {
		t.Fatalf("revoke: %d", c)
	}
	if s.verifyAgentToken(pr.Token) != nil {
		t.Fatal("revoked token still valid")
	}
	if c := cl("DELETE", "/admin/tokens/"+never.Info.ID, admin, nil, nil); c != 200 {
		t.Fatalf("admin revoke: %d", c)
	}
	if s.verifyAgentToken(never.Token) != nil {
		t.Fatal("admin-revoked token still valid")
	}
	// PATs are not web sessions
	if c := cl("GET", "/me", never.Token, nil, nil); c != 401 {
		t.Fatalf("PAT on REST API: %d", c)
	}
}

func TestPATExpiry(t *testing.T) {
	s, ts := testServer(t)
	cl := func(m, p, tok string, b, o any) int { return call(t, ts, m, p, tok, b, o) }
	admin := adminWeb(t, cl)
	var pr patResp
	cl("POST", "/tokens", admin, map[string]any{"name": "week", "scope": "read", "days": 7}, &pr)
	defer func(f func() time.Time) { nowFunc = f }(nowFunc)
	later := pr.Info.ExpiresAt.Add(1)
	nowFunc = func() time.Time { return later }
	if s.verifyAgentToken(pr.Token) != nil {
		t.Fatal("expired token accepted")
	}
}
