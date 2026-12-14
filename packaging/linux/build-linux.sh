#!/usr/bin/env bash
# Linux packages: portable tar.gz and .deb
#   build-linux.sh <stage> <version> <arch> <engine-dir> <outdir>
set -euo pipefail
STAGE=$1 VERSION=$2 ARCH=$3 ENGINE=$4 OUT=$5
mkdir -p "$OUT"; OUT=$(cd "$OUT" && pwd)
HERE=$(cd "$(dirname "$0")" && pwd)
pkg=$STAGE/pkg; rm -rf "$pkg"; mkdir -p "$pkg/foldferry"
cp "$STAGE/foldferry" "$ENGINE/syncthing" "$ENGINE/SYNCTHING-LICENSE.txt" "$pkg/foldferry/"
cp "$HERE/foldferry.desktop" "$HERE/../appicon.png" "$pkg/foldferry/"
cat > "$pkg/foldferry/install.sh" <<'EOS'
#!/bin/sh
# Install for the current user (no root needed)
set -e
D=$(cd "$(dirname "$0")" && pwd)
mkdir -p "$HOME/.local/opt/foldferry" "$HOME/.local/share/applications" "$HOME/.local/share/icons/hicolor/512x512/apps" "$HOME/.local/bin"
cp "$D/foldferry" "$D/syncthing" "$D/SYNCTHING-LICENSE.txt" "$HOME/.local/opt/foldferry/"
cp "$D/appicon.png" "$HOME/.local/share/icons/hicolor/512x512/apps/foldferry.png"
sed "s#/opt/foldferry/foldferry#$HOME/.local/opt/foldferry/foldferry#" "$D/foldferry.desktop" > "$HOME/.local/share/applications/foldferry.desktop"
ln -sf "$HOME/.local/opt/foldferry/foldferry" "$HOME/.local/bin/foldferry"
command -v update-desktop-database >/dev/null && update-desktop-database "$HOME/.local/share/applications" || true
command -v xdg-mime >/dev/null && xdg-mime default foldferry.desktop x-scheme-handler/foldferry || true
echo "FoldFerry 已安装。在应用菜单中打开，或运行 foldferry（服务器上用 foldferry --headless）。"
EOS
chmod +x "$pkg/foldferry/install.sh"
chmod -R u=rwX,go=rX "$pkg"
tar -C "$pkg" -czf "$OUT/FoldFerry-$VERSION-linux-$ARCH.tar.gz" foldferry

# .deb
if command -v dpkg-deb >/dev/null 2>&1; then
  deb=$STAGE/deb; rm -rf "$deb"
  mkdir -p "$deb/DEBIAN" "$deb/opt/foldferry" "$deb/usr/share/applications" "$deb/usr/share/icons/hicolor/512x512/apps" "$deb/usr/bin"
  cp "$STAGE/foldferry" "$ENGINE/syncthing" "$ENGINE/SYNCTHING-LICENSE.txt" "$deb/opt/foldferry/"
  cp "$HERE/foldferry.desktop" "$deb/usr/share/applications/"
  cp "$HERE/../appicon.png" "$deb/usr/share/icons/hicolor/512x512/apps/foldferry.png"
  ln -s /opt/foldferry/foldferry "$deb/usr/bin/foldferry"
  cat > "$deb/DEBIAN/control" <<EOC
Package: foldferry
Version: $VERSION
Section: net
Priority: optional
Architecture: $ARCH
Recommends: libgtk-4-1, libwebkitgtk-6.0-4
Maintainer: FoldFerry <support@foldferry.invalid>
Description: Multi-device folder sync with a private hub
 Netdisk-like experience on top of the Syncthing engine. Works headless
 (foldferry --headless) when no desktop libraries are installed.
EOC
  chmod -R u=rwX,go=rX "$deb"
  dpkg-deb --root-owner-group --build "$deb" "$OUT/foldferry_${VERSION}_${ARCH}.deb" >/dev/null
fi
echo "✓ linux/$ARCH"
