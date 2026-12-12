#!/usr/bin/env bash
# Linux packages: portable tar.gz and .deb
#   build-linux.sh <stage> <version> <arch> <engine-dir> <outdir>
set -euo pipefail
STAGE=$1 VERSION=$2 ARCH=$3 ENGINE=$4 OUT=$5
mkdir -p "$OUT"; OUT=$(cd "$OUT" && pwd)
HERE=$(cd "$(dirname "$0")" && pwd)
pkg=$STAGE/pkg; rm -rf "$pkg"; mkdir -p "$pkg/opensync"
cp "$STAGE/opensync" "$ENGINE/syncthing" "$ENGINE/SYNCTHING-LICENSE.txt" "$pkg/opensync/"
cp "$HERE/opensync.desktop" "$HERE/../appicon.png" "$pkg/opensync/"
cat > "$pkg/opensync/install.sh" <<'EOS'
#!/bin/sh
# Install for the current user (no root needed)
set -e
D=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$HOME/.local/opt/opensync" "$HOME/.local/share/applications" "$HOME/.local/share/icons/hicolor/512x512/apps" "$HOME/.local/bin"
cp "$D/opensync" "$D/syncthing" "$D/SYNCTHING-LICENSE.txt" "$HOME/.local/opt/opensync/"
cp "$D/appicon.png" "$HOME/.local/share/icons/hicolor/512x512/apps/opensync.png"
sed "s#/opt/opensync/opensync#$HOME/.local/opt/opensync/opensync#" "$D/opensync.desktop" > "$HOME/.local/share/applications/opensync.desktop"
ln -sf "$HOME/.local/opt/opensync/opensync" "$HOME/.local/bin/opensync"
command -v update-desktop-database >/dev/null && update-desktop-database "$HOME/.local/share/applications" || true
command -v xdg-mime >/dev/null && xdg-mime default opensync.desktop x-scheme-handler/opensync || true
echo "OpenSync 已安装。在应用菜单中打开，或运行 opensync（服务器上用 opensync --headless）。"
EOS
chmod +x "$pkg/opensync/install.sh"
chmod -R u=rwX,go=rX "$pkg"
tar -C "$pkg" -czf "$OUT/OpenSync-$VERSION-linux-$ARCH.tar.gz" opensync

# .deb
if command -v dpkg-deb >/dev/null 2>&1; then
  deb=$STAGE/deb; rm -rf "$deb"
  mkdir -p "$deb/DEBIAN" "$deb/opt/opensync" "$deb/usr/share/applications" "$deb/usr/share/icons/hicolor/512x512/apps" "$deb/usr/bin"
  cp "$STAGE/opensync" "$ENGINE/syncthing" "$ENGINE/SYNCTHING-LICENSE.txt" "$deb/opt/opensync/"
  cp "$HERE/opensync.desktop" "$deb/usr/share/applications/"
  cp "$HERE/../appicon.png" "$deb/usr/share/icons/hicolor/512x512/apps/opensync.png"
  ln -s /opt/opensync/opensync "$deb/usr/bin/opensync"
  cat > "$deb/DEBIAN/control" <<EOC
Package: opensync
Version: $VERSION
Section: net
Priority: optional
Architecture: $ARCH
Recommends: libgtk-4-1, libwebkitgtk-6.0-4
Maintainer: OpenSync <support@opensync.invalid>
Description: Multi-device folder sync with a private hub
 Netdisk-like experience on top of the Syncthing engine. Works headless
 (opensync --headless) when no desktop libraries are installed.
EOC
  chmod -R u=rwX,go=rX "$deb"
  dpkg-deb --root-owner-group --build "$deb" "$OUT/opensync_${VERSION}_${ARCH}.deb" >/dev/null
fi
echo "✓ linux/$ARCH"
