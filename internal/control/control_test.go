package control

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/agent"
)

type nopShell struct{}

func (nopShell) Mode() string                      { return "headless" }
func (nopShell) PickFolder(string) (string, error) { return "", nil }
func (nopShell) Clipboard() string                 { return "" }
func (nopShell) Notify(string, string)             {}
func (nopShell) AutostartEnabled() bool            { return false }
func (nopShell) SetAutostart(bool) error           { return nil }
func (nopShell) StatusChanged(string, string)      {}
func (nopShell) Attention()                        {}

func setup(t *testing.T) (*agent.Agent, http.Handler, *int) {
	t.Helper()
	t.Setenv("FERRYNEST_LISTEN_PORT", "40000")
	a, err := agent.New("test", t.TempDir(), nopShell{})
	if err != nil {
		t.Fatal(err)
	}
	calls := 0
	api := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls++; w.Write([]byte(`{}`)) })
	s := &Server{A: a, API: api, Version: "test"}
	return a, s.Handler("tok"), &calls
}

func do(h http.Handler, method, path, host, token string) int {
	r := httptest.NewRequest(method, "http://"+host+path, strings.NewReader("{}"))
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w.Code
}

func level(t *testing.T, a *agent.Agent, l string) {
	if err := a.UpdateSettings(context.Background(), agent.SettingsReq{MCP: &l}); err != nil {
		t.Fatal(err)
	}
}

func TestGating(t *testing.T) {
	a, h, calls := setup(t)
	const host = "127.0.0.1:1234"
	if c := do(h, "GET", "/api/state", host, "bad"); c != 401 {
		t.Fatalf("bad token: %d", c)
	}
	if c := do(h, "GET", "/api/state", "evil.example:80", "tok"); c != 403 {
		t.Fatalf("non-loopback host: %d", c)
	}
	if c := do(h, "GET", "/api/control/ping", host, "tok"); c != 200 {
		t.Fatalf("ping must work while off: %d", c)
	}
	agent.ApprovalTimeout = 300 * time.Millisecond
	if c := do(h, "GET", "/api/state", host, "tok"); c != 403 {
		t.Fatalf("off without approval must deny: %d", c)
	}
	// with off level, a read asks the user; approving grants read access
	go func() {
		for i := 0; i < 100; i++ {
			if aps := a.State().Approvals; len(aps) == 1 {
				_ = a.ResolveApproval(aps[0].ID, aps[0].Kind == "permission" && aps[0].Level == agent.MCPRead, false)
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
	}()
	agent.ApprovalTimeout = 2 * time.Second
	if c := do(h, "GET", "/api/state", host, "tok"); c != 200 {
		t.Fatalf("approved read should pass: %d", c)
	}
	if a.MCPLevel() != agent.MCPRead {
		t.Fatalf("approval should grant read, got %s", a.MCPLevel())
	}
	agent.ApprovalTimeout = 300 * time.Millisecond
	level(t, a, agent.MCPRead)
	for _, ok := range [][2]string{{"GET", "/api/state"}, {"GET", "/api/spaces/x/versions"}, {"POST", "/api/spaces/x/scan"}, {"POST", "/api/inspect"}} {
		if c := do(h, ok[0], ok[1], host, "tok"); c != 200 {
			t.Fatalf("read level should allow %v: %d", ok, c)
		}
	}
	if c := do(h, "POST", "/api/spaces", host, "tok"); c != 403 {
		t.Fatalf("read level must deny create: %d", c)
	}
	level(t, a, agent.MCPManage)
	if c := do(h, "POST", "/api/spaces", host, "tok"); c != 200 {
		t.Fatalf("manage should allow create: %d", c)
	}
	if acts := a.Activity("", 10); len(acts) != 1 || acts[0].Dir != "agent" {
		t.Fatalf("agent action not recorded: %+v", acts)
	}
	// never allowed, at any level
	for _, deny := range [][2]string{{"DELETE", "/api/spaces/x"}, {"DELETE", "/api/devices/x"}, {"POST", "/api/logout"},
		{"PATCH", "/api/settings"}, {"GET", "/api/advanced"}, {"POST", "/api/connect"}, {"POST", "/api/open"}} {
		if c := do(h, deny[0], deny[1], host, "tok"); c != 403 {
			t.Fatalf("%v must always be denied: %d", deny, c)
		}
	}
	before := *calls
	n429 := 0
	for i := 0; i < 40; i++ {
		if do(h, "POST", "/api/spaces/x/leave", host, "tok") == 429 {
			n429++
		}
	}
	if n429 == 0 || *calls-before > writesPerMinute {
		t.Fatalf("rate limit not applied: %d rejected, %d passed", n429, *calls-before)
	}
}
