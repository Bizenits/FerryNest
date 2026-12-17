#!/usr/bin/env bash
# Local demo: hub + two headless clients ("Mac 笔记本" and "公司 Windows").
# Prints the URLs to open. Ctrl+C stops everything.
set -euo pipefail
ROOT=$(cd "$(dirname "$0")/.." && pwd)
T=${DEMO_DIR:-/tmp/ferrynest-demo}
mkdir -p "$T"
export FERRYNEST_ENGINE=${FERRYNEST_ENGINE:-$ROOT/build/engine/syncthing}
export FERRYNEST_DEV_NO_LOCAL=1
pids=()
trap 'for p in "${pids[@]}"; do kill $p 2>/dev/null; done; wait' EXIT INT TERM
"$ROOT/build/ferrynest-hub" --data "$T/hub" --http 127.0.0.1:28080 --disco 127.0.0.1:28443 --relay 127.0.0.1:32067 --stun 127.0.0.1:33478 >"$T/hub.log" 2>&1 & pids+=($!)
for c in "A 28385 32000" "B 28386 32001"; do
  set -- $c
  mkdir -p "$T/$1-home"
  HOME="$T/$1-home" FERRYNEST_LISTEN_PORT=$3 "$ROOT/build/ferrynest" --headless --config-dir "$T/$1" --port "$2" >"$T/$1.log" 2>&1 & pids+=($!)
done
sleep 2
echo "Hub:      http://127.0.0.1:28080"
echo "客户端 A: http://127.0.0.1:28385/?token=$(cat $T/A/headless-token)"
echo "客户端 B: http://127.0.0.1:28386/?token=$(cat $T/B/headless-token)"
wait
