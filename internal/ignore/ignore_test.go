package ignore

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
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

func TestDetectAgentAndSecrets(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("K=v"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "model.gguf"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	got := Detect(dir)
	if !reflect.DeepEqual(got, []string{"agent-local", "secrets"}) {
		t.Fatalf("got %v (ml-weights must never be auto-selected)", got)
	}
	for _, d := range []string{".octop", ".mindpool"} {
		sub := t.TempDir()
		if err := os.MkdirAll(filepath.Join(sub, d), 0o755); err != nil {
			t.Fatal(err)
		}
		if got := Detect(sub); !reflect.DeepEqual(got, []string{"agent-local"}) {
			t.Fatalf("%s: got %v", d, got)
		}
	}
	keys := t.TempDir()
	if err := os.WriteFile(filepath.Join(keys, "server.pem"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if got := Detect(keys); !reflect.DeepEqual(got, []string{"secrets"}) {
		t.Fatalf("pem: got %v", got)
	}
	// Keynote presentations (*.key) are documents, not secrets
	talks := t.TempDir()
	if err := os.WriteFile(filepath.Join(talks, "talk.key"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if got := Detect(talks); len(got) != 0 {
		t.Fatalf("keynote: got %v", got)
	}
	for _, p := range ByID("secrets").Patterns {
		if p == "*.key" {
			t.Fatal("*.key would hide Keynote presentations")
		}
	}
}

// Syncthing applies the first matching line, so a negation ("!x") only works
// when it comes before every pattern of the template that would match x.
func TestNegationsComeFirst(t *testing.T) {
	for _, tp := range Templates {
		for i, p := range tp.Patterns {
			if !strings.HasPrefix(p, "!") {
				continue
			}
			target := strings.TrimPrefix(p, "!")
			for j, q := range tp.Patterns {
				if strings.HasPrefix(q, "!") {
					continue
				}
				q = strings.TrimPrefix(q, "(?d)")
				if ok, _ := filepath.Match(q, target); ok && j < i {
					t.Errorf("%s: %q must come before %q", tp.ID, p, q)
				}
			}
		}
	}
	lines := Render([]string{"secrets"}, "")
	idx := func(s string) int {
		for i, l := range lines {
			if l == s {
				return i
			}
		}
		return -1
	}
	if n, e := idx("!.env.example"), idx(".env.*"); n < 0 || e < 0 || n > e {
		t.Fatalf("rendered order wrong: %v", lines)
	}
	if ByID("ml-weights") == nil || len(ByID("ml-weights").Markers) != 0 {
		t.Fatal("ml-weights must exist and have no markers")
	}
}
