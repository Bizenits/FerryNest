#!/usr/bin/env bash
# Builds the fnOS (飞牛 NAS) app package of the FerryNest server.
#
#   packaging/fnos/build-fpk.sh <version> <amd64|arm64> <ferrynest-hub binary> [out dir]
#
# Uses the official fnpack CLI (it validates manifest, cmd, config, wizard and
# app before packing). It is downloaded once to build/fnpack/; set FNPACK to
# use another copy.
set -euo pipefail
VERSION=${1:?version, e.g. 1.4.0-beta.5}
ARCH=${2:?amd64 or arm64}
HUB=${3:?path to the linux ferrynest-hub binary}
OUT=${4:-build/release}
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
PKG="$WORK/ferrynest-hub"
cp -r "$ROOT/packaging/fnos" "$PKG"
rm -f "$PKG/build-fpk.sh" "$PKG/app/bin/.gitkeep"
install -m 0755 "$HUB" "$PKG/app/bin/ferrynest-hub"
cp "$ROOT/LICENSE" "$PKG/LICENSE"
cp "$ROOT/THIRD_PARTY_NOTICES.md" "$PKG/app/THIRD_PARTY_NOTICES.md"
sed -i "s/^version=.*/version=$STORE_VERSION/; s/^platform=.*/platform=$PLATFORM/" "$PKG/manifest"
chmod 0755 "$PKG"/cmd/*

(cd "$PKG" && "$FNPACK" build --directory "$PKG")
SRC=$(ls "$PKG"/*.fpk 2>/dev/null | head -1)
[ -n "$SRC" ] || { echo "fnpack produced no .fpk"; exit 1; }
mkdir -p "$OUT"
DEST="$OUT/FerryNest-Hub-$VERSION-fnos-$ARCH.fpk"
mv "$SRC" "$DEST"
echo "built $DEST (fnOS version $STORE_VERSION, platform $PLATFORM)"
