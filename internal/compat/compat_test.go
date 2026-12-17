package compat

import (
	"os"
	"testing"
)

func TestEnv(t *testing.T) {
	t.Setenv("OPENSYNC_DOMAIN", "old.example")
	t.Setenv("OPENSYNC_DATA", "/old")
	t.Setenv("FERRYNEST_DATA", "/new")
	t.Setenv("FOLDFERRY_HTTP", ":9090")
	Env()
	if os.Getenv("FERRYNEST_DOMAIN") != "old.example" || os.Getenv("FERRYNEST_DATA") != "/new" || os.Getenv("FERRYNEST_HTTP") != ":9090" {
		t.Fatal("compat env mapping")
	}
}
