package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	_ "net/http/pprof"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/api"
	"github.com/Bizenits/FerryNest/internal/control"
	"github.com/Bizenits/FerryNest/internal/platform"
)

type headlessShell struct{}

func (headlessShell) Mode() string { return "headless" }
func (headlessShell) PickFolder(string) (string, error) {
	return "", &agent.UserError{Msg: "当前为无界面模式，请在下方浏览选择文件夹"}
}
func (headlessShell) Clipboard() string                   { return "" }
func (headlessShell) Notify(title, body string)           { log.Printf("[notify] %s: %s", title, body) }
func (headlessShell) AutostartEnabled() bool              { return platform.HeadlessAutostartEnabled() }
func (headlessShell) SetAutostart(on bool) error          { return platform.SetHeadlessAutostart(on) }
func (headlessShell) StatusChanged(state, summary string) { log.Printf("%s", summary) }
func (headlessShell) Attention()                          {}

func headlessToken(dir string) string {
	p := filepath.Join(dir, "headless-token")
	if b, err := os.ReadFile(p); err == nil && len(strings.TrimSpace(string(b))) >= 16 {
		return strings.TrimSpace(string(b))
	}
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	t := hex.EncodeToString(b)
	_ = os.WriteFile(p, []byte(t), 0o600)
	return t
}

// listenHost is where the headless web UI listens (--listen).
var listenHost = "127.0.0.1"

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// runSetUIPassword stores the web UI password for --listen (NAS installs):
// ferrynest set-ui-password --config-dir DIR, the password on stdin.
func runSetUIPassword(args []string) {
	fs := flag.NewFlagSet("set-ui-password", flag.ExitOnError)
	dir := fs.String("config-dir", "", "configuration directory")
	_ = fs.Parse(args)
	if *dir == "" {
		*dir = platform.ConfigDir()
	}
	b, err := io.ReadAll(io.LimitReader(os.Stdin, 4096))
	if err != nil {
		log.Fatal(err)
	}
	pw := strings.TrimRight(string(b), "\r\n")
	if err := os.MkdirAll(*dir, 0o700); err != nil {
		log.Fatal(err)
	}
	if err := api.SetUIPassword(filepath.Join(*dir, api.UIPasswordFile), pw); err != nil {
		fmt.Fprintln(os.Stderr, "密码至少 8 位 · "+err.Error())
		os.Exit(1)
	}
	fmt.Println("web UI password saved")
}

func runHeadless(dir string, port int, link string) { runHeadlessOpen(dir, port, link, false) }

func runHeadlessOpen(dir string, port int, link string, openBrowser bool) {
	ctx, cancel := signalContext()
	defer cancel()
	a, err := agent.New(version, dir, headlessShell{})
	if err != nil {
		log.Fatal(err)
	}
	if err := a.Start(ctx); err != nil {
		log.Fatal(err)
	}
	if joinHook != nil { // unattended join (join.go)
		go joinHook(ctx, a, cancel)
	} else if link != "" {
		go func() {
			c, cc := context.WithTimeout(ctx, 60*time.Second)
			defer cc()
			res, err := a.Connect(c, link)
			switch {
			case err != nil:
				log.Printf("connect failed: %v", err)
			case res.Done:
				log.Printf("connected to %s", res.HubName)
			default:
				log.Printf("this link needs an account: finish signing in from the web UI")
			}
		}()
	}
	if addr := os.Getenv("FERRYNEST_DEV_PPROF"); addr != "" && isLoopback(strings.Split(addr, ":")[0]) {
		go func() { log.Printf("pprof: %v", http.ListenAndServe(addr, nil)) }() // diagnostics only, loopback only
	}
	token := headlessToken(dir)
	srv := &api.Server{A: a}
	control.Start(ctx, a, srv.Handler(), version)
	handler := api.Protect(srv.Handler(), token, port)
	if !isLoopback(listenHost) {
		pwFile := filepath.Join(dir, api.UIPasswordFile)
		if _, err := os.Stat(pwFile); err != nil {
			log.Fatalf("--listen %s makes the web UI reachable from other computers: set a password first with `ferrynest set-ui-password --config-dir %s`", listenHost, dir)
		}
		handler = api.ProtectLAN(srv.Handler(), token, pwFile)
	}
	l, err := net.Listen("tcp", net.JoinHostPort(listenHost, strconv.Itoa(port)))
	if err != nil {
		log.Fatalf("port %d is in use (FerryNest already running? use --port): %v", port, err)
	}
	hs := &http.Server{Handler: handler, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := hs.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	log.Printf("FerryNest %s started (headless)", version)
	if !isLoopback(listenHost) {
		log.Printf("👉 Web UI: http://<this computer>:%d/ (password)", port)
	}
	log.Printf("👉 Web UI: http://127.0.0.1:%d/?token=%s", port, token)
	log.Printf("   on a remote server first run: ssh -L %d:127.0.0.1:%d <server>", port, port)
	if openBrowser {
		_ = platform.Open(fmt.Sprintf("http://127.0.0.1:%d/?token=%s", port, token))
	}
	<-ctx.Done()
	log.Printf("shutting down…")
	a.Shutdown()
	sctx, sc := context.WithTimeout(context.Background(), 3*time.Second)
	defer sc()
	_ = hs.Shutdown(sctx)
	cancel()
	a.WaitEngineStopped()
}
