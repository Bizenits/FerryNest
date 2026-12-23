// Package guard protects a synced folder ("space") that AI agents may edit.
//
// Syncthing's own versioning only archives files that are replaced by
// changes from OTHER computers: an agent's local overwrite keeps no old
// version, and a mass delete reaches every computer within seconds. While a
// guard runs for a space, FerryNest drives scanning instead of Syncthing's
// file watcher:
//
//  1. a loop walks the folder (stat only) at an adaptive interval;
//  2. new and changed file contents are copied into a content-addressed
//     store and the new state is recorded as a "generation";
//  3. only then the sync engine is asked to scan, so every state that
//     leaves this computer can be restored;
//  4. a batch that deletes many files is held back (the delete brake) until
//     the user decides to sync the deletions or to restore the files.
//
// Agents can also record labeled checkpoints and restore them.
package guard

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Bizenits/FerryNest/internal/manifest"
	"github.com/Bizenits/FerryNest/internal/watch"
)

// Scanner is the sync engine as seen by a guard.
type Scanner interface {
	// Scan asks the engine to pick up changes below subs (nil: everything).
	Scan(ctx context.Context, folder string, subs []string) error
	// KnownDeleted reports whether the engine already recorded the path as
	// deleted, i.e. the deletion was not made on this computer since the
	// last scan (it came from another computer).
	KnownDeleted(ctx context.Context, folder, path string) (bool, error)
}

// Brake configures when a batch of deletions is held. A batch is held when
// it deletes at least Files files, or at least Percent percent of the
// space's files (and at least Min files, so that deleting 1 of 3 files in a
// tiny space is not held).
type Brake struct {
	Files   int `json:"files"`
	Percent int `json:"percent"`
	Min     int `json:"min"`
}

// DefaultBrake: 50 files or 25 % (at least 10 files).
var DefaultBrake = Brake{Files: 50, Percent: 25, Min: 10}

func (b Brake) trips(deleted, total int) bool {
	if deleted <= 0 {
		return false
	}
	if b.Files > 0 && deleted >= b.Files {
		return true
	}
	return b.Percent > 0 && total > 0 && deleted*100 >= b.Percent*total && deleted >= b.Min
}

// Config describes the guarded space.
type Config struct {
	FolderID string
	Root     string
	Ignore   []string // the space's ignore lines (.stignore syntax)
	Brake    Brake
	Limits   Limits
	NoBrake  bool // receive-only spaces: local deletions never leave this computer
}

// Hold is a batch of deletions waiting for the user's decision.
type Hold struct {
	Since   time.Time `json:"since"`
	Count   int       `json:"count"` // deleted files
	Total   int       `json:"total"` // files before the batch
	Paths   []string  `json:"paths"`
	Restore string    `json:"restoreFrom"` // generation that still has the files
	Mixed   bool      `json:"mixed,omitempty"`
	// More holds files deleted after the hold began (an agent that keeps
	// deleting while the user has not answered yet). Each part is restored
	// from the generation recorded just before its own batch.
	More []HoldPart `json:"more,omitempty"`
}

// HoldPart is a later batch of deletions added to a hold.
type HoldPart struct {
	Restore string   `json:"restoreFrom"`
	Paths   []string `json:"paths"`
	Mixed   bool     `json:"mixed,omitempty"`
}

// Sample returns up to n of the deleted paths.
func (h *Hold) Sample(n int) []string {
	if len(h.Paths) <= n {
		return append([]string{}, h.Paths...)
	}
	return append([]string{}, h.Paths[:n]...)
}

// Hooks let the owner react to events. They are called without any guard
// lock held.
type Hooks struct {
	OnHold   func(Hold)
	OnChange func(Generation)
}

// Choices for a held batch.
const (
	ChoiceSync    = "sync"    // let the deletions reach the other computers
	ChoiceRestore = "restore" // bring the files back from the previous generation
)

// Tunables (variables so tests can shorten them).
var (
	MinInterval = 5 * time.Second
	MaxFailures = 5 // consecutive failed polls before Run gives up
	pruneEvery  = 10 * time.Minute
	maxScanSubs = 100
	// SettleDeletes is how long deletions below the brake's threshold wait
	// for more deletions before the engine may see them. Deletions that
	// keep coming for longer are let through in pieces.
	SettleDeletes = 30 * time.Second
)

// pendingDeletes are deletions not yet shown to the engine.
type pendingDeletes struct {
	since   time.Time
	restore string // generation before the first of these deletions
	paths   []string
	total   int // files before the first of these deletions
}

// Guard protects one space.
type Guard struct {
	cfg   Config
	store *Store
	sc    Scanner
	hooks Hooks
	kick  chan struct{}

	op sync.Mutex // serializes polls, checkpoints and restores

	mu       sync.Mutex
	matcher  *manifest.Matcher
	cur      manifest.Manifest
	curGen   string
	hold     *Hold
	scanSubs map[string]bool
	scanAll  bool
	// pend collects small batches of deletions for a short while before the
	// engine may see them, so that one large delete that happens to span
	// two polls is still caught by the brake (see SettleDeletes)
	pend     *pendingDeletes
	ready    bool
	lastWalk time.Duration
	// lastFullWalk is how long listing the whole folder took last time
	lastFullWalk time.Duration
	watching     bool
	lastPoll     time.Time
	lastChange   time.Time
	lastPrune    time.Time
	err          string
	unprotected  []string
	gens, cps    int
}

// New opens the guard store of a space under dir (created if needed) and
// loads its last recorded state.
func New(dir string, cfg Config, sc Scanner, hooks Hooks) (*Guard, error) {
	if cfg.Limits == (Limits{}) {
		cfg.Limits = DefaultLimits
	}
	if cfg.Brake == (Brake{}) {
		cfg.Brake = DefaultBrake
	}
	st, err := OpenStore(dir, cfg.Limits)
	if err != nil {
		return nil, err
	}
	g := &Guard{cfg: cfg, store: st, sc: sc, hooks: hooks, kick: make(chan struct{}, 1),
		matcher: manifest.NewMatcher(cfg.Ignore), cur: manifest.Manifest{}, scanSubs: map[string]bool{}}
	gens := st.Generations()
	// The space moved to another folder that may hold other files: start
	// from a fresh baseline instead of treating the difference as edits.
	rootFile := filepath.Join(dir, "root")
	if b, err := os.ReadFile(rootFile); err != nil || string(b) != cfg.Root {
		_ = os.WriteFile(rootFile, []byte(cfg.Root), 0o600)
		if err == nil {
			gens = nil
			_ = os.Remove(filepath.Join(dir, "hold.json"))
		}
	}
	if len(gens) > 0 {
		last := gens[len(gens)-1]
		if m, err := st.Manifest(last.ID); err == nil {
			g.cur, g.curGen, g.lastChange = m, last.ID, last.Time
		}
	}
	g.countGens(st.Generations())
	for _, e := range g.cur.Sorted() {
		if e.IsFile() && e.SHA256 == "" {
			g.unprotected = append(g.unprotected, e.Path)
		}
	}
	if b, err := os.ReadFile(g.holdPath()); err == nil {
		var h Hold
		if json.Unmarshal(b, &h) == nil && h.Count > 0 {
			g.hold = &h
		}
	}
	return g, nil
}

func (g *Guard) holdPath() string { return filepath.Join(g.store.dir, "hold.json") }

func (g *Guard) countGens(gens []Generation) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.gens, g.cps = len(gens), 0
	for _, x := range gens {
		if x.Checkpoint() {
			g.cps++
		}
	}
}

// Folder is the guarded folder ID.
func (g *Guard) Folder() string { return g.cfg.FolderID }

// Root is the guarded folder's path.
func (g *Guard) Root() string { return g.cfg.Root }

// SetIgnore updates the ignore rules. Files that become ignored simply
// drop out of later generations; they never count as deletions.
func (g *Guard) SetIgnore(lines []string) {
	m := manifest.NewMatcher(lines)
	g.mu.Lock()
	g.matcher = m
	g.mu.Unlock()
}

// SetBrake changes the delete brake thresholds.
func (g *Guard) SetBrake(b Brake) {
	g.op.Lock()
	defer g.op.Unlock()
	if b != (Brake{}) {
		g.cfg.Brake = b
	}
}

// Kick asks the loop to poll right away.
func (g *Guard) Kick() {
	select {
	case g.kick <- struct{}{}:
	default:
	}
}

// FullEvery: while file notifications work, the whole folder is still
// listed this often (or 20 times the last full listing, if longer), in
// case the system dropped a notification.
var FullEvery = 10 * time.Minute

// Run polls until ctx is done. It returns an error when polling failed
// MaxFailures times in a row; the caller must then hand scanning back to
// the sync engine.
//
// Where the system reports file changes (FSEvents, inotify,
// ReadDirectoryChangesW), only the directories that changed are listed
// again; otherwise the whole folder is listed every few seconds.
func (g *Guard) Run(ctx context.Context) error {
	w, _ := watch.Start(g.cfg.Root, manifest.IsInternal)
	if w != nil {
		defer w.Close()
	}
	g.mu.Lock()
	g.watching = w != nil
	g.mu.Unlock()
	fails, full := 0, true
	var lastFull, lastPoll time.Time
	for {
		var err error
		if !full && w != nil {
			dirs, all := w.Take()
			full = all
			if !all {
				_, err = g.PollDirs(ctx, dirs)
			}
		}
		if full || w == nil {
			// take what piled up: the full listing covers it
			if w != nil {
				w.Take()
			}
			if _, err = g.Poll(ctx); err == nil {
				lastFull = time.Now()
			}
		}
		lastPoll = time.Now()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		full = false
		if err != nil {
			fails++
			if fails >= MaxFailures {
				return err
			}
			full = true // a failed partial listing may have missed something
		} else {
			fails = 0
		}
		g.mu.Lock()
		interval := max(MinInterval, 2*g.lastWalk)
		fullEvery := max(FullEvery, 20*g.lastFullWalk)
		g.mu.Unlock()
		if w == nil || full {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-g.kick:
				full = true
			case <-time.After(interval):
			}
			continue
		}
	wait:
		for {
			tick := time.NewTimer(MinInterval)
			select {
			case <-ctx.Done():
				tick.Stop()
				return ctx.Err()
			case <-g.kick:
				tick.Stop()
				full = true
				break wait
			case <-w.Changed():
				tick.Stop()
				// let a burst of changes settle, and don't list more often
				// than twice the time the last listing took
				g.mu.Lock()
				gap := max(time.Second, 2*g.lastWalk)
				g.mu.Unlock()
				if d := max(watchSettle, gap-time.Since(lastPoll)); !sleepCtx(ctx, d) {
					return ctx.Err()
				}
				// still changing (a large copy or delete under way): wait
				// for a quiet moment, so one batch lands in one listing
				for quiet := time.Now().Add(watchMaxSettle); time.Now().Before(quiet); {
					select {
					case <-w.Changed():
						if !sleepCtx(ctx, watchSettle) {
							return ctx.Err()
						}
						continue
					default:
					}
					break
				}
				break wait
			case <-tick.C:
				switch {
				case time.Since(lastFull) >= fullEvery:
					full = true
					break wait
				case w.Pending() || g.needsPoll():
					break wait
				}
			}
		}
	}
}

// watchSettle is how long the guard waits after a file notification for
// more changes to arrive before it lists the changed directories.
var watchSettle = 500 * time.Millisecond

// watchMaxSettle limits how long the guard waits for changes to stop.
var watchMaxSettle = 5 * time.Second

func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// needsPoll reports work that a later poll has to finish even when no
// file changed: deletions waiting to settle, scans to retry.
func (g *Guard) needsPoll() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.pend != nil || (g.hold == nil && (g.scanAll || len(g.scanSubs) > 0))
}

// Watching reports whether the guard learns about changes from the
// system's file notifications (instead of listing the folder repeatedly).
func (g *Guard) Watching() bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.watching
}

// Poll walks the folder once, records changes and lets the engine scan
// them (unless a batch is held). It reports whether something changed.
func (g *Guard) Poll(ctx context.Context) (bool, error) {
	return g.pollDirs(ctx, nil)
}

// PollDirs is Poll that lists only the given directories (relative, slash
// separated) again and keeps the rest of the folder as last seen.
func (g *Guard) PollDirs(ctx context.Context, dirs []string) (bool, error) {
	if dirs == nil {
		dirs = []string{}
	}
	return g.pollDirs(ctx, dirs)
}

func (g *Guard) pollDirs(ctx context.Context, dirs []string) (bool, error) {
	g.op.Lock()
	defer g.op.Unlock()
	gen, changed, err := g.pollIn(ctx, "", true, dirs)
	g.mu.Lock()
	g.lastPoll = time.Now()
	if err != nil {
		g.err = err.Error()
	} else {
		g.err = ""
	}
	g.mu.Unlock()
	if changed && g.hooks.OnChange != nil {
		g.hooks.OnChange(gen)
	}
	return changed, err
}

// ErrMarkerMissing means the folder lost its .stfolder marker (e.g. an
// unmounted disk): nothing is treated as deleted.
var ErrMarkerMissing = errors.New("folder marker .stfolder is missing")

// poll is one cycle; caller holds g.op. With force, a generation with that
// origin is recorded even when nothing changed.
func (g *Guard) poll(ctx context.Context, force string, scan bool) (Generation, bool, error) {
	return g.pollIn(ctx, force, scan, nil)
}

// pollIn is poll listing only dirs again (nil: the whole folder).
func (g *Guard) pollIn(ctx context.Context, force string, scan bool, dirs []string) (Generation, bool, error) {
	g.mu.Lock()
	matcher, cur, hold := g.matcher, g.cur, g.hold
	g.mu.Unlock()

	if cur.Files() > 0 {
		if _, err := os.Stat(filepath.Join(g.cfg.Root, ".stfolder")); err != nil {
			return Generation{}, false, ErrMarkerMissing
		}
	}
	start := time.Now()
	opt := manifest.Options{Matcher: matcher, Cache: cur}
	var next manifest.Manifest
	var err error
	if dirs == nil {
		next, err = manifest.Walk(g.cfg.Root, opt)
	} else {
		next, err = manifest.Refresh(g.cfg.Root, cur, dirs, opt)
	}
	if err != nil {
		return Generation{}, false, err
	}
	g.mu.Lock()
	g.lastWalk = time.Since(start)
	if dirs == nil {
		g.lastFullWalk = g.lastWalk
	}
	g.mu.Unlock()

	ch := manifest.Compare(cur, next, false)
	if ch.Empty() && force == "" {
		g.mu.Lock()
		g.ready = true
		g.pend = nil // nothing more was deleted: pending deletions may go
		g.mu.Unlock()
		if scan {
			g.flushScan(ctx)
		}
		g.maybePrune()
		return Generation{}, false, nil
	}

	// 1. keep a copy of every new or changed file
	for _, l := range [][]manifest.Entry{ch.Added, ch.Modified} {
		for _, e := range l {
			if !e.IsFile() {
				continue
			}
			next[e.Path] = g.storeFile(e)
		}
	}
	// refresh the entries' copies of the stored hashes for the change list
	changed := make([]manifest.Entry, 0, len(ch.Added)+len(ch.Modified))
	for _, l := range [][]manifest.Entry{ch.Added, ch.Modified} {
		for _, e := range l {
			changed = append(changed, next[e.Path])
		}
	}

	// 2. delete brake
	var newHold *Hold
	var morePart *HoldPart
	settle := false // keep the engine from seeing these deletions for now
	g.mu.Lock()
	pend := g.pend
	g.mu.Unlock()
	if hold == nil && !g.cfg.NoBrake {
		dels := deletedPaths(ch, matcher)
		total := cur.Files()
		all := dels
		if pend != nil {
			all, total = append(append([]string{}, pend.paths...), dels...), pend.total
		}
		newHold = g.checkBrake(ctx, all, total)
		switch {
		case newHold != nil:
		case len(dels) > 0 && (pend == nil || time.Since(pend.since) < SettleDeletes):
			settle = true
			if pend == nil {
				pend = &pendingDeletes{since: time.Now(), total: total}
			}
			pend.paths = all
		default:
			pend = nil // no new deletions (or waited long enough): let them go
		}
	} else if hold != nil && ch.DeletedFiles() > 0 {
		// already held: deletions keep accumulating in the same hold, so a
		// later "restore" brings them back too and "sync" lets them go
		if paths, mixed := g.localDeletions(ctx, ch, matcher); len(paths) > 0 {
			morePart = &HoldPart{Paths: paths, Mixed: mixed}
		}
	}

	// 3. record the new state
	origin := OriginAuto
	if force != "" {
		origin = force
	}
	if newHold != nil {
		origin = OriginBrake
	}
	gen, err := g.store.Record(Generation{Time: time.Now(), Origin: origin,
		Added: len(ch.Added), Modified: len(ch.Modified), Deleted: ch.DeletedFiles()}, next, changed)
	if err != nil {
		return Generation{}, false, fmt.Errorf("record generation: %w", err)
	}
	g.mu.Lock()
	prev := g.curGen // the state before this batch
	g.cur, g.curGen, g.lastChange, g.ready = next, gen.ID, gen.Time, true
	g.gens++
	g.unprotected = g.unprotected[:0]
	for _, e := range next.Sorted() {
		if e.IsFile() && e.SHA256 == "" {
			g.unprotected = append(g.unprotected, e.Path)
		}
	}
	for _, p := range ch.Paths() {
		g.scanSubs[p] = true
	}
	if newHold != nil {
		newHold.Restore = prev
		if g.pend != nil { // the deletions began in an earlier batch
			newHold.Restore = g.pend.restore
		}
		g.hold, g.pend = newHold, nil
	} else if g.hold == nil {
		if settle && g.pend == nil {
			pend.restore = prev
		}
		if settle {
			g.pend = pend
		} else {
			g.pend = nil
		}
	}
	if morePart != nil && g.hold != nil {
		morePart.Restore = prev
		g.hold.More = append(g.hold.More, *morePart)
		g.hold.Count += len(morePart.Paths)
	}
	g.mu.Unlock()
	if morePart != nil {
		g.saveHold()
	}

	if newHold != nil {
		g.saveHold()
		if g.hooks.OnHold != nil {
			g.hooks.OnHold(*newHold)
		}
	}
	// 4. only now may the engine see the change
	if scan && !settle {
		g.flushScan(ctx)
	}
	g.maybePrune()
	return gen, true, nil
}

// storeFile copies one file into the store and returns its entry with the
// content hash, or without hash when it could not be kept.
func (g *Guard) storeFile(e manifest.Entry) manifest.Entry {
	if e.Size > g.cfg.Limits.MaxFileSize {
		return e // tracked by size and time only: reported as unprotected
	}
	abs := filepath.Join(g.cfg.Root, filepath.FromSlash(e.Path))
	sha, _, err := g.store.Put(abs)
	if errors.Is(err, ErrQuota) {
		g.store.Prune(time.Now(), g.keepIDs()...)
		sha, _, err = g.store.Put(abs)
	}
	if err != nil {
		return e
	}
	// The file may have changed while it was copied: then the copy does
	// not belong to this size/time, so look at it again next time.
	if st, err := os.Lstat(abs); err != nil || st.Size() != e.Size || st.ModTime().UnixNano() != e.ModTime {
		e.ModTime = -1
		return e
	}
	e.SHA256 = sha
	return e
}

func (g *Guard) keepIDs() []string {
	g.mu.Lock()
	defer g.mu.Unlock()
	keep := []string{g.curGen}
	if g.hold != nil {
		keep = append(keep, g.hold.Restore)
	}
	return keep
}

// checkBrake decides whether a batch of deletions must be held. Deletions
// the engine already knows (they came from another computer) and files
// that merely became ignored do not count.
// deletedPaths lists the files of a batch that were deleted (not files that
// merely became ignored).
func deletedPaths(ch manifest.Change, matcher *manifest.Matcher) []string {
	var paths []string
	for _, e := range ch.Deleted {
		if !e.Dir && !matcher.Ignored(e.Path) {
			paths = append(paths, e.Path)
		}
	}
	return paths
}

func (g *Guard) checkBrake(ctx context.Context, paths []string, total int) *Hold {
	if !g.cfg.Brake.trips(len(paths), total) {
		return nil
	}
	// Ask the engine about a sample (all of them when there are few).
	step := max(1, len(paths)/100)
	checked, local := 0, 0
	var localPaths []string
	for i := 0; i < len(paths); i += step {
		checked++
		known, err := g.sc.KnownDeleted(ctx, g.cfg.FolderID, paths[i])
		if err != nil || !known {
			local++
			localPaths = append(localPaths, paths[i])
		}
	}
	estimate := local * len(paths) / max(1, checked)
	if !g.cfg.Brake.trips(estimate, total) {
		return nil
	}
	h := &Hold{Since: time.Now(), Count: estimate, Total: total, Paths: paths}
	if step == 1 {
		h.Paths, h.Count = localPaths, len(localPaths)
	} else if local < checked {
		h.Mixed = true // some deletions came from elsewhere: re-check on restore
	}
	return h
}

// localDeletions lists the deleted files of a batch that did not come from
// another computer. Every path is checked when there are few; otherwise a
// sample is checked, all paths are returned and mixed reports that the
// check must be repeated per path on restore.
func (g *Guard) localDeletions(ctx context.Context, ch manifest.Change, matcher *manifest.Matcher) (paths []string, mixed bool) {
	var all []string
	for _, e := range ch.Deleted {
		if !e.Dir && !matcher.Ignored(e.Path) {
			all = append(all, e.Path)
		}
	}
	if len(all) <= 200 {
		for _, p := range all {
			if known, err := g.sc.KnownDeleted(ctx, g.cfg.FolderID, p); err != nil || !known {
				paths = append(paths, p)
			}
		}
		return paths, false
	}
	return all, true
}

func (g *Guard) saveHold() {
	g.mu.Lock()
	h := g.hold
	g.mu.Unlock()
	if h == nil {
		_ = os.Remove(g.holdPath())
		return
	}
	b, _ := json.Marshal(h)
	_ = os.WriteFile(g.holdPath(), b, 0o600)
}

// flushScan asks the engine to scan what changed (nothing while held).
func (g *Guard) flushScan(ctx context.Context) {
	g.mu.Lock()
	if g.hold != nil || (!g.scanAll && len(g.scanSubs) == 0) {
		g.mu.Unlock()
		return
	}
	var subs []string
	if !g.scanAll && len(g.scanSubs) <= maxScanSubs {
		for p := range g.scanSubs {
			subs = append(subs, p)
		}
		sort.Strings(subs)
	}
	all := g.scanAll || subs == nil
	g.scanSubs, g.scanAll = map[string]bool{}, false
	g.mu.Unlock()
	if err := g.sc.Scan(ctx, g.cfg.FolderID, subs); err != nil {
		g.mu.Lock() // try again next round
		if all {
			g.scanAll = true
		}
		for _, p := range subs {
			g.scanSubs[p] = true
		}
		g.mu.Unlock()
	}
}

func (g *Guard) maybePrune() {
	g.mu.Lock()
	due := time.Since(g.lastPrune) >= pruneEvery
	if due {
		g.lastPrune = time.Now()
	}
	g.mu.Unlock()
	if due {
		g.Prune()
	}
}

// Prune applies the retention limits now.
func (g *Guard) Prune() {
	g.store.Prune(time.Now(), g.keepIDs()...)
	g.countGens(g.store.Generations())
}

// ---- hold ----

// Held returns the current hold, if any.
func (g *Guard) Held() *Hold {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.hold == nil {
		return nil
	}
	h := *g.hold
	return &h
}

// ErrNoHold means there is nothing to decide.
var ErrNoHold = errors.New("no deletions are held")

// ResolveHold applies the user's decision for a held batch.
func (g *Guard) ResolveHold(ctx context.Context, choice string) (*RestoreResult, error) {
	g.op.Lock()
	defer g.op.Unlock()
	h := g.Held()
	if h == nil {
		return nil, ErrNoHold
	}
	var res *RestoreResult
	switch choice {
	case ChoiceSync:
	case ChoiceRestore:
		parts := append([]HoldPart{{Restore: h.Restore, Paths: h.Paths, Mixed: h.Mixed}}, h.More...)
		for _, part := range parts {
			paths := part.Paths
			if part.Mixed { // leave deletions that came from other computers alone
				var local []string
				for _, p := range paths {
					if known, err := g.sc.KnownDeleted(ctx, g.cfg.FolderID, p); err != nil || !known {
						local = append(local, p)
					}
				}
				paths = local
			}
			if len(paths) == 0 {
				continue
			}
			r, err := g.restore(ctx, part.Restore, paths, false, true)
			if err != nil {
				return res, err
			}
			if res == nil {
				res = r
			} else {
				res.Restored = append(res.Restored, r.Restored...)
				res.Skipped = append(res.Skipped, r.Skipped...)
			}
		}
	default:
		return nil, fmt.Errorf("invalid choice %q", choice)
	}
	g.mu.Lock()
	g.hold = nil
	g.scanAll = true
	g.mu.Unlock()
	g.saveHold()
	if _, _, err := g.poll(ctx, "", true); err != nil {
		return res, err
	}
	g.flushScan(ctx)
	return res, nil
}

// ---- checkpoints ----

// Generations lists recorded generations, newest first.
func (g *Guard) Generations() []Generation {
	gens := g.store.Generations()
	sort.Slice(gens, func(i, j int) bool { return gens[i].ID > gens[j].ID })
	return gens
}

// Find resolves a generation by id, unique id prefix or label (the newest
// checkpoint with that label).
func (g *Guard) Find(ref string) (Generation, error) {
	ref = strings.TrimSpace(ref)
	gens := g.Generations()
	for _, x := range gens {
		if x.ID == ref {
			return x, nil
		}
	}
	for _, x := range gens {
		if x.Label != "" && x.Label == ref {
			return x, nil
		}
	}
	var hits []Generation
	for _, x := range gens {
		if ref != "" && strings.HasPrefix(x.ID, ref) {
			hits = append(hits, x)
		}
	}
	if len(hits) == 1 {
		return hits[0], nil
	}
	return Generation{}, fmt.Errorf("no checkpoint %q", ref)
}

// Checkpoint records the current state under a label.
func (g *Guard) Checkpoint(ctx context.Context, label, origin string) (Generation, error) {
	g.op.Lock()
	defer g.op.Unlock()
	if _, _, err := g.poll(ctx, "", true); err != nil {
		return Generation{}, err
	}
	if origin == "" {
		origin = OriginUser
	}
	g.mu.Lock()
	cur := g.cur
	g.mu.Unlock()
	gen, err := g.store.Record(Generation{Time: time.Now(), Label: strings.TrimSpace(label), Origin: origin}, cur, nil)
	if err != nil {
		return gen, err
	}
	g.mu.Lock()
	g.curGen = gen.ID
	g.gens++
	if gen.Checkpoint() {
		g.cps++
	}
	g.mu.Unlock()
	return gen, nil
}

// DeleteCheckpoint removes a generation (never the current state).
func (g *Guard) DeleteCheckpoint(ref string) error {
	g.op.Lock()
	defer g.op.Unlock()
	gen, err := g.Find(ref)
	if err != nil {
		return err
	}
	for _, k := range g.keepIDs() {
		if k == gen.ID {
			return errors.New("this generation is still needed")
		}
	}
	g.store.Delete(gen.ID)
	g.store.GC()
	g.countGens(g.store.Generations())
	return nil
}

// Diff compares a generation with the folder as it is now.
func (g *Guard) Diff(ctx context.Context, ref string) (Generation, manifest.Change, error) {
	gen, err := g.Find(ref)
	if err != nil {
		return gen, manifest.Change{}, err
	}
	g.op.Lock()
	defer g.op.Unlock()
	if _, _, err := g.poll(ctx, "", true); err != nil {
		return gen, manifest.Change{}, err
	}
	old, err := g.store.Manifest(gen.ID)
	if err != nil {
		return gen, manifest.Change{}, err
	}
	g.mu.Lock()
	cur := g.cur
	g.mu.Unlock()
	return gen, manifest.Compare(old, cur, true), nil
}

// Skip is a path a restore did not touch.
type Skip struct {
	Path   string `json:"path"`
	Reason string `json:"reason"` // not-stored | current-not-stored | type-conflict | error
}

// RestoreResult reports what a restore did.
type RestoreResult struct {
	Generation    string   `json:"generation"`
	BeforeRestore string   `json:"beforeRestore"` // restore this generation to undo
	Restored      []string `json:"restored"`
	Removed       []string `json:"removed"` // kept in the before-restore generation
	Skipped       []Skip   `json:"skipped"`
}

// Restore brings files back to the state of a generation. paths limits
// the restore to these files or folders (empty: everything). With
// removeNew, files that did not exist then are removed from the folder;
// their content is kept in the before-restore generation. Every restore
// first records that before-restore generation, so it can be undone.
func (g *Guard) Restore(ctx context.Context, ref string, paths []string, removeNew bool) (*RestoreResult, error) {
	for _, p := range paths {
		for _, part := range strings.Split(filepath.ToSlash(p), "/") {
			if part == ".." {
				return nil, fmt.Errorf("invalid path %q", p)
			}
		}
	}
	gen, err := g.Find(ref)
	if err != nil {
		return nil, err
	}
	g.op.Lock()
	defer g.op.Unlock()
	res, err := g.restore(ctx, gen.ID, paths, removeNew, false)
	if err != nil {
		return nil, err
	}
	_, _, err = g.poll(ctx, "", true) // record the restored state and let it sync
	return res, err
}

// restore does the work; caller holds g.op. It does not scan.
func (g *Guard) restore(ctx context.Context, genID string, paths []string, removeNew, onlyMissing bool) (*RestoreResult, error) {
	target, err := g.store.Manifest(genID)
	if err != nil {
		return nil, fmt.Errorf("cannot read generation %s: %w", genID, err)
	}
	before, _, err := g.poll(ctx, OriginBeforeRestore, false)
	if err != nil {
		return nil, err
	}
	res := &RestoreResult{Generation: genID, BeforeRestore: before.ID, Restored: []string{}, Removed: []string{}, Skipped: []Skip{}}
	g.mu.Lock()
	cur := g.cur
	g.mu.Unlock()

	for _, e := range target.Sorted() { // parents sort before children
		if !manifest.Under(e.Path, paths) {
			continue
		}
		now, exists := cur[e.Path]
		if onlyMissing && exists {
			continue
		}
		abs := filepath.Join(g.cfg.Root, filepath.FromSlash(e.Path))
		switch {
		case e.Dir:
			if exists && now.Dir {
				continue
			}
			if exists {
				res.Skipped = append(res.Skipped, Skip{e.Path, "type-conflict"})
				continue
			}
			if err := os.MkdirAll(abs, os.FileMode(e.Mode)|0o700); err != nil {
				res.Skipped = append(res.Skipped, Skip{e.Path, "error"})
			}
			continue
		case exists && now.Dir:
			res.Skipped = append(res.Skipped, Skip{e.Path, "type-conflict"})
			continue
		case exists && now.SHA256 == e.SHA256 && now.Link == e.Link:
			if now.Mode != e.Mode && e.IsFile() {
				_ = os.Chmod(abs, os.FileMode(e.Mode))
			}
			continue
		case exists && now.SHA256 == "":
			// the current file has no copy: overwriting it would lose it
			res.Skipped = append(res.Skipped, Skip{e.Path, "current-not-stored"})
			continue
		}
		if err := g.writeEntry(abs, e); err != nil {
			reason := "error"
			if errors.Is(err, errNotStored) {
				reason = "not-stored"
			}
			res.Skipped = append(res.Skipped, Skip{e.Path, reason})
			continue
		}
		res.Restored = append(res.Restored, e.Path)
	}

	if removeNew {
		var dirs []string
		for _, e := range cur.Sorted() {
			if _, ok := target[e.Path]; ok || !manifest.Under(e.Path, paths) {
				continue
			}
			if e.Dir {
				dirs = append(dirs, e.Path)
				continue
			}
			if e.SHA256 == "" {
				res.Skipped = append(res.Skipped, Skip{e.Path, "current-not-stored"})
				continue
			}
			if err := os.Remove(filepath.Join(g.cfg.Root, filepath.FromSlash(e.Path))); err == nil {
				res.Removed = append(res.Removed, e.Path)
			}
		}
		for i := len(dirs) - 1; i >= 0; i-- { // children first; only empty folders go
			_ = os.Remove(filepath.Join(g.cfg.Root, filepath.FromSlash(dirs[i])))
		}
	}
	return res, nil
}

var errNotStored = errors.New("content not stored")

// writeEntry writes a file or symlink atomically: a temporary file the
// sync engine ignores, then rename over the target.
func (g *Guard) writeEntry(abs string, e manifest.Entry) error {
	if err := os.MkdirAll(filepath.Dir(abs), 0o755); err != nil {
		return err
	}
	tmp := filepath.Join(filepath.Dir(abs), manifest.TempName(filepath.Base(abs)))
	defer os.Remove(tmp)
	if e.Link != "" {
		if err := os.Symlink(filepath.FromSlash(e.Link), tmp); err != nil {
			return err
		}
		return os.Rename(tmp, abs)
	}
	if e.SHA256 == "" || !g.store.Has(e.SHA256) {
		return errNotStored
	}
	src, err := g.store.Open(e.SHA256)
	if err != nil {
		return errNotStored
	}
	defer src.Close()
	mode := os.FileMode(e.Mode)
	if mode == 0 {
		mode = 0o644
	}
	dst, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = io.Copy(dst, src)
	if serr := dst.Sync(); err == nil {
		err = serr
	}
	if cerr := dst.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	_ = os.Chmod(tmp, mode)
	mt := time.Unix(0, e.ModTime)
	_ = os.Chtimes(tmp, mt, mt) // same time as before: the engine sees no change
	return os.Rename(tmp, abs)
}

// ---- history ----

// FileVersion is a stored older content of a file.
type FileVersion struct {
	Path       string    `json:"path"`
	Generation string    `json:"generation"`
	Time       time.Time `json:"time"` // when the guard recorded this content
	ModTime    time.Time `json:"modTime"`
	Size       int64     `json:"size"`
}

// History lists, per path, every stored content that differs from the
// file as it is now (deleted files included), newest first.
func (g *Guard) History() map[string][]FileVersion {
	gens := g.store.Generations() // oldest first
	g.mu.Lock()
	cur := g.cur
	g.mu.Unlock()
	out := map[string][]FileVersion{}
	seen := map[string]bool{}
	add := func(gen Generation, e manifest.Entry) {
		if !e.IsFile() || e.SHA256 == "" || cur[e.Path].SHA256 == e.SHA256 || seen[e.Path+"\x00"+e.SHA256] {
			return
		}
		seen[e.Path+"\x00"+e.SHA256] = true
		out[e.Path] = append(out[e.Path], FileVersion{Path: e.Path, Generation: gen.ID, Time: gen.Time,
			ModTime: time.Unix(0, e.ModTime), Size: e.Size})
	}
	for i := len(gens) - 1; i >= 0; i-- {
		if es, err := g.store.Changed(gens[i].ID); err == nil {
			for _, e := range es {
				add(gens[i], e)
			}
		}
	}
	if len(gens) > 0 { // the oldest generation still has everything of its time
		if m, err := g.store.Manifest(gens[0].ID); err == nil {
			for _, e := range m.Sorted() {
				add(gens[0], e)
			}
		}
	}
	return out
}

// ---- status ----

// Status is what the UI and agents see.
type Status struct {
	Ready             bool      `json:"ready"`
	Held              bool      `json:"held"`
	HoldSince         time.Time `json:"holdSince,omitempty"`
	HoldCount         int       `json:"holdCount,omitempty"`
	HoldTotal         int       `json:"holdTotal,omitempty"`
	HoldSample        []string  `json:"holdSample,omitempty"`
	StorageBytes      int64     `json:"storageBytes"`
	Quota             int64     `json:"quota"`
	MaxFileSize       int64     `json:"maxFileSize"`
	Files             int       `json:"files"`
	Unprotected       int       `json:"unprotected"`
	UnprotectedSample []string  `json:"unprotectedSample,omitempty"`
	Generations       int       `json:"generations"`
	Checkpoints       int       `json:"checkpoints"`
	LastPoll          time.Time `json:"lastPoll"`
	// Watching: changes come from the system's file notifications
	Watching   bool      `json:"watching"`
	LastChange time.Time `json:"lastChange"`
	Error      string    `json:"error,omitempty"`
	Brake      Brake     `json:"brake"`
}

// Status returns a snapshot.
func (g *Guard) Status() Status {
	g.mu.Lock()
	defer g.mu.Unlock()
	s := Status{Ready: g.ready, StorageBytes: g.store.Used(), Quota: g.cfg.Limits.Quota, MaxFileSize: g.cfg.Limits.MaxFileSize,
		Files: g.cur.Files(), Unprotected: len(g.unprotected), Generations: g.gens, Checkpoints: g.cps,
		LastPoll: g.lastPoll, LastChange: g.lastChange, Error: g.err, Brake: g.cfg.Brake, Watching: g.watching}
	if len(g.unprotected) > 0 {
		s.UnprotectedSample = append([]string{}, g.unprotected[:min(10, len(g.unprotected))]...)
	}
	if g.hold != nil {
		s.Held, s.HoldSince, s.HoldCount, s.HoldTotal, s.HoldSample = true, g.hold.Since, g.hold.Count, g.hold.Total, g.hold.Sample(10)
	}
	return s
}

// LastChange is when the guard last recorded a change.
func (g *Guard) LastChange() time.Time {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.lastChange
}
