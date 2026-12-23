#!/usr/bin/env bash
# Build every release artifact into build/release/.
#   VERSION=1.0.0 packaging/build-all.sh            # everything
#   TARGETS="linux/amd64 windows/amd64" packaging/build-all.sh
#   TARGETS="darwin/arm64" SKIP_HUB=1 packaging/build-all.sh   # clients only
set -euo pipefail
cd "$(dirname "$0")/.."
VERSION=${VERSION:-1.0.0}
# numeric part for Windows version resources (X.Y.Z): 1.4.0-beta.1 -> 1.4.0
NUMVERSION=${VERSION%%-*}
TARGETS=${TARGETS:-"darwin/arm64 darwin/amd64 windows/amd64 windows/arm64 linux/amd64 linux/arm64"}
OUT=build/release
mkdir -p "$OUT"
LDFLAGS="-s -w -X main.version=$VERSION -X github.com/Bizenits/FerryNest/internal/hub.Version=$VERSION"

for t in $TARGETS; do
  os=${t%/*}; arch=${t#*/}
  echo "==> 客户端 $os/$arch"
  [ -x build/engine/$os-$arch/syncthing ] || [ -f build/engine/$os-$arch/syncthing.exe ] || scripts/fetch-engine.sh "$os" "$arch"
  stage=build/stage/$os-$arch; rm -rf "$stage"; mkdir -p "$stage"
  case $os in
    windows)
      # embed icon + version info if go-winres is available
      if command -v go-winres >/dev/null 2>&1; then (cd cmd/ferrynest && go-winres simply --icon ../../packaging/windows/icon.ico --product-name FerryNest --file-description "FerryNest" --product-version "$NUMVERSION" --file-version "$NUMVERSION" >/dev/null); fi
      CGO_ENABLED=0 GOOS=windows GOARCH=$arch go build -tags desktop,production -trimpath -ldflags "$LDFLAGS -H windowsgui" -o "$stage/FerryNest.exe" ./cmd/ferrynest
      rm -f cmd/ferrynest/rsrc_windows_*.syso
      cp build/engine/$os-$arch/syncthing.exe build/engine/$os-$arch/SYNCTHING-LICENSE.txt "$stage/" && cp LICENSE "$stage/LICENSE.txt"
      (cd "$stage" && zip -qr "../../release/FerryNest-$VERSION-windows-$arch-portable.zip" .)
      if command -v makensis >/dev/null 2>&1; then
        makensis -V2 -DVERSION="$VERSION" -DNUMVERSION="$NUMVERSION" -DARCH="$arch" -DSTAGE="$(pwd)/$stage" -DOUTFILE="$(pwd)/$OUT/FerryNest-$VERSION-windows-$arch-setup.exe" packaging/windows/installer.nsi
      fi ;;
    darwin)
      # On a Mac, build with cgo so file watching uses FSEvents (without cgo
      # it would need kqueue, one open file per watched file). Elsewhere
      # (cross builds) cgo is off and FerryNest lists folders instead.
      if [ "$(uname -s)" = Darwin ] && command -v clang >/dev/null 2>&1; then
        carch=$arch; [ "$arch" = amd64 ] && carch=x86_64
        MACOSX_DEPLOYMENT_TARGET=11.0 CGO_CFLAGS="-mmacosx-version-min=11.0" CGO_LDFLAGS="-mmacosx-version-min=11.0" CGO_ENABLED=1 CC="clang -arch $carch" GOOS=darwin GOARCH=$arch go build -tags desktop,purego,production -trimpath -ldflags "$LDFLAGS" -o "$stage/ferrynest" ./cmd/ferrynest
      else
        CGO_ENABLED=0 GOOS=darwin GOARCH=$arch go build -tags desktop,purego,production -trimpath -ldflags "$LDFLAGS" -o "$stage/ferrynest" ./cmd/ferrynest
      fi
      packaging/macos/build-app.sh "$stage" "$VERSION" "build/engine/$os-$arch" "$OUT/FerryNest-$VERSION-mac-$arch" ;;
    linux)
      CGO_ENABLED=0 GOOS=linux GOARCH=$arch go build -tags desktop,purego,production -trimpath -ldflags "$LDFLAGS" -o "$stage/ferrynest" ./cmd/ferrynest
      packaging/linux/build-linux.sh "$stage" "$VERSION" "$arch" "build/engine/$os-$arch" "$OUT" ;;
  esac
done

if [ "${SKIP_HUB:-}" != 1 ]; then  # SKIP_HUB=1: clients only (split CI builds)
  echo "==> 服务端"
  for t in linux/amd64 linux/arm64 darwin/arm64 darwin/amd64 windows/amd64; do
    os=${t%/*}; arch=${t#*/}; ext=""; [ $os = windows ] && ext=.exe
    CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags "$LDFLAGS" -o "$OUT/ferrynest-hub-$os-$arch$ext" ./cmd/ferrynest-hub
  done
  cp deploy/install-hub.sh "$OUT/"
fi
(cd "$OUT" && (sha256sum * 2>/dev/null || shasum -a 256 *) | grep -v SHA256SUMS > SHA256SUMS)
echo "✓ 产物在 $OUT/"
ls -la "$OUT"
