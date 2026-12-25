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
export FERRYNEST_ENGINE=${FERRYNEST_ENGINE:-$BIN/engine/syncthing}
export FERRYNEST_DEV_NO_LOCAL=1 FERRYNEST_NO_UPDATE_CHECK=1
[ "${RELAY:-}" = 1 ] && export FERRYNEST_DEV_RELAY_ONLY=1

pids=()
cleanup() { for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done; wait 2>/dev/null || true; }
trap cleanup EXIT

fail() { echo "❌ $*"; echo "--- hub log"; tail -20 "$T/hub.log"; for c in A B C; do echo "--- $c log"; tail -30 "$T/$c.log"; done; exit 1; }
pass() { echo "✅ $*"; }

"$BIN/ferrynest-hub" --data "$T/A-home/ferrynest/data" --http 127.0.0.1:$HUB_HTTP --disco 127.0.0.1:28443 --relay 127.0.0.1:32067 --stun 127.0.0.1:33478 >"$T/hub.log" 2>&1 &
pids+=($!)
HUB_PID=$!

start_client() { # name uiPort listenPort
  mkdir -p "$T/$1-home"
  # FERRYNEST_DISCO/RELAY/STUN: ports for the server if this client runs it (step 14)
  HOME="$T/$1-home" FERRYNEST_LISTEN_PORT=$3 FERRYNEST_DISCO=127.0.0.1:28443 FERRYNEST_RELAY=127.0.0.1:32067 FERRYNEST_STUN=127.0.0.1:33478 \
    "$BIN/ferrynest" --headless --config-dir "$T/$1" --port "$2" >>"$T/$1.log" 2>&1 &
  pids+=($!)
  eval "PID_$1=$!"
}
start_client A 28385 32000
start_client B 28386 32001
sleep 1

api() { # client method path [json]
  local port=28385; [ "$1" = B ] && port=28386
  local tok; tok=$(cat "$T/$1/headless-token")
  curl -sS -X "$2" -b "ferrynest=$tok" -H 'Content-Type: application/json' ${4:+-d "$4"} "http://127.0.0.1:$port$3"
}
wait_for() { # description timeout cmd...
  local d=$1 to=$2; shift 2
  for _ in $(seq 1 "$to"); do if "$@" >/dev/null 2>&1; then pass "$d"; return 0; fi; sleep 1; done
  fail "$d (超时 ${to}s)"
}

confirm() { # client name: the user clicks "It is mine" for a new computer
  local id=""
  for _ in $(seq 1 60); do
    id=$(api "$1" GET /api/state | jq -r --arg n "$2" '.newDevices[]? | select(.name == $n) | .id' | head -1)
    if [ -n "$id" ]; then
      api "$1" POST "/api/new-devices/$id/confirm" | grep -q '"ok":true' && { pass "$1 上确认新电脑 $2"; return 0; }
    fi
    sleep 1
  done
  fail "$1 没有询问新电脑 $2"
}
name_of() { api "$1" GET /api/state | jq -r '.me.name'; }

wait_for "客户端 A 引擎就绪" 60 sh -c "curl -s -b ferrynest=\$(cat $T/A/headless-token) http://127.0.0.1:28385/api/state | grep -q '\"running\":true'"
wait_for "客户端 B 引擎就绪" 60 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | grep -q '\"running\":true'"

# 1. A connects to a fresh hub → setup step → creates admin account
r=$(api A POST /api/connect '{"link":"127.0.0.1:28080"}'); echo "$r" | grep -q '"step":"setup"' || fail "全新 Hub 应进入初始化步骤: $r"
r=$(api A POST /api/connect/account '{"step":"setup","hubUrl":"http://127.0.0.1:28080","username":"ceo","password":"secret12345"}')
echo "$r" | grep -q '"error"' || fail "没有初始化码也能创建管理员: $r"
scode=$(cat "$T/A-home/ferrynest/data/setup-code")
grep -q "$scode" "$T/hub.log" || fail "启动日志里应显示初始化码"
r=$(api A POST /api/connect/account "{\"step\":\"setup\",\"hubUrl\":\"http://127.0.0.1:28080\",\"username\":\"ceo\",\"password\":\"secret12345\",\"code\":\"$scode\"}")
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

# 4. B auto-joins; it gets files only after the user confirmed it on A
BP="$T/B-home/FerryNest/demo"
NB=$(name_of B)
wait_for "B 提示等待确认" 30 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | jq -e '.me.unconfirmed' >/dev/null"
sleep 8
[ -e "$BP/src/a.txt" ] && fail "确认之前 B 不应收到任何文件"
pass "确认之前 B 没有收到任何文件"
confirm A "$NB"
wait_for "B 不再等待确认" 30 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | jq -e '.me.unconfirmed != true' >/dev/null"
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
"$BIN/mcpcheck" flow "$BIN/ferrynest" "$T/A" "$P2" || fail "MCP 流程失败"
wait_for "B 收到智能体新建空间中的文件" 60 grep -q "written by agent" "$T/B-home/FerryNest/agent-notes/notes.md"

# 7. history: delete on B, version kept on A
rm "$P/src/a.txt"
wait_for "删除同步到 B" 60 sh -c "[ ! -e '$BP/src/a.txt' ]"
sid=$(echo "$st" | grep -o '"id":"[A-Za-z0-9]*","folderId"' | head -1 | sed -E 's/"id":"([^"]+)".*/\1/')
wait_for "B 的历史版本中可找回被删文件" 30 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/spaces/$sid/versions | grep -q 'src/a.txt'"

# 8. remove device B from A → B is revoked and unpaired
brow=$(api B GET /api/state | grep -o '"rowId":"[A-Za-z0-9]*"' | sed -E 's/.*:"([^"]+)"/\1/')
api A DELETE "/api/devices/$brow" >/dev/null
wait_for "B 被移除后自动停止同步" 60 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | grep -q '\"revoked\":true'"

# 9. B's agent re-adds the computer with a link; the user clicks "Allow"
link2=$(api A POST /api/link | sed -E 's/.*"url":"([^"]+)".*/\1/')
"$BIN/mcpcheck" join "$BIN/ferrynest" "$T/B" "$link2" > "$T/join.out" 2>&1 &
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
wait_for "B 重新加入后自动恢复同步空间" 60 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | grep -q '\"connected\":true'"
confirm A "$NB" # a computer that was removed is asked about again
# wait until files really flow again before the next steps write on B
echo "back again" > "$P/src/rejoined.txt"
wait_for "B 在原来的文件夹里继续同步" 120 grep -q "back again" "$BP/src/rejoined.txt"
[ -e "$T/B-home/FerryNest/demo (2)" ] && fail "重新加入不应另建一个文件夹"

# 10. agent device: scoped link, unattended `ferrynest join` (no dialog)
full=$(api A POST /api/link | sed -E 's/.*"url":"([^"]+)".*/\1/')
mkdir -p "$T/D-home"
set +e
HOME="$T/D-home" FERRYNEST_LISTEN_PORT=32003 timeout 90 "$BIN/ferrynest" join "$full" --config-dir "$T/D" --port 28388 --exit >"$T/D.out" 2>&1
code=$?
set -e
[ "$code" = 2 ] || { cat "$T/D.out"; fail "普通连接链接应被 ferrynest join 拒绝（退出码 $code）"; }
grep -q -- "--allow-full-account" "$T/D.out" || fail "拒绝时应提示 --allow-full-account"
pass "ferrynest join 拒绝普通（整个账号）的连接链接"
alink=$(api A POST /api/agent-links "{\"spaces\":[\"$sid\"],\"mode\":\"receiveonly\",\"ttl\":\"1h\",\"label\":\"e2e\"}" | sed -E 's/.*"url":"([^"]+)".*/\1/')
echo "   智能体设备链接: $alink"
mkdir -p "$T/C-home"
HOME="$T/C-home" FERRYNEST_LISTEN_PORT=32002 "$BIN/ferrynest" join "$alink" --root "$T/C-root" --name runner --config-dir "$T/C" --port 28387 >"$T/C.out" 2>"$T/C.log" &
pids+=($!)
wait_for "智能体设备 C 无人值守加入并收到文件" 120 grep -q "edit from B" "$T/C-root/demo/src/b.txt"
grep -q "agent device: receiveonly" "$T/C.out" || { cat "$T/C.out"; fail "ferrynest join 应打印加入的范围"; }
[ -e "$T/C-root/agent-notes" ] && fail "智能体设备不应收到范围外的空间"
api A GET /api/state | grep -q '"agent":{' || fail "A 的设备列表应标出智能体设备"
api A GET /api/state | jq -e '.newDevices | length == 0' >/dev/null || fail "从 A 生成的智能体链接加入时不应再询问"
pass "智能体设备只同步链接里的空间，设备列表显示到期时间，加入时不用再确认"

# 11. write lease: while A holds it, B syncs the space receive-only
r=$(api A POST "/api/spaces/$sid/lease" '{"minutes":5,"reason":"e2e"}'); echo "$r" | grep -q '"expiresAt"' || fail "A 取得租约失败: $r"
wait_for "B 在 A 持有租约期间变为仅接收" 30 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | grep -q '\"effectiveMode\":\"receiveonly\"'"
r=$(api B POST "/api/spaces/$sid/lease" '{"minutes":5}'); echo "$r" | grep -q '"error"' || fail "B 不应取得被占用的租约: $r"
api A DELETE "/api/spaces/$sid/lease" >/dev/null
wait_for "A 释放租约后 B 恢复双向" 30 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | grep -q '\"effectiveMode\":\"sendreceive\"'"

# 12. hold incoming on A: B's edit waits until A releases
# (B re-joined in step 9, so the space may live in a new folder there)
BP=$(api B GET /api/state | jq -r --arg id "$sid" '.spaces[] | select(.id == $id) | .localPath')
[ -d "$BP" ] || fail "B 上找不到空间 demo 的本地路径"
api A POST "/api/spaces/$sid/hold" '{"minutes":5}' | grep -q '"until"' || fail "A 暂缓接收失败"
sleep 3
echo "while held" > "$BP/src/held.txt"
sleep 15
[ -e "$P/src/held.txt" ] && fail "暂缓期间 A 不应收到 B 的改动"
pass "暂缓接收期间远程改动不落地"
api A DELETE "/api/spaces/$sid/hold" >/dev/null
wait_for "解除暂缓后 A 收到 B 的改动" 60 grep -q "while held" "$P/src/held.txt"

# 13. agent guard: a mass delete on A is held back, B keeps the files, and
#     "restore" brings them back on A; a checkpoint undoes an edit
for i in $(seq 1 60); do echo "doc $i" > "$P/src/doc$i.txt"; done
wait_for "60 个文件同步到 B" 90 sh -c "[ \$(ls '$BP/src' | grep -c '^doc') -eq 60 ]"
api A GET /api/state | jq -e --arg id "$sid" '.spaces[] | select(.id == $id) | .guard.active' >/dev/null || fail "A 上的空间应处于智能体防护中"
rm -f "$P"/src/doc*.txt
wait_for "批量删除被暂停，等待用户决定" 60 sh -c "curl -s -b ferrynest=\$(cat $T/A/headless-token) http://127.0.0.1:28385/api/state | jq -e '.approvals[]? | select(.kind == \"brake\")' >/dev/null"
sleep 10
[ "$(ls "$BP/src" | grep -c '^doc')" -eq 60 ] || fail "删除被暂停期间 B 不应丢文件"
pass "删除被暂停期间 B 上的 60 个文件都还在"
r=$(api A POST "/api/spaces/$sid/guard/hold" '{"choice":"restore"}'); echo "$r" | grep -q '"error"' && fail "恢复失败: $r"
wait_for "选择“恢复这些文件”后 A 找回全部文件" 30 sh -c "[ \$(ls '$P/src' | grep -c '^doc') -eq 60 ]"
sleep 10
[ "$(ls "$BP/src" | grep -c '^doc')" -eq 60 ] || fail "恢复后 B 也应保持 60 个文件"
cp=$(api A POST "/api/spaces/$sid/checkpoints" '{"label":"e2e-before"}' | jq -r '.id')
[ -n "$cp" ] && [ "$cp" != null ] || fail "创建检查点失败"
echo "broken by agent" > "$P/src/doc1.txt"
sleep 8
r=$(api A POST "/api/spaces/$sid/checkpoints/$cp/restore" '{}'); echo "$r" | grep -q '"error"' && fail "回到检查点失败: $r"
grep -q "^doc 1$" "$P/src/doc1.txt" || fail "回到检查点后 doc1.txt 应恢复原内容"
wait_for "检查点恢复的内容同步到 B" 60 grep -q "^doc 1$" "$BP/src/doc1.txt"

# 14. the server was started in a terminal and is gone: the client explains
#     why, finds its data folder, runs it itself, and runs it again after
#     the client restarts
kill "$HUB_PID"; wait "$HUB_PID" 2>/dev/null || true
wait_for "A 发现服务器断开" 90 sh -c "curl -s -b ferrynest=\$(cat $T/A/headless-token) http://127.0.0.1:28385/api/state | jq -e '.hubOnline == false' >/dev/null"
d=$(api A GET /api/hub/diagnose)
echo "$d" | jq -e '.kind == "refused" and .local and .canHost' >/dev/null || fail "诊断应为：服务器在本机但没运行: $d"
pass "诊断：服务器就在这台电脑上，但没有运行"
api A GET /api/hub/server-data | jq -e --arg p "$T/A-home/ferrynest/data" '.[0].path == $p and .[0].ours' >/dev/null || fail "没找到原来的服务器数据: $(api A GET /api/hub/server-data)"
pass "自动找到原来的服务器数据文件夹"
r=$(api A POST /api/hub/host "{\"dir\":\"$T/A-home/ferrynest/data\"}"); echo "$r" | grep -q '"error"' && fail "在客户端里启动服务器失败: $r"
wait_for "A 重新连上由自己运行的服务器" 60 sh -c "curl -s -b ferrynest=\$(cat $T/A/headless-token) http://127.0.0.1:28385/api/state | jq -e '.hubOnline and .hosted.running' >/dev/null"
wait_for "B 也重新连上服务器" 120 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | jq -e '.hubOnline' >/dev/null"
kill "$PID_A"; wait "$PID_A" 2>/dev/null || true
start_client A 28385 32000
wait_for "A 重启后自动再次运行服务器" 90 sh -c "curl -s -b ferrynest=\$(cat $T/A/headless-token) http://127.0.0.1:28385/api/state | jq -e '.hubOnline and .hosted.running' >/dev/null"
echo "after restart" > "$P/src/after.txt"
wait_for "服务器换成客户端运行后同步照常" 120 grep -q "after restart" "$BP/src/after.txt"

echo "🎉 全部通过"
