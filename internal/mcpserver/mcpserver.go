// Package mcpserver implements `ferrynest mcp`: a Model Context Protocol
// server (stdio) that lets AI agents such as Claude Code query and manage
// FerryNest on this computer. It is a thin, stateless bridge to the running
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
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/control"
)

const instructions = `FerryNest keeps folders ("spaces") in sync across the user's computers, peer to peer.
Use these tools to check sync status, find where a space lives on this computer, wait until
changes have reached other computers (wait_for_sync), recover old file versions and manage spaces.
To read or write file contents, use the local path from list_spaces/locate_path with your normal
file tools: FerryNest syncs whatever is on disk. Tools never delete files. If a tool reports that
FerryNest asks the user to approve the first use and any management action with one click in its window;
if a tool reports the user declined, tell the user instead of retrying. To add a NEW computer to the user's
account, use join_with_link with a link from create_connection_link (run on an already connected computer).
Before risky bulk edits in a space, call create_checkpoint; restore_checkpoint undoes them. FerryNest holds mass
deletions until the user confirms them (deletesHeldForUser); agents cannot release them, so tell the user.
verify_sync checks that the other computers have exactly the same content.`

// Bridge talks to the running FerryNest client.
type Bridge struct {
	Dir     string
	Version string
	// Launch starts the FerryNest app in the background when it is not
	// running (nil disables auto start).
	Launch func() error

	// Token is the optional agent token (--token / FERRYNEST_AGENT_TOKEN)
	// from Settings → AI agents; it identifies this agent to FerryNest.
	Token string

	HTTP *http.Client
	mu   sync.Mutex // guards HTTP (lazy) and info: tool calls and resource pollers run concurrently
	info *control.Info
	id   identityState // the MCP client's name (identity.go)
	subs subs          // resource subscriptions (resources.go)
}

func (b *Bridge) client() *http.Client {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.HTTP == nil {
		// long enough for the user to answer an approval dialog
		b.HTTP = &http.Client{Timeout: 150 * time.Second}
	}
	return b.HTTP
}

var errNotRunning = errors.New("FerryNest is not running on this computer. Ask the user to open the FerryNest app, then retry.")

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
	info, err := try()
	if err == nil {
		b.setInfo(info)
		return info, nil
	}
	if b.Launch == nil {
		return nil, err
	}
	if lerr := b.Launch(); lerr != nil {
		return nil, fmt.Errorf("FerryNest is not running and could not be started automatically: %v", lerr)
	}
	deadline := time.Now().Add(30 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(500 * time.Millisecond):
		}
		if info, err = try(); err == nil {
			b.setInfo(info)
			return info, nil
		}
	}
	return nil, errors.New("Started FerryNest but it was not ready within 30 seconds. Ask the user to open FerryNest.")
}

func (b *Bridge) setInfo(i *control.Info) {
	b.mu.Lock()
	b.info = i
	b.mu.Unlock()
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
		req.Header.Set("X-FerryNest-Action", url.PathEscape(action))
	}
	b.decorate(ctx, req)
	resp, err := b.client().Do(req)
	if err != nil {
		b.setInfo(nil)
		return errNotRunning
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		_ = json.NewDecoder(resp.Body).Decode(&e)
		if e.Error == "" {
			e.Error = fmt.Sprintf("FerryNest returned HTTP %d", resp.StatusCode)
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
		return &s, errors.New("FerryNest on this computer is not connected to a server yet. Use join_with_link with a connection link from another computer of the user (create_connection_link), or ask the user to connect.")
	}
	return &s, nil
}

func names(spaces []agent.SpaceView) string {
	var n []string
	for _, s := range spaces {
		n = append(n, strconv.Quote(s.Name))
	}
	if len(n) == 0 {
		return "(no spaces yet)"
	}
	return strings.Join(n, ", ")
}

// findSpace resolves a space by name, id, folder id or local path.
func findSpace(s *agent.AppState, ref string) (*agent.SpaceView, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return nil, errors.New("specify a space (name, id or local path)")
	}
	for i := range s.Spaces {
		sp := &s.Spaces[i]
		if sp.ID == ref || sp.FolderID == ref || strings.EqualFold(sp.Name, ref) ||
			(sp.LocalPath != "" && filepath.Clean(sp.LocalPath) == filepath.Clean(ref)) {
			return sp, nil
		}
	}
	return nil, fmt.Errorf("no space %q. Existing spaces: %s", ref, names(s.Spaces))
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
		n = append(n, strconv.Quote(d.Name))
	}
	return nil, fmt.Errorf("no computer %q. The user's computers: %s", ref, strings.Join(n, ", "))
}

// act builds the structured action description (rendered in the user's
// language by FerryNest for the activity feed and approval dialogs).
func act(k string, a ...string) string {
	b, _ := json.Marshal(map[string]any{"k": k, "a": a})
	return string(b)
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
	Guarded     bool     `json:"guarded" jsonschema:"FerryNest's agent guard keeps copies of changed files (checkpoints) on this computer"`
	DeletesHeld int      `json:"deletesHeldForUser,omitempty" jsonschema:"deletions held by the delete brake until the user decides in FerryNest; agents cannot release them"`
	// write lease / held incoming changes (tools_fleet.go)
	Fleet *FleetOut `json:"fleet,omitempty"`
}

func summarize(sp *agent.SpaceView) SpaceSummary {
	out := SpaceSummary{Name: sp.Name, ID: sp.ID, State: sp.State, ProgressPct: round1(sp.Progress), LocalPath: sp.LocalPath,
		SizeBytes: sp.GlobalBytes, Files: sp.GlobalFiles, NeedBytes: sp.NeedBytes, Mode: sp.Mode, Errors: len(sp.Errors), SyncedOn: []string{}}
	for _, m := range sp.Members {
		if m.Status == "joined" {
			out.SyncedOn = append(out.SyncedOn, m.Name)
		}
	}
	if g := sp.Guard; g != nil {
		out.Guarded = g.Active
		if g.Held {
			out.DeletesHeld = g.HoldCount
		}
	}
	out.Fleet = fleetOf(sp)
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
	StillSyncing   bool        `json:"stillSyncing,omitempty" jsonschema:"the wait timed out while sync is still going on: call wait_for_sync again"`
	DeletesHeld    int         `json:"deletesHeldForUser,omitempty"`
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
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty" jsonschema:"default 120, max 1800"`
}

type CreateIn struct {
	Path    string   `json:"path" jsonschema:"absolute path of an existing folder on this computer"`
	Name    string   `json:"name,omitempty" jsonschema:"space name shown on other computers (default: folder name)"`
	Devices []string `json:"devices,omitempty" jsonschema:"computer names to sync with (default: all of the user's computers)"`
}

type JoinIn struct {
	Space string `json:"space" jsonschema:"space name or id"`
	Path  string `json:"path,omitempty" jsonschema:"where to put it on this computer (default: the FerryNest folder)"`
}

type IgnoreIn struct {
	Space     string   `json:"space" jsonschema:"space name, id or local path"`
	Add       []string `json:"add,omitempty" jsonschema:"ignore patterns to add, e.g. *.log or /data"`
	Remove    []string `json:"remove,omitempty" jsonschema:"custom ignore patterns to remove"`
	Templates []string `json:"templates,omitempty" jsonschema:"replace built-in templates: node, python, rust, go, jvm, apple, dotnet, design, git, agent-local, secrets, ml-weights"`
}

type RestoreIn struct {
	Space       string `json:"space" jsonschema:"space name, id or local path"`
	Path        string `json:"path" jsonschema:"file path relative to the space, as shown by list_versions"`
	VersionTime string `json:"versionTime,omitempty" jsonschema:"versionTime from list_versions (default: the most recent version)"`
	Generation  string `json:"generation,omitempty" jsonschema:"for versions with source=guard: their generation from list_versions"`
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

type JoinLinkIn struct {
	Link string `json:"link" jsonschema:"connection link, e.g. https://sync.example.com/j/ABCD2345"`
}

type JoinLinkOut struct {
	Connected        bool   `json:"connected"`
	AlreadyConnected bool   `json:"alreadyConnected"`
	HubName          string `json:"hubName"`
	Account          string `json:"account"`
	AgentAccess      string `json:"agentAccess" jsonschema:"off, read or manage"`
	Message          string `json:"message"`
}

type LegacyOut struct {
	Found     bool             `json:"found"`
	ConfigDir string           `json:"configDir,omitempty"`
	Running   bool             `json:"running"`
	Pending   int              `json:"pending"`
	Folders   []map[string]any `json:"folders"`
}

type MigrateIn struct {
	IDs []string `json:"ids" jsonschema:"Syncthing folder ids to migrate"`
}

type MigrateOut struct {
	Results []map[string]any `json:"results"`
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
	s := mcp.NewServer(&mcp.Implementation{Name: "ferrynest", Title: "FerryNest", Version: b.Version},
		b.serverOptions())
	b.extend(s) // identity, resources, prompts, changes_since (extend.go)

	// ---------------- read ----------------
	mcp.AddTool(s, &mcp.Tool{Name: "sync_status", Annotations: ro("Sync status"),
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

	mcp.AddTool(s, &mcp.Tool{Name: "list_spaces", Annotations: ro("List spaces"),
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

	mcp.AddTool(s, &mcp.Tool{Name: "get_space", Annotations: ro("Space details"),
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

	mcp.AddTool(s, &mcp.Tool{Name: "list_devices", Annotations: ro("List computers"),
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

	mcp.AddTool(s, &mcp.Tool{Name: "recent_activity", Annotations: ro("Recent activity"),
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

	mcp.AddTool(s, &mcp.Tool{Name: "list_versions", Annotations: ro("File history"),
		Description: "Older versions of files in a space, newest first: source=syncthing were replaced or deleted by another computer's change (kept for the space's history period); source=guard were kept on this computer by the agent guard before a local change or deletion. Use restore_version to bring one back."},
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

	mcp.AddTool(s, &mcp.Tool{Name: "list_conflicts", Annotations: ro("Conflicts"),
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

	mcp.AddTool(s, &mcp.Tool{Name: "locate_path", Annotations: ro("Locate path"),
		Description: "Tell whether a local file or folder is inside a synced space, which one, and how far the other computers are."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in LocateIn) (*mcp.CallToolResult, LocateOut, error) {
			st, err := b.state(ctx)
			if err != nil {
				return nil, LocateOut{}, err
			}
			sp, rel := spaceForPath(st, in.Path)
			if sp == nil {
				return nil, LocateOut{InSpace: false, Hint: "This path is not inside any synced space. Use create_space on its folder to start syncing it."}, nil
			}
			var others []MemberOut
			for _, m := range members(sp) {
				if !m.ThisDevice {
					others = append(others, m)
				}
			}
			return nil, LocateOut{InSpace: true, Space: sp.Name, RelativePath: rel, SpaceState: sp.State, OtherDevices: others}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "wait_for_sync", Annotations: ro("Wait for sync"),
		Description: "Make FerryNest pick up local changes now, then wait until this computer and the other computers (or one given computer) have the latest version of the space. Use after writing files that must reach another machine. Waits up to 2 minutes by default; if it returns synced=false with stillSyncing=true, call it again. Sends progress notifications when the request has a progress token."},
		func(ctx context.Context, req *mcp.CallToolRequest, in WaitIn) (*mcp.CallToolResult, WaitOut, error) {
			out, err := b.waitForSync(ctx, in, progressReporter(ctx, req))
			return nil, out, err
		})

	// ---------------- pairing ----------------
	mcp.AddTool(s, &mcp.Tool{Name: "join_with_link", Annotations: rw("Add this computer", false, true),
		Description: "Add THIS computer to the user's FerryNest account using a connection link (https://<server>/j/<code>, from create_connection_link on another computer or the server web page). FerryNest shows the server and account to the user, who approves with one click; existing spaces then sync automatically. Waits up to 2 minutes for the answer."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in JoinLinkIn) (*mcp.CallToolResult, JoinLinkOut, error) {
			var out JoinLinkOut
			if err := b.call(ctx, "POST", "/api/agent/join", map[string]string{"link": in.Link}, &out, ""); err != nil {
				return nil, JoinLinkOut{}, err
			}
			return nil, out, nil
		})

	// ---------------- migration from stand-alone Syncthing ----------------
	mcp.AddTool(s, &mcp.Tool{Name: "syncthing_folders", Annotations: ro("Syncthing folders"),
		Description: "List folders of a stand-alone Syncthing installation on this computer that can be migrated into FerryNest in place (no re-download). Shows which are already migrated and which belong to a space that another computer already migrated."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ None) (*mcp.CallToolResult, LegacyOut, error) {
			var out LegacyOut
			if err := b.call(ctx, "GET", "/api/legacy", nil, &out, ""); err != nil {
				return nil, LegacyOut{}, err
			}
			if out.Folders == nil {
				out.Folders = []map[string]any{}
			}
			return nil, out, nil
		})
	mcp.AddTool(s, &mcp.Tool{Name: "migrate_from_syncthing", Annotations: rw("Migrate from Syncthing", false, false),
		Description: "Turn Syncthing folders (ids from syncthing_folders) into FerryNest spaces in place. Pauses them in the old Syncthing so two programs never work on the same files. Files stay where they are."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in MigrateIn) (*mcp.CallToolResult, MigrateOut, error) {
			var res []map[string]any
			if err := b.call(ctx, "POST", "/api/legacy/migrate", map[string]any{"ids": in.IDs, "pauseOld": true}, &res, act("migrate", strings.Join(in.IDs, ", "))); err != nil {
				return nil, MigrateOut{}, err
			}
			if res == nil {
				res = []map[string]any{}
			}
			return nil, MigrateOut{Results: res}, nil
		})

	// ---------------- manage ----------------
	mcp.AddTool(s, &mcp.Tool{Name: "create_space", Annotations: rw("Create space", false, false),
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
			if err := b.call(ctx, "POST", "/api/spaces", body, &created, act("create_space", name, ins.Path)); err != nil {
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

	b.spaceAction(s, "join_space", "Sync here", "Start syncing an existing space (created on another computer) on this computer.", false, false,
		func(ctx context.Context, sp *agent.SpaceView, in JoinIn) (string, any, string, error) {
			return "POST", map[string]string{"path": in.Path}, act("join_space", sp.Name), nil
		}, "/join")
	b.spaceAction(s, "leave_space", "Stop syncing here", "Stop syncing a space on this computer. Local files are kept; other computers are not affected.", true, true,
		func(ctx context.Context, sp *agent.SpaceView, in SpaceIn) (string, any, string, error) {
			return "POST", nil, act("leave_space", sp.Name), nil
		}, "/leave")
	b.spaceAction(s, "pause_space", "Pause", "Pause syncing a space on this computer.", false, true,
		func(ctx context.Context, sp *agent.SpaceView, in SpaceIn) (string, any, string, error) {
			return "PATCH", map[string]bool{"paused": true}, act("pause_space", sp.Name), nil
		}, "")
	b.spaceAction(s, "resume_space", "Resume", "Resume syncing a paused space.", false, true,
		func(ctx context.Context, sp *agent.SpaceView, in SpaceIn) (string, any, string, error) {
			return "PATCH", map[string]bool{"paused": false}, act("resume_space", sp.Name), nil
		}, "")
	b.spaceAction(s, "rescan", "Rescan", "Check a space for local changes right now instead of waiting for the file watcher.", false, true,
		func(ctx context.Context, sp *agent.SpaceView, in SpaceIn) (string, any, string, error) {
			return "POST", nil, "", nil
		}, "/scan")
	b.spaceAction(s, "invite_device", "Invite computer", "Also sync a space to another of the user's computers (it starts automatically there).", false, true,
		func(ctx context.Context, sp *agent.SpaceView, in InviteIn) (string, any, string, error) {
			return "PUT", nil, act("invite_device", sp.Name, in.Device), nil
		}, "/members/{device}")

	mcp.AddTool(s, &mcp.Tool{Name: "update_ignore", Annotations: rw("Update ignore rules", false, false),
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
			if err := b.call(ctx, "PATCH", "/api/spaces/"+sp.ID, body, nil, act("update_ignore", sp.Name)); err != nil {
				return nil, SpaceDetail{}, err
			}
			return nil, SpaceDetail{SpaceSummary: summarize(sp), IgnoreTemplates: tpl, IgnoreCustom: custom, HistoryDays: sp.VersioningDays,
				Members: members(sp), FailedFiles: []FailedFile{}}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "restore_version", Annotations: rw("Restore version", true, false),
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
			vt, gen := in.VersionTime, in.Generation
			if vt == "" && gen == "" {
				var files []agent.VersionedFile
				if err := b.call(ctx, "GET", "/api/spaces/"+sp.ID+"/versions", nil, &files, ""); err != nil {
					return nil, OKOut{}, err
				}
				for _, f := range files {
					if f.Path == in.Path && len(f.Versions) > 0 {
						vt, gen = f.Versions[0].VersionTime.Format(time.RFC3339Nano), f.Versions[0].Generation
					}
				}
				if vt == "" {
					return nil, OKOut{}, fmt.Errorf("no history for %s in space %q; check list_versions", in.Path, sp.Name)
				}
			}
			if gen != "" {
				if err := b.call(ctx, "POST", "/api/spaces/"+sp.ID+"/restore", map[string]any{"path": in.Path, "generation": gen},
					nil, act("restore_version", sp.Name, in.Path+" ("+gen+")")); err != nil {
					return nil, OKOut{}, err
				}
				return nil, OKOut{OK: true, Message: "Restored; the file will sync to the other computers."}, nil
			}
			t, err := time.Parse(time.RFC3339Nano, vt)
			if err != nil {
				return nil, OKOut{}, fmt.Errorf("invalid versionTime: %v", err)
			}
			if err := b.call(ctx, "POST", "/api/spaces/"+sp.ID+"/restore", map[string]any{"path": in.Path, "versionTime": t},
				nil, act("restore_version", sp.Name, in.Path+" ("+t.Local().Format("2006-01-02 15:04")+")")); err != nil {
				return nil, OKOut{}, err
			}
			return nil, OKOut{OK: true, Message: "Restored; the file will sync to the other computers."}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "resolve_conflict", Annotations: rw("Resolve conflict", true, false),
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
				nil, act("resolve_conflict", sp.Name, in.Path+" ("+in.Keep+")")); err != nil {
				return nil, OKOut{}, err
			}
			return nil, OKOut{OK: true, Message: "Conflict resolved."}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "create_connection_link", Annotations: rw("Create connection link", false, false),
		Description: "Create a link that adds another computer to the user's account (valid 7 days). The user opens it on the new computer, installs FerryNest and clicks Connect."},
		func(ctx context.Context, _ *mcp.CallToolRequest, _ None) (*mcp.CallToolResult, LinkOut, error) {
			var r map[string]any
			if err := b.call(ctx, "POST", "/api/link", map[string]any{}, &r, act("create_link")); err != nil {
				return nil, LinkOut{}, err
			}
			return nil, LinkOut{URL: fmt.Sprint(r["url"]), ExpiresAt: fmt.Sprint(r["expiresAt"])}, nil
		})

	b.registerGuardTools(s) // checkpoints and verify_sync (tools_guard.go)
	registerFleetTools(s, b)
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
					return nil, OKOut{}, errors.New("that is this computer; use join_space")
				}
				path = "/api/spaces/" + sp.ID + strings.Replace(suffix, "{device}", d.ID, 1)
			}
			if err := b.call(ctx, method, path, body, nil, action); err != nil {
				return nil, OKOut{}, err
			}
			return nil, OKOut{OK: true, Message: "Done: " + name + " " + sp.Name}, nil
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
// report (may be nil) receives progress (0–100) after every poll.
func (b *Bridge) waitForSync(ctx context.Context, in WaitIn, report func(pct float64, msg string)) (WaitOut, error) {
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
			return WaitOut{}, fmt.Errorf("%s is not inside any synced space", in.Path)
		}
	} else {
		return WaitOut{}, errors.New("specify space or path")
	}
	if sp.LocalPath == "" {
		return WaitOut{}, fmt.Errorf("space %q is not synced on this computer (use join_space)", sp.Name)
	}
	timeout := time.Duration(in.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = defaultWait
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
			out.WaitingFor = append(out.WaitingFor, "this computer ("+cur.State+")")
		}
		if g := cur.Guard; g != nil && g.Held {
			// only the user can release them: report instead of waiting
			out.DeletesHeld = g.HoldCount
			out.WaitingFor = append(out.WaitingFor, fmt.Sprintf("the user (%d deletions held by the delete brake)", g.HoldCount))
			out.Message = fmt.Sprintf("%d deletions in this space are held by FerryNest's delete brake and will not sync until the user chooses in the FerryNest window to sync or restore them. Agents cannot release them: tell the user.", g.HoldCount)
			return out, nil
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
				out.WaitingFor = append(out.WaitingFor, m.Device+" (not connected)")
			case m.CompletePct < 100:
				out.WaitingFor = append(out.WaitingFor, fmt.Sprintf("%s (%.1f%%)", m.Device, m.CompletePct))
			}
		}
		if in.Device != "" && targets == 0 {
			return out, fmt.Errorf("computer %q does not sync this space", in.Device)
		}
		if report != nil {
			report(waitProgress(cur, out.Devices), waitMessage(out))
		}
		if len(out.WaitingFor) == 0 && time.Since(scanned) >= settleDelay {
			out.Synced = true
			switch {
			case targets == 0:
				out.Message = "This computer is up to date, but no other computer syncs this space yet."
			default:
				out.Message = fmt.Sprintf("Synced: this computer and %d other computer(s) have the latest version.", targets)
			}
			return out, nil
		}
		if time.Since(start) >= timeout {
			out.StillSyncing = true
			if len(out.WaitingFor) == 0 {
				out.WaitingFor = []string{"a final check"}
			}
			out.Message = fmt.Sprintf("Still syncing after %ds, waiting for: %s. This is not an error: call wait_for_sync again to keep waiting.",
				out.ElapsedSeconds, strings.Join(out.WaitingFor, ", "))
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
	defaultWait  = 2 * time.Minute
)

// Run serves MCP over stdio until the client disconnects.
func Run(ctx context.Context, b *Bridge) error {
	defer b.stopSubscriptions()
	return NewServer(b).Run(ctx, &mcp.StdioTransport{})
}
