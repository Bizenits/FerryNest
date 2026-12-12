package engine

import (
	"strconv"
	"strings"
)

func itoa(i int) string { return strconv.Itoa(i) }

func containsFold(s, sub string) bool {
	return strings.Contains(strings.ToLower(s), strings.ToLower(sub))
}
