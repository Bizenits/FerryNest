package api

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"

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

func TestAgentRoutes(t *testing.T) {
	t.Setenv("FERRYNEST_LISTEN_PORT", "40000")
	a, err := agent.New("test", t.TempDir(), nopShell{})
	if err != nil {
		t.Fatal(err)
	}
	h := (&Server{A: a}).Handler()
	call := func(method, path, body string, out any) int {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		if out != nil {
			_ = json.Unmarshal(w.Body.Bytes(), out)
		}
		return w.Code
	}
	var created struct {
		Client agent.AgentClientView `json:"client"`
		Token  string                `json:"token"`
		Setup  map[string]string     `json:"setup"`
	}
	if c := call("POST", "/api/agents", `{"name":"Claude Code","level":"manage"}`, &created); c != 200 || created.Token == "" {
		t.Fatalf("create: %d %+v", c, created)
	}
	for _, k := range []string{"claudeCode", "claudeCodeArg", "claudeDesktop", "cursor", "codex"} {
		if !strings.Contains(created.Setup[k], created.Token) {
			t.Errorf("%s setup lacks the token: %s", k, created.Setup[k])
		}
	}
	if !strings.HasSuffix(created.Setup["claudeCodeArg"], " --token "+created.Token) || !strings.Contains(created.Setup["codex"], "[mcp_servers.ferrynest]") {
		t.Errorf("setup: %+v", created.Setup)
	}
	if c := call("POST", "/api/agents", `{"name":"x","level":"root"}`, nil); c != 400 {
		t.Fatalf("invalid level accepted: %d", c)
	}
	if c := call("PATCH", "/api/agents/"+created.Client.ID, `{"level":"read"}`, nil); c != 200 {
		t.Fatalf("patch: %d", c)
	}
	var list agent.AgentsView
	call("GET", "/api/agents", "", &list)
	if len(list.Clients) != 1 || list.Clients[0].Level != "read" || !list.Clients[0].ByToken || list.DefaultLevel != "off" {
		t.Fatalf("list: %+v", list)
	}
	if c := call("DELETE", "/api/agents/"+created.Client.ID, "", nil); c != 200 {
		t.Fatalf("delete: %d", c)
	}
	call("GET", "/api/agents", "", &list)
	if len(list.Clients) != 0 {
		t.Fatalf("not revoked: %+v", list)
	}
}
