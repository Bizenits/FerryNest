// Package i18n translates user facing text. Source strings are written in
// Simplified Chinese directly in the code; locales/<lang>.json map each
// source string to its translation. Missing entries fall back to the
// source, and tests make sure every string used in code is translated.
package i18n

import (
	"embed"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"sync"
)

//go:embed locales/*.json
var files embed.FS

// Lang describes a supported language.
type Lang struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

// Supported languages; the first one is the source language.
var Supported = []Lang{{"zh-CN", "简体中文"}, {"zh-TW", "繁體中文"}, {"en", "English"}}

const Source = "zh-CN"

var (
	once  sync.Once
	dicts map[string]map[string]string

	appMu   sync.RWMutex
	appLang = ""
)

func load() {
	dicts = map[string]map[string]string{}
	for _, l := range Supported[1:] {
		b, err := files.ReadFile("locales/" + l.Code + ".json")
		if err != nil {
			continue
		}
		m := map[string]string{}
		if err := json.Unmarshal(b, &m); err == nil {
			dicts[l.Code] = m
		}
	}
}

// Normalize maps any language tag (zh_TW.UTF-8, zh-Hant, en-US, ja…) to a
// supported language code.
func Normalize(tag string) string {
	t := strings.ToLower(strings.TrimSpace(tag))
	t = strings.ReplaceAll(t, "_", "-")
	if i := strings.IndexAny(t, ".@;,"); i >= 0 {
		t = t[:i]
	}
	switch {
	case t == "":
		return ""
	case strings.HasPrefix(t, "zh"):
		if strings.Contains(t, "hant") || strings.HasSuffix(t, "-tw") || strings.HasSuffix(t, "-hk") || strings.HasSuffix(t, "-mo") {
			return "zh-TW"
		}
		return "zh-CN"
	default:
		// Everything that is not Chinese gets English, the most widely
		// understood fallback.
		return "en"
	}
}

// FromAcceptLanguage picks the first language of an Accept-Language header.
func FromAcceptLanguage(h string) string {
	for _, part := range strings.Split(h, ",") {
		if l := Normalize(strings.TrimSpace(strings.Split(part, ";")[0])); l != "" {
			return l
		}
	}
	return ""
}

// Detect returns the operating system's UI language.
func Detect() string {
	for _, k := range []string{"FERRYNEST_LANG", "LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" && v != "C" && v != "POSIX" && !strings.HasPrefix(v, "C.") {
			return Normalize(v)
		}
	}
	if l := Normalize(osLanguage()); l != "" {
		return l
	}
	return "en"
}

// SetApp sets the language used for background messages (tray, logs).
func SetApp(l string) {
	appMu.Lock()
	appLang = Normalize(l)
	appMu.Unlock()
}

// App returns the application language.
func App() string {
	appMu.RLock()
	defer appMu.RUnlock()
	if appLang == "" {
		return Detect()
	}
	return appLang
}

// T translates s into lang.
func T(lang, s string) string {
	once.Do(load)
	if lang == "" || lang == Source {
		return s
	}
	if m := dicts[lang]; m != nil {
		if t, ok := m[s]; ok && t != "" {
			return t
		}
	}
	return s
}

// Tf translates a format string and applies the arguments.
func Tf(lang, format string, args ...any) string {
	return fmt.Sprintf(T(lang, format), args...)
}

// Missing returns the source strings of keys that have no translation in
// lang (used by tests).
func Missing(lang string, keys []string) []string {
	once.Do(load)
	var out []string
	for _, k := range keys {
		if _, ok := dicts[lang][k]; !ok {
			out = append(out, k)
		}
	}
	return out
}
