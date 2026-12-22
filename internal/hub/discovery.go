package hub

import (
	"crypto/tls"
	"encoding/json"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/Bizenits/FerryNest/internal/devid"
)

// Discovery implements the Syncthing global discovery protocol (v3, "/v2/" path):
//
//	POST /v2/            announce own addresses (TLS client certificate = device identity)
//	GET  /v2/?device=ID  lookup addresses of a device
//
// Only devices registered on this hub may announce, and only their addresses
// are returned.
type Discovery struct {
	Registered func(deviceID string) bool

	mu    sync.RWMutex
	cache map[string]announcement
}

type announcement struct {
	Addresses []string  `json:"addresses"`
	Seen      time.Time `json:"seen"`
}

const announceTTL = 60 * time.Minute

func NewDiscovery(registered func(string) bool) *Discovery {
	return &Discovery{Registered: registered, cache: map[string]announcement{}}
}

func (d *Discovery) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPost:
		d.announce(w, r)
	case http.MethodGet:
		d.lookup(w, r)
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func (d *Discovery) announce(w http.ResponseWriter, r *http.Request) {
	if r.TLS == nil || len(r.TLS.PeerCertificates) == 0 {
		http.Error(w, "certificate required", http.StatusForbidden)
		return
	}
	id := devid.FromCert(r.TLS.PeerCertificates[0].Raw).String()
	if !d.Registered(id) {
		http.Error(w, "device not registered on this hub", http.StatusForbidden)
		return
	}
	var ann announcement
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&ann); err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	remote, _ := net.ResolveTCPAddr("tcp", r.RemoteAddr)
	ann.Addresses = fixupAddresses(remote, ann.Addresses)
	ann.Seen = time.Now()
	d.mu.Lock()
	d.cache[id] = ann
	d.mu.Unlock()
	w.Header().Set("Reannounce-After", "300")
	w.WriteHeader(http.StatusNoContent)
}

func (d *Discovery) lookup(w http.ResponseWriter, r *http.Request) {
	id := devid.Normalize(r.URL.Query().Get("device"))
	if id == "" {
		http.Error(w, "bad device", http.StatusBadRequest)
		return
	}
	d.mu.RLock()
	ann, ok := d.cache[id]
	d.mu.RUnlock()
	if !ok || time.Since(ann.Seen) > announceTTL || !d.Registered(id) {
		w.Header().Set("Retry-After", "20")
		http.Error(w, "not found", http.StatusNotFound)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"addresses": ann.Addresses, "seen": ann.Seen})
}

// Lookup returns the cached addresses of a device (used by the admin page).
func (d *Discovery) Lookup(id string) ([]string, time.Time) {
	d.mu.RLock()
	defer d.mu.RUnlock()
	a := d.cache[id]
	return a.Addresses, a.Seen
}

// Forget drops a device from the cache (on revoke).
func (d *Discovery) Forget(id string) {
	d.mu.Lock()
	delete(d.cache, id)
	d.mu.Unlock()
}

// fixupAddresses replaces unspecified hosts with the address the
// announcement came from and drops nonsense entries.
func fixupAddresses(remote *net.TCPAddr, addrs []string) []string {
	out := make([]string, 0, len(addrs))
	seen := map[string]bool{}
	for _, a := range addrs {
		u, err := url.Parse(a)
		if err != nil || u.Host == "" {
			continue
		}
		host, port, err := net.SplitHostPort(u.Host)
		if err != nil {
			continue
		}
		if strings.HasPrefix(u.Scheme, "relay") {
			// relay addresses are used verbatim
		} else {
			ip := net.ParseIP(host)
			if host == "" || (ip != nil && ip.IsUnspecified()) {
				if remote == nil {
					continue
				}
				host = remote.IP.String()
			} else if ip != nil && (ip.IsMulticast() || (ip.IsLoopback() && (remote == nil || !remote.IP.IsLoopback()))) {
				continue
			}
			if port == "0" {
				continue
			}
			u.Host = net.JoinHostPort(host, port)
		}
		s := u.String()
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// Load restores announcements saved by Save, so a hub restart does not
// make devices unreachable until they re-announce.
func (d *Discovery) Load(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	m := map[string]announcement{}
	if json.Unmarshal(b, &m) == nil {
		d.mu.Lock()
		for k, v := range m {
			if time.Since(v.Seen) < announceTTL {
				d.cache[k] = v
			}
		}
		d.mu.Unlock()
	}
}

// Save writes the announcement cache to path.
func (d *Discovery) Save(path string) {
	d.mu.RLock()
	b, err := json.Marshal(d.cache)
	d.mu.RUnlock()
	if err == nil {
		_ = os.WriteFile(path+".tmp", b, 0o600)
		_ = os.Rename(path+".tmp", path)
	}
}

// Expire periodically removes stale announcements.
func (d *Discovery) Expire(stop <-chan struct{}, savePath string) {
	t := time.NewTicker(time.Minute)
	defer t.Stop()
	for {
		select {
		case <-stop:
			d.Save(savePath)
			return
		case <-t.C:
			d.Save(savePath)
			d.mu.Lock()
			for k, v := range d.cache {
				if time.Since(v.Seen) > announceTTL {
					delete(d.cache, k)
				}
			}
			d.mu.Unlock()
		}
	}
}

// ServeDiscovery runs the discovery HTTPS server.
func ServeDiscovery(addr string, cert tls.Certificate, d *Discovery) error {
	srv := DiscoveryServer(cert, d)
	srv.Addr = addr
	return srv.ListenAndServeTLS("", "")
}

// DiscoveryServer is the HTTPS server for discovery (serve it with
// ServeTLS on a listener, certificate already set).
func DiscoveryServer(cert tls.Certificate, d *Discovery) *http.Server {
	return &http.Server{
		Handler: http.StripPrefix("", d),
		TLSConfig: &tls.Config{
			Certificates: []tls.Certificate{cert},
			ClientAuth:   tls.RequestClientCert,
			MinVersion:   tls.VersionTLS12,
		},
		ReadHeaderTimeout: 10 * time.Second,
		ErrorLog:          log.New(discardWriter{}, "", 0),
	}
}

type discardWriter struct{}

func (discardWriter) Write(p []byte) (int, error) { return len(p), nil }
