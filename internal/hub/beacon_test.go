package hub

import (
	"net"
	"testing"
)

func TestBeaconAnswersOnlyLocalNetwork(t *testing.T) {
	for ip, want := range map[string]bool{
		"127.0.0.1": true, "192.168.36.117": true, "10.1.2.3": true, "172.20.0.5": true,
		"169.254.1.1": true, "100.101.102.103": true, "fd00::1": true,
		"8.8.8.8": false, "1.2.3.4": false, "2001:4860::8888": false,
	} {
		if got := lanSource(net.ParseIP(ip)); got != want {
			t.Errorf("lanSource(%s) = %v, want %v", ip, got, want)
		}
	}
}
