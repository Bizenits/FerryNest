// Package netpath finds the network paths a computer can be reached on
// (physical LAN, VPN/overlay tunnels such as Tailscale, ZeroTier or
// WireGuard) and measures which path to a peer is the fastest.
package netpath

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"sort"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/devid"
)

// Interface kinds.
const (
	KindLAN     = "lan"     // Ethernet / Wi-Fi
	KindVPN     = "vpn"     // overlay network that peers can reach (Tailscale, ZeroTier, WireGuard…)
	KindProxy   = "proxy"   // TUN of a proxy tool (Clash, Surge, sing-box): not reachable, ignored
	KindVirtual = "virtual" // Docker, VM bridges: ignored
	KindWAN     = "wan"     // public address learned from discovery
)

// Interface is a classified local network interface.
type Interface struct {
	Name  string   `json:"name"`
	Kind  string   `json:"kind"`
	Label string   `json:"label"`
	Addrs []string `json:"addrs"`
}

var (
	cgnat   = netip.MustParsePrefix("100.64.0.0/10") // Tailscale
	fakeIP  = netip.MustParsePrefix("198.18.0.0/15") // Clash/Surge/sing-box fake-ip TUN
	tsULA   = netip.MustParsePrefix("fd7a:115c:a1e0::/48")
	linkLoc = netip.MustParsePrefix("169.254.0.0/16")
)

func has(name string, subs ...string) bool {
	for _, s := range subs {
		if strings.Contains(name, s) {
			return true
		}
	}
	return false
}

// Classify decides what an interface is from its name and addresses.
func Classify(name string, addrs []netip.Addr) (kind, label string) {
	n := strings.ToLower(name)
	for _, a := range addrs {
		if fakeIP.Contains(a) {
			return KindProxy, proxyLabel(n)
		}
	}
	switch {
	case has(n, "docker", "br-", "veth", "vmnet", "vboxnet", "virbr", "vethernet", "cni", "flannel", "lxc", "podman", "bridge", "awdl", "llw", "anpi", "ap1"):
		return KindVirtual, name
	case has(n, "clash", "mihomo", "meta", "surge", "sing", "v2ray", "xray", "stash", "shadowrocket"):
		return KindProxy, proxyLabel(n)
	case has(n, "tailscale"):
		return KindVPN, "Tailscale"
	case strings.HasPrefix(n, "zt") || has(n, "zerotier"):
		return KindVPN, "ZeroTier"
	case strings.HasPrefix(n, "wg") || has(n, "wireguard"):
		return KindVPN, "WireGuard"
	}
	for _, a := range addrs {
		if cgnat.Contains(a) || tsULA.Contains(a) {
			return KindVPN, "Tailscale"
		}
	}
	switch {
	case has(n, "tun", "tap", "utun", "ppp", "ipsec", "vpn", "wintun", "openvpn", "nebula", "netbird", "headscale", "easytier", "n2n"):
		return KindVPN, "VPN"
	case has(n, "wi-fi", "wifi", "wlan", "wlp", "wireless", "无线"):
		return KindLAN, "Wi-Fi"
	case n == "en0" && len(addrs) > 0: // macOS: en0 is Wi-Fi on laptops, Ethernet on desktops
		return KindLAN, "Wi-Fi/Ethernet"
	}
	return KindLAN, "Ethernet"
}

func proxyLabel(n string) string {
	switch {
	case has(n, "surge"):
		return "Surge"
	case has(n, "sing"):
		return "sing-box"
	}
	return "Clash/TUN"
}

// Interfaces lists usable interfaces with their kind.
func Interfaces() []Interface {
	ifs, err := net.Interfaces()
	if err != nil {
		return nil
	}
	var out []Interface
	for _, ifc := range ifs {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		raw, _ := ifc.Addrs()
		var addrs []netip.Addr
		for _, a := range raw {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip, ok := netip.AddrFromSlice(ipn.IP)
			if !ok {
				continue
			}
			ip = ip.Unmap()
			if ip.IsLinkLocalUnicast() || linkLoc.Contains(ip) || ip.IsLoopback() {
				continue
			}
			addrs = append(addrs, ip)
		}
		if len(addrs) == 0 {
			continue
		}
		kind, label := Classify(ifc.Name, addrs)
		it := Interface{Name: ifc.Name, Kind: kind, Label: label}
		for _, a := range addrs {
			it.Addrs = append(it.Addrs, a.String())
		}
		out = append(out, it)
	}
	sort.SliceStable(out, func(i, j int) bool { return rank(out[i].Kind) < rank(out[j].Kind) })
	return out
}

func rank(kind string) int {
	switch kind {
	case KindLAN:
		return 0
	case KindVPN:
		return 1
	case KindWAN:
		return 2
	}
	return 3
}

// Fingerprint changes whenever the usable addresses change (network switch,
// VPN up/down, new DHCP lease).
func Fingerprint(ifs []Interface) string {
	var parts []string
	for _, i := range ifs {
		if i.Kind == KindLAN || i.Kind == KindVPN {
			parts = append(parts, i.Name+"="+strings.Join(i.Addrs, ","))
		}
	}
	sort.Strings(parts)
	return strings.Join(parts, ";")
}

// Result is the measurement of one path to a peer.
type Result struct {
	Kind    string    `json:"kind"`
	Label   string    `json:"label"`
	Addr    string    `json:"addr"` // ip:port
	OK      bool      `json:"ok"`
	RTTms   float64   `json:"rttMs"`
	Error   string    `json:"error,omitempty"`
	Checked time.Time `json:"checked"`
}

// ErrWrongPeer means something answered that is not the expected device
// (for example a proxy TUN accepting every connection).
var ErrWrongPeer = errors.New("another device answered")

// Probe opens a TLS connection to a peer's sync port and checks that the
// certificate belongs to deviceID. The handshake time is the latency; a
// proxy that accepts connections locally cannot fake it.
func Probe(ctx context.Context, addr, deviceID string, timeout time.Duration) (time.Duration, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	d := &tls.Dialer{Config: &tls.Config{
		InsecureSkipVerify: true,
		NextProtos:         []string{"bep/1.0"},
		MinVersion:         tls.VersionTLS13,
	}}
	start := time.Now()
	c, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return 0, err
	}
	rtt := time.Since(start)
	defer c.Close()
	cs := c.(*tls.Conn).ConnectionState()
	if len(cs.PeerCertificates) == 0 || devid.FromCert(cs.PeerCertificates[0].Raw).String() != devid.Normalize(deviceID) {
		return 0, ErrWrongPeer
	}
	return rtt, nil
}

// Best picks the preferred path: the lowest latency, but a physical LAN
// path wins over a tunnel and a tunnel over the public internet unless the
// other is clearly faster (more than 30% and 3 ms).
func Best(rs []Result) *Result {
	var best *Result
	for i := range rs {
		r := &rs[i]
		if !r.OK {
			continue
		}
		if best == nil || better(r, best) {
			best = r
		}
	}
	return best
}

func better(a, b *Result) bool {
	if rank(a.Kind) == rank(b.Kind) {
		return a.RTTms < b.RTTms
	}
	clearlyFaster := func(x, y *Result) bool { return x.RTTms < y.RTTms*0.7 && y.RTTms-x.RTTms > 3 }
	if rank(a.Kind) < rank(b.Kind) {
		return !clearlyFaster(b, a)
	}
	return clearlyFaster(a, b)
}
