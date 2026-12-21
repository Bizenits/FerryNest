package manifest

import (
	"regexp"
	"runtime"
	"strings"
)

// Matcher decides which paths of a space are not synced. It implements the
// subset of Syncthing's .stignore syntax that FerryNest generates (see
// internal/ignore): comments (//), the prefixes ! (?i) (?d) in any order,
// a leading / to anchor at the root, and the wildcards * ** ? and [...].
//
// Like Syncthing, the first matching pattern decides; a pattern also matches
// everything below a matching directory; and patterns without a leading /
// match at any depth. Syncthing's own files (.stfolder, .stignore,
// .stversions at the root) and its temporary files are always skipped.
type Matcher struct {
	rules []rule
}

type rule struct {
	re      *regexp.Regexp
	include bool // negated pattern (!): explicitly synced
}

// defaultFold mirrors Syncthing: ignore patterns are case-insensitive on
// macOS and Windows.
var defaultFold = runtime.GOOS == "darwin" || runtime.GOOS == "windows"

// NewMatcher compiles ignore lines. Lines that cannot be parsed are skipped
// (Syncthing would reject them; FerryNest never generates them).
func NewMatcher(lines []string) *Matcher {
	m := &Matcher{}
	for _, raw := range lines {
		line := strings.TrimSpace(strings.TrimRight(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "#include") {
			continue
		}
		include, fold := false, defaultFold
		for {
			switch {
			case strings.HasPrefix(line, "!"):
				include, line = true, line[1:]
				continue
			case strings.HasPrefix(line, "(?i)"):
				fold, line = true, line[4:]
				continue
			case strings.HasPrefix(line, "(?d)"):
				line = line[4:] // "may be deleted": irrelevant for matching
				continue
			}
			break
		}
		if line == "" {
			continue
		}
		var globs []string
		switch {
		case strings.HasPrefix(line, "/"):
			p := strings.TrimPrefix(line, "/")
			globs = []string{p, p + "/**"}
		case strings.HasPrefix(line, "**/"):
			globs = []string{line, line + "/**"}
		default:
			globs = []string{line, line + "/**", "**/" + line, "**/" + line + "/**"}
		}
		parts := make([]string, 0, len(globs))
		for _, g := range globs {
			parts = append(parts, globToRegexp(strings.TrimSuffix(g, "/")))
		}
		expr := "^(?:" + strings.Join(parts, "|") + ")$"
		if fold {
			expr = "(?i)" + expr
		}
		re, err := regexp.Compile(expr)
		if err != nil {
			continue
		}
		m.rules = append(m.rules, rule{re: re, include: include})
	}
	return m
}

// globToRegexp converts one glob into a regular expression body.
func globToRegexp(g string) string {
	var sb strings.Builder
	for i := 0; i < len(g); i++ {
		c := g[i]
		switch c {
		case '*':
			if i+1 < len(g) && g[i+1] == '*' {
				i++
				// "**/" may also match nothing ("a/**/b" matches "a/b")
				if i+1 < len(g) && g[i+1] == '/' {
					i++
					sb.WriteString(`(?:.*/)?`)
				} else {
					sb.WriteString(`.*`)
				}
			} else {
				sb.WriteString(`[^/]*`)
			}
		case '?':
			sb.WriteString(`[^/]`)
		case '[':
			end := strings.IndexByte(g[i+1:], ']')
			if end < 0 {
				sb.WriteString(regexp.QuoteMeta("["))
				continue
			}
			class := g[i+1 : i+1+end]
			if strings.HasPrefix(class, "!") {
				class = "^" + class[1:]
			}
			sb.WriteString("[" + strings.ReplaceAll(class, `\`, `\\`) + "]")
			i += end + 1
		case '\\':
			if runtime.GOOS != "windows" && i+1 < len(g) {
				i++
				sb.WriteString(regexp.QuoteMeta(string(g[i])))
			} else {
				sb.WriteString(regexp.QuoteMeta("/"))
			}
		default:
			sb.WriteString(regexp.QuoteMeta(string(c)))
		}
	}
	return sb.String()
}

// Ignored reports whether the slash separated relative path p is excluded
// from sync.
func (m *Matcher) Ignored(p string) bool {
	if IsInternal(p) {
		return true
	}
	if m == nil {
		return false
	}
	for _, r := range m.rules {
		if r.re.MatchString(p) {
			return !r.include
		}
	}
	return false
}

// IsInternal reports Syncthing's own files, which are never synced:
// .stfolder, .stignore and .stversions at the root, and temporary files
// (~syncthing~*.tmp, .syncthing.*.tmp) anywhere.
func IsInternal(p string) bool {
	first, _, _ := strings.Cut(p, "/")
	switch first {
	case ".stfolder", ".stignore", ".stversions":
		return true
	}
	return IsTempName(p[strings.LastIndexByte(p, '/')+1:])
}

// IsTempName recognizes Syncthing's temporary file names.
func IsTempName(name string) bool {
	return strings.HasSuffix(name, ".tmp") &&
		(strings.HasPrefix(name, "~syncthing~") || strings.HasPrefix(name, ".syncthing."))
}

// TempName returns a temporary name for writing name atomically that the
// sync engine ignores.
func TempName(name string) string {
	if runtime.GOOS == "windows" {
		return "~syncthing~" + name + ".tmp"
	}
	return ".syncthing." + name + ".tmp"
}
