package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/Bizenits/FerryNest/internal/agent"
)

// agentInstructions extends the server instructions with the event-style
// features (resources, prompts, changes_since).
const agentInstructions = `
Instead of polling sync_status, read or subscribe to the resources ferrynest://status and
ferrynest://spaces/{id}: you are notified when a space finishes syncing, gets a conflict, is paused or
receives changes from another computer. Use changes_since with the cursor it returns to learn which files
other computers changed since you last looked. The user may have limited you to some spaces; asking about
another space shows them a one-click approval.`

// extend registers what goes beyond the basic tools: the client identity
// middleware, resources with subscriptions, prompts and changes_since.
func (b *Bridge) extend(s *mcp.Server) {
	s.AddReceivingMiddleware(b.identify)
	b.addResources(s)
	b.addPrompts(s)
	b.addChangesSince(s)
}

// progressReporter returns a function that sends notifications/progress for
// the tool call, or nil when the client did not ask for progress. Progress
// never goes backwards (a peer reconnecting can lower its completion).
func progressReporter(ctx context.Context, req *mcp.CallToolRequest) func(float64, string) {
	if req == nil || req.Params == nil || req.Session == nil {
		return nil
	}
	token := req.Params.GetProgressToken()
	if token == nil {
		return nil
	}
	last, lastMsg, sent := -1.0, "", false
	return func(pct float64, msg string) {
		if pct < last {
			pct = last
		}
		if sent && pct == last && msg == lastMsg {
			return
		}
		last, lastMsg, sent = pct, msg, true
		_ = req.Session.NotifyProgress(ctx, &mcp.ProgressNotificationParams{ProgressToken: token, Progress: pct, Total: 100, Message: msg})
	}
}

// waitProgress is the share of the space that has arrived where it must go:
// the lowest of this computer's progress and the target computers'
// completion.
func waitProgress(sp *agent.SpaceView, targets []MemberOut) float64 {
	p := sp.Progress
	if sp.State != "synced" && p >= 100 {
		p = 99.9
	}
	for _, m := range targets {
		c := m.CompletePct
		if !m.Connected || c < 0 {
			c = 0
		}
		if c < p {
			p = c
		}
	}
	if p < 0 {
		p = 0
	}
	if p > 100 {
		p = 100
	}
	return round1(p)
}

func waitMessage(out WaitOut) string {
	if len(out.WaitingFor) == 0 {
		return "All computers have the latest version; final check…"
	}
	return fmt.Sprintf("%s: waiting for %s", out.Space, strings.Join(out.WaitingFor, ", "))
}
