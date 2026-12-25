#!/usr/bin/env bash
# End-to-end test of the LAN host mode: computer A becomes the host (no
# separate server), B finds it on the network and pairs with a 6-digit
# code, chooses where the space goes, moves it, survives an address change
# of the host, and gets removed from one space.
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
BIN=$ROOT/build
T=${E2E_DIR:-$(mktemp -d)}
echo "工作目录: $T"
export FERRYNEST_ENGINE=${FERRYNEST_ENGINE:-$BIN/engine/syncthing}
export FERRYNEST_NO_UPDATE_CHECK=1
export FERRYNEST_LAN_PORT=28029      # UDP discovery port (test only)
export FERRYNEST_LAN_HUB_PORT=28480  # host's HTTPS port (test only)

pids=()
cleanup() { for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done; wait 2>/dev/null || true; }
trap cleanup EXIT
fail() { echo "❌ $*"; for c in A B; do echo "--- $c log"; tail -30 "$T/$c.log"; done; exit 1; }
pass() { echo "✅ $*"; }

declare -A PID
start_client() { # name uiPort listenPort
  mkdir -p "$T/$1-home"
  HOME="$T/$1-home" FERRYNEST_LISTEN_PORT=$3 "$BIN/ferrynest" --headless --config-dir "$T/$1" --port "$2" >>"$T/$1.log" 2>&1 &
  PID[$1]=$!
  pids+=($!)
}
start_client A 28385 32000
start_client B 28386 32001
sleep 1

api() { # client method path [json]
  local port=28385; [ "$1" = B ] && port=28386
  curl -sS -X "$2" -b "ferrynest=$(cat "$T/$1/headless-token")" -H 'Content-Type: application/json' ${4:+-d "$4"} "http://127.0.0.1:$port$3"
}
json() { python3 -c "import json,sys; d=json.load(sys.stdin); print($1)"; }
wait_for() { # description timeout cmd...
  local d=$1 to=$2; shift 2
  for _ in $(seq 1 "$to"); do if "$@" >/dev/null 2>&1; then pass "$d"; return 0; fi; sleep 1; done
  fail "$d (超时 ${to}s)"
}
confirm_new() { # client: the user clicks "It is mine" for the one new computer
  for _ in $(seq 1 60); do
    id=$(api "$1" GET /api/state | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d["newDevices"][0]["id"] if d["newDevices"] else "")')
    [ -n "$id" ] && api "$1" POST "/api/new-devices/$id/confirm" | grep -q '"ok":true' && { pass "$1 上确认了新电脑"; return 0; }
    sleep 1
  done
  fail "$1 没有询问新电脑"
}
ready() { api "$1" GET /api/state | grep -q '"running":true'; }
wait_for "A 引擎就绪" 60 ready A
wait_for "B 引擎就绪" 60 ready B

# 1. A becomes the LAN host with one click
r=$(api A POST /api/lan/host); echo "$r" | grep -q '"ok":true' || fail "A 作为主机失败: $r"
wait_for "A 成为局域网主机并已连接" 30 sh -c "curl -s -b ferrynest=\$(cat $T/A/headless-token) http://127.0.0.1:28385/api/state | grep -q '\"hubOnline\":true'"
hubid=$(api A GET /api/state | json 'd["lan"]["hubId"]')
echo "   主机标识: $hubid"

# 2. A shares a folder before B exists
P="$T/A-home/Projects/design"
mkdir -p "$P" && echo "v1 from A" > "$P/spec.md"
api A POST /api/spaces "{\"path\":\"$P\"}" | grep -q folderId || fail "创建空间失败"
sid=$(api A GET /api/state | json '[s["id"] for s in d["spaces"]][0]')
pass "A 创建空间 design"

# 3. B finds A on the LAN
hosts=$(api B GET /api/lan/hosts)
echo "$hosts" | grep -q "$hubid" || fail "B 没有在局域网中发现 A: $hosts"
url=$(echo "$hosts" | json "[h['url'] for h in d if h['hubId']=='$hubid'][0]")
pass "B 在局域网中发现主机 $url"

# 4. pairing code: a wrong one is refused, the right one works once
code=$(api A POST /api/pair-code | json 'd["code"]')
echo "   配对码: $code"
wrong=$(printf '%06d' $(( (10#$code + 1) % 1000000 )))
r=$(api B POST /api/pair "{\"hubUrl\":\"$url\",\"hubPin\":\"$hubid\",\"code\":\"$wrong\"}")
echo "$r" | grep -q '"error"' || fail "错误的配对码竟然通过了: $r"
pass "错误的配对码被拒绝"
r=$(api B POST /api/pair "{\"hubUrl\":\"$url\",\"hubPin\":\"$hubid\",\"code\":\"$code\"}")
echo "$r" | grep -q '"ok":true' || fail "配对失败: $r"
api A GET "/api/pair-code/$code" | grep -q '"used"' || fail "A 没有看到配对完成"
pass "B 输入配对码加入，A 看到“已加入”"
confirm_new A

# 5. B chooses where the space goes (not the default folder)
wait_for "B 显示“选择要同步的内容”" 30 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | grep -q '\"setupPending\":true'"
BP="$T/B-home/Work/design-copy"
api B POST /api/setup "{\"autoJoin\":true,\"spaces\":[{\"id\":\"$sid\",\"sync\":true,\"path\":\"$BP\"}]}" | grep -q '"ok":true' || fail "提交选择失败"
wait_for "文件同步到 B 自选的位置" 90 grep -q "v1 from A" "$BP/spec.md"
[ -d "$T/B-home/FerryNest/design" ] && fail "不应再放到默认文件夹"

# 6. B moves the space somewhere else; nothing is re-downloaded or deleted
NP="$T/B-home/Elsewhere/design"
api B POST "/api/spaces/$sid/relocate" "{\"path\":\"$NP\",\"move\":true}" | grep -q '"ok":true' || fail "更改位置失败"
wait_for "B 的空间已移动到新位置" 60 sh -c "[ -f '$NP/spec.md' ] && [ ! -e '$BP' ] && curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | grep -q '\"localPath\":\"$NP\"'"
sleep 3
grep -q "v1 from A" "$P/spec.md" || fail "移动后 A 的文件被误删"
echo "v2 from A" > "$P/spec.md"
wait_for "移动后继续同步到新位置" 60 grep -q "v2 from A" "$NP/spec.md"

# 7. every path to the peer was measured
wait_for "B 已测量到 A 的直连链路" 60 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | python3 -c 'import json,sys; d=json.load(sys.stdin); print([p for x in d[\"devices\"] if not x[\"isMe\"] for p in x[\"paths\"] if p[\"ok\"]] or exit(1))'"
api B GET /api/state | python3 -c 'import json,sys; d=json.load(sys.stdin); [print("   链路", p["kind"], p["label"], p["addr"], p["rttMs"], "ms", "最优" if p["best"] else "") for x in d["devices"] if not x["isMe"] for p in x["paths"]]'

# 8. the host's address changes: B finds it again by its ID
kill "${PID[B]}"; wait "${PID[B]}" 2>/dev/null || true
python3 - "$T/B/client.json" <<'PY'
import json, sys
p = sys.argv[1]; c = json.load(open(p))
c["hubUrl"] = "https://127.0.0.1:28999"   # stale address
json.dump(c, open(p, "w"))
PY
start_client B 28386 32001
wait_for "B 在主机地址变化后自动重新找到它" 90 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | grep -q '\"hubOnline\":true'"
grep -q '"hubUrl": "https://127.0.0.1:28999"' "$T/B/client.json" && fail "地址没有更新"

# 9. choose which computers sync the space: drop B
brow=$(api B GET /api/state | json 'd["me"]["rowId"]')
api A DELETE "/api/spaces/$sid/members/$brow" | grep -q '"ok":true' || fail "从空间移除 B 失败"
wait_for "B 不再同步这个空间" 60 sh -c "curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | python3 -c 'import json,sys; d=json.load(sys.stdin); exit(0 if all(not s[\"localPath\"] for s in d[\"spaces\"]) else 1)'"
[ -f "$NP/spec.md" ] || fail "B 的本地文件应保留"
pass "B 的本地文件保留"

# 10. health and speed data are there
api A GET /api/state | python3 -c 'import json,sys; d=json.load(sys.stdin); assert d["health"], "no health"; assert "history" in d["overall"]; [print("   健康", h["level"], h["title"]) for h in d["health"]]'
pass "健康检查与速度数据就绪"
echo "🎉 局域网模式全部通过"
