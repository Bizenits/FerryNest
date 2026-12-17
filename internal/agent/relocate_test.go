package agent

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCopyTreeKeepsContentAndTimes(t *testing.T) {
	src := filepath.Join(t.TempDir(), "src")
	_ = os.MkdirAll(filepath.Join(src, "a", "b"), 0o755)
	f := filepath.Join(src, "a", "b", "x.txt")
	_ = os.WriteFile(f, []byte("hello"), 0o644)
	mt := time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
	_ = os.Chtimes(f, mt, mt)
	_ = os.Symlink("b/x.txt", filepath.Join(src, "a", "link"))
	dst := filepath.Join(t.TempDir(), "dst")
	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(dst, "a", "b", "x.txt"))
	if err != nil || string(b) != "hello" {
		t.Fatalf("content %q %v", b, err)
	}
	st, _ := os.Stat(filepath.Join(dst, "a", "b", "x.txt"))
	if !st.ModTime().Equal(mt) {
		t.Fatalf("mtime not kept: %v", st.ModTime())
	}
	if l, err := os.Readlink(filepath.Join(dst, "a", "link")); err != nil || l != "b/x.txt" {
		t.Fatalf("symlink %q %v", l, err)
	}
}

func TestMoveDirIntoEmptyTarget(t *testing.T) {
	root := t.TempDir()
	src, dst := filepath.Join(root, "old"), filepath.Join(root, "new", "space")
	_ = os.MkdirAll(src, 0o755)
	_ = os.WriteFile(filepath.Join(src, "f"), []byte("1"), 0o644)
	_ = os.MkdirAll(dst, 0o755) // empty target is fine
	if err := moveDir(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, "f")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(src); !os.IsNotExist(err) {
		t.Fatal("source should be gone")
	}
}

func TestETA(t *testing.T) {
	if eta(0, 0) != 0 || eta(100, 0) != -1 || eta(10<<20, 1<<20) != 10 {
		t.Fatal("eta")
	}
}
