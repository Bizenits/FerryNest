#!/usr/bin/env bash
# Linux packages: portable tar.gz and .deb
#   build-linux.sh <stage> <version> <arch> <engine-dir> <outdir>
set -euo pipefail
STAGE=$1 VERSION=$2 ARCH=$3 ENGINE=$4 OUT=$5
mkdir -p "$OUT"; OUT=$(cd "$OUT" && pwd)
HERE=$(cd "$(dirname "$0")" && pwd)
pkg=$STAGE/pkg; rm -rf "$pkg"; mkdir -p "$pkg/ferrynest"
cp "$STAGE/ferrynest" "$ENGINE/syncthing" "$ENGINE/SYNCTHING-LICENSE.txt" "$pkg/ferrynest/"
cp "$HERE/../../LICENSE" "$pkg/ferrynest/LICENSE.txt"
cp "$HERE/ferrynest.desktop" "$HERE/../appicon.png" "$pkg/ferrynest/"
cat > "$pkg/ferrynest/install.sh" <<'EOS'
#!/bin/sh
# Install for the current user (no root needed)
set -e
D=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$HOME/.local/opt/ferrynest" "$HOME/.local/share/applications" "$HOME/.local/share/icons/hicolor/512x512/apps" "$HOME/.local/bin"
cp "$D/ferrynest" "$D/syncthing" "$D/SYNCTHING-LICENSE.txt" "$D/LICENSE.txt" "$HOME/.local/opt/ferrynest/"
cp "$D/appicon.png" "$HOME/.local/share/icons/hicolor/512x512/apps/ferrynest.png"
sed "s#/opt/ferrynest/ferrynest#$HOME/.local/opt/ferrynest/ferrynest#" "$D/ferrynest.desktop" > "$HOME/.local/share/applications/ferrynest.desktop"
ln -sf "$HOME/.local/opt/ferrynest/ferrynest" "$HOME/.local/bin/ferrynest"
command -v update-desktop-database >/dev/null && update-desktop-database "$HOME/.local/share/applications" || true
command -v xdg-mime >/dev/null && xdg-mime default ferrynest.desktop x-scheme-handler/ferrynest || true
echo "FerryNest 已安装。在应用菜单中打开，或运行 ferrynest（服务器上用 ferrynest --headless）。"
EOS
chmod +x "$pkg/ferrynest/install.sh"
chmod -R u=rwX,go=rX "$pkg"
tar -C "$pkg" -czf "$OUT/FerryNest-$VERSION-linux-$ARCH.tar.gz" ferrynest

# .deb
if command -v dpkg-deb >/dev/null 2>&1; then
  deb=$STAGE/deb; rm -rf "$deb"
  mkdir -p "$deb/DEBIAN" "$deb/opt/ferrynest" "$deb/usr/share/applications" "$deb/usr/share/icons/hicolor/512x512/apps" "$deb/usr/bin"
  cp "$STAGE/ferrynest" "$ENGINE/syncthing" "$ENGINE/SYNCTHING-LICENSE.txt" "$deb/opt/ferrynest/"
  cp "$HERE/../../LICENSE" "$deb/opt/ferrynest/LICENSE.txt"
  cp "$HERE/ferrynest.desktop" "$deb/usr/share/applications/"
  cp "$HERE/../appicon.png" "$deb/usr/share/icons/hicolor/512x512/apps/ferrynest.png"
  ln -s /opt/ferrynest/ferrynest "$deb/usr/bin/ferrynest"
  cat > "$deb/DEBIAN/control" <<EOC
Package: ferrynest
Version: $VERSION
Section: net
Priority: optional
Architecture: $ARCH
Recommends: libgtk-4-1, libwebkitgtk-6.0-4
Maintainer: FerryNest <support@ferrynest.invalid>
Description: Multi-device folder sync with a private hub
 Netdisk-like experience on top of the Syncthing engine. Works headless
 (ferrynest --headless) when no desktop libraries are installed.
EOC
  chmod -R u=rwX,go=rX "$deb"
  dpkg-deb --root-owner-group --build "$deb" "$OUT/ferrynest_${VERSION}_${ARCH}.deb" >/dev/null
fi
echo "✓ linux/$ARCH"
