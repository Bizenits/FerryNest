package api

import (
	"context"
	"net/http"
	"time"

	"github.com/Bizenits/FerryNest/internal/agent"
)

// guardRoutes registers the agent guard endpoints ("智能体防护"):
// checkpoints, the delete brake and content verification. Which of them
// AI agents may call is decided by internal/control; releasing a held
// batch of deletions and changing guard settings are for the user only.
func (s *Server) guardRoutes(h func(string, func(*http.Request) (any, error)), ctx func(*http.Request, time.Duration) (context.Context, context.CancelFunc)) {
	h("GET /api/spaces/{id}/checkpoints", func(r *http.Request) (any, error) {
		return s.A.Checkpoints(r.PathValue("id"), r.URL.Query().Get("all") == "1")
	})
	h("POST /api/spaces/{id}/checkpoints", func(r *http.Request) (any, error) {
		var req struct {
			Label string `json:"label"`
			Agent string `json:"agent"` // name of the AI agent that asked
		}
		_ = read(r, &req)
		c, cancel := ctx(r, 5*time.Minute)
		defer cancel()
		return s.A.CreateCheckpoint(c, r.PathValue("id"), req.Label, req.Agent)
	})
	h("DELETE /api/spaces/{id}/checkpoints/{cp}", func(r *http.Request) (any, error) {
		return ok(s.A.DeleteCheckpoint(r.PathValue("id"), r.PathValue("cp")))
	})
	h("GET /api/spaces/{id}/checkpoints/{cp}/diff", func(r *http.Request) (any, error) {
		c, cancel := ctx(r, 5*time.Minute)
		defer cancel()
		return s.A.DiffCheckpoint(c, r.PathValue("id"), r.PathValue("cp"))
	})
	h("POST /api/spaces/{id}/checkpoints/{cp}/restore", func(r *http.Request) (any, error) {
		var req struct {
			Paths     []string `json:"paths"`
			RemoveNew bool     `json:"removeNew"`
		}
		_ = read(r, &req)
		c, cancel := ctx(r, 10*time.Minute)
		defer cancel()
		return s.A.RestoreCheckpoint(c, r.PathValue("id"), r.PathValue("cp"), req.Paths, req.RemoveNew)
	})
	h("PATCH /api/spaces/{id}/guard", func(r *http.Request) (any, error) {
		var req agent.GuardSettings
		if err := read(r, &req); err != nil {
			return nil, err
		}
		return ok(s.A.UpdateGuard(r.PathValue("id"), req))
	})
	h("POST /api/spaces/{id}/guard/hold", func(r *http.Request) (any, error) {
		var req struct {
			Choice string `json:"choice"` // sync | restore
		}
		if err := read(r, &req); err != nil {
			return nil, err
		}
		if req.Choice != "sync" && req.Choice != "restore" {
			return nil, &agent.UserError{Msg: "无效的操作"}
		}
		return ok(s.A.ResolveHold(r.PathValue("id"), req.Choice))
	})
	h("GET /api/spaces/{id}/verify", func(r *http.Request) (any, error) {
		return s.A.Verify(r.PathValue("id"))
	})
}
