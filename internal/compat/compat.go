// Package compat keeps setups from before the OpenSync → FoldFerry rename
// working.
package compat

import (
	"os"
	"strings"
)

// Env copies OPENSYNC_* environment variables to FOLDFERRY_* unless the new
// name is already set.
func Env() {
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		if !ok || !strings.HasPrefix(k, "OPENSYNC_") {
			continue
		}
		nk := "FOLDFERRY_" + strings.TrimPrefix(k, "OPENSYNC_")
		if _, set := os.LookupEnv(nk); !set {
			_ = os.Setenv(nk, v)
		}
	}
}
