//go:build desktop

package main

import (
	_ "embed"
	"log"
	"net/http"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"
	"github.com/wailsapp/wails/v3/pkg/services/notifications"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/api"
	"github.com/Bizenits/FerryNest/internal/control"
	"github.com/Bizenits/FerryNest/internal/hubclient"
	"github.com/Bizenits/FerryNest/internal/i18n"
)

const desktopAvailable = true

var (
	//go:embed icons/appicon.png
	iconApp []byte
	//go:embed icons/tray.png
	iconTray []byte
	//go:embed icons/tray-syncing.png
	iconTraySyncing []byte
	//go:embed icons/tray-error.png
	iconTrayError []byte
	//go:embed icons/tray-paused.png
	iconTrayPaused []byte
	//go:embed icons/tray-offline.png
	iconTrayOffline []byte
	//go:embed icons/tray-mac.png
	iconMac []byte
	//go:embed icons/tray-mac-syncing.png
	iconMacSyncing []byte
	//go:embed icons/tray-mac-error.png
	iconMacError []byte
	//go:embed icons/tray-mac-paused.png
	iconMacPaused []byte
	//go:embed icons/tray-mac-offline.png
	iconMacOffline []byte
)

// desktopShell implements agent.Shell on top of Wails.
type desktopShell struct {
	app    *application.App
	notify *notifications.NotificationService
	tray   *application.SystemTray
	status *application.MenuItem
	pause  *application.MenuItem
	open   *application.MenuItem
	quit   *application.MenuItem
	menu   *application.Menu

	mu        sync.Mutex
	lastState string
	show      func()
}

func (d *desktopShell) Attention() {
	if d.show != nil {
		application.InvokeAsync(d.show)
	}
}

func (d *desktopShell) Mode() string { return "gui" }

func (d *desktopShell) PickFolder(title string) (string, error) {
	return d.app.Dialog.OpenFile().
		SetTitle(title).
		CanChooseDirectories(true).
		CanChooseFiles(false).
		CanCreateDirectories(true).
		SetButtonText(i18n.T(i18n.App(), "选择")).
		PromptForSingleSelection()
}

func (d *desktopShell) Clipboard() string {
	t, _ := d.app.Clipboard.Text()
	return t
}

func (d *desktopShell) Notify(title, body string) {
	if d.notify == nil {
		return
	}
	_ = d.notify.SendNotification(notifications.NotificationOptions{ID: "ferrynest-" + title, Title: title, Body: body})
}

func (d *desktopShell) AutostartEnabled() bool {
	ok, _ := d.app.Autostart.IsEnabled()
	return ok
}

func (d *desktopShell) SetAutostart(on bool) error {
	if on {
		return d.app.Autostart.EnableWithOptions(application.AutostartOptions{Identifier: "app.ferrynest.desktop", Arguments: []string{"--hidden"}})
	}
	return d.app.Autostart.Disable()
}

func (d *desktopShell) StatusChanged(state, summary string) {
	d.mu.Lock()
	if d.tray == nil {
		d.mu.Unlock()
		return
	}
	changedIcon := d.lastState != state
	d.lastState = state
	d.mu.Unlock()
	application.InvokeAsync(func() {
		d.tray.SetTooltip("FerryNest · " + summary)
		if d.status != nil {
			d.status.SetLabel(summary)
		}
		lang := i18n.App()
		if d.pause != nil {
			if state == "paused" {
				d.pause.SetLabel(i18n.T(lang, "继续全部同步"))
			} else {
				d.pause.SetLabel(i18n.T(lang, "暂停全部同步"))
			}
		}
		if d.open != nil {
			d.open.SetLabel(i18n.T(lang, "打开 FerryNest"))
			d.quit.SetLabel(i18n.T(lang, "退出 FerryNest"))
		}
		if d.menu != nil {
			d.menu.Update()
		}
		if changedIcon {
			d.setIcon(state)
		}
	})
}

func (d *desktopShell) setIcon(state string) {
	if runtime.GOOS == "darwin" {
		m := map[string][]byte{"syncing": iconMacSyncing, "error": iconMacError, "paused": iconMacPaused, "offline": iconMacOffline}
		ic, ok := m[state]
		if !ok {
			ic = iconMac
		}
		d.tray.SetTemplateIcon(ic)
		return
	}
	m := map[string][]byte{"syncing": iconTraySyncing, "starting": iconTraySyncing, "error": iconTrayError, "paused": iconTrayPaused, "offline": iconTrayOffline}
	ic, ok := m[state]
	if !ok {
		ic = iconTray
	}
	d.tray.SetIcon(ic)
}

func findLink(args []string) string {
	for _, a := range args {
		if l := strings.ToLower(a); hubclient.IsAppLink(l) {
			return a
		}
	}
	return ""
}

// hasWebKit reports whether the Linux webview runtime is installed.
func hasWebKit() bool {
	if runtime.GOOS != "linux" {
		return true
	}
	for _, d := range []string{"/usr/lib", "/usr/lib64", "/lib", "/usr/lib/x86_64-linux-gnu", "/usr/lib/aarch64-linux-gnu", "/lib/x86_64-linux-gnu", "/lib/aarch64-linux-gnu"} {
		for _, n := range []string{"libwebkitgtk-6.0.so.4", "libwebkit2gtk-4.1.so.0"} {
			if _, err := os.Stat(d + "/" + n); err == nil {
				return true
			}
		}
	}
	return false
}

func runDesktop(dir, link string, hidden bool) {
	if !hasWebKit() || (runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "") {
		log.Printf("no WebKitGTK runtime or display found: running headless")
		runHeadlessOpen(dir, 8385, link, !hidden)
		return
	}
	shell := &desktopShell{}
	var ag *agent.Agent
	var window *application.WebviewWindow

	showWindow := func() {
		if window == nil {
			return
		}
		window.Show()
		window.Restore()
		window.Focus()
	}

	// The UI is served in-process: /wails/* by Wails, everything else
	// (static UI + /api) by our handler. Nothing listens on a port.
	var apiHandler http.Handler = http.NotFoundHandler()
	bundled := application.BundledAssetFileServer(api.DistFS())
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/wails/") {
			bundled.ServeHTTP(w, r)
			return
		}
		apiHandler.ServeHTTP(w, r)
	})

	notifier := notifications.New()
	app := application.New(application.Options{
		Name:        "FerryNest",
		Description: "Multi-device folder sync",
		Icon:        iconApp,
		Services:    []application.Service{application.NewService(notifier)},
		Assets:      application.AssetOptions{Handler: handler, DisableLogging: true},
		Mac: application.MacOptions{
			ApplicationShouldTerminateAfterLastWindowClosed: false,
		},
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: "app.ferrynest.desktop",
			OnSecondInstanceLaunch: func(data application.SecondInstanceData) {
				if l := findLink(data.Args); l != "" && ag != nil {
					ag.SetPendingLink(l)
				}
				application.InvokeAsync(showWindow)
			},
		},
	})
	shell.app = app
	shell.notify = notifier
	shell.show = func() { showWindow() }

	ctx, cancel := signalContext()
	a, err := agent.New(version, dir, shell)
	if err != nil {
		log.Fatal(err)
	}
	ag = a
	if link != "" {
		ag.SetPendingLink(link)
	}
	apiHandler = (&api.Server{A: ag}).Handler()

	window = app.Window.NewWithOptions(application.WebviewWindowOptions{
		Name:             "main",
		Title:            "FerryNest",
		Width:            1120,
		Height:           740,
		MinWidth:         880,
		MinHeight:        580,
		URL:              "/",
		Hidden:           hidden,
		EnableFileDrop:   true,
		BackgroundColour: application.NewRGB(244, 246, 250),
		Mac: application.MacWindow{
			TitleBar:                application.MacTitleBarHiddenInset,
			InvisibleTitleBarHeight: 40,
		},
	})
	window.RegisterHook(events.Common.WindowClosing, func(e *application.WindowEvent) {
		if ag.CloseToTray() {
			window.Hide()
			e.Cancel()
			return
		}
		app.Quit()
	})
	window.OnWindowEvent(events.Common.WindowFilesDropped, func(e *application.WindowEvent) {
		var dirs []string
		for _, f := range e.Context().DroppedFiles() {
			if st, err := os.Stat(f); err == nil && st.IsDir() {
				dirs = append(dirs, f)
			}
		}
		if len(dirs) > 0 {
			ag.SetPendingDrop(dirs)
		} else {
			shell.Notify("FerryNest", i18n.T(i18n.App(), "请拖入文件夹（而不是单个文件）"))
		}
	})
	app.Event.OnApplicationEvent(events.Common.ApplicationLaunchedWithUrl, func(e *application.ApplicationEvent) {
		if u := e.Context().URL(); u != "" {
			ag.SetPendingLink(u)
			showWindow()
		}
	})
	if runtime.GOOS == "darwin" {
		app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) { showWindow() })
	}

	// tray
	tray := app.SystemTray.New()
	shell.tray = tray
	shell.setIcon("starting")
	tray.SetTooltip("FerryNest")
	menu := app.NewMenu()
	shell.menu = menu
	shell.status = menu.Add(i18n.T(i18n.App(), "正在启动…")).SetEnabled(false)
	menu.AddSeparator()
	shell.open = menu.Add(i18n.T(i18n.App(), "打开 FerryNest")).OnClick(func(*application.Context) { showWindow() })
	shell.pause = menu.Add(i18n.T(i18n.App(), "暂停全部同步")).OnClick(func(*application.Context) {
		st := ag.State()
		ag.SetAllPaused(st.Overall.State != "paused")
	})
	menu.AddSeparator()
	shell.quit = menu.Add(i18n.T(i18n.App(), "退出 FerryNest")).OnClick(func(*application.Context) { app.Quit() })
	tray.SetMenu(menu)
	if runtime.GOOS != "darwin" {
		tray.OnClick(showWindow) // left click opens the window on Windows/Linux
	}

	app.OnShutdown(func() {
		ag.Shutdown()
		cancel()
		ag.WaitEngineStopped()
	})

	log.Printf("FerryNest %s started", version)
	if err := ag.Start(ctx); err != nil {
		app.Dialog.Error().SetTitle(i18n.T(i18n.App(), "FerryNest 无法启动")).SetMessage(err.Error()).Show()
	}
	control.Start(ctx, ag, apiHandler, version)
	if err := app.Run(); err != nil {
		log.Fatal(err)
	}
}
