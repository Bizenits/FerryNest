package agent

import (
	"strings"
)

// Descriptions of agent (MCP) actions: what the activity feed shows after
// the fact, and what an approval dialog shows before it.
var agentActions = map[string]struct{ done, ask string }{
	"read":             {"", "查看同步状态、空间和历史版本"},
	"manage":           {"", "查看并管理同步空间"},
	"create_space":     {"智能体新建了同步空间「%s」：%s", "新建同步空间「%s」：%s"},
	"join_space":       {"智能体在本机加入了空间「%s」", "在本机同步空间「%s」"},
	"leave_space":      {"智能体让本机停止同步「%s」（文件保留）", "让本机停止同步「%s」"},
	"pause_space":      {"智能体暂停了「%s」", "暂停「%s」"},
	"resume_space":     {"智能体恢复了「%s」的同步", "恢复「%s」的同步"},
	"invite_device":    {"智能体把「%s」同步到「%s」", "把「%s」同步到「%s」"},
	"update_ignore":    {"智能体修改了「%s」的忽略规则", "修改「%s」的忽略规则"},
	"restore_version":  {"智能体恢复了「%s」中的 %s", "恢复「%s」中的 %s"},
	"resolve_conflict": {"智能体处理了「%s」中的冲突：%s", "处理「%s」中的冲突：%s"},
	"create_link":      {"智能体生成了一个添加电脑的连接链接", "生成添加电脑的连接链接"},
	"migrate":          {"智能体把 Syncthing 文件夹迁移到了 FerryNest：%s", "把 Syncthing 文件夹迁移到 FerryNest：%s"},
}

// AgentActionText renders an agent action in the user's language. done
// selects the past-tense activity text instead of the request text.
func (a *Agent) AgentActionText(key string, args []string, done bool) string {
	t, ok := agentActions[key]
	f := t.ask
	if done {
		f = t.done
	}
	if !ok || f == "" {
		return strings.TrimSpace(key + " " + strings.Join(args, " "))
	}
	n := strings.Count(f, "%s")
	vals := make([]any, n)
	for i := range vals {
		if i < len(args) {
			vals[i] = args[i]
		} else {
			vals[i] = ""
		}
	}
	return a.Tf(f, vals...)
}
