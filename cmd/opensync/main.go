// Command opensync is the OpenSync desktop client. It runs as a desktop app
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

	"github.com/opensync/opensync/internal/agent"
	"github.com/opensync/opensync/internal/platform"
)

var version = "1.0.0"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "mcp" {
		runMCP(os.Args[2:])
		return
	}
	headless := flag.Bool("headless", false, "无界面模式（通过浏览器管理）")
	port := flag.Int("port", 8385, "无界面模式下管理界面的本地端口")
	dir := flag.String("config-dir", "", "配置目录（默认系统用户配置目录/OpenSync）")
	join := flag.String("join", "", "启动时使用此连接链接自动加入（无界面部署时使用）")
	showVersion := flag.Bool("version", false, "显示版本")
	hidden := flag.Bool("hidden", false, "启动时不显示主窗口（开机自启时使用）")
	flag.Parse()
	if *showVersion {
		fmt.Println("opensync", version)
		return
	}
	link := *join
	for _, a := range os.Args[1:] {
		if strings.HasPrefix(strings.ToLower(a), "opensync://") {
			link = a
		}
	}
	if *dir == "" {
		*dir = platform.ConfigDir()
	}
	setupLogging(*dir)

	if *headless || !desktopAvailable {
		runHeadless(*dir, *port, link)
		return
	}
	runDesktop(*dir, link, *hidden)
}

func setupLogging(dir string) {
	_ = os.MkdirAll(dir, 0o700)
	f, err := os.OpenFile(dir+string(os.PathSeparator)+"opensync.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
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
