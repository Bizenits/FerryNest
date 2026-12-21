package mcpserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/control"
)

// identityState remembers which MCP client this bridge serves (from the
// initialize request's clientInfo), so FerryNest can show its name and
// keep per-agent grants. The optional agent token (Bridge.Token) is the
// strong identity; the name is a self-reported label.
type identityState struct {
	mu      sync.Mutex
	name    string
	version string
}

func (s *identityState) set(info *mcp.Implementation) {
	if info == nil || info.Name == "" {
		return
	}
	s.mu.Lock()
	s.name, s.version = info.Name, info.Version
	s.mu.Unlock()
}

func (s *identityState) get() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.name, s.version
}

// manageTools are the tools that change something. Their first call may ask
// the user for "manage" directly instead of "read" first and "manage"
// right after (one dialog instead of two). Tools not listed here (including
// ones added later) never ask for more than their endpoint needs.
var manageTools = map[string]bool{
	"create_space": true, "join_space": true, "leave_space": true, "pause_space": true, "resume_space": true,
	"invite_device": true, "update_ignore": true, "restore_version": true, "resolve_conflict": true,
	"create_connection_link": true, "migrate_from_syncthing": true,
}

type ctxKey int

const (
	hintKey ctxKey = iota
	intentKey
)

// identify is a receiving middleware: it records the client's identity and
// passes the space a tool call is about (its "space" or "path" argument) on
// to FerryNest, so a limited agent can be asked about exactly that space.
func (b *Bridge) identify(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		if r, ok := req.(interface{ ClientInfo() *mcp.Implementation }); ok {
			b.id.set(r.ClientInfo())
		}
		if r, ok := req.(*mcp.CallToolRequest); ok && r.Params != nil {
			var args struct {
				Space string `json:"space"`
				Path  string `json:"path"`
			}
			_ = json.Unmarshal(r.Params.Arguments, &args)
			if hint := strings.TrimSpace(args.Space); hint != "" {
				ctx = context.WithValue(ctx, hintKey, hint)
			} else if hint := strings.TrimSpace(args.Path); hint != "" {
				ctx = context.WithValue(ctx, hintKey, hint)
			}
			if manageTools[r.Params.Name] {
				ctx = context.WithValue(ctx, intentKey, agent.MCPManage)
			}
		}
		if r, ok := req.(*mcp.ReadResourceRequest); ok && r.Params != nil {
			if id, err := spaceRef(r.Params.URI); err == nil {
				ctx = context.WithValue(ctx, hintKey, id) // a limited agent is asked about this space
			}
		}
		return next(ctx, method, req)
	}
}

// decorate adds the agent's identity (and the current tool call's space) to
// a request for the control endpoint.
func (b *Bridge) decorate(ctx context.Context, req *http.Request) {
	name, version := b.id.get()
	if name != "" {
		req.Header.Set(control.HeaderAgentName, url.PathEscape(name))
		req.Header.Set(control.HeaderAgentVersion, url.PathEscape(version))
	}
	if b.Token != "" {
		req.Header.Set(control.HeaderAgentToken, b.Token)
	}
	if h, ok := ctx.Value(hintKey).(string); ok {
		req.Header.Set(control.HeaderSpaceHint, url.PathEscape(h))
	}
	if i, ok := ctx.Value(intentKey).(string); ok {
		req.Header.Set(control.HeaderIntent, i)
	}
}
