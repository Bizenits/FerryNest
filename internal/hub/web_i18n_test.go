package hub

import (
	"regexp"
	"strings"
	"testing"
)

// Every t('…') string on the hub web page must be translated.
func TestWebPageTranslated(t *testing.T) {
	s := string(indexHTML)
	script := s[strings.Index(s, "<script>"):]
	dicts := script[:strings.Index(script, "function norm")]
	code := script[strings.Index(script, "function norm"):]
	keyRe := regexp.MustCompile(`\bt\('([^']*)'`)
	defRe := regexp.MustCompile(`'([^']*)':`)
	for _, lang := range []string{" en: {", " 'zh-TW': {"} {
		block := dicts[strings.Index(dicts, lang):]
		block = block[:strings.Index(block, "\n }")]
		have := map[string]bool{}
		for _, m := range defRe.FindAllStringSubmatch(block, -1) {
			have[m[1]] = true
		}
		for _, m := range keyRe.FindAllStringSubmatch(code, -1) {
			if !have[m[1]] {
				t.Errorf("%s missing translation for %q", strings.TrimSpace(lang), m[1])
			}
		}
	}
}
