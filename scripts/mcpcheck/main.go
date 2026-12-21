// mcpcheck drives the real `ferrynest mcp` server like an AI agent would.
// Used by scripts/e2e.sh:
//
//	mcpcheck flow <ferrynest-binary> <config-dir> <new-project-dir>
//	mcpcheck join <ferrynest-binary> <config-dir> <connection-link>
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func fail(f string, a ...any) {
	fmt.Printf("❌ MCP: "+f+"\n", a...)
	os.Exit(1)
}

func main() {
	mode, bin, dir, arg := os.Args[1], os.Args[2], os.Args[3], os.Args[4]
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()
	cmd := exec.Command(bin, "mcp", "--config-dir", dir, "--no-autostart")
	cmd.Stderr = os.Stderr
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "e2e"}, nil).Connect(ctx, &mcp.CommandTransport{Command: cmd}, nil)
	if err != nil {
		fail("connect: %v", err)
	}
	defer cs.Close()

	call := func(name string, args map[string]any) map[string]any {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil {
			fail("%s: %v", name, err)
		}
		if res.IsError {
			var sb strings.Builder
			for _, c := range res.Content {
				if t, ok := c.(*mcp.TextContent); ok {
					sb.WriteString(t.Text)
				}
			}
			fail("%s returned error: %s", name, sb.String())
		}
		var out map[string]any
		b, _ := json.Marshal(res.StructuredContent)
		_ = json.Unmarshal(b, &out)
		return out
	}

	if mode == "join" {
		r := call("join_with_link", map[string]any{"link": arg})
		if r["connected"] != true {
			fail("join_with_link: %v", r)
		}
		fmt.Printf("✅ MCP join_with_link：用户确认后已加入「%v」（智能体权限 %v）\n", r["hubName"], r["agentAccess"])
		return
	}
	project := arg

	tools, err := cs.ListTools(ctx, nil)
	if err != nil || len(tools.Tools) < 20 {
		fail("tools/list: %v (%d tools)", err, len(tools.Tools))
	}
	fmt.Printf("✅ MCP 握手成功，%d 个工具\n", len(tools.Tools))

	st := call("sync_status", nil)
	fmt.Printf("✅ MCP sync_status: %v\n", st["summary"])

	sp := call("create_space", map[string]any{"path": project})
	name := fmt.Sprint(sp["name"])
	fmt.Printf("✅ MCP create_space: 「%s」\n", name)

	w := call("wait_for_sync", map[string]any{"space": name, "timeoutSeconds": 120})
	if w["synced"] != true {
		fail("wait_for_sync not synced: %v", w)
	}
	fmt.Printf("✅ MCP wait_for_sync: %v（%v 秒）\n", w["message"], w["elapsedSeconds"])

	loc := call("locate_path", map[string]any{"path": project + "/notes.md"})
	if loc["inSpace"] != true || loc["relativePath"] != "notes.md" {
		fail("locate_path: %v", loc)
	}
	act := call("recent_activity", map[string]any{"limit": 50})
	if !strings.Contains(fmt.Sprint(act["items"]), "dir:agent") || !strings.Contains(fmt.Sprint(act["items"]), "agent-notes") {
		fail("agent action not in activity feed: %v", act)
	}
	fmt.Println("✅ MCP 操作已记录到文件动态")

	// resources, prompts and changes_since (per-agent features)
	rr, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ferrynest://status"})
	if err != nil || len(rr.Contents) != 1 || !strings.Contains(rr.Contents[0].Text, name) {
		fail("resource ferrynest://status: %v", err)
	}
	if _, err := cs.ReadResource(ctx, &mcp.ReadResourceParams{URI: "ferrynest://spaces/" + name}); err != nil {
		fail("resource ferrynest://spaces/%s: %v", name, err)
	}
	pl, err := cs.ListPrompts(ctx, nil)
	if err != nil || len(pl.Prompts) < 3 {
		fail("prompts/list: %v", err)
	}
	ch := call("changes_since", map[string]any{"space": name})
	if fmt.Sprint(ch["cursor"]) == "" {
		fail("changes_since: no cursor: %v", ch)
	}
	fmt.Printf("✅ MCP 资源、%d 个提示词、changes_since 正常\n", len(pl.Prompts))
}
