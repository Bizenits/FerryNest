package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
)

func TestProtectLANPasswordLogin(t *testing.T) {
	pw := filepath.Join(t.TempDir(), UIPasswordFile)
	if err := SetUIPassword(pw, "short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := SetUIPassword(pw, "nas-secret-1"); err != nil {
		t.Fatal(err)
	}
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte("app")) })
	h := ProtectLAN(ok, "tok123", pw)
	do := func(method, path, body, cookie, ip string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, "http://192.168.1.5:8385"+path, strings.NewReader(body))
		r.RemoteAddr = ip + ":5555"
		if body != "" {
			r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
		if cookie != "" {
			r.AddCookie(&http.Cookie{Name: "ferrynest", Value: cookie})
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := do("GET", "/api/state", "", "", "10.0.0.2"); w.Code != 401 {
		t.Fatalf("api without login: %d", w.Code)
	}
	if w := do("GET", "/", "", "", "10.0.0.2"); w.Code != 401 || !strings.Contains(w.Body.String(), "password") {
		t.Fatalf("login page: %d", w.Code)
	}
	form := func(p string) string { return url.Values{"password": {p}}.Encode() }
	if w := do("POST", "/login", form("wrong"), "", "10.0.0.2"); w.Code != 401 {
		t.Fatalf("wrong password: %d", w.Code)
	}
	w := do("POST", "/login", form("nas-secret-1"), "", "10.0.0.2")
	if w.Code != 302 || !strings.Contains(w.Header().Get("Set-Cookie"), "ferrynest=tok123") {
		t.Fatalf("right password: %d %v", w.Code, w.Header())
	}
	if w := do("GET", "/api/state", "", "tok123", "10.0.0.2"); w.Body.String() != "app" {
		t.Fatal("cookie not accepted")
	}
	// guessing gets blocked, even with the right password afterwards
	for i := 0; i < 5; i++ {
		do("POST", "/login", form("guess"), "", "10.0.0.9")
	}
	if w := do("POST", "/login", form("nas-secret-1"), "", "10.0.0.9"); w.Code != 401 || !strings.Contains(w.Body.String(), "Too many") {
		t.Fatalf("not rate limited: %d", w.Code)
	}
}
