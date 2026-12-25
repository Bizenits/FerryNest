package hub

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/devid"
)

// Agent devices: computers, containers and CI runners that join with a
// scoped link instead of a normal "add computer" link. They see and sync
// only the spaces chosen when the link was made, with a fixed mode, and are
// removed by the hub when their lifetime ends (same path as removing a
// device by hand: token deleted, peers drop trust, discovery and relay
// refuse it).

// AgentScope limits an agent device.
type AgentScope struct {
	LinkCode  string    `json:"linkCode,omitempty"`
	Label     string    `json:"label,omitempty"`
	Spaces    []string  `json:"spaces"` // space row ids
	Mode      string    `json:"mode"`   // receiveonly | sendreceive
	ExpiresAt time.Time `json:"expiresAt"`
}

func (sc *AgentScope) expired(now time.Time) bool { return sc != nil && !now.Before(sc.ExpiresAt) }

// allows reports whether the scope covers a space (nil scope = full device).
func (sc *AgentScope) allows(spaceID string) bool {
	if sc == nil {
		return true
	}
	for _, id := range sc.Spaces {
		if id == spaceID {
			return true
		}
	}
	return false
}

// AgentLink is a scoped connection link for agent devices.
type AgentLink struct {
	Code       string    `json:"code"`
	UserID     string    `json:"userId"`
	CreatedBy  string    `json:"createdBy,omitempty"` // device row id, empty = web
	Label      string    `json:"label,omitempty"`
	Spaces     []string  `json:"spaces"`
	Mode       string    `json:"mode"`
	TTLSeconds int64     `json:"ttlSeconds"` // lifetime of a device after it joins
	MaxUses    int       `json:"maxUses"`
	Uses       int       `json:"uses"`
	ExpiresAt  time.Time `json:"expiresAt"` // the link itself
	CreatedAt  time.Time `json:"createdAt"`
	// Grant confirms the computers that join with this link in advance;
	// links made on the web page have none (trust.go).
	Grant *AgentGrant `json:"grant,omitempty"`
}

const (
	agentTTLMin     = time.Hour
	agentTTLMax     = 30 * 24 * time.Hour
	agentTTLDefault = 24 * time.Hour
	agentMaxUses    = 100
)

func (l *AgentLink) usable(now time.Time) bool { return now.Before(l.ExpiresAt) && l.Uses < l.MaxUses }

// ParseTTL understands "90m", "12h", "7d", "1d12h" and plain seconds.
func ParseTTL(s string) (time.Duration, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 0, nil
	}
	if n, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.Duration(n) * time.Second, nil
	}
	var days time.Duration
	if i := strings.Index(s, "d"); i > 0 {
		n, err := strconv.Atoi(s[:i])
		if err != nil {
			return 0, err
		}
		days = time.Duration(n) * 24 * time.Hour
		s = s[i+1:]
	}
	if s == "" {
		return days, nil
	}
	d, err := time.ParseDuration(s)
	return days + d, err
}

func clampTTL(raw string, def time.Duration) (time.Duration, error) {
	d, err := ParseTTL(raw)
	if err != nil {
		return 0, httpErr(400, "有效期格式错误，例如 1h、12h、7d")
	}
	if d == 0 {
		d = def
	}
	if d < agentTTLMin || d > agentTTLMax {
		return 0, httpErr(400, "有效期需在 1 小时到 30 天之间")
	}
	return d, nil
}

func agentMode(m string) string {
	if m == ModeSendReceive {
		return m
	}
	return ModeReceiveOnly
}

// fleetRoutes registers agent link and lease endpoints.
func (s *Server) fleetRoutes(api func(string, func(http.ResponseWriter, *http.Request) (any, error)),
	authed func(string, func(http.ResponseWriter, *http.Request, *ctxAuth) (any, error))) {
	authed("POST /api/v1/agent-links", s.hNewAgentLink)
	authed("GET /api/v1/agent-links", s.hListAgentLinks)
	authed("DELETE /api/v1/agent-links/{code}", s.hDeleteAgentLink)
	authed("POST /api/v1/spaces/{id}/lease", s.hAcquireLease)
	authed("PATCH /api/v1/spaces/{id}/lease", s.hRenewLease)
	authed("DELETE /api/v1/spaces/{id}/lease", s.hReleaseLease)
	authed("POST /api/v1/spaces/{id}/lease/break", s.hBreakLease)
}

type agentLinkReq struct {
	Spaces  []string    `json:"spaces"` // space ids or names
	Mode    string      `json:"mode"`
	TTL     string      `json:"ttl"`     // device lifetime after joining, e.g. "24h", "7d"
	LinkTTL string      `json:"linkTtl"` // how long the link can be used (default: 24h, at most ttl… 30d)
	MaxUses int         `json:"maxUses"`
	Label   string      `json:"label"`
	Grant   *AgentGrant `json:"grant"` // signed by the computer that asks
	Cert    string      `json:"cert"`
}

// AgentLinkView is what the API returns for a link.
type AgentLinkView struct {
	Code       string    `json:"code"`
	URL        string    `json:"url"`
	Label      string    `json:"label,omitempty"`
	Spaces     []string  `json:"spaces"`
	SpaceNames []string  `json:"spaceNames"`
	Mode       string    `json:"mode"`
	TTLSeconds int64     `json:"ttlSeconds"`
	MaxUses    int       `json:"maxUses"`
	Uses       int       `json:"uses"`
	ExpiresAt  time.Time `json:"expiresAt"`
	Command    string    `json:"command"`
}

func (s *Server) agentLinkView(r *http.Request, d *data, l *AgentLink) AgentLinkView {
	v := AgentLinkView{Code: l.Code, URL: s.baseURL(r) + "/j/" + l.Code + s.linkSuffix(), Label: l.Label,
		Spaces: l.Spaces, SpaceNames: []string{}, Mode: l.Mode, TTLSeconds: l.TTLSeconds, MaxUses: l.MaxUses, Uses: l.Uses, ExpiresAt: l.ExpiresAt}
	for _, id := range l.Spaces {
		if sp := d.space(id); sp != nil {
			v.SpaceNames = append(v.SpaceNames, sp.Name)
		}
	}
	v.Command = "ferrynest join '" + v.URL + "'"
	return v
}

func (s *Server) hNewAgentLink(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var req agentLinkReq
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	ttl, err := clampTTL(req.TTL, agentTTLDefault)
	if err != nil {
		return nil, err
	}
	linkTTL, err := clampTTL(req.LinkTTL, 24*time.Hour)
	if err != nil {
		return nil, err
	}
	if req.MaxUses <= 0 {
		req.MaxUses = 1
	}
	if req.MaxUses > agentMaxUses {
		return nil, httpErr(400, "使用次数最多 100 次")
	}
	if len([]rune(req.Label)) > 40 {
		return nil, httpErr(400, "备注最多 40 个字符")
	}
	if len(req.Spaces) == 0 {
		return nil, httpErr(400, "请至少选择一个空间")
	}
	if err := s.checkGrant(req.Grant, a, req.Cert); err != nil {
		return nil, err
	}
	var out AgentLinkView
	err = s.Store.Write(func(d *data) ([]string, error) {
		now := time.Now()
		l := &AgentLink{Code: RandomCode(10), UserID: a.user.ID, Label: strings.TrimSpace(req.Label), Mode: agentMode(req.Mode),
			TTLSeconds: int64(ttl / time.Second), MaxUses: req.MaxUses, ExpiresAt: now.Add(linkTTL), CreatedAt: now, Grant: req.Grant}
		if a.device != nil {
			l.CreatedBy = a.device.ID
		}
		seen := map[string]bool{}
		for _, ref := range req.Spaces {
			var sp *Space
			for _, x := range d.Spaces {
				if x.UserID == a.user.ID && (x.ID == ref || x.FolderID == ref || strings.EqualFold(x.Name, strings.TrimSpace(ref))) {
					sp = x
				}
			}
			if sp == nil {
				return nil, httpErr(404, "空间不存在")
			}
			if !seen[sp.ID] {
				seen[sp.ID] = true
				l.Spaces = append(l.Spaces, sp.ID)
			}
		}
		keep := d.AgentLinks[:0]
		for _, x := range d.AgentLinks {
			if x.usable(now) {
				keep = append(keep, x)
			}
		}
		d.AgentLinks = append(keep, l)
		out = s.agentLinkView(r, d, l)
		return nil, nil
	})
	return out, err
}

func (s *Server) hListAgentLinks(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	out := []AgentLinkView{}
	s.Store.Read(func(d *data) {
		now := time.Now()
		for _, l := range d.AgentLinks {
			if l.UserID == a.user.ID && l.usable(now) {
				out = append(out, s.agentLinkView(r, d, l))
			}
		}
	})
	return map[string]any{"links": out}, nil
}

func (s *Server) hDeleteAgentLink(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	err := s.Store.Write(func(d *data) ([]string, error) {
		keep := d.AgentLinks[:0]
		found := false
		for _, l := range d.AgentLinks {
			if l.UserID == a.user.ID && strings.EqualFold(l.Code, r.PathValue("code")) {
				found = true
				continue
			}
			keep = append(keep, l)
		}
		d.AgentLinks = keep
		if !found {
			return nil, httpErr(404, "连接链接无效或已过期")
		}
		return nil, nil
	})
	return map[string]bool{"ok": true}, err
}

func findAgentLink(d *data, code string) *AgentLink {
	code = strings.TrimSpace(code)
	for _, l := range d.AgentLinks {
		if strings.EqualFold(l.Code, code) {
			return l
		}
	}
	return nil
}

// agentLinkInfo answers GET /links/{code} for agent links.
func (s *Server) agentLinkInfo(code string) map[string]any {
	var out map[string]any
	s.Store.Read(func(d *data) {
		l := findAgentLink(d, code)
		if l == nil || !l.usable(time.Now()) {
			return
		}
		u := d.user(l.UserID)
		if u == nil {
			return
		}
		names := []string{}
		for _, id := range l.Spaces {
			if sp := d.space(id); sp != nil {
				names = append(names, sp.Name)
			}
		}
		out = map[string]any{"valid": true, "username": u.Username, "hubName": d.Settings.HubName, "expiresAt": l.ExpiresAt,
			"agent": map[string]any{"spaces": names, "mode": l.Mode, "ttlSeconds": l.TTLSeconds, "label": l.Label}}
	})
	return out
}

// joinAgentLink signs a device in with an agent link (caller holds the
// write lock). ok is false when code is not an agent link.
func (s *Server) joinAgentLink(d *data, code string, info *DeviceInfo) (res *LoginResponse, bump []string, ok bool, err error) {
	l := findAgentLink(d, code)
	if l == nil {
		return nil, nil, false, nil
	}
	now := time.Now()
	if !l.usable(now) {
		return nil, nil, true, httpErr(400, "连接链接无效或已过期，请在已登录的设备上重新生成")
	}
	u := d.user(l.UserID)
	if u == nil {
		return nil, nil, true, httpErr(400, "账号不存在")
	}
	var spaces []*Space
	for _, id := range l.Spaces {
		if sp := d.space(id); sp != nil && sp.UserID == u.ID {
			spaces = append(spaces, sp)
		}
	}
	if len(spaces) == 0 {
		return nil, nil, true, httpErr(400, "这个链接的空间都已被删除")
	}
	stid := devid.Normalize(info.DeviceID)
	if stid == "" {
		return nil, nil, true, httpErr(400, "无效的设备标识")
	}
	if dv := d.deviceBySTID(stid); dv != nil {
		if dv.UserID == u.ID && dv.Agent == nil {
			return nil, nil, true, httpErr(409, "这台电脑已经作为完整设备连接到该账号，不能再作为智能体设备加入")
		}
		if dv.UserID != u.ID {
			if err := takeOver(info); err != nil {
				return nil, nil, true, err
			}
		}
		d.removeDevice(dv.ID) // re-join (new scope) or switched accounts
		bump = append(bump, dv.UserID)
	}
	name := strings.TrimSpace(info.Name)
	if name == "" {
		name = "agent"
	}
	scope := &AgentScope{LinkCode: l.Code, Label: l.Label, Mode: l.Mode, ExpiresAt: now.Add(time.Duration(l.TTLSeconds) * time.Second)}
	dv := &Device{ID: newID(), UserID: u.ID, DeviceID: stid, Name: uniqueDeviceName(d, u.ID, name),
		Platform: info.Platform, ClientVersion: info.Version, AutoJoin: true, CreatedAt: now, LastSeen: now, Agent: scope, Unconfirmed: true, Confirms: info.proven}
	d.Devices = append(d.Devices, dv)
	if l.Grant != nil && VerifyLinkSig(s.HubID.String(), stid, l.Grant.Key, info.LinkSig) {
		dv.Trust.Grant, dv.Trust.LinkSig, dv.Unconfirmed = l.Grant, info.LinkSig, false
	}
	dv.Unconfirmed = d.awaitsConfirm(dv)
	for _, sp := range spaces {
		scope.Spaces = append(scope.Spaces, sp.ID)
		sp.Members = append(sp.Members, &Member{DeviceID: dv.ID, Status: MemberInvited, Mode: l.Mode, UpdatedAt: now})
		sp.UpdatedAt = now
	}
	l.Uses++
	v := deviceView(dv, dv)
	res = &LoginResponse{User: userView(u), Device: &v, HubID: s.HubID.String(), Token: issue(d, u, dv)}
	return res, append(bump, u.ID), true, nil
}

// ---- enforcement ----

// agentAllowed lists what an agent device token may call.
var agentAllowed = map[string]bool{
	"GET /api/v1/me": true, "GET /api/v1/state": true, "POST /api/v1/heartbeat": true, "POST /api/v1/auth/logout": true,
	"POST /api/v1/trust":         true,
	"PATCH /api/v1/devices/{id}": true, "DELETE /api/v1/devices/{id}": true,
	"PUT /api/v1/spaces/{id}/members/{dev}": true, "DELETE /api/v1/spaces/{id}/members/{dev}": true,
	"POST /api/v1/spaces/{id}/lease": true, "PATCH /api/v1/spaces/{id}/lease": true, "DELETE /api/v1/spaces/{id}/lease": true,
}

// fleetGuard enforces agent device scopes on every authenticated request.
func (s *Server) fleetGuard(r *http.Request, pattern string, a *ctxAuth) error {
	var err error
	s.Store.Read(func(d *data) {
		// Nobody may put an agent device into a space outside its scope,
		// or give it more than its mode.
		if pattern == "PUT /api/v1/spaces/{id}/members/{dev}" {
			dev := r.PathValue("dev")
			if dev == "me" && a.device != nil {
				dev = a.device.ID
			}
			if tgt := d.device(dev); tgt != nil && tgt.Agent != nil {
				sp := d.space(r.PathValue("id"))
				if sp == nil || !tgt.Agent.allows(sp.ID) {
					err = httpErr(403, "智能体设备只能同步创建链接时选择的空间")
					return
				}
				if m := memberModeIn(r); m != "" && tgt.Agent.Mode == ModeReceiveOnly && m != ModeReceiveOnly {
					err = httpErr(403, "这个智能体设备只能“仅下载”")
					return
				}
			}
		}
		if a.device == nil {
			return
		}
		dv := d.device(a.device.ID)
		if dv == nil || dv.Agent == nil {
			return
		}
		if dv.Agent.expired(time.Now()) {
			err = httpErr(401, "设备已被移除")
			return
		}
		if !agentAllowed[pattern] {
			err = httpErr(403, "智能体设备不能执行此操作")
			return
		}
		if id := r.PathValue("dev"); id != "" && id != "me" && id != dv.ID {
			err = httpErr(403, "智能体设备不能执行此操作")
			return
		}
		if strings.HasPrefix(pattern, "PATCH /api/v1/devices/") || strings.HasPrefix(pattern, "DELETE /api/v1/devices/") {
			if id := r.PathValue("id"); id != "me" && id != dv.ID {
				err = httpErr(403, "智能体设备不能执行此操作")
			}
			return
		}
		if id := r.PathValue("id"); id != "" {
			if sp := d.space(id); sp == nil || !dv.Agent.allows(sp.ID) {
				err = httpErr(404, "空间不存在")
			}
		}
	})
	return err
}

// memberModeIn peeks at the "mode" of a member request without consuming
// the body for the handler.
func memberModeIn(r *http.Request) string {
	if r.Body == nil || r.ContentLength == 0 {
		return ""
	}
	b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	r.Body = io.NopCloser(bytes.NewReader(b))
	if err != nil {
		return ""
	}
	var req struct {
		Mode string `json:"mode"`
	}
	_ = json.Unmarshal(b, &req)
	return req.Mode
}

// scopeState hides everything outside an agent device's scope.
func scopeState(st *StateView, a *ctxAuth) {
	if a.device == nil || a.device.Agent == nil {
		return
	}
	sc := a.device.Agent
	keep := st.Spaces[:0]
	peers := map[string]bool{a.device.ID: true}
	for _, sp := range st.Spaces {
		if sc.allows(sp.ID) {
			keep = append(keep, sp)
			for _, m := range sp.Members {
				peers[m.DeviceID] = true
			}
		}
	}
	st.Spaces = keep
	devs := st.Devices[:0]
	for _, dv := range st.Devices {
		if peers[dv.ID] {
			devs = append(devs, dv)
		}
	}
	st.Devices = devs
}

// scopeDevices filters the heartbeat answer the same way (caller holds lock).
func scopeDevices(d *data, a *ctxAuth, devices []DeviceView) []DeviceView {
	if a.device == nil || a.device.Agent == nil {
		return devices
	}
	peers := map[string]bool{a.device.ID: true}
	for _, sp := range d.Spaces {
		if sp.UserID == a.user.ID && a.device.Agent.allows(sp.ID) {
			for _, m := range sp.Members {
				peers[m.DeviceID] = true
			}
		}
	}
	out := devices[:0]
	for _, dv := range devices {
		if peers[dv.ID] {
			out = append(out, dv)
		}
	}
	return out
}

// ---- expiry ----

// SweepFleet removes expired agent devices, expired leases and used-up
// agent links. It is cheap when there is nothing to do.
func (s *Server) SweepFleet(now time.Time) {
	work := false
	s.Store.Read(func(d *data) {
		for _, dv := range d.Devices {
			if dv.Agent.expired(now) {
				work = true
			}
		}
		for _, sp := range d.Spaces {
			if sp.Lease != nil && (!sp.Lease.Active(now) || d.device(sp.Lease.DeviceID) == nil) {
				work = true
			}
		}
		for _, l := range d.AgentLinks {
			if !l.usable(now) {
				work = true
			}
		}
	})
	if !work {
		return
	}
	var gone []string
	_ = s.Store.Write(func(d *data) ([]string, error) {
		bump := map[string]bool{}
		for _, dv := range append([]*Device(nil), d.Devices...) {
			if dv.Agent.expired(now) {
				gone = append(gone, dv.DeviceID)
				bump[dv.UserID] = true
				d.removeDevice(dv.ID)
			}
		}
		for _, sp := range d.Spaces {
			if sp.Lease != nil && (!sp.Lease.Active(now) || d.device(sp.Lease.DeviceID) == nil) {
				sp.Lease = nil
				bump[sp.UserID] = true
			}
		}
		keep := d.AgentLinks[:0]
		for _, l := range d.AgentLinks {
			if l.usable(now) {
				keep = append(keep, l)
			}
		}
		d.AgentLinks = keep
		var users []string
		for u := range bump {
			users = append(users, u)
		}
		return users, nil
	})
	for _, id := range gone {
		if s.Disco != nil {
			s.Disco.Forget(id)
		}
		if s.Relay != nil {
			s.Relay.Kick(id)
		}
	}
}

// FleetLoop runs SweepFleet until stop is closed.
func (s *Server) FleetLoop(stop <-chan struct{}) {
	t := time.NewTicker(15 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case now := <-t.C:
			s.SweepFleet(now)
		}
	}
}
