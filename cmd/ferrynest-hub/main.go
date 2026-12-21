// Command ferrynest-hub is the self-hosted FerryNest server: accounts,
// device orchestration, Syncthing-compatible discovery, relay and STUN in
// one small binary.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"github.com/Bizenits/FerryNest/internal/compat"
	"github.com/Bizenits/FerryNest/internal/hub"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func port(addr string) int {
	_, p, err := net.SplitHostPort(addr)
	if err != nil {
		return 0
	}
	n, _ := strconv.Atoi(p)
	return n
}

func main() {
	compat.Env()
	dataDir := flag.String("data", env("FERRYNEST_DATA", "./data"), "data directory")
	httpAddr := flag.String("http", env("FERRYNEST_HTTP", ":8080"), "web/API listen address")
	discoAddr := flag.String("disco", env("FERRYNEST_DISCO", ":8443"), "discovery listen address")
	relayAddr := flag.String("relay", env("FERRYNEST_RELAY", ":22067"), "relay listen address")
	stunAddr := flag.String("stun", env("FERRYNEST_STUN", ":3478"), "STUN listen address (port+1 is used too)")
	publicHost := flag.String("public-host", env("FERRYNEST_PUBLIC_HOST", ""), "host name/IP clients use to reach this hub (default: auto)")
	publicURL := flag.String("public-url", env("FERRYNEST_PUBLIC_URL", ""), "public URL, e.g. https://sync.example.com (default: auto)")
	domain := flag.String("domain", env("FERRYNEST_DOMAIN", ""), "domain for automatic HTTPS certificates (needs ports 80/443)")
	dlDir := flag.String("downloads", env("FERRYNEST_DOWNLOADS", ""), "client installer directory (default <data>/downloads)")
	dlBase := flag.String("download-base", env("FERRYNEST_DOWNLOAD_BASE", ""), "download URL used when installers are not stored locally")
	version := flag.Bool("version", false, "print version")
	oidcIssuer := flag.String("oidc-issuer", env("FERRYNEST_OIDC_ISSUER", ""), "enterprise SSO: OpenID Connect issuer URL (https)")
	oidcClient := flag.String("oidc-client-id", env("FERRYNEST_OIDC_CLIENT_ID", ""), "enterprise SSO: client ID")
	oidcSecret := flag.String("oidc-client-secret", env("FERRYNEST_OIDC_CLIENT_SECRET", ""), "enterprise SSO: client secret (prefer the environment variable)")
	oidcDomains := flag.String("oidc-allowed-domains", env("FERRYNEST_OIDC_ALLOWED_DOMAINS", ""), "enterprise SSO: comma separated email domains allowed to sign in")
	oidcCreate := flag.Bool("oidc-auto-create", env("FERRYNEST_OIDC_AUTO_CREATE", "") == "true", "enterprise SSO: create accounts on first SSO login")
	oidcButton := flag.String("oidc-button", env("FERRYNEST_OIDC_BUTTON", ""), "enterprise SSO: login button label")
	enablePw := flag.Bool("enable-password-login", false, "recovery: turn password login back on, then exit")
	resetPw := flag.String("reset-password", "", "recovery: give this user a new random password, print it, then exit")
	flag.Parse()
	if *version {
		fmt.Println("ferrynest-hub", hub.Version)
		return
	}
	log.SetFlags(log.LstdFlags)

	if err := os.MkdirAll(*dataDir, 0o700); err != nil {
		log.Fatal(err)
	}
	if *dlDir == "" {
		*dlDir = filepath.Join(*dataDir, "downloads")
		_ = os.MkdirAll(*dlDir, 0o755)
	}
	if *domain != "" && *publicHost == "" {
		*publicHost = *domain
	}
	if *domain != "" && *publicURL == "" {
		*publicURL = "https://" + *domain
	}

	store, err := hub.OpenStore(filepath.Join(*dataDir, "hub.json"))
	if err != nil {
		log.Fatalf("open data file: %v", err)
	}
	if *enablePw || *resetPw != "" {
		recoverAccess(store, *enablePw, *resetPw)
		return
	}
	cert, hubID, err := hub.LoadOrCreateCert(filepath.Join(*dataDir, "hub-cert.pem"), filepath.Join(*dataDir, "hub-key.pem"))
	if err != nil {
		log.Fatalf("certificate: %v", err)
	}

	srv := &hub.Server{
		Cfg: hub.Config{PublicHost: *publicHost, PublicURL: *publicURL, DiscoPort: port(*discoAddr),
			RelayPort: port(*relayAddr), StunPort: port(*stunAddr), DownloadsDir: *dlDir, DownloadBase: *dlBase,
			OIDC: hub.OIDCConfig{Issuer: *oidcIssuer, ClientID: *oidcClient, ClientSecret: *oidcSecret,
				AllowedDomains: splitList(*oidcDomains), AutoCreate: *oidcCreate, Button: *oidcButton}},
		Store: store, HubID: hubID,
	}
	relayToken := store.RelayToken()
	srv.Disco = hub.NewDiscovery(srv.Registered)
	srv.Relay = hub.NewRelay(cert, relayToken, port(*relayAddr), srv.Registered)
	srv.Stun = &hub.STUN{PublicIP: srv.PublicIP}

	stop := make(chan struct{})
	go store.FlushLoop(stop)
	go srv.FleetLoop(stop)
	discoCache := filepath.Join(*dataDir, "discovery-cache.json")
	srv.Disco.Load(discoCache)
	go srv.Disco.Expire(stop, discoCache)

	// Discovery (HTTPS with client certs)
	go func() {
		if err := hub.ServeDiscovery(*discoAddr, cert, srv.Disco); err != nil {
			log.Fatalf("discovery on %s: %v", *discoAddr, err)
		}
	}()
	// Relay
	rl, err := net.Listen("tcp", *relayAddr)
	if err != nil {
		log.Fatalf("relay on %s: %v", *relayAddr, err)
	}
	go func() { _ = srv.Relay.Serve(rl) }()
	// STUN on two ports
	if err := startSTUN(srv.Stun, *stunAddr); err != nil {
		log.Printf("warning: STUN failed (sync still works, NAT traversal is limited): %v", err)
	}

	handler := srv.Handler(hub.WebHandler())
	httpSrv := &http.Server{Addr: *httpAddr, Handler: handler, ReadHeaderTimeout: 15 * time.Second}
	go func() {
		var err error
		if *domain != "" {
			m := &autocert.Manager{Prompt: autocert.AcceptTOS, HostPolicy: autocert.HostWhitelist(*domain),
				Cache: autocert.DirCache(filepath.Join(*dataDir, "acme"))}
			go func() { _ = http.ListenAndServe(":80", m.HTTPHandler(nil)) }()
			httpsSrv := &http.Server{Addr: ":443", Handler: handler, TLSConfig: &tls.Config{GetCertificate: m.GetCertificate},
				ReadHeaderTimeout: 15 * time.Second}
			err = httpsSrv.ListenAndServeTLS("", "")
		} else {
			err = httpSrv.ListenAndServe()
		}
		if err != nil && err != http.ErrServerClosed {
			log.Fatalf("web server: %v", err)
		}
	}()

	printBanner(store, *domain, *httpAddr, hubID.String())

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	log.Println("shutting down…")
	close(stop)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(ctx)
	time.Sleep(200 * time.Millisecond)
}

func startSTUN(s *hub.STUN, addr string) error {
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
	go s.Serve(a, b)
	return nil
}

func printBanner(s *hub.Store, domain, httpAddr, hubID string) {
	url := "https://" + domain
	if domain == "" {
		ip := "<server-ip>"
		if conn, err := net.Dial("udp", "8.8.8.8:80"); err == nil {
			ip = conn.LocalAddr().(*net.UDPAddr).IP.String()
			conn.Close()
		}
		url = fmt.Sprintf("http://%s:%d", ip, port(httpAddr))
	}
	log.Printf("FerryNest Hub %s started", hub.Version)
	log.Printf("Hub ID: %s", hubID)
	if s.NeedsSetup() {
		log.Printf("👉 First run: open %s in a browser to create the admin account", url)
	} else {
		log.Printf("👉 Admin: %s", url)
	}
}

func splitList(s string) []string {
	var out []string
	for _, x := range strings.Split(s, ",") {
		if x = strings.ToLower(strings.TrimSpace(x)); x != "" {
			out = append(out, x)
		}
	}
	return out
}

// recoverAccess implements -enable-password-login and -reset-password,
// the way back in when SSO is broken (stop the hub first).
func recoverAccess(store *hub.Store, enable bool, user string) {
	if enable {
		if err := hub.EnablePasswordLogin(store); err != nil {
			log.Fatal(err)
		}
		fmt.Println("Password login is enabled again.")
	}
	if user != "" {
		pw, err := hub.ResetPassword(store, user)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("New password for %s: %s\n", user, pw)
	}
}
