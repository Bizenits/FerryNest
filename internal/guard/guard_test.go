package guard

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"
)

type fakeEngine struct {
	mu      sync.Mutex
	scans   [][]string
	known   map[string]bool // paths the engine already knows as deleted
	scanErr error
}

func (f *fakeEngine) Scan(_ context.Context, _ string, subs []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.scanErr != nil {
		return f.scanErr
	}
	if subs == nil {
		subs = []string{"*"}
	}
	f.scans = append(f.scans, subs)
	return nil
}

func (f *fakeEngine) KnownDeleted(_ context.Context, _, p string) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.known[p], nil
}

func (f *fakeEngine) scanCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.scans)
}

func put(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	// make every write visible to a stat-only walk, even within the same
	// timestamp tick
	bump := time.Now().Add(time.Duration(len(content)+1) * time.Millisecond)
	_ = os.Chtimes(p, bump, bump)
}

func read(t *testing.T, root, rel string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "<missing>"
	}
	return string(b)
}

func setup(t *testing.T, files int) (*Guard, *fakeEngine, string, *[]Hold) {
	t.Helper()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".stfolder"), 0o755)
	for i := 0; i < files; i++ {
		put(t, root, fmt.Sprintf("docs/f%03d.txt", i), fmt.Sprintf("file %d", i))
	}
	put(t, root, "node_modules/x.js", "ignored")
	eng := &fakeEngine{known: map[string]bool{}}
	var holds []Hold
	g, err := New(t.TempDir(), Config{FolderID: "os-1", Root: root, Ignore: []string{"(?d)node_modules"}},
		eng, Hooks{OnHold: func(h Hold) { holds = append(holds, h) }})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := g.Poll(context.Background()); err != nil {
		t.Fatal(err)
	}
	return g, eng, root, &holds
}

func TestGenerationsAndHistory(t *testing.T) {
	ctx := context.Background()
	g, eng, root, _ := setup(t, 3)
	if n := len(g.Generations()); n != 1 {
		t.Fatalf("initial generation: %d", n)
	}
	if st := g.Status(); !st.Ready || st.Files != 3 || st.Unprotected != 0 {
		t.Fatalf("status: %+v", st)
	}
	scans := eng.scanCount()
	// nothing changed → no generation, no scan
	if changed, _ := g.Poll(ctx); changed || len(g.Generations()) != 1 || eng.scanCount() != scans {
		t.Fatal("unchanged folder must not record anything")
	}
	// an agent overwrites a file: the old content stays restorable
	put(t, root, "docs/f001.txt", "overwritten by agent")
	if changed, err := g.Poll(ctx); !changed || err != nil {
		t.Fatal("change not detected", err)
	}
	if len(g.Generations()) != 2 {
		t.Fatal("no generation for the change")
	}
	last := eng.scans[len(eng.scans)-1]
	if len(last) != 1 || last[0] != "docs/f001.txt" {
		t.Fatalf("engine must scan only the changed path after storing it: %v", last)
	}
	h := g.History()["docs/f001.txt"]
	if len(h) != 1 || h[0].Size != int64(len("file 1")) {
		t.Fatalf("history: %+v", h)
	}
	res, err := g.Restore(ctx, h[0].Generation, []string{"docs/f001.txt"}, false)
	if err != nil || len(res.Restored) != 1 {
		t.Fatalf("restore: %+v %v", res, err)
	}
	if read(t, root, "docs/f001.txt") != "file 1" {
		t.Fatal("old content not restored")
	}
	// the overwritten version is now history too (kept by before-restore)
	if h := g.History()["docs/f001.txt"]; len(h) != 1 || h[0].Size != int64(len("overwritten by agent")) {
		t.Fatalf("before-restore content missing from history: %+v", h)
	}
	if _, err := os.Stat(filepath.Join(root, ".syncthing.f001.txt.tmp")); err == nil {
		t.Fatal("temporary file left behind")
	}
}

func TestCheckpointRestoreAndUndo(t *testing.T) {
	ctx := context.Background()
	g, _, root, _ := setup(t, 3)
	cp, err := g.Checkpoint(ctx, "before refactor", OriginAgentPrefix+"claude")
	if err != nil || !cp.Checkpoint() || cp.Origin != "agent:claude" {
		t.Fatalf("checkpoint: %+v %v", cp, err)
	}
	put(t, root, "docs/f000.txt", "changed")
	os.Remove(filepath.Join(root, "docs/f002.txt"))
	put(t, root, "new/notes.md", "new file")

	_, diff, err := g.Diff(ctx, "before refactor")
	if err != nil {
		t.Fatal(err)
	}
	if len(diff.Modified) != 1 || len(diff.Deleted) != 1 || diff.Added[len(diff.Added)-1].Path != "new/notes.md" {
		t.Fatalf("diff: %+v", diff)
	}

	res, err := g.Restore(ctx, cp.ID, nil, true)
	if err != nil {
		t.Fatal(err)
	}
	if read(t, root, "docs/f000.txt") != "file 0" || read(t, root, "docs/f002.txt") != "file 2" {
		t.Fatal("files not restored")
	}
	if read(t, root, "new/notes.md") != "<missing>" || len(res.Removed) != 1 {
		t.Fatalf("remove_new must remove files that did not exist: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(root, "new")); err == nil {
		t.Fatal("empty new folder should be removed")
	}
	if read(t, root, "node_modules/x.js") != "ignored" {
		t.Fatal("ignored files must never be touched")
	}
	before, err := g.Find(res.BeforeRestore)
	if err != nil || before.Origin != OriginBeforeRestore {
		t.Fatalf("before-restore generation: %+v %v", before, err)
	}
	// undo: restore the before-restore generation
	if _, err := g.Restore(ctx, before.ID, nil, true); err != nil {
		t.Fatal(err)
	}
	if read(t, root, "new/notes.md") != "new file" || read(t, root, "docs/f000.txt") != "changed" || read(t, root, "docs/f002.txt") != "<missing>" {
		t.Fatal("undo did not bring back the state before the restore")
	}
	if _, err := g.Restore(ctx, cp.ID, []string{"../etc"}, false); err == nil {
		t.Fatal("paths outside the space must be refused")
	}
}

func TestDeleteBrakeSync(t *testing.T) {
	ctx := context.Background()
	g, eng, root, holds := setup(t, 60)
	scans := eng.scanCount()
	for i := 0; i < 55; i++ {
		os.Remove(filepath.Join(root, fmt.Sprintf("docs/f%03d.txt", i)))
	}
	g.Poll(ctx)
	h := g.Held()
	if h == nil || h.Count != 55 || len(*holds) != 1 {
		t.Fatalf("55 deletions must be held: %+v", h)
	}
	if eng.scanCount() != scans {
		t.Fatal("the engine must not scan while deletions are held")
	}
	if gens := g.Generations(); gens[0].Origin != OriginBrake {
		t.Fatalf("brake generation: %+v", gens[0])
	}
	// further edits are still recorded, but nothing is scanned
	put(t, root, "docs/f059.txt", "edit while held")
	g.Poll(ctx)
	if eng.scanCount() != scans || len(*holds) != 1 {
		t.Fatal("still held: no scan, no second hold")
	}
	if _, err := g.ResolveHold(ctx, ChoiceSync); err != nil {
		t.Fatal(err)
	}
	if g.Held() != nil || eng.scanCount() == scans {
		t.Fatal("sync must release the hold and scan")
	}
	if read(t, root, "docs/f000.txt") != "<missing>" {
		t.Fatal("sync must keep the deletions")
	}
}

func TestDeleteBrakeRestore(t *testing.T) {
	ctx := context.Background()
	g, eng, root, _ := setup(t, 20)
	// 25 % of 20 files = 5; at least 10 files → 10 deletions trip the brake
	for i := 0; i < 10; i++ {
		os.Remove(filepath.Join(root, fmt.Sprintf("docs/f%03d.txt", i)))
	}
	put(t, root, "docs/new.txt", "made while deleting")
	g.Poll(ctx)
	if g.Held() == nil {
		t.Fatal("50 % deleted must be held")
	}
	res, err := g.ResolveHold(ctx, ChoiceRestore)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Restored) != 10 || g.Held() != nil {
		t.Fatalf("restore: %+v", res)
	}
	for i := 0; i < 10; i++ {
		if read(t, root, fmt.Sprintf("docs/f%03d.txt", i)) != fmt.Sprintf("file %d", i) {
			t.Fatalf("f%03d not restored", i)
		}
	}
	if read(t, root, "docs/new.txt") != "made while deleting" {
		t.Fatal("restore of a hold must not remove other changes")
	}
	// restored files keep their old time: nothing to sync besides new.txt
	before := eng.scanCount()
	if changed, _ := g.Poll(ctx); changed || eng.scanCount() != before {
		t.Fatal("restored state should already be recorded")
	}
	if _, err := g.ResolveHold(ctx, ChoiceSync); err != ErrNoHold {
		t.Fatal("nothing left to resolve")
	}
}

func TestBrakeIgnoresRemoteAndSmallDeletes(t *testing.T) {
	ctx := context.Background()
	g, _, root, _ := setup(t, 8)
	// deleting 3 of 8 (37 %) but fewer than 10 files: not held
	for i := 0; i < 3; i++ {
		os.Remove(filepath.Join(root, fmt.Sprintf("docs/f%03d.txt", i)))
	}
	g.Poll(ctx)
	if g.Held() != nil {
		t.Fatal("small deletions in a small space must not be held")
	}

	g2, eng2, root2, _ := setup(t, 60)
	for i := 0; i < 55; i++ {
		p := fmt.Sprintf("docs/f%03d.txt", i)
		eng2.known[p] = true // deleted by another computer, already in the engine's index
		os.Remove(filepath.Join(root2, p))
	}
	g2.Poll(ctx)
	if g2.Held() != nil {
		t.Fatal("deletions that came from other computers must not be held")
	}

	g3, _, root3, _ := setup(t, 60)
	g3.SetIgnore([]string{"(?d)node_modules", "docs"})
	g3.Poll(ctx)
	if g3.Held() != nil {
		t.Fatal("files that became ignored are not deletions")
	}
	_ = root3
}

func TestHoldSurvivesRestart(t *testing.T) {
	ctx := context.Background()
	g, eng, root, _ := setup(t, 60)
	for i := 0; i < 60; i++ {
		os.Remove(filepath.Join(root, fmt.Sprintf("docs/f%03d.txt", i)))
	}
	g.Poll(ctx)
	if g.Held() == nil {
		t.Fatal("not held")
	}
	g2, err := New(g.store.dir, g.cfg, eng, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	if h := g2.Held(); h == nil || h.Count != 60 {
		t.Fatal("hold must be persisted")
	}
	if _, err := g2.ResolveHold(ctx, ChoiceRestore); err != nil {
		t.Fatal(err)
	}
	if read(t, root, "docs/f059.txt") != "file 59" {
		t.Fatal("restore after restart")
	}
}

func TestRunFailsWhenFolderDisappears(t *testing.T) {
	MinInterval = 5 * time.Millisecond
	defer func() { MinInterval = 5 * time.Second }()
	g, _, root, _ := setup(t, 2)
	os.RemoveAll(filepath.Join(root, ".stfolder"))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := g.Run(ctx)
	if err != ErrMarkerMissing {
		t.Fatalf("Run must give up so the engine's watcher takes over: %v", err)
	}
	if g.Held() != nil {
		t.Fatal("a missing folder is not a deletion")
	}
	if g.Status().Error == "" {
		t.Fatal("error not reported")
	}
}

func TestScanRetriedAfterEngineError(t *testing.T) {
	ctx := context.Background()
	g, eng, root, _ := setup(t, 2)
	eng.scanErr = fmt.Errorf("engine down")
	put(t, root, "a.txt", "x")
	g.Poll(ctx)
	eng.scanErr = nil
	n := eng.scanCount()
	g.Poll(ctx) // nothing changed, but the missed scan is retried
	if eng.scanCount() != n+1 {
		t.Fatal("failed scan not retried")
	}
}

func TestLimitsQuotaAndGC(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	os.MkdirAll(filepath.Join(root, ".stfolder"), 0o755)
	put(t, root, "big.bin", strings.Repeat("x", 2000))
	put(t, root, "small.txt", "s")
	eng := &fakeEngine{known: map[string]bool{}}
	lim := Limits{MaxFileSize: 1000, Quota: 1 << 20, KeepAuto: time.Hour, MaxGenerations: 3, KeepLabeled: 2 * time.Hour}
	g, err := New(t.TempDir(), Config{FolderID: "f", Root: root, Limits: lim}, eng, Hooks{})
	if err != nil {
		t.Fatal(err)
	}
	g.Poll(ctx)
	st := g.Status()
	if st.Unprotected != 1 || st.UnprotectedSample[0] != "big.bin" {
		t.Fatalf("large file must be reported as unprotected: %+v", st)
	}
	if _, err := g.Checkpoint(ctx, "keep me", OriginUser); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		put(t, root, "small.txt", strings.Repeat("v", i+2))
		g.Poll(ctx)
	}
	g.Prune()
	gens := g.Generations()
	labeled := 0
	for _, x := range gens {
		if x.Checkpoint() {
			labeled++
		}
	}
	if len(gens) > 3 || labeled != 1 {
		t.Fatalf("retention: %d generations, %d labeled", len(gens), labeled)
	}
	// content of dropped generations is collected; the checkpoint's stays
	objs := countObjects(t, g)
	if objs > 4 {
		t.Fatalf("unreferenced objects not collected: %d", objs)
	}
	if _, err := g.Restore(ctx, "keep me", []string{"small.txt"}, false); err != nil || read(t, root, "small.txt") != "s" {
		t.Fatal("labeled checkpoint content must survive GC")
	}
	// quota: nothing more fits → new content is reported unprotected
	g.store.limits.Quota, g.cfg.Limits.Quota = 10, 10
	put(t, root, "more.txt", "does not fit")
	g.Poll(ctx)
	if st := g.Status(); st.Unprotected < 2 {
		t.Fatalf("over quota: %+v", st)
	}
	// old unlabeled generations expire, old checkpoints too
	g.store.Prune(time.Now().Add(3*time.Hour), g.curGen)
	if n := len(g.store.Generations()); n != 1 {
		t.Fatalf("expired generations kept: %d", n)
	}
}

func countObjects(t *testing.T, g *Guard) int {
	var n []string
	filepath.Walk(filepath.Join(g.store.dir, "objects"), func(p string, i os.FileInfo, err error) error {
		if err == nil && !i.IsDir() {
			n = append(n, p)
		}
		return nil
	})
	sort.Strings(n)
	return len(n)
}

func TestDeletionsDuringHoldAreRestoredToo(t *testing.T) {
	ctx := context.Background()
	g, _, root, _ := setup(t, 80)
	for i := 0; i < 60; i++ {
		os.Remove(filepath.Join(root, fmt.Sprintf("docs/f%03d.txt", i)))
	}
	g.Poll(ctx)
	if g.Held() == nil {
		t.Fatal("not held")
	}
	// the agent keeps deleting while the user has not answered
	put(t, root, "docs/new.txt", "fresh")
	g.Poll(ctx)
	for i := 60; i < 70; i++ {
		os.Remove(filepath.Join(root, fmt.Sprintf("docs/f%03d.txt", i)))
	}
	os.Remove(filepath.Join(root, "docs/new.txt"))
	g.Poll(ctx)
	if h := g.Held(); h == nil || h.Count != 71 {
		t.Fatalf("later deletions must join the hold: %+v", h)
	}
	if _, err := g.ResolveHold(ctx, ChoiceRestore); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"docs/f000.txt", "docs/f065.txt", "docs/new.txt"} {
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Fatalf("%s not restored: %v", p, err)
		}
	}
}

func TestDeleteSpanningTwoPollsIsHeld(t *testing.T) {
	ctx := context.Background()
	g, eng, root, _ := setup(t, 200)
	before := eng.scanCount()
	// a large delete that a poll happens to cut in two
	for i := 0; i < 20; i++ {
		os.Remove(filepath.Join(root, fmt.Sprintf("docs/f%03d.txt", i)))
	}
	g.Poll(ctx)
	if g.Held() != nil {
		t.Fatal("20 of 200 alone must not trip the brake")
	}
	if eng.scanCount() != before {
		t.Fatal("deletions below the threshold must wait before the engine sees them")
	}
	for i := 20; i < 60; i++ {
		os.Remove(filepath.Join(root, fmt.Sprintf("docs/f%03d.txt", i)))
	}
	g.Poll(ctx)
	h := g.Held()
	if h == nil || h.Count != 60 {
		t.Fatalf("both parts together must be held: %+v", h)
	}
	if eng.scanCount() != before {
		t.Fatal("held deletions must not reach the engine")
	}
	if _, err := g.ResolveHold(ctx, ChoiceRestore); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"docs/f000.txt", "docs/f059.txt"} {
		if _, err := os.Stat(filepath.Join(root, p)); err != nil {
			t.Fatalf("%s not restored", p)
		}
	}
}

func TestSmallDeleteGoesOutOnceSettled(t *testing.T) {
	ctx := context.Background()
	g, eng, root, _ := setup(t, 20)
	before := eng.scanCount()
	os.Remove(filepath.Join(root, "docs/f000.txt"))
	g.Poll(ctx)
	if eng.scanCount() != before {
		t.Fatal("a fresh deletion waits one quiet poll")
	}
	g.Poll(ctx) // nothing new
	if eng.scanCount() != before+1 || g.Held() != nil {
		t.Fatalf("a settled small deletion must reach the engine (scans %d)", eng.scanCount()-before)
	}

	// deletions that keep trickling in are let through after SettleDeletes
	old := SettleDeletes
	SettleDeletes = 0
	defer func() { SettleDeletes = old }()
	os.Remove(filepath.Join(root, "docs/f001.txt"))
	g.Poll(ctx)
	os.Remove(filepath.Join(root, "docs/f002.txt"))
	g.Poll(ctx)
	if eng.scanCount() < before+2 {
		t.Fatal("trickling deletions must not be held back forever")
	}
}
