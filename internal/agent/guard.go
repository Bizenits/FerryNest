package agent

// Agent guard ("智能体防护") and content verification.
//
// While AI agents may act on this computer (MCP access is not "off"), every
// space is guarded by default (internal/guard): FerryNest turns off the
// engine's file watcher and periodic rescans for the folder, polls it
// itself, keeps a copy of every changed file and only then lets the engine
// scan. Mass deletions are held until the user decides. If a guard stops
// working, the folder goes back to the engine's own watcher so sync never
// silently stops.
//
// Independently, each computer computes a content digest of every synced
// space when it is idle and publishes it in its heartbeat, so an agent can
// check that the other computers have exactly the same content
// (verify_sync).

import (
	"context"
	"errors"
	"fmt"
	"log"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Bizenits/FerryNest/internal/guard"
	"github.com/Bizenits/FerryNest/internal/hub"
	"github.com/Bizenits/FerryNest/internal/ignore"
	"github.com/Bizenits/FerryNest/internal/manifest"
	"github.com/Bizenits/FerryNest/internal/watch"
)

// guardRetryAfter: a failed guard is tried again after this long.
var guardRetryAfter = 10 * time.Minute

type guardManager struct {
	mu      sync.Mutex
	runs    map[string]*guardRun    // folder ID → running (or failed) guard
	digests map[string]*digestState // folder ID → content digest
	hbKick  chan struct{}
	lastHB  time.Time
}

type guardRun struct {
	g       *guard.Guard
	root    string
	ignore  string
	cancel  context.CancelFunc
	failed  time.Time // zero while running
	failErr string
}

type digestState struct {
	// w reports which directories changed, so a new digest only lists
	// those again (nil: list the whole folder each time)
	w        *watch.Watcher
	wroot    string // the folder w watches
	key      string // root and ignore rules the cache was made with
	lastFull time.Time
	cache    manifest.Manifest
	// conflicts counts ".sync-conflict-" files in cache
	conflicts int
	generated ignore.Tally // files in cache that every computer makes for itself
	digest    string
	files     int64
	at        time.Time // when the walk that produced digest started
	want      bool      // recompute at the next idle moment
	seen      string    // folder status fingerprint at the last look
}

func newGuardManager() *guardManager {
	return &guardManager{runs: map[string]*guardRun{}, digests: map[string]*digestState{}, hbKick: make(chan struct{}, 1)}
}

// guardWanted: the user's per-space choice, else on while agents have access.
func guardWanted(ls *LocalSpace, mcpLevel string) bool {
	if ls != nil && ls.Guard != nil {
		return *ls.Guard
	}
	return mcpLevel != MCPOff
}

// engineScanner lets a guard drive the sync engine.
type engineScanner struct{ a *Agent }

func (s engineScanner) Scan(ctx context.Context, folder string, subs []string) error {
	st := s.a.client()
	if st == nil {
		return errors.New("sync engine not running")
	}
	return st.ScanSubs(ctx, folder, subs)
}

func (s engineScanner) KnownDeleted(ctx context.Context, folder, path string) (bool, error) {
	st := s.a.client()
	if st == nil {
		return false, errors.New("sync engine not running")
	}
	return st.FileDeleted(ctx, folder, path)
}

// applyGuards starts, updates and stops guards for the desired folders and
// marks the specs whose scanning FerryNest drives (called by reconcile).
func (a *Agent) applyGuards(specs map[string]folderSpec) {
	a.mu.Lock()
	level := a.cfg.MCPLevel()
	wanted := map[string]bool{}
	brakes := map[string]*guard.Brake{}
	for id := range specs {
		ls := a.cfg.Spaces[id]
		wanted[id] = guardWanted(ls, level)
		if ls != nil {
			brakes[id] = ls.Brake
		}
	}
	a.mu.Unlock()

	gm := a.guards
	gm.mu.Lock()
	var stopped []string
	for id, run := range gm.runs {
		if spec, ok := specs[id]; !ok || !wanted[id] || run.root != spec.Path {
			if run.cancel != nil {
				run.cancel()
			}
			delete(gm.runs, id)
			stopped = append(stopped, id)
		}
	}
	for id, spec := range specs {
		if !wanted[id] {
			continue
		}
		run := gm.runs[id]
		if run != nil && !run.failed.IsZero() && time.Since(run.failed) > guardRetryAfter && (run.g == nil || run.g.Held() == nil) {
			delete(gm.runs, id) // try again
			run = nil
		}
		if run == nil {
			run = a.startGuardLocked(spec, brakes[id])
		}
		key := fmt.Sprint(spec.Ignore)
		if run.g != nil && run.ignore != key {
			run.g.SetIgnore(spec.Ignore)
			run.ignore = key
		}
		if run.g != nil && brakes[id] != nil {
			run.g.SetBrake(*brakes[id])
		}
		// A running guard drives scanning. A failed one hands it back to the
		// engine – unless deletions are held: those must not slip out.
		spec.Guarded = run.failed.IsZero() || (run.g != nil && run.g.Held() != nil)
		specs[id] = spec
	}
	gm.mu.Unlock()
	for _, id := range stopped {
		a.dropBrakeApproval(id)
	}
}

// startGuardLocked opens and runs the guard of a folder (gm.mu held).
func (a *Agent) startGuardLocked(spec folderSpec, brake *guard.Brake) *guardRun {
	gm := a.guards
	run := &guardRun{root: spec.Path, ignore: fmt.Sprint(spec.Ignore)}
	gm.runs[spec.ID] = run
	cfg := guard.Config{FolderID: spec.ID, Root: spec.Path, Ignore: spec.Ignore, NoBrake: spec.Mode == hub.ModeReceiveOnly}
	if brake != nil {
		cfg.Brake = *brake
	}
	id := spec.ID
	g, err := guard.New(filepath.Join(a.dir, "guard", id), cfg, engineScanner{a}, guard.Hooks{
		OnHold:   func(h guard.Hold) { a.onGuardHold(id, h) },
		OnChange: func(guard.Generation) { a.markDigestDirty(id) },
	})
	if err != nil {
		log.Printf("guard %s: %v", id, err)
		run.failed, run.failErr = time.Now(), err.Error()
		return run
	}
	run.g = g
	ctx, cancel := context.WithCancel(a.rootCtx)
	run.cancel = cancel
	if h := g.Held(); h != nil { // held before the app was closed: ask again
		go a.onGuardHold(id, *h)
	}
	go func() {
		err := g.Run(ctx)
		if ctx.Err() != nil {
			return // stopped on purpose
		}
		log.Printf("guard %s stopped: %v; handing scanning back to the sync engine", id, err)
		gm.mu.Lock()
		if gm.runs[id] == run {
			run.failed, run.failErr = time.Now(), fmt.Sprint(err)
		}
		gm.mu.Unlock()
		a.Kick() // reconcile re-enables the engine's watcher
		time.Sleep(3 * time.Second)
		if st := a.client(); st != nil {
			c, cancel := context.WithTimeout(a.rootCtx, time.Minute)
			_ = st.Scan(c, id)
			cancel()
		}
	}()
	return run
}

// activeGuard returns the running guard of a folder (nil if none).
func (a *Agent) activeGuard(folderID string) *guard.Guard {
	gm := a.guards
	gm.mu.Lock()
	defer gm.mu.Unlock()
	if run := gm.runs[folderID]; run != nil && run.failed.IsZero() {
		return run.g
	}
	return nil
}

// guardScan lets a running guard pick up changes now (instead of asking
// the engine directly). ok is false when the folder is not guarded.
func (a *Agent) guardScan(ctx context.Context, folderID string) (bool, error) {
	g := a.activeGuard(folderID)
	if g == nil {
		return false, nil
	}
	_, err := g.Poll(ctx)
	return true, err
}

// onGuardHold records and announces a held batch of deletions and asks the
// user to decide.
func (a *Agent) onGuardHold(folderID string, h guard.Hold) {
	name := a.spaceName(folderID)
	a.addActivity(Activity{Time: time.Now(), FolderID: folderID, Path: a.Tf("删除保护：%d 个文件的删除已暂停同步，等待确认", h.Count),
		Action: "brake", Dir: "agent"})
	a.mu.Lock()
	for _, p := range a.approvals {
		if p.Kind == "brake" && p.FolderID == folderID {
			a.mu.Unlock()
			return // already asking
		}
	}
	ap := &Approval{ID: randHex(6), Kind: "brake", FolderID: folderID, Space: name, Count: h.Count, Total: h.Total,
		Sample: h.Sample(10), CreatedAt: time.Now(), done: make(chan struct{})}
	a.approvals = append(a.approvals, ap)
	a.mu.Unlock()
	a.shell.Attention()
	a.notifyAlways(a.T("已暂停同步大量删除"), a.Tf("「%s」中有 %d 个文件被删除。请在 FerryNest 中选择同步这些删除，或恢复这些文件。", name, h.Count))
}

func (a *Agent) dropBrakeApproval(folderID string) {
	a.mu.Lock()
	var ap *Approval
	for _, p := range a.approvals {
		if p.Kind == "brake" && p.FolderID == folderID {
			ap = p
		}
	}
	a.mu.Unlock()
	if ap != nil {
		a.finishApproval(ap, approvalResult{})
	}
}

// resolveBrake applies the user's answer to a brake dialog.
func (a *Agent) resolveBrake(ap *Approval, syncDeletes bool) error {
	choice := guard.ChoiceRestore
	if syncDeletes {
		choice = guard.ChoiceSync
	}
	err := a.resolveHold(ap.FolderID, choice)
	if err == nil || errors.Is(err, guard.ErrNoHold) {
		a.finishApproval(ap, approvalResult{OK: true})
		return nil
	}
	return err
}

// ResolveHold releases a held batch of deletions (user only: this is not
// reachable through the agent control endpoint). choice is "sync" or
// "restore".
func (a *Agent) ResolveHold(id, choice string) error {
	err := a.resolveHold(id, choice)
	if errors.Is(err, guard.ErrNoHold) {
		return uerr("没有等待确认的删除")
	}
	return err
}

func (a *Agent) resolveHold(id, choice string) error {
	folder := id
	if sp, _ := a.findSpace(id); sp != nil {
		folder = sp.FolderID
	}
	g := a.guardFor(folder)
	if g == nil {
		return uerr("这个空间没有开启智能体防护")
	}
	ctx, cancel := context.WithTimeout(a.rootCtx, 5*time.Minute)
	defer cancel()
	res, err := g.ResolveHold(ctx, choice)
	if err != nil && !errors.Is(err, guard.ErrNoHold) {
		return uerr("操作失败：%v", err)
	}
	if errors.Is(err, guard.ErrNoHold) {
		a.dropBrakeApproval(folder)
		return err
	}
	msg := a.T("已同步这些删除")
	if choice == guard.ChoiceRestore && res != nil {
		msg = a.Tf("已恢复 %d 个被删除的文件", len(res.Restored))
	}
	a.addActivity(Activity{Time: time.Now(), FolderID: folder, Path: msg, Action: "brake", Dir: "agent"})
	a.dropBrakeApproval(folder)
	a.Kick()
	return nil
}

// guardFor returns the guard of a folder, running or failed (holds and
// checkpoints stay usable after a failure).
func (a *Agent) guardFor(folderID string) *guard.Guard {
	gm := a.guards
	gm.mu.Lock()
	defer gm.mu.Unlock()
	if run := gm.runs[folderID]; run != nil {
		return run.g
	}
	return nil
}

func (a *Agent) spaceName(folderID string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.hubState != nil {
		for _, sp := range a.hubState.Spaces {
			if sp.FolderID == folderID {
				return sp.Name
			}
		}
	}
	return folderID
}

// ---- API for the UI and agents ----

// GuardView is the guard state of a space shown in the UI and to agents.
type GuardView struct {
	Enabled bool   `json:"enabled"` // the user's setting (default: on while agents have access)
	Active  bool   `json:"active"`  // FerryNest drives scanning right now
	Failed  string `json:"failed,omitempty"`
	guard.Status
}

// guardViewLocked builds the view (caller holds a.mu).
func (a *Agent) guardViewLocked(folderID string, ls *LocalSpace) *GuardView {
	v := &GuardView{Enabled: guardWanted(ls, a.cfg.MCPLevel())}
	gm := a.guards
	gm.mu.Lock()
	run := gm.runs[folderID]
	gm.mu.Unlock()
	if run != nil {
		v.Active = run.failed.IsZero()
		v.Failed = run.failErr
		if run.g != nil {
			v.Status = run.g.Status()
		}
	}
	return v
}

// GuardSettings changes a space's guard (user only).
type GuardSettings struct {
	Enabled *bool        `json:"enabled"`
	Brake   *guard.Brake `json:"brake"`
}

func (a *Agent) UpdateGuard(id string, r GuardSettings) error {
	sp, _ := a.findSpace(id)
	if sp == nil {
		return uerr("空间不存在")
	}
	a.mu.Lock()
	ls := a.cfg.Spaces[sp.FolderID]
	if ls == nil {
		a.mu.Unlock()
		return uerr("空间未在本机同步")
	}
	if r.Enabled != nil {
		v := *r.Enabled
		ls.Guard = &v
	}
	if r.Brake != nil {
		if r.Brake.Files < 0 || r.Brake.Percent < 0 || r.Brake.Percent > 100 || r.Brake.Min < 0 {
			a.mu.Unlock()
			return uerr("无效的删除保护阈值")
		}
		b := *r.Brake
		ls.Brake = &b
	}
	a.save()
	a.mu.Unlock()
	a.Kick()
	return nil
}

// spaceGuard resolves a space and its guard for checkpoint operations.
func (a *Agent) spaceGuard(id string) (*hub.Space, *guard.Guard, error) {
	sp, _ := a.findSpace(id)
	if sp == nil {
		return nil, nil, uerr("空间不存在")
	}
	g := a.guardFor(sp.FolderID)
	if g == nil {
		return sp, nil, uerr("这个空间没有开启智能体防护，无法使用检查点。请在 FerryNest 的空间设置中开启。")
	}
	return sp, g, nil
}

// CheckpointView is a generation as listed for the UI and agents.
type CheckpointView struct {
	guard.Generation
	Checkpoint bool `json:"checkpoint"`
}

// Checkpoints lists a space's checkpoints (labeled = true) or all
// recorded generations.
func (a *Agent) Checkpoints(id string, all bool) ([]CheckpointView, error) {
	_, g, err := a.spaceGuard(id)
	if err != nil {
		return nil, err
	}
	out := []CheckpointView{}
	for _, x := range g.Generations() {
		if all || x.Checkpoint() || x.Origin == guard.OriginBeforeRestore || x.Origin == guard.OriginBrake {
			out = append(out, CheckpointView{Generation: x, Checkpoint: x.Checkpoint()})
		}
	}
	return out, nil
}

// CreateCheckpoint records the current state. agentName is set when an AI
// agent asked for it.
func (a *Agent) CreateCheckpoint(ctx context.Context, id, label, agentName string) (*CheckpointView, error) {
	_, g, err := a.spaceGuard(id)
	if err != nil {
		return nil, err
	}
	origin := guard.OriginUser
	if agentName != "" {
		origin = guard.OriginAgentPrefix + agentName
	}
	if label == "" {
		label = time.Now().Format("2006-01-02 15:04:05")
	}
	gen, err := g.Checkpoint(ctx, label, origin)
	if err != nil {
		return nil, uerr("创建检查点失败：%v", err)
	}
	return &CheckpointView{Generation: gen, Checkpoint: true}, nil
}

// DeleteCheckpoint removes a checkpoint (user only).
func (a *Agent) DeleteCheckpoint(id, ref string) error {
	_, g, err := a.spaceGuard(id)
	if err != nil {
		return err
	}
	if err := g.DeleteCheckpoint(ref); err != nil {
		return &UserError{Msg: err.Error()}
	}
	return nil
}

// CheckpointDiff lists what changed since a checkpoint.
type CheckpointDiff struct {
	Checkpoint CheckpointView `json:"checkpoint"`
	Added      []string       `json:"added"`
	Modified   []string       `json:"modified"`
	Deleted    []string       `json:"deleted"`
}

func (a *Agent) DiffCheckpoint(ctx context.Context, id, ref string) (*CheckpointDiff, error) {
	_, g, err := a.spaceGuard(id)
	if err != nil {
		return nil, err
	}
	gen, ch, err := g.Diff(ctx, ref)
	if err != nil {
		return nil, &UserError{Msg: err.Error()}
	}
	d := &CheckpointDiff{Checkpoint: CheckpointView{Generation: gen, Checkpoint: gen.Checkpoint()},
		Added: []string{}, Modified: []string{}, Deleted: []string{}}
	for _, e := range ch.Added {
		if !e.Dir {
			d.Added = append(d.Added, e.Path)
		}
	}
	for _, e := range ch.Modified {
		if !e.Dir {
			d.Modified = append(d.Modified, e.Path)
		}
	}
	for _, e := range ch.Deleted {
		if !e.Dir {
			d.Deleted = append(d.Deleted, e.Path)
		}
	}
	return d, nil
}

// RestoreCheckpoint restores a checkpoint (see guard.Restore).
func (a *Agent) RestoreCheckpoint(ctx context.Context, id, ref string, paths []string, removeNew bool) (*guard.RestoreResult, error) {
	_, g, err := a.spaceGuard(id)
	if err != nil {
		return nil, err
	}
	res, err := g.Restore(ctx, ref, paths, removeNew)
	if err != nil {
		return nil, &UserError{Msg: err.Error()}
	}
	return res, nil
}

// RestoreGuardVersion restores one file from a version kept by the guard.
func (a *Agent) RestoreGuardVersion(ctx context.Context, id, path, generation string) error {
	res, err := a.RestoreCheckpoint(ctx, id, generation, []string{path}, false)
	if err != nil {
		return err
	}
	if len(res.Restored) == 0 && len(res.Skipped) > 0 {
		return uerr("恢复失败：%s", res.Skipped[0].Reason)
	}
	return nil
}

// guardVersions adds the guard's stored contents to a space's history.
func (a *Agent) guardVersions(folderID string, byPath map[string]*VersionedFile) {
	g := a.guardFor(folderID)
	if g == nil {
		return
	}
	for p, vs := range g.History() {
		vf := byPath[p]
		if vf == nil {
			vf = &VersionedFile{Path: p}
			byPath[p] = vf
		}
		for _, v := range vs {
			vf.Versions = append(vf.Versions, VersionItem{VersionTime: v.Time, ModTime: v.ModTime, Size: v.Size,
				Source: "guard", Generation: v.Generation})
		}
	}
}

// ---- content digest (verify_sync) ----

// digestLoop computes the content digest of idle spaces.
func (a *Agent) digestLoop(ctx context.Context) {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	defer a.stopDigestWatches(nil)
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		a.mu.Lock()
		keep := map[string]bool{}
		for id := range a.cfg.Spaces {
			keep[id] = true
		}
		a.mu.Unlock()
		a.stopDigestWatches(keep)
		for _, job := range a.digestJobs() {
			a.computeDigest(job)
		}
	}
}

type digestJob struct {
	folder, root string
	ignore       []string
	seen         string
}

// digestJobs picks the spaces whose digest is due: the folder is idle (not
// scanning, nothing to download) and changed since the last digest, or a
// verification asked for a fresh one.
func (a *Agent) digestJobs() []digestJob {
	a.mu.Lock()
	defer a.mu.Unlock()
	var jobs []digestJob
	gm := a.guards
	gm.mu.Lock()
	defer gm.mu.Unlock()
	for id, ls := range a.cfg.Spaces {
		fs, ok := a.folderStatus[id]
		if !ok || ls.Paused {
			continue
		}
		d := gm.digests[id]
		if d == nil {
			d = &digestState{}
			gm.digests[id] = d
		}
		seen := fmt.Sprint(fs.StateChanged, fs.LocalFiles, fs.LocalBytes, fs.GlobalBytes)
		if run := gm.runs[id]; run != nil && run.g != nil {
			seen += run.g.LastChange().String()
		}
		if seen != d.seen {
			d.want = true
		}
		idle := fs.State == "idle" && fs.NeedFiles+fs.NeedDeletes == 0
		if !idle || !(d.want || d.at.IsZero() || time.Since(d.at) > 30*time.Minute) {
			continue
		}
		var lines []string
		if a.hubState != nil {
			for _, sp := range a.hubState.Spaces {
				if sp.FolderID == id {
					lines = ignore.Render(sp.Ignore.Templates, sp.Ignore.Custom)
				}
			}
		}
		jobs = append(jobs, digestJob{folder: id, root: ls.Path, ignore: lines, seen: seen})
	}
	sort.Slice(jobs, func(i, j int) bool { return jobs[i].folder < jobs[j].folder })
	return jobs
}

// digestFullEvery: the whole folder is listed at least this often for the
// digest, in case a file notification was dropped.
var digestFullEvery = 30 * time.Minute

func (a *Agent) computeDigest(j digestJob) {
	gm := a.guards
	gm.mu.Lock()
	d := gm.digests[j.folder]
	if d.w != nil && d.wroot != j.root {
		d.w.Close()
		d.w, d.wroot = nil, ""
	}
	if d.wroot == "" {
		// watch before listing, so that no change falls in between
		d.w, _ = watch.Start(j.root, manifest.IsInternal)
		d.wroot = j.root
	}
	cache, w := d.cache, d.w
	key := j.root + "\x00" + strings.Join(j.ignore, "\n")
	full := cache == nil || w == nil || d.key != key || time.Since(d.lastFull) > digestFullEvery
	d.want = false
	gm.mu.Unlock()
	start := time.Now()
	opt := manifest.Options{Matcher: manifest.NewMatcher(j.ignore), Cache: cache, Hash: true}
	var m manifest.Manifest
	var err error
	if !full {
		dirs, all := w.Take()
		switch {
		case all:
			full = true
		case len(dirs) == 0:
			// nothing changed on disk: the digest still holds
			gm.mu.Lock()
			d.at, d.seen = start, j.seen
			gm.mu.Unlock()
			return
		default:
			m, err = manifest.Refresh(j.root, cache, dirs, opt)
		}
	}
	if full {
		if w != nil {
			w.Take()
		}
		m, err = manifest.Walk(j.root, opt)
	}
	if err != nil {
		return
	}
	dg, err := manifest.Digest(m)
	if err != nil {
		return
	}
	conflicts, generated := 0, ignore.Tally{}
	for p, e := range m {
		if !e.Dir {
			generated.Add(p)
		}
		if !e.Dir && strings.Contains(p[strings.LastIndexByte(p, '/')+1:], ".sync-conflict-") {
			conflicts++
		}
	}
	gm.mu.Lock()
	changed := d.digest != dg
	d.cache, d.digest, d.files, d.at, d.seen, d.key = m, dg, int64(m.Files()), start, j.seen, key
	d.conflicts, d.generated = conflicts, generated
	if full {
		d.lastFull = start
	}
	gm.mu.Unlock()
	if changed {
		a.kickHeartbeat()
	}
}

// digestConflicts returns the number of conflict files found in the last
// listing of a space for its digest (ok false: no listing yet).
func (a *Agent) digestConflicts(folderID string) (n int, ok bool) {
	gm := a.guards
	gm.mu.Lock()
	defer gm.mu.Unlock()
	if d := gm.digests[folderID]; d != nil && d.cache != nil {
		return d.conflicts, true
	}
	return 0, false
}

// suggestIgnore returns ignore templates for files that a space syncs but
// should not (dependencies, .git), from the same listing.
func (a *Agent) suggestIgnore(folderID string) (ids []string, files int) {
	gm := a.guards
	gm.mu.Lock()
	defer gm.mu.Unlock()
	if d := gm.digests[folderID]; d != nil {
		return d.generated.Suggest()
	}
	return nil, 0
}

// stopDigestWatches stops watching folders that are no longer spaces here
// (all of them when keep is nil).
func (a *Agent) stopDigestWatches(keep map[string]bool) {
	gm := a.guards
	gm.mu.Lock()
	defer gm.mu.Unlock()
	for id, d := range gm.digests {
		if keep[id] {
			continue
		}
		if d.w != nil {
			d.w.Close()
		}
		delete(gm.digests, id)
	}
}

// markDigestDirty asks for a new digest of a folder.
func (a *Agent) markDigestDirty(folderID string) {
	gm := a.guards
	gm.mu.Lock()
	if d := gm.digests[folderID]; d != nil {
		d.want = true
	}
	gm.mu.Unlock()
}

// kickHeartbeat publishes status to the hub soon (at most every 2 s).
func (a *Agent) kickHeartbeat() {
	gm := a.guards
	gm.mu.Lock()
	if time.Since(gm.lastHB) < 2*time.Second {
		gm.mu.Unlock()
		return
	}
	gm.lastHB = time.Now()
	gm.mu.Unlock()
	select {
	case gm.hbKick <- struct{}{}:
	default:
	}
}

// digestStatusLocked adds the digest to the heartbeat status (a.mu held).
func (a *Agent) digestStatusLocked(folderID string, s *hub.SpaceStatus) {
	gm := a.guards
	gm.mu.Lock()
	defer gm.mu.Unlock()
	if d := gm.digests[folderID]; d != nil && d.digest != "" {
		s.Digest, s.DigestAt, s.DigestFiles = d.digest, d.at, d.files
	}
}

// DigestView is one computer's content digest of a space.
type DigestView struct {
	Device     string    `json:"device"`
	ThisDevice bool      `json:"thisDevice"`
	Online     bool      `json:"online"`
	State      string    `json:"state"`
	Digest     string    `json:"digest,omitempty"`
	ComputedAt time.Time `json:"computedAt,omitzero"`
	Files      int64     `json:"files"`
}

// VerifyView compares this computer's content with the other computers'.
type VerifyView struct {
	Space      string       `json:"space"`
	LastChange time.Time    `json:"lastLocalChange,omitzero"`
	Held       bool         `json:"held"`
	HeldCount  int          `json:"heldCount,omitempty"`
	Local      DigestView   `json:"local"`
	Peers      []DigestView `json:"peers"`
}

// Verify reports the digests of a space on every computer that syncs it.
// Calling it asks for a fresh local digest and a heartbeat soon.
func (a *Agent) Verify(id string) (*VerifyView, error) {
	sp, _ := a.findSpace(id)
	if sp == nil {
		return nil, uerr("空间不存在")
	}
	a.markDigestDirty(sp.FolderID)
	a.kickHeartbeat()
	st := a.State()
	var view *SpaceView
	for i := range st.Spaces {
		if st.Spaces[i].FolderID == sp.FolderID {
			view = &st.Spaces[i]
		}
	}
	if view == nil || view.LocalPath == "" {
		return nil, uerr("空间未在本机同步")
	}
	v := &VerifyView{Space: sp.Name, Peers: []DigestView{}}
	if view.Guard != nil && view.Guard.Held {
		v.Held, v.HeldCount = true, view.Guard.HoldCount
	}
	// last local change: the guard's record, or the engine's local events
	if g := a.guardFor(sp.FolderID); g != nil {
		v.LastChange = g.LastChange()
	}
	for _, act := range a.Activity(sp.FolderID, 200) {
		if act.Dir == "up" && act.Time.After(v.LastChange) {
			v.LastChange = act.Time
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	gm := a.guards
	gm.mu.Lock()
	if d := gm.digests[sp.FolderID]; d != nil {
		v.Local = DigestView{Digest: d.digest, ComputedAt: d.at, Files: d.files}
	}
	gm.mu.Unlock()
	v.Local.ThisDevice, v.Local.Online, v.Local.State = true, true, view.State
	for _, m := range view.Members {
		if m.IsMe {
			v.Local.Device = m.Name
			continue
		}
		if m.Status != hub.MemberJoined {
			continue
		}
		dv := DigestView{Device: m.Name, Online: m.Online, State: m.State}
		if p, ok := a.peers[m.DeviceRowID]; ok {
			ss := p.Status.Spaces[sp.FolderID]
			dv.Digest, dv.ComputedAt, dv.Files = ss.Digest, ss.DigestAt, ss.DigestFiles
		}
		v.Peers = append(v.Peers, dv)
	}
	return v, nil
}

// Activity and approval texts of the guard's agent actions.
func init() {
	agentActions["create_checkpoint"] = struct{ done, ask string }{"智能体在「%s」创建了检查点：%s", "在「%s」创建检查点：%s"}
	agentActions["restore_checkpoint"] = struct{ done, ask string }{"智能体把「%s」恢复到检查点：%s", "把「%s」恢复到检查点：%s"}
}
