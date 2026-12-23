package watch

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

func TestWatchReportsChangedDirs(t *testing.T) {
	root := t.TempDir()
	_ = os.MkdirAll(filepath.Join(root, "a", "b"), 0o755)
	_ = os.MkdirAll(filepath.Join(root, "c"), 0o755)
	w, err := Start(root, func(rel string) bool { return strings.HasSuffix(rel, ".tmp") })
	if err != nil {
		t.Skipf("no file notifications here: %v", err)
	}
	defer w.Close()
	time.Sleep(200 * time.Millisecond)
	_ = os.WriteFile(filepath.Join(root, "a", "b", "f.txt"), []byte("x"), 0o644)
	_ = os.WriteFile(filepath.Join(root, "c", "g.tmp"), []byte("x"), 0o644) // skipped
	select {
	case <-w.Changed():
	case <-time.After(5 * time.Second):
		t.Fatal("no change signaled")
	}
	time.Sleep(300 * time.Millisecond)
	dirs, full := w.Take()
	sort.Strings(dirs)
	if full || len(dirs) != 1 || dirs[0] != "a/b" {
		t.Fatalf("dirs=%v full=%v", dirs, full)
	}
	_ = os.WriteFile(filepath.Join(root, "top.txt"), []byte("x"), 0o644)
	deadline := time.Now().Add(5 * time.Second)
	for !w.Pending() && time.Now().Before(deadline) {
		time.Sleep(50 * time.Millisecond)
	}
	if dirs, full := w.Take(); full || len(dirs) != 1 || dirs[0] != "" {
		t.Fatalf("a change at the top level is the root directory: %v %v", dirs, full)
	}
}
