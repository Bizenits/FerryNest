package ignore

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestDetect(t *testing.T) {
	dir := t.TempDir()
	must := func(err error) {
		if err != nil {
			t.Fatal(err)
		}
	}
	must(os.WriteFile(filepath.Join(dir, "package.json"), []byte("{}"), 0o644))
	must(os.MkdirAll(filepath.Join(dir, "backend"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "backend", "pyproject.toml"), nil, 0o644))
	must(os.MkdirAll(filepath.Join(dir, "node_modules", "x"), 0o755))
	must(os.WriteFile(filepath.Join(dir, "node_modules", "x", "Cargo.toml"), nil, 0o644))
	got := Detect(dir)
	if !reflect.DeepEqual(got, []string{"node", "python"}) {
		t.Fatalf("got %v", got)
	}
}

func TestRender(t *testing.T) {
	lines := Render([]string{"rust", "unknown"}, "secret.txt\n\n(?d)target\n")
	if lines[len(lines)-1] != "secret.txt" {
		t.Fatalf("custom line missing: %v", lines)
	}
	n := 0
	for _, l := range lines {
		if l == "(?d)target" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("duplicate handling broken: %v", lines)
	}
}
