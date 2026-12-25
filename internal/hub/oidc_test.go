package hub

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeIdP is a minimal OpenID provider: discovery, token and userinfo.
type fakeIdP struct {
	*httptest.Server
	mu        sync.Mutex
	codes     map[string]idpCode
	tokens    map[string]map[string]any
	badNonce  bool
	userinfos int
}

type idpCode struct {
	challenge, nonce, redirect string
	claims                     map[string]any
}

func newIdP(t *testing.T) *fakeIdP {
	p := &fakeIdP{codes: map[string]idpCode{}, tokens: map[string]map[string]any{}}
	mux := http.NewServeMux()
	p.Server = httptest.NewTLSServer(mux)
	t.Cleanup(p.Close)
	mux.HandleFunc("GET /.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"issuer": p.URL, "authorization_endpoint": p.URL + "/authorize",
			"token_endpoint": p.URL + "/token", "userinfo_endpoint": p.URL + "/userinfo",
			"token_endpoint_auth_methods_supported": []string{"client_secret_basic"}})
	})
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		id, secret, _ := r.BasicAuth()
		_ = r.ParseForm()
		p.mu.Lock()
		c, ok := p.codes[r.PostForm.Get("code")]
		delete(p.codes, r.PostForm.Get("code"))
		p.mu.Unlock()
		if id != "hub" || secret != "s3cret" || !ok || pkceS256(r.PostForm.Get("code_verifier")) != c.challenge ||
			r.PostForm.Get("redirect_uri") != c.redirect || r.PostForm.Get("grant_type") != "authorization_code" {
			w.WriteHeader(400)
			_, _ = w.Write([]byte(`{"error":"invalid_grant"}`))
			return
		}
		nonce := c.nonce
		if p.badNonce {
			nonce = "other"
		}
		payload, _ := json.Marshal(map[string]any{"iss": p.URL, "aud": []string{"hub"}, "sub": c.claims["sub"], "nonce": nonce,
			"exp": time.Now().Add(time.Hour).Unix()})
		jwt := "eyJhbGciOiJSUzI1NiJ9." + base64.RawURLEncoding.EncodeToString(payload) + ".c2ln"
		at := RandomString(20)
		p.mu.Lock()
		p.tokens[at] = c.claims
		p.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"access_token": at, "token_type": "Bearer", "id_token": jwt})
	})
	mux.HandleFunc("GET /userinfo", func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.userinfos++
		c, ok := p.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
		if !ok {
			w.WriteHeader(401)
			return
		}
		_ = json.NewEncoder(w).Encode(c)
	})
	return p
}

// login runs one SSO login in a browser (cookie jar) as the given identity
// and returns where the hub finally sends the browser.
func (p *fakeIdP) login(t *testing.T, hub *httptest.Server, browser *http.Client, start string, claims map[string]any, tamper func(url.Values)) string {
	t.Helper()
	resp, err := browser.Get(hub.URL + start)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	loc, _ := url.Parse(resp.Header.Get("Location"))
	if resp.StatusCode != 302 || !strings.HasPrefix(loc.String(), p.URL+"/authorize?") {
		t.Fatalf("start: %d %v", resp.StatusCode, loc)
	}
	q := loc.Query()
	if q.Get("code_challenge_method") != "S256" || q.Get("nonce") == "" || q.Get("state") == "" || q.Get("client_id") != "hub" ||
		!strings.Contains(q.Get("scope"), "openid") {
		t.Fatalf("authorization request: %v", q)
	}
	code := RandomString(16)
	p.mu.Lock()
	p.codes[code] = idpCode{challenge: q.Get("code_challenge"), nonce: q.Get("nonce"), redirect: q.Get("redirect_uri"), claims: claims}
	p.mu.Unlock()
	cb := url.Values{"code": {code}, "state": {q.Get("state")}}
	if tamper != nil {
		tamper(cb)
	}
	resp, err = browser.Get(q.Get("redirect_uri") + "?" + cb.Encode())
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	return resp.Header.Get("Location")
}

func browser() *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func meOf(t *testing.T, hub *httptest.Server, b *http.Client) string {
	resp, err := b.Get(hub.URL + "/api/v1/me")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var me struct{ User UserView }
	_ = json.NewDecoder(resp.Body).Decode(&me)
	return me.User.Username
}

func TestOIDCLogin(t *testing.T) {
	s, ts := testServer(t)
	cl := func(m, p, tok string, b, o any) int { return call(t, ts, m, p, tok, b, o) }
	admin := adminWeb(t, cl)
	idp := newIdP(t)
	s.Cfg.OIDC = OIDCConfig{Issuer: idp.URL, ClientID: "hub", ClientSecret: "s3cret", AllowedDomains: []string{"corp.example"},
		AutoCreate: true, Button: "Corp SSO", HTTPClient: idp.Client()}

	var m map[string]any
	cl("GET", "/auth/methods", "", nil, &m)
	if m["sso"] != true || m["password"] != true || m["ssoButton"] != "Corp SSO" {
		t.Fatalf("methods: %v", m)
	}
	alice := map[string]any{"sub": "u-alice", "email": "Alice@corp.example", "email_verified": true, "name": "Alice"}

	// first login creates the account and returns to the page that asked
	b := browser()
	next := "/oauth/authorize?client_id=x"
	if loc := idp.login(t, ts, b, "/api/v1/auth/oidc/start?next="+url.QueryEscape(next), alice, nil); loc != next {
		t.Fatalf("redirect after login: %q", loc)
	}
	if u := meOf(t, ts, b); u != "alice" {
		t.Fatalf("created user: %q", u)
	}
	if idp.userinfos == 0 {
		t.Fatal("identity must come from the userinfo endpoint")
	}
	// second login finds the same account by subject
	b2 := browser()
	if loc := idp.login(t, ts, b2, "/api/v1/auth/oidc/start?next=//evil.example", alice, nil); loc != "/" {
		t.Fatalf("open redirect: %q", loc)
	}
	var ov struct{ Users []UserView }
	cl("GET", "/admin/overview", admin, nil, &ov)
	if len(ov.Users) != 2 || meOf(t, ts, b2) != "alice" {
		t.Fatalf("users: %+v", ov.Users)
	}

	fails := []struct {
		claims map[string]any
		tamper func(url.Values)
		want   string
	}{
		{map[string]any{"sub": "u-bob", "email": "bob@other.example", "email_verified": true}, nil, "domain"},
		{map[string]any{"sub": "u-eve", "email": "eve@corp.example", "email_verified": false}, nil, "domain"},
		{alice, func(v url.Values) { v.Set("state", "forged") }, "failed"},
		{alice, func(v url.Values) { v.Set("code", "stolen") }, "failed"},
		{alice, func(v url.Values) { v.Set("error", "access_denied") }, "denied"},
	}
	for i, f := range fails {
		if loc := idp.login(t, ts, browser(), "/api/v1/auth/oidc/start", f.claims, f.tamper); loc != "/?sso_error="+f.want {
			t.Errorf("case %d: %q", i, loc)
		}
	}
	idp.badNonce = true
	if loc := idp.login(t, ts, browser(), "/api/v1/auth/oidc/start", alice, nil); loc != "/?sso_error=failed" {
		t.Fatalf("nonce mismatch accepted: %q", loc)
	}
	idp.badNonce = false

	// without auto-create, unknown people cannot get in
	s.Cfg.OIDC.AutoCreate = false
	carol := map[string]any{"sub": "u-carol", "email": "carol@corp.example", "email_verified": "true"}
	if loc := idp.login(t, ts, browser(), "/api/v1/auth/oidc/start", carol, nil); loc != "/?sso_error=nouser" {
		t.Fatalf("no auto-create: %q", loc)
	}

	// an existing password user links their SSO identity while logged in
	ab := browser()
	resp, _ := ab.Post(ts.URL+"/api/v1/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"secret1234"}`))
	resp.Body.Close()
	boss := map[string]any{"sub": "u-boss", "email": "boss@corp.example", "email_verified": true}
	if loc := idp.login(t, ts, ab, "/api/v1/auth/oidc/start?link=1", boss, nil); loc != "/" {
		t.Fatalf("link: %q", loc)
	}
	if u := meOf(t, ts, idpLogin(t, idp, ts, boss)); u != "admin" {
		t.Fatalf("linked login: %q", u)
	}
}

func idpLogin(t *testing.T, idp *fakeIdP, ts *httptest.Server, claims map[string]any) *http.Client {
	b := browser()
	idp.login(t, ts, b, "/api/v1/auth/oidc/start", claims, nil)
	return b
}

func TestPasswordLoginCanBeDisabled(t *testing.T) {
	s, ts := testServer(t)
	cl := func(m, p, tok string, b, o any) int { return call(t, ts, m, p, tok, b, o) }
	admin := adminWeb(t, cl)
	if c := cl("PATCH", "/admin/access", admin, map[string]any{"disablePasswordLogin": true}, nil); c != 400 {
		t.Fatalf("disabling without SSO: %d", c)
	}
	idp := newIdP(t)
	s.Cfg.OIDC = OIDCConfig{Issuer: idp.URL, ClientID: "hub", ClientSecret: "s3cret", HTTPClient: idp.Client()}
	if c := cl("PATCH", "/admin/access", admin, map[string]any{"disablePasswordLogin": true}, nil); c != 400 {
		t.Fatalf("disabling before the admin used SSO once: %d", c)
	}
	// link the admin, then disable passwords
	ab := browser()
	resp, _ := ab.Post(ts.URL+"/api/v1/auth/login", "application/json", strings.NewReader(`{"username":"admin","password":"secret1234"}`))
	resp.Body.Close()
	idp.login(t, ts, ab, "/api/v1/auth/oidc/start?link=1", map[string]any{"sub": "root", "email": "root@corp.example", "email_verified": true}, nil)
	var acc map[string]any
	if c := cl("PATCH", "/admin/access", admin, map[string]any{"disablePasswordLogin": true}, &acc); c != 200 || acc["disablePasswordLogin"] != true {
		t.Fatalf("disable: %d %v", c, acc)
	}
	if c := cl("POST", "/auth/login", "", map[string]any{"username": "admin", "password": "secret1234"}, nil); c != 403 {
		t.Fatalf("password login still works: %d", c)
	}
	var m map[string]any
	cl("GET", "/auth/methods", "", nil, &m)
	if m["password"] != false {
		t.Fatalf("methods: %v", m)
	}
	// documented recovery: ferrynest-hub -enable-password-login / -reset-password
	if err := EnablePasswordLogin(s.Store); err != nil {
		t.Fatal(err)
	}
	pw, err := ResetPassword(s.Store, "admin")
	if err != nil {
		t.Fatal(err)
	}
	if c := cl("POST", "/auth/login", "", map[string]any{"username": "admin", "password": pw}, nil); c != 200 {
		t.Fatalf("recovered login: %d", c)
	}
	if _, err := ResetPassword(s.Store, "nobody"); err == nil {
		t.Fatal("reset of unknown user")
	}
}
