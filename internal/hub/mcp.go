package hub

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Remote MCP endpoint (/mcp): account-level metadata for cloud agents. The
// hub never sees file names, contents or local paths, so no tool returns
// them. No tool deletes spaces or removes computers.

const hubInstructions = `FerryNest keeps folders ("spaces") in sync across the user's computers, peer to peer.
This is the user's self-hosted FerryNest Hub. It knows the user's computers, their spaces and per-computer
sync progress reported by heartbeats, but never file names, file contents or local paths.
Use list_devices / list_spaces to look things up and space_progress to check whether a space has reached
every computer. Management tools (invite_device_to_space, create_connection_link, create_invite) need a
token with the "manage" scope; if a tool says the token is read-only, tell the user instead of retrying.`

func (s *Server) mcpHandler() http.Handler {
	srv := s.newMCPServer()
	h := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, &mcp.StreamableHTTPOptions{
		// The hub is usually behind a reverse proxy on localhost; every
		// request needs a bearer token, so DNS rebinding gains nothing.
		DisableLocalhostProtection: true,
		SessionTimeout:             30 * time.Minute,
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := s.baseURL(r)
		verify := func(ctx context.Context, tok string, _ *http.Request) (*auth.TokenInfo, error) {
			id := s.verifyAgentToken(tok)
			if id == nil {
				return nil, auth.ErrInvalidToken
			}
			return &auth.TokenInfo{Scopes: scopeList(id.Scope), Expiration: id.Expires, UserID: id.UserID,
				Extra: map[string]any{"id": id, "base": base}}, nil
		}
		auth.RequireBearerToken(verify, &auth.RequireBearerTokenOptions{
			ResourceMetadataURL:    base + "/.well-known/oauth-protected-resource/mcp",
			AllowMissingExpiration: true, // PATs may never expire
		})(h).ServeHTTP(w, r)
	})
}

func callerOf(req *mcp.CallToolRequest) (*agentIdentity, string, error) {
	if req == nil || req.Extra == nil || req.Extra.TokenInfo == nil {
		return nil, "", errors.New("not authenticated")
	}
	id, _ := req.Extra.TokenInfo.Extra["id"].(*agentIdentity)
	base, _ := req.Extra.TokenInfo.Extra["base"].(string)
	if id == nil {
		return nil, "", errors.New("not authenticated")
	}
	return id, base, nil
}

// ---- tool types ----

type mcpNone struct{}

type HubDeviceOut struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	Platform      string `json:"platform,omitempty"`
	ClientVersion string `json:"clientVersion,omitempty"`
	Online        bool   `json:"online"`
	LastSeen      string `json:"lastSeen,omitempty" jsonschema:"last heartbeat (RFC 3339)"`
	Pending       bool   `json:"pending,omitempty" jsonschema:"waiting for admin approval: no sync yet"`
	UploadBps     int64  `json:"uploadBps"`
	DownloadBps   int64  `json:"downloadBps"`
	Spaces        int    `json:"spaces" jsonschema:"number of spaces this computer syncs"`
}

type HubDevicesOut struct {
	Devices []HubDeviceOut `json:"devices"`
}

type HubDeviceIn struct {
	Device string `json:"device" jsonschema:"computer name or id"`
}

type HubDeviceSpace struct {
	Space       string  `json:"space"`
	State       string  `json:"state" jsonschema:"idle, syncing, scanning, error, paused…"`
	Completion  float64 `json:"completion" jsonschema:"percent, 100 = in sync"`
	NeedBytes   int64   `json:"needBytes" jsonschema:"bytes this computer still has to download"`
	GlobalBytes int64   `json:"globalBytes"`
	Errors      int     `json:"errors" jsonschema:"number of files that failed to sync"`
}

type HubDeviceStatusOut struct {
	Device         HubDeviceOut     `json:"device"`
	ConnectedPeers int              `json:"connectedPeers" jsonschema:"other computers it is connected to"`
	Spaces         []HubDeviceSpace `json:"spaces"`
}

type HubMemberOut struct {
	Device string `json:"device"`
	Status string `json:"status" jsonschema:"joined or invited (not yet accepted on that computer)"`
	Mode   string `json:"mode" jsonschema:"sendreceive, sendonly or receiveonly"`
}

type HubSpaceOut struct {
	ID          string         `json:"id"`
	Name        string         `json:"name"`
	HistoryDays int            `json:"historyDays"`
	Members     []HubMemberOut `json:"members"`
}

type HubSpacesOut struct {
	Spaces []HubSpaceOut `json:"spaces"`
}

type HubSpaceIn struct {
	Space string `json:"space" jsonschema:"space name or id"`
}

type HubProgressRow struct {
	Device     string  `json:"device"`
	Status     string  `json:"status" jsonschema:"joined or invited"`
	Online     bool    `json:"online"`
	State      string  `json:"state,omitempty"`
	Completion float64 `json:"completion" jsonschema:"percent from the last heartbeat"`
	NeedBytes  int64   `json:"needBytes"`
	Errors     int     `json:"errors"`
	LastSeen   string  `json:"lastSeen,omitempty"`
	Reported   bool    `json:"reported" jsonschema:"false if this computer has not reported this space yet"`
}

type HubProgressOut struct {
	Space     string           `json:"space"`
	AllInSync bool             `json:"allInSync" jsonschema:"every joined computer reported 100% and nothing left to download"`
	Devices   []HubProgressRow `json:"devices"`
}

type HubInviteDeviceIn struct {
	Space  string `json:"space" jsonschema:"space name or id"`
	Device string `json:"device" jsonschema:"computer name or id"`
	Mode   string `json:"mode,omitempty" jsonschema:"sendreceive (default), sendonly or receiveonly"`
}

type HubOKOut struct {
	OK      bool   `json:"ok"`
	Message string `json:"message"`
}

type HubLinkOut struct {
	URL       string `json:"url"`
	ExpiresAt string `json:"expiresAt"`
}

type HubInviteIn struct {
	Note string `json:"note,omitempty" jsonschema:"optional note shown to the admin, e.g. who it is for"`
}

func roTool(title string) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, ReadOnlyHint: true, IdempotentHint: true}
}

func rwTool(title string, destructive, idempotent bool) *mcp.ToolAnnotations {
	return &mcp.ToolAnnotations{Title: title, DestructiveHint: &destructive, IdempotentHint: idempotent}
}

// ---- helpers (caller holds the store lock) ----

func hubDeviceOut(d *data, dv *Device) HubDeviceOut {
	o := HubDeviceOut{ID: dv.ID, Name: dv.Name, Platform: dv.Platform, ClientVersion: dv.ClientVersion,
		Online: time.Since(dv.LastSeen) < onlineWindow, Pending: dv.Pending,
		UploadBps: dv.Status.UpRate, DownloadBps: dv.Status.DownRate}
	if !dv.LastSeen.IsZero() {
		o.LastSeen = dv.LastSeen.UTC().Format(time.RFC3339)
	}
	for _, sp := range d.Spaces {
		if m := sp.member(dv.ID); sp.UserID == dv.UserID && m != nil && m.Status == MemberJoined {
			o.Spaces++
		}
	}
	return o
}

func findUserDevice(d *data, userID, ref string) (*Device, error) {
	ref = strings.TrimSpace(ref)
	var names []string
	for _, dv := range d.Devices {
		if dv.UserID != userID {
			continue
		}
		if dv.ID == ref || dv.DeviceID == ref || strings.EqualFold(dv.Name, ref) {
			return dv, nil
		}
		names = append(names, strconv.Quote(dv.Name))
	}
	return nil, fmt.Errorf("no computer %q. The user's computers: %s", ref, strings.Join(names, ", "))
}

func findUserSpace(d *data, userID, ref string) (*Space, error) {
	ref = strings.TrimSpace(ref)
	var names []string
	for _, sp := range d.Spaces {
		if sp.UserID != userID {
			continue
		}
		if sp.ID == ref || sp.FolderID == ref || strings.EqualFold(sp.Name, ref) {
			return sp, nil
		}
		names = append(names, strconv.Quote(sp.Name))
	}
	if len(names) == 0 {
		return nil, fmt.Errorf("no space %q: the user has no spaces yet", ref)
	}
	return nil, fmt.Errorf("no space %q. Existing spaces: %s", ref, strings.Join(names, ", "))
}

// manageTool wraps a management tool: scope check, rate limit and audit.
func manageTool[In, Out any](s *Server, name string, adminOnly bool,
	run func(id *agentIdentity, base string, in In) (Out, string, error)) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var zero Out
		id, base, err := callerOf(req)
		if err != nil {
			return nil, zero, err
		}
		if id.Scope != ScopeManage {
			return nil, zero, errors.New("this token is read-only (scope \"read\"). Ask the user to create a token with the \"manage\" scope in the hub web page (Account → Access tokens) or to reconnect with manage access")
		}
		if adminOnly {
			isAdmin := false
			s.Store.Read(func(d *data) {
				if u := d.user(id.UserID); u != nil {
					isAdmin = u.IsAdmin
				}
			})
			if !isAdmin {
				return nil, zero, errors.New("only a hub administrator can do this")
			}
		}
		if !s.ext.allowManageCall(id.RateKey) {
			return nil, zero, errors.New("rate limit: at most 30 management calls per minute per token. Wait a minute before retrying")
		}
		out, detail, err := run(id, base, in)
		e := &AuditEntry{Time: nowFunc(), UserID: id.UserID, Actor: id.Actor, Via: id.Via, Tool: name, Detail: detail}
		if err != nil {
			e.Error = err.Error()
		}
		_ = s.Store.Write(func(d *data) ([]string, error) {
			d.addAudit(e)
			return nil, nil
		})
		return nil, out, err
	}
}

// readTool wraps a read-only tool with the caller lookup.
func readTool[In, Out any](run func(id *agentIdentity, in In) (Out, error)) mcp.ToolHandlerFor[In, Out] {
	return func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, Out, error) {
		var zero Out
		id, _, err := callerOf(req)
		if err != nil {
			return nil, zero, err
		}
		out, err := run(id, in)
		return nil, out, err
	}
}

func (s *Server) newMCPServer() *mcp.Server {
	m := mcp.NewServer(&mcp.Implementation{Name: "ferrynest-hub", Title: "FerryNest Hub", Version: Version},
		&mcp.ServerOptions{Instructions: hubInstructions})

	mcp.AddTool(m, &mcp.Tool{Name: "list_devices", Annotations: roTool("List computers"),
		Description: "The user's computers registered on the hub: online status (from heartbeats), platform, client version, current transfer rates and how many spaces each one syncs."},
		readTool(func(id *agentIdentity, _ mcpNone) (HubDevicesOut, error) {
			out := HubDevicesOut{Devices: []HubDeviceOut{}}
			s.Store.Read(func(d *data) {
				for _, dv := range d.Devices {
					if dv.UserID == id.UserID {
						out.Devices = append(out.Devices, hubDeviceOut(d, dv))
					}
				}
			})
			return out, nil
		}))

	mcp.AddTool(m, &mcp.Tool{Name: "device_status", Annotations: roTool("Computer status"),
		Description: "Status of one computer from its last heartbeat: online, transfer rates, connected peers and per-space sync state and completion."},
		readTool(func(id *agentIdentity, in HubDeviceIn) (HubDeviceStatusOut, error) {
			var out HubDeviceStatusOut
			var err error
			s.Store.Read(func(d *data) {
				var dv *Device
				if dv, err = findUserDevice(d, id.UserID, in.Device); err != nil {
					return
				}
				out = HubDeviceStatusOut{Device: hubDeviceOut(d, dv), Spaces: []HubDeviceSpace{}}
				for _, c := range dv.Status.Connections {
					if c != "" {
						out.ConnectedPeers++
					}
				}
				for _, sp := range d.Spaces {
					if sp.UserID != id.UserID {
						continue
					}
					if st, ok := dv.Status.Spaces[sp.FolderID]; ok {
						out.Spaces = append(out.Spaces, HubDeviceSpace{Space: sp.Name, State: st.State, Completion: st.Completion,
							NeedBytes: st.NeedBytes, GlobalBytes: st.GlobalBytes, Errors: st.Errors})
					}
				}
			})
			return out, err
		}))

	mcp.AddTool(m, &mcp.Tool{Name: "list_spaces", Annotations: roTool("List spaces"),
		Description: "The user's spaces (synced folders) and which computers sync each one. The hub does not know local paths or file names."},
		readTool(func(id *agentIdentity, _ mcpNone) (HubSpacesOut, error) {
			out := HubSpacesOut{Spaces: []HubSpaceOut{}}
			s.Store.Read(func(d *data) {
				for _, sp := range d.Spaces {
					if sp.UserID != id.UserID {
						continue
					}
					o := HubSpaceOut{ID: sp.ID, Name: sp.Name, HistoryDays: sp.VersioningDays, Members: []HubMemberOut{}}
					for _, mb := range sp.Members {
						if dv := d.device(mb.DeviceID); dv != nil {
							o.Members = append(o.Members, HubMemberOut{Device: dv.Name, Status: mb.Status, Mode: mb.Mode})
						}
					}
					out.Spaces = append(out.Spaces, o)
				}
			})
			sort.Slice(out.Spaces, func(i, j int) bool { return out.Spaces[i].Name < out.Spaces[j].Name })
			return out, nil
		}))

	mcp.AddTool(m, &mcp.Tool{Name: "space_progress", Annotations: roTool("Space progress"),
		Description: "Per-computer completion of one space from the computers' heartbeats, and whether every joined computer is in sync. Use it to check that changes reached all computers."},
		readTool(func(id *agentIdentity, in HubSpaceIn) (HubProgressOut, error) {
			var out HubProgressOut
			var err error
			s.Store.Read(func(d *data) {
				var sp *Space
				if sp, err = findUserSpace(d, id.UserID, in.Space); err != nil {
					return
				}
				out = HubProgressOut{Space: sp.Name, AllInSync: true, Devices: []HubProgressRow{}}
				joined := 0
				for _, mb := range sp.Members {
					dv := d.device(mb.DeviceID)
					if dv == nil {
						continue
					}
					row := HubProgressRow{Device: dv.Name, Status: mb.Status, Online: time.Since(dv.LastSeen) < onlineWindow}
					if !dv.LastSeen.IsZero() {
						row.LastSeen = dv.LastSeen.UTC().Format(time.RFC3339)
					}
					if st, ok := dv.Status.Spaces[sp.FolderID]; ok {
						row.Reported, row.State, row.Completion, row.NeedBytes, row.Errors = true, st.State, st.Completion, st.NeedBytes, st.Errors
					}
					if mb.Status == MemberJoined {
						joined++
						if !row.Reported || row.Completion < 100 || row.NeedBytes > 0 {
							out.AllInSync = false
						}
					}
					out.Devices = append(out.Devices, row)
				}
				if joined == 0 {
					out.AllInSync = false
				}
			})
			return out, err
		}))

	mcp.AddTool(m, &mcp.Tool{Name: "invite_device_to_space", Annotations: rwTool("Invite computer to space", false, true),
		Description: "Offer a space to another of the user's computers. That computer starts syncing it automatically if its owner enabled auto-join, otherwise it shows an invitation. Needs the manage scope."},
		manageTool(s, "invite_device_to_space", false, func(id *agentIdentity, _ string, in HubInviteDeviceIn) (HubOKOut, string, error) {
			var out HubOKOut
			detail := in.Space + " → " + in.Device
			err := s.Store.Write(func(d *data) ([]string, error) {
				sp, err := findUserSpace(d, id.UserID, in.Space)
				if err != nil {
					return nil, err
				}
				dv, err := findUserDevice(d, id.UserID, in.Device)
				if err != nil {
					return nil, err
				}
				detail = sp.Name + " → " + dv.Name
				if dv.Pending {
					return nil, fmt.Errorf("computer %q is waiting for admin approval and cannot sync yet", dv.Name)
				}
				if mb := sp.member(dv.ID); mb != nil {
					if mb.Status == MemberJoined {
						out = HubOKOut{OK: true, Message: fmt.Sprintf("%q already syncs %q.", dv.Name, sp.Name)}
						return nil, nil
					}
					if in.Mode != "" {
						mb.Mode = validMode(in.Mode)
					}
					mb.UpdatedAt = time.Now()
				} else {
					sp.Members = append(sp.Members, &Member{DeviceID: dv.ID, Status: MemberInvited, Mode: validMode(in.Mode), UpdatedAt: time.Now()})
				}
				sp.UpdatedAt = time.Now()
				out = HubOKOut{OK: true, Message: fmt.Sprintf("Invited %q to %q. Use space_progress to follow it.", dv.Name, sp.Name)}
				return []string{id.UserID}, nil
			})
			return out, detail, err
		}))

	mcp.AddTool(m, &mcp.Tool{Name: "create_connection_link", Annotations: rwTool("Create connection link", false, false),
		Description: "Create a link that adds a new computer to the user's account (valid 7 days, up to 20 computers). The user opens it on the new computer, installs FerryNest and clicks Connect. Needs the manage scope."},
		manageTool(s, "create_connection_link", false, func(id *agentIdentity, base string, _ mcpNone) (HubLinkOut, string, error) {
			jc := &JoinCode{Code: RandomCode(8), UserID: id.UserID, MaxUses: 20,
				ExpiresAt: time.Now().Add(7 * 24 * time.Hour), CreatedAt: time.Now()}
			err := s.Store.Write(func(d *data) ([]string, error) {
				d.JoinCodes = append(d.JoinCodes, jc)
				return nil, nil
			})
			return HubLinkOut{URL: base + "/j/" + jc.Code + s.linkSuffix(), ExpiresAt: jc.ExpiresAt.UTC().Format(time.RFC3339)}, "", err
		}))

	mcp.AddTool(m, &mcp.Tool{Name: "create_invite", Annotations: rwTool("Create user invitation", false, false),
		Description: "Create a link that lets a new person create an account on this hub (valid 7 days, one use). Only for hub administrators. Needs the manage scope."},
		manageTool(s, "create_invite", true, func(id *agentIdentity, base string, in HubInviteIn) (HubLinkOut, string, error) {
			note := strings.TrimSpace(in.Note)
			if len([]rune(note)) > 80 {
				note = string([]rune(note)[:80])
			}
			inv := &Invite{Code: RandomCode(8), CreatedBy: id.UserID, Note: note,
				ExpiresAt: time.Now().Add(7 * 24 * time.Hour), CreatedAt: time.Now()}
			err := s.Store.Write(func(d *data) ([]string, error) {
				d.Invites = append(d.Invites, inv)
				return nil, nil
			})
			return HubLinkOut{URL: base + "/i/" + inv.Code + s.linkSuffix(), ExpiresAt: inv.ExpiresAt.UTC().Format(time.RFC3339)}, note, err
		}))

	return m
}
