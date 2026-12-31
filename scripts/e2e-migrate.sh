#!/usr/bin/env bash
# End-to-end test of "migrate from Syncthing": two computers that already
# share a folder with stand-alone Syncthing switch to FerryNest in place.
#   A: old Syncthing running   B: old Syncthing not running
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
BIN=$ROOT/build
ST=${FERRYNEST_ENGINE:-$BIN/engine/syncthing}
export FERRYNEST_ENGINE=$ST FERRYNEST_DEV_NO_LOCAL=1 FERRYNEST_NO_UPDATE_CHECK=1
T=${E2E_DIR:-$(mktemp -d)}
echo "工作目录: $T"
pids=()
cleanup() { for p in "${pids[@]}"; do kill "$p" 2>/dev/null || true; done; wait 2>/dev/null || true; }
trap cleanup EXIT
fail() { echo "❌ $*"; for c in A B; do echo "--- $c"; tail -20 "$T/$c.log"; done; exit 1; }
pass() { echo "✅ $*"; }
wait_for() { local d=$1 to=$2; shift 2; for _ in $(seq 1 "$to"); do if "$@" >/dev/null 2>&1; then pass "$d"; return 0; fi; sleep 1; done; fail "$d (超时 ${to}s)"; }

# --- the "old" Syncthing installations, sharing folder id photos-legacy
PA="$T/A-home/Pictures/photos"; PB="$T/B-home/Photos"
mkdir -p "$PA" "$PB"
echo "same picture" > "$PA/a.jpg"; cp "$PA/a.jpg" "$PB/a.jpg"
echo "only on B" > "$PB/b.jpg"
# dependencies and a repository two levels down (GitHub issue 2)
for p in "$PA" "$PB"; do mkdir -p "$p/work/web/node_modules/x" "$p/work/web/.git" "$p/build"; echo "{}" > "$p/work/web/package.json"; done
echo dep > "$PA/work/web/node_modules/x/a.js"; echo ref > "$PA/work/web/.git/HEAD"; echo mine > "$PA/build/own.txt"
for c in A B; do
  "$ST" generate --home="$T/legacy-$c" >/dev/null 2>&1
  p=$PA; [ $c = B ] && p=$PB
  python3 - "$T/legacy-$c/config.xml" "$p" <<'PY'
import sys
f, path = sys.argv[1], sys.argv[2]
s = open(f).read()
folder = f'<folder id="photos-legacy" label="Photos" path="{path}" type="sendreceive"><paused>false</paused></folder>\n'
s = s.replace('<configuration version', '<configuration version', 1)
i = s.index('>', s.index('<configuration')) + 1
s = s[:i] + '\n' + folder + s[i:]
s = s.replace('<address>127.0.0.1:8384</address>', '<address>127.0.0.1:28400</address>')
s = s.replace('<listenAddress>default</listenAddress>', '<listenAddress>tcp://127.0.0.1:32190</listenAddress>')
s = s.replace('<globalAnnounceEnabled>true</globalAnnounceEnabled>', '<globalAnnounceEnabled>false</globalAnnounceEnabled>')
open(f, 'w').write(s)
PY
done
STNOUPGRADE=1 "$ST" serve --home="$T/legacy-A" --no-browser --no-restart >"$T/legacy-A.log" 2>&1 & pids+=($!)
wait_for "旧 Syncthing（A）运行中" 30 curl -sf http://127.0.0.1:28400/rest/noauth/health

# --- FerryNest
"$BIN/ferrynest-hub" --data "$T/hub" --http 127.0.0.1:28080 --disco 127.0.0.1:28443 --relay 127.0.0.1:32067 --stun 127.0.0.1:33478 >"$T/hub.log" 2>&1 & pids+=($!)
start() { mkdir -p "$T/$1-home"; HOME="$T/$1-home" FERRYNEST_LISTEN_PORT=$3 FERRYNEST_LEGACY_SYNCTHING="$T/legacy-$1" "$BIN/ferrynest" --headless --config-dir "$T/$1" --port "$2" >"$T/$1.log" 2>&1 & pids+=($!); }
start A 28385 32000; start B 28386 32001; sleep 1
api() { local port=28385; [ "$1" = B ] && port=28386; curl -sS -X "$2" -b "ferrynest=$(cat "$T/$1/headless-token")" -H 'Content-Type: application/json' ${4:+-d "$4"} "http://127.0.0.1:$port$3"; }
confirm_new() { # client: the user clicks "It is mine" for the one new computer
  for _ in $(seq 1 60); do
    id=$(api "$1" GET /api/state | python3 -c 'import json,sys; d=json.load(sys.stdin); print(d["newDevices"][0]["id"] if d["newDevices"] else "")')
    [ -n "$id" ] && api "$1" POST "/api/new-devices/$id/confirm" | grep -q '"ok":true' && { pass "$1 上确认了新电脑"; return 0; }
    sleep 1
  done
  fail "$1 没有询问新电脑"
}
wait_for "客户端就绪" 60 sh -c "curl -s -b ferrynest=\$(cat $T/A/headless-token) http://127.0.0.1:28385/api/state | grep -q '\"running\":true' && curl -s -b ferrynest=\$(cat $T/B/headless-token) http://127.0.0.1:28386/api/state | grep -q '\"running\":true'"
api A POST /api/connect '{"link":"127.0.0.1:28080"}' >/dev/null
api A POST /api/connect/account '{"step":"setup","hubUrl":"http://127.0.0.1:28080","username":"ceo","password":"secret12345","code":"'"$(cat "$T/hub/setup-code")"'"}' | grep -q '"ok":true' || fail "初始化"
link=$(api A POST /api/link | sed -E 's/.*"url":"([^"]+)".*/\1/')
api B POST /api/connect "{\"link\":\"$link\"}" | grep -q '"done":true' || fail "B 加入"
pass "A、B 已连接到同一账号"
confirm_new A

# --- A migrates
r=$(api A GET /api/legacy); echo "   A 扫描：$r" | cut -c1-200
echo "$r" | grep -q '"running":true' && echo "$r" | grep -q '"pending":1' || fail "A 应发现 1 个可迁移的文件夹"
r=$(api A POST /api/legacy/migrate '{"ids":["photos-legacy"],"pauseOld":true}'); echo "$r" | grep -q '"action":"created"' || fail "A 迁移: $r"
pass "A 一键迁移：原地成为同步空间"
excluded() { grep -qxF "(?d)node_modules" "$PA/.stignore" && grep -qxF ".git" "$PA/.stignore"; }
wait_for "迁移时自动排除依赖和 Git 仓库" 30 excluded
LKEY=$(grep -o '<apikey>[^<]*' "$T/legacy-A/config.xml" | cut -d'>' -f2)
curl -s -H "X-API-Key: $LKEY" http://127.0.0.1:28400/rest/config/folders/photos-legacy | grep -Eq '"paused": ?true' || fail "A 的旧 Syncthing 应已暂停该文件夹"
pass "A 的旧 Syncthing（运行中）已通过接口暂停该文件夹"

# --- B must not download a second copy, then takes over in place
sleep 12
[ -e "$T/B-home/FerryNest/Photos" ] && fail "B 不应在默认位置重复下载一份"
pass "B 没有重复下载（等待接管本机已有文件夹）"
api B GET /api/state | grep -q '"legacyPath":"'"$PB"'"' || fail "B 应标记出本机已有该文件夹"
r=$(api B GET /api/legacy); echo "$r" | grep -q '"spaceName":"Photos"' || fail "B 应识别出账号中的已有空间: $r"
r=$(api B POST /api/legacy/migrate '{"ids":["photos-legacy"],"pauseOld":true}'); echo "$r" | grep -q '"action":"joined"' || fail "B 接管: $r"
pass "B 一键接管本机已有的文件夹"
grep -A3 'id="photos-legacy"' "$T/legacy-B/config.xml" | grep -q '<paused>true</paused>' || fail "B 的旧配置应已暂停"
pass "B 的旧 Syncthing（未运行）配置已改为暂停，并保留备份"
wait_for "两边合并：B 独有的照片同步到 A" 90 grep -q "only on B" "$PA/b.jpg"
[ "$(ls "$PA" | grep -c sync-conflict || true)" = 0 ] || fail "相同文件不应产生冲突"
pass "相同的文件没有产生冲突"
wait_for "普通文件夹 build 照常同步" 60 grep -q mine "$PB/build/own.txt"
[ -e "$PB/work/web/node_modules/x/a.js" ] || [ -e "$PB/work/web/.git/HEAD" ] && fail "依赖和 Git 仓库不应同步到 B"
pass "依赖和 Git 仓库没有同步到 B"

# --- a space that syncs them already (migrated by an older version)
SID=$(api A GET /api/state | python3 -c 'import json,sys; print(json.load(sys.stdin)["spaces"][0]["id"])')
api A PATCH "/api/spaces/$SID" '{"ignore":{"templates":[],"custom":""}}' >/dev/null
wait_for "旧规则下 .git 会被同步" 90 grep -q ref "$PB/work/web/.git/HEAD"
suggested() { api A GET /api/state | python3 -c 'import json,sys; s=json.load(sys.stdin); sys.exit("git" not in s["spaces"][0].get("suggestIgnore",[]) or not any(h["id"].startswith("ignore-") for h in s["health"]))'; }
wait_for "提示排除 Git 仓库" 90 suggested
api A PATCH "/api/spaces/$SID" '{"ignore":{"templates":["node","git"],"custom":""}}' >/dev/null
not_suggested() { ! suggested; }
wait_for "排除后提示消失" 90 not_suggested
rm "$PA/work/web/.git/HEAD"; echo after > "$PA/after.txt"
wait_for "排除后其它文件照常同步" 60 grep -q after "$PB/after.txt"
[ -e "$PB/work/web/.git/HEAD" ] && [ -e "$PB/work/web/node_modules/x/a.js" ] && [ -e "$PA/work/web/node_modules/x/a.js" ] || fail "排除后已有文件应保留"
pass "排除后两台电脑上已有的文件都保留，互不影响"
grep "apply engine config" "$T/A.log" "$T/B.log" && fail "引擎启动后不应出现配置失败"
pass "引擎启动后配置一次成功"
echo "🎉 迁移测试全部通过"
