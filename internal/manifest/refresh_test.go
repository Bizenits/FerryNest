package manifest

import (
	"fmt"
	"math/rand"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"testing"
)

func diffManifests(t *testing.T, got, want Manifest) {
	t.Helper()
	for p := range want {
		if _, ok := got[p]; !ok {
			t.Errorf("missing %s", p)
		}
	}
	for p := range got {
		if _, ok := want[p]; !ok {
			t.Errorf("extra %s", p)
		}
	}
	for p, e := range want {
		if g, ok := got[p]; ok && !reflect.DeepEqual(g, e) {
			t.Errorf("%s: got %+v want %+v", p, g, e)
		}
	}
}

// Refreshing the parent directories of everything that changed gives the
// same result as a full walk.
func TestRefreshMatchesWalk(t *testing.T) {
	root := t.TempDir()
	w := func(p, s string) {
		_ = os.MkdirAll(filepath.Dir(filepath.Join(root, p)), 0o755)
		if err := os.WriteFile(filepath.Join(root, p), []byte(s), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range []string{"a/1.txt", "a/2.txt", "a/sub/3.txt", "b/4.txt", "c/5.txt", "top.txt", "d/x/6.txt", "node_modules/m.js"} {
		w(p, p)
	}
	opt := Options{Matcher: NewMatcher([]string{"*.tmp", "(?d)node_modules"}), Hash: true}
	cur, err := Walk(root, opt)
	if err != nil {
		t.Fatal(err)
	}
	opt.Cache = cur
	w("a/1.txt", "changed!")
	w("a/new.txt", "new")
	w("a/skip.tmp", "ignored")
	w("node_modules/n.js", "ignored")
	_ = os.Remove(filepath.Join(root, "a/2.txt"))
	_ = os.RemoveAll(filepath.Join(root, "b"))
	w("e/f/7.txt", "7")
	_ = os.RemoveAll(filepath.Join(root, "d/x"))
	w("d/x", "now a file")
	w("top2.txt", "t")

	// what the file notifications name: the parents of what changed
	got, err := Refresh(root, cur, []string{"a", "", "e/f", "e", "d", "d/x", "b", "node_modules"}, opt)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := Walk(root, opt)
	diffManifests(t, got, want)
	if same, _ := Refresh(root, cur, nil, opt); !reflect.DeepEqual(same, cur) {
		t.Fatal("no dirs must leave the manifest as it was")
	}
}

// Random edits, then a refresh of the parents of every touched path.
func TestRefreshRandom(t *testing.T) {
	rnd := rand.New(rand.NewSource(1))
	for round := 0; round < 30; round++ {
		root := t.TempDir()
		var dirs []string
		for i := 0; i < 8; i++ {
			d := fmt.Sprintf("d%d", i)
			if i > 3 {
				d = fmt.Sprintf("d%d/s%d", i%4, i)
			}
			dirs = append(dirs, d)
			_ = os.MkdirAll(filepath.Join(root, d), 0o755)
			for j := 0; j < 5; j++ {
				_ = os.WriteFile(filepath.Join(root, d, fmt.Sprintf("f%d", j)), []byte("x"), 0o644)
			}
		}
		opt := Options{Matcher: NewMatcher(nil), Hash: true}
		cur, _ := Walk(root, opt)
		opt.Cache = cur
		var touched []string
		touch := func(p string) {
			par := path.Dir(p)
			if par == "." {
				par = ""
			}
			touched = append(touched, par)
		}
		for k := 0; k < 6; k++ {
			d := dirs[rnd.Intn(len(dirs))]
			switch rnd.Intn(5) {
			case 0: // edit
				p := d + "/f1"
				_ = os.WriteFile(filepath.Join(root, p), []byte("changed "+fmt.Sprint(k)), 0o644)
				touch(p)
			case 1: // new nested tree
				p := fmt.Sprintf("%s/n%d/deep", d, k)
				_ = os.MkdirAll(filepath.Join(root, p), 0o755)
				_ = os.WriteFile(filepath.Join(root, p, "z"), []byte("z"), 0o644)
				touch(fmt.Sprintf("%s/n%d", d, k))
			case 2: // delete a directory
				if _, err := os.Stat(filepath.Join(root, d)); err == nil {
					_ = os.RemoveAll(filepath.Join(root, d))
					touch(d)
				}
			case 3: // rename a directory
				to := fmt.Sprintf("moved%d", k)
				if os.Rename(filepath.Join(root, d), filepath.Join(root, to)) == nil {
					touch(d)
					touch(to)
				}
			case 4: // delete a file
				p := d + "/f2"
				if os.Remove(filepath.Join(root, p)) == nil {
					touch(p)
				}
			}
		}
		got, err := Refresh(root, cur, touched, opt)
		if err != nil {
			t.Fatal(err)
		}
		want, _ := Walk(root, opt)
		diffManifests(t, got, want)
		if t.Failed() {
			t.Fatalf("round %d, dirs %v", round, touched)
		}
	}
}
