package control

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/hub"
)

// fakeAPI stands in for the client's local API: a state with three spaces
// (S3 is "created" by POST /api/spaces) and some activity.
func fakeAPI(calls *[]string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*calls = append(*calls, r.Method+" "+r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/state":
			var s agent.AppState
			s.Connected = true
			s.Spaces = []agent.SpaceView{{ID: "S1", FolderID: "os-1", Name: "agent-x"}, {ID: "S2", FolderID: "os-2", Name: "docs"}}
			s.Devices = []agent.DeviceItem{{ID: "D2", Name: "GPU", SpaceIDs: []string{"S1", "S2"}, Spaces: 2}}
			s.Health = []agent.HealthItem{{ID: "h1", Route: "space/S2"}, {ID: "h2", Route: "devices"}}
			_ = json.NewEncoder(w).Encode(s)
		case r.Method == "GET" && r.URL.Path == "/api/activity":
			_ = json.NewEncoder(w).Encode([]agent.Activity{
				{FolderID: "os-1", Path: "a.txt", Dir: "down"}, {FolderID: "os-2", Path: "secret.txt", Dir: "down"},
				{Path: "did something", Dir: "agent", Agent: "ci"}, {Path: "other agent", Dir: "agent", Agent: "someone"}})
		case r.Method == "POST" && r.URL.Path == "/api/spaces":
			_, _ = w.Write([]byte(`{"id":"S3"}`))
		default:
			_, _ = w.Write([]byte(`{"ok":true}`))
		}
	})
}

func account() *hub.StateView {
	return &hub.StateView{Me: &hub.DeviceView{}, Spaces: []*hub.Space{
		{ID: "S1", FolderID: "os-1", Name: "agent-x"}, {ID: "S2", FolderID: "os-2", Name: "docs"}, {ID: "S3", FolderID: "os-3", Name: "new"}}}
}

type env struct {
	a     *agent.Agent
	h     http.Handler
	calls *[]string
}

func newEnv(t *testing.T, clientJSON string) *env {
	t.Helper()
	t.Setenv("FERRYNEST_LISTEN_PORT", "40000")
	dir := t.TempDir()
	if clientJSON != "" {
		if err := os.WriteFile(filepath.Join(dir, "client.json"), []byte(clientJSON), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	a, err := agent.New("test", dir, nopShell{})
	if err != nil {
		t.Fatal(err)
	}
	a.SetAccountStateForTest(account())
	calls := []string{}
	s := &Server{A: a, API: fakeAPI(&calls), Version: "test"}
	return &env{a: a, h: s.Handler("tok"), calls: &calls}
}

type req struct {
	method, path string
	name, token  string
	hint, intent string
	body         string
}

func (e *env) do(r req) *httptest.ResponseRecorder {
	if r.body == "" {
		r.body = "{}"
	}
	hr := httptest.NewRequest(r.method, "http://127.0.0.1:1"+r.path, strings.NewReader(r.body))
	hr.Header.Set("Authorization", "Bearer tok")
	if r.name != "" {
		hr.Header.Set(HeaderAgentName, r.name)
	}
	if r.token != "" {
		hr.Header.Set(HeaderAgentToken, r.token)
	}
	if r.hint != "" {
		hr.Header.Set(HeaderSpaceHint, r.hint)
	}
	if r.intent != "" {
		hr.Header.Set(HeaderIntent, r.intent)
	}
	w := httptest.NewRecorder()
	e.h.ServeHTTP(w, hr)
	return w
}

// answer resolves the next approval with fn's choice; the returned func
// stops waiting and reports the dialog that was shown, if any.
func answer(t *testing.T, a *agent.Agent, fn func(*agent.Approval) (bool, string, string)) func() (*agent.Approval, bool) {
	stop := make(chan struct{})
	seen := make(chan *agent.Approval, 1)
	go func() {
		defer close(seen)
		for {
			select {
			case <-stop:
				return
			default:
			}
			if aps := a.State().Approvals; len(aps) > 0 {
				ap := &aps[0]
				ok, level, scope := fn(ap)
				_ = a.ResolveApprovalChoice(ap.ID, ok, false, level, scope)
				seen <- ap
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()
	return func() (*agent.Approval, bool) {
		close(stop)
		ap, ok := <-seen
		return ap, ok
	}
}

func decline(*agent.Approval) (bool, string, string) { return false, "", "" }

func grantOf(t *testing.T, a *agent.Agent, name string) agent.AgentClientView {
	for _, c := range a.AgentClients().Clients {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("no agent %q", name)
	return agent.AgentClientView{}
}

// TestGrantMatrix checks level × scope × endpoint without any approval
// (every dialog is declined).
func TestGrantMatrix(t *testing.T) {
	agent.ApprovalTimeout = 2 * time.Second
	type ep struct {
		method, path string
		need         string
		space        string // folder the path addresses
		wide         bool
	}
	eps := []ep{
		{"GET", "/api/state", agent.MCPRead, "", false},
		{"GET", "/api/activity", agent.MCPRead, "", false},
		{"GET", "/api/spaces/S1/versions", agent.MCPRead, "os-1", false},
		{"GET", "/api/spaces/S2/conflicts", agent.MCPRead, "os-2", false},
		{"POST", "/api/spaces/S1/scan", agent.MCPRead, "os-1", false},
		{"POST", "/api/spaces/S1/leave", agent.MCPManage, "os-1", false},
		{"PATCH", "/api/spaces/S2", agent.MCPManage, "os-2", false},
		{"POST", "/api/spaces", agent.MCPManage, "", true},
		{"POST", "/api/link", agent.MCPManage, "", true},
	}
	rank := map[string]int{agent.MCPOff: 0, agent.MCPRead: 1, agent.MCPManage: 2}
	for _, level := range []string{agent.MCPOff, agent.MCPRead, agent.MCPManage} {
		for _, scope := range [][]string{nil, {"os-1"}} {
			e := newEnv(t, "")
			var spaces []string
			for _, f := range scope {
				spaces = append(spaces, strings.Replace(f, "os-", "S", 1))
			}
			lv := level
			if lv == agent.MCPOff {
				lv = agent.MCPRead // created as read, then switched off below
			}
			_, tok, err := e.a.CreateAgentClient("ci", lv, spaces)
			if err != nil {
				t.Fatal(err)
			}
			if level == agent.MCPOff {
				id := grantOf(t, e.a, "ci").ID
				if err := e.a.UpdateAgentClient(id, &level, nil); err != nil {
					t.Fatal(err)
				}
			}
			for _, p := range eps {
				want := rank[level] >= rank[p.need]
				if scope != nil && (p.wide || (p.space != "" && p.space != "os-1")) {
					want = false
				}
				asked := answer(t, e.a, decline)
				w := e.do(req{method: p.method, path: p.path, token: tok})
				got := w.Code == 200
				if got != want {
					t.Errorf("level=%s scope=%v %s %s: got %d, want allowed=%v (%s)", level, scope, p.method, p.path, w.Code, want, w.Body)
				}
				ap, dialog := asked()
				if want && dialog {
					t.Errorf("level=%s scope=%v %s %s: allowed request must not ask the user", level, scope, p.method, p.path)
				}
				if !want && !dialog {
					t.Errorf("level=%s scope=%v %s %s: denied request must ask the user first", level, scope, p.method, p.path)
				}
				if dialog && (ap.AgentName != "ci" || ap.AgentID == "") {
					t.Errorf("dialog must name the agent: %+v", ap)
				}
				if dialog && p.space != "" && (ap.SpaceID != p.space || ap.Scopes[0] != agent.ScopeSpace) {
					t.Errorf("%s: dialog must offer this space: %+v", p.path, ap)
				}
				if dialog && p.path == "/api/spaces" && ap.Scopes[0] != agent.ScopeNew {
					t.Errorf("create: dialog must offer the new space: %+v", ap)
				}
			}
		}
	}
}

func TestStateAndActivityFiltered(t *testing.T) {
	e := newEnv(t, "")
	_, tok, err := e.a.CreateAgentClient("ci", agent.MCPRead, []string{"S1"})
	if err != nil {
		t.Fatal(err)
	}
	w := e.do(req{method: "GET", path: "/api/state", token: tok})
	var st agent.AppState
	if err := json.Unmarshal(w.Body.Bytes(), &st); err != nil || w.Code != 200 {
		t.Fatalf("state: %d %v", w.Code, err)
	}
	if len(st.Spaces) != 1 || st.Spaces[0].ID != "S1" {
		t.Fatalf("state must only show S1: %+v", st.Spaces)
	}
	if d := st.Devices[0]; len(d.SpaceIDs) != 1 || d.Spaces != 1 {
		t.Fatalf("device space lists must be filtered: %+v", d)
	}
	if len(st.Health) != 1 || st.Health[0].ID != "h2" {
		t.Fatalf("health of other spaces must be hidden: %+v", st.Health)
	}
	w = e.do(req{method: "GET", path: "/api/activity", token: tok})
	var items []agent.Activity
	_ = json.Unmarshal(w.Body.Bytes(), &items)
	if len(items) != 2 || items[0].Path != "a.txt" || items[1].Agent != "ci" {
		t.Fatalf("activity must show S1 and the agent's own actions only: %+v", items)
	}
	// an all-spaces agent gets the response untouched
	_, all, _ := e.a.CreateAgentClient("all", agent.MCPRead, nil)
	w = e.do(req{method: "GET", path: "/api/activity", token: all})
	_ = json.Unmarshal(w.Body.Bytes(), &items)
	if len(items) != 4 {
		t.Fatalf("unscoped agent must see everything: %+v", items)
	}
}

func TestTokenAndNameIdentity(t *testing.T) {
	agent.ApprovalTimeout = 2 * time.Second
	e := newEnv(t, "")
	view, tok, err := e.a.CreateAgentClient("CI bot", agent.MCPManage, nil)
	if err != nil || !strings.HasPrefix(tok, "fna_") {
		t.Fatal(err, tok)
	}
	// the token identifies the client even when the reported name differs
	if w := e.do(req{method: "POST", path: "/api/spaces/S1/leave", token: tok, name: "claude-code"}); w.Code != 200 {
		t.Fatalf("token client: %d %s", w.Code, w.Body)
	}
	if acts := e.a.Activity("", 10); len(acts) == 0 || acts[0].Agent != "CI bot" || acts[0].FolderID != "os-1" {
		t.Fatalf("audit must name the agent and space: %+v", acts)
	}
	if w := e.do(req{method: "GET", path: "/api/state", token: "fna_wrong"}); w.Code != 401 {
		t.Fatalf("unknown token must be refused: %d", w.Code)
	}
	// a name alone: separate client, created at the default level (off)
	asked := answer(t, e.a, decline)
	if w := e.do(req{method: "GET", path: "/api/state", name: "claude-code"}); w.Code != 403 {
		t.Fatalf("named client at default off: %d", w.Code)
	}
	asked()
	c := grantOf(t, e.a, "claude-code")
	if c.ByToken || c.Level != "" || c.Effective != agent.MCPOff {
		t.Fatalf("named client: %+v", c)
	}
	// revoking the token stops it
	if err := e.a.RevokeAgentClient(view.ID); err != nil {
		t.Fatal(err)
	}
	if w := e.do(req{method: "GET", path: "/api/state", token: tok}); w.Code != 401 {
		t.Fatalf("revoked token must be refused: %d", w.Code)
	}
	// revoking a named client switches it off instead of deleting it
	_ = e.a.UpdateAgentClient(c.ID, ptr(agent.MCPManage), nil)
	_ = e.a.RevokeAgentClient(c.ID)
	if c = grantOf(t, e.a, "claude-code"); c.Effective != agent.MCPOff {
		t.Fatalf("revoked named client must be off: %+v", c)
	}
}

func ptr(s string) *string { return &s }

func TestLegacyLevelMigration(t *testing.T) {
	e := newEnv(t, `{"mcp":"manage"}`)
	// an old bridge (no name, no token) keeps working
	if w := e.do(req{method: "POST", path: "/api/spaces/S2/leave"}); w.Code != 200 {
		t.Fatalf("anonymous at legacy manage: %d", w.Code)
	}
	// a new named client follows the legacy level for all spaces
	if w := e.do(req{method: "POST", path: "/api/spaces", name: "claude-code"}); w.Code != 200 {
		t.Fatalf("named at legacy manage: %d", w.Code)
	}
	c := grantOf(t, e.a, "claude-code")
	if c.Level != "" || c.Effective != agent.MCPManage || len(c.Spaces) != 0 {
		t.Fatalf("named client must follow the default: %+v", c)
	}
	// changing the default changes clients that follow it
	level(t, e.a, agent.MCPRead)
	if c = grantOf(t, e.a, "claude-code"); c.Effective != agent.MCPRead {
		t.Fatalf("default not followed: %+v", c)
	}
	// and the file keeps the legacy field
	b, _ := os.ReadFile(filepath.Join(e.a.Dir(), "client.json"))
	if !strings.Contains(string(b), `"mcp": "read"`) || !strings.Contains(string(b), `"claude-code"`) {
		t.Fatalf("client.json: %s", b)
	}
}

func TestApprovalGrantsSpaceAndNewSpace(t *testing.T) {
	agent.ApprovalTimeout = 2 * time.Second
	e := newEnv(t, "")
	// off → asks about the space S2 (from the path); allow read for it
	asked := answer(t, e.a, func(ap *agent.Approval) (bool, string, string) { return true, agent.MCPRead, agent.ScopeSpace })
	if w := e.do(req{method: "GET", path: "/api/spaces/S2/versions", name: "claude-code"}); w.Code != 200 {
		t.Fatalf("approved: %d %s", w.Code, w.Body)
	}
	if ap, _ := asked(); ap.SpaceName != "docs" || ap.Scope != agent.ScopeSpace || ap.Narrows {
		t.Fatalf("dialog: %+v", ap)
	}
	c := grantOf(t, e.a, "claude-code")
	if c.Effective != agent.MCPRead || len(c.Spaces) != 1 || c.Spaces[0].FolderID != "os-2" {
		t.Fatalf("grant after approval: %+v", c)
	}
	// S1 is not in the grant
	asked = answer(t, e.a, decline)
	if w := e.do(req{method: "GET", path: "/api/spaces/S1/versions", name: "claude-code"}); w.Code != 403 {
		t.Fatalf("other space: %d", w.Code)
	}
	asked()
	// a hint about S1 on a state read asks for that space too
	asked = answer(t, e.a, decline)
	e.do(req{method: "GET", path: "/api/state", name: "claude-code", hint: "agent-x"})
	if ap, _ := asked(); ap.SpaceID != "os-1" {
		t.Fatalf("hint must name the space: %+v", ap)
	}
	// creating a space: one-time approval for the new space only
	asked = answer(t, e.a, func(ap *agent.Approval) (bool, string, string) { return true, agent.MCPManage, agent.ScopeNew })
	if w := e.do(req{method: "POST", path: "/api/spaces", name: "claude-code"}); w.Code != 200 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	if ap, _ := asked(); ap.Scopes[0] != agent.ScopeNew {
		t.Fatalf("create dialog: %+v", ap)
	}
	c = grantOf(t, e.a, "claude-code")
	got := []string{}
	for _, s := range c.Spaces {
		got = append(got, s.FolderID)
	}
	if c.Effective != agent.MCPManage || fmt.Sprint(got) != "[os-2 os-3]" {
		t.Fatalf("new space not granted: %+v", c)
	}
	if acts := e.a.Activity("os-3", 5); len(acts) != 1 || acts[0].Agent != "claude-code" {
		t.Fatalf("create not audited on the new space: %+v", e.a.Activity("", 5))
	}
	// "all spaces" removes the limit
	asked = answer(t, e.a, func(ap *agent.Approval) (bool, string, string) { return true, agent.MCPRead, agent.ScopeAll })
	if w := e.do(req{method: "GET", path: "/api/spaces/S1/versions", name: "claude-code"}); w.Code != 200 {
		t.Fatalf("all: %d", w.Code)
	}
	asked()
	if c = grantOf(t, e.a, "claude-code"); len(c.Spaces) != 0 || c.Effective != agent.MCPManage {
		t.Fatalf("all-spaces grant (level must not drop): %+v", c)
	}
	// an all-spaces reader asking to manage one space: preselect "all"
	_ = e.a.UpdateAgentClient(c.ID, ptr(agent.MCPRead), nil)
	asked = answer(t, e.a, decline)
	e.do(req{method: "POST", path: "/api/spaces/S1/leave", name: "claude-code"})
	if ap, _ := asked(); ap.Scope != agent.ScopeAll || !ap.Narrows {
		t.Fatalf("wide reader: %+v", ap)
	}
}

func TestIntentAsksForManageOnce(t *testing.T) {
	agent.ApprovalTimeout = 2 * time.Second
	e := newEnv(t, "")
	asked := answer(t, e.a, func(ap *agent.Approval) (bool, string, string) { return true, "", "" })
	if w := e.do(req{method: "GET", path: "/api/state", name: "cursor", hint: "docs", intent: "manage"}); w.Code != 200 {
		t.Fatalf("%d", w.Code)
	}
	if ap, _ := asked(); ap.Level != agent.MCPManage || ap.SpaceID != "os-2" {
		t.Fatalf("intent: %+v", ap)
	}
	// the following change needs no second dialog
	if w := e.do(req{method: "PATCH", path: "/api/spaces/S2", name: "cursor"}); w.Code != 200 {
		t.Fatalf("change after one approval: %d", w.Code)
	}
}

func TestSettingsAndApprovalsUnreachable(t *testing.T) {
	e := newEnv(t, `{"mcp":"manage"}`)
	for _, p := range [][2]string{{"POST", "/api/approvals/x"}, {"GET", "/api/agents"}, {"POST", "/api/agents"},
		{"PATCH", "/api/agents/x"}, {"DELETE", "/api/agents/x"}, {"GET", "/api/mcp"}} {
		if w := e.do(req{method: p[0], path: p[1], name: "claude-code"}); w.Code != 403 {
			t.Fatalf("%v must be refused for agents: %d", p, w.Code)
		}
	}
	for _, c := range *e.calls {
		if strings.Contains(c, "approvals") || strings.Contains(c, "agents") {
			t.Fatalf("reached the API: %s", c)
		}
	}
}
