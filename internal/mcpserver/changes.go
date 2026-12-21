package mcpserver

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// changes_since: the files other computers changed in a space since the
// agent last looked, with a cursor to continue from. It reads FerryNest's
// activity feed (kept in memory, the newest 100 entries per space), so a
// cursor older than the feed – or from before FerryNest restarted – reports
// mayHaveMissed.

const cursorPrefix = "c1."

type ChangesIn struct {
	Space  string `json:"space" jsonschema:"space name, id or local path"`
	Cursor string `json:"cursor,omitempty" jsonschema:"cursor from the previous changes_since call; omit the first time"`
	Limit  int    `json:"limit,omitempty" jsonschema:"max changes (default 100, max 100)"`
}

type Change struct {
	Time   time.Time `json:"time"`
	Path   string    `json:"path" jsonschema:"path relative to the space"`
	Action string    `json:"action" jsonschema:"what happened to the file (e.g. update, delete)"`
	Error  string    `json:"error,omitempty"`
}

type ChangesOut struct {
	Space   string   `json:"space"`
	Changes []Change `json:"changes" jsonschema:"changes received from other computers, oldest first"`
	Cursor  string   `json:"cursor" jsonschema:"pass this as cursor next time"`
	More    bool     `json:"more" jsonschema:"more changes are waiting: call again with the new cursor"`
	// MayHaveMissed: the feed no longer reaches back to the cursor.
	MayHaveMissed bool   `json:"mayHaveMissed"`
	Hint          string `json:"hint,omitempty"`
}

func encodeCursor(t time.Time) string { return cursorPrefix + strconv.FormatInt(t.UnixNano(), 36) }

func decodeCursor(c string) (int64, error) {
	if c == "" {
		return -1, nil
	}
	v, err := strconv.ParseInt(strings.TrimPrefix(c, cursorPrefix), 36, 64)
	if !strings.HasPrefix(c, cursorPrefix) || err != nil {
		return 0, errors.New("invalid cursor: pass the cursor returned by the previous changes_since call, or omit it")
	}
	return v, nil
}

// feedSize is how many entries GET /api/activity returns per space.
const feedSize = 100

func (b *Bridge) changesSince(ctx context.Context, in ChangesIn) (ChangesOut, error) {
	since, err := decodeCursor(strings.TrimSpace(in.Cursor))
	if err != nil {
		return ChangesOut{}, err
	}
	limit := in.Limit
	if limit <= 0 || limit > 100 {
		limit = 100
	}
	st, err := b.state(ctx)
	if err != nil {
		return ChangesOut{}, err
	}
	sp, err := findSpace(st, in.Space)
	if err != nil {
		return ChangesOut{}, err
	}
	items, err := b.activity(ctx, sp.FolderID)
	if err != nil {
		return ChangesOut{}, err
	}
	out := ChangesOut{Space: sp.Name, Changes: []Change{}, Cursor: in.Cursor}
	if out.Cursor == "" {
		out.Cursor = encodeCursor(time.Unix(0, 0))
	}
	var down []Change
	oldest := int64(-1)
	for _, it := range items {
		if n := it.Time.UnixNano(); oldest < 0 || n < oldest {
			oldest = n
		}
		if it.Dir == "down" && it.Time.UnixNano() > since {
			down = append(down, Change{Time: it.Time, Path: it.Path, Action: it.Action, Error: it.Error})
		}
	}
	sort.SliceStable(down, func(i, j int) bool { return down[i].Time.Before(down[j].Time) })
	if since < 0 && len(down) > limit {
		down = down[len(down)-limit:] // first call: the latest changes
	}
	if len(down) > limit {
		down, out.More = down[:limit], true
	}
	out.Changes = append(out.Changes, down...)
	if len(down) > 0 {
		out.Cursor = encodeCursor(down[len(down)-1].Time)
	}
	if since >= 0 && len(items) >= feedSize && oldest > since {
		out.MayHaveMissed = true
		out.Hint = "FerryNest's activity feed no longer reaches back to your cursor: some changes may be missing. Re-read the files you depend on."
	}
	if since < 0 {
		out.Hint = "First call: these are the latest changes. Keep the cursor and pass it next time."
	}
	return out, nil
}

func (b *Bridge) addChangesSince(s *mcp.Server) {
	mcp.AddTool(s, &mcp.Tool{Name: "changes_since", Annotations: ro("Changes from other computers"),
		Description: "Files in a space that other computers changed since your last call (cursor), oldest first, plus a new cursor. Call without cursor the first time, keep the returned cursor and pass it next time, e.g. before you continue work another agent or computer may have touched."},
		func(ctx context.Context, _ *mcp.CallToolRequest, in ChangesIn) (*mcp.CallToolResult, ChangesOut, error) {
			out, err := b.changesSince(ctx, in)
			return nil, out, err
		})
}
