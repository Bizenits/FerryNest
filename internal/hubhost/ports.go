package hubhost

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"

	"github.com/Bizenits/FerryNest/internal/hub"
)

// DefaultBasePort starts the block of five consecutive ports a hub uses:
//
//	base    TCP  web page and API
//	base+1  TCP  device discovery
//	base+2  TCP  relay
//	base+3  UDP  STUN
//	base+4  UDP  STUN (second port, for NAT type detection)
//
// One block is easy to remember, to forward on a router and to move as a
// whole. Clients are told the discovery, relay and STUN port numbers, so a
// port must have the same number outside and inside a NAT.
const DefaultBasePort = 22080

// PortBlock is the set of ports counted from base.
func PortBlock(base int) hub.Ports {
	return hub.Ports{Web: base, Disco: base + 1, Relay: base + 2, Stun: base + 3}
}

// LegacyPorts were the defaults up to 1.4.0. Servers set up then keep them:
// computers have the address stored and firewalls are open for them.
var LegacyPorts = hub.Ports{Web: 8080, Disco: 8443, Relay: 22067, Stun: 3478}

// dataPorts returns the default ports for a data folder: those it was set
// up with, or the current defaults for a new one. It never writes.
func dataPorts(dir string) hub.Ports {
	b, err := os.ReadFile(filepath.Join(dir, "hub.json"))
	if err != nil {
		return PortBlock(DefaultBasePort)
	}
	var d struct {
		Ports *hub.Ports `json:"ports"`
	}
	if json.Unmarshal(b, &d) == nil && d.Ports != nil && d.Ports.Web > 0 {
		return *d.Ports
	}
	return LegacyPorts
}

// resolvePorts fills in the addresses that were not given and returns the
// defaults it used, to be remembered in the data folder.
func (o *Options) resolvePorts() (hub.Ports, error) {
	p := dataPorts(o.DataDir)
	if o.BasePort != 0 {
		if o.BasePort < 1 || o.BasePort > 65531 {
			return p, fmt.Errorf("base port %d: must be between 1 and 65531 (five consecutive ports are used)", o.BasePort)
		}
		p = PortBlock(o.BasePort)
	}
	def := func(v string, n int) string {
		if v == "" {
			return ":" + strconv.Itoa(n)
		}
		return v
	}
	o.HTTPAddr = def(o.HTTPAddr, p.Web)
	o.DiscoAddr = def(o.DiscoAddr, p.Disco)
	o.RelayAddr = def(o.RelayAddr, p.Relay)
	o.StunAddr = def(o.StunAddr, p.Stun)
	return p, nil
}

// PortsFor tells which ports a hub started with o listens on, without
// starting it or touching its data (install script, health check).
func PortsFor(o Options) (hub.Ports, error) {
	if _, err := o.resolvePorts(); err != nil {
		return hub.Ports{}, err
	}
	p := hub.Ports{Web: port(o.HTTPAddr), Disco: port(o.DiscoAddr), Relay: port(o.RelayAddr), Stun: port(o.StunAddr)}
	if o.Domain != "" {
		p.Web = 443
	}
	return p, nil
}

// listenLegacyWeb also serves the web address of 1.4.0 and earlier, for
// computers that still have it stored. Best effort: the port may be taken.
func (o *Options) listenLegacyWeb(used hub.Ports) net.Listener {
	if !o.LegacyWeb || used != LegacyPorts || o.Domain != "" || port(o.HTTPAddr) == LegacyPorts.Web {
		return nil
	}
	l, err := net.Listen("tcp", ":"+strconv.Itoa(LegacyPorts.Web))
	if err != nil {
		return nil
	}
	return l
}
