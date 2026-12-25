package agent

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"github.com/Bizenits/FerryNest/internal/hub"
)

// AgentClient is one AI agent (MCP client) known to this computer, with its
// own access level and the spaces it may see.
//
// Agents are identified in two ways:
//   - by token: created in Settings → AI agents → "Add agent"; the agent
//     passes it with `ferrynest mcp --token …` (or FERRYNEST_AGENT_TOKEN).
//     Only the SHA-256 of the token is stored. A token that is not (or no
//     longer) registered is refused, so deleting the entry revokes it.
//   - by name: the name the MCP client reports when it connects (e.g.
//     "claude-code"). It is self-reported, so it is a label for display and
//     per-client grants, not proof of identity. Such entries are created the
//     first time a client connects and start at the default level.
type AgentClient struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Client    string `json:"client,omitempty"` // name and version the MCP client reports
	TokenHash string `json:"tokenHash,omitempty"`
	// Level is off, read or manage; "" follows the default level (the
	// pre-1.4 global setting, Config.MCP).
	Level string `json:"level,omitempty"`
	// Spaces lists the Syncthing folder IDs the agent may see and act on;
	// empty means every space.
	Spaces    []string  `json:"spaces,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	LastSeen  time.Time `json:"lastSeen,omitempty"`
}

// maxNamedAgents bounds the entries created automatically for self-named
// clients.
const maxNamedAgents = 50

// AgentIdentity is what the MCP bridge tells the control endpoint about the
// agent behind a request.
type AgentIdentity struct {
	Name    string
	Version string
	Token   string
}

// AgentGrant is the effective access of one request's agent.
type AgentGrant struct {
	ClientID string   `json:"clientId,omitempty"` // "" = anonymous (old bridge): default level, all spaces
	Name     string   `json:"name,omitempty"`
	Level    string   `json:"level"`
	Spaces   []string `json:"spaces,omitempty"`
	ByToken  bool     `json:"byToken,omitempty"`
}

// AllSpaces reports whether the grant covers every space.
func (g AgentGrant) AllSpaces() bool { return len(g.Spaces) == 0 }

// Allows reports whether the grant covers the space with this folder ID.
func (g AgentGrant) Allows(folderID string) bool {
	if g.AllSpaces() {
		return true
	}
	for _, s := range g.Spaces {
		if s == folderID {
			return true
		}
	}
	return false
}

// ErrUnknownAgentToken: the token is not registered (wrong or revoked).
var ErrUnknownAgentToken = errors.New("unknown or revoked agent token")

func hashToken(t string) string {
	h := sha256.Sum256([]byte(t))
	return hex.EncodeToString(h[:])
}

// cleanName makes a self-reported client name safe to store and display.
func cleanName(s string) string {
	s = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, strings.TrimSpace(s))
	if r := []rune(s); len(r) > 64 {
		s = string(r[:64])
	}
	return s
}

func (a *Agent) effLevelLocked(c *AgentClient) string {
	switch c.Level {
	case MCPOff, MCPRead, MCPManage:
		return c.Level
	}
	return a.cfg.MCPLevel()
}

func (a *Agent) grantLocked(c *AgentClient) AgentGrant {
	return AgentGrant{ClientID: c.ID, Name: c.Name, Level: a.effLevelLocked(c), Spaces: append([]string(nil), c.Spaces...), ByToken: c.TokenHash != ""}
}

func (a *Agent) clientLocked(id string) *AgentClient {
	for _, c := range a.cfg.Agents {
		if c.ID == id {
			return c
		}
	}
	return nil
}

// ResolveAgent identifies the agent behind a control request and returns its
// grant. A token, when given, must be registered. A name alone selects (or
// creates) the entry with that name. Without either the default level
// applies to all spaces, like before per-agent grants existed.
func (a *Agent) ResolveAgent(id AgentIdentity) (AgentGrant, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	touch := func(c *AgentClient) {
		reported := strings.TrimSpace(cleanName(id.Name) + " " + cleanName(id.Version))
		changed := reported != "" && c.Client != reported
		if changed {
			c.Client = reported
		}
		if changed || now.Sub(c.LastSeen) > time.Minute {
			c.LastSeen = now
			a.save()
		}
	}
	if id.Token != "" {
		h := hashToken(id.Token)
		for _, c := range a.cfg.Agents {
			if c.TokenHash != "" && subtle.ConstantTimeCompare([]byte(c.TokenHash), []byte(h)) == 1 {
				touch(c)
				return a.grantLocked(c), nil
			}
		}
		return AgentGrant{Level: MCPOff}, ErrUnknownAgentToken
	}
	name := cleanName(id.Name)
	if name == "" {
		return AgentGrant{Level: a.cfg.MCPLevel()}, nil
	}
	named := 0
	for _, c := range a.cfg.Agents {
		if c.TokenHash == "" {
			if c.Name == name {
				touch(c)
				return a.grantLocked(c), nil
			}
			named++
		}
	}
	if named >= maxNamedAgents {
		return AgentGrant{Name: name, Level: a.cfg.MCPLevel()}, nil
	}
	c := &AgentClient{ID: randHex(6), Name: name, CreatedAt: now}
	a.cfg.Agents = append(a.cfg.Agents, c)
	touch(c)
	return a.grantLocked(c), nil
}

// ---- spaces ----

// SpaceFolder resolves a space ID (or folder ID) to its folder ID and name.
func (a *Agent) SpaceFolder(id string) (folderID, name string, ok bool) {
	sp, _ := a.findSpace(id)
	if sp == nil {
		return "", "", false
	}
	return sp.FolderID, sp.Name, true
}

// ResolveSpaceRef resolves what an agent calls a space – its ID, folder ID,
// name or a local path inside it – to the folder ID ("" if none).
func (a *Agent) ResolveSpaceRef(ref string) string {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return ""
	}
	if fid, _, ok := a.SpaceFolder(ref); ok {
		return fid
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hubState != nil {
		for _, sp := range a.hubState.Spaces {
			if strings.EqualFold(sp.Name, ref) {
				return sp.FolderID
			}
		}
	}
	if filepath.IsAbs(ref) {
		p := filepath.Clean(ref)
		best, bestLen := "", 0
		for fid, ls := range a.cfg.Spaces {
			if ls == nil || ls.Path == "" {
				continue
			}
			root := filepath.Clean(ls.Path)
			if (p == root || strings.HasPrefix(p, root+string(filepath.Separator))) && len(root) > bestLen {
				best, bestLen = fid, len(root)
			}
		}
		return best
	}
	return ""
}

func (a *Agent) spaceNameLocked(folderID string) string {
	if a.hubState != nil {
		for _, sp := range a.hubState.Spaces {
			if sp.FolderID == folderID {
				return sp.Name
			}
		}
	}
	return folderID
}

// ---- grants ----

func rankLevel(l string) int { return map[string]int{MCPOff: 0, MCPRead: 1, MCPManage: 2}[l] }

func validLevel(l string) bool { return l == MCPOff || l == MCPRead || l == MCPManage }

// grantSpaceLocked gives c access to one more space at (at least) level. An
// agent without access gets exactly that space; one that could see every
// space is narrowed to it (the approval dialog says so); otherwise the
// space is added to its list.
func (a *Agent) grantSpaceLocked(c *AgentClient, folderID, level string) {
	eff := a.effLevelLocked(c)
	switch {
	case eff == MCPOff:
		c.Level, c.Spaces = level, []string{folderID}
	case len(c.Spaces) == 0:
		c.Level, c.Spaces = maxLevel(eff, level), []string{folderID}
	default:
		c.Level = maxLevel(eff, level)
		for _, s := range c.Spaces {
			if s == folderID {
				return
			}
		}
		c.Spaces = append(c.Spaces, folderID)
	}
}

// GrantAgentSpace adds a space to an agent's grant (after it created that
// space with a one-time "only the new space" approval).
func (a *Agent) GrantAgentSpace(clientID, folderID, level string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c := a.clientLocked(clientID); c != nil && folderID != "" && validLevel(level) {
		a.grantSpaceLocked(c, folderID, level)
		a.save()
	}
}

// AgentPermissionRequest describes what an agent needs and could not do.
type AgentPermissionRequest struct {
	Grant    AgentGrant
	Level    string // level needed
	FolderID string // the space the request is about ("" none)
	NewSpace bool   // the request creates a space
	Reason   string // what the agent tries to do, in the user's language
}

// AgentApproval is what the user chose in the dialog.
type AgentApproval struct {
	Level string // read | manage
	Scope string // space | new | all
}

// Approval scopes.
const (
	ScopeSpace = "space" // only the space the request is about
	ScopeNew   = "new"   // only the space this request creates
	ScopeAll   = "all"   // every space
)

// RequestAgentPermission shows the one-click dialog for a known agent and
// waits for the answer. Anonymous agents fall back to RequestPermission
// (raising the default level).
func (a *Agent) RequestAgentPermission(ctx context.Context, req AgentPermissionRequest) (AgentApproval, bool) {
	if req.Grant.ClientID == "" {
		ok := a.RequestPermission(ctx, req.Level, req.Reason)
		return AgentApproval{Level: req.Level, Scope: ScopeAll}, ok
	}
	ap := &Approval{Kind: "permission", Level: req.Level, Reason: req.Reason, AgentID: req.Grant.ClientID, AgentName: req.Grant.Name}
	wide := req.Grant.AllSpaces() && rankLevel(req.Grant.Level) >= rankLevel(MCPRead)
	switch {
	case req.FolderID != "":
		a.mu.Lock()
		ap.SpaceID, ap.SpaceName = req.FolderID, a.spaceNameLocked(req.FolderID)
		a.mu.Unlock()
		ap.Scopes, ap.Scope = []string{ScopeSpace, ScopeAll}, ScopeSpace
	case req.NewSpace:
		ap.Scopes, ap.Scope = []string{ScopeNew, ScopeAll}, ScopeNew
	default:
		ap.Scopes, ap.Scope = []string{ScopeAll}, ScopeAll
	}
	if wide && ap.Scope != ScopeAll {
		// It can already see every space: keep that unless the user
		// deliberately narrows it.
		ap.Scope, ap.Narrows = ScopeAll, true
	}
	res, err := a.requestApproval(ctx, ap)
	if err != nil {
		return AgentApproval{}, false
	}
	return AgentApproval{Level: res.Level, Scope: res.Scope}, true
}

// applyAgentApprovalLocked updates the agent's grant after the user allowed
// an approval; it returns the effective choice.
func (a *Agent) applyAgentApprovalLocked(ap *Approval, grantManage bool, level, scope string) (string, string, error) {
	c := a.clientLocked(ap.AgentID)
	if c == nil {
		return "", "", uerr("该智能体已被移除")
	}
	if ap.Kind == "join" {
		if grantManage {
			c.Level, c.Spaces = MCPManage, nil
		} else {
			c.Level = maxLevel(a.effLevelLocked(c), MCPRead)
		}
		return c.Level, ScopeAll, nil
	}
	if level != MCPRead && level != MCPManage {
		level = ap.Level
	}
	ok := false
	for _, s := range ap.Scopes {
		ok = ok || s == scope
	}
	if !ok {
		scope = ap.Scope
	}
	switch scope {
	case ScopeAll:
		c.Level, c.Spaces = maxLevel(a.effLevelLocked(c), level), nil
	case ScopeSpace:
		a.grantSpaceLocked(c, ap.SpaceID, level)
	case ScopeNew:
		// granted by the control endpoint once the space exists
	}
	return level, scope, nil
}

// ---- settings UI ----

// AgentSpaceRef names a space in an agent's grant.
type AgentSpaceRef struct {
	FolderID string `json:"folderId"`
	Name     string `json:"name"`
}

// AgentClientView is one row of Settings → AI agents.
type AgentClientView struct {
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Client    string          `json:"client,omitempty"`
	Level     string          `json:"level"`          // "" = default
	Effective string          `json:"effectiveLevel"` // off | read | manage
	Spaces    []AgentSpaceRef `json:"spaces"`         // empty = all spaces
	ByToken   bool            `json:"byToken"`
	CreatedAt time.Time       `json:"createdAt"`
	LastSeen  time.Time       `json:"lastSeen"`
}

// AgentsView is the agent list with the default level.
type AgentsView struct {
	DefaultLevel string            `json:"defaultLevel"`
	Clients      []AgentClientView `json:"clients"`
}

func (a *Agent) viewLocked(c *AgentClient) AgentClientView {
	v := AgentClientView{ID: c.ID, Name: c.Name, Client: c.Client, Level: c.Level, Effective: a.effLevelLocked(c),
		Spaces: []AgentSpaceRef{}, ByToken: c.TokenHash != "", CreatedAt: c.CreatedAt, LastSeen: c.LastSeen}
	for _, f := range c.Spaces {
		v.Spaces = append(v.Spaces, AgentSpaceRef{FolderID: f, Name: a.spaceNameLocked(f)})
	}
	return v
}

// AgentClients lists the known agents, most recently used first.
func (a *Agent) AgentClients() AgentsView {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := AgentsView{DefaultLevel: a.cfg.MCPLevel(), Clients: []AgentClientView{}}
	for _, c := range a.cfg.Agents {
		out.Clients = append(out.Clients, a.viewLocked(c))
	}
	sort.SliceStable(out.Clients, func(i, j int) bool {
		li, lj := out.Clients[i].LastSeen, out.Clients[j].LastSeen
		if li.Equal(lj) {
			return out.Clients[i].CreatedAt.After(out.Clients[j].CreatedAt)
		}
		return li.After(lj)
	})
	return out
}

func (a *Agent) folderIDs(spaces []string) ([]string, error) {
	out := []string{}
	for _, s := range spaces {
		fid, _, ok := a.SpaceFolder(s)
		if !ok {
			return nil, uerr("空间不存在")
		}
		out = append(out, fid)
	}
	return out, nil
}

// CreateAgentClient registers an agent identified by a new token. The token
// is returned once; only its hash is kept.
func (a *Agent) CreateAgentClient(name, level string, spaces []string) (AgentClientView, string, error) {
	name = cleanName(name)
	if name == "" {
		return AgentClientView{}, "", uerr("请填写名称")
	}
	if level != MCPRead && level != MCPManage {
		return AgentClientView{}, "", uerr("无效的智能体权限")
	}
	fids, err := a.folderIDs(spaces)
	if err != nil {
		return AgentClientView{}, "", err
	}
	token := "fna_" + randHex(24)
	c := &AgentClient{ID: randHex(6), Name: name, TokenHash: hashToken(token), Level: level, Spaces: fids, CreatedAt: time.Now()}
	if len(fids) == 0 {
		c.Spaces = nil
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.cfg.Agents = append(a.cfg.Agents, c)
	a.save()
	return a.viewLocked(c), token, nil
}

// UpdateAgentClient changes an agent's level ("" = default) and/or spaces
// (empty = all).
func (a *Agent) UpdateAgentClient(id string, level *string, spaces *[]string) error {
	var fids []string
	if spaces != nil {
		var err error
		if fids, err = a.folderIDs(*spaces); err != nil {
			return err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	c := a.clientLocked(id)
	if c == nil {
		return uerr("该智能体已被移除")
	}
	if level != nil {
		if *level != "" && !validLevel(*level) {
			return uerr("无效的智能体权限")
		}
		c.Level = *level
	}
	if spaces != nil {
		c.Spaces = fids
		if len(fids) == 0 {
			c.Spaces = nil
		}
	}
	a.save()
	return nil
}

// RevokeAgentClient removes an agent identified by token (the token stops
// working). An agent known only by its name cannot be locked out by
// deleting it (it would come back at the default level), so it is switched
// off instead; it can ask again with the approval dialog.
func (a *Agent) RevokeAgentClient(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, c := range a.cfg.Agents {
		if c.ID != id {
			continue
		}
		if c.TokenHash != "" {
			a.cfg.Agents = append(a.cfg.Agents[:i], a.cfg.Agents[i+1:]...)
		} else {
			c.Level, c.Spaces = MCPOff, nil
		}
		a.save()
		return nil
	}
	return uerr("该智能体已被移除")
}

// ---- response filtering for space-scoped agents ----

// FilterState removes everything about spaces outside the grant from a
// state snapshot (spaces, per-device space lists, health items, pending
// approvals).
func FilterState(s *AppState, g AgentGrant) {
	if g.AllSpaces() {
		return
	}
	allowedIDs := map[string]bool{}
	spaces := []SpaceView{}
	for _, sp := range s.Spaces {
		if g.Allows(sp.FolderID) {
			spaces = append(spaces, sp)
			allowedIDs[sp.ID] = true
		}
	}
	s.Spaces = spaces
	s.NewDevices = []NewDevice{} // names and spaces the agent must not see
	keep := func(ids []string) []string {
		out := []string{}
		for _, id := range ids {
			if allowedIDs[id] {
				out = append(out, id)
			}
		}
		return out
	}
	for i := range s.Devices {
		d := &s.Devices[i]
		d.SpaceIDs, d.Invited = keep(d.SpaceIDs), keep(d.Invited)
		d.Spaces = len(d.SpaceIDs)
	}
	health := []HealthItem{}
	for _, h := range s.Health {
		if id, ok := strings.CutPrefix(h.Route, "space/"); ok && !allowedIDs[id] {
			continue
		}
		health = append(health, h)
	}
	s.Health = health
	s.Approvals = []Approval{}
	s.PendingDrop = nil
}

// FilterActivity keeps activity of spaces in the grant, plus the agent's
// own actions.
func FilterActivity(items []Activity, g AgentGrant) []Activity {
	if g.AllSpaces() {
		return items
	}
	out := []Activity{}
	for _, it := range items {
		if (it.FolderID != "" && g.Allows(it.FolderID)) || (it.FolderID == "" && it.Dir == "agent" && g.Name != "" && it.Agent == g.Name) {
			out = append(out, it)
		}
	}
	return out
}

// SetAccountStateForTest installs account state without a server, for tests
// of packages built on the agent (such as the control endpoint).
func (a *Agent) SetAccountStateForTest(st *hub.StateView) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.hubState = st
}
