package netpath

import (
	"net/netip"
	"testing"
)

func addrs(s ...string) []netip.Addr {
	var out []netip.Addr
	for _, x := range s {
		out = append(out, netip.MustParseAddr(x))
	}
	return out
}

func TestClassify(t *testing.T) {
	cases := []struct {
		name  string
		addrs []netip.Addr
		kind  string
		label string
	}{
		{"en0", addrs("192.168.1.5"), KindLAN, "Wi-Fi/Ethernet"},
		{"eth0", addrs("10.0.0.2"), KindLAN, "Ethernet"},
		{"Wi-Fi", addrs("192.168.1.9"), KindLAN, "Wi-Fi"},
		{"wlp3s0", addrs("192.168.1.9"), KindLAN, "Wi-Fi"},
		{"tailscale0", addrs("100.101.2.3"), KindVPN, "Tailscale"},
		{"utun4", addrs("100.88.1.2"), KindVPN, "Tailscale"},
		{"utun3", addrs("198.18.0.1"), KindProxy, "Clash/TUN"},
		{"Meta", addrs("198.18.0.1"), KindProxy, "Clash/TUN"},
		{"ztabcdef", addrs("10.147.17.5"), KindVPN, "ZeroTier"},
		{"ZeroTier One [8056c2e21c000001]", addrs("10.147.17.5"), KindVPN, "ZeroTier"},
		{"wg0", addrs("10.8.0.2"), KindVPN, "WireGuard"},
		{"utun7", addrs("10.9.0.2"), KindVPN, "VPN"},
		{"docker0", addrs("172.17.0.1"), KindVirtual, "docker0"},
		{"vEthernet (WSL)", addrs("172.20.0.1"), KindVirtual, "vEthernet (WSL)"},
	}
	for _, c := range cases {
		k, l := Classify(c.name, c.addrs)
		if k != c.kind || l != c.label {
			t.Errorf("%s: got %s/%s want %s/%s", c.name, k, l, c.kind, c.label)
		}
	}
}

func TestBest(t *testing.T) {
	rs := []Result{
		{Kind: KindVPN, Addr: "vpn", OK: true, RTTms: 4},
		{Kind: KindLAN, Addr: "lan", OK: true, RTTms: 5},
		{Kind: KindWAN, Addr: "wan", OK: true, RTTms: 30},
		{Kind: KindLAN, Addr: "dead", OK: false},
	}
	if b := Best(rs); b.Addr != "lan" {
		t.Fatalf("LAN should win over a slightly faster tunnel, got %s", b.Addr)
	}
	rs[1].RTTms = 40 // LAN path congested / via slow repeater
	if b := Best(rs); b.Addr != "vpn" {
		t.Fatalf("clearly faster tunnel should win, got %s", b.Addr)
	}
	if Best([]Result{{OK: false}}) != nil {
		t.Fatal("no path expected")
	}
}
