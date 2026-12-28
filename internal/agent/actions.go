package agent

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/hubclient"
	"github.com/Bizenits/FerryNest/internal/hubhost"
	"github.com/Bizenits/FerryNest/internal/i18n"
	"github.com/Bizenits/FerryNest/internal/ignore"
	"github.com/Bizenits/FerryNest/internal/platform"
)

// UserError is shown to the user. Format/Args keep the untranslated message
// so the API layer can render it in the reader's language.
type UserError struct {
	Msg    string
	Format string
	Args   []any
}

func (e *UserError) Error() string { return e.Msg }

// Localize renders the message in lang.
func (e *UserError) Localize(lang string) string {
	if e.Format != "" {
		return i18n.Tf(lang, e.Format, e.Args...)
	}
	return i18n.T(lang, e.Msg)
}

func uerr(format string, a ...any) error {
	return &UserError{Msg: fmt.Sprintf(format, a...), Format: format, Args: a}
}

// ConnectResult tells the UI what (if anything) is still needed.
type ConnectResult struct {
	Done         bool   `json:"done"`
	Step         string `json:"step,omitempty"` // setup | login | register | pair
	HubURL       string `json:"hubUrl"`
	HubPin       string `json:"hubPin,omitempty"`
	HubName      string `json:"hubName"`
	LAN          bool   `json:"lan,omitempty"`
	Invite       string `json:"invite,omitempty"`
	Registration string `json:"registration,omitempty"`
	SetupCode    bool   `json:"setupCode,omitempty"` // step "setup" needs the code from the server
	Insecure     bool   `json:"insecure,omitempty"`  // plain HTTP over the internet
}

func (a *Agent) deviceInfo(ctx context.Context) (hub.DeviceInfo, error) {
	id, err := a.waitMyID(ctx)
	if err != nil {
		return hub.DeviceInfo{}, err
	}
	a.mu.Lock()
	name := a.cfg.DeviceName
	a.mu.Unlock()
	if name == "" {
		name = platform.DeviceName()
	}
	return hub.DeviceInfo{DeviceID: id, Name: name, Platform: platform.Name(), Version: a.Version}, nil
}

// Connect handles a pasted link / server address. A device join link
// completes the whole setup in one call.
func (a *Agent) Connect(ctx context.Context, link string) (*ConnectResult, error) {
	if err := a.requireNotConnected(); err != nil {
		return nil, err
	}
	l, err := hubclient.ParseLink(link)
	if err != nil {
		return nil, &UserError{Msg: err.Error()}
	}
	if l.Kind == "" && l.Pin == "" {
		// A bare address: find out where the hub actually listens.
		if hubURL, pin, ok := a.resolveAddress(ctx, link); ok {
			l.Hub, l.Pin = hubURL, pin
		}
	}
	hc := hubclient.NewPinned(l.Hub, "", l.Pin)
	info, err := hc.Info(ctx)
	if err != nil {
		return nil, uerr("无法连接到服务器 %s：%v", l.Hub, err)
	}
	res := &ConnectResult{HubURL: l.Hub, HubPin: l.Pin, HubName: info.Name, LAN: info.LAN, Registration: info.Registration,
		SetupCode: info.SetupCode, Insecure: insecureHub(l.Hub)}
	switch {
	case l.Kind == "join":
		dev, err := a.signedDevice(ctx, hc, info.HubID, l.Key)
		if err != nil {
			return nil, err
		}
		lr, err := hc.Join(ctx, l.Code, dev)
		if err != nil {
			return nil, &UserError{Msg: err.Error()}
		}
		a.completeLogin(l.Hub, l.Pin, info, lr)
		res.Done = true
	case info.NeedsSetup:
		res.Step = "setup"
	case l.Kind == "invite":
		res.Step, res.Invite = "register", l.Code
	case info.LAN:
		res.Step = "pair" // LAN hosts have no passwords: pair with a code
	default:
		res.Step = "login"
	}
	a.mu.Lock()
	a.pendingLink = ""
	a.mu.Unlock()
	return res, nil
}

func (a *Agent) requireNotConnected() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.LoggedIn() && !a.revoked {
		return uerr("这台电脑已经连接了服务器，请先在「设置」中断开")
	}
	return nil
}

// addressCandidates lists the hub URLs to try for an address without a
// scheme. Without a port: a LAN host (TLS) or a server on the default port,
// a server from 1.4.0 or earlier (8080), then the standard web ports.
func addressCandidates(addr string) []string {
	if _, _, err := net.SplitHostPort(addr); err == nil {
		return []string{"https://" + addr, "http://" + addr}
	}
	std := net.JoinHostPort(addr, strconv.Itoa(hubhost.DefaultBasePort))
	return []string{"https://" + std, "http://" + std, "http://" + net.JoinHostPort(addr, "8080"), "https://" + addr, "http://" + addr}
}

// resolveAddress turns what a user typed ("192.168.1.5", "nas:22080",
// "sync.example.com") into a hub URL, trying a LAN host first.
func (a *Agent) resolveAddress(ctx context.Context, addr string) (hubURL, pin string, ok bool) {
	addr = strings.TrimSpace(addr)
	if strings.Contains(addr, "://") {
		return "", "", false
	}
	for _, c := range addressCandidates(addr) {
		cctx, cancel := context.WithTimeout(ctx, 3*time.Second)
		if strings.HasPrefix(c, "https://") {
			if id, err := hubclient.PeekHubID(cctx, c); err == nil {
				// Works with either a pinned (LAN) or a CA certificate.
				if _, err := hubclient.NewPinned(c, "", id).Info(cctx); err == nil {
					cancel()
					if _, err := hubclient.New(c, "").Info(ctx); err == nil {
						return c, "", true // publicly trusted certificate: no pin needed
					}
					return c, id, true
				}
			}
		} else if _, err := hubclient.New(c, "").Info(cctx); err == nil {
			cancel()
			return c, "", true
		}
		cancel()
	}
	return "", "", false
}

// ConnectWithAccount finishes setup/login/register.
func (a *Agent) ConnectWithAccount(ctx context.Context, step, hubURL, pin, username, password, invite, setupCode string) error {
	hc := hubclient.NewPinned(hubURL, "", pin)
	info, err := hc.Info(ctx)
	if err != nil {
		return uerr("无法连接到服务器：%v", err)
	}
	dev, err := a.signedDevice(ctx, hc, info.HubID, "")
	if err != nil {
		return err
	}
	var lr *hub.LoginResponse
	switch step {
	case "setup":
		lr, err = hc.Setup(ctx, username, password, setupCode, dev)
	case "register":
		lr, err = hc.Register(ctx, username, password, invite, dev)
	default:
		lr, err = hc.Login(ctx, username, password, dev)
	}
	if err != nil {
		return &UserError{Msg: err.Error()}
	}
	a.completeLogin(hubURL, pin, info, lr)
	return nil
}

// PairWithCode joins the account of a hub with the 6-digit code shown on
// one of its computers. hubURL/pin come from the LAN list or Connect.
func (a *Agent) PairWithCode(ctx context.Context, hubURL, pin, code string) error {
	if err := a.requireNotConnected(); err != nil {
		return err
	}
	if pin == "" && strings.HasPrefix(hubURL, "https://") {
		if _, err := hubclient.New(hubURL, "").Info(ctx); err != nil {
			// self-signed: take the certificate's identity; the code
			// exchange below fails if it belongs to an impostor
			if id, err := hubclient.PeekHubID(ctx, hubURL); err == nil {
				pin = id
			}
		}
	}
	hc := hubclient.NewPinned(hubURL, "", pin)
	hc.Lang = a.Lang()
	info, err := hc.Info(ctx)
	if err != nil {
		return uerr("无法连接到服务器 %s：%v", hubURL, err)
	}
	dev, err := a.signedDevice(ctx, hc, info.HubID, "")
	if err != nil {
		return err
	}
	hubID := pin
	if hubID == "" {
		hubID = info.HubID
	}
	lr, err := hc.Pair(ctx, code, hubID, dev)
	if err != nil {
		return &UserError{Msg: err.Error()}
	}
	a.completeLogin(hubURL, pin, info, lr)
	return nil
}

func (a *Agent) completeLogin(hubURL, pin string, info *hubclient.HubInfo, lr *hub.LoginResponse) {
	a.mu.Lock()
	if a.cfg.HubID != info.HubID || a.cfg.Username != lr.User.Username {
		a.dropSpacesLocked() // different account: start clean
	}
	a.cfg.HubURL = strings.TrimRight(hubURL, "/")
	a.cfg.HubPin = pin
	a.cfg.Token = lr.Token
	a.cfg.HubID = info.HubID
	a.cfg.HubName = info.Name
	a.cfg.Username = lr.User.Username
	a.cfg.IsAdmin = lr.User.IsAdmin
	if lr.Device != nil {
		a.cfg.DeviceRowID = lr.Device.ID
		a.cfg.DeviceName = lr.Device.Name
	}
	// Let the user choose which spaces come to this computer, and where,
	// before anything is downloaded.
	a.cfg.SetupPending = len(a.cfg.Spaces) == 0 && (lr.Device == nil || lr.Device.Agent == nil) // agent devices join unattended
	a.cfg.Trust, a.cfg.TrustHub, a.cfg.TrustJoining = nil, info.HubID, true
	a.waiting, a.asked = nil, nil
	a.revoked = false
	a.hubState = nil
	a.save()
	a.startHubLocked()
	a.mu.Unlock()
	go a.refreshState(a.rootCtx)
}

// Logout removes this computer from the account; local files stay.
func (a *Agent) Logout(ctx context.Context) error {
	_ = a.hubClient().Do(ctx, "DELETE", "/devices/me", nil, nil)
	a.mu.Lock()
	a.stopHubLocked()
	a.cfg.Token = ""
	a.dropSpacesLocked()
	a.hubState = nil
	a.revoked = false
	a.peers = map[string]hub.DeviceView{}
	a.waiting = nil
	a.save()
	a.mu.Unlock()
	a.Kick()
	return nil
}

func (a *Agent) requireLogin() error {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.cfg.LoggedIn() || a.revoked {
		return uerr("请先连接服务器")
	}
	return nil
}

func (a *Agent) hubDo(ctx context.Context, method, path string, in, out any) error {
	if err := a.requireLogin(); err != nil {
		return err
	}
	err := a.hubClient().Do(ctx, method, path, in, out)
	if err != nil {
		var ae *hubclient.APIError
		if errors.As(err, &ae) {
			return &UserError{Msg: ae.Msg}
		}
		return uerr("无法连接服务器，请检查网络后重试")
	}
	a.refreshState(ctx)
	return nil
}

// ---- folders / spaces ----

// Inspection is the result of looking at a folder the user picked.
type Inspection struct {
	Path      string   `json:"path"`
	Name      string   `json:"name"`
	Templates []string `json:"templates"`
	Warning   string   `json:"warning,omitempty"`
	Error     string   `json:"error,omitempty"`
}

func (a *Agent) Inspect(path string) Inspection {
	ins := Inspection{Path: path, Name: filepath.Base(path), Templates: []string{}}
	p, err := a.validateNewSpacePath(path)
	if err != nil {
		ins.Error = err.Error()
		return ins
	}
	ins.Path = p
	ins.Templates = ignore.Detect(p)
	if ins.Templates == nil {
		ins.Templates = []string{}
	}
	if n, _ := countEntries(p, 200000); n >= 200000 {
		ins.Warning = "这个文件夹包含超过 20 万个文件，首次同步可能需要较长时间。"
	}
	return ins
}

func countEntries(root string, limit int) (int, error) {
	n := 0
	err := filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		n++
		if n >= limit {
			return filepath.SkipAll
		}
		if d.IsDir() && (d.Name() == "node_modules" || d.Name() == ".git") && p != root {
			return filepath.SkipDir
		}
		return nil
	})
	return n, err
}

func isUnder(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (a *Agent) validateNewSpacePath(path string) (string, error) {
	path = strings.TrimSpace(path)
	if path == "" {
		return "", uerr("请选择一个文件夹")
	}
	if strings.HasPrefix(path, "~") {
		path = filepath.Join(platform.HomeDir(), path[1:])
	}
	p, err := filepath.Abs(path)
	if err != nil {
		return "", uerr("无效的路径")
	}
	st, err := os.Stat(p)
	if err != nil {
		return "", uerr("文件夹不存在：%s", p)
	}
	if !st.IsDir() {
		return "", uerr("请选择文件夹，而不是文件")
	}
	home := platform.HomeDir()
	if filepath.Clean(p) == filepath.Clean(home) || filepath.Dir(p) == p {
		return "", uerr("不能同步整个用户目录或磁盘根目录，请选择具体的项目文件夹")
	}
	if runtime.GOOS == "darwin" && (strings.HasPrefix(p, "/System") || p == "/Applications") {
		return "", uerr("不能同步系统文件夹")
	}
	if runtime.GOOS == "windows" && strings.Contains(strings.ToLower(p), `\windows\`) {
		return "", uerr("不能同步系统文件夹")
	}
	if isUnder(p, a.dir) || isUnder(a.dir, p) {
		return "", uerr("不能同步 FerryNest 自身的数据目录")
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, ls := range a.cfg.Spaces {
		if isUnder(p, ls.Path) {
			return "", uerr("该文件夹已在同步空间 %s 中", ls.Path)
		}
		if isUnder(ls.Path, p) {
			return "", uerr("该文件夹包含了已同步的文件夹 %s，请选择其它文件夹", ls.Path)
		}
	}
	return p, nil
}

type CreateSpaceReq struct {
	Path      string   `json:"path"`
	Name      string   `json:"name"`
	Templates []string `json:"templates"`
	Custom    string   `json:"custom"`
	Devices   []string `json:"devices"`
	Mode      string   `json:"mode"`
	SourceID  string   `json:"sourceId,omitempty"`
}

func (a *Agent) CreateSpace(ctx context.Context, req CreateSpaceReq) (*hub.Space, error) {
	if err := a.requireLogin(); err != nil {
		return nil, err
	}
	p, err := a.validateNewSpacePath(req.Path)
	if err != nil {
		return nil, err
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = filepath.Base(p)
	}
	custom := req.Custom
	// keep the user's existing Syncthing ignore rules
	if b, err := os.ReadFile(filepath.Join(p, ".stignore")); err == nil && !isManagedIgnoreFile(string(b)) {
		custom = strings.TrimSpace(custom + "\n" + string(b))
	}
	if req.Devices == nil {
		req.Devices = []string{"*"}
	}
	var sp hub.Space
	body := map[string]any{"name": name, "ignore": hub.IgnoreSpec{Templates: req.Templates, Custom: custom},
		"devices": req.Devices, "mode": req.Mode, "sourceId": req.SourceID}
	if err := a.hubClient().Do(ctx, "POST", "/spaces", body, &sp); err != nil {
		return nil, &UserError{Msg: err.Error()}
	}
	a.mu.Lock()
	a.cfg.Spaces[sp.FolderID] = &LocalSpace{Path: p}
	a.save()
	a.mu.Unlock()
	a.refreshState(ctx)
	return &sp, nil
}

func (a *Agent) findSpace(id string) (*hub.Space, *hub.Member) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hubState == nil {
		return nil, nil
	}
	for _, sp := range a.hubState.Spaces {
		if sp.ID == id || sp.FolderID == id {
			var me *hub.Member
			for _, m := range sp.Members {
				if a.hubState.Me != nil && m.DeviceID == a.hubState.Me.ID {
					me = m
				}
			}
			return sp, me
		}
	}
	return nil, nil
}

// JoinSpace starts syncing a space on this computer.
func (a *Agent) JoinSpace(ctx context.Context, id, path string) error {
	sp, me := a.findSpace(id)
	if sp == nil {
		return uerr("空间不存在")
	}
	mode := hub.ModeSendReceive
	if me != nil {
		mode = me.Mode
	}
	if strings.TrimSpace(path) == "" {
		path = a.defaultPath(sp.FolderID, sp.Name)
	} else {
		if err := os.MkdirAll(path, 0o755); err != nil {
			return uerr("无法创建文件夹：%v", err)
		}
		p, err := a.validateNewSpacePath(path)
		if err != nil {
			return err
		}
		path = p
	}
	return a.joinWithPath(ctx, sp.ID, sp.FolderID, path, mode)
}

func (a *Agent) joinWithPath(ctx context.Context, spaceID, folderID, path, mode string) error {
	if err := os.MkdirAll(path, 0o755); err != nil {
		return uerr("无法创建文件夹 %s：%v", path, err)
	}
	a.mu.Lock()
	a.cfg.Spaces[folderID] = &LocalSpace{Path: path}
	delete(a.cfg.Former, folderID)
	a.save()
	a.mu.Unlock()
	if mode == "" {
		mode = hub.ModeSendReceive
	}
	err := a.hubDo(ctx, "PUT", "/spaces/"+spaceID+"/members/me", map[string]string{"status": hub.MemberJoined, "mode": mode}, nil)
	if err != nil {
		a.mu.Lock()
		delete(a.cfg.Spaces, folderID)
		a.save()
		a.mu.Unlock()
	}
	return err
}

// LeaveSpace stops syncing on this computer (files are kept).
func (a *Agent) LeaveSpace(ctx context.Context, id string) error {
	sp, _ := a.findSpace(id)
	if sp == nil {
		return uerr("空间不存在")
	}
	a.mu.Lock()
	a.rememberPathLocked(sp.FolderID)
	delete(a.cfg.Spaces, sp.FolderID)
	a.save()
	a.mu.Unlock()
	return a.hubDo(ctx, "DELETE", "/spaces/"+sp.ID+"/members/me", nil, nil)
}

func (a *Agent) DeleteSpace(ctx context.Context, id string) error {
	sp, _ := a.findSpace(id)
	if sp == nil {
		return uerr("空间不存在")
	}
	return a.hubDo(ctx, "DELETE", "/spaces/"+sp.ID, nil, nil)
}

type UpdateSpaceReq struct {
	Name           *string         `json:"name"`
	Ignore         *hub.IgnoreSpec `json:"ignore"`
	VersioningDays *int            `json:"versioningDays"`
	Mode           *string         `json:"mode"`
	Paused         *bool           `json:"paused"`
}

func (a *Agent) UpdateSpace(ctx context.Context, id string, req UpdateSpaceReq) error {
	sp, me := a.findSpace(id)
	if sp == nil {
		return uerr("空间不存在")
	}
	if req.Paused != nil {
		a.mu.Lock()
		if ls := a.cfg.Spaces[sp.FolderID]; ls != nil {
			ls.Paused = *req.Paused
			a.save()
		}
		a.mu.Unlock()
		a.Kick()
	}
	if req.Mode != nil && me != nil {
		if err := a.hubDo(ctx, "PUT", "/spaces/"+sp.ID+"/members/me", map[string]string{"status": me.Status, "mode": *req.Mode}, nil); err != nil {
			return err
		}
	}
	if req.Name != nil || req.Ignore != nil || req.VersioningDays != nil {
		return a.hubDo(ctx, "PATCH", "/spaces/"+sp.ID, map[string]any{"name": req.Name, "ignore": req.Ignore, "versioningDays": req.VersioningDays}, nil)
	}
	return nil
}

// SetMember invites or removes another device from a space.
func (a *Agent) SetMember(ctx context.Context, spaceID, deviceRowID string, invited bool) error {
	if invited {
		return a.hubDo(ctx, "PUT", "/spaces/"+spaceID+"/members/"+deviceRowID, map[string]string{"status": hub.MemberInvited}, nil)
	}
	return a.hubDo(ctx, "DELETE", "/spaces/"+spaceID+"/members/"+deviceRowID, nil, nil)
}

func (a *Agent) Scan(ctx context.Context, id string) error {
	sp, _ := a.findSpace(id)
	st := a.client()
	if sp == nil || st == nil {
		return uerr("空间未在本机同步")
	}
	if guarded, err := a.guardScan(ctx, sp.FolderID); guarded {
		return err // the guard keeps a copy first, then lets the engine scan
	}
	return st.Scan(ctx, sp.FolderID)
}

// RevertLocal undoes local changes in a "download only" space, or pushes
// local state in an "upload only" space.
func (a *Agent) FixLocalChanges(ctx context.Context, id string) error {
	sp, me := a.findSpace(id)
	st := a.client()
	if sp == nil || me == nil || st == nil {
		return uerr("空间未在本机同步")
	}
	if me.Mode == hub.ModeReceiveOnly {
		return st.Revert(ctx, sp.FolderID)
	}
	if me.Mode == hub.ModeSendOnly {
		return st.Override(ctx, sp.FolderID)
	}
	return nil
}

func (a *Agent) LocalPath(id string) string {
	sp, _ := a.findSpace(id)
	if sp == nil {
		return ""
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if ls := a.cfg.Spaces[sp.FolderID]; ls != nil {
		return ls.Path
	}
	return ""
}

// ---- devices ----

func (a *Agent) RenameDevice(ctx context.Context, rowID, name string) error {
	return a.hubDo(ctx, "PATCH", "/devices/"+rowID, map[string]any{"name": name}, nil)
}

func (a *Agent) RemoveDevice(ctx context.Context, rowID string) error {
	a.mu.Lock()
	me := a.cfg.DeviceRowID
	a.mu.Unlock()
	if rowID == me || rowID == "me" {
		return a.Logout(ctx)
	}
	return a.hubDo(ctx, "DELETE", "/devices/"+rowID, nil, nil)
}

func (a *Agent) SetAutoJoin(ctx context.Context, on bool) error {
	return a.hubDo(ctx, "PATCH", "/devices/me", map[string]any{"autoJoin": on}, nil)
}

func (a *Agent) NewLink(ctx context.Context) (map[string]any, error) {
	if err := a.requireLogin(); err != nil {
		return nil, err
	}
	r, err := a.hubClient().NewLink(ctx)
	if err != nil {
		return nil, &UserError{Msg: err.Error()}
	}
	return r, nil
}

// ---- settings ----

type SettingsReq struct {
	SyncRoot      *string `json:"syncRoot"`
	MaxSendKbps   *int    `json:"maxSendKbps"`
	MaxRecvKbps   *int    `json:"maxRecvKbps"`
	Notifications *bool   `json:"notifications"`
	Autostart     *bool   `json:"autostart"`
	CloseToTray   *bool   `json:"closeToTray"`
	DeviceName    *string `json:"deviceName"`
	MCP           *string `json:"mcp"`
	Language      *string `json:"language"`
	TrustNew      *bool   `json:"trustNew"`
	UpdateCheck   *bool   `json:"updateCheck"`
}

func (a *Agent) UpdateSettings(ctx context.Context, r SettingsReq) error {
	if r.Autostart != nil {
		if err := a.shell.SetAutostart(*r.Autostart); err != nil {
			return uerr("设置开机自启失败：%v", err)
		}
	}
	if r.DeviceName != nil && a.cfg.LoggedIn() {
		if err := a.RenameDevice(ctx, "me", *r.DeviceName); err != nil {
			return err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if r.SyncRoot != nil && strings.TrimSpace(*r.SyncRoot) != "" {
		a.cfg.SyncRoot = strings.TrimSpace(*r.SyncRoot)
	}
	if r.MaxSendKbps != nil && *r.MaxSendKbps >= 0 {
		a.cfg.MaxSendKbps = *r.MaxSendKbps
	}
	if r.MaxRecvKbps != nil && *r.MaxRecvKbps >= 0 {
		a.cfg.MaxRecvKbps = *r.MaxRecvKbps
	}
	if r.Notifications != nil {
		a.cfg.Notifications = r.Notifications
	}
	if r.CloseToTray != nil {
		a.cfg.CloseToTray = r.CloseToTray
	}
	if r.Language != nil {
		if *r.Language != "" && i18n.Normalize(*r.Language) == "" {
			return uerr("不支持的语言")
		}
		a.cfg.Language = i18n.Normalize(*r.Language)
		i18n.SetApp(a.langLocked())
		a.lastOverall = "" // re-render tray text
	}
	if r.UpdateCheck != nil {
		a.cfg.UpdateCheck = r.UpdateCheck
	}
	if r.TrustNew != nil {
		a.cfg.TrustNew = *r.TrustNew
	}
	if r.MCP != nil {
		switch *r.MCP {
		case MCPOff, MCPRead, MCPManage:
			a.cfg.MCP = *r.MCP
		default:
			return uerr("无效的智能体权限")
		}
	}
	a.save()
	go a.Kick()
	return nil
}

// CloseToTray tells the shell whether closing the window keeps the app running.
func (a *Agent) CloseToTray() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.CloseToTray == nil || *a.cfg.CloseToTray
}

// Advanced returns access details for the built-in engine web UI.
func (a *Agent) Advanced() map[string]any {
	st := a.client()
	a.mu.Lock()
	defer a.mu.Unlock()
	out := map[string]any{"user": "ferrynest", "password": a.cfg.GUIPassword, "deviceId": a.myID,
		"configDir": a.dir, "listenPort": a.cfg.ListenPort}
	if st != nil {
		out["url"] = st.Base
	}
	if a.eng != nil {
		logs := a.eng.Logs()
		if len(logs) > 80 {
			logs = logs[len(logs)-80:]
		}
		out["logs"] = logs
	}
	return out
}

// TakeDrop returns and clears dropped folder paths.
func (a *Agent) TakeDrop() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	d := a.pendingDrop
	a.pendingDrop = nil
	return d
}

// ClipboardLink returns a connection link found on the clipboard, if any.
func (a *Agent) ClipboardLink() string {
	if t := strings.TrimSpace(a.shell.Clipboard()); hubclient.LooksLikeLink(t) {
		return t
	}
	return ""
}

func (a *Agent) PickFolder(title string) (string, error) { return a.shell.PickFolder(title) }

// SetAllPaused pauses or resumes every space on this computer (tray menu).
func (a *Agent) SetAllPaused(paused bool) {
	a.mu.Lock()
	for _, ls := range a.cfg.Spaces {
		ls.Paused = paused
	}
	a.save()
	a.mu.Unlock()
	a.Kick()
}

// WaitEngineStopped blocks until the engine process has exited (bounded).
func (a *Agent) WaitEngineStopped() {
	if a.eng == nil {
		return
	}
	select {
	case <-a.eng.Done():
	case <-time.After(10 * time.Second):
	}
}

// MCPLevel returns the current AI agent access level.
func (a *Agent) MCPLevel() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.MCPLevel()
}

// Dir returns the configuration directory.
func (a *Agent) Dir() string { return a.dir }

// RecordAgentAction logs an action performed by an AI agent (via MCP) in
// the activity feed and tells the user about it.
func (a *Agent) RecordAgentAction(summary string) { a.RecordAgentActionBy("", "", summary) }

// RecordAgentActionBy logs an action of a named agent, attached to the
// space (folder ID) it concerned, if any.
func (a *Agent) RecordAgentActionBy(agentName, folderID, summary string) {
	a.addActivity(Activity{Time: time.Now(), FolderID: folderID, Path: summary, Action: "agent", Dir: "agent", Agent: agentName})
	body := summary
	if agentName != "" {
		body = agentName + ": " + summary
	}
	a.notify(a.T("智能体操作"), body)
}

// isManagedIgnoreFile recognizes .stignore files written by us (including
// those from before the product was renamed).
func isManagedIgnoreFile(s string) bool {
	for _, m := range []string{"Managed by FerryNest", "由 FerryNest 管理", "Managed by FoldFerry", "由 FoldFerry 管理", "Managed by OpenSync", "由 OpenSync 管理"} {
		if strings.Contains(s, m) {
			return true
		}
	}
	return false
}

// RepairMacApp re-signs the app on this Mac and removes the quarantine
// mark, then restarts the sync engine (see platform.RepairMacApp).
func (a *Agent) RepairMacApp() error {
	err := platform.RepairMacApp()
	st := platform.CheckMacApp()
	a.mu.Lock()
	a.mac = st
	a.mu.Unlock()
	switch {
	case err == nil:
		if a.eng != nil {
			a.eng.Retry()
		}
		return nil
	case errors.Is(err, platform.ErrNotMacApp):
		return uerr("只有从「应用程序」中的 FerryNest.app 运行时才能修复")
	case err.Error() == "dmg":
		return uerr("请先把 FerryNest 拖到「应用程序」文件夹，再从那里打开")
	case err.Error() == "cancelled":
		return uerr("已取消：修复需要输入电脑的登录密码")
	}
	return uerr("修复失败：%v", err)
}
