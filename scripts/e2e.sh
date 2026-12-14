#!/usr/bin/env bash
# End-to-end test: one hub + two headless clients with the real Syncthing
# engine, all on localhost. Local discovery is disabled so devices can only
# find each other through the hub.
#
#   scripts/e2e.sh            # direct connections via hub discovery
#   RELAY=1 scripts/e2e.sh    # force all traffic through the hub relay
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
BIN=$ROOT/build
T=${E2E_DIR:-$(mktemp -d)}
echo "工作目录: $T"
HUB_HTTP=28080
export FOLDFERRY_ENGINE=${FOLDFERRY_ENGINE:-$BIN/engine/syncthing}
export FOLDFERRY_DEV_NO_LOCAL=1
[ "${RELAY:-}" = 1 ] && export FOLDFERRY_DEV_RELAY_ONLY=1

pids=()
cleanup() { for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done; wait 2>/dev/null || true; }
trap cleanup EXIT

fail() { echo "❌ $*"; echo "--- hub log"; tail -20 "$T/hub.log"; for c in A B; do echo "--- $c log"; tail -30 "$T/$c.log"; done; exit 1; }
pass() { echo "✅ $*"; }

"$BIN/foldferry-hub" --data "$T/hub" --http 127.0.0.1:$HUB_HTTP --disco 127.0.0.1:28443 --relay 127.0.0.1:32067 --stun 127.0.0.1:33478 >"$T/hub.log" 2>&1 &
pids+=($!)

start_client() { # name uiPort listenPort
  mkdir -p "$T/$1-home"
  HOME="$T/$1-home" FOLDFERRY_LISTEN_PORT=$3 "$BIN/foldferry" --headless --config-dir "$T/$1" --port "$2" >"$T/$1.log" 2>&1 &
  pids+=($!)
}
start_client A 28385 32000
start_client B 28386 32001
sleep 1

api() { # client method path [json]
  local port=28385; [ "$1" = B ] && port=28386
  local tok; tok=$(cat "$T/$1/headless-token")
  curl -sS -X "$2" -b "foldferry=$tok" -H 'Content-Type: application/json' ${4:+-d "$4"} "http://127.0.0.1:$port$3"
}
wait_for() { # description timeout cmd...
  local d=$1 to=$2; shift 2
  for _ in $(seq 1 "$to"); do if "$@" >/dev/null 2>&1; then pass "$d"; return 0; fi; sleep 1; done
  fail "$d (超时 ${to}s)"
}

wait_for "客户端 A 引擎就绪" 60 sh -c "curl -s -b foldferry=\$(cat $T/A/headless-token) http://127.0.0.1:28385/api/state | grep -q '\"running\":true'"
wait_for "客户端 B 引擎就绪" 60 sh -c "curl -s -b foldferry=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | grep -q '\"running\":true'"

# 1. A connects to a fresh hub → setup step → creates admin account
r=$(api A POST /api/connect '{"link":"127.0.0.1:28080"}'); echo "$r" | grep -q '"step":"setup"' || fail "全新 Hub 应进入初始化步骤: $r"
r=$(api A POST /api/connect/account '{"step":"setup","hubUrl":"http://127.0.0.1:28080","username":"ceo","password":"secret123"}')
echo "$r" | grep -q '"ok":true' || fail "初始化管理员失败: $r"
pass "A 在客户端内完成 Hub 初始化（管理员 ceo）"

# 2. A creates a connection link, B joins with it in one call
link=$(api A POST /api/link | sed -E 's/.*"url":"([^"]+)".*/\1/')
echo "   连接链接: $link"
r=$(api B POST /api/connect "{\"link\":\"$link\"}"); echo "$r" | grep -q '"done":true' || fail "B 用连接链接加入失败: $r"
pass "B 粘贴连接链接一步加入"

# 3. A creates a space from a project folder
P="$T/A-home/Projects/demo"
mkdir -p "$P/src" "$P/node_modules/left-pad"
echo '{"name":"demo"}' > "$P/package.json"
echo "hello from A" > "$P/src/a.txt"
echo "junk" > "$P/node_modules/left-pad/index.js"
r=$(api A POST /api/inspect "{\"path\":\"$P\"}"); echo "$r" | grep -q '"node"' || fail "未识别出 Node 项目: $r"
pass "自动识别项目类型：$r"
r=$(api A POST /api/spaces "{\"path\":\"$P\",\"templates\":[\"node\"]}"); echo "$r" | grep -q '"folderId"' || fail "创建空间失败: $r"
pass "A 创建同步空间 demo"

# 4. B auto-joins and receives files
BP="$T/B-home/FoldFerry/demo"
wait_for "B 自动加入并收到文件" 90 grep -q "hello from A" "$BP/src/a.txt"
[ -e "$BP/node_modules" ] && fail "node_modules 不应被同步"
pass "node_modules 已按模板忽略"

# 5. reverse direction
echo "edit from B" > "$BP/src/b.txt"
wait_for "B 的修改同步回 A" 60 grep -q "edit from B" "$P/src/b.txt"

# 6. connection kind
st=$(api A GET /api/state)
kind=$(echo "$st" | grep -o '"connection":"[a-z]\+"' | head -1)
echo "   连接方式: $kind"
if [ "${RELAY:-}" = 1 ]; then echo "$kind" | grep -q relay || fail "应通过中继连接"; pass "流量经私有中继转发"; fi

# 7a. AI agent via MCP: create a space and wait until the other computer has it
(cd "$ROOT" && go build -o "$BIN/mcpcheck" ./scripts/mcpcheck) || fail "构建 mcpcheck 失败"
api A PATCH /api/settings '{"mcp":"manage"}' >/dev/null
P2="$T/A-home/Projects/agent-notes"
mkdir -p "$P2" && echo "written by agent" > "$P2/notes.md"
"$BIN/mcpcheck" flow "$BIN/foldferry" "$T/A" "$P2" || fail "MCP 流程失败"
wait_for "B 收到智能体新建空间中的文件" 60 grep -q "written by agent" "$T/B-home/FoldFerry/agent-notes/notes.md"

# 7. history: delete on B, version kept on A
rm "$P/src/a.txt"
wait_for "删除同步到 B" 60 sh -c "[ ! -e '$BP/src/a.txt' ]"
sid=$(echo "$st" | grep -o '"id":"[A-Za-z0-9]*","folderId"' | head -1 | sed -E 's/"id":"([^"]+)".*/\1/')
wait_for "B 的历史版本中可找回被删文件" 30 sh -c "curl -s -b foldferry=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/spaces/$sid/versions | grep -q 'src/a.txt'"

# 8. remove device B from A → B is revoked and unpaired
brow=$(api B GET /api/state | grep -o '"rowId":"[A-Za-z0-9]*"' | sed -E 's/.*:"([^"]+)"/\1/')
api A DELETE "/api/devices/$brow" >/dev/null
wait_for "B 被移除后自动停止同步" 60 sh -c "curl -s -b foldferry=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | grep -q '\"revoked\":true'"

# 9. B's agent re-adds the computer with a link; the user clicks "Allow"
link2=$(api A POST /api/link | sed -E 's/.*"url":"([^"]+)".*/\1/')
"$BIN/mcpcheck" join "$BIN/foldferry" "$T/B" "$link2" > "$T/join.out" 2>&1 &
jpid=$!
approved=""
for _ in $(seq 1 60); do
  aid=$(api B GET /api/state | grep -o '"approvals":\[{"id":"[a-f0-9]*","kind":"join"' | sed -E 's/.*"id":"([a-f0-9]+)".*/\1/' || true)
  if [ -n "$aid" ]; then api B POST "/api/approvals/$aid" '{"approve":true,"grantManage":true}' >/dev/null; approved=1; break; fi
  sleep 1
done
[ -n "$approved" ] || fail "B 没有出现智能体配对请求"
pass "B 弹出配对确认，用户点击“允许”"
wait "$jpid" || { cat "$T/join.out"; fail "智能体配对失败"; }
cat "$T/join.out"
wait_for "B 重新加入后自动恢复同步空间" 60 sh -c "curl -s -b foldferry=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | grep -q '\"connected\":true'"

echo "🎉 全部通过"
