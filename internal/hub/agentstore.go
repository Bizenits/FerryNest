package hub

import (
	"strings"
	"sync"
	"time"
)

// This file holds the data types of the agent / enterprise features:
// personal access tokens, OAuth clients and grants, the agent audit list,
// SSO identities and the access settings. They are embedded in the shared
// store structs so that store.go only needs one line per struct.

// AccessSettings are the admin settings for logins and new computers.
type AccessSettings struct {
	// RequireApproval: a new computer of a non-admin user waits for an
	// admin before it gets spaces or network services.
	RequireApproval bool `json:"requireApproval,omitempty"`
	// DisablePasswordLogin: only SSO logins (when SSO is configured).
	DisablePasswordLogin bool `json:"disablePasswordLogin,omitempty"`
}

// SSOIdentity links a hub user to an enterprise identity provider account.
type SSOIdentity struct {
	Email   string `json:"email,omitempty"`
	OIDCSub string `json:"oidcSub,omitempty"`
}

// Token kinds of APIToken.
const (
	KindPAT          = "pat"
	KindOAuthAccess  = "oauth_access"
	KindOAuthRefresh = "oauth_refresh"
)

// Scopes of agent tokens. manage implies read.
const (
	ScopeRead   = "read"
	ScopeManage = "manage"
)

// APIToken is a credential for the remote MCP endpoint. Only the SHA-256
// hash of the secret is stored.
type APIToken struct {
	ID        string    `json:"id"`
	Kind      string    `json:"kind"`
	Hash      string    `json:"hash"`
	Prefix    string    `json:"prefix"` // first characters, shown to the user
	UserID    string    `json:"userId"`
	Name      string    `json:"name,omitempty"`    // PAT label
	Scope     string    `json:"scope"`             // read | manage
	GrantID   string    `json:"grantId,omitempty"` // OAuth tokens
	Used      bool      `json:"used,omitempty"`    // rotated refresh token (reuse = theft)
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt,omitempty"` // zero = never
	LastUsed  time.Time `json:"lastUsed,omitempty"`
}

func (t *APIToken) expired(now time.Time) bool {
	return !t.ExpiresAt.IsZero() && now.After(t.ExpiresAt)
}

// OAuthClient is a dynamically registered public client (RFC 7591).
type OAuthClient struct {
	ID           string    `json:"id"`
	Name         string    `json:"name"`
	RedirectURIs []string  `json:"redirectUris"`
	CreatedAt    time.Time `json:"createdAt"`
}

// OAuthGrant is one user's consent for one client: an "authorized app".
type OAuthGrant struct {
	ID        string    `json:"id"`
	UserID    string    `json:"userId"`
	ClientID  string    `json:"clientId"`
	Scope     string    `json:"scope"`
	CreatedAt time.Time `json:"createdAt"`
	LastUsed  time.Time `json:"lastUsed,omitempty"`
}

// AuditEntry records one management call made through the remote MCP.
type AuditEntry struct {
	Time   time.Time `json:"time"`
	UserID string    `json:"userId"`
	Actor  string    `json:"actor"` // token or app name
	Via    string    `json:"via"`   // pat | oauth
	Tool   string    `json:"tool"`
	Detail string    `json:"detail,omitempty"`
	Error  string    `json:"error,omitempty"`
}

const maxAudit = 1000

type agentData struct {
	AgentTokens  []*APIToken    `json:"agentTokens,omitempty"`
	OAuthClients []*OAuthClient `json:"oauthClients,omitempty"`
	OAuthGrants  []*OAuthGrant  `json:"oauthGrants,omitempty"`
	Audit        []*AuditEntry  `json:"audit,omitempty"`
}

func (d *data) agentToken(hash string) *APIToken {
	for _, t := range d.AgentTokens {
		if t.Hash == hash {
			return t
		}
	}
	return nil
}

func (d *data) agentTokenByID(id string) *APIToken {
	for _, t := range d.AgentTokens {
		if t.ID == id {
			return t
		}
	}
	return nil
}

func (d *data) oauthClient(id string) *OAuthClient {
	for _, c := range d.OAuthClients {
		if c.ID == id {
			return c
		}
	}
	return nil
}

func (d *data) oauthGrant(id string) *OAuthGrant {
	for _, g := range d.OAuthGrants {
		if g.ID == id {
			return g
		}
	}
	return nil
}

// removeGrant deletes a grant and every token issued under it.
func (d *data) removeGrant(id string) {
	gs := d.OAuthGrants[:0]
	for _, g := range d.OAuthGrants {
		if g.ID != id {
			gs = append(gs, g)
		}
	}
	d.OAuthGrants = gs
	ts := d.AgentTokens[:0]
	for _, t := range d.AgentTokens {
		if t.GrantID != id {
			ts = append(ts, t)
		}
	}
	d.AgentTokens = ts
}

// pruneAgent drops expired tokens and grants/tokens of deleted users.
func (d *data) pruneAgent(now time.Time) {
	ts := d.AgentTokens[:0]
	for _, t := range d.AgentTokens {
		if t.expired(now.Add(-24*time.Hour)) || d.user(t.UserID) == nil {
			continue
		}
		if t.GrantID != "" && d.oauthGrant(t.GrantID) == nil {
			continue
		}
		ts = append(ts, t)
	}
	d.AgentTokens = ts
	gs := d.OAuthGrants[:0]
	for _, g := range d.OAuthGrants {
		if d.user(g.UserID) != nil && d.oauthClient(g.ClientID) != nil {
			gs = append(gs, g)
		}
	}
	d.OAuthGrants = gs
}

func (d *data) addAudit(e *AuditEntry) {
	d.Audit = append(d.Audit, e)
	if n := len(d.Audit) - maxAudit; n > 0 {
		d.Audit = append([]*AuditEntry(nil), d.Audit[n:]...)
	}
}

// scopeOf normalizes a requested scope list ("read", "manage", "read manage").
func scopeOf(s string) string {
	for _, f := range strings.Fields(s) {
		if f == ScopeManage {
			return ScopeManage
		}
	}
	return ScopeRead
}

func scopeList(scope string) []string {
	if scope == ScopeManage {
		return []string{ScopeRead, ScopeManage}
	}
	return []string{ScopeRead}
}

// ---- in-memory state ----

// agentExt is the volatile state of the agent features (Server.ext).
type agentExt struct {
	mu        sync.Mutex
	codes     map[string]*authCode   // OAuth authorization codes
	oidcFlows map[string]*oidcFlow   // pending SSO logins by state
	rate      map[string][]time.Time // manage calls per token / grant
	oidcMeta  *oidcMetadata
	oidcAt    time.Time
}

// nowFunc is the clock of the OAuth / token code (tests move it).
var nowFunc = time.Now

// allowManageCall applies the 30 calls/minute limit for management tools.
func (x *agentExt) allowManageCall(key string) bool {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.rate == nil {
		x.rate = map[string][]time.Time{}
	}
	now := nowFunc()
	keep := x.rate[key][:0]
	for _, t := range x.rate[key] {
		if now.Sub(t) < time.Minute {
			keep = append(keep, t)
		}
	}
	if len(keep) >= 30 {
		x.rate[key] = keep
		return false
	}
	x.rate[key] = append(keep, now)
	return true
}
