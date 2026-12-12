package i18n

import "testing"

func TestNormalize(t *testing.T) {
	cases := map[string]string{"zh_CN.UTF-8": "zh-CN", "zh-Hans-CN": "zh-CN", "zh-Hant-TW": "zh-TW", "zh_HK": "zh-TW",
		"en-US": "en", "ja-JP": "en", "fr": "en", "": ""}
	for in, want := range cases {
		if got := Normalize(in); got != want {
			t.Errorf("Normalize(%q)=%q want %q", in, got, want)
		}
	}
	if FromAcceptLanguage("zh-TW,zh;q=0.9,en;q=0.8") != "zh-TW" {
		t.Error("accept-language")
	}
}
