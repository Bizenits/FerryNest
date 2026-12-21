package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"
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
	token := headlessToken(dir)
	srv := &api.Server{A: a}
	control.Start(ctx, a, srv.Handler(), version)
	l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		log.Fatalf("port %d is in use (FerryNest already running? use --port): %v", port, err)
	}
	hs := &http.Server{Handler: api.Protect(srv.Handler(), token, port), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := hs.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatal(err)
		}
	}()
	log.Printf("FerryNest %s started (headless)", version)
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
