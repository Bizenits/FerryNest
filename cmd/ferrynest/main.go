// Command ferrynest is the FerryNest desktop client. It runs as a desktop app
// (window + tray) when built with the "desktop" tag, or headless with a
// local web UI (servers, NAS, or builds without the desktop shell).
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/compat"
	"github.com/Bizenits/FerryNest/internal/hubclient"
	"github.com/Bizenits/FerryNest/internal/platform"
)

var version = "1.0.0"

func main() {
	compat.Env()
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		runMCP(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "join" {
		runJoin(os.Args[2:])
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "set-ui-password" {
		runSetUIPassword(os.Args[2:])
		return
	}
	headless := flag.Bool("headless", false, "run without a window (manage in the browser)")
	port := flag.Int("port", 8385, "local port of the web UI in headless mode")
	flag.StringVar(&listenHost, "listen", "127.0.0.1", "headless: address the web UI listens on; anything but loopback needs a password (ferrynest set-ui-password)")
	dir := flag.String("config-dir", "", "configuration directory (default: <user config dir>/FerryNest)")
	join := flag.String("join", "", "join with this connection link on start (unattended setups)")
	allowFull := flag.Bool("allow-full-account", false, "with --headless --join: also accept a normal \"add computer\" link")
	showVersion := flag.Bool("version", false, "print version")
	hidden := flag.Bool("hidden", false, "start without showing the window (used at login)")
	flag.Parse()
	if *showVersion {
		fmt.Println("ferrynest", version)
		return
	}
	link := *join
	for _, a := range os.Args[1:] {
		if l := strings.ToLower(a); hubclient.IsAppLink(l) {
			link = a
		}
	}
	if *dir == "" {
		*dir = platform.ConfigDir()
	}
	setupLogging(*dir)

	if *headless || !desktopAvailable {
		if *join != "" { // unattended: scoped agent links only, unless allowed (join.go)
			setJoinHook(*join, agent.JoinOptions{AllowFullAccount: *allowFull}, false, false)
		}
		runHeadless(*dir, *port, link)
		os.Exit(joinExit)
	}
	runDesktop(*dir, link, *hidden)
}

func setupLogging(dir string) {
	_ = os.MkdirAll(dir, 0o700)
	f, err := os.OpenFile(dir+string(os.PathSeparator)+"ferrynest.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err == nil {
		if st, _ := f.Stat(); st != nil && st.Size() > 5<<20 {
			_ = f.Truncate(0)
		}
		log.SetOutput(multiWriter{f, os.Stderr})
	}
	log.SetFlags(log.LstdFlags)
}

type multiWriter struct{ a, b *os.File }

func (m multiWriter) Write(p []byte) (int, error) {
	_, _ = m.b.Write(p)
	return m.a.Write(p)
}

func signalContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

var _ = agent.New
