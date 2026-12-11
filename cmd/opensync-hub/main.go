// Command opensync-hub is the self-hosted OpenSync server: accounts,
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
	"syscall"
	"time"

	"golang.org/x/crypto/acme/autocert"

	"github.com/opensync/opensync/internal/hub"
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
	dataDir := flag.String("data", env("OPENSYNC_DATA", "./data"), "数据目录")
	httpAddr := flag.String("http", env("OPENSYNC_HTTP", ":8080"), "网页与 API 监听地址")
	discoAddr := flag.String("disco", env("OPENSYNC_DISCO", ":8443"), "发现服务监听地址")
	relayAddr := flag.String("relay", env("OPENSYNC_RELAY", ":22067"), "中继服务监听地址")
	stunAddr := flag.String("stun", env("OPENSYNC_STUN", ":3478"), "STUN 监听地址（同时使用端口+1）")
	publicHost := flag.String("public-host", env("OPENSYNC_PUBLIC_HOST", ""), "客户端访问本机使用的域名/IP（默认自动识别）")
	publicURL := flag.String("public-url", env("OPENSYNC_PUBLIC_URL", ""), "对外网址，如 https://sync.example.com（默认自动识别）")
	domain := flag.String("domain", env("OPENSYNC_DOMAIN", ""), "自动申请 HTTPS 证书的域名（需开放 80/443）")
	dlDir := flag.String("downloads", env("OPENSYNC_DOWNLOADS", ""), "客户端安装包目录（默认 <data>/downloads）")
	dlBase := flag.String("download-base", env("OPENSYNC_DOWNLOAD_BASE", ""), "安装包不在本地时跳转的下载地址")
	version := flag.Bool("version", false, "显示版本")
	flag.Parse()
	if *version {
		fmt.Println("opensync-hub", hub.Version)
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
		log.Fatalf("打开数据文件失败: %v", err)
	}
	cert, hubID, err := hub.LoadOrCreateCert(filepath.Join(*dataDir, "hub-cert.pem"), filepath.Join(*dataDir, "hub-key.pem"))
	if err != nil {
		log.Fatalf("生成证书失败: %v", err)
	}

	srv := &hub.Server{
		Cfg: hub.Config{PublicHost: *publicHost, PublicURL: *publicURL, DiscoPort: port(*discoAddr),
			RelayPort: port(*relayAddr), StunPort: port(*stunAddr), DownloadsDir: *dlDir, DownloadBase: *dlBase},
		Store: store, HubID: hubID,
	}
	relayToken := store.RelayToken()
	srv.Disco = hub.NewDiscovery(srv.Registered)
	srv.Relay = hub.NewRelay(cert, relayToken, port(*relayAddr), srv.Registered)
	srv.Stun = &hub.STUN{PublicIP: srv.PublicIP}

	stop := make(chan struct{})
	go store.FlushLoop(stop)
	discoCache := filepath.Join(*dataDir, "discovery-cache.json")
	srv.Disco.Load(discoCache)
	go srv.Disco.Expire(stop, discoCache)

	// Discovery (HTTPS with client certs)
	go func() {
		if err := hub.ServeDiscovery(*discoAddr, cert, srv.Disco); err != nil {
			log.Fatalf("发现服务启动失败 %s: %v", *discoAddr, err)
		}
	}()
	// Relay
	rl, err := net.Listen("tcp", *relayAddr)
	if err != nil {
		log.Fatalf("中继服务启动失败 %s: %v", *relayAddr, err)
	}
	go func() { _ = srv.Relay.Serve(rl) }()
	// STUN on two ports
	if err := startSTUN(srv.Stun, *stunAddr); err != nil {
		log.Printf("警告：STUN 启动失败（不影响基本同步，只影响打洞）：%v", err)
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
			log.Fatalf("网页服务启动失败: %v", err)
		}
	}()

	printBanner(store, *domain, *httpAddr, hubID.String())

	sig := make(chan os.Signal, 1)
	signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
	<-sig
	log.Println("正在退出…")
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
		ip := "<服务器IP>"
		if conn, err := net.Dial("udp", "8.8.8.8:80"); err == nil {
			ip = conn.LocalAddr().(*net.UDPAddr).IP.String()
			conn.Close()
		}
		url = fmt.Sprintf("http://%s:%d", ip, port(httpAddr))
	}
	log.Printf("OpenSync Hub %s 已启动", hub.Version)
	log.Printf("Hub ID: %s", hubID)
	if s.NeedsSetup() {
		log.Printf("👉 首次使用：在浏览器打开 %s 创建管理员账号", url)
	} else {
		log.Printf("👉 管理后台：%s", url)
	}
}
