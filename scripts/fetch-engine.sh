#!/usr/bin/env bash
# Download the pinned Syncthing engine for a platform into build/engine/<os>-<arch>/
#   scripts/fetch-engine.sh linux amd64
set -euo pipefail
ST_VERSION=${ST_VERSION:-v2.1.7}
OS=${1:?os: linux|darwin|windows}
ARCH=${2:?arch: amd64|arm64}
OUT=build/engine/$OS-$ARCH
mkdir -p "$OUT"
case $OS in
  linux)   name=syncthing-linux-$ARCH-$ST_VERSION; ext=tar.gz ;;
  darwin)  name=syncthing-macos-$ARCH-$ST_VERSION; ext=zip ;;
  windows) name=syncthing-windows-$ARCH-$ST_VERSION; ext=zip ;;
esac
url=https://github.com/syncthing/syncthing/releases/download/$ST_VERSION/$name.$ext
tmp=$(mktemp -d)
echo "下载同步引擎 $url"
curl -fsSL --retry 3 "$url" -o "$tmp/st.$ext"
# verify against the official checksum list; refuse to continue when it is
# missing or does not list this archive (set ST_SKIP_VERIFY=1 to override)
if curl -fsSL --retry 3 "https://github.com/syncthing/syncthing/releases/download/$ST_VERSION/sha256sum.txt.asc" -o "$tmp/sums" && [ -s "$tmp/sums" ]; then
  want=$(grep " $name.$ext\$" "$tmp/sums" | awk '{print $1}')
  got=$( (sha256sum "$tmp/st.$ext" 2>/dev/null || shasum -a 256 "$tmp/st.$ext") | awk '{print $1}')
  if [ -z "$want" ]; then echo "校验失败：官方校验列表里没有 $name.$ext" >&2; exit 1; fi
  if [ "$want" != "$got" ]; then echo "校验失败: $want != $got" >&2; exit 1; fi
  if command -v gpg >/dev/null 2>&1 && [ -n "${ST_GPG_KEYRING:-}" ]; then
    gpg --no-default-keyring --keyring "$ST_GPG_KEYRING" --verify "$tmp/sums" >/dev/null 2>&1 || { echo "校验失败：校验列表签名无效" >&2; exit 1; }
  fi
elif [ "${ST_SKIP_VERIFY:-}" != 1 ]; then
  echo "无法下载官方校验列表，已停止（确需跳过请设置 ST_SKIP_VERIFY=1）" >&2; exit 1
fi
(cd "$tmp" && if [ $ext = zip ]; then unzip -q st.zip; else tar xzf st.tar.gz; fi)
bin=syncthing; [ $OS = windows ] && bin=syncthing.exe
cp "$tmp/$name/$bin" "$OUT/$bin"
cp "$tmp/$name/LICENSE.txt" "$OUT/SYNCTHING-LICENSE.txt"
chmod +x "$OUT/$bin"
rm -rf "$tmp"
echo "✓ $OUT/$bin"
