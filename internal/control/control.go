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
		level := s.A.MCPLevel()
		if r.Method == "GET" && r.URL.Path == "/api/control/ping" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"level": level, "version": s.Version, "lang": s.A.Lang()})
			return
		}
		act := parseAction(r.Header.Get("X-FerryNest-Action"))
		if r.Method == "POST" && r.URL.Path == "/api/agent/join" {
			s.join(w, r)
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
		if rank(level) < rank(need) {
			// Ask the user right away instead of failing: one click in FerryNest.
			key, args := act.K, act.A
			if need == agent.MCPRead || key == "" {
				key, args = "read", nil
			}
			if !s.A.RequestPermission(r.Context(), need, s.A.AgentActionText(key, args, false)) {
				deny(w, http.StatusForbidden, "The user did not grant permission (declined or no answer within 2 minutes). Do not retry automatically; ask the user.")
				return
			}
		}
		if write && !s.allowWrite() {
			deny(w, http.StatusTooManyRequests, "Too many changes: at most 30 per minute. Wait and try again.")
			return
		}
		sw := &statusWriter{ResponseWriter: w, code: 200}
		s.API.ServeHTTP(sw, r)
		if write && sw.code < 300 {
			summary := r.Method + " " + r.URL.Path
			if act.K != "" {
				summary = s.A.AgentActionText(act.K, act.A, true)
			}
			s.A.RecordAgentAction(truncate(summary, 200))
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
func (s *Server) join(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Link string `json:"link"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&req); err != nil {
		deny(w, http.StatusBadRequest, "invalid request")
		return
	}
	res, err := s.A.AgentJoin(r.Context(), req.Link)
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
