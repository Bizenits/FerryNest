package agent

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/hubhost"
	"github.com/Bizenits/FerryNest/internal/i18n"
)

// This file lets the desktop app run the standalone server (the same one
// as ferrynest-hub, same data folder, same ports) for users who used to
// start it in a terminal: one click instead of a command, and it comes
// back whenever FerryNest starts.

// HostedView is this computer's role as the (standalone) server.
type HostedView struct {
	DataDir string `json:"dataDir,omitempty"` // set when FerryNest runs the server here
	Running bool   `json:"running"`
	Port    int    `json:"port,omitempty"`
	Error   string `json:"error,omitempty"`
}

// startHostedLocked starts the server from cfg.HostedHub (caller holds a.mu).
func (a *Agent) startHostedLocked() error {
	if a.hosted != nil || a.cfg.HostedHub == "" {
		return nil
	}
	o := hubhost.Options{DataDir: a.cfg.HostedHub, Beacon: true,
		HTTPAddr: os.Getenv("FERRYNEST_HTTP"), DiscoAddr: os.Getenv("FERRYNEST_DISCO"),
		RelayAddr: os.Getenv("FERRYNEST_RELAY"), StunAddr: os.Getenv("FERRYNEST_STUN"),
		DeviceName: func() string {
			a.mu.Lock()
			defer a.mu.Unlock()
			return a.cfg.DeviceName
		}}
	o.BasePort, _ = strconv.Atoi(os.Getenv("FERRYNEST_BASE_PORT"))
	// Keep the address the other computers already use (the server may
	// have been started with another port than its default).
	if u, err := url.Parse(a.cfg.HubURL); err == nil && o.HTTPAddr == "" && u.Port() != "" && isLocalHost(u.Hostname()) {
		o.HTTPAddr = ":" + u.Port()
	}
	h, err := hubhost.Start(o)
	if err != nil {
		a.hostedErr = hostedError(err)
		return err
	}
	a.hosted, a.hostedErr = h, ""
	log.Printf("server running from %s on :%d", a.cfg.HostedHub, h.HTTPPort)
	return nil
}

const msgPortInUse = "端口被占用：原来的服务器可能还在终端或其它程序里运行。先关掉它（在那个终端窗口按 Ctrl+C），再点“启动”。"

func hostedError(err error) string {
	var inUse *hubhost.ErrInUse
	if errors.As(err, &inUse) {
		return msgPortInUse
	}
	return err.Error()
}

func (a *Agent) hostedView() HostedView {
	v := HostedView{DataDir: a.cfg.HostedHub, Error: a.hostedErr}
	if v.Error == msgPortInUse {
		v.Error = i18n.T(a.langLocked(), msgPortInUse)
	}
	if a.hosted != nil {
		v.Running, v.Port = true, a.hosted.HTTPPort
	}
	return v
}

// HostServer runs the server whose data is in dir inside FerryNest and
// remembers it, so it starts again with the app.
func (a *Agent) HostServer(ctx context.Context, dir string) error {
	dir = strings.TrimSpace(dir)
	if dir == "" {
		return uerr("请选择服务器的数据文件夹")
	}
	if abs, err := filepath.Abs(dir); err == nil {
		dir = abs
	}
	if !hubhost.HasData(dir) {
		return uerr("这个文件夹里没有服务器数据（找不到 hub.json）")
	}
	a.mu.Lock()
	if a.cfg.LANHost {
		a.mu.Unlock()
		return uerr("这台电脑已经是局域网主机")
	}
	if a.hosted != nil && a.hosted.DataDir == dir {
		a.mu.Unlock()
		return nil
	}
	if a.hosted != nil {
		a.hosted.Close()
		a.hosted = nil
	}
	prev := a.cfg.HostedHub
	a.cfg.HostedHub = dir
	err := a.startHostedLocked()
	if err != nil {
		a.cfg.HostedHub = prev
		msg := a.hostedErr
		a.mu.Unlock()
		if msg == msgPortInUse {
			return uerr(msgPortInUse)
		}
		return uerr("无法启动服务器：%s", msg)
	}
	a.save()
	a.lastRefind = time.Time{}
	a.mu.Unlock()
	a.kickHub()
	return nil
}

// StopHostedServer stops running the server here and forgets it.
func (a *Agent) StopHostedServer() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hosted != nil {
		a.hosted.Close()
		a.hosted = nil
	}
	a.cfg.HostedHub, a.hostedErr = "", ""
	a.save()
}

// kickHub restarts the hub loop so a reachable server is used at once.
func (a *Agent) kickHub() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.cfg.LoggedIn() {
		a.startHubLocked()
	}
}

// ServerCandidate is a server data folder found on this computer.
type ServerCandidate struct {
	Path     string    `json:"path"`
	HubID    string    `json:"hubId"`
	Name     string    `json:"name"`
	Users    int       `json:"users"`
	Modified time.Time `json:"modified"`
	Ours     bool      `json:"ours"` // the server this computer is connected to
}

var skipDirs = map[string]bool{
	"Library": true, "Applications": true, "Pictures": true, "Music": true, "Movies": true,
	"node_modules": true, "AppData": true, "Application Data": true, "go": true, "vendor": true,
}

// FindServerData looks for server data folders (with hub.json) in the
// usual places: the home folder a few levels down, and where the hub's
// install script and Docker examples put it.
func (a *Agent) FindServerData(ctx context.Context) []ServerCandidate {
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	a.mu.Lock()
	ourID := a.cfg.HubID
	if ourID == "" {
		ourID = a.cfg.HubPin
	}
	lanDir := a.lanDir()
	a.mu.Unlock()

	seen := map[string]bool{}
	var out []ServerCandidate
	add := func(dir string) {
		if seen[dir] || dir == lanDir || !hubhost.HasData(dir) {
			return
		}
		seen[dir] = true
		c := ServerCandidate{Path: dir}
		if id, err := hub.ReadHubID(filepath.Join(dir, "hub-cert.pem")); err == nil {
			c.HubID = id.String()
		}
		if st, err := os.Stat(filepath.Join(dir, "hub.json")); err == nil {
			c.Modified = st.ModTime()
		}
		c.Name, c.Users = peekHubData(filepath.Join(dir, "hub.json"))
		c.Ours = c.HubID != "" && c.HubID == ourID
		out = append(out, c)
	}
	var roots []string
	if home, err := os.UserHomeDir(); err == nil {
		roots = append(roots, home)
	}
	if wd, err := os.Getwd(); err == nil {
		add(filepath.Join(wd, "data"))
		add(wd)
	}
	for _, d := range []string{"/var/lib/ferrynest-hub", "/usr/local/var/ferrynest-hub", "/opt/ferrynest-hub/data", "/opt/homebrew/var/ferrynest-hub"} {
		add(d)
	}
	for _, root := range roots {
		base := strings.Count(root, string(filepath.Separator))
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if ctx.Err() != nil {
				return filepath.SkipAll
			}
			if err != nil || !d.IsDir() {
				return nil
			}
			name := d.Name()
			if p != root && (strings.HasPrefix(name, ".") || skipDirs[name]) {
				return filepath.SkipDir
			}
			if strings.Count(p, string(filepath.Separator))-base > 4 {
				return filepath.SkipDir
			}
			add(p)
			return nil
		})
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Ours != out[j].Ours {
			return out[i].Ours
		}
		return out[i].Modified.After(out[j].Modified)
	})
	return out
}

func peekHubData(path string) (name string, users int) {
	b, err := os.ReadFile(path)
	if err != nil {
		return "", 0
	}
	var d struct {
		Settings struct {
			HubName string `json:"hubName"`
		} `json:"settings"`
		Users []json.RawMessage `json:"users"`
	}
	_ = json.Unmarshal(b, &d)
	return d.Settings.HubName, len(d.Users)
}

// HubDiagnosis explains in plain words why the server can't be reached.
type HubDiagnosis struct {
	// ok | no-network | refused | timeout | dns | error
	Kind    string     `json:"kind"`
	Host    string     `json:"host"`
	Port    int        `json:"port"`
	Local   bool       `json:"local"`  // the server address is this computer
	Detail  string     `json:"detail"` // technical error, for "高级信息"
	Hosted  HostedView `json:"hosted"`
	LANHost bool       `json:"lanHost"`
	// CanHost: FerryNest can run this server here (address is this
	// computer and it is a standalone server).
	CanHost bool `json:"canHost"`
}

// DiagnoseHub checks the server address and classifies the failure.
func (a *Agent) DiagnoseHub(ctx context.Context) HubDiagnosis {
	a.mu.Lock()
	hubURL, hubErr, online := a.cfg.HubURL, a.hubErr, a.hubOnline
	d := HubDiagnosis{Hosted: a.hostedView(), LANHost: a.cfg.LANHost}
	pinned := a.cfg.HubPin != ""
	a.mu.Unlock()

	u, err := url.Parse(hubURL)
	if err != nil || u.Hostname() == "" {
		d.Kind, d.Detail = "error", "no server address"
		return d
	}
	d.Host = u.Hostname()
	d.Port, _ = strconv.Atoi(u.Port())
	if d.Port == 0 {
		d.Port = 80
		if u.Scheme == "https" {
			d.Port = 443
		}
	}
	d.Local = isLocalHost(d.Host)
	d.CanHost = d.Local && !pinned && !d.LANHost
	if online {
		d.Kind = "ok"
		return d
	}
	d.Detail = hubErr
	if !hasNetwork() && !d.Local {
		d.Kind = "no-network"
		return d
	}
	ips, err := net.DefaultResolver.LookupHost(ctx, d.Host)
	if err != nil || len(ips) == 0 {
		d.Kind = "dns"
		if err != nil {
			d.Detail = err.Error()
		}
		return d
	}
	conn, err := (&net.Dialer{Timeout: 4 * time.Second}).DialContext(ctx, "tcp", net.JoinHostPort(d.Host, strconv.Itoa(d.Port)))
	switch {
	case err == nil:
		conn.Close()
		d.Kind = "error" // port open but the server answers wrongly
	case errors.Is(err, syscall.ECONNREFUSED) || strings.Contains(strings.ToLower(err.Error()), "refused"):
		d.Kind, d.Detail = "refused", err.Error()
	default:
		d.Kind, d.Detail = "timeout", err.Error()
	}
	return d
}

func isLocalHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if ip.IsLoopback() {
		return true
	}
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
			return true
		}
	}
	return false
}

func hasNetwork() bool {
	ifs, err := net.Interfaces()
	if err != nil {
		return true
	}
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := ifc.Addrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && !n.IP.IsLinkLocalUnicast() {
				return true
			}
		}
	}
	return false
}
