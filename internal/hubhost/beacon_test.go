package hubhost

import (
	"net"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/hub"
)

// A standalone server answers LAN queries, so clients can find it again
// by its ID after its address changed; onboarding still lists only hubs
// running inside desktop clients.
func TestStandaloneServerAnswersLANQueries(t *testing.T) {
	u, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	p := u.LocalAddr().(*net.UDPAddr).Port
	u.Close()
	t.Setenv("FERRYNEST_LAN_PORT", strconv.Itoa(p))

	o := opts(t.TempDir(), t)
	o.Beacon = true
	h, err := Start(o)
	if err != nil {
		t.Fatal(err)
	}
	defer h.Close()
	id := h.Server.HubID.String()

	var found *hub.LANHost
	for i := 0; i < 3 && found == nil; i++ {
		for _, x := range hub.FindLANHubs(600 * time.Millisecond) {
			if x.HubID == id {
				x := x
				found = &x
			}
		}
	}
	if found == nil {
		t.Fatal("standalone server not found on the LAN")
	}
	if !strings.HasPrefix(found.URL, "http://") || !strings.HasSuffix(found.URL, ":"+strconv.Itoa(h.HTTPPort)) {
		t.Fatalf("URL = %s", found.URL)
	}
	for _, x := range hub.FindLANHosts(600 * time.Millisecond) {
		if x.HubID == id {
			t.Fatal("standalone server must not be offered as a LAN host in onboarding")
		}
	}
}
