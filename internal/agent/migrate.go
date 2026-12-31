package agent

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/ignore"
	"github.com/Bizenits/FerryNest/internal/legacy"
)

// LegacyFolder is a folder of an existing Syncthing installation.
type LegacyFolder struct {
	ID         string   `json:"id"`
	Label      string   `json:"label"`
	Path       string   `json:"path"`
	Mode       string   `json:"mode"`
	Exists     bool     `json:"exists"`
	Paused     bool     `json:"paused"`
	SharedWith []string `json:"sharedWith"`
	// SpaceID/SpaceName: the account already has a space migrated from this
	// folder (on another computer) – this computer will join it in place.
	SpaceID   string `json:"spaceId,omitempty"`
	SpaceName string `json:"spaceName,omitempty"`
	Migrated  bool   `json:"migrated"` // already synced by FerryNest on this computer
	Problem   string `json:"problem,omitempty"`
}

type LegacyScan struct {
	Found     bool           `json:"found"`
	ConfigDir string         `json:"configDir,omitempty"`
	Running   bool           `json:"running"`
	Folders   []LegacyFolder `json:"folders"`
	Pending   int            `json:"pending"` // folders that can still be migrated
}

var legacyCache struct {
	sync.Mutex
	cfg *legacy.Config
	at  time.Time
}

// legacyConfig returns the (cached) existing Syncthing configuration.
func (a *Agent) legacyConfig() *legacy.Config {
	legacyCache.Lock()
	defer legacyCache.Unlock()
	if time.Since(legacyCache.at) < 30*time.Second {
		return legacyCache.cfg
	}
	cfg, err := legacy.Find(filepath.Join(a.dir, "engine"))
	if err != nil {
		cfg = nil
	}
	legacyCache.cfg, legacyCache.at = cfg, time.Now()
	return cfg
}

func forgetLegacyCache() {
	legacyCache.Lock()
	legacyCache.at = time.Time{}
	legacyCache.Unlock()
}

// hasLegacyFolder reports whether the old Syncthing on this computer has a
// folder with this id that is not paused yet. Such spaces are not
// auto-joined (that would download a second copy): the user takes them
// over in place with one click.
func (a *Agent) hasLegacyFolder(id string) bool {
	if id == "" {
		return false
	}
	cfg := a.legacyConfig()
	if cfg == nil {
		return false
	}
	for _, f := range cfg.Folders {
		if f.ID == id {
			_, err := os.Stat(f.Path)
			return err == nil
		}
	}
	return false
}

// ScanLegacy lists the folders of an existing Syncthing installation.
func (a *Agent) ScanLegacy(ctx context.Context) LegacyScan {
	forgetLegacyCache()
	out := LegacyScan{Folders: []LegacyFolder{}}
	cfg := a.legacyConfig()
	if cfg == nil {
		return out
	}
	out.Found, out.ConfigDir = true, cfg.Dir
	out.Running = cfg.Running(ctx)
	a.mu.Lock()
	var spaces []*hub.Space
	if a.hubState != nil {
		spaces = a.hubState.Spaces
	}
	mapped := map[string]bool{}
	for _, ls := range a.cfg.Spaces {
		mapped[filepath.Clean(ls.Path)] = true
	}
	lang := a.langLocked()
	a.mu.Unlock()
	for _, f := range cfg.Folders {
		lf := LegacyFolder{ID: f.ID, Label: f.Label, Path: f.Path, Mode: f.Type, Paused: f.Paused, SharedWith: []string{}}
		for _, d := range f.Devices {
			lf.SharedWith = append(lf.SharedWith, cfg.DeviceName(d))
		}
		if st, err := os.Stat(f.Path); err == nil && st.IsDir() {
			lf.Exists = true
		}
		for _, sp := range spaces {
			if sp.SourceID == f.ID {
				lf.SpaceID, lf.SpaceName = sp.ID, sp.Name
			}
		}
		lf.Migrated = mapped[filepath.Clean(f.Path)]
		switch {
		case f.Type == "receiveencrypted":
			lf.Problem = (&UserError{Msg: "加密接收文件夹暂不支持迁移"}).Localize(lang)
		case !lf.Exists:
			lf.Problem = (&UserError{Msg: "文件夹在这台电脑上不存在"}).Localize(lang)
		}
		if !lf.Migrated && lf.Problem == "" {
			out.Pending++
		}
		out.Folders = append(out.Folders, lf)
	}
	return out
}

type MigrateResult struct {
	ID     string `json:"id"`
	Label  string `json:"label"`
	OK     bool   `json:"ok"`
	Action string `json:"action,omitempty"` // created | joined
	Error  string `json:"error,omitempty"`
	// Templates: what the new space leaves out (ignore template ids).
	Templates []string `json:"templates,omitempty"`
}

// MigrateLegacy turns the selected Syncthing folders into FerryNest spaces
// in place. The folder is paused in the old Syncthing first so the two
// engines never work on the same files; if creating the space fails, it is
// resumed again.
func (a *Agent) MigrateLegacy(ctx context.Context, ids []string, pauseOld bool) ([]MigrateResult, error) {
	if err := a.requireLogin(); err != nil {
		return nil, err
	}
	scan := a.ScanLegacy(ctx)
	if !scan.Found {
		return nil, uerr("没有在这台电脑上找到 Syncthing")
	}
	cfg := a.legacyConfig()
	lang := a.Lang()
	byID := map[string]LegacyFolder{}
	for _, f := range scan.Folders {
		byID[f.ID] = f
	}
	var out []MigrateResult
	for _, id := range ids {
		f, ok := byID[id]
		r := MigrateResult{ID: id, Label: f.Label}
		if !ok {
			r.Error = (&UserError{Msg: "文件夹不存在"}).Localize(lang)
			out = append(out, r)
			continue
		}
		if f.Migrated {
			r.OK, r.Action = true, "joined"
			out = append(out, r)
			continue
		}
		if f.Problem != "" {
			r.Error = f.Problem
			out = append(out, r)
			continue
		}
		paused := false
		if pauseOld && !f.Paused {
			if err := cfg.SetPaused(ctx, f.ID, true); err != nil {
				r.Error = (&UserError{Format: "无法暂停旧 Syncthing 中的文件夹：%v", Args: []any{err}}).Localize(lang)
				out = append(out, r)
				continue
			}
			paused = true
		}
		tpl, err := a.migrateOne(ctx, f)
		if err != nil {
			if paused {
				_ = cfg.SetPaused(context.Background(), f.ID, false)
			}
			var ue *UserError
			if errors.As(err, &ue) {
				r.Error = ue.Localize(lang)
			} else {
				r.Error = err.Error()
			}
		} else {
			r.OK, r.Action, r.Templates = true, "created", tpl
			if f.SpaceID != "" {
				r.Action = "joined"
			}
		}
		out = append(out, r)
	}
	forgetLegacyCache()
	a.Kick()
	return out, nil
}

// migrateOne returns the ignore templates of the space it created.
func (a *Agent) migrateOne(ctx context.Context, f LegacyFolder) ([]string, error) {
	if f.SpaceID != "" {
		return nil, a.JoinSpace(ctx, f.SpaceID, f.Path)
	}
	mode := f.Mode
	if mode != hub.ModeSendOnly && mode != hub.ModeReceiveOnly {
		mode = hub.ModeSendReceive
	}
	tpl := ignore.DetectUnambiguous(f.Path)
	_, err := a.CreateSpace(ctx, CreateSpaceReq{Path: f.Path, Name: f.Label, Templates: tpl, Devices: []string{"*"}, Mode: mode, SourceID: f.ID})
	return tpl, err
}
