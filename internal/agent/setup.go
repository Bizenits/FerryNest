package agent

import (
	"context"
	"strings"

	"github.com/Bizenits/FerryNest/internal/hub"
)

// SetupChoice is the user's decision for one space on a newly connected
// computer.
type SetupChoice struct {
	ID   string `json:"id"`
	Sync bool   `json:"sync"`
	Path string `json:"path"`
}

type SetupReq struct {
	Spaces   []SetupChoice `json:"spaces"`
	AutoJoin bool          `json:"autoJoin"` // spaces created later come here automatically
}

// SuggestedPath is where a space would go by default.
func (a *Agent) SuggestedPath(name string) string {
	a.mu.Lock()
	root := a.cfg.SyncRoot
	a.mu.Unlock()
	return chooseDefaultPath(root, name)
}

// FinishSetup applies the first-run selection: chosen spaces start syncing
// at the chosen places, the others are declined for this computer only.
func (a *Agent) FinishSetup(ctx context.Context, req SetupReq) error {
	var errs []string
	for _, c := range req.Spaces {
		sp, me := a.findSpace(c.ID)
		if sp == nil {
			continue
		}
		if c.Sync {
			if a.LocalPath(sp.ID) != "" {
				continue
			}
			if err := a.JoinSpace(ctx, sp.ID, c.Path); err != nil {
				errs = append(errs, sp.Name+"："+err.Error())
			}
		} else if me != nil && me.Status != hub.MemberJoined {
			_ = a.hubDo(ctx, "DELETE", "/spaces/"+sp.ID+"/members/me", nil, nil)
		}
	}
	if err := a.SetAutoJoin(ctx, req.AutoJoin); err != nil {
		errs = append(errs, err.Error())
	}
	a.mu.Lock()
	a.cfg.SetupPending = false
	a.save()
	a.mu.Unlock()
	a.Kick()
	if len(errs) > 0 {
		return &UserError{Msg: strings.Join(errs, "\n")}
	}
	return nil
}

// SkipSetup keeps the defaults (everything syncs to the default folder).
func (a *Agent) SkipSetup() {
	a.mu.Lock()
	a.cfg.SetupPending = false
	a.save()
	a.mu.Unlock()
	a.Kick()
}
