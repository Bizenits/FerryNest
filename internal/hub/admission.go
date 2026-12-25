package hub

import (
	"errors"
	"net/http"
	"time"

	"golang.org/x/crypto/bcrypt"
)

// Device admission: with Settings.RequireApproval on, a new computer of a
// non-admin user is created as pending. It gets no spaces, no discovery,
// relay or STUN service and no peers until an admin approves it; the
// client shows "等待管理员批准" (StateView.Pending).

// needsApproval reports whether a new device of u must wait for an admin.
func needsApproval(d *data, u *User) bool {
	return d.Settings.RequireApproval && !u.IsAdmin
}

// pendingAllowed lists the API routes a pending computer may call.
func pendingAllowed(pattern string) bool {
	switch pattern {
	case "GET /api/v1/state", "POST /api/v1/heartbeat", "GET /api/v1/me", "POST /api/v1/auth/logout":
		return true
	}
	return false
}

// pendingState is what a pending computer sees: only itself.
func pendingState(s *Server, d *data, a *ctxAuth) *StateView {
	me := deviceView(a.device, a.device)
	return &StateView{Rev: d.UserRev[a.user.ID], HubName: d.Settings.HubName, HubID: s.HubID.String(),
		User: userView(a.user), Me: &me, Devices: []DeviceView{me}, Spaces: []*Space{},
		Network: NetworkView{Discovery: []string{}, Relays: []string{}, Stun: []string{}}, Pending: true}
}

func (s *Server) passwordLoginDisabled() bool {
	off := false
	s.Store.Read(func(d *data) { off = d.Settings.DisablePasswordLogin })
	return off && s.Cfg.OIDC.Enabled()
}

// ---- admin API ----

type pendingDeviceView struct {
	ID        string    `json:"id"`
	Name      string    `json:"name"`
	Platform  string    `json:"platform"`
	Username  string    `json:"username"`
	CreatedAt time.Time `json:"createdAt"`
	LastSeen  time.Time `json:"lastSeen"`
	Online    bool      `json:"online"`
}

func (s *Server) hAdminPending(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	out := []pendingDeviceView{}
	s.Store.Read(func(d *data) {
		for _, dv := range d.Devices {
			if !dv.Pending {
				continue
			}
			v := pendingDeviceView{ID: dv.ID, Name: dv.Name, Platform: dv.Platform, CreatedAt: dv.CreatedAt,
				LastSeen: dv.LastSeen, Online: time.Since(dv.LastSeen) < onlineWindow}
			if u := d.user(dv.UserID); u != nil {
				v.Username = u.Username
			}
			out = append(out, v)
		}
	})
	return map[string]any{"devices": out}, nil
}

func (s *Server) hAdminApprove(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	err := s.Store.Write(func(d *data) ([]string, error) {
		dv := d.device(r.PathValue("id"))
		if dv == nil || !dv.Pending {
			return nil, httpErr(404, "设备不存在")
		}
		dv.Pending = false
		// like registerDevice: the new computer is offered every space
		for _, sp := range d.Spaces {
			if sp.UserID == dv.UserID && sp.member(dv.ID) == nil {
				sp.Members = append(sp.Members, &Member{DeviceID: dv.ID, Status: MemberInvited, Mode: ModeSendReceive, UpdatedAt: time.Now()})
			}
		}
		return []string{dv.UserID}, nil
	})
	return map[string]bool{"ok": true}, err
}

func (s *Server) hAdminReject(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var stid string
	err := s.Store.Write(func(d *data) ([]string, error) {
		dv := d.device(r.PathValue("id"))
		if dv == nil || !dv.Pending {
			return nil, httpErr(404, "设备不存在")
		}
		stid = dv.DeviceID
		d.removeDevice(dv.ID)
		return []string{dv.UserID}, nil
	})
	if err == nil {
		s.Disco.Forget(stid)
		s.Relay.Kick(stid)
	}
	return map[string]bool{"ok": true}, err
}

func (s *Server) accessView(d *data) map[string]any {
	return map[string]any{
		"requireApproval":      d.Settings.RequireApproval,
		"disablePasswordLogin": d.Settings.DisablePasswordLogin,
		"ssoConfigured":        s.Cfg.OIDC.Enabled(),
		"ssoIssuer":            s.Cfg.OIDC.Issuer,
	}
}

func (s *Server) hAdminAccess(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var out map[string]any
	s.Store.Read(func(d *data) { out = s.accessView(d) })
	return out, nil
}

func (s *Server) hAdminSetAccess(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var req struct {
		RequireApproval      *bool `json:"requireApproval"`
		DisablePasswordLogin *bool `json:"disablePasswordLogin"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	var out map[string]any
	err := s.Store.Write(func(d *data) ([]string, error) {
		if req.DisablePasswordLogin != nil && *req.DisablePasswordLogin {
			if !s.Cfg.OIDC.Enabled() {
				return nil, httpErr(400, "请先配置单位账号登录（SSO）")
			}
			if u := d.user(a.user.ID); u == nil || u.OIDCSub == "" {
				// otherwise the admin would lock themselves out of the web page
				return nil, httpErr(400, "请先用单位账号登录一次，再关闭密码登录")
			}
		}
		if req.RequireApproval != nil {
			d.Settings.RequireApproval = *req.RequireApproval
		}
		if req.DisablePasswordLogin != nil {
			d.Settings.DisablePasswordLogin = *req.DisablePasswordLogin
		}
		out = s.accessView(d)
		return nil, nil
	})
	return out, err
}

// ---- recovery (command line of ferrynest-hub) ----

// EnablePasswordLogin turns password login back on. It is the documented
// way out when SSO is broken and password login was disabled.
func EnablePasswordLogin(st *Store) error {
	return st.Write(func(d *data) ([]string, error) {
		d.Settings.DisablePasswordLogin = false
		return nil, nil
	})
}

// ResetPassword sets a new password for an existing user and returns it.
// Used from the command line to recover an admin account. Web sessions,
// connection links and pairing codes of the user stop working.
func ResetPassword(st *Store, username string) (string, error) {
	pw := RandomString(16)
	hash, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		return "", err
	}
	err = st.Write(func(d *data) ([]string, error) {
		u := d.userByName(username)
		if u == nil {
			return nil, errors.New("no such user: " + username)
		}
		u.PasswordHash = string(hash)
		dropSessions(d, u.ID, "")
		return nil, nil
	})
	return pw, err
}
