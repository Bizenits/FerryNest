; FoldFerry Windows installer (per-user, no administrator rights needed)
; makensis -DVERSION=1.0.0 -DARCH=amd64 -DSTAGE=<dir> -DOUTFILE=<setup.exe> installer.nsi
Unicode true
!include "MUI2.nsh"

Name "FoldFerry"
OutFile "${OUTFILE}"
InstallDir "$LOCALAPPDATA\Programs\FoldFerry"
RequestExecutionLevel user
SetCompressor /SOLID lzma
!define MUI_ICON "icon.ico"
!define MUI_UNICON "icon.ico"
!define MUI_FINISHPAGE_RUN "$INSTDIR\FoldFerry.exe"
!define MUI_FINISHPAGE_RUN_TEXT "立即打开 FoldFerry"

!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"

VIProductVersion "${VERSION}.0"
VIAddVersionKey /LANG=${LANG_SIMPCHINESE} "ProductName" "FoldFerry"
VIAddVersionKey /LANG=${LANG_SIMPCHINESE} "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=${LANG_SIMPCHINESE} "FileDescription" "FoldFerry 安装程序"
VIAddVersionKey /LANG=${LANG_SIMPCHINESE} "LegalCopyright" "FoldFerry"

Section "Install"
  ; stop a running instance so files can be replaced
  nsExec::Exec 'taskkill /IM FoldFerry.exe /F'
  nsExec::Exec 'taskkill /IM syncthing.exe /F'
  SetOutPath "$INSTDIR"
  File "${STAGE}\FoldFerry.exe"
  File "${STAGE}\syncthing.exe"
  File "${STAGE}\SYNCTHING-LICENSE.txt"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortcut "$SMPROGRAMS\FoldFerry.lnk" "$INSTDIR\FoldFerry.exe"
  CreateShortcut "$DESKTOP\FoldFerry.lnk" "$INSTDIR\FoldFerry.exe"
  ; foldferry:// connection links open the app
  WriteRegStr HKCU "Software\Classes\foldferry" "" "URL:FoldFerry Connection Link"
  WriteRegStr HKCU "Software\Classes\foldferry" "URL Protocol" ""
  WriteRegStr HKCU "Software\Classes\foldferry\DefaultIcon" "" "$INSTDIR\FoldFerry.exe,0"
  WriteRegStr HKCU "Software\Classes\foldferry\shell\open\command" "" '"$INSTDIR\FoldFerry.exe" "%1"'
  ; Windows firewall prompt is shown by the system on first run
  ; uninstall entry
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FoldFerry" "DisplayName" "FoldFerry"
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FoldFerry" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FoldFerry" "DisplayIcon" "$INSTDIR\FoldFerry.exe"
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FoldFerry" "Publisher" "FoldFerry"
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FoldFerry" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegDWORD HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FoldFerry" "NoModify" 1
SectionEnd

Section "Uninstall"
  nsExec::Exec 'taskkill /IM FoldFerry.exe /F'
  nsExec::Exec 'taskkill /IM syncthing.exe /F'
  Delete "$INSTDIR\FoldFerry.exe"
  Delete "$INSTDIR\syncthing.exe"
  Delete "$INSTDIR\SYNCTHING-LICENSE.txt"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\FoldFerry.lnk"
  Delete "$DESKTOP\FoldFerry.lnk"
  DeleteRegKey HKCU "Software\Classes\foldferry"
  DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FoldFerry"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "app.foldferry.desktop"
  ; user data (%APPDATA%\FoldFerry) and synced folders are kept on purpose
SectionEnd
