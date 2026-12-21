package mcpserver

// Agent guard tools ("智能体防护"): checkpoints of a space that an agent can
// create before risky work and restore afterwards, and verify_sync, which
// compares the content of a space on every computer that syncs it.
//
// Releasing deletions held by the delete brake is deliberately not a tool:
// only the user decides that, in the FerryNest window.

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/guard"
)

// ---- inputs and outputs ----

type CheckpointIn struct {
	Space string `json:"space" jsonschema:"space name, id or local path"`
	Label string `json:"label,omitempty" jsonschema:"short description, e.g. 'before refactoring auth' (default: the current time)"`
}

type ListCheckpointsIn struct {
	Space string `json:"space" jsonschema:"space name, id or local path"`
	All   bool   `json:"all,omitempty" jsonschema:"also list the automatic generations recorded after every change (default: only labeled checkpoints, before-restore and delete-brake states)"`
	Limit int    `json:"limit,omitempty" jsonschema:"max entries, newest first (default 30, max 300)"`
}

type CheckpointRefIn struct {
	Space      string `json:"space" jsonschema:"space name, id or local path"`
	Checkpoint string `json:"checkpoint" jsonschema:"checkpoint id (or unique id prefix) or its label, from list_checkpoints"`
}

type RestoreCheckpointIn struct {
	Space      string   `json:"space" jsonschema:"space name, id or local path"`
	Checkpoint string   `json:"checkpoint" jsonschema:"checkpoint id (or unique id prefix) or its label, from list_checkpoints"`
	Paths      []string `json:"paths,omitempty" jsonschema:"only restore these files or folders (relative to the space); default: the whole space"`
	RemoveNew  bool     `json:"removeNew,omitempty" jsonschema:"also remove files created after the checkpoint (their content is kept and can be restored). Default false: new files stay"`
}

type VerifyIn struct {
	Space          string `json:"space" jsonschema:"space name, id or local path"`
	TimeoutSeconds int    `json:"timeoutSeconds,omitempty" jsonschema:"how long to wait for fresh results from the other computers (default 120, max 900)"`
}

type GuardOut struct {
	Enabled        bool     `json:"enabled" jsonschema:"the guard is switched on for this space"`
	Active         bool     `json:"active" jsonschema:"FerryNest is keeping copies right now"`
	StorageBytes   int64    `json:"storageBytes"`
	QuotaBytes     int64    `json:"quotaBytes"`
	Unprotected    int      `json:"unprotectedFiles" jsonschema:"files too large to keep a copy of; checkpoints cannot restore their content"`
	UnprotectedEx  []string `json:"unprotectedExamples,omitempty"`
	DeletesHeld    int      `json:"deletesHeldForUser,omitempty" jsonschema:"deletions held by the delete brake until the user decides in FerryNest"`
	Problem        string   `json:"problem,omitempty"`
	CheckpointDays int      `json:"checkpointRetentionDays"`
}

type CheckpointsOut struct {
	Space       string                 `json:"space"`
	Guard       GuardOut               `json:"guard"`
	Checkpoints []agent.CheckpointView `json:"checkpoints"`
	Total       int                    `json:"total"`
}

type CheckpointOut struct {
	Space      string               `json:"space"`
	Checkpoint agent.CheckpointView `json:"checkpoint"`
	Message    string               `json:"message"`
}

type DiffOut struct {
	Space      string               `json:"space"`
	Checkpoint agent.CheckpointView `json:"checkpoint"`
	Added      []string             `json:"added" jsonschema:"files created since the checkpoint"`
	Modified   []string             `json:"modified" jsonschema:"files changed since the checkpoint"`
	Deleted    []string             `json:"deleted" jsonschema:"files deleted since the checkpoint"`
	Counts     map[string]int       `json:"counts"`
	Truncated  bool                 `json:"truncated" jsonschema:"lists were cut to 200 entries each"`
}

type RestoreCheckpointOut struct {
	Space         string       `json:"space"`
	Restored      []string     `json:"restored"`
	Removed       []string     `json:"removed"`
	Skipped       []guard.Skip `json:"skipped"`
	BeforeRestore string       `json:"beforeRestore" jsonschema:"checkpoint id of the state just before this restore: restore it to undo"`
	Message       string       `json:"message"`
}

type ComputerDigest struct {
	Device     string `json:"device"`
	ThisDevice bool   `json:"thisDevice"`
	Online     bool   `json:"online"`
	Result     string `json:"result" jsonschema:"match, mismatch, pending (still syncing or result older than the latest change), notComputed (not available yet or an older FerryNest version), offline"`
	Files      int64  `json:"files"`
	ComputedAt string `json:"computedAt,omitempty"`
}

type VerifyOut struct {
	Space          string           `json:"space"`
	Verified       bool             `json:"verified" jsonschema:"true when every other computer that syncs the space has exactly the same content as this one"`
	Computers      []ComputerDigest `json:"computers"`
	DeletesHeld    int              `json:"deletesHeldForUser,omitempty"`
	ElapsedSeconds int              `json:"elapsedSeconds"`
	Message        string           `json:"message"`
}

const maxDiffList = 200

// clientName is the name the MCP client (the agent) gave when connecting.
func clientName(req *mcp.CallToolRequest) string {
	if req != nil && req.Session != nil {
		if p := req.Session.InitializeParams(); p != nil && p.ClientInfo != nil {
			if p.ClientInfo.Title != "" {
				return p.ClientInfo.Title
			}
			return p.ClientInfo.Name
		}
	}
	return "agent"
}

func guardOut(sp *agent.SpaceView) GuardOut {
	g := sp.Guard
	if g == nil {
		return GuardOut{}
	}
	o := GuardOut{Enabled: g.Enabled, Active: g.Active, StorageBytes: g.StorageBytes, QuotaBytes: g.Quota,
		Unprotected: g.Unprotected, UnprotectedEx: g.UnprotectedSample, Problem: g.Failed, CheckpointDays: 30}
	if o.Problem == "" {
		o.Problem = g.Error
	}
	if g.Held {
		o.DeletesHeld = g.HoldCount
	}
	return o
}

// guardedSpace resolves a space that is synced on this computer.
func (b *Bridge) guardedSpace(ctx context.Context, ref string) (*agent.SpaceView, error) {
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

func cut(l []string) ([]string, bool) {
	if l == nil {
		return []string{}, false
	}
	if len(l) > maxDiffList {
		return l[:maxDiffList], true
	}
	return l, false
}

// checkpointRef turns a label into the checkpoint id (labels may contain
// characters that do not fit in a URL path segment).
func (b *Bridge) checkpointRef(ctx context.Context, sp *agent.SpaceView, ref string) (string, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return "", errors.New("specify a checkpoint (id or label from list_checkpoints)")
	}
	var cps []agent.CheckpointView
	if err := b.call(ctx, "GET", "/api/spaces/"+sp.ID+"/checkpoints?all=1", nil, &cps, ""); err != nil {
		return "", err
	}
	for _, c := range cps {
		if c.ID == ref {
			return ref, nil
		}
	}
	for _, c := range cps { // newest first
		if c.Label == ref {
			return c.ID, nil
		}
	}
	return ref, nil // maybe an id prefix: FerryNest resolves it
}

// registerGuardTools adds the agent guard tools (called from NewServer).
func (b *Bridge) registerGuardTools(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "list_checkpoints", Annotations: ro("List checkpoints"),
		Description: "Checkpoints of a space kept by FerryNest's agent guard on this computer (newest first), plus the guard's storage and files too large to protect. Use the id or label with diff_checkpoint and restore_checkpoint."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in ListCheckpointsIn) (*mcp.CallToolResult, CheckpointsOut, error) {
			sp, err := b.guardedSpace(ctx, in.Space)
			if err != nil {
				return nil, CheckpointsOut{}, err
			}
			q := ""
			if in.All {
				q = "?all=1"
			}
			var cps []agent.CheckpointView
			if err := b.call(ctx, "GET", "/api/spaces/"+sp.ID+"/checkpoints"+q, nil, &cps, ""); err != nil {
				return nil, CheckpointsOut{}, err
			}
			out := CheckpointsOut{Space: sp.Name, Guard: guardOut(sp), Checkpoints: cps, Total: len(cps)}
			if out.Checkpoints == nil {
				out.Checkpoints = []agent.CheckpointView{}
			}
			limit := in.Limit
			if limit <= 0 || limit > 300 {
				limit = 30
			}
			if len(out.Checkpoints) > limit {
				out.Checkpoints = out.Checkpoints[:limit]
			}
			return nil, out, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "diff_checkpoint", Annotations: ro("Changes since checkpoint"),
		Description: "List the files added, modified and deleted in a space since a checkpoint."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in CheckpointRefIn) (*mcp.CallToolResult, DiffOut, error) {
			sp, err := b.guardedSpace(ctx, in.Space)
			if err != nil {
				return nil, DiffOut{}, err
			}
			ref, err := b.checkpointRef(ctx, sp, in.Checkpoint)
			if err != nil {
				return nil, DiffOut{}, err
			}
			var d agent.CheckpointDiff
			if err := b.call(ctx, "GET", "/api/spaces/"+sp.ID+"/checkpoints/"+url.PathEscape(ref)+"/diff", nil, &d, ""); err != nil {
				return nil, DiffOut{}, err
			}
			out := DiffOut{Space: sp.Name, Checkpoint: d.Checkpoint,
				Counts: map[string]int{"added": len(d.Added), "modified": len(d.Modified), "deleted": len(d.Deleted)}}
			var t1, t2, t3 bool
			out.Added, t1 = cut(d.Added)
			out.Modified, t2 = cut(d.Modified)
			out.Deleted, t3 = cut(d.Deleted)
			out.Truncated = t1 || t2 || t3
			return nil, out, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "create_checkpoint", Annotations: rw("Create checkpoint", false, false),
		Description: "Record the current state of a space on this computer before risky work (refactoring, bulk edits, running generated scripts). Files are kept locally by FerryNest; restore_checkpoint brings them back. Labeled checkpoints are kept 30 days."},
		func(ctx context.Context, req *mcp.CallToolRequest, in CheckpointIn) (*mcp.CallToolResult, CheckpointOut, error) {
			sp, err := b.guardedSpace(ctx, in.Space)
			if err != nil {
				return nil, CheckpointOut{}, err
			}
			label := strings.TrimSpace(in.Label)
			var cp agent.CheckpointView
			body := map[string]string{"label": label, "agent": clientName(req)}
			if err := b.call(ctx, "POST", "/api/spaces/"+sp.ID+"/checkpoints", body, &cp, act("create_checkpoint", sp.Name, label)); err != nil {
				return nil, CheckpointOut{}, err
			}
			msg := fmt.Sprintf("Checkpoint %s recorded (%d files).", cp.ID, cp.Files)
			if cp.Unprotected > 0 {
				msg += fmt.Sprintf(" %d large file(s) are not stored and cannot be restored from it.", cp.Unprotected)
			}
			return nil, CheckpointOut{Space: sp.Name, Checkpoint: cp, Message: msg}, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "restore_checkpoint", Annotations: rw("Restore checkpoint", true, false),
		Description: "Bring files of a space back to how they were at a checkpoint (all files, or only the given paths). The current state is recorded first as a 'before-restore' checkpoint, so the restore can be undone. Files created after the checkpoint are kept unless removeNew is true. Restored files sync to the other computers."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in RestoreCheckpointIn) (*mcp.CallToolResult, RestoreCheckpointOut, error) {
			sp, err := b.guardedSpace(ctx, in.Space)
			if err != nil {
				return nil, RestoreCheckpointOut{}, err
			}
			ref, err := b.checkpointRef(ctx, sp, in.Checkpoint)
			if err != nil {
				return nil, RestoreCheckpointOut{}, err
			}
			what := in.Checkpoint
			if len(in.Paths) > 0 {
				what += " (" + strings.Join(in.Paths, ", ") + ")"
			}
			var res guard.RestoreResult
			body := map[string]any{"paths": in.Paths, "removeNew": in.RemoveNew}
			if err := b.call(ctx, "POST", "/api/spaces/"+sp.ID+"/checkpoints/"+url.PathEscape(ref)+"/restore", body, &res,
				act("restore_checkpoint", sp.Name, what)); err != nil {
				return nil, RestoreCheckpointOut{}, err
			}
			out := RestoreCheckpointOut{Space: sp.Name, Restored: res.Restored, Removed: res.Removed, Skipped: res.Skipped, BeforeRestore: res.BeforeRestore}
			if out.Restored == nil {
				out.Restored = []string{}
			}
			if out.Removed == nil {
				out.Removed = []string{}
			}
			if out.Skipped == nil {
				out.Skipped = []guard.Skip{}
			}
			out.Message = fmt.Sprintf("Restored %d file(s), removed %d. To undo, restore checkpoint %s.", len(out.Restored), len(out.Removed), res.BeforeRestore)
			if len(out.Skipped) > 0 {
				out.Message += fmt.Sprintf(" %d file(s) could not be restored (see skipped).", len(out.Skipped))
			}
			return nil, out, nil
		})

	mcp.AddTool(s, &mcp.Tool{Name: "verify_sync", Annotations: ro("Verify content"),
		Description: "Check that the other computers that sync a space have exactly the same content as this computer (compares a content digest each computer computes when idle; file names never leave the computers). Waits for fresh results. Use after wait_for_sync when the result matters, e.g. before running a job on another machine."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in VerifyIn) (*mcp.CallToolResult, VerifyOut, error) {
			out, err := b.verifySync(ctx, in)
			return nil, out, err
		})
}

// fresh: a digest computed after the latest local change.
func fresh(at, lastChange time.Time) bool {
	return !at.IsZero() && !at.Before(lastChange)
}

// verifySync polls the verify endpoint until this computer's digest is
// fresh and every online peer has a fresh (or matching) digest.
func (b *Bridge) verifySync(ctx context.Context, in VerifyIn) (VerifyOut, error) {
	sp, err := b.guardedSpace(ctx, in.Space)
	if err != nil {
		return VerifyOut{}, err
	}
	timeout := time.Duration(in.TimeoutSeconds) * time.Second
	if timeout <= 0 {
		timeout = 2 * time.Minute
	}
	if timeout > 15*time.Minute {
		timeout = 15 * time.Minute
	}
	start := time.Now()
	for {
		var v agent.VerifyView
		if err := b.call(ctx, "GET", "/api/spaces/"+sp.ID+"/verify", nil, &v, ""); err != nil {
			return VerifyOut{}, err
		}
		out, done := judge(sp.Name, &v)
		out.ElapsedSeconds = int(time.Since(start).Seconds())
		if done {
			return out, nil
		}
		if time.Since(start) >= timeout {
			out.Message = "Timed out waiting for fresh results. " + out.Message
			return out, nil
		}
		select {
		case <-ctx.Done():
			return out, ctx.Err()
		case <-time.After(pollInterval):
		}
	}
}

// judge compares the digests; done is false while a fresh result is
// still expected from this or another online computer.
func judge(space string, v *agent.VerifyView) (VerifyOut, bool) {
	out := VerifyOut{Space: space, Computers: []ComputerDigest{}}
	if v.Held {
		out.DeletesHeld = v.HeldCount
	}
	ts := func(t time.Time) string {
		if t.IsZero() {
			return ""
		}
		return t.Format(time.RFC3339)
	}
	local := ComputerDigest{Device: v.Local.Device, ThisDevice: true, Online: true, Files: v.Local.Files, ComputedAt: ts(v.Local.ComputedAt)}
	localFresh := v.Local.Digest != "" && fresh(v.Local.ComputedAt, v.LastChange)
	done := true
	switch {
	case v.Local.Digest == "":
		local.Result, done = "notComputed", false
	case !localFresh || v.Local.State == "syncing" || v.Local.State == "scanning":
		local.Result, done = "pending", false
	default:
		local.Result = "match"
	}
	out.Computers = append(out.Computers, local)
	var match, mismatch, pending, missing, offline []string
	for _, p := range v.Peers {
		c := ComputerDigest{Device: p.Device, Online: p.Online, Files: p.Files, ComputedAt: ts(p.ComputedAt)}
		peerFresh := fresh(p.ComputedAt, v.LastChange)
		switch {
		case p.Digest != "" && p.Digest == v.Local.Digest && v.Local.Digest != "":
			c.Result = "match"
			match = append(match, p.Device)
		case !p.Online:
			c.Result = "offline"
			offline = append(offline, p.Device)
		case p.Digest == "":
			c.Result = "notComputed"
			missing = append(missing, p.Device)
			done = false
		case !peerFresh || !localFresh || p.State == "syncing" || p.State == "scanning":
			c.Result = "pending"
			pending = append(pending, p.Device)
			done = false
		default:
			c.Result = "mismatch"
			mismatch = append(mismatch, p.Device)
		}
		out.Computers = append(out.Computers, c)
	}
	out.Verified = localFresh && len(v.Peers) > 0 && len(match) == len(v.Peers)
	var parts []string
	switch {
	case len(v.Peers) == 0:
		parts = append(parts, "No other computer syncs this space yet.")
	case out.Verified:
		parts = append(parts, fmt.Sprintf("Verified: %d other computer(s) have exactly the same content.", len(match)))
	}
	if len(mismatch) > 0 {
		parts = append(parts, "Different content on: "+strings.Join(mismatch, ", ")+" (check get_space for failed files, list_conflicts, and ignore rules or one-way modes).")
	}
	if len(pending) > 0 {
		parts = append(parts, "Still syncing or not re-checked since the latest change: "+strings.Join(pending, ", ")+".")
	}
	if len(missing) > 0 {
		parts = append(parts, "No result yet from: "+strings.Join(missing, ", ")+" (busy, or running an older FerryNest version).")
	}
	if len(offline) > 0 {
		parts = append(parts, "Offline: "+strings.Join(offline, ", ")+".")
	}
	if local.Result != "match" {
		parts = append(parts, "This computer has not finished checking its own content yet.")
	}
	if v.Held {
		parts = append(parts, fmt.Sprintf("%d deletion(s) on this computer are held by FerryNest's delete brake until the user decides in the FerryNest window; agents cannot release them. Tell the user.", v.HeldCount))
	}
	out.Message = strings.Join(parts, " ")
	return out, done
}
