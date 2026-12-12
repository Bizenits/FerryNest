// Package mcpserver implements `opensync mcp`: a Model Context Protocol
// server (stdio) that lets AI agents such as Claude Code query and manage
// OpenSync on this computer. It is a thin, stateless bridge to the running
// client's loopback control endpoint, which enforces the user's chosen
// permission level (off / read / manage) and records every change.
package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/opensync/opensync/internal/agent"
	"github.com/opensync/opensync/internal/control"
)

const instructions = `OpenSync keeps folders ("spaces") in sync across the user's computers, peer to peer.
Use these tools to check sync status, find where a space lives on this computer, wait until
changes have reached other computers (wait_for_sync), recover old file versions and manage spaces.
To read or write file contents, use the local path from list_spaces/locate_path with your normal
file tools: OpenSync syncs whatever is on disk. Tools never delete files. If a tool reports that
agent access is disabled or read-only, ask the user to change it in OpenSync → 设置 → 智能体（MCP）.`

// Bridge talks to the running OpenSync client.
type Bridge struct {
	Dir     string
	Version string
	// Launch starts the OpenSync app in the background when it is not
	// running (nil disables auto start).
	Launch func() error

	HTTP *http.Client
	info *control.Info
}

func (b *Bridge) client() *http.Client {
	if b.HTTP == nil {
		b.HTTP = &http.Client{Timeout: 60 * time.Second}
	}
	return b.HTTP
}

var errNotRunning = errors.New("OpenSync 没有在运行。请让用户打开 OpenSync 应用后重试。")

// connect locates (and if needed starts) the running client.
func (b *Bridge) connect(ctx context.Context) (*control.Info, error) {
	try := func() (*control.Info, error) {
		info, err := control.ReadInfo(b.Dir)
		if err != nil {
			return nil, errNotRunning
		}
		req, _ := http.NewRequestWithContext(ctx, "GET", info.URL+"/api/control/ping", nil)
		req.Header.Set("Authorization", "Bearer "+info.Token)
		resp, err := b.client().Do(req)
		if err != nil {
			return nil, errNotRunning
		}
		resp.Body.Close()
		if resp.StatusCode != 200 {
			return nil, errNotRunning
		}
		return info, nil
	}
	if b.info != nil {
		if info, err := try(); err == nil {
			b.info = info
			return info, nil
		}
	}
	info, err := try()
	if err == nil {
		b.info = info
		return info, nil
	}
	if b.Launch == nil {
		return nil, err
	}
	if lerr := b.Launch(); lerr != nil {
		return nil, fmt.Errorf("OpenSync 没有在运行，自动启动失败：%v", lerr)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		if info, err = try(); err == nil {
			b.info = info
			return info, nil
		}
	}
	return nil, errors.New("已尝试启动 OpenSync，但 30 秒内没有就绪。请让用户手动打开 OpenSync。")
}

// call performs a request against the control endpoint. action is a human
// readable description recorded in the user's activity feed.
func (b *Bridge) call(ctx context.Context, method, path string, in, out any, action string) error {
	info, err := b.connect(ctx)
	if err != nil {
		return err
	}
	var body io.Reader
	if in != nil {
		data, _ := json.Marshal(in)
		body = bytes.NewReader(data)
	}
	req, err := http.NewRequestWithContext(ctx, method, info.URL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+info.Token)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if action != "" {
		req.Header.Set("X-OpenSync-Action", url.PathEscape(action))
	}
	resp, err := b.client().Do(req)
	if err != nil {
		b.info = nil
		return errNotRunning
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		if e.Error == "" {
			e.Error = fmt.Sprintf("OpenSync 返回错误 %d", resp.StatusCode)
		}
		return errors.New(e.Error)
	}
	if out == nil {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func (b *Bridge) state(ctx context.Context) (*agent.AppState, error) {
	var s agent.AppState
	if err := b.call(ctx, "GET", "/api/state", nil, &s, ""); err != nil {
		return nil, err
	}
	if !s.Connected {
		return &s, errors.New("这台电脑的 OpenSync 还没有连接到服务器。请让用户先在 OpenSync 中完成连接。")
	}
	return &s, nil
}

func names(spaces []agent.SpaceView) string {
	var n []string
	for _, s := range spaces {
		n = append(n, "「"+s.Name+"」")
	}
	if len(n) == 0 {
		return "（目前没有任何空间）"
	}
	return strings.Join(n, "、")
}

// findSpace resolves a space by name, id, folder id or local path.
func findSpace(s *agent.AppState, ref string) (*agent.SpaceView, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, errors.New("请指定空间（名称、ID 或本地路径）")
	}
	for i := range s.Spaces {
		sp := &s.Spaces[i]
		if sp.ID == ref || sp.FolderID == ref || strings.EqualFold(sp.Name, ref) ||
			(sp.LocalPath != "" && filepath.Clean(sp.LocalPath) == filepath.Clean(ref)) {
			return sp, nil
		}
	}
	return nil, fmt.Errorf("找不到空间 %q。现有空间：%s", ref, names(s.Spaces))
}

func findDevice(s *agent.AppState, ref string) (*agent.DeviceItem, error) {
	for i := range s.Devices {
		d := &s.Devices[i]
		if d.ID == ref || strings.EqualFold(d.Name, ref) || d.DeviceID == ref {
			return d, nil
		}
	}
	var n []string
	for _, d := range s.Devices {
		n = append(n, "「"+d.Name+"」")
	}
	return nil, fmt.Errorf("找不到设备 %q。现有设备：%s", ref, strings.Join(n, "、"))
}

// ---- output types ----

type SpaceSummary struct {
	Name        string   `json:"name"`
	ID          string   `json:"id"`
	State       string   `json:"state" jsonschema:"synced, syncing, scanning, paused, error, waiting (for other devices), starting or notHere (not synced on this computer)"`
	ProgressPct float64  `json:"progressPct"`
	LocalPath   string   `json:"localPath,omitempty" jsonschema:"where the space lives on this computer (empty if not synced here)"`
	SizeBytes   int64    `json:"sizeBytes"`
	Files       int64    `json:"files"`
	NeedBytes   int64    `json:"needBytes" jsonschema:"bytes this computer still has to download"`
	Mode        string   `json:"mode,omitempty" jsonschema:"sendreceive (two-way), sendonly (upload only) or receiveonly (download only)"`
	Errors      int      `json:"errors"`
	SyncedOn    []string `json:"syncedOn" jsonschema:"computers that sync this space"`
}

func summarize(sp *agent.SpaceView) SpaceSummary {
	out := SpaceSummary{Name: sp.Name, ID: sp.ID, State: sp.State, ProgressPct: round1(sp.Progress), LocalPath: sp.LocalPath,
		SizeBytes: sp.GlobalBytes, Files: sp.GlobalFiles, NeedBytes: sp.NeedBytes, Mode: sp.Mode, Errors: len(sp.Errors), SyncedOn: []string{}}
	for _, m := range sp.Members {
		if m.Status == "joined" {
			out.SyncedOn = append(out.SyncedOn, m.Name)
		}
	}
	return out
}

func round1(f float64) float64 { return float64(int(f*10+0.5)) / 10 }

type StatusOut struct {
	State        string         `json:"state" jsonschema:"overall: synced, syncing, paused, error, offline, starting"`
	Summary      string         `json:"summary"`
	ThisDevice   string         `json:"thisDevice"`
	Server       string         `json:"server"`
	ServerOnline bool           `json:"serverOnline"`
	UploadBps    int64          `json:"uploadBytesPerSec"`
	DownloadBps  int64          `json:"downloadBytesPerSec"`
	Spaces       []SpaceSummary `json:"spaces"`
}

type SpacesOut struct {
	Spaces []SpaceSummary `json:"spaces"`
}

type MemberOut struct {
	Device      string  `json:"device"`
	ThisDevice  bool    `json:"thisDevice"`
	Status      string  `json:"status" jsonschema:"joined or invited"`
	Mode        string  `json:"mode"`
	Connected   bool    `json:"connected"`
	CompletePct float64 `json:"completePct" jsonschema:"how much of the space that device has (-1 = unknown)"`
}

type SpaceDetail struct {
	SpaceSummary
	IgnoreTemplates []string     `json:"ignoreTemplates"`
	IgnoreCustom    string       `json:"ignoreCustom"`
	HistoryDays     int          `json:"historyDays"`
	Members         []MemberOut  `json:"members"`
	FailedFiles     []FailedFile `json:"failedFiles"`
	LocalChanges    int64        `json:"localUnsentChanges"`
}

type FailedFile struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

type DeviceOut struct {
	Name       string `json:"name"`
	ThisDevice bool   `json:"thisDevice"`
	Online     bool   `json:"online"`
	Connected  bool   `json:"connected"`
	Connection string `json:"connection,omitempty" jsonschema:"lan, wan (direct over internet) or relay"`
	Platform   string `json:"platform"`
	LastSeen   string `json:"lastSeen"`
	Spaces     int    `json:"spaces"`
}

type DevicesOut struct {
	Devices []DeviceOut `json:"devices"`
}

type ActivityOut struct {
	Items []agent.Activity `json:"items"`
}

type VersionsOut struct {
	Files []agent.VersionedFile `json:"files"`
	Total int                   `json:"total"`
}

type ConflictsOut struct {
	Conflicts []agent.Conflict `json:"conflicts"`
}

type LocateOut struct {
	InSpace      bool        `json:"inSpace"`
	Space        string      `json:"space,omitempty"`
	RelativePath string      `json:"relativePath,omitempty"`
	SpaceState   string      `json:"spaceState,omitempty"`
	OtherDevices []MemberOut `json:"otherDevices,omitempty"`
	Hint         string      `json:"hint,omitempty"`
}

type WaitOut struct {
	Synced         bool        `json:"synced"`
	ElapsedSeconds int         `json:"elapsedSeconds"`
	Space          string      `json:"space"`
	LocalState     string      `json:"localState"`
	Devices        []MemberOut `json:"devices"`
	WaitingFor     []string    `json:"waitingFor"`
	Message        string      `json:"message"`
}

type OKOut struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

func members(sp *agent.SpaceView) []MemberOut {
	out := []MemberOut{}
	for _, m := range sp.Members {
		c := m.Completion
		if m.IsMe {
			c = sp.Progress
		}
		out = append(out, MemberOut{Device: m.Name, ThisDevice: m.IsMe, Status: m.Status, Mode: m.Mode,
			Connected: m.IsMe || m.Connected, CompletePct: round1(c)})
	}
	return out
}

// ---- inputs ----

type None struct{}

type SpaceIn struct {
	Space string `json:"space" jsonschema:"space name, id or its local path"`
}

type ActivityIn struct {
	Space string `json:"space,omitempty" jsonschema:"optional space to filter by"`
	Limit int    `json:"limit,omitempty" jsonschema:"max items (default 30, max 100)"`
}

type VersionsIn struct {
	Space      string `json:"space" jsonschema:"space name, id or local path"`
	PathPrefix string `json:"pathPrefix,omitempty" jsonschema:"only files whose path (relative to the space) starts with or contains this"`
	Limit      int    `json:"limit,omitempty" jsonschema:"max files (default 50)"`
}

type LocateIn struct {
	Path string `json:"path" jsonschema:"absolute local path of a file or folder"`
}

type WaitIn struct {
	Space          string `json:"space,omitempty" jsonschema:"space name/id; or give path instead"`
	Path           string `json:"path,omitempty" jsonschema:"a local file or folder inside a space"`
	Device         string `json:"device,omitempty" jsonschema:"only wait for this computer (default: every computer that syncs the space)"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty" jsonschema:"default 300, max 1800"`
}

type CreateIn struct {
	Path    string   `json:"path" jsonschema:"absolute path of an existing folder on this computer"`
	Name    string   `json:"name,omitempty" jsonschema:"space name shown on other computers (default: folder name)"`
	Devices []string `json:"devices,omitempty" jsonschema:"computer names to sync with (default: all of the user's computers)"`
}

type JoinIn struct {
	Space string `json:"space" jsonschema:"space name or id"`
	Path  string `json:"path,omitempty" jsonschema:"where to put it on this computer (default: the OpenSync folder)"`
}

type IgnoreIn struct {
	Space     string   `json:"space" jsonschema:"space name, id or local path"`
	Add       []string `json:"add,omitempty" jsonschema:"ignore patterns to add, e.g. *.log or /data"`
	Remove    []string `json:"remove,omitempty" jsonschema:"custom ignore patterns to remove"`
	Templates []string `json:"templates,omitempty" jsonschema:"replace built-in templates: node, python, rust, go, jvm, apple, dotnet, design, git"`
}

type RestoreIn struct {
	Space       string `json:"space" jsonschema:"space name, id or local path"`
	Path        string `json:"path" jsonschema:"file path relative to the space, as shown by list_versions"`
	VersionTime string `json:"versionTime,omitempty" jsonschema:"versionTime from list_versions (default: the most recent version)"`
}

type ConflictIn struct {
	Space string `json:"space" jsonschema:"space name, id or local path"`
	Path  string `json:"path" jsonschema:"the conflict copy path from list_conflicts"`
	Keep  string `json:"keep" jsonschema:"original (keep current file), conflict (use the other computer's version) or both (keep both, renamed)"`
}

type InviteIn struct {
	Space  string `json:"space" jsonschema:"space name or id"`
	Device string `json:"device" jsonschema:"computer name"`
}

type LinkOut struct {
	URL       string `json:"url" jsonschema:"open this link on the new computer"`
	ExpiresAt string `json:"expiresAt"`
}

func ro(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true}
}

func rw(title string, destructive, idempotent bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, DestructiveHint: &destructive, IdempotentHint: idempotent}
}

// NewServer builds the MCP server with all tools registered.
func NewServer(b *Bridge) *mcp.Server {
	s := mcp.NewServer(&mcp.Implementation{Name: "opensync", Title: "OpenSync", Version: b.Version},
		&mcp.ServerOptions{Instructions: instructions})

	// ---------------- read ----------------
	mcp.AddTool(s, &mcp.Tool{Name: "sync_status", Annotations: ro("同步状态"),
		Description: "Overall sync status of this computer and every space: is everything synced, what is still transferring, current speeds."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ None) (*mcp.CallToolResult, StatusOut, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, StatusOut{}, err
			}
			out := StatusOut{State: st.Overall.State, Summary: st.Overall.Text, ThisDevice: st.Me.Name,
				Server: st.Account.HubName + " (" + st.Account.HubURL + ")", ServerOnline: st.HubOnline,
				UploadBps: st.Overall.UpRate, DownloadBps: st.Overall.DownRate, Spaces: []SpaceSummary{}}
			for i := range st.Spaces {
				out.Spaces = append(out.Spaces, summarize(&st.Spaces[i]))
			}
			return nil, out, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_spaces", Annotations: ro("列出同步空间"),
		Description: "List all synced folders (spaces) of the user's account, with the local path on this computer, size, state and which computers sync them."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ None) (*mcp.CallToolResult, SpacesOut, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, SpacesOut{}, err
			}
			out := SpacesOut{Spaces: []SpaceSummary{}}
			for i := range st.Spaces {
				out.Spaces = append(out.Spaces, summarize(&st.Spaces[i]))
			}
			return nil, out, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "get_space", Annotations: ro("空间详情"),
		Description: "Details of one space: per-computer progress and connection, files that failed to sync and why, ignore rules, history retention."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SpaceIn) (*mcp.CallToolResult, SpaceDetail, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, SpaceDetail{}, err
			}
			sp, err := findSpace(st, in.Space)
			if err != nil {
				return nil, SpaceDetail{}, err
			}
			d := SpaceDetail{SpaceSummary: summarize(sp), IgnoreTemplates: sp.Ignore.Templates, IgnoreCustom: sp.Ignore.Custom,
				HistoryDays: sp.VersioningDays, Members: members(sp), FailedFiles: []FailedFile{}, LocalChanges: sp.LocalChanged}
			if d.IgnoreTemplates == nil {
				d.IgnoreTemplates = []string{}
			}
			for _, e := range sp.Errors {
				d.FailedFiles = append(d.FailedFiles, FailedFile{Path: e.Path, Error: e.Error})
			}
			return nil, d, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_devices", Annotations: ro("列出设备"),
		Description: "The user's computers: online status, whether this computer is connected to them and how (LAN, direct internet, relay)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ None) (*mcp.CallToolResult, DevicesOut, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, DevicesOut{}, err
			}
			out := DevicesOut{Devices: []DeviceOut{}}
			for _, d := range st.Devices {
				out.Devices = append(out.Devices, DeviceOut{Name: d.Name, ThisDevice: d.IsMe, Online: d.Online, Connected: d.Connected,
					Connection: d.Connection, Platform: d.Platform, LastSeen: d.LastSeen.Format(time.RFC3339), Spaces: d.Spaces})
			}
			return nil, out, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "recent_activity", Annotations: ro("文件动态"),
		Description: "Recent file changes on this computer: files received from other computers (dir=down), local changes sent out (dir=up) and actions taken by agents (dir=agent)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in ActivityIn) (*mcp.CallToolResult, ActivityOut, error) {
			q := ""
			if in.Space != "" {
				st, err := b.state(ctx)
				if err != nil {
					return nil, ActivityOut{}, err
				}
				sp, err := findSpace(st, in.Space)
				if err != nil {
					return nil, ActivityOut{}, err
				}
				q = "?folder=" + url.QueryEscape(sp.FolderID)
			}
			var items []agent.Activity
			if err := b.call(ctx, "GET", "/api/activity"+q, nil, &items, ""); err != nil {
				return nil, ActivityOut{}, err
			}
			limit := in.Limit
			if limit <= 0 || limit > 100 {
				limit = 30
			}
			if len(items) > limit {
				items = items[:limit]
			}
			if items == nil {
				items = []agent.Activity{}
			}
			return nil, ActivityOut{Items: items}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_versions", Annotations: ro("历史版本"),
		Description: "Older versions of files in a space that were replaced or deleted by syncing (kept for the space's history period). Newest first. Use restore_version to bring one back."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in VersionsIn) (*mcp.CallToolResult, VersionsOut, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, VersionsOut{}, err
			}
			sp, err := findSpace(st, in.Space)
			if err != nil {
				return nil, VersionsOut{}, err
			}
			var files []agent.VersionedFile
			if err := b.call(ctx, "GET", "/api/spaces/"+sp.ID+"/versions", nil, &files, ""); err != nil {
				return nil, VersionsOut{}, err
			}
			out := VersionsOut{Files: []agent.VersionedFile{}}
			for _, f := range files {
				if in.PathPrefix == "" || strings.Contains(strings.ToLower(f.Path), strings.ToLower(in.PathPrefix)) {
					out.Files = append(out.Files, f)
				}
			}
			out.Total = len(out.Files)
			limit := in.Limit
			if limit <= 0 {
				limit = 50
			}
			if len(out.Files) > limit {
				out.Files = out.Files[:limit]
			}
			return nil, out, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "list_conflicts", Annotations: ro("冲突文件"),
		Description: "Files edited on two computers at the same time. Both versions are kept; use resolve_conflict to choose."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SpaceIn) (*mcp.CallToolResult, ConflictsOut, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, ConflictsOut{}, err
			}
			sp, err := findSpace(st, in.Space)
			if err != nil {
				return nil, ConflictsOut{}, err
			}
			var cs []agent.Conflict
			if err := b.call(ctx, "GET", "/api/spaces/"+sp.ID+"/conflicts", nil, &cs, ""); err != nil {
				return nil, ConflictsOut{}, err
			}
			if cs == nil {
				cs = []agent.Conflict{}
			}
			return nil, ConflictsOut{Conflicts: cs}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "locate_path", Annotations: ro("定位路径"),
		Description: "Tell whether a local file or folder is inside a synced space, which one, and how far the other computers are."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in LocateIn) (*mcp.CallToolResult, LocateOut, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, LocateOut{}, err
			}
			sp, rel := spaceForPath(st, in.Path)
			if sp == nil {
				return nil, LocateOut{InSpace: false, Hint: "这个路径不在任何同步空间中。可以用 create_space 把它所在的文件夹加入同步。"}, nil
			}
			var others []MemberOut
			for _, m := range members(sp) {
				if !m.ThisDevice {
					others = append(others, m)
				}
			}
			return nil, LocateOut{InSpace: true, Space: sp.Name, RelativePath: rel, SpaceState: sp.State, OtherDevices: others}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "wait_for_sync", Annotations: ro("等待同步完成"),
		Description: "Make OpenSync pick up local changes now, then wait until this computer and the other computers (or one given computer) have the latest version of the space. Use after writing files that must reach another machine."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in WaitIn) (*mcp.CallToolResult, WaitOut, error) {
			out, err := b.waitForSync(ctx, in)
			return nil, out, err
		})

	// ---------------- manage ----------------
	mcp.AddTool(s, &mcp.Tool{Name: "create_space", Annotations: rw("新建同步空间", false, false),
		Description: "Start syncing an existing local folder to the user's other computers. Dependency/build folders (node_modules, .venv, target…) are excluded automatically. Not allowed for the home folder, drive roots or system folders."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in CreateIn) (*mcp.CallToolResult, SpaceSummary, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, SpaceSummary{}, err
			}
			var ins agent.Inspection
			if err := b.call(ctx, "POST", "/api/inspect", map[string]string{"path": in.Path}, &ins, ""); err != nil {
				return nil, SpaceSummary{}, err
			}
			if ins.Error != "" {
				return nil, SpaceSummary{}, errors.New(ins.Error)
			}
			devs := []string{"*"}
			if len(in.Devices) > 0 {
				devs = nil
				for _, n := range in.Devices {
					d, err := findDevice(st, n)
					if err != nil {
						return nil, SpaceSummary{}, err
					}
					if !d.IsMe {
						devs = append(devs, d.ID)
					}
				}
			}
			name := in.Name
			if name == "" {
				name = ins.Name
			}
			var created struct {
				ID string `json:"id"`
			}
			body := map[string]any{"path": ins.Path, "name": name, "templates": ins.Templates, "devices": devs}
			if err := b.call(ctx, "POST", "/api/spaces", body, &created, "智能体新建了同步空间「"+name+"」："+ins.Path); err != nil {
				return nil, SpaceSummary{}, err
			}
			st, err = b.state(ctx)
			if err != nil {
				return nil, SpaceSummary{}, err
			}
			sp, err := findSpace(st, created.ID)
			if err != nil {
				return nil, SpaceSummary{}, err
			}
			return nil, summarize(sp), nil
		})

	b.spaceAction(s, "join_space", "在本机同步", "Start syncing an existing space (created on another computer) on this computer.", false, false,
		func(ctx context.Context, sp *agent.SpaceView, in JoinIn) (string, any, string, error) {
			return "POST", map[string]string{"path": in.Path}, "智能体在本机加入了空间「" + sp.Name + "」", nil
		}, "/join")
	b.spaceAction(s, "leave_space", "本机停止同步", "Stop syncing a space on this computer. Local files are kept; other computers are not affected.", true, true,
		func(ctx context.Context, sp *agent.SpaceView, in SpaceIn) (string, any, string, error) {
			return "POST", nil, "智能体让本机停止同步「" + sp.Name + "」（文件保留）", nil
		}, "/leave")
	b.spaceAction(s, "pause_space", "暂停", "Pause syncing a space on this computer.", false, true,
		func(ctx context.Context, sp *agent.SpaceView, in SpaceIn) (string, any, string, error) {
			return "PATCH", map[string]bool{"paused": true}, "智能体暂停了「" + sp.Name + "」", nil
		}, "")
	b.spaceAction(s, "resume_space", "继续", "Resume syncing a paused space.", false, true,
		func(ctx context.Context, sp *agent.SpaceView, in SpaceIn) (string, any, string, error) {
			return "PATCH", map[string]bool{"paused": false}, "智能体恢复了「" + sp.Name + "」的同步", nil
		}, "")
	b.spaceAction(s, "rescan", "立即扫描", "Check a space for local changes right now instead of waiting for the file watcher.", false, true,
		func(ctx context.Context, sp *agent.SpaceView, in SpaceIn) (string, any, string, error) {
			return "POST", nil, "智能体触发了「" + sp.Name + "」的扫描", nil
		}, "/scan")
	b.spaceAction(s, "invite_device", "邀请设备", "Also sync a space to another of the user's computers (it starts automatically there).", false, true,
		func(ctx context.Context, sp *agent.SpaceView, in InviteIn) (string, any, string, error) {
			return "PUT", nil, "智能体把「" + sp.Name + "」同步到「" + in.Device + "」", nil
		}, "/members/{device}")

	mcp.AddTool(s, &mcp.Tool{Name: "update_ignore", Annotations: rw("修改忽略规则", false, false),
		Description: "Change what a space does not sync. Applies on every computer. Patterns use Syncthing syntax (e.g. *.log, /build, cache)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in IgnoreIn) (*mcp.CallToolResult, SpaceDetail, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, SpaceDetail{}, err
			}
			sp, err := findSpace(st, in.Space)
			if err != nil {
				return nil, SpaceDetail{}, err
			}
			custom := editPatterns(sp.Ignore.Custom, in.Add, in.Remove)
			tpl := sp.Ignore.Templates
			if in.Templates != nil {
				tpl = in.Templates
			}
			body := map[string]any{"ignore": map[string]any{"templates": tpl, "custom": custom}}
			if err := b.call(ctx, "PATCH", "/api/spaces/"+sp.ID, body, nil, "智能体修改了「"+sp.Name+"」的忽略规则"); err != nil {
				return nil, SpaceDetail{}, err
			}
			return nil, SpaceDetail{SpaceSummary: summarize(sp), IgnoreTemplates: tpl, IgnoreCustom: custom, HistoryDays: sp.VersioningDays,
				Members: members(sp), FailedFiles: []FailedFile{}}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "restore_version", Annotations: rw("恢复历史版本", true, false),
		Description: "Bring back an older version of a file from the space's history. The current file (if any) is saved to history first, so this can be undone."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in RestoreIn) (*mcp.CallToolResult, OKOut, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, OKOut{}, err
			}
			sp, err := findSpace(st, in.Space)
			if err != nil {
				return nil, OKOut{}, err
			}
			vt := in.VersionTime
			if vt == "" {
				var files []agent.VersionedFile
				if err := b.call(ctx, "GET", "/api/spaces/"+sp.ID+"/versions", nil, &files, ""); err != nil {
					return nil, OKOut{}, err
				}
				for _, f := range files {
					if f.Path == in.Path && len(f.Versions) > 0 {
						vt = f.Versions[0].VersionTime.Format(time.RFC3339Nano)
					}
				}
				if vt == "" {
					return nil, OKOut{}, fmt.Errorf("「%s」中没有 %s 的历史版本，可以先用 list_versions 查看", sp.Name, in.Path)
				}
			}
			t, err := time.Parse(time.RFC3339Nano, vt)
			if err != nil {
				return nil, OKOut{}, fmt.Errorf("versionTime 格式不正确：%v", err)
			}
			if err := b.call(ctx, "POST", "/api/spaces/"+sp.ID+"/restore", map[string]any{"path": in.Path, "versionTime": t},
				nil, "智能体恢复了「"+sp.Name+"」中的 "+in.Path+"（"+t.Local().Format("01-02 15:04")+" 的版本）"); err != nil {
				return nil, OKOut{}, err
			}
			return nil, OKOut{OK: true, Message: "已恢复，将同步到其它电脑"}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "resolve_conflict", Annotations: rw("处理冲突", true, false),
		Description: "Resolve a conflict from list_conflicts by keeping the current file (original), the other computer's version (conflict), or both (the copy is renamed). The discarded version goes to history."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in ConflictIn) (*mcp.CallToolResult, OKOut, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, OKOut{}, err
			}
			sp, err := findSpace(st, in.Space)
			if err != nil {
				return nil, OKOut{}, err
			}
			if err := b.call(ctx, "POST", "/api/spaces/"+sp.ID+"/conflicts", map[string]string{"path": in.Path, "keep": in.Keep},
				nil, "智能体处理了「"+sp.Name+"」中的冲突："+in.Path+"（"+in.Keep+"）"); err != nil {
				return nil, OKOut{}, err
			}
			return nil, OKOut{OK: true, Message: "冲突已处理"}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "create_connection_link", Annotations: rw("添加电脑链接", false, false),
		Description: "Create a link that adds another computer to the user's account (valid 7 days). The user opens it on the new computer, installs OpenSync and clicks Connect."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ None) (*mcp.CallToolResult, LinkOut, error) {
			var r map[string]any
			if err := b.call(ctx, "POST", "/api/link", map[string]any{}, &r, "智能体生成了一个添加电脑的连接链接"); err != nil {
				return nil, LinkOut{}, err
			}
			return nil, LinkOut{URL: fmt.Sprint(r["url"]), ExpiresAt: fmt.Sprint(r["expiresAt"])}, nil
		})

	return s
}

// spaceAction registers a simple tool that resolves a space and calls one endpoint.
func spaceActionImpl[In any](b *Bridge, s *mcp.Server, name, title, desc string, destructive, idempotent bool,
	build func(context.Context, *agent.SpaceView, In) (string, any, string, error), suffix string, spaceOf func(In) string, deviceOf func(In) string) {
	mcp.AddTool(s, &mcp.Tool{Name: name, Description: desc, Annotations: rw(title, destructive, idempotent)},
		func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, OKOut, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, OKOut{}, err
			}
			sp, err := findSpace(st, spaceOf(in))
			if err != nil {
				return nil, OKOut{}, err
			}
			method, body, action, err := build(ctx, sp, in)
			if err != nil {
				return nil, OKOut{}, err
			}
			path := "/api/spaces/" + sp.ID + suffix
			if strings.Contains(suffix, "{device}") {
				d, err := findDevice(st, deviceOf(in))
				if err != nil {
					return nil, OKOut{}, err
				}
				if d.IsMe {
					return nil, OKOut{}, errors.New("这就是本机，请使用 join_space")
				}
				path = "/api/spaces/" + sp.ID + strings.Replace(suffix, "{device}", d.ID, 1)
			}
			if err := b.call(ctx, method, path, body, nil, action); err != nil {
				return nil, OKOut{}, err
			}
			return nil, OKOut{OK: true, Message: action}, nil
		})
}

func (b *Bridge) spaceAction(s *mcp.Server, name, title, desc string, destructive, idempotent bool, build any, suffix string) {
	switch f := build.(type) {
	case func(context.Context, *agent.SpaceView, SpaceIn) (string, any, string, error):
		spaceActionImpl(b, s, name, title, desc, destructive, idempotent, f, suffix, func(i SpaceIn) string { return i.Space }, nil)
	case func(context.Context, *agent.SpaceView, JoinIn) (string, any, string, error):
		spaceActionImpl(b, s, name, title, desc, destructive, idempotent, f, suffix, func(i JoinIn) string { return i.Space }, nil)
	case func(context.Context, *agent.SpaceView, InviteIn) (string, any, string, error):
		spaceActionImpl(b, s, name, title, desc, destructive, idempotent, f, suffix, func(i InviteIn) string { return i.Space }, func(i InviteIn) string { return i.Device })
	default:
		panic("spaceAction: unsupported builder")
	}
}

// editPatterns adds/removes lines from a custom ignore block.
func editPatterns(custom string, add, remove []string) string {
	rm := map[string]bool{}
	for _, r := range remove {
		rm[strings.TrimSpace(r)] = true
	}
	var lines []string
	seen := map[string]bool{}
	for _, l := range strings.Split(custom, "\n") {
		t := strings.TrimSpace(l)
		if t == "" || rm[t] || seen[t] {
			continue
		}
		seen[t] = true
		lines = append(lines, t)
	}
	for _, a := range add {
		t := strings.TrimSpace(a)
		if t != "" && !seen[t] {
			seen[t] = true
			lines = append(lines, t)
		}
	}
	return strings.Join(lines, "\n")
}

func spaceForPath(st *agent.AppState, p string) (*agent.SpaceView, string) {
	p = filepath.Clean(p)
	// longest matching root wins (spaces cannot nest, but be safe)
	type cand struct {
		sp  *agent.SpaceView
		rel string
	}
	var cs []cand
	for i := range st.Spaces {
		sp := &st.Spaces[i]
		if sp.LocalPath == "" {
			continue
		}
		rel, err := filepath.Rel(filepath.Clean(sp.LocalPath), p)
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			cs = append(cs, cand{sp, filepath.ToSlash(rel)})
		}
	}
	if len(cs) == 0 {
		return nil, ""
	}
	sort.Slice(cs, func(i, j int) bool { return len(cs[i].sp.LocalPath) > len(cs[j].sp.LocalPath) })
	return cs[0].sp, cs[0].rel
}

// waitForSync scans, then polls until local and target peers are complete.
func (b *Bridge) waitForSync(ctx context.Context, in WaitIn) (WaitOut, error) {
	st, err := b.state(ctx)
	if err != nil {
		return WaitOut{}, err
	}
	var sp *agent.SpaceView
	if in.Space != "" {
		if sp, err = findSpace(st, in.Space); err != nil {
			return WaitOut{}, err
		}
	} else if in.Path != "" {
		if sp, _ = spaceForPath(st, in.Path); sp == nil {
			return WaitOut{}, fmt.Errorf("%s 不在任何同步空间中", in.Path)
		}
	} else {
		return WaitOut{}, errors.New("请指定 space 或 path")
	}
	if sp.LocalPath == "" {
		return WaitOut{}, fmt.Errorf("「%s」没有在这台电脑上同步", sp.Name)
	}
	timeout := time.Duration(in.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 5 * time.Minute
	}
	if timeout > 30*time.Minute {
		timeout = 30 * time.Minute
	}
	start := time.Now()
	// Pick up local edits immediately (ignored if only read access).
	_ = b.call(ctx, "POST", "/api/spaces/"+sp.ID+"/scan", nil, nil, "")
	scanned := time.Now()
	id := sp.ID
	for {
		st, err := b.state(ctx)
		if err != nil {
			return WaitOut{}, err
		}
		cur, err := findSpace(st, id)
		if err != nil {
			return WaitOut{}, err
		}
		out := WaitOut{Space: cur.Name, LocalState: cur.State, Devices: []MemberOut{}, WaitingFor: []string{},
			ElapsedSeconds: int(time.Since(start).Seconds())}
		localDone := cur.State == "synced"
		if !localDone {
			out.WaitingFor = append(out.WaitingFor, "本机（"+cur.State+"）")
		}
		targets := 0
		for _, m := range members(cur) {
			if m.ThisDevice || m.Status != "joined" {
				continue
			}
			if in.Device != "" && !strings.EqualFold(m.Device, in.Device) {
				continue
			}
			targets++
			out.Devices = append(out.Devices, m)
			switch {
			case !m.Connected:
				out.WaitingFor = append(out.WaitingFor, m.Device+"（未连接）")
			case m.CompletePct < 100:
				out.WaitingFor = append(out.WaitingFor, fmt.Sprintf("%s（%.1f%%）", m.Device, m.CompletePct))
			}
		}
		if in.Device != "" && targets == 0 {
			return out, fmt.Errorf("设备「%s」没有同步这个空间", in.Device)
		}
		if len(out.WaitingFor) == 0 && time.Since(scanned) >= settleDelay {
			out.Synced = true
			switch {
			case targets == 0:
				out.Message = "本机已是最新，但目前没有其它电脑同步这个空间。"
			default:
				out.Message = fmt.Sprintf("已同步：本机和 %d 台电脑都已是最新版本。", targets)
			}
			return out, nil
		}
		if time.Since(start) >= timeout {
			out.Message = "等待超时，仍在等待：" + strings.Join(out.WaitingFor, "、")
			return out, nil
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// Peer completion figures are refreshed every few seconds by the client;
// a "done" observation is only trusted after a full refresh cycle.
var (
	settleDelay  = 7 * time.Second
	pollInterval = 2 * time.Second
)

// Run serves MCP over stdio until the client disconnects.
func Run(ctx context.Context, b *Bridge) error {
	return NewServer(b).Run(ctx, &mcp.StdioTransport{})
}
