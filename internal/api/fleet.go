package api

import (
	"context"
	"net/http"
	"time"

	"github.com/Bizenits/FerryNest/internal/agent"
)

// fleetRoutes: write leases, holding incoming changes and agent-device
// links (see internal/agent/fleet.go).
func (s *Server) fleetRoutes(h func(string, func(*http.Request) (any, error))) {
	ctx := func(r *http.Request) (context.Context, context.CancelFunc) {
		return context.WithTimeout(r.Context(), 20*time.Second)
	}
	h("POST /api/spaces/{id}/lease", func(r *http.Request) (any, error) {
		var req agent.LeaseReq
		if r.ContentLength != 0 {
			if err := read(r, &req); err != nil {
				return nil, err
			}
		}
		c, cancel := ctx(r)
		defer cancel()
		return s.A.AcquireLease(c, r.PathValue("id"), req)
	})
	h("DELETE /api/spaces/{id}/lease", func(r *http.Request) (any, error) {
		c, cancel := ctx(r)
		defer cancel()
		return ok(s.A.ReleaseLease(c, r.PathValue("id")))
	})
	// Breaking someone else's lease is for the user only: not on the agent
	// control endpoint's allowlist.
	h("POST /api/spaces/{id}/lease/break", func(r *http.Request) (any, error) {
		c, cancel := ctx(r)
		defer cancel()
		return ok(s.A.BreakLease(c, r.PathValue("id")))
	})
	h("POST /api/spaces/{id}/hold", func(r *http.Request) (any, error) {
		var req struct {
			Minutes int `json:"minutes"`
		}
		if r.ContentLength != 0 {
			if err := read(r, &req); err != nil {
				return nil, err
			}
		}
		until, err := s.A.HoldIncoming(r.PathValue("id"), req.Minutes)
		if err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "until": until}, nil
	})
	h("DELETE /api/spaces/{id}/hold", func(r *http.Request) (any, error) {
		return ok(s.A.ReleaseIncoming(r.PathValue("id")))
	})
	h("POST /api/agent-links", func(r *http.Request) (any, error) {
		var req agent.AgentLinkReq
		if err := read(r, &req); err != nil {
			return nil, err
		}
		c, cancel := ctx(r)
		defer cancel()
		return s.A.CreateAgentLink(c, req)
	})
}
