package hub

import (
	_ "embed"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"
)

//go:embed web/account.js
var accountJS []byte

type (
	apiRoute    = func(string, func(http.ResponseWriter, *http.Request) (any, error))
	authedRoute = func(string, func(http.ResponseWriter, *http.Request, *ctxAuth) (any, error))
)

// agentRoutes registers personal access tokens, the remote MCP endpoint,
// the OAuth authorization server, enterprise SSO and device admission.
func (s *Server) agentRoutes(mux *http.ServeMux, api apiRoute, authed, admin authedRoute) {
	authed("GET /api/v1/tokens", s.hListTokens)
	authed("POST /api/v1/tokens", s.hCreateToken)
	authed("DELETE /api/v1/tokens/{id}", s.hRevokeToken)
	authed("DELETE /api/v1/apps/{id}", s.hRevokeApp)
	authed("GET /api/v1/audit", s.hAudit)
	admin("GET /api/v1/admin/tokens", s.hAdminTokens)
	admin("DELETE /api/v1/admin/tokens/{id}", s.hAdminRevokeToken)
	admin("GET /api/v1/admin/devices/pending", s.hAdminPending)
	admin("POST /api/v1/admin/devices/{id}/approve", s.hAdminApprove)
	admin("POST /api/v1/admin/devices/{id}/reject", s.hAdminReject)
	admin("GET /api/v1/admin/access", s.hAdminAccess)
	admin("PATCH /api/v1/admin/access", s.hAdminSetAccess)
	api("GET /api/v1/auth/methods", s.hAuthMethods)
	authed("GET /api/v1/oauth/request", s.hOAuthRequest)
	authed("POST /api/v1/oauth/consent", s.hOAuthConsent)

	mux.HandleFunc("GET /api/v1/auth/oidc/start", s.hOIDCStart)
	mux.HandleFunc("GET /api/v1/auth/oidc/callback", s.hOIDCCallback)
	s.oauthRoutes(mux)
	mux.Handle("/mcp", s.mcpHandler())
	mux.HandleFunc("GET /assets/account.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		_, _ = w.Write(accountJS)
	})
}

func (s *Server) hAuthMethods(w http.ResponseWriter, r *http.Request) (any, error) {
	return map[string]any{
		"password":  !s.passwordLoginDisabled(),
		"sso":       s.Cfg.OIDC.Enabled(),
		"ssoButton": s.Cfg.OIDC.Button,
	}, nil
}

// ---- personal access tokens ----

type tokenView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Prefix    string    `json:"prefix"`
	Scope     string    `json:"scope"`
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt,omitzero"`
	LastUsed  time.Time `json:"lastUsed,omitzero"`
	Username  string    `json:"username,omitempty"` // admin list
	Type      string    `json:"type,omitempty"`     // admin list: pat | app
}

type appView struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	RedirectHost string    `json:"redirectHost"`
	Scope        string    `json:"scope"`
	CreatedAt    time.Time `json:"createdAt"`
	LastUsed     time.Time `json:"lastUsed,omitzero"`
}

func patView(t *APIToken) tokenView {
	return tokenView{ID: t.ID, Name: t.Name, Prefix: t.Prefix + "…", Scope: t.Scope, CreatedAt: t.CreatedAt,
		ExpiresAt: t.ExpiresAt, LastUsed: t.LastUsed}
}

func grantView(d *data, g *OAuthGrant) appView {
	v := appView{ID: g.ID, Scope: g.Scope, CreatedAt: g.CreatedAt, LastUsed: g.LastUsed}
	if c := d.oauthClient(g.ClientID); c != nil {
		v.Name = c.Name
		if len(c.RedirectURIs) > 0 {
			if u, err := url.Parse(c.RedirectURIs[0]); err == nil {
				v.RedirectHost = u.Hostname()
			}
		}
	}
	return v
}

func (s *Server) hListTokens(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	toks, apps := []tokenView{}, []appView{}
	now := nowFunc()
	s.Store.Read(func(d *data) {
		for _, t := range d.AgentTokens {
			if t.UserID == a.user.ID && t.Kind == KindPAT && !t.expired(now) {
				toks = append(toks, patView(t))
			}
		}
		for _, g := range d.OAuthGrants {
			if g.UserID == a.user.ID {
				apps = append(apps, grantView(d, g))
			}
		}
	})
	sort.Slice(toks, func(i, j int) bool { return toks[i].CreatedAt.After(toks[j].CreatedAt) })
	sort.Slice(apps, func(i, j int) bool { return apps[i].CreatedAt.After(apps[j].CreatedAt) })
	return map[string]any{"tokens": toks, "apps": apps}, nil
}

const maxTokensPerUser = 50

// newSecret returns a token with a type prefix and its stored record.
func newSecret(kind, prefix string) (string, *APIToken) {
	tok := prefix + RandomString(40)
	return tok, &APIToken{ID: newID(), Kind: kind, Hash: hashToken(tok), Prefix: tok[:len(prefix)+6], CreatedAt: nowFunc()}
}

func (s *Server) hCreateToken(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var req struct {
		Name  string `json:"name"`
		Scope string `json:"scope"`
		Days  int    `json:"days"` // 7, 30, 90 or 0 = never expires
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || len([]rune(req.Name)) > 40 {
		return nil, httpErr(400, "令牌名称需为 1-40 个字符")
	}
	if req.Scope != ScopeRead && req.Scope != ScopeManage {
		return nil, httpErr(400, "无效的权限范围")
	}
	switch req.Days {
	case 0, 7, 30, 90:
	default:
		return nil, httpErr(400, "有效期只能是 7、30、90 天或永不过期")
	}
	tok, t := newSecret(KindPAT, "fnp_")
	t.UserID, t.Name, t.Scope = a.user.ID, req.Name, req.Scope
	if req.Days > 0 {
		t.ExpiresAt = t.CreatedAt.Add(time.Duration(req.Days) * 24 * time.Hour)
	}
	err := s.Store.Write(func(d *data) ([]string, error) {
		d.pruneAgent(nowFunc())
		n := 0
		for _, x := range d.AgentTokens {
			if x.UserID == a.user.ID && x.Kind == KindPAT {
				n++
			}
		}
		if n >= maxTokensPerUser {
			return nil, httpErr(400, "令牌数量已达上限，请先吊销不用的令牌")
		}
		d.AgentTokens = append(d.AgentTokens, t)
		return nil, nil
	})
	if err != nil {
		return nil, err
	}
	return map[string]any{"token": tok, "info": patView(t)}, nil
}

func (s *Server) hRevokeToken(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	err := s.Store.Write(func(d *data) ([]string, error) {
		t := d.agentTokenByID(r.PathValue("id"))
		if t == nil || t.Kind != KindPAT || t.UserID != a.user.ID {
			return nil, httpErr(404, "令牌不存在")
		}
		d.removeAgentToken(t.ID)
		return nil, nil
	})
	return map[string]bool{"ok": true}, err
}

func (s *Server) hRevokeApp(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	err := s.Store.Write(func(d *data) ([]string, error) {
		g := d.oauthGrant(r.PathValue("id"))
		if g == nil || g.UserID != a.user.ID {
			return nil, httpErr(404, "应用不存在")
		}
		d.removeGrant(g.ID)
		return nil, nil
	})
	return map[string]bool{"ok": true}, err
}

func (d *data) removeAgentToken(id string) {
	ts := d.AgentTokens[:0]
	for _, t := range d.AgentTokens {
		if t.ID != id {
			ts = append(ts, t)
		}
	}
	d.AgentTokens = ts
}

func (s *Server) hAudit(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	out := []*AuditEntry{}
	s.Store.Read(func(d *data) {
		for i := len(d.Audit) - 1; i >= 0 && len(out) < 200; i-- {
			if e := d.Audit[i]; e.UserID == a.user.ID {
				cp := *e
				out = append(out, &cp)
			}
		}
	})
	return map[string]any{"entries": out}, nil
}

// ---- admin: every user's tokens and apps ----

func (s *Server) hAdminTokens(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	out := []tokenView{}
	now := nowFunc()
	s.Store.Read(func(d *data) {
		name := func(id string) string {
			if u := d.user(id); u != nil {
				return u.Username
			}
			return ""
		}
		for _, t := range d.AgentTokens {
			if t.Kind == KindPAT && !t.expired(now) {
				v := patView(t)
				v.Username, v.Type = name(t.UserID), "pat"
				out = append(out, v)
			}
		}
		for _, g := range d.OAuthGrants {
			av := grantView(d, g)
			out = append(out, tokenView{ID: g.ID, Name: av.Name, Prefix: av.RedirectHost, Scope: g.Scope,
				CreatedAt: g.CreatedAt, LastUsed: g.LastUsed, Username: name(g.UserID), Type: "app"})
		}
	})
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.After(out[j].CreatedAt) })
	return map[string]any{"tokens": out}, nil
}

func (s *Server) hAdminRevokeToken(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	id := r.PathValue("id")
	err := s.Store.Write(func(d *data) ([]string, error) {
		if g := d.oauthGrant(id); g != nil {
			d.removeGrant(id)
			return nil, nil
		}
		if t := d.agentTokenByID(id); t != nil && t.Kind == KindPAT {
			d.removeAgentToken(id)
			return nil, nil
		}
		return nil, httpErr(404, "令牌不存在")
	})
	return map[string]bool{"ok": true}, err
}

// ---- verification for /mcp ----

// agentIdentity is who is calling the remote MCP endpoint.
type agentIdentity struct {
	UserID  string
	Scope   string
	Actor   string // token or app name
	Via     string // pat | oauth
	RateKey string
	Expires time.Time
}

// verifyAgentToken checks a PAT or OAuth access token.
func (s *Server) verifyAgentToken(tok string) *agentIdentity {
	if !strings.HasPrefix(tok, "fnp_") && !strings.HasPrefix(tok, "fna_") {
		return nil
	}
	h := hashToken(tok)
	now := nowFunc()
	var id *agentIdentity
	touch := false
	s.Store.Read(func(d *data) {
		t := d.agentToken(h)
		if t == nil || t.expired(now) || d.user(t.UserID) == nil {
			return
		}
		switch t.Kind {
		case KindPAT:
			id = &agentIdentity{UserID: t.UserID, Scope: t.Scope, Actor: t.Name, Via: "pat", RateKey: t.ID, Expires: t.ExpiresAt}
		case KindOAuthAccess:
			g := d.oauthGrant(t.GrantID)
			if g == nil {
				return
			}
			id = &agentIdentity{UserID: t.UserID, Scope: t.Scope, Via: "oauth", RateKey: g.ID, Expires: t.ExpiresAt}
			if c := d.oauthClient(g.ClientID); c != nil {
				id.Actor = c.Name
			}
		}
		touch = id != nil && now.Sub(t.LastUsed) > time.Minute
	})
	if touch {
		s.Store.UpdateStatus(func(d *data) {
			if t := d.agentToken(h); t != nil {
				t.LastUsed = now
				if g := d.oauthGrant(t.GrantID); g != nil {
					g.LastUsed = now
				}
			}
		})
	}
	return id
}
