package agent

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestNewerVersion(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want bool
	}{{"1.4.0", "1.3.1", true}, {"1.10.0", "1.9.9", true}, {"1.4.0", "1.4.0", false}, {"1.3.9", "1.4.0", false}, {"1.5.0-rc.1", "1.4.0", false}, {"1.5.0", "dev", false}} {
		if newerVersion(c.a, c.b) != c.want {
			t.Errorf("%s > %s: want %v", c.a, c.b, c.want)
		}
	}
}

func TestLatestVersion(t *testing.T) {
	body := `{"tag_name":"v1.5.0"}`
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(body)) }))
	defer ts.Close()
	if v, err := latestVersion(context.Background(), ts.URL); err != nil || v != "1.5.0" {
		t.Fatal(v, err)
	}
	body = `{"tag_name":"<script>"}`
	if v, err := latestVersion(context.Background(), ts.URL); err == nil {
		t.Fatalf("accepted %q", v)
	}
}
