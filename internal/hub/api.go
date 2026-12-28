package hub

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/Bizenits/FerryNest/internal/devid"
	"github.com/Bizenits/FerryNest/internal/i18n"
	"github.com/Bizenits/FerryNest/internal/netpath"
)

// Version is set by the build.
var Version = "1.0.0"

// Config is the runtime configuration of the hub.
type Config struct {
	PublicHost   string // host name/IP clients use; default: derived from request Host
	PublicURL    string // e.g. https://sync.example.com ; default derived from request
	WebPort      int    // what the web/API listens on (443 with automatic HTTPS)
	DiscoPort    int
	RelayPort    int
	StunPort     int
	DownloadsDir string
	DownloadBase string     // fallback URL for client downloads
	LAN          bool       // embedded hub running inside a desktop client
	OIDC         OIDCConfig // enterprise SSO for web logins (oidc.go)
	SetupCode    string     // needed to create the first account (security.go)
}

// Server wires store + protocols + HTTP API.
type Server struct {
	Cfg       Config
	Store     *Store
	HubID     devid.ID
	Disco     *Discovery
	Relay     *Relay
	Stun      *STUN
	publicIPs ipCache
	ext       agentExt   // tokens, OAuth, SSO, MCP (agentstore.go)
	guard     guardState // guessing limits, device proofs (security.go)
}

type ctxAuth struct {
	user   *User
	device *Device // nil for web sessions
}

// ---- views ----

type UserView struct {
	ID       string `json:"id"`
	Username string `json:"username"`
	IsAdmin  bool   `json:"isAdmin"`
}

type DeviceView struct {
	ID            string       `json:"id"`
	DeviceID      string       `json:"deviceId"`
	Name          string       `json:"name"`
	Platform      string       `json:"platform"`
	ClientVersion string       `json:"clientVersion"`
	Online        bool         `json:"online"`
	LastSeen      time.Time    `json:"lastSeen"`
	AutoJoin      bool         `json:"autoJoin"`
	IsMe          bool         `json:"isMe"`
	Status        DeviceStatus `json:"status"`
	Agent         *AgentScope  `json:"agent,omitempty"`
	Pending       bool         `json:"pending,omitempty"` // waiting for admin approval
	// Unconfirmed: the user still has to confirm it on another computer.
	Unconfirmed bool       `json:"unconfirmed,omitempty"`
	Trust       *TrustInfo `json:"trust,omitempty"` // only in the state sent to computers
}

type NetworkView struct {
	Discovery   []string `json:"discovery"`
	Relays      []string `json:"relays"`
	Stun        []string `json:"stun"`
	AllowPublic bool     `json:"allowPublic"`
}

type StateView struct {
	Rev     uint64       `json:"rev"`
	HubName string       `json:"hubName"`
	HubID   string       `json:"hubId"`
	User    UserView     `json:"user"`
	Me      *DeviceView  `json:"me,omitempty"`
	Devices []DeviceView `json:"devices"`
	Spaces  []*Space     `json:"spaces"`
	Network NetworkView  `json:"network"`
	Pending bool         `json:"pending,omitempty"` // this computer waits for admin approval
	Trust   bool         `json:"trust,omitempty"`   // the hub relays confirmations (trust.go)
}

type DeviceInfo struct {
	DeviceID string `json:"deviceId"`
	Name     string `json:"name"`
	Platform string `json:"platform"`
	Version  string `json:"version"`
	// Proof that the computer owns DeviceID (security.go); absent from
	// clients before 1.4.
	Proof  *DeviceProof `json:"proof,omitempty"`
	proven bool
	// LinkSig: device ID signed with the key of an agent link (trust.go).
	LinkSig string `json:"linkSig,omitempty"`
}

type LoginResponse struct {
	Token  string      `json:"token"`
	User   UserView    `json:"user"`
	Device *DeviceView `json:"device,omitempty"`
	HubID  string      `json:"hubId"`
}

const onlineWindow = 75 * time.Second

func userView(u *User) UserView { return UserView{ID: u.ID, Username: u.Username, IsAdmin: u.IsAdmin} }

func deviceView(dv *Device, me *Device) DeviceView {
	return DeviceView{
		ID: dv.ID, DeviceID: dv.DeviceID, Name: dv.Name, Platform: dv.Platform,
		ClientVersion: dv.ClientVersion, Online: time.Since(dv.LastSeen) < onlineWindow,
		LastSeen: dv.LastSeen, AutoJoin: dv.AutoJoin, IsMe: me != nil && dv.ID == me.ID, Status: dv.Status, Agent: dv.Agent,
		Pending: dv.Pending,
	}
}

// stateDevice is deviceView with the trust part, which computers need to
// decide for themselves whom to sync with.
func stateDevice(d *data, dv, me *Device) DeviceView {
	v := deviceView(dv, me)
	v.Unconfirmed = d.awaitsConfirm(dv)
	if me != nil {
		t := dv.Trust
		v.Trust = &t
	}
	return v
}

// ---- routing ----

func (s *Server) Handler(web http.Handler) http.Handler {
	mux := http.NewServeMux()
	api := func(pattern string, h func(w http.ResponseWriter, r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			s.rememberHost(r)
			v, err := h(w, r)
			writeJSON(w, v, localize(r, err))
		})
	}
	authed := func(pattern string, h func(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error)) {
		api(pattern, func(w http.ResponseWriter, r *http.Request) (any, error) {
			a := s.auth(r)
			if a == nil {
				return nil, httpErr(401, "请先登录")
			}
			if a.device != nil && a.device.Pending && !pendingAllowed(pattern) {
				return nil, httpErr(403, "等待管理员批准")
			}
			if err := s.fleetGuard(r, pattern, a); err != nil {
				return nil, err
			}
			return h(w, r, a)
		})
	}
	admin := func(pattern string, h func(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error)) {
		authed(pattern, func(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
			if !a.user.IsAdmin {
				return nil, httpErr(403, "需要管理员权限")
			}
			return h(w, r, a)
		})
	}

	api("GET /api/v1/hub/info", s.hInfo)
	api("GET /api/v1/auth/challenge", s.hChallenge)
	api("POST /api/v1/setup", s.hSetup)
	api("POST /api/v1/auth/register", s.hRegister)
	api("POST /api/v1/auth/login", s.hLogin)
	api("POST /api/v1/join", s.hJoin)
	api("GET /api/v1/invites/{code}", s.hInviteInfo)
	api("GET /api/v1/links/{code}", s.hLinkInfo)
	api("GET /api/v1/downloads", s.hDownloads)
	api("POST /api/v1/pair/start", s.hPairStart)
	api("POST /api/v1/pair/finish", s.hPairFinish)
	authed("POST /api/v1/pair/codes", s.hNewPairCode)
	authed("GET /api/v1/pair/codes/{code}", s.hPairCodeStatus)
	authed("POST /api/v1/auth/logout", s.hLogout)
	authed("GET /api/v1/me", s.hMe)
	authed("POST /api/v1/links", s.hNewLink)
	authed("GET /api/v1/state", s.hState)
	authed("POST /api/v1/heartbeat", s.hHeartbeat)
	authed("POST /api/v1/trust", s.hTrust)
	authed("POST /api/v1/spaces", s.hCreateSpace)
	authed("PATCH /api/v1/spaces/{id}", s.hUpdateSpace)
	authed("DELETE /api/v1/spaces/{id}", s.hDeleteSpace)
	authed("PUT /api/v1/spaces/{id}/members/{dev}", s.hPutMember)
	authed("DELETE /api/v1/spaces/{id}/members/{dev}", s.hDeleteMember)
	authed("PATCH /api/v1/devices/{id}", s.hUpdateDevice)
	authed("DELETE /api/v1/devices/{id}", s.hDeleteDevice)
	authed("POST /api/v1/account/password", s.hChangePassword)
	admin("GET /api/v1/admin/overview", s.hAdminOverview)
	admin("POST /api/v1/admin/invites", s.hAdminInvite)
	admin("PATCH /api/v1/admin/settings", s.hAdminSettings)
	admin("DELETE /api/v1/admin/users/{id}", s.hAdminDeleteUser)
	s.fleetRoutes(api, authed)
	s.agentRoutes(mux, api, authed, admin) // tokens, /mcp, OAuth, SSO, admission

	mux.HandleFunc("GET /download/{os}", s.hDownload)
	mux.Handle("/", web)
	return securityHeaders(mux)
}

func securityHeaders(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		h.ServeHTTP(w, r)
	})
}

// ---- auth ----

func (s *Server) auth(r *http.Request) *ctxAuth {
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if tok == "" {
		if c, err := r.Cookie("os_session"); err == nil {
			tok = c.Value
		}
	}
	if tok == "" {
		return nil
	}
	h := hashToken(tok)
	var a *ctxAuth
	s.Store.Read(func(d *data) {
		t := d.tokenByHash(h)
		if t == nil || (!t.ExpiresAt.IsZero() && time.Now().After(t.ExpiresAt)) {
			return
		}
		u := d.user(t.UserID)
		if u == nil {
			return
		}
		a = &ctxAuth{user: u}
		if t.DeviceID != "" {
			a.device = d.device(t.DeviceID)
			if a.device == nil {
				a = nil
			}
		}
	})
	return a
}

// issue creates a token (device token if dev != nil, else 30-day web session).
func issue(d *data, u *User, dev *Device) string {
	tok := RandomString(40)
	t := &Token{Hash: hashToken(tok), UserID: u.ID, CreatedAt: time.Now()}
	if dev != nil {
		t.DeviceID = dev.ID
	} else {
		t.ExpiresAt = time.Now().Add(30 * 24 * time.Hour)
	}
	d.Tokens = append(d.Tokens, t)
	return tok
}

// registerDevice creates or re-binds the device row for info under user u.
func registerDevice(d *data, u *User, info *DeviceInfo) (*Device, error) {
	id := devid.Normalize(info.DeviceID)
	if id == "" {
		return nil, httpErr(400, "无效的设备标识")
	}
	name := strings.TrimSpace(info.Name)
	if name == "" {
		name = "我的电脑"
	}
	if dv := d.deviceBySTID(id); dv != nil {
		if dv.UserID == u.ID {
			dv.Name, dv.Platform, dv.ClientVersion = name, info.Platform, info.Version
			dv.LastSeen = time.Now()
			return dv, nil
		}
		if err := takeOver(info); err != nil {
			return nil, err
		}
		d.removeDevice(dv.ID) // computer switched accounts
	}
	dv := &Device{ID: newID(), UserID: u.ID, DeviceID: id, Name: uniqueDeviceName(d, u.ID, name),
		Platform: info.Platform, ClientVersion: info.Version, AutoJoin: true,
		CreatedAt: time.Now(), LastSeen: time.Now(), Unconfirmed: true, Confirms: info.proven}
	d.Devices = append(d.Devices, dv)
	dv.Unconfirmed = d.awaitsConfirm(dv)
	if dv.Pending = needsApproval(d, u); dv.Pending {
		return dv, nil // spaces are offered once an admin approves it
	}
	// A new computer sees all existing spaces as invitations so it starts
	// syncing everything automatically – like signing into a cloud drive.
	for _, sp := range d.Spaces {
		if sp.UserID == u.ID {
			sp.Members = append(sp.Members, &Member{DeviceID: dv.ID, Status: MemberInvited, Mode: ModeSendReceive, UpdatedAt: time.Now()})
		}
	}
	return dv, nil
}

func uniqueDeviceName(d *data, userID, name string) string {
	taken := map[string]bool{}
	for _, dv := range d.Devices {
		if dv.UserID == userID {
			taken[dv.Name] = true
		}
	}
	if !taken[name] {
		return name
	}
	for i := 2; ; i++ {
		n := fmt.Sprintf("%s (%d)", name, i)
		if !taken[n] {
			return n
		}
	}
}

func (s *Server) loginResult(d *data, u *User, info *DeviceInfo) (*LoginResponse, error) {
	res := &LoginResponse{User: userView(u), HubID: s.HubID.String()}
	var dev *Device
	if info != nil && info.DeviceID != "" {
		var err error
		if dev, err = registerDevice(d, u, info); err != nil {
			return nil, err
		}
		v := deviceView(dev, dev)
		res.Device = &v
	}
	res.Token = issue(d, u, dev)
	return res, nil
}

// ---- handlers: public ----

func (s *Server) hInfo(w http.ResponseWriter, r *http.Request) (any, error) {
	var out map[string]any
	s.Store.Read(func(d *data) {
		out = map[string]any{
			"product": "opensync-hub", // wire value kept: clients before v1.3 only accept this name
			"name":    d.Settings.HubName, "version": Version, "lan": s.Cfg.LAN,
			"needsSetup": len(d.Users) == 0, "registration": d.Settings.Registration,
			"hubId": s.HubID.String(), "setupCode": len(d.Users) == 0 && s.Cfg.SetupCode != "",
		}
	})
	return out, nil
}

type credentials struct {
	Username string      `json:"username"`
	Password string      `json:"password"`
	Invite   string      `json:"invite"`
	Code     string      `json:"code"` // setup code
	Device   *DeviceInfo `json:"device"`
}

func validCreds(c *credentials) error {
	c.Username = strings.TrimSpace(c.Username)
	if len([]rune(c.Username)) < 2 || len([]rune(c.Username)) > 32 || strings.ContainsAny(c.Username, " /\\:@") {
		return httpErr(400, "用户名需为 2-32 个字符，且不能包含空格或 / \\ : @")
	}
	return validPassword(c.Password)
}

func (s *Server) hSetup(w http.ResponseWriter, r *http.Request) (any, error) {
	var c credentials
	if err := readJSON(r, &c); err != nil {
		return nil, err
	}
	if !s.Store.NeedsSetup() {
		return nil, httpErr(409, "该服务器已完成初始化")
	}
	if err := s.checkSetup(r, c.Code); err != nil {
		return nil, err
	}
	if err := validCreds(&c); err != nil {
		return nil, err
	}
	if err := s.checkProof(c.Device); err != nil {
		return nil, err
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte(c.Password), bcrypt.DefaultCost)
	var res *LoginResponse
	err := s.Store.Write(func(d *data) ([]string, error) {
		if len(d.Users) > 0 {
			return nil, httpErr(409, "该服务器已完成初始化")
		}
		u := &User{ID: newID(), Username: c.Username, PasswordHash: string(hash), IsAdmin: true, CreatedAt: time.Now()}
		d.Users = append(d.Users, u)
		var err error
		res, err = s.loginResult(d, u, c.Device)
		return []string{u.ID}, err
	})
	if err == nil {
		s.setupDone()
	}
	setSessionCookie(w, r, res, err)
	return res, err
}

func (s *Server) hRegister(w http.ResponseWriter, r *http.Request) (any, error) {
	var c credentials
	if err := readJSON(r, &c); err != nil {
		return nil, err
	}
	if err := validCreds(&c); err != nil {
		return nil, err
	}
	if s.passwordLoginDisabled() {
		return nil, httpErr(403, "该服务器只允许用单位账号登录")
	}
	if err := s.checkProof(c.Device); err != nil {
		return nil, err
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte(c.Password), bcrypt.DefaultCost)
	var res *LoginResponse
	err := s.Store.Write(func(d *data) ([]string, error) {
		var inv *Invite
		if c.Invite != "" {
			for _, i := range d.Invites {
				if strings.EqualFold(i.Code, c.Invite) && i.UsedBy == "" && time.Now().Before(i.ExpiresAt) {
					inv = i
				}
			}
			if inv == nil {
				return nil, httpErr(400, "邀请链接无效或已过期")
			}
		}
		if len(d.Users) == 0 {
			return nil, httpErr(409, "服务器尚未初始化")
		}
		if inv == nil && d.Settings.Registration != RegOpen {
			return nil, httpErr(403, "该服务器需要邀请才能注册，请向管理员索取邀请链接")
		}
		if d.userByName(c.Username) != nil {
			return nil, httpErr(409, "用户名已被占用")
		}
		if c.Device != nil { // before anything is changed
			if dv := d.deviceBySTID(devid.Normalize(c.Device.DeviceID)); dv != nil {
				if err := takeOver(c.Device); err != nil {
					return nil, err
				}
			}
		}
		u := &User{ID: newID(), Username: c.Username, PasswordHash: string(hash), CreatedAt: time.Now()}
		d.Users = append(d.Users, u)
		if inv != nil {
			inv.UsedBy = u.ID
		}
		var err error
		res, err = s.loginResult(d, u, c.Device)
		return []string{u.ID}, err
	})
	setSessionCookie(w, r, res, err)
	return res, err
}

func (s *Server) hLogin(w http.ResponseWriter, r *http.Request) (any, error) {
	var c credentials
	if err := readJSON(r, &c); err != nil {
		return nil, err
	}
	if s.passwordLoginDisabled() {
		return nil, httpErr(403, "该服务器只允许用单位账号登录")
	}
	var u *User
	s.Store.Read(func(d *data) {
		if x := d.userByName(strings.TrimSpace(c.Username)); x != nil {
			cp := *x
			u = &cp
		}
	})
	hash := ""
	if u != nil {
		hash = u.PasswordHash
	}
	if err := s.checkPassword(r, strings.TrimSpace(c.Username), hash, c.Password); errors.Is(err, errWrongPassword) {
		return nil, httpErr(401, "用户名或密码错误")
	} else if err != nil {
		return nil, err
	}
	if err := s.checkProof(c.Device); err != nil {
		return nil, err
	}
	var res *LoginResponse
	err := s.Store.Write(func(d *data) ([]string, error) {
		uu := d.user(u.ID)
		if uu == nil {
			return nil, httpErr(401, "用户不存在")
		}
		var err error
		res, err = s.loginResult(d, uu, c.Device)
		return []string{uu.ID}, err
	})
	setSessionCookie(w, r, res, err)
	return res, err
}

func (s *Server) hJoin(w http.ResponseWriter, r *http.Request) (any, error) {
	var req struct {
		Code   string      `json:"code"`
		Device *DeviceInfo `json:"device"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	if req.Device == nil {
		return nil, httpErr(400, "缺少设备信息")
	}
	if err := s.checkProof(req.Device); err != nil {
		return nil, err
	}
	var res *LoginResponse
	err := s.Store.Write(func(d *data) ([]string, error) {
		if lr, bump, ok, err := s.joinAgentLink(d, req.Code, req.Device); ok {
			res = lr
			return bump, err
		}
		var jc *JoinCode
		for _, c := range d.JoinCodes {
			if strings.EqualFold(c.Code, strings.TrimSpace(req.Code)) {
				jc = c
			}
		}
		if jc == nil || time.Now().After(jc.ExpiresAt) || jc.Uses >= jc.MaxUses {
			return nil, httpErr(400, "连接链接无效或已过期，请在已登录的设备上重新生成")
		}
		u := d.user(jc.UserID)
		if u == nil {
			return nil, httpErr(400, "账号不存在")
		}
		var err error
		if res, err = s.loginResult(d, u, req.Device); err == nil {
			jc.Uses++
		}
		return []string{u.ID}, err
	})
	return res, err
}

func (s *Server) hInviteInfo(w http.ResponseWriter, r *http.Request) (any, error) {
	code := r.PathValue("code")
	var out map[string]any
	s.Store.Read(func(d *data) {
		for _, i := range d.Invites {
			if strings.EqualFold(i.Code, code) && i.UsedBy == "" && time.Now().Before(i.ExpiresAt) {
				by := ""
				if u := d.user(i.CreatedBy); u != nil {
					by = u.Username
				}
				out = map[string]any{"valid": true, "invitedBy": by, "hubName": d.Settings.HubName}
			}
		}
	})
	if out == nil {
		return nil, httpErr(404, "邀请链接无效或已过期")
	}
	return out, nil
}

func (s *Server) hLinkInfo(w http.ResponseWriter, r *http.Request) (any, error) {
	code := r.PathValue("code")
	var out map[string]any
	s.Store.Read(func(d *data) {
		for _, c := range d.JoinCodes {
			if strings.EqualFold(c.Code, code) && time.Now().Before(c.ExpiresAt) && c.Uses < c.MaxUses {
				if u := d.user(c.UserID); u != nil {
					out = map[string]any{"valid": true, "username": u.Username, "hubName": d.Settings.HubName, "expiresAt": c.ExpiresAt}
				}
			}
		}
	})
	if out == nil {
		out = s.agentLinkInfo(code)
	}
	if out == nil {
		return nil, httpErr(404, "连接链接无效或已过期")
	}
	return out, nil
}

// ---- handlers: account / devices ----

func (s *Server) hLogout(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	http.SetCookie(w, &http.Cookie{Name: "os_session", Value: "", Path: "/", MaxAge: -1})
	if a.device != nil {
		return map[string]bool{"ok": true}, nil // device tokens are removed by deleting the device
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	if c, err := r.Cookie("os_session"); err == nil && tok == "" {
		tok = c.Value
	}
	h := hashToken(tok)
	err := s.Store.Write(func(d *data) ([]string, error) {
		out := d.Tokens[:0]
		for _, t := range d.Tokens {
			if t.Hash != h {
				out = append(out, t)
			}
		}
		d.Tokens = out
		return nil, nil
	})
	return map[string]bool{"ok": true}, err
}

func (s *Server) hMe(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	out := map[string]any{"user": userView(a.user)}
	if a.device != nil {
		out["device"] = deviceView(a.device, a.device)
	}
	return out, nil
}

func (s *Server) hChangePassword(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var req struct{ Old, New string }
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	if err := s.checkPassword(r, a.user.Username, a.user.PasswordHash, req.Old); errors.Is(err, errWrongPassword) {
		return nil, httpErr(400, "原密码不正确")
	} else if err != nil {
		return nil, err
	}
	if err := validPassword(req.New); err != nil {
		return nil, err
	}
	hash, _ := bcrypt.GenerateFromPassword([]byte(req.New), bcrypt.DefaultCost)
	err := s.Store.Write(func(d *data) ([]string, error) {
		if u := d.user(a.user.ID); u != nil {
			u.PasswordHash = string(hash)
			dropSessions(d, u.ID, requestToken(r))
		}
		return nil, nil
	})
	return map[string]bool{"ok": true}, err
}

func (s *Server) baseURL(r *http.Request) string {
	if s.Cfg.PublicURL != "" {
		return strings.TrimRight(s.Cfg.PublicURL, "/")
	}
	scheme := "http"
	if r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https" {
		scheme = "https"
	}
	host := r.Host
	if fh := r.Header.Get("X-Forwarded-Host"); fh != "" {
		host = fh
	}
	if s.Cfg.LAN {
		// The LAN host's own client talks to 127.0.0.1; links are for the
		// other computers.
		if h, p, err := net.SplitHostPort(host); err == nil {
			if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
				if lan := primaryLANIP(); lan != "" {
					host = net.JoinHostPort(lan, p)
				}
			}
		}
	}
	return scheme + "://" + host
}

// linkSuffix pins a LAN hub's certificate in the links it hands out.
func (s *Server) linkSuffix() string {
	if s.Cfg.LAN {
		return "?id=" + s.HubID.String()
	}
	return ""
}

func primaryLANIP() string {
	for _, ifc := range netpath.Interfaces() {
		if ifc.Kind != netpath.KindLAN {
			continue
		}
		for _, a := range ifc.Addrs {
			if !strings.Contains(a, ":") {
				return a
			}
		}
	}
	return ""
}

func (s *Server) hNewLink(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	jc := &JoinCode{Code: RandomCode(8), UserID: a.user.ID, MaxUses: 20,
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour), CreatedAt: time.Now()}
	err := s.Store.Write(func(d *data) ([]string, error) {
		// drop expired codes
		out := d.JoinCodes[:0]
		for _, c := range d.JoinCodes {
			if time.Now().Before(c.ExpiresAt) {
				out = append(out, c)
			}
		}
		d.JoinCodes = append(out, jc)
		return nil, nil
	})
	return map[string]any{"code": jc.Code, "url": s.baseURL(r) + "/j/" + jc.Code + s.linkSuffix(), "expiresAt": jc.ExpiresAt}, err
}

func (s *Server) networkView(r *http.Request, d *data) NetworkView {
	host := s.publicHost(r)
	id := s.HubID.String()
	nv := NetworkView{Discovery: []string{}, Relays: []string{}, Stun: []string{}, AllowPublic: d.Settings.AllowPublic}
	if s.Cfg.DiscoPort > 0 {
		nv.Discovery = append(nv.Discovery, fmt.Sprintf("https://%s/v2/?id=%s", net.JoinHostPort(host, strconv.Itoa(s.Cfg.DiscoPort)), id))
	}
	if s.Cfg.RelayPort > 0 {
		nv.Relays = append(nv.Relays, fmt.Sprintf("relay://%s/?id=%s&token=%s", net.JoinHostPort(host, strconv.Itoa(s.Cfg.RelayPort)), id, d.Settings.RelayToken))
	}
	if s.Cfg.StunPort > 0 {
		nv.Stun = append(nv.Stun, net.JoinHostPort(host, strconv.Itoa(s.Cfg.StunPort)))
	}
	return nv
}

// LocalLogin signs a device in without a password. It is only reachable
// in-process, by the computer that runs an embedded LAN hub: the first call
// creates the owner account.
func (s *Server) LocalLogin(username string, dev *DeviceInfo) (*LoginResponse, error) {
	if dev != nil {
		cp := *dev
		cp.proven = true // this very process runs that computer's engine
		dev = &cp
	}
	var res *LoginResponse
	err := s.Store.Write(func(d *data) ([]string, error) {
		var u *User
		for _, x := range d.Users {
			if x.IsAdmin {
				u = x
				break
			}
		}
		if u == nil {
			name := strings.TrimSpace(username)
			if len([]rune(name)) < 2 || strings.ContainsAny(name, " /\\:@") {
				name = "owner"
			}
			u = &User{ID: newID(), Username: name, PasswordHash: "!", IsAdmin: true, CreatedAt: time.Now()}
			d.Users = append(d.Users, u)
		}
		var err error
		res, err = s.loginResult(d, u, dev)
		return []string{u.ID}, err
	})
	return res, err
}

func (s *Server) buildState(r *http.Request, d *data, a *ctxAuth) *StateView {
	if a.device != nil && a.device.Pending {
		return pendingState(s, d, a)
	}
	st := &StateView{Rev: d.UserRev[a.user.ID], HubName: d.Settings.HubName, HubID: s.HubID.String(),
		User: userView(a.user), Network: s.networkView(r, d), Devices: []DeviceView{}, Spaces: []*Space{}, Trust: true}
	for _, dv := range d.Devices {
		if dv.UserID == a.user.ID && (a.device == nil || !dv.Pending) { // clients never peer with pending computers
			st.Devices = append(st.Devices, stateDevice(d, dv, a.device))
		}
	}
	if a.device != nil {
		v := stateDevice(d, a.device, a.device)
		st.Me = &v
	}
	for _, sp := range d.Spaces {
		if sp.UserID == a.user.ID {
			cp := *sp
			cp.Members = append([]*Member(nil), sp.Members...)
			st.Spaces = append(st.Spaces, &cp)
		}
	}
	sort.Slice(st.Spaces, func(i, j int) bool { return st.Spaces[i].CreatedAt.Before(st.Spaces[j].CreatedAt) })
	scopeState(st, a)
	return st
}

func (s *Server) hState(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	since, _ := strconv.ParseUint(r.URL.Query().Get("rev"), 10, 64)
	wait, _ := strconv.Atoi(r.URL.Query().Get("wait"))
	if wait > 55 {
		wait = 55
	}
	deadline := time.After(time.Duration(wait) * time.Second)
	for {
		ch := s.Store.Changed()
		var cur uint64
		s.Store.Read(func(d *data) { cur = d.UserRev[a.user.ID] })
		if since == 0 || cur != since || wait <= 0 {
			break
		}
		select {
		case <-ch:
			continue
		case <-deadline:
		case <-r.Context().Done():
			return nil, nil
		}
		break
	}
	var st *StateView
	wasDevice := a.device != nil
	s.Store.Read(func(d *data) {
		// the auth snapshot may be stale after waiting; refresh device pointer
		if wasDevice {
			if a.device = d.device(a.device.ID); a.device == nil {
				return
			}
		}
		st = s.buildState(r, d, a)
	})
	if st == nil {
		return nil, httpErr(401, "设备已被移除")
	}
	return st, nil
}

func (s *Server) hHeartbeat(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	if a.device == nil {
		return nil, httpErr(400, "仅设备可上报心跳")
	}
	var req struct {
		Status   DeviceStatus `json:"status"`
		Platform string       `json:"platform"`
		Version  string       `json:"version"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	var devices []DeviceView
	s.Store.UpdateStatus(func(d *data) {
		dv := d.device(a.device.ID)
		if dv == nil {
			return
		}
		dv.LastSeen = time.Now()
		dv.LastAddr = host
		dv.Status = keepDigests(dv.Status, req.Status) // verify_sync (digest.go)
		if req.Platform != "" {
			dv.Platform = req.Platform
		}
		if req.Version != "" {
			dv.ClientVersion = req.Version
		}
		for _, x := range d.Devices {
			if x.UserID == a.user.ID && (x == dv || !x.Pending && !dv.Pending) {
				devices = append(devices, deviceView(x, dv))
			}
		}
		devices = scopeDevices(d, a, devices)
	})
	return map[string]any{"devices": devices}, nil
}

func (s *Server) hUpdateDevice(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var req struct {
		Name     *string `json:"name"`
		AutoJoin *bool   `json:"autoJoin"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	err := s.Store.Write(func(d *data) ([]string, error) {
		dv := s.ownDevice(d, a, r.PathValue("id"))
		if dv == nil {
			return nil, httpErr(404, "设备不存在")
		}
		if req.Name != nil {
			n := strings.TrimSpace(*req.Name)
			if n == "" || len([]rune(n)) > 40 {
				return nil, httpErr(400, "设备名需为 1-40 个字符")
			}
			dv.Name = n
		}
		if req.AutoJoin != nil {
			dv.AutoJoin = *req.AutoJoin
		}
		return []string{a.user.ID}, nil
	})
	return map[string]bool{"ok": true}, err
}

func (s *Server) ownDevice(d *data, a *ctxAuth, id string) *Device {
	if id == "me" && a.device != nil {
		id = a.device.ID
	}
	dv := d.device(id)
	if dv == nil || dv.UserID != a.user.ID {
		return nil
	}
	return dv
}

func (s *Server) hDeleteDevice(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var stid string
	err := s.Store.Write(func(d *data) ([]string, error) {
		dv := s.ownDevice(d, a, r.PathValue("id"))
		if dv == nil {
			return nil, httpErr(404, "设备不存在")
		}
		stid = dv.DeviceID
		d.removeDevice(dv.ID)
		return []string{a.user.ID}, nil
	})
	if err == nil {
		s.Disco.Forget(stid)
		s.Relay.Kick(stid)
	}
	return map[string]bool{"ok": true}, err
}

// ---- handlers: spaces ----

type spaceReq struct {
	Name           *string     `json:"name"`
	Ignore         *IgnoreSpec `json:"ignore"`
	VersioningDays *int        `json:"versioningDays"`
	Devices        []string    `json:"devices"` // hub device ids to invite; ["*"] = all
	Mode           string      `json:"mode"`
	SourceID       string      `json:"sourceId"`
}

func validMode(m string) string {
	switch m {
	case ModeSendOnly, ModeReceiveOnly:
		return m
	}
	return ModeSendReceive
}

func cleanSpaceName(n string) (string, error) {
	n = strings.TrimSpace(n)
	if n == "" || len([]rune(n)) > 64 || strings.ContainsAny(n, "/\\:*?\"<>|") {
		return "", httpErr(400, "空间名称需为 1-64 个字符，且不能包含 / \\ : * ? \" < > |")
	}
	return n, nil
}

func (s *Server) hCreateSpace(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var req spaceReq
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	if req.Name == nil {
		return nil, httpErr(400, "缺少空间名称")
	}
	name, err := cleanSpaceName(*req.Name)
	if err != nil {
		return nil, err
	}
	var sp *Space
	err = s.Store.Write(func(d *data) ([]string, error) {
		taken := map[string]bool{}
		for _, x := range d.Spaces {
			if x.UserID == a.user.ID {
				taken[strings.ToLower(x.Name)] = true
			}
		}
		base := name
		for i := 2; taken[strings.ToLower(name)]; i++ {
			name = fmt.Sprintf("%s (%d)", base, i)
		}
		now := time.Now()
		sp = &Space{ID: newID(), UserID: a.user.ID, Name: name,
			FolderID:       "os-" + strings.ToLower(RandomCode(5)) + "-" + strings.ToLower(RandomCode(5)),
			VersioningDays: 30, CreatedAt: now, UpdatedAt: now, Members: []*Member{}, SourceID: strings.TrimSpace(req.SourceID)}
		if sp.SourceID != "" {
			for _, x := range d.Spaces {
				if x.UserID == a.user.ID && x.SourceID == sp.SourceID {
					return nil, httpErr(409, "这个文件夹已经迁移过了，请在本机加入已有的空间")
				}
			}
		}
		if req.Ignore != nil {
			sp.Ignore = *req.Ignore
		}
		if req.VersioningDays != nil && *req.VersioningDays >= 0 {
			sp.VersioningDays = *req.VersioningDays
		}
		all := len(req.Devices) == 1 && req.Devices[0] == "*"
		want := map[string]bool{}
		for _, id := range req.Devices {
			want[id] = true
		}
		for _, dv := range d.Devices {
			if dv.UserID != a.user.ID || dv.Pending {
				continue
			}
			if a.device != nil && dv.ID == a.device.ID {
				sp.CreatedBy = dv.ID
				sp.Members = append(sp.Members, &Member{DeviceID: dv.ID, Status: MemberJoined, Mode: validMode(req.Mode), UpdatedAt: now})
			} else if (all || want[dv.ID]) && dv.Agent == nil { // agent devices stay in their scope
				sp.Members = append(sp.Members, &Member{DeviceID: dv.ID, Status: MemberInvited, Mode: ModeSendReceive, UpdatedAt: now})
			}
		}
		d.Spaces = append(d.Spaces, sp)
		return []string{a.user.ID}, nil
	})
	return sp, err
}

func (s *Server) ownSpace(d *data, a *ctxAuth, id string) *Space {
	sp := d.space(id)
	if sp == nil || sp.UserID != a.user.ID {
		return nil
	}
	return sp
}

func (s *Server) hUpdateSpace(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var req spaceReq
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	err := s.Store.Write(func(d *data) ([]string, error) {
		sp := s.ownSpace(d, a, r.PathValue("id"))
		if sp == nil {
			return nil, httpErr(404, "空间不存在")
		}
		if req.Name != nil {
			n, err := cleanSpaceName(*req.Name)
			if err != nil {
				return nil, err
			}
			sp.Name = n
		}
		if req.Ignore != nil {
			sp.Ignore = *req.Ignore
		}
		if req.VersioningDays != nil && *req.VersioningDays >= 0 {
			sp.VersioningDays = *req.VersioningDays
		}
		sp.UpdatedAt = time.Now()
		return []string{a.user.ID}, nil
	})
	return map[string]bool{"ok": true}, err
}

func (s *Server) hDeleteSpace(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	err := s.Store.Write(func(d *data) ([]string, error) {
		sp := s.ownSpace(d, a, r.PathValue("id"))
		if sp == nil {
			return nil, httpErr(404, "空间不存在")
		}
		out := d.Spaces[:0]
		for _, x := range d.Spaces {
			if x != sp {
				out = append(out, x)
			}
		}
		d.Spaces = out
		return []string{a.user.ID}, nil
	})
	return map[string]bool{"ok": true}, err
}

func (s *Server) hPutMember(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var req struct {
		Status string `json:"status"`
		Mode   string `json:"mode"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	err := s.Store.Write(func(d *data) ([]string, error) {
		sp := s.ownSpace(d, a, r.PathValue("id"))
		if sp == nil {
			return nil, httpErr(404, "空间不存在")
		}
		dv := s.ownDevice(d, a, r.PathValue("dev"))
		if dv == nil {
			return nil, httpErr(404, "设备不存在")
		}
		if dv.Pending {
			return nil, httpErr(409, "这台电脑还在等待管理员批准")
		}
		self := a.device != nil && dv.ID == a.device.ID
		if req.Status == MemberJoined && !self {
			return nil, httpErr(400, "只能由该设备自己加入空间，可以先邀请它")
		}
		if req.Status != MemberJoined && req.Status != MemberInvited {
			return nil, httpErr(400, "无效的状态")
		}
		m := sp.member(dv.ID)
		if m == nil {
			m = &Member{DeviceID: dv.ID, Mode: ModeSendReceive}
			sp.Members = append(sp.Members, m)
		}
		if !(m.Status == MemberJoined && req.Status == MemberInvited) { // inviting a joined device is a no-op
			m.Status = req.Status
		}
		if req.Mode != "" {
			m.Mode = validMode(req.Mode)
		}
		m.UpdatedAt = time.Now()
		sp.UpdatedAt = time.Now()
		return []string{a.user.ID}, nil
	})
	return map[string]bool{"ok": true}, err
}

func (s *Server) hDeleteMember(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	err := s.Store.Write(func(d *data) ([]string, error) {
		sp := s.ownSpace(d, a, r.PathValue("id"))
		if sp == nil {
			return nil, httpErr(404, "空间不存在")
		}
		dv := s.ownDevice(d, a, r.PathValue("dev"))
		if dv == nil {
			return nil, httpErr(404, "设备不存在")
		}
		ms := sp.Members[:0]
		for _, m := range sp.Members {
			if m.DeviceID != dv.ID {
				ms = append(ms, m)
			}
		}
		sp.Members = ms
		sp.UpdatedAt = time.Now()
		return []string{a.user.ID}, nil
	})
	return map[string]bool{"ok": true}, err
}

// ---- admin ----

func (s *Server) hAdminOverview(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	type userRow struct {
		UserView
		Devices   int       `json:"devices"`
		Spaces    int       `json:"spaces"`
		CreatedAt time.Time `json:"createdAt"`
	}
	out := map[string]any{}
	s.Store.Read(func(d *data) {
		var users []userRow
		for _, u := range d.Users {
			row := userRow{UserView: userView(u), CreatedAt: u.CreatedAt}
			for _, dv := range d.Devices {
				if dv.UserID == u.ID {
					row.Devices++
				}
			}
			for _, sp := range d.Spaces {
				if sp.UserID == u.ID {
					row.Spaces++
				}
			}
			users = append(users, row)
		}
		var invites []map[string]any
		for _, i := range d.Invites {
			if i.UsedBy == "" && time.Now().Before(i.ExpiresAt) {
				invites = append(invites, map[string]any{"code": i.Code, "note": i.Note, "url": s.baseURL(r) + "/i/" + i.Code + s.linkSuffix(), "expiresAt": i.ExpiresAt})
			}
		}
		online := 0
		for _, dv := range d.Devices {
			if time.Since(dv.LastSeen) < onlineWindow {
				online++
			}
		}
		relayDevices, relaySessions, relayBytes := s.Relay.Stats()
		out["users"] = users
		out["invites"] = invites
		out["settings"] = map[string]any{"hubName": d.Settings.HubName, "registration": d.Settings.Registration, "allowPublic": d.Settings.AllowPublic}
		out["stats"] = map[string]any{
			"devices": len(d.Devices), "onlineDevices": online, "spaces": len(d.Spaces),
			"relayDevices": relayDevices, "relaySessions": relaySessions, "relayBytes": relayBytes,
			"stunRequests": s.Stun.Requests.Load(), "version": Version, "hubId": s.HubID.String(),
		}
		out["network"] = s.networkView(r, d)
		if !s.Cfg.LAN && s.Cfg.WebPort > 0 { // what to open in a firewall or forward on a router
			out["ports"] = Ports{Web: s.Cfg.WebPort, Disco: s.Cfg.DiscoPort, Relay: s.Cfg.RelayPort, Stun: s.Cfg.StunPort}
		}
	})
	return out, nil
}

func (s *Server) hAdminInvite(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var req struct {
		Note string `json:"note"`
	}
	_ = readJSON(r, &req)
	inv := &Invite{Code: RandomCode(8), CreatedBy: a.user.ID, Note: req.Note,
		ExpiresAt: time.Now().Add(7 * 24 * time.Hour), CreatedAt: time.Now()}
	err := s.Store.Write(func(d *data) ([]string, error) {
		d.Invites = append(d.Invites, inv)
		return nil, nil
	})
	return map[string]any{"code": inv.Code, "url": s.baseURL(r) + "/i/" + inv.Code + s.linkSuffix(), "expiresAt": inv.ExpiresAt}, err
}

func (s *Server) hAdminSettings(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	var req struct {
		HubName      *string `json:"hubName"`
		Registration *string `json:"registration"`
		AllowPublic  *bool   `json:"allowPublic"`
	}
	if err := readJSON(r, &req); err != nil {
		return nil, err
	}
	err := s.Store.Write(func(d *data) ([]string, error) {
		if req.HubName != nil && strings.TrimSpace(*req.HubName) != "" {
			d.Settings.HubName = strings.TrimSpace(*req.HubName)
		}
		if req.Registration != nil {
			switch *req.Registration {
			case RegOpen, RegInvite, RegClosed:
				d.Settings.Registration = *req.Registration
			default:
				return nil, httpErr(400, "无效的注册策略")
			}
		}
		if req.AllowPublic != nil {
			d.Settings.AllowPublic = *req.AllowPublic
		}
		var all []string
		for _, u := range d.Users {
			all = append(all, u.ID)
		}
		return all, nil
	})
	return map[string]bool{"ok": true}, err
}

func (s *Server) hAdminDeleteUser(w http.ResponseWriter, r *http.Request, a *ctxAuth) (any, error) {
	id := r.PathValue("id")
	if id == a.user.ID {
		return nil, httpErr(400, "不能删除自己")
	}
	var stids []string
	err := s.Store.Write(func(d *data) ([]string, error) {
		if d.user(id) == nil {
			return nil, httpErr(404, "用户不存在")
		}
		for _, dv := range append([]*Device(nil), d.Devices...) {
			if dv.UserID == id {
				stids = append(stids, dv.DeviceID)
				d.removeDevice(dv.ID)
			}
		}
		us := d.Users[:0]
		for _, u := range d.Users {
			if u.ID != id {
				us = append(us, u)
			}
		}
		d.Users = us
		sp := d.Spaces[:0]
		for _, x := range d.Spaces {
			if x.UserID != id {
				sp = append(sp, x)
			}
		}
		d.Spaces = sp
		return []string{id}, nil
	})
	for _, id := range stids {
		s.Disco.Forget(id)
		s.Relay.Kick(id)
	}
	return map[string]bool{"ok": true}, err
}

// Registered reports whether a Syncthing device ID belongs to a live device.
func (s *Server) Registered(stid string) bool {
	ok := false
	s.Store.Read(func(d *data) {
		dv := d.deviceBySTID(stid)
		ok = dv != nil && !dv.Pending && !dv.Agent.expired(time.Now())
	})
	return ok
}

// ---- helpers ----

// localize translates user facing errors into the caller's language.
func localize(r *http.Request, err error) error {
	var ae *apiError
	if errors.As(err, &ae) {
		if l := i18n.FromAcceptLanguage(r.Header.Get("Accept-Language")); l != "" {
			return &apiError{ae.Code, i18n.T(l, ae.Msg)}
		}
	}
	return err
}

type apiError struct {
	Code int
	Msg  string
}

func (e *apiError) Error() string { return e.Msg }

func httpErr(code int, msg string) error { return &apiError{code, msg} }

func readJSON(r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v); err != nil {
		return httpErr(400, "请求格式错误")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		code := 500
		var ae *apiError
		if errors.As(err, &ae) {
			code = ae.Code
		}
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	if v == nil {
		v = map[string]any{}
	}
	_ = json.NewEncoder(w).Encode(v)
}

func setSessionCookie(w http.ResponseWriter, r *http.Request, res *LoginResponse, err error) {
	if err != nil || res == nil || res.Device != nil {
		return // devices use bearer tokens
	}
	http.SetCookie(w, &http.Cookie{Name: "os_session", Value: res.Token, Path: "/", HttpOnly: true,
		SameSite: http.SameSiteLaxMode, Secure: r.TLS != nil || r.Header.Get("X-Forwarded-Proto") == "https", MaxAge: 30 * 24 * 3600})
}

// SetName renames the hub (used by the embedded LAN hub).
func (s *Server) SetName(name string) error {
	return s.Store.Write(func(d *data) ([]string, error) {
		d.Settings.HubName = name
		var all []string
		for _, u := range d.Users {
			all = append(all, u.ID)
		}
		return all, nil
	})
}
