package hub

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Enterprise SSO: the hub web login as an OpenID Connect relying party
// (authorization code + PKCE + state + nonce). The identity is read from
// the provider's userinfo endpoint over TLS, using the access token the
// token endpoint returned to this confidential client; the ID token's
// issuer, audience, nonce and subject are checked as well.

// OIDCConfig configures SSO (flags / FERRYNEST_OIDC_* environment).
type OIDCConfig struct {
	Issuer         string
	ClientID       string
	ClientSecret   string
	AllowedDomains []string // lower case email domains; empty = any
	AutoCreate     bool
	Button         string // login button label; empty = default text
	HTTPClient     *http.Client
}

// Enabled reports whether SSO is configured.
func (c OIDCConfig) Enabled() bool { return c.Issuer != "" && c.ClientID != "" }

func (c OIDCConfig) client() *http.Client {
	if c.HTTPClient != nil {
		return c.HTTPClient
	}
	return &http.Client{Timeout: 15 * time.Second}
}

func (c OIDCConfig) domainAllowed(email string) bool {
	if len(c.AllowedDomains) == 0 {
		return true
	}
	at := strings.LastIndex(email, "@")
	if at < 0 {
		return false
	}
	dom := strings.ToLower(email[at+1:])
	for _, d := range c.AllowedDomains {
		if strings.ToLower(strings.TrimSpace(d)) == dom {
			return true
		}
	}
	return false
}

type oidcMetadata struct {
	Issuer           string   `json:"issuer"`
	AuthEndpoint     string   `json:"authorization_endpoint"`
	TokenEndpoint    string   `json:"token_endpoint"`
	UserinfoEndpoint string   `json:"userinfo_endpoint"`
	TokenAuthMethods []string `json:"token_endpoint_auth_methods_supported"`
}

type oidcFlow struct {
	Verifier string
	Nonce    string
	Next     string
	LinkUser string // user who asked to link their account
	Created  time.Time
}

const oidcCookie = "fn_oidc"

func httpsURL(u string) bool {
	p, err := url.Parse(u)
	return err == nil && p.Scheme == "https" && p.Host != ""
}

func (s *Server) oidcDiscover(ctx context.Context) (*oidcMetadata, error) {
	s.ext.mu.Lock()
	if m := s.ext.oidcMeta; m != nil && time.Since(s.ext.oidcAt) < time.Hour {
		s.ext.mu.Unlock()
		return m, nil
	}
	s.ext.mu.Unlock()
	cfg := s.Cfg.OIDC
	iss := strings.TrimRight(cfg.Issuer, "/")
	if !httpsURL(iss) {
		return nil, errors.New("OIDC issuer must be an https URL")
	}
	var m oidcMetadata
	if err := getJSON(ctx, cfg.client(), iss+"/.well-known/openid-configuration", "", &m); err != nil {
		return nil, fmt.Errorf("OIDC discovery: %w", err)
	}
	if strings.TrimRight(m.Issuer, "/") != iss {
		return nil, fmt.Errorf("OIDC discovery: issuer %q does not match %q", m.Issuer, iss)
	}
	for _, u := range []string{m.AuthEndpoint, m.TokenEndpoint, m.UserinfoEndpoint} {
		if !httpsURL(u) {
			return nil, errors.New("OIDC discovery: endpoints must be https and include userinfo_endpoint")
		}
	}
	s.ext.mu.Lock()
	s.ext.oidcMeta, s.ext.oidcAt = &m, time.Now()
	s.ext.mu.Unlock()
	return &m, nil
}

func getJSON(ctx context.Context, c *http.Client, u, bearer string, out any) error {
	req, err := http.NewRequestWithContext(ctx, "GET", u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	resp, err := c.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("%s: HTTP %d", u, resp.StatusCode)
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(out)
}

// safeNext keeps redirects after login on this site.
func safeNext(n string) string {
	if !strings.HasPrefix(n, "/") || strings.HasPrefix(n, "//") || strings.HasPrefix(n, "/\\") || strings.ContainsAny(n, "\r\n") {
		return "/"
	}
	return n
}

func (s *Server) oidcRedirectURI(r *http.Request) string {
	return s.baseURL(r) + "/api/v1/auth/oidc/callback"
}

func (s *Server) hOIDCStart(w http.ResponseWriter, r *http.Request) {
	if !s.Cfg.OIDC.Enabled() {
		http.NotFound(w, r)
		return
	}
	m, err := s.oidcDiscover(r.Context())
	if err != nil {
		s.oidcFail(w, r, "failed", err)
		return
	}
	fl := &oidcFlow{Verifier: RandomString(64), Nonce: RandomString(32), Next: safeNext(r.URL.Query().Get("next")), Created: time.Now()}
	if r.URL.Query().Get("link") == "1" {
		if a := s.auth(r); a != nil && a.device == nil {
			fl.LinkUser = a.user.ID
		}
	}
	state := RandomString(32)
	s.ext.mu.Lock()
	if s.ext.oidcFlows == nil {
		s.ext.oidcFlows = map[string]*oidcFlow{}
	}
	for k, f := range s.ext.oidcFlows {
		if time.Since(f.Created) > 10*time.Minute {
			delete(s.ext.oidcFlows, k)
		}
	}
	s.ext.oidcFlows[state] = fl
	s.ext.mu.Unlock()
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: state, Path: "/api/v1/auth/oidc", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil, MaxAge: 600})
	q := url.Values{
		"response_type":         {"code"},
		"client_id":             {s.Cfg.OIDC.ClientID},
		"redirect_uri":          {s.oidcRedirectURI(r)},
		"scope":                 {"openid email profile"},
		"state":                 {state},
		"nonce":                 {fl.Nonce},
		"code_challenge":        {pkceS256(fl.Verifier)},
		"code_challenge_method": {"S256"},
	}
	sep := "?"
	if strings.Contains(m.AuthEndpoint, "?") {
		sep = "&"
	}
	http.Redirect(w, r, m.AuthEndpoint+sep+q.Encode(), http.StatusFound)
}

// oidcFail sends the browser back to the login page with an error code the
// web page explains (failed | denied | domain | nouser).
func (s *Server) oidcFail(w http.ResponseWriter, r *http.Request, code string, err error) {
	if err != nil {
		log.Printf("SSO login failed (%s): %v", code, err)
	}
	http.Redirect(w, r, "/?sso_error="+code, http.StatusFound)
}

type idClaims struct {
	Iss   string          `json:"iss"`
	Aud   json.RawMessage `json:"aud"`
	Sub   string          `json:"sub"`
	Nonce string          `json:"nonce"`
	Exp   int64           `json:"exp"`
}

func (c *idClaims) hasAudience(id string) bool {
	var one string
	if json.Unmarshal(c.Aud, &one) == nil {
		return one == id
	}
	var many []string
	if json.Unmarshal(c.Aud, &many) == nil {
		for _, a := range many {
			if a == id {
				return true
			}
		}
	}
	return false
}

func parseIDToken(tok string) (*idClaims, error) {
	parts := strings.Split(tok, ".")
	if len(parts) != 3 {
		return nil, errors.New("malformed id_token")
	}
	b, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return nil, errors.New("malformed id_token")
	}
	var c idClaims
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, errors.New("malformed id_token")
	}
	return &c, nil
}

type userInfo struct {
	Sub           string `json:"sub"`
	Email         string `json:"email"`
	EmailVerified any    `json:"email_verified"` // bool, sometimes "true"
	Name          string `json:"name"`
}

func (u *userInfo) verified() bool {
	switch v := u.EmailVerified.(type) {
	case bool:
		return v
	case string:
		return v == "true"
	}
	return false
}

func (s *Server) oidcExchange(ctx context.Context, m *oidcMetadata, r *http.Request, code string, fl *oidcFlow) (*userInfo, error) {
	cfg := s.Cfg.OIDC
	form := url.Values{"grant_type": {"authorization_code"}, "code": {code}, "redirect_uri": {s.oidcRedirectURI(r)},
		"code_verifier": {fl.Verifier}, "client_id": {cfg.ClientID}}
	post := false
	if len(m.TokenAuthMethods) > 0 {
		post = true
		for _, x := range m.TokenAuthMethods {
			if x == "client_secret_basic" {
				post = false
			}
		}
	}
	if post && cfg.ClientSecret != "" {
		form.Set("client_secret", cfg.ClientSecret)
	}
	req, err := http.NewRequestWithContext(ctx, "POST", m.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if !post && cfg.ClientSecret != "" {
		req.SetBasicAuth(url.QueryEscape(cfg.ClientID), url.QueryEscape(cfg.ClientSecret))
	}
	resp, err := cfg.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	var tr struct {
		AccessToken string `json:"access_token"`
		IDToken     string `json:"id_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&tr); err != nil || resp.StatusCode != 200 || tr.AccessToken == "" {
		return nil, fmt.Errorf("token endpoint: HTTP %d", resp.StatusCode)
	}
	if tr.IDToken == "" {
		return nil, errors.New("token endpoint returned no id_token")
	}
	c, err := parseIDToken(tr.IDToken)
	if err != nil {
		return nil, err
	}
	if strings.TrimRight(c.Iss, "/") != strings.TrimRight(m.Issuer, "/") || !c.hasAudience(cfg.ClientID) ||
		c.Nonce != fl.Nonce || c.Sub == "" || (c.Exp != 0 && time.Now().Unix() > c.Exp+60) {
		return nil, errors.New("id_token issuer, audience, nonce or expiry does not match")
	}
	var ui userInfo
	if err := getJSON(ctx, cfg.client(), m.UserinfoEndpoint, tr.AccessToken, &ui); err != nil {
		return nil, fmt.Errorf("userinfo: %w", err)
	}
	if ui.Sub != c.Sub {
		return nil, errors.New("userinfo subject does not match the id_token")
	}
	return &ui, nil
}

func (s *Server) hOIDCCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	state := q.Get("state")
	ck, _ := r.Cookie(oidcCookie)
	http.SetCookie(w, &http.Cookie{Name: oidcCookie, Value: "", Path: "/api/v1/auth/oidc", MaxAge: -1})
	s.ext.mu.Lock()
	fl := s.ext.oidcFlows[state]
	delete(s.ext.oidcFlows, state)
	s.ext.mu.Unlock()
	if !s.Cfg.OIDC.Enabled() || fl == nil || ck == nil || ck.Value != state || time.Since(fl.Created) > 10*time.Minute {
		s.oidcFail(w, r, "failed", errors.New("unknown or expired login state"))
		return
	}
	if q.Get("error") != "" {
		s.oidcFail(w, r, "denied", errors.New(q.Get("error")))
		return
	}
	m, err := s.oidcDiscover(r.Context())
	if err != nil {
		s.oidcFail(w, r, "failed", err)
		return
	}
	ui, err := s.oidcExchange(r.Context(), m, r, q.Get("code"), fl)
	if err != nil {
		s.oidcFail(w, r, "failed", err)
		return
	}
	cfg := s.Cfg.OIDC
	email := strings.ToLower(strings.TrimSpace(ui.Email))
	if !ui.verified() {
		email = ""
	}
	if len(cfg.AllowedDomains) > 0 && (email == "" || !cfg.domainAllowed(email)) {
		s.oidcFail(w, r, "domain", fmt.Errorf("email %q is not in an allowed domain", ui.Email))
		return
	}
	var res *LoginResponse
	err = s.Store.Write(func(d *data) ([]string, error) {
		u := ssoUser(d, cfg, ui.Sub, email, ui.Name, fl.LinkUser)
		if u == nil {
			return nil, errNoSSOUser
		}
		var err error
		res, err = s.loginResult(d, u, nil)
		return []string{u.ID}, err
	})
	if err != nil {
		code := "failed"
		if errors.Is(err, errNoSSOUser) {
			code = "nouser"
		}
		s.oidcFail(w, r, code, err)
		return
	}
	setSessionCookie(w, r, res, nil)
	http.Redirect(w, r, fl.Next, http.StatusFound)
}

var errNoSSOUser = errors.New("no hub account for this identity and automatic creation is off")

// ssoUser finds, links or creates the hub user of an SSO identity.
func ssoUser(d *data, cfg OIDCConfig, sub, email, name, linkUser string) *User {
	for _, u := range d.Users {
		if u.OIDCSub == sub {
			if email != "" {
				u.Email = email
			}
			return u
		}
	}
	link := func(u *User) *User {
		u.OIDCSub = sub
		if email != "" {
			u.Email = email
		}
		return u
	}
	if linkUser != "" {
		if u := d.user(linkUser); u != nil && u.OIDCSub == "" {
			return link(u)
		}
	}
	if email != "" {
		for _, u := range d.Users {
			if u.OIDCSub == "" && strings.EqualFold(u.Email, email) {
				return link(u)
			}
		}
	}
	if !cfg.AutoCreate || email == "" || !cfg.domainAllowed(email) || len(d.Users) == 0 {
		return nil
	}
	u := &User{ID: newID(), Username: ssoUsername(d, email, name), PasswordHash: "!", CreatedAt: time.Now()}
	u.OIDCSub, u.Email = sub, email
	d.Users = append(d.Users, u)
	return u
}

// ssoUsername derives a free hub user name from the email address.
func ssoUsername(d *data, email, name string) string {
	base := email
	if at := strings.Index(email, "@"); at > 0 {
		base = email[:at]
	}
	base = strings.Map(func(r rune) rune {
		if strings.ContainsRune(" /\\:@", r) {
			return '-'
		}
		return r
	}, base)
	if rs := []rune(base); len(rs) > 28 {
		base = string(rs[:28])
	}
	if len([]rune(base)) < 2 {
		base = "user"
	}
	n := base
	for i := 2; d.userByName(n) != nil; i++ {
		n = fmt.Sprintf("%s-%d", base, i)
	}
	return n
}
