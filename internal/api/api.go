// Package api is the local HTTP API the UI talks to. In the desktop app it
// is served in-process through the webview asset handler (no open port);
// in headless mode it listens on 127.0.0.1 behind a random access token.
package api

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/i18n"
	"github.com/Bizenits/FerryNest/internal/ignore"
	"github.com/Bizenits/FerryNest/internal/platform"
)

//go:embed all:dist
var dist embed.FS

type Server struct {
	A *agent.Agent
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	h := func(pattern string, fn func(r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			v, err := fn(r)
			write(w, v, localize(r, err))
		})
	}
	ctx := func(r *http.Request, d time.Duration) (context.Context, context.CancelFunc) {
		return context.WithTimeout(r.Context(), d)
	}

	h("GET /api/state", func(r *http.Request) (any, error) { return s.A.State(), nil })
	h("GET /api/templates", func(r *http.Request) (any, error) {
		lang := langOf(r)
		out := make([]ignore.Template, 0, len(ignore.Templates))
		for _, t := range ignore.Templates {
			t.Name, t.Description = i18n.T(lang, t.Name), i18n.T(lang, t.Description)
			out = append(out, t)
		}
		return out, nil
	})
	h("GET /api/activity", func(r *http.Request) (any, error) {
		return s.A.Activity(r.URL.Query().Get("folder"), 100), nil
	})
	h("GET /api/clipboard-link", func(r *http.Request) (any, error) {
		return map[string]string{"link": s.A.ClipboardLink()}, nil
	})

	// connect
	h("POST /api/connect", func(r *http.Request) (any, error) {
		var req struct{ Link string }
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r, 40*time.Second)
		defer cancel()
		return s.A.Connect(c, req.Link)
	})
	h("POST /api/connect/account", func(r *http.Request) (any, error) {
		var req struct{ Step, HubURL, HubPin, Username, Password, Invite, Code string }
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r, 40*time.Second)
		defer cancel()
		return ok(s.A.ConnectWithAccount(c, req.Step, req.HubURL, req.HubPin, req.Username, req.Password, req.Invite, req.Code))
	})
	h("POST /api/logout", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 20*time.Second)
		defer cancel()
		return ok(s.A.Logout(c))
	})
	// LAN host & pairing
	h("GET /api/lan/hosts", func(r *http.Request) (any, error) { return s.A.FindLANHosts(), nil })
	h("POST /api/lan/host", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 40*time.Second)
		defer cancel()
		return ok(s.A.CreateLANHost(c))
	})
	h("DELETE /api/lan/host", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 20*time.Second)
		defer cancel()
		return ok(s.A.StopLANHost(c))
	})
	// the server this computer connects to
	h("GET /api/hub/diagnose", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 10*time.Second)
		defer cancel()
		return s.A.DiagnoseHub(c), nil
	})
	h("GET /api/hub/server-data", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 10*time.Second)
		defer cancel()
		return s.A.FindServerData(c), nil
	})
	h("POST /api/hub/pick-server-data", func(r *http.Request) (any, error) {
		p, err := s.A.PickFolder(i18n.T(langOf(r), "选择服务器的数据文件夹（里面有 hub.json）"))
		return map[string]string{"path": p}, err
	})
	h("POST /api/hub/host", func(r *http.Request) (any, error) {
		var req struct{ Dir string }
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r, 20*time.Second)
		defer cancel()
		return ok(s.A.HostServer(c, req.Dir))
	})
	h("DELETE /api/hub/host", func(r *http.Request) (any, error) {
		s.A.StopHostedServer()
		return ok(nil)
	})
	h("POST /api/mac/repair", func(r *http.Request) (any, error) { return ok(s.A.RepairMacApp()) })
	h("POST /api/pair", func(r *http.Request) (any, error) {
		var req struct{ HubURL, HubPin, Code string }
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r, 40*time.Second)
		defer cancel()
		return ok(s.A.PairWithCode(c, req.HubURL, req.HubPin, req.Code))
	})
	h("POST /api/pair-code", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 20*time.Second)
		defer cancel()
		return s.A.NewPairCode(c)
	})
	h("GET /api/pair-code/{code}", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 20*time.Second)
		defer cancel()
		return s.A.PairCodeStatus(c, r.PathValue("code"))
	})
	// first-run selection
	h("GET /api/setup/suggest", func(r *http.Request) (any, error) {
		return map[string]string{"path": s.A.SuggestedPath(r.URL.Query().Get("id"), r.URL.Query().Get("name"))}, nil
	})
	h("POST /api/setup", func(r *http.Request) (any, error) {
		var req agent.SetupReq
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r, 120*time.Second)
		defer cancel()
		return ok(s.A.FinishSetup(c, req))
	})
	h("POST /api/setup/skip", func(r *http.Request) (any, error) { s.A.SkipSetup(); return ok(nil) })
	// server administration (admins only; forwarded to the hub)
	for _, m := range []string{"GET", "POST", "PATCH", "DELETE"} {
		method := m
		h(method+" /api/admin/{path...}", func(r *http.Request) (any, error) {
			var body any
			if method != "GET" && method != "DELETE" {
				_ = read(r, &body)
			}
			c, cancel := ctx(r, 20*time.Second)
			defer cancel()
			return s.A.AdminDo(c, method, "/admin/"+r.PathValue("path"), body)
		})
	}
	h("POST /api/link", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 20*time.Second)
		defer cancel()
		return s.A.NewLink(c)
	})

	// folders
	h("POST /api/pick-folder", func(r *http.Request) (any, error) {
		p, err := s.A.PickFolder(i18n.T(langOf(r), "选择要同步的文件夹"))
		return map[string]string{"path": p}, err
	})
	h("GET /api/drop", func(r *http.Request) (any, error) { return map[string]any{"paths": s.A.TakeDrop()}, nil })
	h("POST /api/inspect", func(r *http.Request) (any, error) {
		var req struct{ Path string }
		if err := read(r, &req); err != nil {
			return nil, err
		}
		return s.A.Inspect(req.Path), nil
	})
	h("GET /api/fs", func(r *http.Request) (any, error) { return s.A.ListDir(r.URL.Query().Get("path")) })
	h("POST /api/open", func(r *http.Request) (any, error) {
		var req struct{ Path, SpaceID, URL string }
		if err := read(r, &req); err != nil {
			return nil, err
		}
		target := req.Path
		if req.SpaceID != "" {
			root := s.A.LocalPath(req.SpaceID)
			if root == "" {
				return nil, &agent.UserError{Msg: "空间未在本机同步"}
			}
			target = root
			if req.Path != "" {
				return ok(platform.Reveal(root + string(sepFor(root)) + strings.ReplaceAll(req.Path, "/", string(sepFor(root)))))
			}
		}
		if req.URL != "" && (strings.HasPrefix(req.URL, "http://") || strings.HasPrefix(req.URL, "https://")) {
			target = req.URL
		}
		if target == "" {
			return nil, &agent.UserError{Msg: "缺少路径"}
		}
		return ok(platform.Open(target))
	})

	// spaces
	h("POST /api/spaces", func(r *http.Request) (any, error) {
		var req agent.CreateSpaceReq
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r, 30*time.Second)
		defer cancel()
		return s.A.CreateSpace(c, req)
	})
	h("PATCH /api/spaces/{id}", func(r *http.Request) (any, error) {
		var req agent.UpdateSpaceReq
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r, 30*time.Second)
		defer cancel()
		return ok(s.A.UpdateSpace(c, r.PathValue("id"), req))
	})
	h("DELETE /api/spaces/{id}", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 30*time.Second)
		defer cancel()
		return ok(s.A.DeleteSpace(c, r.PathValue("id")))
	})
	h("POST /api/spaces/{id}/join", func(r *http.Request) (any, error) {
		var req struct{ Path string }
		_ = read(r, &req)
		c, cancel := ctx(r, 30*time.Second)
		defer cancel()
		return ok(s.A.JoinSpace(c, r.PathValue("id"), req.Path))
	})
	h("POST /api/spaces/{id}/relocate", func(r *http.Request) (any, error) {
		var req struct {
			Path string `json:"path"`
			Move bool   `json:"move"`
		}
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r, 30*time.Second)
		defer cancel()
		return ok(s.A.RelocateSpace(c, r.PathValue("id"), req.Path, req.Move))
	})
	h("POST /api/spaces/{id}/relocate/clear", func(r *http.Request) (any, error) {
		s.A.ClearMoveError(r.PathValue("id"))
		return ok(nil)
	})
	h("POST /api/spaces/{id}/leave", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 30*time.Second)
		defer cancel()
		return ok(s.A.LeaveSpace(c, r.PathValue("id")))
	})
	h("POST /api/spaces/{id}/scan", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 10*time.Second)
		defer cancel()
		return ok(s.A.Scan(c, r.PathValue("id")))
	})
	h("POST /api/spaces/{id}/fix-local", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 10*time.Second)
		defer cancel()
		return ok(s.A.FixLocalChanges(c, r.PathValue("id")))
	})
	h("PUT /api/spaces/{id}/members/{dev}", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 20*time.Second)
		defer cancel()
		return ok(s.A.SetMember(c, r.PathValue("id"), r.PathValue("dev"), true))
	})
	h("DELETE /api/spaces/{id}/members/{dev}", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 20*time.Second)
		defer cancel()
		return ok(s.A.SetMember(c, r.PathValue("id"), r.PathValue("dev"), false))
	})
	h("GET /api/spaces/{id}/versions", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 30*time.Second)
		defer cancel()
		return s.A.Versions(c, r.PathValue("id"))
	})
	h("POST /api/spaces/{id}/restore", func(r *http.Request) (any, error) {
		var req struct {
			Path        string    `json:"path"`
			VersionTime time.Time `json:"versionTime"`
			Generation  string    `json:"generation"` // a version kept by the agent guard
		}
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r, 30*time.Second)
		defer cancel()
		if req.Generation != "" {
			return ok(s.A.RestoreGuardVersion(c, r.PathValue("id"), req.Path, req.Generation))
		}
		return ok(s.A.RestoreVersion(c, r.PathValue("id"), req.Path, req.VersionTime))
	})
	h("GET /api/spaces/{id}/conflicts", func(r *http.Request) (any, error) { return s.A.Conflicts(r.PathValue("id")) })
	h("POST /api/spaces/{id}/conflicts", func(r *http.Request) (any, error) {
		var req struct{ Path, Keep string }
		if err := read(r, &req); err != nil {
			return nil, err
		}
		return ok(s.A.ResolveConflict(r.PathValue("id"), req.Path, req.Keep))
	})

	// devices & settings
	h("POST /api/new-devices/{id}/confirm", func(r *http.Request) (any, error) { return ok(s.A.ConfirmDevice(r.PathValue("id"))) })
	h("PATCH /api/devices/{id}", func(r *http.Request) (any, error) {
		var req struct {
			Name     *string
			AutoJoin *bool
		}
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r, 20*time.Second)
		defer cancel()
		if req.AutoJoin != nil {
			if err := s.A.SetAutoJoin(c, *req.AutoJoin); err != nil {
				return nil, err
			}
		}
		if req.Name != nil {
			return ok(s.A.RenameDevice(c, r.PathValue("id"), *req.Name))
		}
		return ok(nil)
	})
	h("DELETE /api/devices/{id}", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 20*time.Second)
		defer cancel()
		return ok(s.A.RemoveDevice(c, r.PathValue("id")))
	})
	h("PATCH /api/settings", func(r *http.Request) (any, error) {
		var req agent.SettingsReq
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r, 20*time.Second)
		defer cancel()
		return ok(s.A.UpdateSettings(c, req))
	})
	h("GET /api/advanced", func(r *http.Request) (any, error) { return s.A.Advanced(), nil })
	h("GET /api/mcp", func(r *http.Request) (any, error) { return mcpSetup(s.A), nil })
	s.agentRoutes(h) // Settings → AI agents (agents.go)
	h("GET /api/legacy", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 10*time.Second)
		defer cancel()
		return s.A.ScanLegacy(c), nil
	})
	h("POST /api/legacy/migrate", func(r *http.Request) (any, error) {
		var req struct {
			IDs      []string `json:"ids"`
			PauseOld bool     `json:"pauseOld"`
		}
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r, 2*time.Minute)
		defer cancel()
		return s.A.MigrateLegacy(c, req.IDs, req.PauseOld)
	})
	// Approving agent requests is only possible from the UI: this route is
	// not on the agent control endpoint's allowlist.
	h("POST /api/approvals/{id}", func(r *http.Request) (any, error) {
		var req struct {
			Approve     bool   `json:"approve"`
			GrantManage bool   `json:"grantManage"`
			Level       string `json:"level"` // per-agent approvals: chosen level and scope
			Scope       string `json:"scope"`
		}
		if err := read(r, &req); err != nil {
			return nil, err
		}
		return ok(s.A.ResolveApprovalChoice(r.PathValue("id"), req.Approve, req.GrantManage, req.Level, req.Scope))
	})

	s.guardRoutes(h, ctx) // agent guard, checkpoints, verify (guard.go)
	s.fleetRoutes(h)

	sub, _ := fs.Sub(dist, "dist")
	files := http.FileServer(http.FS(sub))
	mux.Handle("/", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			write(w, nil, &agent.UserError{Msg: "not found"})
			return
		}
		if _, err := fs.Stat(sub, strings.TrimPrefix(r.URL.Path, "/")); err != nil || r.URL.Path == "/" {
			r.URL.Path = "/"
			w.Header().Set("Cache-Control", "no-cache")
		}
		files.ServeHTTP(w, r)
	}))
	return mux
}

func langOf(r *http.Request) string {
	if l := i18n.FromAcceptLanguage(r.Header.Get("Accept-Language")); l != "" {
		return l
	}
	return i18n.App()
}

// localize renders user errors in the language the UI asked for.
func localize(r *http.Request, err error) error {
	var ue *agent.UserError
	if errors.As(err, &ue) {
		lang := i18n.FromAcceptLanguage(r.Header.Get("Accept-Language"))
		if lang == "" {
			lang = i18n.App()
		}
		return &agent.UserError{Msg: ue.Localize(lang)}
	}
	return err
}

func sepFor(p string) rune {
	if strings.Contains(p, `\`) {
		return '\\'
	}
	return '/'
}

func ok(err error) (any, error) {
	if err != nil {
		return nil, err
	}
	return map[string]bool{"ok": true}, nil
}

func read(r *http.Request, v any) error {
	if err := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 1<<20)).Decode(v); err != nil {
		return &agent.UserError{Msg: "请求格式错误"}
	}
	return nil
}

func write(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		code := http.StatusInternalServerError
		var ue *agent.UserError
		if errors.As(err, &ue) {
			code = http.StatusBadRequest
		}
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	if v == nil {
		v = map[string]any{}
	}
	_ = json.NewEncoder(w).Encode(v)
}

// ---- headless protection ----

// Protect wraps h for headless mode: only loopback Host headers (prevents
// DNS rebinding), and a session cookie obtained via ?token=.
func Protect(h http.Handler, token string, port int) http.Handler {
	allowed := map[string]bool{
		"127.0.0.1:" + strconv.Itoa(port): true,
		"localhost:" + strconv.Itoa(port): true,
		"[::1]:" + strconv.Itoa(port):     true,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !allowed[r.Host] && !isLoopbackHost(r.Host) {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if t := r.URL.Query().Get("token"); t != "" && t == token {
			http.SetCookie(w, &http.Cookie{Name: "ferrynest", Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
			http.Redirect(w, r, "/", http.StatusFound)
			return
		}
		c, err := r.Cookie("ferrynest")
		if err != nil || c.Value != token {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`<meta charset="utf-8"><p style="font-family:sans-serif;padding:40px">Open the web UI with the link printed by <code>ferrynest --headless</code> when it started.<br>请使用 <code>ferrynest --headless</code> 启动时打印的链接打开管理界面。</p>`))
			return
		}
		h.ServeHTTP(w, r)
	})
}

func isLoopbackHost(hostport string) bool {
	host, _, err := net.SplitHostPort(hostport)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// DistFS returns the embedded UI files (for the desktop shell).
func DistFS() fs.FS {
	sub, _ := fs.Sub(dist, "dist")
	return sub
}

// mcpSetup returns ready-to-paste configuration for common MCP clients.
func mcpSetup(a *agent.Agent) map[string]any {
	exe, err := os.Executable()
	if err != nil {
		exe = "ferrynest"
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	args := []string{"mcp"}
	if a.Dir() != platform.ConfigDir() {
		args = append(args, "--config-dir", a.Dir())
	}
	quoted := exe
	if strings.ContainsAny(exe, " \t") {
		quoted = `"` + exe + `"`
	}
	desktop, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{"ferrynest": map[string]any{"command": exe, "args": args}}}, "", "  ")
	return map[string]any{
		"level":         a.MCPLevel(),
		"command":       exe,
		"args":          args,
		"claudeCode":    "claude mcp add ferrynest -- " + quoted + " " + strings.Join(args, " "),
		"claudeDesktop": string(desktop),
	}
}
