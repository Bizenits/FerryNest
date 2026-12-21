package hub

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// OAuth 2.1 authorization server for MCP clients (e.g. Claude.ai custom
// connectors): RFC 8414 metadata, RFC 9728 protected resource metadata,
// RFC 7591 dynamic registration of public clients, authorization code with
// mandatory PKCE (S256), refresh token rotation and RFC 7009 revocation.
// Users log in with the normal hub login and approve on a consent page.

const (
	accessTokenTTL  = time.Hour
	refreshTokenTTL = 30 * 24 * time.Hour
	authCodeTTL     = 2 * time.Minute
	maxOAuthClients = 1000
)

type authCode struct {
	ClientID    string
	RedirectURI string
	Challenge   string
	UserID      string
	GrantID     string
	Scope       string
	Expires     time.Time
}

func (s *Server) oauthRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/.well-known/oauth-protected-resource", s.hResourceMeta)
	mux.HandleFunc("/.well-known/oauth-protected-resource/mcp", s.hResourceMeta)
	mux.HandleFunc("/.well-known/oauth-authorization-server", s.hAuthServerMeta)
	mux.HandleFunc("/oauth/register", s.hOAuthRegister)
	mux.HandleFunc("GET /oauth/authorize", s.hOAuthAuthorize)
	mux.HandleFunc("/oauth/token", s.hOAuthToken)
	mux.HandleFunc("/oauth/revoke", s.hOAuthRevoke)
}

// cors allows browser based MCP clients to use the public OAuth endpoints
// (no cookies are involved).
func cors(w http.ResponseWriter, r *http.Request, methods string) bool {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", methods+", OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, MCP-Protocol-Version")
	if r.Method == http.MethodOptions {
		w.WriteHeader(http.StatusNoContent)
		return true
	}
	return false
}

func writeRaw(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func oauthErr(w http.ResponseWriter, code int, kind, desc string) {
	writeRaw(w, code, map[string]string{"error": kind, "error_description": desc})
}

func (s *Server) hResourceMeta(w http.ResponseWriter, r *http.Request) {
	if cors(w, r, "GET") {
		return
	}
	base := s.baseURL(r)
	writeRaw(w, 200, map[string]any{
		"resource":                 base + "/mcp",
		"authorization_servers":    []string{base},
		"scopes_supported":         []string{ScopeRead, ScopeManage},
		"bearer_methods_supported": []string{"header"},
		"resource_name":            "FerryNest Hub",
	})
}

func (s *Server) hAuthServerMeta(w http.ResponseWriter, r *http.Request) {
	if cors(w, r, "GET") {
		return
	}
	base := s.baseURL(r)
	writeRaw(w, 200, map[string]any{
		"issuer":                                     base,
		"authorization_endpoint":                     base + "/oauth/authorize",
		"token_endpoint":                             base + "/oauth/token",
		"registration_endpoint":                      base + "/oauth/register",
		"revocation_endpoint":                        base + "/oauth/revoke",
		"response_types_supported":                   []string{"code"},
		"grant_types_supported":                      []string{"authorization_code", "refresh_token"},
		"code_challenge_methods_supported":           []string{"S256"},
		"token_endpoint_auth_methods_supported":      []string{"none"},
		"revocation_endpoint_auth_methods_supported": []string{"none"},
		"scopes_supported":                           []string{ScopeRead, ScopeManage},
	})
}

// ---- dynamic client registration ----

func isLoopbackHost(h string) bool {
	if h == "localhost" {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// validRedirect accepts https URIs and http loopback URIs without fragment.
func validRedirect(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Fragment != "" || u.Host == "" || len(raw) > 2000 || u.User != nil {
		return false
	}
	switch u.Scheme {
	case "https":
		return true
	case "http":
		return isLoopbackHost(u.Hostname())
	}
	return false
}

func (s *Server) hOAuthRegister(w http.ResponseWriter, r *http.Request) {
	if cors(w, r, "POST") {
		return
	}
	if r.Method != http.MethodPost {
		oauthErr(w, 405, "invalid_request", "use POST")
		return
	}
	var req struct {
		RedirectURIs []string `json:"redirect_uris"`
		ClientName   string   `json:"client_name"`
		AuthMethod   string   `json:"token_endpoint_auth_method"`
		GrantTypes   []string `json:"grant_types"`
		ResponseType []string `json:"response_types"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		oauthErr(w, 400, "invalid_client_metadata", "body must be JSON client metadata")
		return
	}
	if len(req.RedirectURIs) == 0 || len(req.RedirectURIs) > 10 {
		oauthErr(w, 400, "invalid_redirect_uri", "1 to 10 redirect_uris are required")
		return
	}
	for _, u := range req.RedirectURIs {
		if !validRedirect(u) {
			oauthErr(w, 400, "invalid_redirect_uri", "redirect URIs must be https, or http on a loopback address, without fragment: "+u)
			return
		}
	}
	if req.AuthMethod != "" && req.AuthMethod != "none" {
		oauthErr(w, 400, "invalid_client_metadata", "only public clients (token_endpoint_auth_method \"none\") are supported")
		return
	}
	for _, g := range req.GrantTypes {
		if g != "authorization_code" && g != "refresh_token" {
			oauthErr(w, 400, "invalid_client_metadata", "unsupported grant type: "+g)
			return
		}
	}
	for _, rt := range req.ResponseType {
		if rt != "code" {
			oauthErr(w, 400, "invalid_client_metadata", "unsupported response type: "+rt)
			return
		}
	}
	name := strings.TrimSpace(req.ClientName)
	if name == "" {
		name = "MCP client"
	}
	if r := []rune(name); len(r) > 80 {
		name = string(r[:80])
	}
	c := &OAuthClient{ID: "fnc_" + RandomString(24), Name: name, RedirectURIs: req.RedirectURIs, CreatedAt: nowFunc()}
	err := s.Store.Write(func(d *data) ([]string, error) {
		if len(d.OAuthClients) >= maxOAuthClients {
			// forget clients nobody authorized after a day
			used := map[string]bool{}
			for _, g := range d.OAuthGrants {
				used[g.ClientID] = true
			}
			cs := d.OAuthClients[:0]
			for _, x := range d.OAuthClients {
				if used[x.ID] || nowFunc().Sub(x.CreatedAt) < 24*time.Hour {
					cs = append(cs, x)
				}
			}
			d.OAuthClients = cs
			if len(d.OAuthClients) >= maxOAuthClients {
				return nil, errors.New("too many registered clients")
			}
		}
		d.OAuthClients = append(d.OAuthClients, c)
		return nil, nil
	})
	if err != nil {
		oauthErr(w, 503, "temporarily_unavailable", err.Error())
		return
	}
	writeRaw(w, 201, map[string]any{
		"client_id":                  c.ID,
		"client_id_issued_at":        c.CreatedAt.Unix(),
		"client_name":                c.Name,
		"redirect_uris":              c.RedirectURIs,
		"token_endpoint_auth_method": "none",
		"grant_types":                []string{"authorization_code", "refresh_token"},
		"response_types":             []string{"code"},
	})
}

// ---- authorization ----

type authRequest struct {
	Client      OAuthClient
	RedirectURI string
	State       string
	Challenge   string
	Scope       string // requested: read | manage ("" = not specified)
}

// redirectError is an authorization error that is sent back to the client.
type redirectError struct{ kind, desc string }

func (e *redirectError) Error() string { return e.kind + ": " + e.desc }

// matchRedirect compares a redirect URI with the registered ones; loopback
// URIs may use any port (RFC 8252 §7.3).
func matchRedirect(registered []string, got string) bool {
	for _, reg := range registered {
		if reg == got {
			return true
		}
		a, err1 := url.Parse(reg)
		b, err2 := url.Parse(got)
		if err1 == nil && err2 == nil && a.Scheme == "http" && b.Scheme == "http" && isLoopbackHost(a.Hostname()) &&
			a.Hostname() == b.Hostname() && a.Path == b.Path && a.RawQuery == b.RawQuery {
			return true
		}
	}
	return false
}

// parseAuthorize validates an authorization request. A plain error means
// the client or redirect URI is invalid (never redirect); a *redirectError
// goes back to the client's redirect URI.
func (s *Server) parseAuthorize(q url.Values, base string) (*authRequest, error) {
	var ar authRequest
	found := false
	s.Store.Read(func(d *data) {
		if c := d.oauthClient(q.Get("client_id")); c != nil {
			ar.Client = *c
			found = true
		}
	})
	if !found {
		return nil, errors.New("unknown client_id: register the client first")
	}
	ar.RedirectURI = q.Get("redirect_uri")
	if ar.RedirectURI == "" && len(ar.Client.RedirectURIs) == 1 {
		ar.RedirectURI = ar.Client.RedirectURIs[0]
	}
	if !matchRedirect(ar.Client.RedirectURIs, ar.RedirectURI) {
		return nil, errors.New("redirect_uri is not registered for this client")
	}
	ar.State = q.Get("state")
	if q.Get("response_type") != "code" {
		return &ar, &redirectError{"unsupported_response_type", "only response_type=code is supported"}
	}
	ar.Challenge = q.Get("code_challenge")
	if ar.Challenge == "" || q.Get("code_challenge_method") != "S256" {
		return &ar, &redirectError{"invalid_request", "PKCE with code_challenge_method=S256 is required"}
	}
	if len(ar.Challenge) < 43 || len(ar.Challenge) > 128 {
		return &ar, &redirectError{"invalid_request", "invalid code_challenge"}
	}
	if res := strings.TrimRight(q.Get("resource"), "/"); res != "" && res != base+"/mcp" && res != base {
		return &ar, &redirectError{"invalid_target", "this server only issues tokens for " + base + "/mcp"}
	}
	for _, f := range strings.Fields(q.Get("scope")) {
		if f != ScopeRead && f != ScopeManage {
			return &ar, &redirectError{"invalid_scope", "supported scopes: read, manage"}
		}
	}
	if q.Get("scope") != "" {
		ar.Scope = scopeOf(q.Get("scope"))
	}
	return &ar, nil
}

func (ar *authRequest) redirect(params url.Values) string {
	if ar.State != "" {
		params.Set("state", ar.State)
	}
	sep := "?"
	if strings.Contains(ar.RedirectURI, "?") {
		sep = "&"
	}
	return ar.RedirectURI + sep + params.Encode()
}

func (s *Server) hOAuthAuthorize(w http.ResponseWriter, r *http.Request) {
	ar, err := s.parseAuthorize(r.URL.Query(), s.baseURL(r))
	var re *redirectError
	switch {
	case errors.As(err, &re):
		http.Redirect(w, r, ar.redirect(url.Values{"error": {re.kind}, "error_description": {re.desc}}), http.StatusFound)
		return
	case err != nil:
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(400)
		_, _ = w.Write([]byte("FerryNest Hub: invalid authorization request: " + err.Error() + "\n"))
		return
	}
	// The single page app shows the login (if needed) and the consent page.
	WebHandler().ServeHTTP(w, r)
}

// hOAuthRequest describes a pending authorization for the consent page.
func (s *Server) hOAuthRequest(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	if a.device != nil {
		return nil, httpErr(403, "请在网页中授权")
	}
	ar, err := s.parseAuthorize(r.URL.Query(), s.baseURL(r))
	if err != nil {
		return nil, httpErr(400, "授权请求无效")
	}
	host := ar.RedirectURI
	if u, err := url.Parse(ar.RedirectURI); err == nil {
		host = u.Host
	}
	return map[string]any{"clientName": ar.Client.Name, "redirectHost": host, "scope": ar.Scope,
		"manageAllowed": ar.Scope != ScopeRead, "username": a.user.Username}, nil
}

func (s *Server) hOAuthConsent(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	if a.device != nil {
		return nil, httpErr(403, "请在网页中授权")
	}
	// cookie authenticated: refuse cross-site requests and form posts
	if err := http.NewCrossOriginProtection().Check(r); err != nil || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
		return nil, httpErr(403, "请求来源无效")
	}
	var req struct {
		Query   string `json:"query"`
		Approve bool   `json:"approve"`
		Manage  bool   `json:"manage"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	q, err := url.ParseQuery(strings.TrimPrefix(req.Query, "?"))
	if err != nil {
		return nil, httpErr(400, "请求格式错误")
	}
	ar, err := s.parseAuthorize(q, s.baseURL(r))
	if err != nil {
		return nil, httpErr(400, "授权请求无效")
	}
	if !req.Approve {
		return map[string]string{"redirect": ar.redirect(url.Values{"error": {"access_denied"}, "error_description": {"the user declined"}})}, nil
	}
	scope := ScopeRead
	if req.Manage && ar.Scope != ScopeRead {
		scope = ScopeManage
	}
	code := RandomString(43)
	var grantID string
	err = s.Store.Write(func(d *data) ([]string, error) {
		if d.oauthClient(ar.Client.ID) == nil {
			return nil, httpErr(400, "授权请求无效")
		}
		var g *OAuthGrant
		for _, x := range d.OAuthGrants {
			if x.UserID == a.user.ID && x.ClientID == ar.Client.ID {
				g = x
			}
		}
		if g == nil {
			g = &OAuthGrant{ID: newID(), UserID: a.user.ID, ClientID: ar.Client.ID, CreatedAt: nowFunc()}
			d.OAuthGrants = append(d.OAuthGrants, g)
		}
		g.Scope = scope
		grantID = g.ID
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	s.ext.mu.Lock()
	if s.ext.codes == nil {
		s.ext.codes = map[string]*authCode{}
	}
	for k, c := range s.ext.codes {
		if nowFunc().After(c.Expires) {
			delete(s.ext.codes, k)
		}
	}
	s.ext.codes[code] = &authCode{ClientID: ar.Client.ID, RedirectURI: ar.RedirectURI, Challenge: ar.Challenge,
		UserID: a.user.ID, GrantID: grantID, Scope: scope, Expires: nowFunc().Add(authCodeTTL)}
	s.ext.mu.Unlock()
	return map[string]string{"redirect": ar.redirect(url.Values{"code": {code}})}, nil
}

// ---- token endpoint ----

func pkceS256(verifier string) string {
	h := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(h[:])
}

// issuePair creates an access and a refresh token for a grant.
func issuePair(d *data, g *OAuthGrant, scope string) map[string]any {
	at, a := newSecret(KindOAuthAccess, "fna_")
	rt, rf := newSecret(KindOAuthRefresh, "fnr_")
	for _, t := range []*APIToken{a, rf} {
		t.UserID, t.Scope, t.GrantID = g.UserID, scope, g.ID
	}
	a.ExpiresAt = a.CreatedAt.Add(accessTokenTTL)
	rf.ExpiresAt = rf.CreatedAt.Add(refreshTokenTTL)
	d.pruneAgent(nowFunc())
	d.AgentTokens = append(d.AgentTokens, a, rf)
	return map[string]any{"access_token": at, "token_type": "Bearer", "expires_in": int(accessTokenTTL.Seconds()),
		"refresh_token": rt, "scope": strings.Join(scopeList(scope), " ")}
}

func (s *Server) hOAuthToken(w http.ResponseWriter, r *http.Request) {
	if cors(w, r, "POST") {
		return
	}
	if r.Method != http.MethodPost {
		oauthErr(w, 405, "invalid_request", "use POST")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		oauthErr(w, 400, "invalid_request", "form body expected")
		return
	}
	f := r.PostForm
	switch f.Get("grant_type") {
	case "authorization_code":
		s.tokenFromCode(w, f)
	case "refresh_token":
		s.tokenFromRefresh(w, f)
	default:
		oauthErr(w, 400, "unsupported_grant_type", "use authorization_code or refresh_token")
	}
}

func (s *Server) tokenFromCode(w http.ResponseWriter, f url.Values) {
	s.ext.mu.Lock()
	c := s.ext.codes[f.Get("code")]
	delete(s.ext.codes, f.Get("code")) // one attempt per code
	s.ext.mu.Unlock()
	switch {
	case c == nil || nowFunc().After(c.Expires):
		oauthErr(w, 400, "invalid_grant", "authorization code is invalid or expired")
		return
	case c.ClientID != f.Get("client_id"):
		oauthErr(w, 400, "invalid_grant", "code was issued to another client")
		return
	case f.Get("redirect_uri") != "" && f.Get("redirect_uri") != c.RedirectURI:
		oauthErr(w, 400, "invalid_grant", "redirect_uri does not match")
		return
	case f.Get("code_verifier") == "" || subtle.ConstantTimeCompare([]byte(pkceS256(f.Get("code_verifier"))), []byte(c.Challenge)) != 1:
		oauthErr(w, 400, "invalid_grant", "PKCE verification failed")
		return
	}
	var out map[string]any
	err := s.Store.Write(func(d *data) ([]string, error) {
		g := d.oauthGrant(c.GrantID)
		if g == nil || g.UserID != c.UserID || d.user(g.UserID) == nil {
			return nil, errors.New("grant revoked")
		}
		out = issuePair(d, g, c.Scope)
		return nil, nil
	})
	if err != nil {
		oauthErr(w, 400, "invalid_grant", err.Error())
		return
	}
	writeRaw(w, 200, out)
}

func (s *Server) tokenFromRefresh(w http.ResponseWriter, f url.Values) {
	h := hashToken(f.Get("refresh_token"))
	var out map[string]any
	var kind, desc string
	_ = s.Store.Write(func(d *data) ([]string, error) {
		t := d.agentToken(h)
		if t == nil || t.Kind != KindOAuthRefresh || t.expired(nowFunc()) {
			kind, desc = "invalid_grant", "refresh token is invalid or expired"
			return nil, nil
		}
		g := d.oauthGrant(t.GrantID)
		if g == nil || g.ClientID != f.Get("client_id") {
			kind, desc = "invalid_grant", "refresh token was issued to another client"
			return nil, nil
		}
		if t.Used {
			// a rotated refresh token came back: assume it was stolen and
			// end the whole grant (OAuth 2.1 §4.3.1)
			d.removeGrant(g.ID)
			kind, desc = "invalid_grant", "refresh token was already used; the authorization has been revoked"
			return nil, nil
		}
		scope := t.Scope
		if want := f.Get("scope"); want != "" && scopeOf(want) == ScopeRead {
			scope = ScopeRead // narrowing is allowed, widening is not
		}
		t.Used = true
		out = issuePair(d, g, scope)
		return nil, nil
	})
	if kind != "" {
		oauthErr(w, 400, kind, desc)
		return
	}
	writeRaw(w, 200, out)
}

// hOAuthRevoke implements RFC 7009. A refresh token ends the whole grant.
func (s *Server) hOAuthRevoke(w http.ResponseWriter, r *http.Request) {
	if cors(w, r, "POST") {
		return
	}
	if r.Method != http.MethodPost {
		oauthErr(w, 405, "invalid_request", "use POST")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	if err := r.ParseForm(); err != nil {
		oauthErr(w, 400, "invalid_request", "form body expected")
		return
	}
	h := hashToken(r.PostForm.Get("token"))
	_ = s.Store.Write(func(d *data) ([]string, error) {
		t := d.agentToken(h)
		if t == nil {
			return nil, nil
		}
		if t.GrantID != "" {
			g := d.oauthGrant(t.GrantID)
			if g != nil && g.ClientID != r.PostForm.Get("client_id") {
				return nil, nil // only the client the token was issued to
			}
			if t.Kind == KindOAuthRefresh {
				d.removeGrant(t.GrantID)
				return nil, nil
			}
		}
		d.removeAgentToken(t.ID)
		return nil, nil
	})
	w.WriteHeader(200)
}
