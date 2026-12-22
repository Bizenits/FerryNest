package hub

import (
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LANPort is the UDP port hosts answer discovery queries on.
func LANPort() int {
	if v, err := strconv.Atoi(os.Getenv("FERRYNEST_LAN_PORT")); err == nil && v >= 0 {
		return v
	}
	return 21029
}

const (
	beaconQuery    = "FERRYNEST/1 ?"
	defaultLANPort = 22080
)

// BeaconInfo is what a LAN host tells computers looking for it.
type BeaconInfo struct {
	Product string `json:"product"`
	HubID   string `json:"hubId"`
	Name    string `json:"name"`
	Owner   string `json:"owner"`
	Device  string `json:"device"`
	Port    int    `json:"port"`
	Version string `json:"version"`
	// Scheme of a standalone hub's web address ("http" or "https");
	// LAN hosts always use pinned HTTPS.
	Scheme string `json:"scheme,omitempty"`
}

// Beacon products: a hub inside a desktop client, and a standalone hub
// (ferrynest-hub, or the desktop app running it for this computer).
const (
	productLANHost = "ferrynest-lan-host"
	productHub     = "ferrynest-hub"
)

// Embedded is a hub running inside a desktop client so that one computer
// on the LAN can act as the server for the others – no separate machine.
// API and discovery share one TLS port; the client pins the hub ID.
type Embedded struct {
	Server    *Server
	Port      int
	RelayPort int
	HostName  func() string // device name shown in the LAN list

	dir     string
	stop    chan struct{}
	httpSrv *http.Server
	relayLn net.Listener
	udp     *net.UDPConn
	once    sync.Once
	loops   sync.WaitGroup // writers of the data folder, waited for on Close
}

type lanState struct {
	Port      int `json:"port"`
	RelayPort int `json:"relayPort"`
}

func listenPreferred(preferred int) (net.Listener, error) {
	if preferred > 0 {
		if l, err := net.Listen("tcp", fmt.Sprintf(":%d", preferred)); err == nil {
			return l, nil
		}
	}
	return net.Listen("tcp", ":0")
}

func portOf(l net.Listener) int { return l.Addr().(*net.TCPAddr).Port }

// StartEmbedded starts a LAN hub with its data in dir.
func StartEmbedded(dir string) (*Embedded, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	var ls lanState
	statePath := filepath.Join(dir, "lan.json")
	if b, err := os.ReadFile(statePath); err == nil {
		_ = json.Unmarshal(b, &ls)
	}
	if ls.Port == 0 {
		ls.Port = defaultLANPort
	}
	if v, err := strconv.Atoi(os.Getenv("FERRYNEST_LAN_HUB_PORT")); err == nil && v >= 0 { // 0 = any free port (tests)
		ls.Port = v
	}
	store, err := OpenStore(filepath.Join(dir, "hub.json"))
	if err != nil {
		return nil, err
	}
	cert, hubID, err := LoadOrCreateCert(filepath.Join(dir, "hub-cert.pem"), filepath.Join(dir, "hub-key.pem"))
	if err != nil {
		return nil, err
	}
	apiLn, err := listenPreferred(ls.Port)
	if err != nil {
		return nil, err
	}
	relayLn, err := listenPreferred(ls.RelayPort)
	if err != nil {
		apiLn.Close()
		return nil, err
	}
	ls.Port, ls.RelayPort = portOf(apiLn), portOf(relayLn)
	if b, err := json.Marshal(ls); err == nil {
		_ = os.WriteFile(statePath, b, 0o600)
	}

	e := &Embedded{Port: ls.Port, RelayPort: ls.RelayPort, dir: dir, stop: make(chan struct{}), relayLn: relayLn}
	srv := &Server{Cfg: Config{DiscoPort: ls.Port, RelayPort: ls.RelayPort, LAN: true}, Store: store, HubID: hubID}
	srv.Disco = NewDiscovery(srv.Registered)
	srv.Relay = NewRelay(cert, store.RelayToken(), ls.RelayPort, srv.Registered)
	srv.Stun = &STUN{PublicIP: srv.PublicIP}
	e.Server = srv

	e.loops.Add(2)
	go func() { defer e.loops.Done(); store.FlushLoop(e.stop) }()
	go srv.FleetLoop(e.stop)
	cache := filepath.Join(dir, "discovery-cache.json")
	srv.Disco.Load(cache)
	go func() { defer e.loops.Done(); srv.Disco.Expire(e.stop, cache) }()
	go func() { _ = srv.Relay.Serve(relayLn) }()

	api := srv.Handler(WebHandler())
	mux := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/v2/") || r.URL.Path == "/v2" {
			srv.Disco.ServeHTTP(w, r)
			return
		}
		api.ServeHTTP(w, r)
	})
	e.httpSrv = &http.Server{
		Handler: mux,
		TLSConfig: &tls.Config{
			Certificates: []tls.Certificate{cert},
			ClientAuth:   tls.RequestClientCert,
			MinVersion:   tls.VersionTLS12,
		},
		ReadHeaderTimeout: 15 * time.Second,
		ErrorLog:          log.New(discardWriter{}, "", 0),
	}
	go func() {
		if err := e.httpSrv.ServeTLS(apiLn, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("LAN hub: %v", err)
		}
	}()
	if udp, err := ServeBeacon(e.Info); err == nil {
		e.udp = udp
	} else {
		log.Printf("LAN hub: discovery port %d unavailable (%v); other computers can still connect by address", LANPort(), err)
	}
	log.Printf("LAN hub %s listening on :%d (relay :%d)", hubID, ls.Port, ls.RelayPort)
	return e, nil
}

// Info describes this host for the LAN list.
func (e *Embedded) Info() BeaconInfo {
	bi := beaconOf(e.Server, productLANHost, e.Port)
	if e.HostName != nil {
		bi.Device = e.HostName()
	}
	return bi
}

func beaconOf(s *Server, product string, port int) BeaconInfo {
	bi := BeaconInfo{Product: product, HubID: s.HubID.String(), Port: port, Version: Version}
	s.Store.Read(func(d *data) {
		bi.Name = d.Settings.HubName
		for _, u := range d.Users {
			if u.IsAdmin {
				bi.Owner = u.Username
				break
			}
		}
	})
	return bi
}

// ServerBeacon describes a standalone hub whose web address is
// scheme://<ip>:port.
func ServerBeacon(s *Server, port int, scheme string) BeaconInfo {
	bi := beaconOf(s, productHub, port)
	bi.Scheme = scheme
	return bi
}

var cgnat = &net.IPNet{IP: net.IPv4(100, 64, 0, 0), Mask: net.CIDRMask(10, 32)}

// lanSource reports whether a query comes from the local network (private,
// link-local, loopback, or a VPN range such as Tailscale's 100.64/10).
func lanSource(ip net.IP) bool {
	return ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || cgnat.Contains(ip)
}

// ServeBeacon answers LAN queries with info() until the returned
// connection is closed.
func ServeBeacon(info func() BeaconInfo) (*net.UDPConn, error) {
	udp, err := net.ListenUDP("udp4", &net.UDPAddr{Port: LANPort()})
	if err != nil {
		return nil, err
	}
	go func() {
		buf := make([]byte, 512)
		for {
			n, from, err := udp.ReadFromUDP(buf)
			if err != nil {
				return
			}
			// Only answer the local network: a public server must not
			// reply to spoofed queries from the internet (reflection).
			if string(buf[:n]) != beaconQuery || !lanSource(from.IP) {
				continue
			}
			b, _ := json.Marshal(info())
			_, _ = udp.WriteToUDP(b, from)
		}
	}()
	return udp, nil
}

// Close stops the embedded hub.
func (e *Embedded) Close() {
	e.once.Do(func() {
		close(e.stop)
		defer e.loops.Wait() // last writes of hub.json and the discovery cache
		if e.udp != nil {
			e.udp.Close()
		}
		_ = e.httpSrv.Close()
		_ = e.relayLn.Close()
	})
}

// LANHost is a host found on the local network.
type LANHost struct {
	BeaconInfo
	URL string `json:"url"`
	IP  string `json:"ip"`
	// IPs: every address the host answered from (it can have several).
	IPs []string `json:"ips,omitempty"`
}

// FindLANHosts lists hubs running inside desktop clients (the computers
// offered in onboarding).
func FindLANHosts(wait time.Duration) []LANHost {
	return findHubs(wait, false)
}

// FindLANHubs lists every FerryNest server answering on the local network,
// standalone hubs included (used to find a hub again by its ID).
func FindLANHubs(wait time.Duration) []LANHost {
	return findHubs(wait, true)
}

// findHubs broadcasts a query and collects answers for wait.
func findHubs(wait time.Duration, standalone bool) []LANHost {
	conn, err := net.ListenUDP("udp4", &net.UDPAddr{})
	if err != nil {
		return nil
	}
	defer conn.Close()
	port := LANPort()
	targets := map[string]bool{"255.255.255.255": true, "127.0.0.1": true}
	if ifs, err := net.Interfaces(); err == nil {
		for _, ifc := range ifs {
			if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagBroadcast == 0 {
				continue
			}
			addrs, _ := ifc.Addrs()
			for _, a := range addrs {
				if ipn, ok := a.(*net.IPNet); ok {
					if ip4 := ipn.IP.To4(); ip4 != nil && len(ipn.Mask) == net.IPv4len {
						b := make(net.IP, 4)
						for i := range b {
							b[i] = ip4[i] | ^ipn.Mask[i]
						}
						targets[b.String()] = true
					}
				}
			}
		}
	}
	send := func() {
		for t := range targets {
			_, _ = conn.WriteToUDP([]byte(beaconQuery), &net.UDPAddr{IP: net.ParseIP(t), Port: port})
		}
	}
	send()
	deadline := time.Now().Add(wait)
	resent := false
	found := map[string]LANHost{}
	buf := make([]byte, 2048)
	for {
		now := time.Now()
		if now.After(deadline) {
			break
		}
		if !resent && deadline.Sub(now) < wait/2 { // one retry for lossy Wi-Fi
			send()
			resent = true
		}
		_ = conn.SetReadDeadline(now.Add(wait / 4))
		n, from, err := conn.ReadFromUDP(buf)
		if err != nil {
			continue
		}
		var bi BeaconInfo
		if json.Unmarshal(buf[:n], &bi) != nil || bi.HubID == "" || bi.Port <= 0 {
			continue
		}
		scheme := "https"
		switch {
		case bi.Product == productLANHost:
		case bi.Product == productHub && standalone:
			if bi.Scheme == "http" {
				scheme = "http"
			}
		default:
			continue
		}
		ip := from.IP.String()
		h := LANHost{BeaconInfo: bi, IP: ip, URL: scheme + "://" + net.JoinHostPort(ip, strconv.Itoa(bi.Port))}
		// Prefer a real LAN address over loopback for the same host.
		if old, ok := found[bi.HubID]; ok {
			if !containsStr(old.IPs, ip) {
				old.IPs = append(old.IPs, ip)
			}
			if !net.ParseIP(old.IP).IsLoopback() {
				found[bi.HubID] = old
				continue
			}
			h.IPs = old.IPs
		} else {
			h.IPs = []string{ip}
		}
		found[bi.HubID] = h
	}
	out := make([]LANHost, 0, len(found))
	for _, h := range found {
		out = append(out, h)
	}
	return out
}

func containsStr(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
