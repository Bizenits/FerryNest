#!/bin/bash
# FerryNest 打不开时的修复工具 / Repair FerryNest when macOS refuses to open it.
#
# 从网上下载或从其它电脑拷贝的 FerryNest，如果 macOS 提示“已损坏，无法打开”
# 或“无法验证开发者”，双击运行本脚本（第一次可能需要右键 →「打开」）。
# 它会去掉 macOS 的下载隔离标记，并在这台 Mac 上重新签名，然后打开 FerryNest。
#
# If macOS says FerryNest "is damaged" or "cannot be verified", run this
# script (right-click → Open the first time). It removes the quarantine
# mark, signs the app on this Mac and opens it.

APP=""
for c in "/Applications/FerryNest.app" "$HOME/Applications/FerryNest.app"; do
  [ -d "$c" ] && APP="$c" && break
done
if [ -z "$APP" ]; then
  echo "没有在「应用程序」中找到 FerryNest.app。请先把 FerryNest 拖到「应用程序」文件夹，再运行本脚本。"
  echo "FerryNest.app was not found in Applications. Drag it there first, then run this script again."
  read -r -p "按回车键关闭 / Press Enter to close" _
  exit 1
fi

ENGINE="$APP/Contents/Resources/syncthing"
fix() {
  xattr -dr com.apple.quarantine "$APP" 2>/dev/null
  codesign --verify "$ENGINE" 2>/dev/null || codesign --force --sign - "$ENGINE" || return 1
  codesign --force --sign - "$APP" || return 1
  codesign --verify --deep --strict "$APP"
}

echo "正在修复 $APP …"
if ! fix 2>/dev/null; then
  echo "需要管理员权限，请输入这台 Mac 的登录密码（输入时不显示）："
  echo "Administrator rights needed. Enter your Mac login password (it is not shown):"
  sudo bash -c "$(declare -f fix); APP='$APP'; ENGINE='$ENGINE'; fix" || {
    echo "❌ 修复失败 / Repair failed"
    read -r -p "按回车键关闭 / Press Enter to close" _
    exit 1
  }
fi
echo "✅ 修复完成，正在打开 FerryNest / Repaired, opening FerryNest"
open "$APP"
