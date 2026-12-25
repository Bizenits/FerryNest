package agent

import (
	"net"
	"net/url"
	"strings"
)

// insecureHub reports whether the server is reached over plain HTTP in a
// way that other people can listen to: a public address or a host name
// that is not obviously local. Passwords and tokens would be readable.
func insecureHub(hubURL string) bool {
	u, err := url.Parse(hubURL)
	if err != nil || u.Scheme != "http" {
		return false
	}
	h := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip := net.ParseIP(h); ip != nil {
		return !(ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || overlay.Contains(ip))
	}
	if !strings.Contains(h, ".") { // "nas", "localhost"
		return false
	}
	for _, s := range []string{".local", ".lan", ".home", ".internal", ".home.arpa", ".localhost", ".ts.net"} {
		if strings.HasSuffix(h, s) {
			return false
		}
	}
	return true
}

// overlay is the range VPNs such as Tailscale use; they encrypt themselves.
var overlay = &net.IPNet{IP: net.IPv4(100, 64, 0, 0).To4(), Mask: net.CIDRMask(10, 32)}
