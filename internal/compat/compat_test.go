package compat

import (
	"os"
	"testing"
)

func TestEnv(t *testing.T) {
	t.Setenv("OPENSYNC_DOMAIN", "old.example")
	t.Setenv("OPENSYNC_DATA", "/old")
	t.Setenv("FOLDFERRY_DATA", "/new")
	Env()
	if os.Getenv("FOLDFERRY_DOMAIN") != "old.example" || os.Getenv("FOLDFERRY_DATA") != "/new" {
		t.Fatal("compat env mapping")
	}
}
