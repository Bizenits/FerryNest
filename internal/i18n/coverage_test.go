package i18n

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"
	"unicode"
)

// Strings containing Chinese that are not user facing messages.
var notMessages = map[string]bool{
	"由 FerryNest 管理": true, // marker used to detect our own .stignore files
	"由 FoldFerry 管理": true, // pre-rename marker
	"无线":             true, // interface name matcher, not a message
	"由 OpenSync 管理":  true, // pre-rename marker
}

// bilingual reports "中文 · English" text shown before the language is
// known (login page, command line), which is written in both on purpose.
func bilingual(s string) bool {
	i := strings.Index(s, " · ")
	if i < 0 || !hasCJK(s[:i]) {
		return false
	}
	rest := s[i+len(" · "):]
	return rest == "" || (rest[0] < 0x80 && unicode.IsLetter(rune(rest[0])))
}

func hasCJK(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}

// sourceStrings returns every Chinese string literal in the Go code that
// ships to users.
func sourceStrings(t *testing.T) []string {
	set := map[string]bool{}
	for _, root := range []string{"../../internal", "../../cmd"} {
		_ = filepath.Walk(root, func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() || !strings.HasSuffix(p, ".go") || strings.HasSuffix(p, "_test.go") ||
				strings.Contains(p, "/i18n/") {
				return nil
			}
			f, err := parser.ParseFile(token.NewFileSet(), p, nil, 0)
			if err != nil {
				t.Fatal(err)
			}
			ast.Inspect(f, func(n ast.Node) bool {
				if bl, ok := n.(*ast.BasicLit); ok && bl.Kind == token.STRING {
					if s, err := strconv.Unquote(bl.Value); err == nil && hasCJK(s) && !notMessages[s] && !bilingual(s) && !strings.Contains(s, "Managed by FerryNest") && !strings.Contains(s, "Open the web UI") {
						set[s] = true
					}
				}
				return true
			})
			return nil
		})
	}
	var out []string
	for s := range set {
		out = append(out, s)
	}
	sort.Strings(out)
	return out
}

func TestEverythingTranslated(t *testing.T) {
	keys := sourceStrings(t)
	if len(keys) < 50 {
		t.Fatalf("suspiciously few strings: %d", len(keys))
	}
	for _, l := range Supported[1:] {
		if miss := Missing(l.Code, keys); len(miss) > 0 {
			if os.Getenv("I18N_DUMP") != "" {
				b, _ := json.MarshalIndent(miss, "", "  ")
				_ = os.WriteFile(os.Getenv("I18N_DUMP")+"-"+l.Code+".json", b, 0o644)
			}
			t.Errorf("%s: %d untranslated strings, e.g. %q", l.Code, len(miss), miss[0])
		}
	}
}

func TestPlaceholdersMatch(t *testing.T) {
	once.Do(load)
	for lang, m := range dicts {
		for src, tr := range m {
			if strings.Count(src, "%") != strings.Count(tr, "%") {
				t.Errorf("%s: placeholder mismatch\n  %q\n  %q", lang, src, tr)
			}
		}
	}
}
