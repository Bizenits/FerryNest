// Command ferrynest-hub is the self-hosted FerryNest server: accounts,
// device orchestration, Syncthing-compatible discovery, relay and STUN in
// one small binary.
package main

import (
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
	h, err := hubhost.Start(hubhost.Options{
		DataDir: *dataDir, HTTPAddr: *httpAddr, DiscoAddr: *discoAddr, RelayAddr: *relayAddr, StunAddr: *stunAddr,
		PublicHost: *publicHost, PublicURL: *publicURL, Domain: *domain, DownloadsDir: *dlDir, DownloadBase: *dlBase,
		OIDC: hub.OIDCConfig{Issuer: *oidcIssuer, ClientID: *oidcClient, ClientSecret: *oidcSecret,
			AllowedDomains: splitList(*oidcDomains), AutoCreate: *oidcCreate, Button: *oidcButton},
		Beacon: !*noBeacon,
	})
	if err != nil {
		log.Fatal(err)
	}
	store, hubID := h.Store, h.Server.HubID
	printBanner(store, *domain, *httpAddr, hubID.String(), h.Server.Cfg.SetupCode)

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	log.Println("shutting down…")
	h.Close()
}

func printBanner(s *hub.Store, domain, httpAddr, hubID, setupCode string) {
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
