package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type bearerRT struct{ tok string }

func (b bearerRT) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+b.tok)
	return http.DefaultTransport.RoundTrip(r)
}

func mcpConnect(t *testing.T, ts *httptest.Server, tok string) (*mcp.ClientSession, error) {
	t.Helper()
	tr := &mcp.StreamableClientTransport{Endpoint: ts.URL + "/mcp", HTTPClient: &http.Client{Transport: bearerRT{tok}},
		MaxRetries: -1, DisableStandaloneSSE: true}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test"}, nil).Connect(context.Background(), tr, nil)
	if err == nil {
		t.Cleanup(func() { cs.Close() })
	}
	return cs, err
}

func tool(t *testing.T, cs *mcp.ClientSession, name string, args map[string]any, out any) *mcp.CallToolResult {
	t.Helper()
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	if out != nil && !res.IsError {
		b, _ := json.Marshal(res.StructuredContent)
		if err := json.Unmarshal(b, out); err != nil {
			t.Fatal(err)
		}
	}
	return res
}

func errText(r *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range r.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestMCPAuth(t *testing.T) {
	s, ts := testServer(t)
	cl := func(m, p, tok string, b, o any) int { return call(t, ts, m, p, tok, b, o) }
	admin := adminWeb(t, cl)

	post := func(tok string) *http.Response {
		req, _ := http.NewRequest("POST", ts.URL+"/mcp", strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"tools/list"}`))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}
	for _, tok := range []string{"", "fnp_wrong", admin /* web sessions are not agent tokens */} {
		resp := post(tok)
		wa := resp.Header.Get("WWW-Authenticate")
		if resp.StatusCode != 401 || !strings.Contains(wa, `resource_metadata="`+ts.URL+`/.well-known/oauth-protected-resource/mcp"`) {
			t.Fatalf("token %q: %d %q", tok, resp.StatusCode, wa)
		}
	}
	// the metadata it points to names the hub as authorization server
	var prm map[string]any
	resp, _ := http.Get(ts.URL + "/.well-known/oauth-protected-resource/mcp")
	_ = json.NewDecoder(resp.Body).Decode(&prm)
	resp.Body.Close()
	if prm["resource"] != ts.URL+"/mcp" || prm["authorization_servers"].([]any)[0] != ts.URL {
		t.Fatalf("resource metadata: %v", prm)
	}

	var pr patResp
	cl("POST", "/tokens", admin, map[string]any{"name": "agent", "scope": "read"}, &pr)
	cs, err := mcpConnect(t, ts, pr.Token)
	if err != nil {
		t.Fatal(err)
	}
	tl, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	ann := map[string]*mcp.ToolAnnotations{}
	for _, x := range tl.Tools {
		ann[x.Name] = x.Annotations
	}
	for _, n := range []string{"list_devices", "device_status", "list_spaces", "space_progress"} {
		if ann[n] == nil || !ann[n].ReadOnlyHint {
			t.Errorf("%s must be read-only", n)
		}
	}
	for _, n := range []string{"invite_device_to_space", "create_connection_link", "create_invite"} {
		if ann[n] == nil || ann[n].ReadOnlyHint || ann[n].DestructiveHint == nil || *ann[n].DestructiveHint {
			t.Errorf("%s must be a non-destructive write", n)
		}
	}
	if len(tl.Tools) != 7 {
		t.Fatalf("tools: %d", len(tl.Tools))
	}
	// revoking ends access right away
	cl("DELETE", "/tokens/"+pr.Info.ID, admin, nil, nil)
	if resp := post(pr.Token); resp.StatusCode != 401 {
		t.Fatalf("revoked PAT: %d", resp.StatusCode)
	}
	_ = s
}

func TestMCPTools(t *testing.T) {
	_, ts := testServer(t)
	cl := func(m, p, tok string, b, o any) int { return call(t, ts, m, p, tok, b, o) }
	var a LoginResponse
	cl("POST", "/setup", "", map[string]any{"username": "admin", "password": "secret1234", "device": DeviceInfo{DeviceID: fakeID(1), Name: "Mac"}}, &a)
	var link struct{ Code string }
	cl("POST", "/links", a.Token, map[string]any{}, &link)
	var b LoginResponse
	cl("POST", "/join", "", map[string]any{"code": link.Code, "device": DeviceInfo{DeviceID: fakeID(2), Name: "GPU"}}, &b)
	var c LoginResponse
	cl("POST", "/join", "", map[string]any{"code": link.Code, "device": DeviceInfo{DeviceID: fakeID(3), Name: "NAS"}}, &c)
	var sp Space
	cl("POST", "/spaces", a.Token, map[string]any{"name": "thesis", "devices": []string{b.Device.ID}}, &sp)
	cl("PUT", "/spaces/"+sp.ID+"/members/me", b.Token, map[string]any{"status": "joined"}, nil)
	beat := func(tok string, pct float64, need int64) {
		cl("POST", "/heartbeat", tok, map[string]any{"status": DeviceStatus{UpRate: 5,
			Spaces: map[string]SpaceStatus{sp.FolderID: {State: "syncing", Completion: pct, NeedBytes: need}}}}, nil)
	}
	beat(a.Token, 100, 0)
	beat(b.Token, 40, 600)

	var read, manage patResp
	cl("POST", "/tokens", a.Token, map[string]any{"name": "phone", "scope": "read"}, &read)
	cl("POST", "/tokens", a.Token, map[string]any{"name": "ci", "scope": "manage", "days": 30}, &manage)
	rcs, err := mcpConnect(t, ts, read.Token)
	if err != nil {
		t.Fatal(err)
	}

	var devs HubDevicesOut
	tool(t, rcs, "list_devices", nil, &devs)
	if len(devs.Devices) != 3 || !devs.Devices[0].Online || devs.Devices[0].Spaces != 1 {
		t.Fatalf("list_devices: %+v", devs)
	}
	var ds HubDeviceStatusOut
	tool(t, rcs, "device_status", map[string]any{"device": "gpu"}, &ds)
	if ds.Device.Name != "GPU" || len(ds.Spaces) != 1 || ds.Spaces[0].Completion != 40 || ds.Spaces[0].Space != "thesis" {
		t.Fatalf("device_status: %+v", ds)
	}
	if r := tool(t, rcs, "device_status", map[string]any{"device": "nope"}, nil); !r.IsError || !strings.Contains(errText(r), "GPU") {
		t.Fatalf("unknown device must list the computers: %s", errText(r))
	}
	var spaces HubSpacesOut
	tool(t, rcs, "list_spaces", nil, &spaces)
	if len(spaces.Spaces) != 1 || len(spaces.Spaces[0].Members) != 2 {
		t.Fatalf("list_spaces: %+v", spaces)
	}
	raw, _ := json.Marshal(spaces)
	if strings.Contains(string(raw), "path") {
		t.Fatal("no local paths")
	}
	var prog HubProgressOut
	tool(t, rcs, "space_progress", map[string]any{"space": "thesis"}, &prog)
	if prog.AllInSync || len(prog.Devices) != 2 {
		t.Fatalf("space_progress: %+v", prog)
	}
	beat(b.Token, 100, 0)
	tool(t, rcs, "space_progress", map[string]any{"space": sp.ID}, &prog)
	if !prog.AllInSync {
		t.Fatalf("space_progress after sync: %+v", prog)
	}

	// management needs the manage scope
	if r := tool(t, rcs, "invite_device_to_space", map[string]any{"space": "thesis", "device": "NAS"}, nil); !r.IsError || !strings.Contains(errText(r), "read-only") {
		t.Fatalf("read token managed: %s", errText(r))
	}
	mcs, err := mcpConnect(t, ts, manage.Token)
	if err != nil {
		t.Fatal(err)
	}
	var ok HubOKOut
	tool(t, mcs, "invite_device_to_space", map[string]any{"space": "thesis", "device": "NAS", "mode": "receiveonly"}, &ok)
	var st StateView
	cl("GET", "/state", c.Token, nil, &st)
	if !ok.OK || len(st.Spaces) != 1 || st.Spaces[0].member(c.Device.ID).Mode != ModeReceiveOnly {
		t.Fatalf("invite: %+v %+v", ok, st.Spaces)
	}
	var lk HubLinkOut
	tool(t, mcs, "create_connection_link", nil, &lk)
	if !strings.HasPrefix(lk.URL, ts.URL+"/j/") {
		t.Fatalf("link: %+v", lk)
	}
	var li map[string]any
	if c := cl("GET", "/links/"+lk.URL[strings.LastIndex(lk.URL, "/")+1:], "", nil, &li); c != 200 {
		t.Fatalf("link not usable: %d", c)
	}
	var iv HubLinkOut
	tool(t, mcs, "create_invite", map[string]any{"note": "for Dana"}, &iv)
	if !strings.HasPrefix(iv.URL, ts.URL+"/i/") {
		t.Fatalf("invite: %+v", iv)
	}

	// every management call is in the user's audit list
	var au struct{ Entries []AuditEntry }
	cl("GET", "/audit", a.Token, nil, &au)
	if len(au.Entries) != 3 || au.Entries[0].Tool != "create_invite" || au.Entries[2].Detail != "thesis → NAS" || au.Entries[2].Actor != "ci" {
		t.Fatalf("audit: %+v", au.Entries)
	}

	// a non-admin cannot create invites
	bobTok := newUser(t, cl, a.Token, "bob")
	var bm patResp
	cl("POST", "/tokens", bobTok, map[string]any{"name": "bob", "scope": "manage"}, &bm)
	bcs, err := mcpConnect(t, ts, bm.Token)
	if err != nil {
		t.Fatal(err)
	}
	if r := tool(t, bcs, "create_invite", nil, nil); !r.IsError || !strings.Contains(errText(r), "administrator") {
		t.Fatalf("non-admin invite: %s", errText(r))
	}
	// and sees only their own account
	tool(t, bcs, "list_devices", nil, &devs)
	if len(devs.Devices) != 0 {
		t.Fatalf("other user's computers leaked: %+v", devs)
	}
	if r := tool(t, bcs, "space_progress", map[string]any{"space": sp.ID}, nil); !r.IsError {
		t.Fatal("other user's space visible")
	}

	// rate limit: 30 management calls per minute per token
	limited := false
	for i := 0; i < 31; i++ {
		r := tool(t, bcs, "create_connection_link", nil, nil)
		if r.IsError && strings.Contains(errText(r), "rate limit") {
			limited = i == 30 // the 31st call
			break
		}
	}
	if !limited {
		t.Fatal("rate limit not applied after 30 calls")
	}
}
