#!/usr/bin/env bash
# Assemble FerryNest.app (and a .dmg when run on macOS).
#   build-app.sh <stage-with-ferrynest-binary> <version> <engine-dir> <output-prefix>
set -euo pipefail
STAGE=$1 VERSION=$2 ENGINE=$3 OUTP=$4
mkdir -p "$(dirname "$OUTP")"
OUTP=$(cd "$(dirname "$OUTP")" && pwd)/$(basename "$OUTP")   # absolute: we cd around below
HERE=$(cd "$(dirname "$0")" && pwd)
APP=$STAGE/FerryNest.app
rm -rf "$APP"; mkdir -p "$APP/Contents/MacOS" "$APP/Contents/Resources"
cp "$STAGE/ferrynest" "$APP/Contents/MacOS/FerryNest"
cp "$ENGINE/syncthing" "$APP/Contents/Resources/syncthing"
cp "$ENGINE/SYNCTHING-LICENSE.txt" "$APP/Contents/Resources/"
cp "$HERE/../../LICENSE" "$APP/Contents/Resources/LICENSE.txt"
sed "s/__VERSION__/${VERSION%%-*}/g" "$HERE/Info.plist" > "$APP/Contents/Info.plist" # macOS wants X.Y.Z
if command -v iconutil >/dev/null 2>&1 && command -v sips >/dev/null 2>&1; then
  set_=$STAGE/icon.iconset; mkdir -p "$set_"
  for s in 16 32 64 128 256 512; do
    sips -z $s $s "$HERE/../appicon.png" --out "$set_/icon_${s}x${s}.png" >/dev/null
    sips -z $((s*2)) $((s*2)) "$HERE/../appicon.png" --out "$set_/icon_${s}x${s}@2x.png" >/dev/null
  done
  iconutil -c icns "$set_" -o "$APP/Contents/Resources/AppIcon.icns"
else
  cp "$HERE/../appicon.png" "$APP/Contents/Resources/AppIcon.png"
fi
# Code signing & notarization (set MAC_SIGN_IDENTITY to enable).
# Without a Developer ID the bundle is still signed ad-hoc: an unsigned
# bundle is reported as "damaged" by Gatekeeper after download, an ad-hoc
# signed one only needs right-click → Open (or the in-app one-click repair).
if [ -n "${MAC_SIGN_IDENTITY:-}" ]; then
  codesign --force --options runtime --timestamp --sign "$MAC_SIGN_IDENTITY" "$APP/Contents/Resources/syncthing"
  codesign --force --options runtime --timestamp --entitlements "$HERE/entitlements.plist" --sign "$MAC_SIGN_IDENTITY" "$APP"
elif command -v codesign >/dev/null 2>&1; then
  codesign --verify "$APP/Contents/Resources/syncthing" 2>/dev/null || codesign --force --sign - "$APP/Contents/Resources/syncthing"
  codesign --force --sign - "$APP"
  codesign --verify --deep --strict "$APP"
fi
cp "$HERE/repair.command" "$STAGE/打不开时运行 Repair.command"; chmod +x "$STAGE/打不开时运行 Repair.command"
(cd "$STAGE" && zip -qry "$OUTP.zip" FerryNest.app "打不开时运行 Repair.command")
if command -v hdiutil >/dev/null 2>&1; then
  dmgsrc=$STAGE/dmg; rm -rf "$dmgsrc"; mkdir -p "$dmgsrc"
  cp -R "$APP" "$dmgsrc/"; ln -s /Applications "$dmgsrc/Applications"
  cp "$HERE/repair.command" "$dmgsrc/打不开时运行 Repair.command"; chmod +x "$dmgsrc/打不开时运行 Repair.command"
  hdiutil create -volname "FerryNest" -srcfolder "$dmgsrc" -ov -format UDZO "$OUTP.dmg" >/dev/null
  if [ -n "${MAC_SIGN_IDENTITY:-}" ] && [ -n "${MAC_NOTARY_PROFILE:-}" ]; then
    xcrun notarytool submit "$OUTP.dmg" --keychain-profile "$MAC_NOTARY_PROFILE" --wait
    xcrun stapler staple "$OUTP.dmg"
  fi
fi
echo "✓ $OUTP"
