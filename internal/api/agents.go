package api

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/Bizenits/FerryNest/internal/agent"
	"github.com/Bizenits/FerryNest/internal/platform"
)

// agentRoutes registers Settings → AI agents. None of these routes is on the
// agent control endpoint's allowlist: only the user manages agents.
func (s *Server) agentRoutes(h func(string, func(*http.Request) (any, error))) {
	h("GET /api/agents", func(r *http.Request) (any, error) { return s.A.AgentClients(), nil })
	h("POST /api/agents", func(r *http.Request) (any, error) {
		var req struct {
			Name   string   `json:"name"`
			Level  string   `json:"level"`
			Spaces []string `json:"spaces"`
		}
		if err := read(r, &req); err != nil {
			return nil, err
		}
		v, token, err := s.A.CreateAgentClient(req.Name, req.Level, req.Spaces)
		if err != nil {
			return nil, err
		}
		return map[string]any{"client": v, "token": token, "setup": agentSetup(s.A, token)}, nil
	})
	h("PATCH /api/agents/{id}", func(r *http.Request) (any, error) {
		var req struct {
			Level  *string   `json:"level"`
			Spaces *[]string `json:"spaces"`
		}
		if err := read(r, &req); err != nil {
			return nil, err
		}
		return ok(s.A.UpdateAgentClient(r.PathValue("id"), req.Level, req.Spaces))
	})
	h("DELETE /api/agents/{id}", func(r *http.Request) (any, error) { return ok(s.A.RevokeAgentClient(r.PathValue("id"))) })
}

// agentCommand is how an MCP client starts the bridge on this computer.
func agentCommand(a *agent.Agent) (string, []string) {
	exe, err := os.Executable()
	if err != nil {
		exe = "ferrynest"
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	args := []string{"mcp"}
	if a.Dir() != platform.ConfigDir() {
		args = append(args, "--config-dir", a.Dir())
	}
	return exe, args
}

func shellQuote(s string) string {
	if strings.ContainsAny(s, " \t\"'") {
		return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"`
	}
	return s
}

func tomlString(s string) string {
	b, _ := json.Marshal(s) // JSON string escaping is valid TOML basic-string escaping
	return string(b)
}

// agentSetup returns ready-to-paste configuration that passes token to
// `ferrynest mcp`, for the common MCP clients.
func agentSetup(a *agent.Agent, token string) map[string]string {
	exe, args := agentCommand(a)
	cmd := shellQuote(exe) + " " + strings.Join(args, " ")
	env := map[string]string{"FERRYNEST_AGENT_TOKEN": token}
	jsonCfg, _ := json.MarshalIndent(map[string]any{"mcpServers": map[string]any{
		"ferrynest": map[string]any{"command": exe, "args": args, "env": env}}}, "", "  ")
	quotedArgs := make([]string, len(args))
	for i, x := range args {
		quotedArgs[i] = tomlString(x)
	}
	codex := "[mcp_servers.ferrynest]\ncommand = " + tomlString(exe) + "\nargs = [" + strings.Join(quotedArgs, ", ") + "]\n" +
		"env = { FERRYNEST_AGENT_TOKEN = " + tomlString(token) + " }\n"
	return map[string]string{
		"claudeCode":    "claude mcp add ferrynest -e FERRYNEST_AGENT_TOKEN=" + token + " -- " + cmd,
		"claudeCodeArg": "claude mcp add ferrynest -- " + cmd + " --token " + token,
		"claudeDesktop": string(jsonCfg),
		"cursor":        string(jsonCfg),
		"codex":         codex,
		"env":           "FERRYNEST_AGENT_TOKEN=" + token,
	}
}
