package agent

import (
	"context"
	"log"
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/netpath"
)

// Multi-path selection.
//
// Every computer publishes the addresses it can be reached on directly –
// physical LAN and VPN/overlay interfaces (Tailscale, ZeroTier, WireGuard…),
// never proxy TUNs or Docker bridges – through its heartbeat. Each peer
// measures every path with a real TLS handshake against the expected
// device certificate, picks the best one and steers the engine to it:
// the peer's address list starts with the best path, other kinds are left
// out, and a winning VPN address is treated as LAN so it beats the public
// internet and the relay. Measurements repeat every few minutes and right
// away when a network interface or a peer's addresses change.

const (
	probeInterval = 3 * time.Minute
	probeTimeout  = 2500 * time.Millisecond
)

func (a *Agent) kickPaths() {
	select {
	case a.pathKick <- struct{}{}:
	default:
	}
}

func (a *Agent) pathLoop(ctx context.Context) {
	t := time.NewTicker(10 * time.Second)
	defer t.Stop()
	var lastProbe time.Time
	lastPeers := ""
	first := true
	for {
		ifs := netpath.Interfaces()
		fp := netpath.Fingerprint(ifs)
		a.mu.Lock()
		changed := fp != a.ifaceFP
		a.ifaces, a.ifaceFP = ifs, fp
		loggedIn := a.cfg.LoggedIn() && !a.revoked
		peersFP := a.peerEndpointsFPLocked()
		a.mu.Unlock()
		if changed && !first {
			log.Printf("network changed: %s", fp)
			if loggedIn {
				go a.sendHeartbeat(ctx) // tell peers about our new addresses now
			}
		}
		kicked := false
		select {
		case <-a.pathKick:
			kicked = true
		default:
		}
		if loggedIn && (changed || kicked || peersFP != lastPeers || time.Since(lastProbe) > probeInterval) {
			lastProbe, lastPeers = time.Now(), peersFP
			if a.probePeers(ctx) {
				a.Kick()
			}
		}
		first = false
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-a.pathKick:
			a.kickPaths() // handled at the top of the next round
		}
	}
}

// endpointsLocked lists this computer's direct addresses for peers.
func (a *Agent) endpointsLocked() []hub.Endpoint {
	var out []hub.Endpoint
	if devFlag("FERRYNEST_DEV_RELAY_ONLY") {
		return out
	}
	port := strconv.Itoa(a.cfg.ListenPort)
	for _, ifc := range a.ifaces {
		if ifc.Kind != netpath.KindLAN && ifc.Kind != netpath.KindVPN {
			continue
		}
		for _, ip := range ifc.Addrs {
			if strings.Contains(ip, ":") && ifc.Kind == netpath.KindLAN {
				continue // IPv6 LAN addresses are found by the engine's local discovery
			}
			out = append(out, hub.Endpoint{Kind: ifc.Kind, Label: ifc.Label, Addr: net.JoinHostPort(ip, port)})
		}
	}
	return out
}

func (a *Agent) peerEndpointsLocked(rowID string) []hub.Endpoint {
	if p, ok := a.peers[rowID]; ok && len(p.Status.Endpoints) > 0 {
		return p.Status.Endpoints
	}
	if a.hubState != nil {
		for _, d := range a.hubState.Devices {
			if d.ID == rowID {
				return d.Status.Endpoints
			}
		}
	}
	return nil
}

func (a *Agent) peerEndpointsFPLocked() string {
	if a.hubState == nil {
		return ""
	}
	var parts []string
	for _, d := range a.hubState.Devices {
		for _, e := range a.peerEndpointsLocked(d.ID) {
			parts = append(parts, d.ID+"="+e.Addr)
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, ",")
}

// classifyAddr guesses the kind of an address learned from discovery.
func classifyAddr(host string) (kind, label string) {
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return netpath.KindWAN, ""
	}
	ip = ip.Unmap()
	switch {
	case netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(ip):
		return netpath.KindVPN, "Tailscale"
	case ip.IsPrivate():
		return netpath.KindLAN, ""
	}
	return netpath.KindWAN, ""
}

type probeTarget struct {
	stID          string
	result        netpath.Result
	fromDiscovery bool
}

// probePeers measures all paths to all peers. Returns true when the best
// path of any peer changed.
func (a *Agent) probePeers(ctx context.Context) bool {
	st := a.client()
	if st == nil {
		return false
	}
	a.mu.Lock()
	state := a.hubState
	myID := a.myID
	var targets []probeTarget
	if state != nil {
		for _, d := range state.Devices {
			if d.DeviceID == myID || d.DeviceID == "" {
				continue
			}
			for _, e := range a.peerEndpointsLocked(d.ID) {
				targets = append(targets, probeTarget{d.DeviceID, netpath.Result{Kind: e.Kind, Label: e.Label, Addr: e.Addr}, false})
			}
		}
	}
	a.mu.Unlock()
	if state == nil {
		return false
	}
	// addresses the engine discovered (LAN broadcasts, global discovery)
	c, cancel := context.WithTimeout(ctx, 5*time.Second)
	cache, _ := st.DiscoveryCache(c)
	cancel()
	known := map[string]bool{}
	for _, t := range targets {
		known[t.stID+"|"+t.result.Addr] = true
	}
	for stID, addrs := range cache {
		for _, raw := range addrs {
			u, err := url.Parse(raw)
			if err != nil || u.Scheme != "tcp" && u.Scheme != "tcp4" && u.Scheme != "tcp6" {
				continue
			}
			host := u.Hostname()
			if host == "" || net.ParseIP(host) == nil || net.ParseIP(host).IsUnspecified() || u.Port() == "" || known[stID+"|"+u.Host] {
				continue
			}
			kind, label := classifyAddr(host)
			known[stID+"|"+u.Host] = true
			targets = append(targets, probeTarget{stID, netpath.Result{Kind: kind, Label: label, Addr: u.Host}, true})
		}
	}

	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for i := range targets {
		wg.Add(1)
		go func(t *probeTarget) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			rtt, err := netpathProbe(ctx, t.result.Addr, t.stID)
			t.result.Checked = time.Now()
			if err != nil {
				t.result.Error = probeError(err)
				return
			}
			t.result.OK = true
			t.result.RTTms = float64(rtt.Microseconds()) / 1000
		}(&targets[i])
	}
	wg.Wait()

	res := map[string][]netpath.Result{}
	for _, t := range targets {
		// Addresses the peer did not publish itself are only worth showing
		// when they work (discovery caches keep stale ones).
		if !t.result.OK && t.fromDiscovery {
			continue
		}
		res[t.stID] = append(res[t.stID], t.result)
	}
	for id := range res {
		rs := res[id]
		sort.SliceStable(rs, func(i, j int) bool {
			if rs[i].OK != rs[j].OK {
				return rs[i].OK
			}
			return rs[i].RTTms < rs[j].RTTms
		})
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	changed := false
	for id, rs := range res {
		if bestAddr(a.paths[id]) != bestAddr(rs) {
			changed = true
		}
	}
	for id := range a.paths {
		if _, ok := res[id]; !ok {
			changed = true
		}
	}
	a.paths = res
	return changed
}

// netpathProbe is swappable in tests.
var netpathProbe = func(ctx context.Context, addr, deviceID string) (time.Duration, error) {
	return netpath.Probe(ctx, addr, deviceID, probeTimeout)
}

func probeError(err error) string {
	switch {
	case err == netpath.ErrWrongPeer:
		return "wrong-peer"
	case strings.Contains(err.Error(), "timeout") || strings.Contains(err.Error(), "deadline"):
		return "timeout"
	case strings.Contains(err.Error(), "refused"):
		return "refused"
	}
	return "unreachable"
}

func bestAddr(rs []netpath.Result) string {
	if b := netpath.Best(rs); b != nil {
		return b.Addr
	}
	return ""
}

// peerAddressesLocked returns the engine address list for a peer and,
// when the best path is a tunnel, the network to treat as local.
func (a *Agent) peerAddressesLocked(stID, rowID string) ([]string, string) {
	if devFlag("FERRYNEST_DEV_RELAY_ONLY") {
		return []string{"dynamic"}, ""
	}
	rs := a.paths[stID]
	best := netpath.Best(rs)
	if best == nil {
		// not measured yet: let the engine try every published path
		var out []string
		for _, e := range a.peerEndpointsLocked(rowID) {
			out = append(out, "tcp://"+e.Addr)
		}
		return append(out, "dynamic"), ""
	}
	out := []string{"tcp://" + best.Addr}
	for _, r := range rs {
		if r.OK && r.Kind == best.Kind && r.Addr != best.Addr {
			out = append(out, "tcp://"+r.Addr)
		}
	}
	out = append(out, "dynamic")
	local := ""
	if best.Kind == netpath.KindVPN {
		if host, _, err := net.SplitHostPort(best.Addr); err == nil {
			if ip, err := netip.ParseAddr(host); err == nil {
				local = netip.PrefixFrom(ip, ip.BitLen()).String()
			}
		}
	}
	return out, local
}

// PathView is shown on the device card.
type PathView struct {
	netpath.Result
	Best   bool `json:"best"`
	Active bool `json:"active"`
}

func (a *Agent) pathViewsLocked(stID string) []PathView {
	rs := a.paths[stID]
	best := bestAddr(rs)
	active := ""
	if c, ok := a.conns.Connections[stID]; ok && c.Connected {
		if u, err := url.Parse(c.Address); err == nil && u.Host != "" {
			active = u.Host
		} else {
			active = c.Address
		}
	}
	out := []PathView{}
	for _, r := range rs {
		out = append(out, PathView{Result: r, Best: r.Addr == best, Active: r.Addr == active})
	}
	return out
}
