package agent

import (
	"cmp"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/hubclient"
)

// Fleet features: several computers' agents writing one space in turns.
//
//   - Write lease (hub): at most one device per space holds it; every other
//     device syncs that space receive-only until it is released or expires.
//   - Hold incoming (this computer only): during an agent turn the folder is
//     send-only, so local edits still go out but remote changes are not
//     applied under the agent's feet. Released at expiry and on restart.

type fleetState struct {
	holds   map[string]time.Time // folder ID → hold until
	timer   *time.Timer
	timerAt time.Time
}

func init() {
	// activity / approval texts of the fleet MCP tools (see agentactions.go)
	agentActions["acquire_lease"] = struct{ done, ask string }{"智能体取得了「%s」的写入租约：%s", "取得「%s」的写入租约：%s"}
	agentActions["release_lease"] = struct{ done, ask string }{"智能体释放了「%s」的写入租约", "释放「%s」的写入租约"}
	agentActions["hold_incoming"] = struct{ done, ask string }{"智能体暂缓接收「%s」的远程改动", "暂缓接收「%s」的远程改动"}
	agentActions["release_incoming"] = struct{ done, ask string }{"智能体恢复接收「%s」的远程改动", "恢复接收「%s」的远程改动"}
	agentActions["create_agent_link"] = struct{ done, ask string }{"智能体生成了智能体设备链接：%s", "生成智能体设备链接：%s"}
}

// MaxHold is the longest an agent may hold incoming changes.
const MaxHold = 60 * time.Minute

// effectiveFolderType is THE place that decides how a space is synced on
// this computer. Precedence, highest first:
//
//  1. Another device holds an active write lease ⇒ receiveonly (also when
//     this computer holds incoming changes: the lease holder's edits win,
//     and local edits must not go out while someone else has the lease).
//  2. This computer holds incoming changes ⇒ sendonly. A receive-only
//     member can never send, so there the folder is paused instead
//     (paused = true) and its type stays receiveonly.
//  3. Otherwise the membership mode chosen for this computer.
//
// The holder of the lease, and everyone once it expires, use rule 2 or 3.
func effectiveFolderType(memberMode string, lease *hub.Lease, myRowID string, holdUntil, now time.Time) (mode string, paused bool) {
	if memberMode == "" {
		memberMode = hub.ModeSendReceive
	}
	if lease.Active(now) && lease.DeviceID != myRowID {
		return hub.ModeReceiveOnly, false
	}
	if now.Before(holdUntil) {
		if memberMode == hub.ModeReceiveOnly {
			return hub.ModeReceiveOnly, true
		}
		return hub.ModeSendOnly, false
	}
	return memberMode, false
}

// effectiveMode applies effectiveFolderType to a space and arranges a
// reconcile when a lease or hold that affects it runs out.
func (a *Agent) effectiveMode(sp *hub.Space, memberMode, myRowID string) (string, bool) {
	now := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	hold := a.fleet.holds[sp.FolderID]
	mode, paused := effectiveFolderType(memberMode, sp.Lease, myRowID, hold, now)
	if sp.Lease.Active(now) && sp.Lease.DeviceID != myRowID {
		a.kickAtLocked(sp.Lease.ExpiresAt)
	}
	if now.Before(hold) {
		a.kickAtLocked(hold)
	} else if !hold.IsZero() {
		delete(a.fleet.holds, sp.FolderID)
	}
	return mode, paused
}

// kickAtLocked schedules a reconcile at t (the earliest pending one wins).
func (a *Agent) kickAtLocked(t time.Time) {
	t = t.Add(500 * time.Millisecond)
	if a.fleet.timer != nil && a.fleet.timerAt.After(time.Now()) && !a.fleet.timerAt.After(t) {
		return
	}
	if a.fleet.timer != nil {
		a.fleet.timer.Stop()
	}
	a.fleet.timerAt = t
	a.fleet.timer = time.AfterFunc(time.Until(t), a.Kick)
}

// ---- hold incoming ----

// spaceByRef finds a space by id, folder id or name.
func (a *Agent) spaceByRef(ref string) (*hub.Space, *hub.Member) {
	if sp, me := a.findSpace(ref); sp != nil {
		return sp, me
	}
	a.mu.Lock()
	var id string
	if a.hubState != nil {
		for _, x := range a.hubState.Spaces {
			if strings.EqualFold(x.Name, strings.TrimSpace(ref)) {
				id = x.ID
			}
		}
	}
	a.mu.Unlock()
	if id == "" {
		return nil, nil
	}
	return a.findSpace(id)
}

func (a *Agent) localSpace(ref string) (*hub.Space, error) {
	sp, me := a.spaceByRef(ref)
	if sp == nil {
		return nil, uerr("空间不存在")
	}
	if me == nil || a.LocalPath(sp.ID) == "" {
		return nil, uerr("空间未在本机同步")
	}
	return sp, nil
}

// HoldIncoming stops applying remote changes to a space on this computer
// for up to an hour (local edits still go out).
func (a *Agent) HoldIncoming(id string, minutes int) (time.Time, error) {
	if minutes <= 0 {
		minutes = 15
	}
	d := time.Duration(minutes) * time.Minute
	if d > MaxHold {
		return time.Time{}, uerr("最多暂缓 60 分钟")
	}
	sp, err := a.localSpace(id)
	if err != nil {
		return time.Time{}, err
	}
	until := time.Now().Add(d)
	a.mu.Lock()
	if a.fleet.holds == nil {
		a.fleet.holds = map[string]time.Time{}
	}
	a.fleet.holds[sp.FolderID] = until
	a.mu.Unlock()
	a.Kick()
	return until, nil
}

// ReleaseIncoming ends a hold early.
func (a *Agent) ReleaseIncoming(id string) error {
	sp, err := a.localSpace(id)
	if err != nil {
		return err
	}
	a.mu.Lock()
	delete(a.fleet.holds, sp.FolderID)
	a.mu.Unlock()
	a.Kick()
	return nil
}

// ---- write leases ----

type LeaseReq struct {
	Minutes int    `json:"minutes"`
	Reason  string `json:"reason"`
	Holder  string `json:"holder"`
}

// AcquireLease takes (or renews) the write lease of a space for this computer.
func (a *Agent) AcquireLease(ctx context.Context, id string, req LeaseReq) (*hub.Lease, error) {
	sp, err := a.localSpace(id)
	if err != nil {
		return nil, err
	}
	var l hub.Lease
	if err := a.hubDo(ctx, "POST", "/spaces/"+sp.ID+"/lease", req, &l); err != nil {
		if cur, _ := a.findSpace(sp.ID); cur != nil && cur.Lease.Active(time.Now()) {
			who := cur.Lease.DeviceName
			if cur.Lease.Holder != "" {
				who = cur.Lease.Holder + " @ " + who
			}
			return nil, uerr("「%s」的写入租约由 %s 持有，到 %s 为止", cur.Name, who, cur.Lease.ExpiresAt.Local().Format("2006-01-02 15:04:05"))
		}
		return nil, err
	}
	return &l, nil
}

// ReleaseLease gives up this computer's lease on a space.
func (a *Agent) ReleaseLease(ctx context.Context, id string) error {
	sp, _ := a.spaceByRef(id)
	if sp == nil {
		return uerr("空间不存在")
	}
	return a.hubDo(ctx, "DELETE", "/spaces/"+sp.ID+"/lease", nil, nil)
}

// BreakLease removes another computer's lease (the user only: the agent
// control endpoint does not allow it).
func (a *Agent) BreakLease(ctx context.Context, id string) error {
	sp, _ := a.spaceByRef(id)
	if sp == nil {
		return uerr("空间不存在")
	}
	return a.hubDo(ctx, "POST", "/spaces/"+sp.ID+"/lease/break", nil, nil)
}

// ---- agent device links ----

// AgentLinkReq describes a scoped link for an agent device.
type AgentLinkReq struct {
	Spaces  []string `json:"spaces"`
	Mode    string   `json:"mode"`
	TTL     string   `json:"ttl"`
	LinkTTL string   `json:"linkTtl,omitempty"`
	MaxUses int      `json:"maxUses"`
	Label   string   `json:"label"`
	// filled in by CreateAgentLink: confirms the new computers in advance
	Grant *hub.AgentGrant `json:"grant,omitempty"`
	Cert  string          `json:"cert,omitempty"`
}

// CreateAgentLink asks the hub for a scoped agent-device link.
func (a *Agent) CreateAgentLink(ctx context.Context, req AgentLinkReq) (*hub.AgentLinkView, error) {
	var ids, folders []string
	for _, ref := range req.Spaces {
		sp, _ := a.spaceByRef(ref)
		if sp == nil {
			return nil, uerr("空间不存在")
		}
		ids, folders = append(ids, sp.ID), append(folders, sp.FolderID)
	}
	req.Spaces = ids
	// The grant lasts as long as a device can live that joins at the last
	// moment. Wrong lifetimes are refused by the hub.
	ttl, _ := hub.ParseTTL(cmp.Or(req.TTL, "24h"))
	linkTTL, _ := hub.ParseTTL(cmp.Or(req.LinkTTL, "24h"))
	g, cert, linkKey, err := a.newAgentGrant(folders, time.Now().Add(ttl+linkTTL+time.Hour))
	if err != nil {
		return nil, uerr("无法读取这台电脑的设备密钥：%v", err)
	}
	req.Grant, req.Cert = g, cert
	var v hub.AgentLinkView
	if err := a.hubDo(ctx, "POST", "/agent-links", req, &v); err != nil {
		return nil, err
	}
	// After "#": the key is for the new computer; the hub never sees it.
	v.URL += "#k=" + linkKey
	v.Command = "ferrynest join '" + v.URL + "'"
	return &v, nil
}

// ---- unattended join (CLI, containers, CI) ----

// JoinOptions are the operator's choices for `ferrynest join`.
type JoinOptions struct {
	Root             string // where spaces go (default: the sync root)
	Name             string // device name
	AllowFullAccount bool   // accept a normal "add computer" link
	MCP              string // agent access level to set: read | manage ("" = unchanged)
	Wait             time.Duration
}

type JoinedSpace struct {
	Name string `json:"name"`
	Path string `json:"path"`
	Mode string `json:"mode"`
}

// JoinSummary is what `ferrynest join` prints.
type JoinSummary struct {
	HubURL        string          `json:"hubUrl"`
	HubName       string          `json:"hubName"`
	Account       string          `json:"account"`
	Device        string          `json:"device"`
	AlreadyJoined bool            `json:"alreadyJoined"`
	Agent         *hub.AgentScope `json:"agent,omitempty"`
	Spaces        []JoinedSpace   `json:"spaces"`
	PendingSpaces []string        `json:"pendingSpaces,omitempty"`
	// Unconfirmed: nothing syncs until the user confirms this computer on
	// one that is already connected.
	Unconfirmed bool   `json:"unconfirmed,omitempty"`
	Fingerprint string `json:"fingerprint"`
}

// ErrFullAccountLink is returned for normal links without AllowFullAccount.
var ErrFullAccountLink = errors.New("full account link")

// UnattendedJoin connects this computer with a link without any dialog:
// running the command is the operator's explicit action. Normal "add
// computer" links give access to the whole account and are refused unless
// opts.AllowFullAccount is set.
func (a *Agent) UnattendedJoin(ctx context.Context, link string, opts JoinOptions) (*JoinSummary, error) {
	l, err := hubclient.ParseLink(link)
	if err != nil {
		return nil, &UserError{Msg: err.Error()}
	}
	if l.Kind != "join" {
		return nil, uerr("这不是“添加电脑”的连接链接。邀请链接需要创建账号，请让用户在 FerryNest 中打开它。")
	}
	switch opts.MCP {
	case "", MCPOff, MCPRead, MCPManage:
	default:
		return nil, uerr("无效的智能体权限：%s", opts.MCP)
	}
	a.mu.Lock()
	connected := a.cfg.LoggedIn() && !a.revoked
	cur := strings.TrimRight(a.cfg.HubURL, "/")
	a.mu.Unlock()
	already := false
	if connected {
		if !strings.EqualFold(cur, strings.TrimRight(l.Hub, "/")) {
			return nil, uerr("这台电脑已经连接到另一个服务器。如需更换，请让用户先在 FerryNest 中断开。")
		}
		already = true // restarted container: the link may be used up, keep the existing device
		if err := a.applyJoinOptions(opts); err != nil {
			return nil, err
		}
	} else {
		hc := hubclient.NewPinned(l.Hub, "", l.Pin)
		var li struct {
			Agent map[string]any `json:"agent"`
		}
		if err := hc.Do(ctx, "GET", "/links/"+l.Code, nil, &li); err != nil {
			return nil, &UserError{Msg: err.Error()}
		}
		if li.Agent == nil && !opts.AllowFullAccount {
			return nil, ErrFullAccountLink
		}
		if err := a.applyJoinOptions(opts); err != nil {
			return nil, err
		}
		res, err := a.Connect(ctx, link)
		if err != nil {
			return nil, err
		}
		if !res.Done {
			return nil, uerr("连接未完成，请让用户在 FerryNest 中继续。")
		}
		a.SkipSetup() // the operator asked for it: everything offered syncs to the root folder
	}
	return a.joinSummary(ctx, already, opts.Wait), nil
}

func (a *Agent) applyJoinOptions(opts JoinOptions) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if opts.Root != "" {
		root, err := filepath.Abs(opts.Root)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(root, 0o755); err != nil {
			return uerr("无法创建文件夹 %s：%v", root, err)
		}
		a.cfg.SyncRoot = root
	}
	if n := strings.TrimSpace(opts.Name); n != "" {
		a.cfg.DeviceName = n
	}
	if opts.MCP != "" {
		a.cfg.MCP = opts.MCP // the operator's choice: nobody is there to click "Allow" in a container
	}
	a.save()
	return nil
}

// joinSummary waits (up to wait) until every space offered to this computer
// has a local folder, then describes the result.
func (a *Agent) joinSummary(ctx context.Context, already bool, wait time.Duration) *JoinSummary {
	if wait <= 0 {
		wait = 90 * time.Second
	}
	deadline := time.Now().Add(wait)
	for {
		s := a.describeJoin(already)
		if len(s.PendingSpaces) == 0 && s.Device != "" || time.Now().After(deadline) {
			return s
		}
		select {
		case <-ctx.Done():
			return s
		case <-time.After(500 * time.Millisecond):
		}
	}
}

func (a *Agent) describeJoin(already bool) *JoinSummary {
	a.mu.Lock()
	defer a.mu.Unlock()
	s := &JoinSummary{HubURL: a.cfg.HubURL, HubName: a.cfg.HubName, Account: a.cfg.Username, AlreadyJoined: already, Spaces: []JoinedSpace{}}
	st := a.hubState
	if st == nil || st.Me == nil {
		s.PendingSpaces = []string{"…"}
		return s
	}
	s.Device, s.Agent = st.Me.Name, st.Me.Agent
	s.Unconfirmed, s.Fingerprint = st.Me.Unconfirmed, Fingerprint(st.Me.DeviceID)
	for _, sp := range st.Spaces {
		for _, m := range sp.Members {
			if m.DeviceID != st.Me.ID {
				continue
			}
			if ls := a.cfg.Spaces[sp.FolderID]; ls != nil {
				s.Spaces = append(s.Spaces, JoinedSpace{Name: sp.Name, Path: ls.Path, Mode: m.Mode})
			} else {
				s.PendingSpaces = append(s.PendingSpaces, sp.Name)
			}
		}
	}
	return s
}

// SpaceFleet is the lease / hold part of a space in the UI state.
type SpaceFleet struct {
	Lease         *hub.Lease `json:"lease,omitempty"`
	LeaseMine     bool       `json:"leaseMine"`
	HoldUntil     *time.Time `json:"holdUntil,omitempty"`
	EffectiveMode string     `json:"effectiveMode,omitempty"` // folder type actually used here
	HeldPaused    bool       `json:"heldPaused,omitempty"`    // receive-only member holding: paused
}

// fleetStateLocked fills lease, hold and agent fields of the UI state.
func (a *Agent) fleetStateLocked(s *AppState) {
	st := a.hubState
	if st == nil || !s.Connected {
		return
	}
	now := time.Now()
	myRow := ""
	if st.Me != nil {
		myRow = st.Me.ID
		s.Me.Agent = st.Me.Agent
	}
	byID := map[string]*hub.Space{}
	for _, sp := range st.Spaces {
		byID[sp.ID] = sp
	}
	for i := range s.Spaces {
		v := &s.Spaces[i]
		sp := byID[v.ID]
		if sp == nil {
			continue
		}
		if sp.Lease.Active(now) {
			v.Fleet.Lease = sp.Lease
			v.Fleet.LeaseMine = sp.Lease.DeviceID == myRow
		}
		hold := a.fleet.holds[v.FolderID]
		if now.Before(hold) {
			h := hold
			v.Fleet.HoldUntil = &h
		}
		if v.Membership != "none" && v.LocalPath != "" {
			v.Fleet.EffectiveMode, v.Fleet.HeldPaused = effectiveFolderType(v.Mode, sp.Lease, myRow, hold, now)
		}
	}
	agents := map[string]*hub.AgentScope{}
	for _, d := range st.Devices {
		if d.Agent != nil {
			agents[d.ID] = d.Agent
		}
	}
	for i := range s.Devices {
		s.Devices[i].Agent = agents[s.Devices[i].ID]
	}
}
