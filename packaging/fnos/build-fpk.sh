#!/usr/bin/env bash
# Builds the fnOS (飞牛 NAS) app packages of FerryNest.
#
#   packaging/fnos/build-fpk.sh hub    <version> <amd64|arm64> <ferrynest-hub binary> [out dir]
#   packaging/fnos/build-fpk.sh client <version> <amd64|arm64> <engine dir with syncthing> [out dir]
#
# The client binary is built here (headless, no desktop shell).
#
# Uses the official fnpack CLI (it validates manifest, cmd, config, wizard and
# app before packing). It is downloaded once to build/fnpack/; set FNPACK to
# use another copy.
set -euo pipefail
KIND=${1:?hub or client}
VERSION=${2:?version, e.g. 1.4.0-beta.5}
ARCH=${3:?amd64 or arm64}
INPUT=${4:?ferrynest-hub binary (hub) or engine directory (client)}
OUT=${5:-build/release}
ROOT=$(cd "$(dirname "$0")/../.." && pwd)
FNPACK_VERSION=${FNPACK_VERSION:-1.2.3}

case "$ARCH" in
  amd64) PLATFORM=x86 ;;
  arm64) PLATFORM=arm ;;
  *) echo "unknown arch $ARCH"; exit 1 ;;
esac

# The app center compares x.y.z only: 1.4.0-beta.5 → 1.4.5, 1.4.0 → 1.4.100,
# so every release sorts after its own test builds.
store_version() {
  if [[ "$1" =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)-[a-z]+\.?([0-9]+)$ ]]; then
    local n=$((10#${BASH_REMATCH[4]}))
    [ "$n" -ge 1 ] && [ "$n" -le 99 ] || { echo "pre-release number must be 1-99: $1" >&2; return 1; }
    echo "${BASH_REMATCH[1]}.${BASH_REMATCH[2]}.$((BASH_REMATCH[3] * 100 + n))"
  elif [[ "$1" =~ ^([0-9]+)\.([0-9]+)\.([0-9]+)$ ]]; then
    echo "${BASH_REMATCH[1]}.${BASH_REMATCH[2]}.$((BASH_REMATCH[3] * 100 + 100))"
  else
    echo "version must be X.Y.Z or X.Y.Z-beta.N: $1" >&2; return 1
  fi
}
STORE_VERSION=$(store_version "$VERSION")

if [ -z "${FNPACK:-}" ]; then
  FNPACK="$ROOT/build/fnpack/fnpack-$FNPACK_VERSION"
  if [ ! -x "$FNPACK" ]; then
    mkdir -p "$(dirname "$FNPACK")"
    curl -fsSL --retry 5 --retry-all-errors --connect-timeout 20 --max-time 180 \
      -o "$FNPACK.partial" "https://static2.fnnas.com/fnpack/fnpack-$FNPACK_VERSION-linux-amd64"
    mv "$FNPACK.partial" "$FNPACK" && chmod +x "$FNPACK"
  fi
  echo "fnpack $FNPACK_VERSION sha256 $(sha256sum "$FNPACK" | cut -d' ' -f1)"
fi

WORK=$(mktemp -d)
trap 'rm -rf "$WORK"' EXIT
case "$KIND" in
  hub) PKG="$WORK/ferrynest-hub"; NAME="FerryNest-Hub" ;;
  client) PKG="$WORK/ferrynest"; NAME="FerryNest" ;;
  *) echo "unknown kind $KIND"; exit 1 ;;
esac
cp -r "$ROOT/packaging/fnos/$KIND" "$PKG"
rm -f "$PKG/app/bin/.gitkeep"
if [ "$KIND" = hub ]; then
  install -m 0755 "$INPUT" "$PKG/app/bin/ferrynest-hub"
else
  [ -x "$INPUT/syncthing" ] || { echo "no syncthing in $INPUT"; exit 1; }
  (cd "$ROOT" && CGO_ENABLED=0 GOOS=linux GOARCH=$ARCH go build -trimpath \
    -ldflags "-s -w -X main.version=$VERSION -X github.com/Bizenits/FerryNest/internal/hub.Version=$VERSION" \
    -o "$PKG/app/bin/ferrynest" ./cmd/ferrynest)
  install -m 0755 "$INPUT/syncthing" "$PKG/app/bin/syncthing"
  [ -f "$INPUT/SYNCTHING-LICENSE.txt" ] && cp "$INPUT/SYNCTHING-LICENSE.txt" "$PKG/app/SYNCTHING-LICENSE.txt"
fi
cp "$ROOT/LICENSE" "$PKG/LICENSE"
cp "$ROOT/THIRD_PARTY_NOTICES.md" "$PKG/app/THIRD_PARTY_NOTICES.md"
sed -i "s/^version=.*/version=$STORE_VERSION/; s/^platform=.*/platform=$PLATFORM/" "$PKG/manifest"
chmod 0755 "$PKG"/cmd/*
[ -f "$PKG/cmd/common" ] && chmod 0644 "$PKG/cmd/common"

(cd "$PKG" && "$FNPACK" build --directory "$PKG")
SRC=$(ls "$PKG"/*.fpk 2>/dev/null | head -1)
[ -n "$SRC" ] || { echo "fnpack produced no .fpk"; exit 1; }
mkdir -p "$OUT"
DEST="$OUT/$NAME-$VERSION-fnos-$ARCH.fpk"
mv "$SRC" "$DEST"
echo "built $DEST (fnOS version $STORE_VERSION, platform $PLATFORM)"
