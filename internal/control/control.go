// Package control exposes the client's local API to the `ferrynest mcp`
// bridge on a loopback port. Access is gated by the user's AI agent
// permission level (off / read / manage) and every change made through it
// is recorded in the activity feed.
package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sync"
	"time"

	"github.com/Bizenits/FerryNest/internal/agent"
)

// Info is written to <configdir>/control.json for the MCP bridge.
type Info struct {
	URL     string `json:"url"`
	Token   string `json:"token"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

func InfoPath(dir string) string { return filepath.Join(dir, "control.json") }

// ReadInfo loads control.json from dir.
func ReadInfo(dir string) (*Info, error) {
	b, err := os.ReadFile(InfoPath(dir))
	if err != nil {
		return nil, err
	}
	var i Info
	if err := json.Unmarshal(b, &i); err != nil {
		return nil, err
	}
	return &i, nil
}

type rule struct {
	method string
	re     *regexp.Regexp
	write  bool
}

var (
	idSeg = `[^/]+`
	// Read-only endpoints an agent may use.
	readRules = []rule{
		{"GET", regexp.MustCompile(`^/api/state$`), false},
		{"GET", regexp.MustCompile(`^/api/activity$`), false},
		{"GET", regexp.MustCompile(`^/api/templates$`), false},
		{"GET", regexp.MustCompile(`^/api/legacy$`), false},
		{"GET", regexp.MustCompile(`^/api/spaces/` + idSeg + `/versions$`), false},
		{"GET", regexp.MustCompile(`^/api/spaces/` + idSeg + `/conflicts$`), false},
		{"POST", regexp.MustCompile(`^/api/inspect$`), false},                   // no side effects
		{"POST", regexp.MustCompile(`^/api/spaces/` + idSeg + `/scan$`), false}, // only re-reads the disk
		// agent guard: list and compare checkpoints, verify content
		{"GET", regexp.MustCompile(`^/api/spaces/` + idSeg + `/(checkpoints|verify)$`), false},
		{"GET", regexp.MustCompile(`^/api/spaces/` + idSeg + `/checkpoints/` + idSeg + `/diff$`), false},
	}
	// Additional endpoints at the "manage" level. Deliberately absent:
	// deleting spaces, removing devices, logout, account and settings.
	manageRules = []rule{
		{"POST", regexp.MustCompile(`^/api/spaces$`), true},
		{"PATCH", regexp.MustCompile(`^/api/spaces/` + idSeg + `$`), true},
		{"POST", regexp.MustCompile(`^/api/spaces/` + idSeg + `/(join|leave|restore|conflicts)$`), true},
		{"PUT", regexp.MustCompile(`^/api/spaces/` + idSeg + `/members/` + idSeg + `$`), true},
		{"POST", regexp.MustCompile(`^/api/link$`), true},
		{"POST", regexp.MustCompile(`^/api/legacy/migrate$`), true},
		// agent guard: create and restore checkpoints. Deliberately absent:
		// releasing held deletions, guard settings, deleting checkpoints.
		{"POST", regexp.MustCompile(`^/api/spaces/` + idSeg + `/checkpoints$`), true},
		{"POST", regexp.MustCompile(`^/api/spaces/` + idSeg + `/checkpoints/` + idSeg + `/restore$`), true},
		// fleet: write leases, holding incoming changes, agent-device links
		// (breaking another computer's lease stays with the user)
		{"POST", regexp.MustCompile(`^/api/spaces/` + idSeg + `/(lease|hold)$`), true},
		{"DELETE", regexp.MustCompile(`^/api/spaces/` + idSeg + `/(lease|hold)$`), true},
		{"POST", regexp.MustCompile(`^/api/agent-links$`), true},
	}
)

func match(rules []rule, method, path string) (bool, bool) {
	for _, r := range rules {
		if r.method == method && r.re.MatchString(path) {
			return true, r.write
		}
	}
	return false, false
}

// Server is the loopback control endpoint.
type Server struct {
	A       *agent.Agent
	API     http.Handler
	Version string

	token string
	mu    sync.Mutex
	hits  []time.Time
}

const writesPerMinute = 30

func (s *Server) allowWrite() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	cut := time.Now().Add(-time.Minute)
	keep := s.hits[:0]
	for _, t := range s.hits {
		if t.After(cut) {
			keep = append(keep, t)
		}
	}
	s.hits = keep
	if len(s.hits) >= writesPerMinute {
		return false
	}
	s.hits = append(s.hits, time.Now())
	return true
}

func deny(w http.ResponseWriter, code int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}

type statusWriter struct {
	http.ResponseWriter
	code int
}

func (w *statusWriter) WriteHeader(c int) { w.code = c; w.ResponseWriter.WriteHeader(c) }

// Handler returns the gated handler (exported for tests).
func (s *Server) Handler(token string) http.Handler {
	s.token = token
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
			deny(w, http.StatusForbidden, "forbidden host")
			return
		}
		if r.Header.Get("Authorization") != "Bearer "+s.token {
			deny(w, http.StatusUnauthorized, "invalid control token")
			return
		}
		ident := identity(r)
		grant, err := s.A.ResolveAgent(ident)
		if err != nil {
			deny(w, http.StatusUnauthorized, "Unknown or revoked agent token. Ask the user to add this agent again in FerryNest (Settings → AI agents) and update the token.")
			return
		}
		if r.Method == "GET" && r.URL.Path == "/api/control/ping" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"level": grant.Level, "version": s.Version, "lang": s.A.Lang(),
				"agent": grant.Name, "allSpaces": grant.AllSpaces()})
			return
		}
		act := parseAction(r.Header.Get("X-FerryNest-Action"))
		if r.Method == "POST" && r.URL.Path == "/api/agent/join" {
			s.join(w, r, grant)
			return
		}
		need := ""
		ok, write := match(readRules, r.Method, r.URL.Path)
		if ok {
			need = agent.MCPRead
		} else if ok, write = match(manageRules, r.Method, r.URL.Path); ok {
			need = agent.MCPManage
		}
		if !ok {
			deny(w, http.StatusForbidden, "Agents are not allowed to do this. Deleting spaces, removing devices, signing out and changing settings can only be done by the user in the FerryNest app.")
			return
		}

		// Which space does the request concern?
		folder, spaceAddressed := "", false
		if m := spacePath.FindStringSubmatch(r.URL.Path); m != nil {
			spaceAddressed = true
			if fid, _, known := s.A.SpaceFolder(m[1]); known {
				folder = fid
			} else if !grant.AllSpaces() {
				deny(w, http.StatusNotFound, "No such space, or it is not shared with this agent.")
				return
			}
		} else if r.Method == "GET" {
			// the tool call is about this space: lets a limited agent ask
			// for it instead of silently seeing a filtered list
			folder = s.A.ResolveSpaceRef(header(r, HeaderSpaceHint))
		}
		wide, creates := matchWide(r.Method, r.URL.Path)
		levelOK := rank(grant.Level) >= rank(need)
		scopeOK := grant.AllSpaces() || (!wide && (folder == "" || grant.Allows(folder)))
		oneTime := false // "only the new space" approval for this create
		if !levelOK || !scopeOK {
			ask := need
			if header(r, HeaderIntent) == agent.MCPManage && !spaceAddressed && !wide {
				ask = agent.MCPManage // the tool will change something next: ask once
			}
			key, args := act.K, act.A
			if need == agent.MCPRead || key == "" {
				key, args = "read", nil
				if ask == agent.MCPManage {
					key = "manage"
				}
			}
			choice, approved := s.A.RequestAgentPermission(r.Context(), agent.AgentPermissionRequest{
				Grant: grant, Level: ask, FolderID: folder, NewSpace: creates, Reason: s.A.AgentActionText(key, args, false)})
			if !approved {
				deny(w, http.StatusForbidden, "The user did not grant permission (declined or no answer within 2 minutes). Do not retry automatically; ask the user.")
				return
			}
			grant, _ = s.A.ResolveAgent(ident)
			oneTime = creates && choice.Scope == agent.ScopeNew && rank(choice.Level) >= rank(need)
			levelOK = rank(grant.Level) >= rank(need) || oneTime
			scopeOK = oneTime || grant.AllSpaces() || (!wide && (folder == "" || grant.Allows(folder)))
			if !levelOK || !scopeOK {
				deny(w, http.StatusForbidden, "The user allowed less than this needs (access level or spaces). Do not retry automatically; tell the user what you were trying to do.")
				return
			}
		}
		if write && !s.allowWrite() {
			deny(w, http.StatusTooManyRequests, "Too many changes: at most 30 per minute. Wait and try again.")
			return
		}
		filter := responseFilters[r.Method+" "+r.URL.Path]
		if filter != nil && grant.AllSpaces() {
			filter = nil
		}
		var code int
		var created struct {
			ID string `json:"id"`
		}
		if filter != nil || (creates && grant.ClientID != "") {
			rec := newRecorder()
			s.API.ServeHTTP(rec, r)
			body := rec.buf.Bytes()
			if filter != nil && rec.code < 300 {
				if fb, err := filter(body, grant); err == nil {
					body = fb
				} else {
					deny(w, http.StatusInternalServerError, "could not filter the response")
					return
				}
			}
			if creates && rec.code < 300 {
				_ = json.Unmarshal(body, &created)
			}
			code = rec.code
			rec.flush(w, body)
		} else {
			sw := &statusWriter{ResponseWriter: w, code: 200}
			s.API.ServeHTTP(sw, r)
			code = sw.code
		}
		if code >= 300 {
			return
		}
		if created.ID != "" {
			if fid, _, ok := s.A.SpaceFolder(created.ID); ok {
				folder = fid
				if oneTime || !grant.AllSpaces() {
					s.A.GrantAgentSpace(grant.ClientID, fid, need)
				}
			}
		}
		if write {
			summary := r.Method + " " + r.URL.Path
			if act.K != "" {
				summary = s.A.AgentActionText(act.K, act.A, true)
			}
			s.A.RecordAgentActionBy(grant.Name, folder, truncate(summary, 200))
		}
	})
}

func rank(l string) int {
	return map[string]int{agent.MCPOff: 0, agent.MCPRead: 1, agent.MCPManage: 2}[l]
}

// Action is the structured description an agent attaches to a change.
type Action struct {
	K string   `json:"k"`
	A []string `json:"a,omitempty"`
}

func parseAction(h string) Action {
	var a Action
	if v, err := url.PathUnescape(h); err == nil {
		_ = json.Unmarshal([]byte(v), &a)
	}
	return a
}

// join handles agent-initiated pairing. Always requires a click from the
// user, whatever the current permission level.
func (s *Server) join(w http.ResponseWriter, r *http.Request, g agent.AgentGrant) {
	var req struct {
		Link string `json:"link"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		deny(w, http.StatusBadRequest, "invalid request")
		return
	}
	res, err := s.A.AgentJoinFor(r.Context(), req.Link, g)
	if err != nil {
		msg := err.Error()
		var ue *agent.UserError
		if errors.As(err, &ue) {
			msg = ue.Localize("en") // agent-facing
		}
		deny(w, http.StatusBadRequest, msg)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(res)
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Serve listens on a random loopback port, publishes control.json and
// serves until ctx is done.
func (s *Server) Serve(ctx context.Context) error {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	token := hex.EncodeToString(b)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	info := Info{URL: "http://" + l.Addr().String(), Token: token, PID: os.Getpid(), Version: s.Version}
	data, _ := json.MarshalIndent(info, "", "  ")
	path := InfoPath(s.A.Dir())
	if err := os.WriteFile(path, data, 0o600); err != nil {
		l.Close()
		return fmt.Errorf("write control.json: %w", err)
	}
	hs := &http.Server{Handler: s.Handler(token), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		_ = os.Remove(path)
		sc, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = hs.Shutdown(sc)
	}()
	if err := hs.Serve(l); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Start runs Serve in the background, logging failures.
func Start(ctx context.Context, a *agent.Agent, api http.Handler, version string) {
	s := &Server{A: a, API: api, Version: version}
	go func() {
		if err := s.Serve(ctx); err != nil {
			log.Printf("agent control endpoint: %v", err)
		}
	}()
}
