package mcpserver

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Bizenits/FerryNest/internal/agent"
)

// Fleet tools: agents on several computers (or in sandboxes and CI) working
// on the same space in turns.

type LeaseOut struct {
	Holder     string `json:"holder,omitempty"`
	Device     string `json:"device"`
	ThisDevice bool   `json:"thisDevice"`
	Reason     string `json:"reason,omitempty"`
	ExpiresAt  string `json:"expiresAt"`
}

// FleetOut is the lease/hold part of a space summary.
type FleetOut struct {
	Lease         *LeaseOut `json:"lease,omitempty" jsonschema:"write lease: while another computer holds it, this computer only receives changes"`
	HoldUntil     string    `json:"holdIncomingUntil,omitempty" jsonschema:"remote changes are not applied here until this time (hold_incoming)"`
	EffectiveMode string    `json:"effectiveMode,omitempty" jsonschema:"how the space is synced here right now, after lease and hold"`
}

func fleetOf(sp *agent.SpaceView) *FleetOut {
	f := sp.Fleet
	if f.Lease == nil && f.HoldUntil == nil && (f.EffectiveMode == "" || f.EffectiveMode == sp.Mode) {
		return nil
	}
	out := &FleetOut{EffectiveMode: f.EffectiveMode}
	if f.Lease != nil {
		out.Lease = &LeaseOut{Holder: f.Lease.Holder, Device: f.Lease.DeviceName, ThisDevice: f.LeaseMine,
			Reason: f.Lease.Reason, ExpiresAt: f.Lease.ExpiresAt.Format(time.RFC3339)}
	}
	if f.HoldUntil != nil {
		out.HoldUntil = f.HoldUntil.Format(time.RFC3339)
	}
	if f.HeldPaused {
		out.EffectiveMode += " (paused)"
	}
	return out
}

type LeaseIn struct {
	Space   string `json:"space" jsonschema:"space name, id or local path"`
	Minutes int    `json:"minutes,omitempty" jsonschema:"lease length, 1-120 minutes (default 30); call again before it ends to renew"`
	Reason  string `json:"reason,omitempty" jsonschema:"what you are about to do, shown to the user and other computers"`
	Holder  string `json:"holder,omitempty" jsonschema:"who holds it, e.g. your agent name (default: this computer)"`
}

type LeaseResult struct {
	OK        bool   `json:"ok"`
	ExpiresAt string `json:"expiresAt,omitempty"`
	Message   string `json:"message"`
}

type HoldIn struct {
	Space   string `json:"space" jsonschema:"space name, id or local path"`
	Minutes int    `json:"minutes,omitempty" jsonschema:"1-60 minutes (default 15); released automatically at the end"`
}

type AgentLinkIn struct {
	Spaces  []string `json:"spaces" jsonschema:"names of the spaces the agent device may sync (only these)"`
	Mode    string   `json:"mode,omitempty" jsonschema:"receiveonly (default: the device only downloads) or sendreceive"`
	TTL     string   `json:"ttl,omitempty" jsonschema:"device lifetime after joining, 1h to 30d, e.g. 2h or 7d (default 24h); the device is removed automatically afterwards"`
	MaxUses int      `json:"maxUses,omitempty" jsonschema:"how many devices may join with the link (default 1, max 100)"`
	Label   string   `json:"label,omitempty" jsonschema:"note shown in the device list, e.g. ci or sandbox"`
}

type AgentLinkOut struct {
	URL       string   `json:"url" jsonschema:"pass to: ferrynest join <url>"`
	Command   string   `json:"command"`
	Spaces    []string `json:"spaces"`
	Mode      string   `json:"mode"`
	DeviceTTL string   `json:"deviceLifetime"`
	MaxUses   int      `json:"maxUses"`
	ExpiresAt string   `json:"linkExpiresAt"`
}

func registerFleetTools(s *mcp.Server, b *Bridge) {
	spaceCall := func(ctx context.Context, ref string) (*agent.SpaceView, error) {
		st, err := b.state(ctx)
		if err != nil {
			return nil, err
		}
		sp, err := findSpace(st, ref)
		if err != nil {
			return nil, err
		}
		if sp.LocalPath == "" {
			return nil, fmt.Errorf("space %q is not synced on this computer (use join_space)", sp.Name)
		}
		return sp, nil
	}

	mcp.AddTool(s, &mcp.Tool{Name: "acquire_lease", Annotations: rw("Take write lease", false, true),
		Description: "Take (or renew) the write lease of a space for this computer. While you hold it, every other computer syncs the space receive-only, so only your edits go out. Use it when agents on several computers work on the same project. Fails if another computer holds it (the error says who and until when). Release with release_lease when done; it expires by itself (max 2 hours)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in LeaseIn) (*mcp.CallToolResult, LeaseResult, error) {
			sp, err := spaceCall(ctx, in.Space)
			if err != nil {
				return nil, LeaseResult{}, err
			}
			var l struct {
				ExpiresAt time.Time `json:"expiresAt"`
			}
			if err := b.call(ctx, "POST", "/api/spaces/"+sp.ID+"/lease", agent.LeaseReq{Minutes: in.Minutes, Reason: in.Reason, Holder: in.Holder},
				&l, act("acquire_lease", sp.Name, in.Reason)); err != nil {
				return nil, LeaseResult{}, err
			}
			return nil, LeaseResult{OK: true, ExpiresAt: l.ExpiresAt.Format(time.RFC3339),
				Message: "You hold the write lease. Other computers only receive changes in this space until you release it or it expires."}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "release_lease", Annotations: rw("Release write lease", false, true),
		Description: "Give up this computer's write lease on a space, so the other computers can write again. Call wait_for_sync first if your changes must have arrived."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SpaceIn) (*mcp.CallToolResult, LeaseResult, error) {
			sp, err := spaceCall(ctx, in.Space)
			if err != nil {
				return nil, LeaseResult{}, err
			}
			if err := b.call(ctx, "DELETE", "/api/spaces/"+sp.ID+"/lease", nil, nil, act("release_lease", sp.Name)); err != nil {
				return nil, LeaseResult{}, err
			}
			return nil, LeaseResult{OK: true, Message: "Lease released."}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "hold_incoming", Annotations: rw("Hold incoming changes", false, true),
		Description: "For one agent turn: stop applying changes from other computers to a space on this computer (your own edits still go out), so files do not change under you while you work. Call at the start of a turn and release_incoming at the end; it ends by itself after the given minutes (max 60) and when FerryNest restarts. Held-back changes arrive after release (edits to the same file on both sides become a conflict copy)."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in HoldIn) (*mcp.CallToolResult, LeaseResult, error) {
			if in.Minutes > 60 {
				return nil, LeaseResult{}, errors.New("minutes must be at most 60")
			}
			sp, err := spaceCall(ctx, in.Space)
			if err != nil {
				return nil, LeaseResult{}, err
			}
			var r struct {
				Until time.Time `json:"until"`
			}
			if err := b.call(ctx, "POST", "/api/spaces/"+sp.ID+"/hold", map[string]int{"minutes": in.Minutes}, &r, act("hold_incoming", sp.Name)); err != nil {
				return nil, LeaseResult{}, err
			}
			return nil, LeaseResult{OK: true, ExpiresAt: r.Until.Format(time.RFC3339),
				Message: "Incoming changes are held. Call release_incoming when your turn ends."}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "release_incoming", Annotations: rw("Release incoming changes", false, true),
		Description: "End hold_incoming: changes from other computers are applied again. Then call wait_for_sync to make sure your edits reached the others."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in SpaceIn) (*mcp.CallToolResult, LeaseResult, error) {
			sp, err := spaceCall(ctx, in.Space)
			if err != nil {
				return nil, LeaseResult{}, err
			}
			if err := b.call(ctx, "DELETE", "/api/spaces/"+sp.ID+"/hold", nil, nil, act("release_incoming", sp.Name)); err != nil {
				return nil, LeaseResult{}, err
			}
			return nil, LeaseResult{OK: true, Message: "Incoming changes are applied again."}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "create_agent_device_link", Annotations: rw("Create agent device link", false, false),
		Description: "Create a scoped link for an agent device (sandbox, container, CI runner, server). A device that joins with it (`ferrynest join <url>`, no dialog) syncs only the given spaces, receive-only unless mode is sendreceive, cannot be added to other spaces and is removed automatically when its lifetime ends."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in AgentLinkIn) (*mcp.CallToolResult, AgentLinkOut, error) {
			if len(in.Spaces) == 0 {
				return nil, AgentLinkOut{}, errors.New("give at least one space")
			}
			st, err := b.state(ctx)
			if err != nil {
				return nil, AgentLinkOut{}, err
			}
			var ids, names []string
			for _, ref := range in.Spaces {
				sp, err := findSpace(st, ref)
				if err != nil {
					return nil, AgentLinkOut{}, err
				}
				ids, names = append(ids, sp.ID), append(names, sp.Name)
			}
			var v struct {
				URL        string    `json:"url"`
				Command    string    `json:"command"`
				Mode       string    `json:"mode"`
				TTLSeconds int64     `json:"ttlSeconds"`
				MaxUses    int       `json:"maxUses"`
				ExpiresAt  time.Time `json:"expiresAt"`
				SpaceNames []string  `json:"spaceNames"`
			}
			req := agent.AgentLinkReq{Spaces: ids, Mode: in.Mode, TTL: in.TTL, MaxUses: in.MaxUses, Label: in.Label}
			if err := b.call(ctx, "POST", "/api/agent-links", req, &v, act("create_agent_link", strings.Join(names, ", "))); err != nil {
				return nil, AgentLinkOut{}, err
			}
			return nil, AgentLinkOut{URL: v.URL, Command: v.Command, Spaces: v.SpaceNames, Mode: v.Mode,
				DeviceTTL: (time.Duration(v.TTLSeconds) * time.Second).String(), MaxUses: v.MaxUses, ExpiresAt: v.ExpiresAt.Format(time.RFC3339)}, nil
		})
}
