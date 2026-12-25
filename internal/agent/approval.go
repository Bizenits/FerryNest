package agent

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/Bizenits/FerryNest/internal/hubclient"
)

// Approval is a request by an AI agent that needs one click from the user:
// either more permission ("permission") or adding this computer to an
// account ("join"). The UI shows it as a dialog and brings the window up.
type Approval struct {
	ID       string `json:"id"`
	Kind     string `json:"kind"`            // permission | join
	Level    string `json:"level,omitempty"` // requested level (permission)
	Reason   string `json:"reason,omitempty"`
	HubURL   string `json:"hubUrl,omitempty"`
	HubName  string `json:"hubName,omitempty"`
	Username string `json:"username,omitempty"`
	// Per-agent grants (see agentclients.go): who asks, which space the
	// request is about and which scopes the dialog offers.
	AgentID   string    `json:"agentId,omitempty"`
	AgentName string    `json:"agentName,omitempty"`
	SpaceID   string    `json:"spaceId,omitempty"` // folder ID
	SpaceName string    `json:"spaceName,omitempty"`
	Scopes    []string  `json:"scopes,omitempty"`  // space | new | all
	Scope     string    `json:"scope,omitempty"`   // preselected scope
	Narrows   bool      `json:"narrows,omitempty"` // a single-space scope would narrow current all-spaces access
	CreatedAt time.Time `json:"createdAt"`
	ExpiresAt time.Time `json:"expiresAt"` // zero: waits until answered (brake)

	// kind "brake": deletions held by the agent guard (see guard.go)
	FolderID string   `json:"folderId,omitempty"`
	Space    string   `json:"space,omitempty"`
	Count    int      `json:"count,omitempty"`
	Total    int      `json:"total,omitempty"`
	Sample   []string `json:"sample,omitempty"`

	once   sync.Once
	done   chan struct{}
	result approvalResult
}

type approvalResult struct {
	OK          bool
	GrantManage bool
	Level       string // chosen level (agent permission)
	Scope       string // chosen scope (agent permission)
}

// ApprovalTimeout is how long an agent waits for the user.
var ApprovalTimeout = 2 * time.Minute

var ErrDenied = errors.New("denied")

// requestApproval registers ap (or joins an identical pending one), asks for
// the user's attention and waits for the answer.
func (a *Agent) requestApproval(ctx context.Context, ap *Approval) (approvalResult, error) {
	a.mu.Lock()
	var existing *Approval
	for _, p := range a.approvals {
		if p.Kind == ap.Kind && p.Level == ap.Level && p.HubURL == ap.HubURL && p.AgentID == ap.AgentID && p.SpaceID == ap.SpaceID &&
			strings.Join(p.Scopes, ",") == strings.Join(ap.Scopes, ",") {
			existing = p // several tool calls at once → one dialog
		}
	}
	if existing == nil {
		ap.ID = randHex(6)
		ap.CreatedAt = time.Now()
		ap.ExpiresAt = ap.CreatedAt.Add(ApprovalTimeout)
		ap.done = make(chan struct{})
		a.approvals = append(a.approvals, ap)
	} else {
		ap = existing
	}
	a.mu.Unlock()
	if existing == nil {
		a.shell.Attention()
		a.notifyAlways(a.T("智能体请求授权"), a.T("请在 FerryNest 中点击“允许”或“拒绝”。"))
	}
	timer := time.NewTimer(time.Until(ap.ExpiresAt))
	defer timer.Stop()
	select {
	case <-ap.done:
	case <-timer.C:
		a.finishApproval(ap, approvalResult{})
	case <-ctx.Done():
		return approvalResult{}, ctx.Err()
	}
	if !ap.result.OK {
		return ap.result, ErrDenied
	}
	return ap.result, nil
}

func (a *Agent) finishApproval(ap *Approval, r approvalResult) {
	ap.once.Do(func() {
		a.mu.Lock()
		ap.result = r
		out := a.approvals[:0]
		for _, p := range a.approvals {
			if p != ap {
				out = append(out, p)
			}
		}
		a.approvals = out
		a.mu.Unlock()
		close(ap.done)
	})
}

// ResolveApproval is called from the UI (never from the agent endpoint).
func (a *Agent) ResolveApproval(id string, approve, grantManage bool) error {
	return a.ResolveApprovalChoice(id, approve, grantManage, "", "")
}

// ResolveApprovalChoice answers an approval with the level and scope the user
// picked for a known agent ("" = what the agent asked for).
func (a *Agent) ResolveApprovalChoice(id string, approve, grantManage bool, level, scope string) error {
	a.mu.Lock()
	var ap *Approval
	for _, p := range a.approvals {
		if p.ID == id {
			ap = p
		}
	}
	a.mu.Unlock()
	if ap == nil {
		return uerr("该请求已过期")
	}
	if ap.Kind == "brake" { // approve: sync the deletions; deny: restore the files
		return a.resolveBrake(ap, approve)
	}
	res := approvalResult{OK: approve, GrantManage: grantManage, Level: ap.Level, Scope: ScopeAll}
	if approve && ap.AgentID != "" {
		a.mu.Lock()
		l, sc, err := a.applyAgentApprovalLocked(ap, grantManage, level, scope)
		if err == nil {
			a.save()
		}
		a.mu.Unlock()
		if err != nil {
			a.finishApproval(ap, approvalResult{})
			return err
		}
		res.Level, res.Scope = l, sc
	} else if approve {
		a.mu.Lock()
		switch {
		case ap.Kind == "permission":
			a.cfg.MCP = maxLevel(a.cfg.MCPLevel(), ap.Level)
		case ap.Kind == "join" && grantManage:
			a.cfg.MCP = MCPManage
		case ap.Kind == "join":
			a.cfg.MCP = maxLevel(a.cfg.MCPLevel(), MCPRead)
		}
		a.save()
		a.mu.Unlock()
	}
	a.finishApproval(ap, res)
	return nil
}

func maxLevel(a, b string) string {
	rank := map[string]int{MCPOff: 0, MCPRead: 1, MCPManage: 2}
	if rank[b] > rank[a] {
		return b
	}
	return a
}

// pendingApprovals is used by State (caller holds a.mu).
func (a *Agent) pendingApprovalsLocked() []Approval {
	out := []Approval{}
	for _, p := range a.approvals {
		out = append(out, Approval{ID: p.ID, Kind: p.Kind, Level: p.Level, Reason: p.Reason, HubURL: p.HubURL,
			HubName: p.HubName, Username: p.Username, AgentID: p.AgentID, AgentName: p.AgentName, SpaceID: p.SpaceID,
			SpaceName: p.SpaceName, Scopes: p.Scopes, Scope: p.Scope, Narrows: p.Narrows, CreatedAt: p.CreatedAt, ExpiresAt: p.ExpiresAt,
			FolderID: p.FolderID, Space: p.Space, Count: p.Count, Total: p.Total, Sample: p.Sample})
	}
	return out
}

// RequestPermission asks the user to raise the agent access level. reason
// describes, in the user's language, what the agent is trying to do.
func (a *Agent) RequestPermission(ctx context.Context, level, reason string) bool {
	_, err := a.requestApproval(ctx, &Approval{Kind: "permission", Level: level, Reason: reason})
	return err == nil
}

// AgentJoinResult is returned to the agent after pairing.
type AgentJoinResult struct {
	Connected     bool   `json:"connected"`
	AlreadyMember bool   `json:"alreadyConnected"`
	HubName       string `json:"hubName"`
	Account       string `json:"account"`
	AgentAccess   string `json:"agentAccess"`
	Message       string `json:"message"`
}

// AgentJoin lets an AI agent add this computer to an account with a
// connection link – after the user clicks "Allow".
func (a *Agent) AgentJoin(ctx context.Context, link string) (*AgentJoinResult, error) {
	return a.AgentJoinFor(ctx, link, AgentGrant{})
}

// agentLevel is the current level of the agent behind g.
func (a *Agent) agentLevel(g AgentGrant) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if c := a.clientLocked(g.ClientID); c != nil {
		return a.effLevelLocked(c)
	}
	return a.cfg.MCPLevel()
}

// AgentJoinFor is AgentJoin on behalf of a known agent: the access granted
// in the dialog goes to that agent.
func (a *Agent) AgentJoinFor(ctx context.Context, link string, g AgentGrant) (*AgentJoinResult, error) {
	l, err := hubclient.ParseLink(link)
	if err != nil {
		return nil, uerr("无法识别的连接链接")
	}
	if l.Kind != "join" {
		return nil, uerr("这不是“添加电脑”的连接链接。邀请链接需要创建账号，请让用户在 FerryNest 中打开它。")
	}
	a.mu.Lock()
	connected := a.cfg.LoggedIn() && !a.revoked
	cur := strings.TrimRight(a.cfg.HubURL, "/")
	a.mu.Unlock()
	if connected {
		if strings.EqualFold(cur, strings.TrimRight(l.Hub, "/")) {
			return &AgentJoinResult{Connected: true, AlreadyMember: true, HubName: a.cfg.HubName, Account: a.cfg.Username,
				AgentAccess: a.agentLevel(g), Message: "This computer is already connected to this server."}, nil
		}
		return nil, uerr("这台电脑已经连接到另一个服务器。如需更换，请让用户先在 FerryNest 中断开。")
	}
	hc := hubclient.NewPinned(l.Hub, "", l.Pin)
	info, err := hc.Info(ctx)
	if err != nil {
		return nil, uerr("无法连接到服务器 %s：%v", l.Hub, err)
	}
	var li struct {
		Username string `json:"username"`
	}
	if err := hc.Do(ctx, "GET", "/links/"+l.Code, nil, &li); err != nil {
		return nil, &UserError{Msg: err.Error()}
	}
	if _, err := a.requestApproval(ctx, &Approval{Kind: "join", HubURL: l.Hub, HubName: info.Name, Username: li.Username, AgentID: g.ClientID, AgentName: g.Name}); err != nil {
		if errors.Is(err, ErrDenied) {
			return nil, uerr("用户拒绝了把这台电脑加入该服务器，或没有在 2 分钟内确认。")
		}
		return nil, err
	}
	res, err := a.Connect(ctx, link)
	if err != nil {
		return nil, err
	}
	if !res.Done {
		return nil, uerr("连接未完成，请让用户在 FerryNest 中继续。")
	}
	a.SkipSetup() // the user approved: sync everything to the default folder like before
	return &AgentJoinResult{Connected: true, HubName: info.Name, Account: li.Username, AgentAccess: a.agentLevel(g),
		Message: "Connected. Existing spaces of this account appear here. If the account already has other computers, nothing syncs until the user confirms this one on one of them (FerryNest shows a dialog there); tell the user."}, nil
}
