// Package compat keeps setups from before the product was renamed
// (OpenSync → FoldFerry → FerryNest) working.
package compat

import (
	"os"
	"strings"
)

// OldPrefixes are environment variable prefixes used by earlier names.
var OldPrefixes = []string{"FOLDFERRY_", "OPENSYNC_"}

// Env copies OPENSYNC_* / FOLDFERRY_* environment variables to FERRYNEST_*
// unless the new name is already set.
func Env() {
	for _, p := range OldPrefixes {
		for _, kv := range os.Environ() {
			k, v, ok := strings.Cut(kv, "=")
			if !ok || !strings.HasPrefix(k, p) {
				continue
			}
			nk := "FERRYNEST_" + strings.TrimPrefix(k, p)
			if _, set := os.LookupEnv(nk); !set {
				_ = os.Setenv(nk, v)
			}
		}
	}
}
