package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Bizenits/FerryNest/internal/agent"
)

// Resources: ferrynest://status and ferrynest://spaces/{id}, JSON summaries
// an agent can read or subscribe to. While a client is subscribed, the
// bridge polls FerryNest every subscribePoll and sends
// notifications/resources/updated when something an agent cares about
// changes: the number of conflicts, paused/held state, a space reaching
// 100%, failed files, or new changes arriving from other computers. Plain
// progress ticks (41% → 42%) do not notify.

const (
	statusURI   = "ferrynest://status"
	spacePrefix = "ferrynest://spaces/"
)

var subscribePoll = 2 * time.Second

// SpaceState is the resource body of ferrynest://spaces/{id}.
type SpaceState struct {
	SpaceDetail
	Paused        bool             `json:"paused"`
	Conflicts     int              `json:"conflicts"`
	RemoteChanges []agent.Activity `json:"recentRemoteChanges" jsonschema:"latest files received from other computers, newest first"`
}

// StatusState is the resource body of ferrynest://status.
type StatusState struct {
	State     string           `json:"state"`
	Summary   string           `json:"summary"`
	Spaces    []SpaceStatusRow `json:"spaces"`
	Conflicts int              `json:"conflicts"`
}

type SpaceStatusRow struct {
	SpaceSummary
	Paused    bool `json:"paused"`
	Conflicts int  `json:"conflicts"`
}

// subs tracks active subscriptions: one poller per URI. The bridge serves
// one client (stdio), so subscribing twice to a URI is the same as once.
type subs struct {
	mu  sync.Mutex
	srv *mcp.Server
	w   map[string]context.CancelFunc
}

// serverOptions are the MCP server options (resource subscriptions need
// handlers there).
func (b *Bridge) serverOptions() *mcp.ServerOptions {
	return &mcp.ServerOptions{Instructions: instructions + agentInstructions,
		SubscribeHandler: func(ctx context.Context, req *mcp.SubscribeRequest) error {
			return b.subscribe(req.Params.URI)
		},
		UnsubscribeHandler: func(ctx context.Context, req *mcp.UnsubscribeRequest) error {
			b.unsubscribe(req.Params.URI)
			return nil
		},
	}
}

func (b *Bridge) addResources(s *mcp.Server) {
	b.subs.mu.Lock()
	b.subs.srv = s
	b.subs.mu.Unlock()
	s.AddResource(&mcp.Resource{URI: statusURI, Name: "status", Title: "FerryNest sync status", MIMEType: "application/json",
		Description: "Overall sync state and every space with progress, paused state and conflicts. Subscribe to be told when a space finishes syncing, gets a conflict, is paused, or receives changes from another computer."},
		func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			v, err := b.statusResource(ctx)
			return jsonResource(req.Params.URI, v, err)
		})
	s.AddResourceTemplate(&mcp.ResourceTemplate{URITemplate: spacePrefix + "{id}", Name: "space", Title: "FerryNest space", MIMEType: "application/json",
		Description: "One space (id, name or folder id): local path, progress per computer, conflicts, failed files and the latest changes received from other computers. Subscribable."},
		func(ctx context.Context, req *mcp.ReadResourceRequest) (*mcp.ReadResourceResult, error) {
			id, err := spaceRef(req.Params.URI)
			if err != nil {
				return nil, err
			}
			v, err := b.spaceResource(ctx, id)
			if err != nil && strings.HasPrefix(err.Error(), "no space") {
				return nil, mcp.ResourceNotFoundError(req.Params.URI)
			}
			return jsonResource(req.Params.URI, v, err)
		})
}

func spaceRef(uri string) (string, error) {
	if !strings.HasPrefix(uri, spacePrefix) {
		return "", mcp.ResourceNotFoundError(uri)
	}
	id, err := url.PathUnescape(strings.TrimPrefix(uri, spacePrefix))
	if err != nil || id == "" || strings.Contains(id, "/") {
		return "", mcp.ResourceNotFoundError(uri)
	}
	return id, nil
}

func jsonResource(uri string, v any, err error) (*mcp.ReadResourceResult, error) {
	if err != nil {
		return nil, err
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return &mcp.ReadResourceResult{Contents: []*mcp.ResourceContents{{URI: uri, MIMEType: "application/json", Text: string(b)}}}, nil
}

func (b *Bridge) statusResource(ctx context.Context) (StatusState, error) {
	st, err := b.state(ctx)
	if err != nil {
		return StatusState{}, err
	}
	out := StatusState{State: st.Overall.State, Summary: st.Overall.Text, Spaces: []SpaceStatusRow{}}
	for i := range st.Spaces {
		sp := &st.Spaces[i]
		out.Spaces = append(out.Spaces, SpaceStatusRow{SpaceSummary: summarize(sp), Paused: sp.Paused, Conflicts: sp.Conflicts})
		out.Conflicts += sp.Conflicts
	}
	return out, nil
}

func (b *Bridge) spaceResource(ctx context.Context, ref string) (SpaceState, error) {
	st, err := b.state(ctx)
	if err != nil {
		return SpaceState{}, err
	}
	sp, err := findSpace(st, ref)
	if err != nil {
		return SpaceState{}, err
	}
	d := SpaceDetail{SpaceSummary: summarize(sp), IgnoreTemplates: sp.Ignore.Templates, IgnoreCustom: sp.Ignore.Custom,
		HistoryDays: sp.VersioningDays, Members: members(sp), FailedFiles: []FailedFile{}, LocalChanges: sp.LocalChanged}
	if d.IgnoreTemplates == nil {
		d.IgnoreTemplates = []string{}
	}
	for _, e := range sp.Errors {
		d.FailedFiles = append(d.FailedFiles, FailedFile{Path: e.Path, Error: e.Error})
	}
	out := SpaceState{SpaceDetail: d, Paused: sp.Paused, Conflicts: sp.Conflicts, RemoteChanges: []agent.Activity{}}
	items, err := b.activity(ctx, sp.FolderID)
	if err != nil {
		return SpaceState{}, err
	}
	for _, it := range items {
		if it.Dir == "down" && len(out.RemoteChanges) < 10 {
			out.RemoteChanges = append(out.RemoteChanges, it)
		}
	}
	return out, nil
}

func (b *Bridge) activity(ctx context.Context, folderID string) ([]agent.Activity, error) {
	q := ""
	if folderID != "" {
		q = "?folder=" + url.QueryEscape(folderID)
	}
	var items []agent.Activity
	if err := b.call(ctx, "GET", "/api/activity"+q, nil, &items, ""); err != nil {
		return nil, err
	}
	return items, nil
}

// coarse maps a space state to what is worth a notification: transitions
// between busy states (scanning, syncing…) are not.
func coarse(sp *agent.SpaceView) string {
	switch sp.State {
	case "syncing", "scanning", "starting", "waiting":
		return "busy"
	case "synced":
		if sp.Progress >= 100 {
			return "done"
		}
		return "busy"
	}
	return sp.State // paused, error, notHere and any future state (e.g. held)
}

// fingerprint summarizes what a subscriber of uri wants to hear about.
func (b *Bridge) fingerprint(ctx context.Context, uri string) (string, error) {
	st, err := b.state(ctx)
	if err != nil {
		return "", err
	}
	items, err := b.activity(ctx, "")
	if err != nil {
		return "", err
	}
	lastDown := map[string]time.Time{}
	for _, it := range items {
		if it.Dir == "down" && it.Time.After(lastDown[it.FolderID]) {
			lastDown[it.FolderID] = it.Time
		}
	}
	var only *agent.SpaceView
	if uri != statusURI {
		ref, err := spaceRef(uri)
		if err != nil {
			return "", err
		}
		if only, err = findSpace(st, ref); err != nil {
			return "gone", nil
		}
	}
	var sb strings.Builder
	for i := range st.Spaces {
		sp := &st.Spaces[i]
		if only != nil && sp.ID != only.ID {
			continue
		}
		fmt.Fprintf(&sb, "%s|%s|%t|%d|%d|%d|%d;", sp.ID, coarse(sp), sp.Paused, sp.Conflicts, len(sp.Errors),
			lastDown[sp.FolderID].UnixNano(), len(sp.Members))
	}
	return sb.String(), nil
}

func (b *Bridge) subscribe(uri string) error {
	if uri != statusURI {
		if _, err := spaceRef(uri); err != nil {
			return err
		}
	}
	b.subs.mu.Lock()
	defer b.subs.mu.Unlock()
	if b.subs.w == nil {
		b.subs.w = map[string]context.CancelFunc{}
	}
	if b.subs.w[uri] != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.subs.w[uri] = cancel
	go b.poll(ctx, uri)
	return nil
}

func (b *Bridge) unsubscribe(uri string) {
	b.subs.mu.Lock()
	defer b.subs.mu.Unlock()
	if cancel := b.subs.w[uri]; cancel != nil {
		cancel()
		delete(b.subs.w, uri)
	}
}

// stopSubscriptions ends every poller (the client went away).
func (b *Bridge) stopSubscriptions() {
	b.subs.mu.Lock()
	defer b.subs.mu.Unlock()
	for uri, cancel := range b.subs.w {
		cancel()
		delete(b.subs.w, uri)
	}
}

// poll watches one subscribed URI until it is unsubscribed.
func (b *Bridge) poll(ctx context.Context, uri string) {
	last, _ := b.fingerprint(ctx, uri) // baseline: what the client just read
	t := time.NewTicker(subscribePoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		fp, err := b.fingerprint(ctx, uri)
		if err != nil || fp == last {
			continue // FerryNest not reachable right now: keep the baseline
		}
		last = fp
		b.subs.mu.Lock()
		srv := b.subs.srv
		b.subs.mu.Unlock()
		if srv != nil {
			_ = srv.ResourceUpdated(ctx, &mcp.ResourceUpdatedNotificationParams{URI: uri})
		}
	}
}
