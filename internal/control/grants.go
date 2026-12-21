package control

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strconv"

	"github.com/Bizenits/FerryNest/internal/agent"
)

// Headers the `ferrynest mcp` bridge sends with every request. Values are
// URL path-escaped.
const (
	HeaderAgentName    = "X-FerryNest-Agent-Name"    // MCP clientInfo.name (self-reported label)
	HeaderAgentVersion = "X-FerryNest-Agent-Version" // MCP clientInfo.version
	HeaderAgentToken   = "X-FerryNest-Agent-Token"   // optional agent token (strong identity)
	HeaderSpaceHint    = "X-FerryNest-Space"         // the space a tool call is about (name, id or path)
	HeaderIntent       = "X-FerryNest-Intent"        // "manage" when the tool will change something
)

// How a request is checked against the agent's grant
// ---------------------------------------------------
//
// To make a new endpoint available to agents, add ONE line to readRules or
// manageRules in control.go (method, path, level, whether it is a change).
// Its space scope then follows from the path:
//
//   - /api/spaces/{id}/… : the request addresses that space; an agent
//     limited to some spaces needs that space in its grant (or the user's
//     approval, which can add it). Nothing else to do.
//   - an endpoint that creates spaces or affects every space (account
//     wide): also add it to wideRules below; it then needs an all-spaces
//     grant or an approval.
//   - an endpoint that returns data about several spaces: also add a
//     filter to responseFilters below, so space-limited agents only see
//     their spaces.
//
// Endpoints on neither list are refused; approval endpoints must never be
// added (an agent must not be able to approve its own request).

// spacePath extracts the space id from /api/spaces/{id}[/...].
var spacePath = regexp.MustCompile(`^/api/spaces/([^/]+)(?:/|$)`)

type wideRule struct {
	method string
	re     *regexp.Regexp
	// createsSpace: the response {"id": …} is a new space that a one-time
	// approval can grant on its own ("only the new space").
	createsSpace bool
}

var wideRules = []wideRule{
	{"POST", regexp.MustCompile(`^/api/spaces$`), true},
	{"POST", regexp.MustCompile(`^/api/legacy/migrate$`), false},
	{"POST", regexp.MustCompile(`^/api/link$`), false}, // a new computer gets every space
}

func matchWide(method, path string) (bool, bool) {
	for _, r := range wideRules {
		if r.method == method && r.re.MatchString(path) {
			return true, r.createsSpace
		}
	}
	return false, false
}

// responseFilters trim responses for agents limited to some spaces.
var responseFilters = map[string]func(body []byte, g agent.AgentGrant) ([]byte, error){
	"GET /api/state": func(body []byte, g agent.AgentGrant) ([]byte, error) {
		var s agent.AppState
		if err := json.Unmarshal(body, &s); err != nil {
			return nil, err
		}
		agent.FilterState(&s, g)
		return json.Marshal(s)
	},
	"GET /api/activity": func(body []byte, g agent.AgentGrant) ([]byte, error) {
		var items []agent.Activity
		if err := json.Unmarshal(body, &items); err != nil {
			return nil, err
		}
		return json.Marshal(agent.FilterActivity(items, g))
	},
}

func header(r *http.Request, name string) string {
	v := r.Header.Get(name)
	if u, err := url.PathUnescape(v); err == nil {
		return u
	}
	return v
}

func identity(r *http.Request) agent.AgentIdentity {
	return agent.AgentIdentity{Name: header(r, HeaderAgentName), Version: header(r, HeaderAgentVersion), Token: r.Header.Get(HeaderAgentToken)}
}

// recorder buffers a response so it can be filtered or inspected.
type recorder struct {
	h    http.Header
	code int
	buf  bytes.Buffer
}

func newRecorder() *recorder                    { return &recorder{h: http.Header{}, code: 200} }
func (r *recorder) Header() http.Header         { return r.h }
func (r *recorder) WriteHeader(c int)           { r.code = c }
func (r *recorder) Write(b []byte) (int, error) { return r.buf.Write(b) }
func (r *recorder) flush(w http.ResponseWriter, body []byte) {
	for k, v := range r.h {
		w.Header()[k] = v
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(r.code)
	_, _ = w.Write(body)
}
