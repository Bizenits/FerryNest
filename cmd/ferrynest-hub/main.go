// Command ferrynest-hub is the self-hosted FerryNest server: accounts,
// device orchestration, Syncthing-compatible discovery, relay and STUN in
// one small binary.
package main

import (
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/Bizenits/FerryNest/internal/compat"
	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/hubhost"
)

func env(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func envInt(k string) int {
	v := os.Getenv(k)
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		log.Fatalf("%s=%q is not a port number", k, v)
	}
	return n
}

func main() {
	compat.Env()
	dataDir := flag.String("data", env("FERRYNEST_DATA", "./data"), "data directory")
	httpAddr := flag.String("http", env("FERRYNEST_HTTP", ""), "web/API listen address (default: base port)")
	basePort := flag.Int("base-port", envInt("FERRYNEST_BASE_PORT"), "first of five consecutive ports: web, discovery, relay (TCP), STUN (2x UDP); default 22080, or the ports this data directory was set up with")
	legacyWeb := flag.Bool("legacy-web", env("FERRYNEST_LEGACY_WEB", "") == "true", "a server set up with 1.4.0 or earlier also answers on its old web port 8080")
	showPorts := flag.Bool("show-ports", false, "print the ports this hub uses as WEB=… DISCO=… RELAY=… STUN=… STUN2=… and exit")
	discoAddr := flag.String("disco", env("FERRYNEST_DISCO", ""), "discovery listen address (default: base port + 1)")
	relayAddr := flag.String("relay", env("FERRYNEST_RELAY", ""), "relay listen address (default: base port + 2)")
	stunAddr := flag.String("stun", env("FERRYNEST_STUN", ""), "STUN listen address (default: base port + 3; port+1 is used too)")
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
	noBeacon := flag.Bool("no-lan-beacon", env("FERRYNEST_NO_LAN_BEACON", "") == "true", "do not answer LAN queries (computers then only find the hub by its address)")
	flag.Parse()
	if *version {
		fmt.Println("ferrynest-hub", hub.Version)
		return
	}
	log.SetFlags(log.LstdFlags)

	if *enablePw || *resetPw != "" {
		store, err := hub.OpenStore(filepath.Join(*dataDir, "hub.json"))
		if err != nil {
			log.Fatalf("open data file: %v", err)
		}
		recoverAccess(store, *enablePw, *resetPw)
		return
	}
	o := hubhost.Options{
		DataDir: *dataDir, BasePort: *basePort, LegacyWeb: *legacyWeb, HTTPAddr: *httpAddr, DiscoAddr: *discoAddr, RelayAddr: *relayAddr, StunAddr: *stunAddr,
		PublicHost: *publicHost, PublicURL: *publicURL, Domain: *domain, DownloadsDir: *dlDir, DownloadBase: *dlBase,
		OIDC: hub.OIDCConfig{Issuer: *oidcIssuer, ClientID: *oidcClient, ClientSecret: *oidcSecret,
			AllowedDomains: splitList(*oidcDomains), AutoCreate: *oidcCreate, Button: *oidcButton},
		Beacon: !*noBeacon,
	}
	ports, err := hubhost.PortsFor(o)
	if err != nil {
		log.Fatal(err)
	}
	if *showPorts {
		fmt.Printf("WEB=%d DISCO=%d RELAY=%d STUN=%d STUN2=%d\n", ports.Web, ports.Disco, ports.Relay, ports.Stun, ports.Stun+1)
		return
	}
	h, err := hubhost.Start(o)
	var inUse *hubhost.ErrInUse
	if errors.As(err, &inUse) {
		log.Fatalf("%v\nIs the hub already running? Otherwise move all its ports, for example: --base-port 23080", err)
	}
	if err != nil {
		log.Fatal(err)
	}
	store, hubID := h.Store, h.Server.HubID
	printBanner(store, *domain, ports, hubID.String(), h.Server.Cfg.SetupCode)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	log.Println("shutting down…")
	h.Close()
}

func printBanner(s *hub.Store, domain string, p hub.Ports, hubID, setupCode string) {
	url := "https://" + domain
	if domain == "" {
		ip := "<server-ip>"
		if conn, err := net.Dial("udp", "8.8.8.8:80"); err == nil {
			ip = conn.LocalAddr().(*net.UDPAddr).IP.String()
			conn.Close()
		}
		url = fmt.Sprintf("http://%s:%d", ip, p.Web)
	}
	log.Printf("FerryNest Hub %s started", hub.Version)
	log.Printf("Hub ID: %s", hubID)
	web := strconv.Itoa(p.Web)
	if domain != "" {
		web = "80, 443"
	}
	log.Printf("Ports to open (same number outside and inside a router): TCP %s, %d, %d; UDP %d, %d", web, p.Disco, p.Relay, p.Stun, p.Stun+1)
	if s.NeedsSetup() {
		log.Printf("👉 First run: open %s/#setup=%s in a browser to create the admin account", url, setupCode)
		log.Printf("   Setup code: %s (also in the file setup-code of the data folder)", hub.FormatSetupCode(setupCode))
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
