// Package hubhost runs the standalone FerryNest Hub (web/API, discovery,
// relay, STUN). The ferrynest-hub command uses it, and so does the desktop
// app when the user lets this computer run the server, so that the same
// data folder works either way and other computers keep their address.
package hubhost

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"github.com/Bizenits/FerryNest/internal/hub"
)

// Options configures a hub. Empty addresses use the ports the data folder
// was set up with, or for a new one the block at DefaultBasePort.
type Options struct {
	DataDir      string
	BasePort     int    // moves all ports at once (see DefaultBasePort)
	HTTPAddr     string // web page and API
	DiscoAddr    string // discovery
	RelayAddr    string // relay
	StunAddr     string // STUN (port+1 is used too)
	LegacyWeb    bool   // a server from 1.4.0 or earlier also answers on :8080
	PublicHost   string
	PublicURL    string
	Domain       string // automatic HTTPS on :80/:443
	DownloadsDir string // default <data>/downloads
	DownloadBase string
	OIDC         hub.OIDCConfig
	// Beacon answers "is there a FerryNest server here?" queries on the
	// LAN, so computers find the hub again after its address changed.
	Beacon bool
	// DeviceName is shown to computers looking for the hub (optional).
	DeviceName func() string
}

// Host is a running hub.
type Host struct {
	Server   *hub.Server
	Store    *hub.Store
	HTTPPort int
	DataDir  string

	stop      chan struct{}
	servers   []*http.Server
	listeners []net.Listener
	udp       []*net.UDPConn
	once      sync.Once
	loops     sync.WaitGroup // writers of the data folder, waited for on Close
}

func port(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

// ErrInUse means a port the hub needs is taken, usually by the same
// server already running (in a terminal, as a service, or in another app).
type ErrInUse struct {
	Addr string
	Err  error
}

func (e *ErrInUse) Error() string { return fmt.Sprintf("port %s is in use: %v", e.Addr, e.Err) }
func (e *ErrInUse) Unwrap() error { return e.Err }

// HasData reports whether dir holds a hub's data (its account file).
func HasData(dir string) bool {
	st, err := os.Stat(filepath.Join(dir, "hub.json"))
	return err == nil && st.Mode().IsRegular()
}

// Start opens the data folder and starts serving. All ports are bound
// before anything is written, so a second copy of the same server fails
// with *ErrInUse and leaves the data untouched.
func Start(o Options) (*Host, error) {
	if o.DataDir == "" {
		return nil, errors.New("no data folder")
	}
	ports, err := o.resolvePorts()
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(o.DataDir, 0o700); err != nil {
		return nil, err
	}
	if o.DownloadsDir == "" {
		o.DownloadsDir = filepath.Join(o.DataDir, "downloads")
		_ = os.MkdirAll(o.DownloadsDir, 0o755)
	}
	if o.Domain != "" && o.PublicHost == "" {
		o.PublicHost = o.Domain
	}
	if o.Domain != "" && o.PublicURL == "" {
		o.PublicURL = "https://" + o.Domain
	}

	h := &Host{DataDir: o.DataDir, stop: make(chan struct{})}
	fail := func(err error) (*Host, error) {
		for _, l := range h.listeners {
			l.Close()
		}
		for _, u := range h.udp {
			u.Close()
		}
		return nil, err
	}
	listen := func(addr string) (net.Listener, error) {
		l, err := net.Listen("tcp", addr)
		if err != nil {
			return nil, &ErrInUse{Addr: addr, Err: err}
		}
		h.listeners = append(h.listeners, l)
		return l, nil
	}
	var webLn, httpsLn, acmeLn net.Listener
	if o.Domain != "" {
		if httpsLn, err = listen(":443"); err != nil {
			return fail(err)
		}
		if acmeLn, err = listen(":80"); err != nil {
			return fail(err)
		}
	} else if webLn, err = listen(o.HTTPAddr); err != nil {
		return fail(err)
	}
	discoLn, err := listen(o.DiscoAddr)
	if err != nil {
		return fail(err)
	}
	relayLn, err := listen(o.RelayAddr)
	if err != nil {
		return fail(err)
	}
	if webLn != nil {
		h.HTTPPort = port(webLn.Addr().String())
	} else {
		h.HTTPPort = 443
	}

	store, err := hub.OpenStore(filepath.Join(o.DataDir, "hub.json"))
	if err != nil {
		return fail(fmt.Errorf("open data file: %w", err))
	}
	if err := store.SetPorts(ports); err != nil {
		return fail(fmt.Errorf("save data file: %w", err))
	}
	cert, hubID, err := hub.LoadOrCreateCert(filepath.Join(o.DataDir, "hub-cert.pem"), filepath.Join(o.DataDir, "hub-key.pem"))
	if err != nil {
		return fail(fmt.Errorf("certificate: %w", err))
	}
	setupCode, err := hub.EnsureSetupCode(store, o.DataDir)
	if err != nil {
		return fail(fmt.Errorf("setup code: %w", err))
	}
	srv := &hub.Server{
		Cfg: hub.Config{PublicHost: o.PublicHost, PublicURL: o.PublicURL, WebPort: h.HTTPPort, DiscoPort: port(o.DiscoAddr),
			RelayPort: port(o.RelayAddr), StunPort: port(o.StunAddr), DownloadsDir: o.DownloadsDir,
			DownloadBase: o.DownloadBase, OIDC: o.OIDC, SetupCode: setupCode},
		Store: store, HubID: hubID,
	}
	h.Server, h.Store = srv, store
	srv.Disco = hub.NewDiscovery(srv.Registered)
	srv.Relay = hub.NewRelay(cert, store.RelayToken(), port(o.RelayAddr), srv.Registered)
	srv.Stun = &hub.STUN{PublicIP: srv.PublicIP}

	h.loops.Add(2)
	go func() { defer h.loops.Done(); store.FlushLoop(h.stop) }()
	go srv.FleetLoop(h.stop)
	discoCache := filepath.Join(o.DataDir, "discovery-cache.json")
	srv.Disco.Load(discoCache)
	go func() { defer h.loops.Done(); srv.Disco.Expire(h.stop, discoCache) }()

	discoSrv := hub.DiscoveryServer(cert, srv.Disco)
	h.servers = append(h.servers, discoSrv)
	go func() { _ = discoSrv.ServeTLS(discoLn, "", "") }()
	go func() { _ = srv.Relay.Serve(relayLn) }()
	if err := h.startSTUN(srv.Stun, o.StunAddr); err != nil {
		log.Printf("warning: STUN failed (sync still works, NAT traversal is limited): %v", err)
	}

	handler := srv.Handler(hub.WebHandler())
	if o.Domain != "" {
		m := &autocert.Manager{Prompt: autocert.AcceptTOS, HostPolicy: autocert.HostWhitelist(o.Domain),
			Cache: autocert.DirCache(filepath.Join(o.DataDir, "acme"))}
		acme := &http.Server{Handler: m.HTTPHandler(nil), ReadHeaderTimeout: 15 * time.Second}
		web := &http.Server{Handler: handler, TLSConfig: &tls.Config{GetCertificate: m.GetCertificate},
			ReadHeaderTimeout: 15 * time.Second}
		h.servers = append(h.servers, acme, web)
		go func() { _ = acme.Serve(acmeLn) }()
		go func() { logServe("web server", web.ServeTLS(httpsLn, "", "")) }()
	} else {
		web := &http.Server{Handler: handler, ReadHeaderTimeout: 15 * time.Second}
		h.servers = append(h.servers, web)
		go func() { logServe("web server", web.Serve(webLn)) }()
		if l := o.listenLegacyWeb(ports); l != nil {
			h.listeners = append(h.listeners, l)
			go func() { logServe("web server (old port)", web.Serve(l)) }()
		}
	}

	if o.Beacon {
		scheme := "http"
		if o.Domain != "" {
			scheme = "https"
		}
		info := func() hub.BeaconInfo {
			bi := hub.ServerBeacon(srv, h.HTTPPort, scheme)
			if o.DeviceName != nil {
				bi.Device = o.DeviceName()
			}
			return bi
		}
		if u, err := hub.ServeBeacon(info); err == nil {
			h.udp = append(h.udp, u)
		} else {
			log.Printf("hub: LAN discovery port unavailable (%v); computers reach it by address only", err)
		}
	}
	return h, nil
}

func logServe(what string, err error) {
	if err != nil && !errors.Is(err, http.ErrServerClosed) && !errors.Is(err, net.ErrClosed) {
		log.Printf("%s: %v", what, err)
	}
}

func (h *Host) startSTUN(s *hub.STUN, addr string) error {
	host, p, err := net.SplitHostPort(addr)
	if err != nil {
		return err
	}
	n, _ := strconv.Atoi(p)
	a, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(host), Port: n})
	if err != nil {
		return err
	}
	b, err := net.ListenUDP("udp", &net.UDPAddr{IP: net.ParseIP(host), Port: n + 1})
	if err != nil {
		a.Close()
		return err
	}
	h.udp = append(h.udp, a, b)
	go s.Serve(a, b)
	return nil
}

// Close stops serving and writes the data file.
func (h *Host) Close() {
	h.once.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		for _, s := range h.servers {
			_ = s.Shutdown(ctx)
		}
		for _, l := range h.listeners {
			l.Close()
		}
		for _, u := range h.udp {
			u.Close()
		}
		close(h.stop)
		h.loops.Wait() // last writes of hub.json and the discovery cache
	})
}
