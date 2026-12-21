package mcpserver

import (
	"context"
	"fmt"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Prompts: ready-made workflows a user can pick in their MCP client
// (e.g. "/mcp__ferrynest__check-before-shutdown" in Claude Code). Each one
// is a user message that tells the agent which FerryNest tools to use.

type promptDef struct {
	p     *mcp.Prompt
	build func(args map[string]string) (string, error)
}

func arg(args map[string]string, k string) string { return strings.TrimSpace(args[k]) }

var prompts = []promptDef{
	{&mcp.Prompt{Name: "sync-project", Title: "Sync this project to my other computers",
		Description: "Make sure a project folder syncs to the user's other computers (create a space if needed) and is up to date there.",
		Arguments:   []*mcp.PromptArgument{{Name: "path", Title: "Project folder", Description: "absolute path of the project folder (default: the current working directory)"}}},
		func(a map[string]string) (string, error) {
			path := arg(a, "path")
			if path == "" {
				path = "the current working directory (use its absolute path)"
			}
			return fmt.Sprintf(`Make sure the project folder %s syncs to my other computers with FerryNest.
1. Call locate_path on the folder.
2. If it is not in a space yet: tell me which folder you will share, then call create_space. Check its ignore rules with get_space: build output, dependencies, agent-local files (.claude, .octop, .mindpool) and secrets (.env, keys) must not sync. Use update_ignore if something is missing.
3. If it is already in a space: call get_space and report failed files, conflicts (list_conflicts) and computers that are not connected.
4. Call wait_for_sync for the space (call it again while it returns stillSyncing) and tell me which computers now have the latest version.
Do not delete files.`, path), nil
		}},
	{&mcp.Prompt{Name: "check-before-shutdown", Title: "Check before I shut down this computer",
		Description: "Check that everything changed on this computer has reached another computer, so it is safe to shut down or leave.",
		Arguments:   []*mcp.PromptArgument{{Name: "space", Title: "Space", Description: "only check this space (default: all spaces synced here)"}}},
		func(a map[string]string) (string, error) {
			which := "every space synced on this computer (sync_status lists them; skip spaces with state notHere)"
			if s := arg(a, "space"); s != "" {
				which = fmt.Sprintf("the space %q", s)
			}
			return fmt.Sprintf(`I am about to shut down this computer. Check with FerryNest whether that is safe, for %s:
1. For each space call wait_for_sync (it rescans first; call again while it returns stillSyncing, at most 3 times per space).
2. Call list_conflicts for each space.
3. Answer with one line per space: safe (at least one other computer has everything), or NOT safe and why (which computer is offline, what is still uploading, failed files, paused). End with a clear yes/no: can I shut down now?
Do not change anything.`, which), nil
		}},
	{&mcp.Prompt{Name: "recover-file", Title: "Recover an earlier version of a file",
		Description: "Find older versions of a file in FerryNest's history and restore the right one.",
		Arguments: []*mcp.PromptArgument{
			{Name: "path", Title: "File", Description: "the file (absolute path, or path inside a space)", Required: true},
			{Name: "when", Title: "When", Description: "roughly when the good version existed, e.g. yesterday 5pm"}}},
		func(a map[string]string) (string, error) {
			path := arg(a, "path")
			if path == "" {
				return "", fmt.Errorf("missing argument path")
			}
			when := ""
			if w := arg(a, "when"); w != "" {
				when = fmt.Sprintf(" I want the version from about %s.", w)
			}
			return fmt.Sprintf(`I need an earlier version of %s back.%s
1. Use locate_path (for an absolute path) to find its space and relative path.
2. Call list_versions with that space and the relative path as pathPrefix, and show me the versions (time, size) – newest first.
3. Suggest the version that fits best and ask me before restoring it. Then call restore_version with its versionTime; the current file is saved to history first, so this can be undone.
4. If the file has a conflict copy, check list_conflicts too.`, path, when), nil
		}},
}

func (b *Bridge) addPrompts(s *mcp.Server) {
	for _, d := range prompts {
		d := d
		s.AddPrompt(d.p, func(ctx context.Context, req *mcp.GetPromptRequest) (*mcp.GetPromptResult, error) {
			text, err := d.build(req.Params.Arguments)
			if err != nil {
				return nil, err
			}
			return &mcp.GetPromptResult{Description: d.p.Description,
				Messages: []*mcp.PromptMessage{{Role: "user", Content: &mcp.TextContent{Text: text}}}}, nil
		})
	}
}
