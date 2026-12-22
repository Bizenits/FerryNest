package agent

import (
	"context"
	"log"
	"net"
	"net/url"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/hubclient"
	"github.com/Bizenits/FerryNest/internal/netpath"
)

// LANView describes this computer's role as a LAN host.
type LANView struct {
	Host      bool     `json:"host"`
	HubID     string   `json:"hubId,omitempty"`
	Port      int      `json:"port,omitempty"`
	Addresses []string `json:"addresses,omitempty"` // how other computers reach it
	Error     string   `json:"error,omitempty"`
}

func (a *Agent) lanDir() string { return filepath.Join(a.dir, "lanhost") }

// startLANHostLocked starts the embedded hub (caller holds a.mu).
func (a *Agent) startLANHostLocked() error {
	if a.lan != nil {
		return nil
	}
	e, err := hub.StartEmbedded(a.lanDir())
	if err != nil {
		a.lanErr = err.Error()
		return err
	}
	e.HostName = func() string {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.cfg.DeviceName
	}
	a.lan, a.lanErr = e, ""
	// The port may differ from last time (taken by something else).
	if a.cfg.LANHost && a.cfg.HubURL != "" {
		a.cfg.HubURL = "https://" + net.JoinHostPort("127.0.0.1", strconv.Itoa(e.Port))
		a.cfg.HubPin = e.Server.HubID.String()
		a.save()
	}
	return nil
}

// CreateLANHost makes this computer the server for the local network:
// one click, no separate machine, no account password.
func (a *Agent) CreateLANHost(ctx context.Context) error {
	if err := a.requireNotConnected(); err != nil {
		return err
	}
	dev, err := a.deviceInfo(ctx)
	if err != nil {
		return err
	}
	a.mu.Lock()
	if err := a.startLANHostLocked(); err != nil {
		a.mu.Unlock()
		return uerr("无法启动局域网主机：%v", err)
	}
	e := a.lan
	a.mu.Unlock()

	owner := dev.Name
	if u, err := user.Current(); err == nil && u.Username != "" {
		owner = u.Username
		if i := strings.LastIndexAny(owner, `\/`); i >= 0 { // DOMAIN\user on Windows
			owner = owner[i+1:]
		}
	}
	var hubName string
	if info := e.Info(); info.Name == "" || info.Name == "FerryNest" {
		hubName = a.Tf("%s 的同步主机", dev.Name)
		_ = e.Server.SetName(hubName)
	} else {
		hubName = info.Name
	}
	lr, err := e.Server.LocalLogin(owner, &dev)
	if err != nil {
		return uerr("无法启动局域网主机：%v", err)
	}
	pin := e.Server.HubID.String()
	a.mu.Lock()
	a.cfg.LANHost = true
	a.mu.Unlock()
	a.completeLogin("https://"+net.JoinHostPort("127.0.0.1", strconv.Itoa(e.Port)), pin,
		&hubclient.HubInfo{HubID: pin, Name: hubName, LAN: true}, lr)
	return nil
}

// StopLANHost stops serving the LAN and disconnects this computer. Paired
// computers keep syncing with each other but cannot change spaces until
// they connect to a server again.
func (a *Agent) StopLANHost(ctx context.Context) error {
	_ = a.Logout(ctx)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.lan != nil {
		a.lan.Close()
		a.lan = nil
	}
	a.cfg.LANHost = false
	a.save()
	return nil
}

func (a *Agent) lanView() LANView {
	v := LANView{Host: a.cfg.LANHost, Error: a.lanErr}
	if a.lan == nil {
		return v
	}
	v.HubID, v.Port = a.lan.Server.HubID.String(), a.lan.Port
	for _, ifc := range a.ifaces {
		if ifc.Kind != netpath.KindLAN && ifc.Kind != netpath.KindVPN {
			continue
		}
		for _, ip := range ifc.Addrs {
			if !strings.Contains(ip, ":") {
				v.Addresses = append(v.Addresses, net.JoinHostPort(ip, strconv.Itoa(a.lan.Port)))
			}
		}
	}
	return v
}

// LANHostItem is a host found on the network for the onboarding list.
type LANHostItem struct {
	hub.LANHost
	Self bool `json:"self"`
}

// FindLANHosts lists FerryNest hosts on the local network.
func (a *Agent) FindLANHosts() []LANHostItem {
	hosts := hub.FindLANHosts(1200 * time.Millisecond)
	a.mu.Lock()
	self := ""
	if a.lan != nil {
		self = a.lan.Server.HubID.String()
	}
	a.mu.Unlock()
	out := []LANHostItem{}
	for _, h := range hosts {
		out = append(out, LANHostItem{LANHost: h, Self: h.HubID == self})
	}
	return out
}

// refindHub looks for our server by its ID after its address changed
// (new DHCP lease, other Wi-Fi): LAN hosts and standalone servers both
// answer LAN queries. Returns true when the URL was updated.
func (a *Agent) refindHub() bool {
	a.mu.Lock()
	pin, id, cur, lanHost := a.cfg.HubPin, a.cfg.HubID, a.cfg.HubURL, a.cfg.LANHost
	if pin != "" {
		id = pin
	}
	if id == "" || lanHost || time.Since(a.lastRefind) < 15*time.Second {
		a.mu.Unlock()
		return false
	}
	a.lastRefind = time.Now()
	a.mu.Unlock()
	u, err := url.Parse(cur)
	if err != nil || (u.Hostname() != "" && net.ParseIP(u.Hostname()) == nil) {
		return false // a name, not an address: DNS takes care of it
	}
	for _, h := range hub.FindLANHubs(1500 * time.Millisecond) {
		if h.HubID != id || strings.EqualFold(h.URL, cur) {
			continue
		}
		curPort := u.Port()
		if curPort == "" {
			curPort = map[string]string{"http": "80", "https": "443"}[u.Scheme]
		}
		moved := true
		for _, ip := range h.IPs {
			if ip == u.Hostname() && curPort == strconv.Itoa(h.Port) {
				moved = false // still answers at our address: only briefly down
			}
		}
		if !moved {
			return false
		}
		if pin == "" {
			// Not pinned (plain standalone server): check that the new
			// address really is the same server before using it.
			ctx, cancel := context.WithTimeout(a.rootCtx, 4*time.Second)
			info, err := hubclient.New(h.URL, "").Info(ctx)
			cancel()
			if err != nil || info.HubID != id {
				continue
			}
		} else if strings.HasPrefix(h.URL, "http://") {
			continue // a pinned server never downgrades to plain HTTP
		}
		a.mu.Lock()
		a.cfg.HubURL = h.URL
		a.save()
		a.mu.Unlock()
		log.Printf("server moved: %s → %s", cur, h.URL)
		return true
	}
	return false
}

// NewPairCode asks the hub for a 6-digit pairing code for this account.
func (a *Agent) NewPairCode(ctx context.Context) (map[string]any, error) {
	if err := a.requireLogin(); err != nil {
		return nil, err
	}
	var r map[string]any
	if err := a.hubClient().Do(ctx, "POST", "/pair/codes", nil, &r); err != nil {
		return nil, &UserError{Msg: err.Error()}
	}
	a.mu.Lock()
	r["hubName"], r["lan"] = a.cfg.HubName, a.cfg.HubPin != ""
	r["hubUrl"] = a.cfg.HubURL
	if a.cfg.LANHost {
		if v := a.lanView(); len(v.Addresses) > 0 {
			r["hubUrl"] = "https://" + v.Addresses[0]
		}
	}
	a.mu.Unlock()
	return r, nil
}

// PairCodeStatus reports whether a code was used.
func (a *Agent) PairCodeStatus(ctx context.Context, code string) (map[string]any, error) {
	var r map[string]any
	if err := a.hubClient().Do(ctx, "GET", "/pair/codes/"+url.PathEscape(code), nil, &r); err != nil {
		return nil, &UserError{Msg: err.Error()}
	}
	if r["status"] == "used" {
		go a.refreshState(a.rootCtx)
	}
	return r, nil
}

// AdminDo forwards a server administration request (only for admins).
func (a *Agent) AdminDo(ctx context.Context, method, path string, body any) (any, error) {
	a.mu.Lock()
	admin := a.cfg.IsAdmin
	a.mu.Unlock()
	if !admin {
		return nil, uerr("需要管理员权限")
	}
	if !strings.HasPrefix(path, "/admin/") || strings.Contains(path, "..") {
		return nil, uerr("无效的请求")
	}
	var out any
	if err := a.hubDo(ctx, method, path, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}
