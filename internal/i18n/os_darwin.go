package i18n

import (
	"os/exec"
	"strings"
)

func osLanguage() string {
	out, err := exec.Command("defaults", "read", "-g", "AppleLanguages").Output()
	if err != nil {
		return ""
	}
	// ( "zh-Hans-CN", "en-CN" )
	for _, f := range strings.FieldsFunc(string(out), func(r rune) bool { return r == '(' || r == ')' || r == ',' || r == '"' || r == '\n' || r == ' ' }) {
		if f != "" {
			return f
		}
	}
	return ""
}
