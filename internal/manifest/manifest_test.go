package manifest

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/ignore"
)

func TestMatcher(t *testing.T) {
	m := NewMatcher(append(ignore.Render([]string{"node", "python"}, "/data\n*.log\n!keep.log\n(?i)SECRET*\nbuild/**/cache\n"),
		"// comment", ""))
	cases := map[string]bool{
		"node_modules":                 true,
		"node_modules/x/index.js":      true,
		"a/b/node_modules/y.js":        true,
		"src/main.py":                  false,
		"src/__pycache__/m.pyc":        true,
		"x.pyc":                        true,
		"data":                         true,
		"data/a.csv":                   true,
		"sub/data/a.csv":               false, // anchored
		"app.log":                      true,
		"logs/app.log":                 true,
		"keep.log":                     true, // "*.log" comes first: first match wins
		"secret.txt":                   true, // (?i)
		"SECRET.txt":                   true,
		"build/cache":                  true, // **/ matches zero directories
		"build/a/b/cache/x":            true,
		"README.md":                    false,
		".DS_Store":                    true,
		"photos/.DS_Store":             true,
		"._foo":                        true,
		".stfolder":                    true,
		".stversions/a~20200101.txt":   true,
		"sub/.stignore":                false, // only at the root
		".stignore":                    true,
		"dir/.syncthing.a.txt.tmp":     true,
		"~syncthing~a.txt.tmp":         true,
		"file?.txt":                    false,
		"report.part":                  true,
		"node_modules_backup/index.js": false,
	}
	for p, want := range cases {
		if got := m.Ignored(p); got != want {
			t.Errorf("Ignored(%q) = %v, want %v", p, got, want)
		}
	}
	// negation before the broader pattern re-includes
	m2 := NewMatcher([]string{"!important.tmp", "*.tmp", "file?.txt", "[ab]x"})
	if m2.Ignored("important.tmp") || !m2.Ignored("other.tmp") || !m2.Ignored("file1.txt") || m2.Ignored("file12.txt") ||
		!m2.Ignored("ax") || m2.Ignored("cx") {
		t.Error("negation / ? / class handling")
	}
}

func write(t *testing.T, root, rel, content string) {
	t.Helper()
	p := filepath.Join(root, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestWalkCacheAndDigest(t *testing.T) {
	root := t.TempDir()
	write(t, root, "a.txt", "hello")
	write(t, root, "src/b.go", "package b")
	write(t, root, "node_modules/x/i.js", "junk")
	write(t, root, ".stversions/old.txt", "old")
	write(t, root, ".stfolder/.keep", "")
	write(t, root, "src/.syncthing.c.go.tmp", "partial")
	os.MkdirAll(filepath.Join(root, "empty"), 0o755)
	mt := NewMatcher(ignore.Render([]string{"node"}, ""))

	m, err := Walk(root, Options{Matcher: mt, Hash: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"a.txt", "src", "src/b.go", "empty"} {
		if _, ok := m[p]; !ok {
			t.Errorf("missing %s", p)
		}
	}
	for _, p := range []string{"node_modules", "node_modules/x/i.js", ".stversions/old.txt", ".stfolder", "src/.syncthing.c.go.tmp"} {
		if _, ok := m[p]; ok {
			t.Errorf("%s must be skipped", p)
		}
	}
	if m.Files() != 2 || m["a.txt"].SHA256 == "" || m["src"].SHA256 != "" {
		t.Fatalf("entries: %+v", m)
	}
	d1, err := Digest(m)
	if err != nil {
		t.Fatal(err)
	}

	// The cache is used for unchanged files: poison the cached hash and
	// check that it is reused instead of re-reading the file.
	cache := Manifest{}
	for k, v := range m {
		cache[k] = v
	}
	e := cache["a.txt"]
	e.SHA256 = "cached"
	cache["a.txt"] = e
	m2, _ := Walk(root, Options{Matcher: mt, Hash: true, Cache: cache})
	if m2["a.txt"].SHA256 != "cached" {
		t.Fatal("cache not used for unchanged file")
	}
	// a changed file is rehashed
	write(t, root, "a.txt", "hello!")
	os.Chtimes(filepath.Join(root, "a.txt"), time.Now().Add(time.Minute), time.Now().Add(time.Minute))
	m3, _ := Walk(root, Options{Matcher: mt, Hash: true, Cache: cache})
	if m3["a.txt"].SHA256 == "cached" || m3["a.txt"].SHA256 == m["a.txt"].SHA256 {
		t.Fatal("changed file not rehashed")
	}
	d3, _ := Digest(m3)
	if d3 == d1 {
		t.Fatal("digest must change with content")
	}
	// stat-only walk: no hashes, Digest refuses
	m4, _ := Walk(root, Options{Matcher: mt})
	if _, err := Digest(m4); err != ErrNotHashed {
		t.Fatal("digest of unhashed manifest must fail")
	}
	// same content elsewhere (different times, extra ignored files) → same digest
	other := t.TempDir()
	write(t, other, "a.txt", "hello!")
	write(t, other, "src/b.go", "package b")
	write(t, other, "node_modules/y.js", "ignored")
	mo, _ := Walk(other, Options{Matcher: mt, Hash: true})
	if d, _ := Digest(mo); d != d3 {
		t.Fatal("same content must give the same digest")
	}

	c := Compare(m, m3, false)
	if len(c.Modified) != 1 || c.Modified[0].Path != "a.txt" || len(c.Added)+len(c.Deleted) != 0 {
		t.Fatalf("compare: %+v", c)
	}
	os.Remove(filepath.Join(root, "src/b.go"))
	m5, _ := Walk(root, Options{Matcher: mt, Cache: m3})
	c = Compare(m3, m5, false)
	if c.DeletedFiles() != 1 || c.Deleted[0].Path != "src/b.go" {
		t.Fatalf("delete not detected: %+v", c)
	}
	if _, err := Walk(filepath.Join(root, "nope"), Options{}); err != ErrNoRoot {
		t.Fatal("missing root must be an error, not an empty folder")
	}
}

func TestUnder(t *testing.T) {
	if !Under("a/b", nil) || !Under("a/b", []string{"a"}) || !Under("a", []string{"a/"}) || Under("ab", []string{"a"}) {
		t.Fatal("Under")
	}
}
