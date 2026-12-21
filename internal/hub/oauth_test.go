package hub

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

type oauthHarness struct {
	t      *testing.T
	ts     *httptest.Server
	s      *Server
	admin  string
	client string
}

const testRedirect = "http://127.0.0.1:9999/callback"

func newOAuth(t *testing.T) *oauthHarness {
	s, ts := testServer(t)
	h := &oauthHarness{t: t, ts: ts, s: s}
	h.admin = adminWeb(t, func(m, p, tok string, b, o any) int { return call(t, ts, m, p, tok, b, o) })
	var reg map[string]any
	if c := h.postJSON("/oauth/register", map[string]any{"redirect_uris": []string{testRedirect}, "client_name": "Claude",
		"token_endpoint_auth_method": "none", "grant_types": []string{"authorization_code", "refresh_token"}}, &reg); c != 201 {
		t.Fatalf("register: %d %v", c, reg)
	}
	h.client = reg["client_id"].(string)
	return h
}

func (h *oauthHarness) postJSON(path string, body, out any) int {
	b, _ := json.Marshal(body)
	resp, err := http.Post(h.ts.URL+path, "application/json", bytes.NewReader(b))
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		_ = json.NewDecoder(resp.Body).Decode(out)
	}
	return resp.StatusCode
}

func (h *oauthHarness) form(path string, v url.Values) (int, map[string]any) {
	resp, err := http.PostForm(h.ts.URL+path, v)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	out := map[string]any{}
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

const testVerifier = "dBjftJeZ4CVP-mB92K27uhbUJU1p1r_wW1gFWFOEjXk-and-some-more-entropy"

func authQuery(client, redirect, scope string) url.Values {
	return url.Values{"response_type": {"code"}, "client_id": {client}, "redirect_uri": {redirect},
		"code_challenge": {pkceS256(testVerifier)}, "code_challenge_method": {"S256"}, "state": {"xyz"}, "scope": {scope}}
}

// consent approves q as the admin (web session) and returns the redirect.
func (h *oauthHarness) consent(q url.Values, approve, manage bool, hdr map[string]string) (int, string) {
	b, _ := json.Marshal(map[string]any{"query": q.Encode(), "approve": approve, "manage": manage})
	req, _ := http.NewRequest("POST", h.ts.URL+"/api/v1/oauth/consent", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+h.admin)
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out struct{ Redirect string }
	_ = json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out.Redirect
}

func (h *oauthHarness) code(scope string, manage bool) string {
	c, red := h.consent(authQuery(h.client, testRedirect, scope), true, manage, nil)
	u, err := url.Parse(red)
	if c != 200 || err != nil || u.Query().Get("state") != "xyz" || u.Query().Get("code") == "" || !strings.HasPrefix(red, testRedirect+"?") {
		h.t.Fatalf("consent: %d %q", c, red)
	}
	return u.Query().Get("code")
}

func (h *oauthHarness) exchange(code, verifier, redirect string) (int, map[string]any) {
	return h.form("/oauth/token", url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {h.client},
		"redirect_uri": {redirect}, "code_verifier": {verifier}})
}

func noRedirect() *http.Client {
	return &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

func TestOAuthMetadataAndRegistration(t *testing.T) {
	h := newOAuth(t)
	var m map[string]any
	resp, _ := http.Get(h.ts.URL + "/.well-known/oauth-authorization-server")
	_ = json.NewDecoder(resp.Body).Decode(&m)
	resp.Body.Close()
	if m["issuer"] != h.ts.URL || m["token_endpoint"] != h.ts.URL+"/oauth/token" || m["registration_endpoint"] != h.ts.URL+"/oauth/register" ||
		m["code_challenge_methods_supported"].([]any)[0] != "S256" {
		t.Fatalf("metadata: %v", m)
	}
	for _, bad := range []map[string]any{
		{"redirect_uris": []string{"http://evil.example/cb"}},
		{"redirect_uris": []string{"https://ok.example/cb#frag"}},
		{"redirect_uris": []string{"myapp://cb"}},
		{"redirect_uris": []string{}},
		{"redirect_uris": []string{"https://ok.example/cb"}, "token_endpoint_auth_method": "client_secret_basic"},
		{"redirect_uris": []string{"https://ok.example/cb"}, "grant_types": []string{"client_credentials"}},
	} {
		if c := h.postJSON("/oauth/register", bad, nil); c != 400 {
			t.Errorf("registration %v accepted: %d", bad, c)
		}
	}
	if c := h.postJSON("/oauth/register", map[string]any{"redirect_uris": []string{"https://claude.ai/api/mcp/auth_callback"}}, nil); c != 201 {
		t.Fatalf("https redirect: %d", c)
	}
}

func TestOAuthAuthorizeValidation(t *testing.T) {
	h := newOAuth(t)
	get := func(q url.Values) *http.Response {
		resp, err := noRedirect().Get(h.ts.URL + "/oauth/authorize?" + q.Encode())
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	if r := get(authQuery(h.client, testRedirect, "read")); r.StatusCode != 200 || !strings.HasPrefix(r.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("authorize page: %d", r.StatusCode)
	}
	// loopback redirect URIs may use another port
	if r := get(authQuery(h.client, "http://127.0.0.1:5555/callback", "read")); r.StatusCode != 200 {
		t.Fatalf("loopback port: %d", r.StatusCode)
	}
	// never redirect to an unregistered URI or for an unknown client
	for _, q := range []url.Values{authQuery("nope", testRedirect, ""), authQuery(h.client, "https://evil.example/cb", "")} {
		if r := get(q); r.StatusCode != 400 || r.Header.Get("Location") != "" {
			t.Fatalf("bad client/redirect: %d %q", r.StatusCode, r.Header.Get("Location"))
		}
	}
	q := authQuery(h.client, testRedirect, "")
	q.Del("code_challenge")
	if r := get(q); r.StatusCode != 302 || !strings.Contains(r.Header.Get("Location"), "error=invalid_request") {
		t.Fatalf("missing PKCE: %d %q", r.StatusCode, r.Header.Get("Location"))
	}
	q = authQuery(h.client, testRedirect, "")
	q.Set("code_challenge_method", "plain")
	if r := get(q); r.StatusCode != 302 || !strings.Contains(r.Header.Get("Location"), "error=invalid_request") {
		t.Fatal("plain PKCE must be refused")
	}
	q = authQuery(h.client, testRedirect, "")
	q.Set("resource", "https://other.example/mcp")
	if r := get(q); r.StatusCode != 302 || !strings.Contains(r.Header.Get("Location"), "error=invalid_target") {
		t.Fatal("foreign resource must be refused")
	}

	// consent page info
	var info map[string]any
	call(t, h.ts, "GET", "/oauth/request?"+authQuery(h.client, testRedirect, "read manage").Encode(), h.admin, nil, &info)
	if info["clientName"] != "Claude" || info["redirectHost"] != "127.0.0.1:9999" || info["scope"] != "manage" {
		t.Fatalf("request info: %v", info)
	}
	// login required, no cross-site consent, deny goes back with access_denied
	if c := call(t, h.ts, "GET", "/oauth/request?"+authQuery(h.client, testRedirect, "").Encode(), "", nil, nil); c != 401 {
		t.Fatalf("anonymous consent info: %d", c)
	}
	if c, _ := h.consent(authQuery(h.client, testRedirect, ""), true, true, map[string]string{"Sec-Fetch-Site": "cross-site"}); c != 403 {
		t.Fatalf("cross-site consent: %d", c)
	}
	if _, red := h.consent(authQuery(h.client, testRedirect, ""), false, false, nil); !strings.Contains(red, "error=access_denied") || !strings.Contains(red, "state=xyz") {
		t.Fatalf("deny: %q", red)
	}
}

func TestOAuthFlow(t *testing.T) {
	h := newOAuth(t)

	// wrong verifier, wrong redirect: the code is burnt either way
	code := h.code("read manage", true)
	if c, out := h.exchange(code, "wrong-verifier-wrong-verifier-wrong-verifier-xx", testRedirect); c != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("wrong verifier: %d %v", c, out)
	}
	if c, _ := h.exchange(code, testVerifier, testRedirect); c != 400 {
		t.Fatal("a code must only be tried once")
	}
	if c, out := h.exchange(h.code("", true), testVerifier, "http://127.0.0.1:9999/other"); c != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("wrong redirect: %d %v", c, out)
	}
	// expired code
	code = h.code("", false)
	defer func(f func() time.Time) { nowFunc = f }(nowFunc)
	nowFunc = func() time.Time { return time.Now().Add(3 * time.Minute) }
	if c, _ := h.exchange(code, testVerifier, testRedirect); c != 400 {
		t.Fatal("expired code accepted")
	}
	nowFunc = time.Now

	// the real thing
	c, tok := h.exchange(h.code("read manage", true), testVerifier, testRedirect)
	if c != 200 || tok["token_type"] != "Bearer" || tok["expires_in"].(float64) != 3600 || tok["scope"] != "read manage" {
		t.Fatalf("token: %d %v", c, tok)
	}
	access, refresh := tok["access_token"].(string), tok["refresh_token"].(string)
	cs, err := mcpConnect(t, h.ts, access)
	if err != nil {
		t.Fatalf("mcp with OAuth token: %v", err)
	}
	var lk HubLinkOut
	if r := tool(t, cs, "create_connection_link", nil, &lk); r.IsError {
		t.Fatalf("manage via OAuth: %s", errText(r))
	}
	var au struct{ Entries []AuditEntry }
	call(t, h.ts, "GET", "/audit", h.admin, nil, &au)
	if len(au.Entries) != 1 || au.Entries[0].Via != "oauth" || au.Entries[0].Actor != "Claude" {
		t.Fatalf("audit: %+v", au.Entries)
	}

	// the grant is listed as an app
	var list struct{ Apps []appView }
	call(t, h.ts, "GET", "/tokens", h.admin, nil, &list)
	if len(list.Apps) != 1 || list.Apps[0].Name != "Claude" || list.Apps[0].RedirectHost != "127.0.0.1" || list.Apps[0].Scope != "manage" {
		t.Fatalf("apps: %+v", list.Apps)
	}

	// access tokens expire after an hour
	nowFunc = func() time.Time { return time.Now().Add(61 * time.Minute) }
	if h.s.verifyAgentToken(access) != nil {
		t.Fatal("access token outlived its hour")
	}
	nowFunc = time.Now

	// refresh rotation
	c, tok2 := h.form("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {h.client}})
	if c != 200 || tok2["refresh_token"] == refresh || tok2["access_token"] == access {
		t.Fatalf("refresh: %d %v", c, tok2)
	}
	if c, _ := h.form("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok2["refresh_token"].(string)}, "client_id": {"other"}}); c != 400 {
		t.Fatal("refresh by another client accepted")
	}
	// reusing the old refresh token revokes the whole grant
	if c, out := h.form("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {refresh}, "client_id": {h.client}}); c != 400 || out["error"] != "invalid_grant" {
		t.Fatalf("refresh reuse: %d %v", c, out)
	}
	if h.s.verifyAgentToken(tok2["access_token"].(string)) != nil {
		t.Fatal("refresh token reuse must revoke the grant")
	}
	call(t, h.ts, "GET", "/tokens", h.admin, nil, &list)
	if len(list.Apps) != 0 {
		t.Fatal("grant still listed")
	}

	// RFC 7009 revocation of a refresh token ends the grant
	_, tok3 := h.exchange(h.code("", false), testVerifier, testRedirect)
	if tok3["scope"] != "read" {
		t.Fatalf("unchecked manage box must give read: %v", tok3)
	}
	if c, _ := h.form("/oauth/revoke", url.Values{"token": {tok3["refresh_token"].(string)}, "client_id": {h.client}}); c != 200 {
		t.Fatalf("revoke: %d", c)
	}
	if h.s.verifyAgentToken(tok3["access_token"].(string)) != nil {
		t.Fatal("revoked grant still usable")
	}
	// and revoking an app in the web page does too
	_, tok4 := h.exchange(h.code("read", true), testVerifier, testRedirect)
	if tok4["scope"] != "read" {
		t.Fatalf("client asked for read only, got %v", tok4["scope"])
	}
	call(t, h.ts, "GET", "/tokens", h.admin, nil, &list)
	call(t, h.ts, "DELETE", "/apps/"+list.Apps[0].ID, h.admin, nil, nil)
	if h.s.verifyAgentToken(tok4["access_token"].(string)) != nil {
		t.Fatal("app revoked in the web page still usable")
	}
	if c, _ := h.form("/oauth/token", url.Values{"grant_type": {"refresh_token"}, "refresh_token": {tok4["refresh_token"].(string)}, "client_id": {h.client}}); c != 400 {
		t.Fatal("refresh after app revocation accepted")
	}
}
