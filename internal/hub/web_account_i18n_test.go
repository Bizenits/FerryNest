package hub

import (
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
)

// dictKeys returns the keys of one language block ("en" or "'zh-TW'") of
// a dictionary object written as {\n lang: {\n  'key':'value',…\n }.
func dictKeys(t *testing.T, src, lang string) map[string]bool {
	t.Helper()
	i := strings.Index(src, "\n "+lang+": {")
	if i < 0 {
		t.Fatalf("dictionary %s not found", lang)
	}
	block := src[i+1:]
	block = block[:strings.Index(block, "\n }")]
	have := map[string]bool{}
	for _, m := range regexp.MustCompile(`'([^']*)':`).FindAllStringSubmatch(block, -1) {
		have[m[1]] = true
	}
	return have
}

// Every t('…') string of the account script (web/account.js) must be
// translated, in its own dictionary L2 or in the main page's L.
func TestAccountScriptTranslated(t *testing.T) {
	js := string(accountJS)
	cut := strings.Index(js, "// ---- code ----")
	if cut < 0 {
		t.Fatal("code marker missing in account.js")
	}
	page := string(indexHTML)
	page = page[strings.Index(page, "<script>"):]
	page = page[:strings.Index(page, "function norm")]
	if !strings.Contains(string(indexHTML), `<script src="/assets/account.js"></script>`) {
		t.Error("index.html does not load account.js")
	}
	keyRe := regexp.MustCompile(`\bt\('([^']*)'`)
	for _, lang := range []string{"en", "'zh-TW'"} {
		mine, main := dictKeys(t, js[:cut], lang), dictKeys(t, page, lang)
		for _, m := range keyRe.FindAllStringSubmatch(js[cut:], -1) {
			if !mine[m[1]] && !main[m[1]] {
				t.Errorf("%s missing translation for %q", lang, m[1])
			}
		}
	}
}

// The account script is served next to the page, as JavaScript.
func TestAccountScriptServed(t *testing.T) {
	_, ts := testServer(t)
	resp, err := http.Get(ts.URL + "/assets/account.js")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.HasPrefix(resp.Header.Get("Content-Type"), "text/javascript") ||
		!strings.Contains(string(b), "function pageConsent") {
		t.Fatalf("account.js: %d %q", resp.StatusCode, resp.Header.Get("Content-Type"))
	}
}
