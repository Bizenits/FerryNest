; OpenSync Windows installer (per-user, no administrator rights needed)
; makensis -DVERSION=1.0.0 -DARCH=amd64 -DSTAGE=<dir> -DOUTFILE=<setup.exe> installer.nsi
Unicode true
!include "MUI2.nsh"

Name "OpenSync"
OutFile "${OUTFILE}"
InstallDir "$LOCALAPPDATA\Programs\OpenSync"
RequestExecutionLevel user
SetCompressor /SOLID lzma
!define MUI_ICON "icon.ico"
!define MUI_UNICON "icon.ico"
!define MUI_FINISHPAGE_RUN "$INSTDIR\OpenSync.exe"
!define MUI_FINISHPAGE_RUN_TEXT "立即打开 OpenSync"

!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"

VIProductVersion "${VERSION}.0"
VIAddVersionKey /LANG=${LANG_SIMPCHINESE} "ProductName" "OpenSync"
VIAddVersionKey /LANG=${LANG_SIMPCHINESE} "FileVersion" "${VERSION}"
VIAddVersionKey /LANG=${LANG_SIMPCHINESE} "FileDescription" "OpenSync 安装程序"
VIAddVersionKey /LANG=${LANG_SIMPCHINESE} "LegalCopyright" "OpenSync"

Section "Install"
  ; stop a running instance so files can be replaced
  nsExec::Exec 'taskkill /IM OpenSync.exe /F'
  nsExec::Exec 'taskkill /IM syncthing.exe /F'
  SetOutPath "$INSTDIR"
  File "${STAGE}\OpenSync.exe"
  File "${STAGE}\syncthing.exe"
  File "${STAGE}\SYNCTHING-LICENSE.txt"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortcut "$SMPROGRAMS\OpenSync.lnk" "$INSTDIR\OpenSync.exe"
  CreateShortcut "$DESKTOP\OpenSync.lnk" "$INSTDIR\OpenSync.exe"
  ; opensync:// connection links open the app
  WriteRegStr HKCU "Software\Classes\opensync" "" "URL:OpenSync Connection Link"
  WriteRegStr HKCU "Software\Classes\opensync" "URL Protocol" ""
  WriteRegStr HKCU "Software\Classes\opensync\DefaultIcon" "" "$INSTDIR\OpenSync.exe,0"
  WriteRegStr HKCU "Software\Classes\opensync\shell\open\command" "" '"$INSTDIR\OpenSync.exe" "%1"'
  ; Windows firewall prompt is shown by the system on first run
  ; uninstall entry
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\OpenSync" "DisplayName" "OpenSync"
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\OpenSync" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\OpenSync" "DisplayIcon" "$INSTDIR\OpenSync.exe"
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\OpenSync" "Publisher" "OpenSync"
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\OpenSync" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegDWORD HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\OpenSync" "NoModify" 1
SectionEnd

Section "Uninstall"
  nsExec::Exec 'taskkill /IM OpenSync.exe /F'
  nsExec::Exec 'taskkill /IM syncthing.exe /F'
  Delete "$INSTDIR\OpenSync.exe"
  Delete "$INSTDIR\syncthing.exe"
  Delete "$INSTDIR\SYNCTHING-LICENSE.txt"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\OpenSync.lnk"
  Delete "$DESKTOP\OpenSync.lnk"
  DeleteRegKey HKCU "Software\Classes\opensync"
  DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\OpenSync"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "app.opensync.desktop"
  ; user data (%APPDATA%\OpenSync) and synced folders are kept on purpose
SectionEnd
