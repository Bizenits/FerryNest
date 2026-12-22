; FerryNest Windows installer (per-user, no administrator rights needed)
; makensis -DVERSION=1.0.0 -DARCH=amd64 -DSTAGE=<dir> -DOUTFILE=<setup.exe> installer.nsi
Unicode true
!include "MUI2.nsh"

Name "FerryNest"
OutFile "${OUTFILE}"
InstallDir "$LOCALAPPDATA\Programs\FerryNest"
RequestExecutionLevel user
SetCompressor /SOLID lzma
!define MUI_ICON "icon.ico"
!define MUI_UNICON "icon.ico"
!define MUI_FINISHPAGE_RUN "$INSTDIR\FerryNest.exe"
!define MUI_FINISHPAGE_RUN_TEXT "立即打开 FerryNest"

!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "SimpChinese"
!insertmacro MUI_LANGUAGE "English"

!ifndef NUMVERSION
  !define NUMVERSION "${VERSION}"
!endif
VIProductVersion "${NUMVERSION}.0"
VIAddVersionKey /LANG=${LANG_SIMPCHINESE} "ProductName" "FerryNest"
VIAddVersionKey /LANG=${LANG_SIMPCHINESE} "FileVersion" "${NUMVERSION}.0"
VIAddVersionKey /LANG=${LANG_SIMPCHINESE} "FileDescription" "FerryNest 安装程序"
VIAddVersionKey /LANG=${LANG_SIMPCHINESE} "LegalCopyright" "FerryNest"

Section "Install"
  ; stop a running instance so files can be replaced
  nsExec::Exec 'taskkill /IM FerryNest.exe /F'
  nsExec::Exec 'taskkill /IM syncthing.exe /F'
  SetOutPath "$INSTDIR"
  File "${STAGE}\FerryNest.exe"
  File "${STAGE}\syncthing.exe"
  File "${STAGE}\SYNCTHING-LICENSE.txt"
  File "${STAGE}\LICENSE.txt"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortcut "$SMPROGRAMS\FerryNest.lnk" "$INSTDIR\FerryNest.exe"
  CreateShortcut "$DESKTOP\FerryNest.lnk" "$INSTDIR\FerryNest.exe"
  ; ferrynest:// connection links open the app
  WriteRegStr HKCU "Software\Classes\ferrynest" "" "URL:FerryNest Connection Link"
  WriteRegStr HKCU "Software\Classes\ferrynest" "URL Protocol" ""
  WriteRegStr HKCU "Software\Classes\ferrynest\DefaultIcon" "" "$INSTDIR\FerryNest.exe,0"
  WriteRegStr HKCU "Software\Classes\ferrynest\shell\open\command" "" '"$INSTDIR\FerryNest.exe" "%1"'
  ; Windows firewall prompt is shown by the system on first run
  ; uninstall entry
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FerryNest" "DisplayName" "FerryNest"
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FerryNest" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FerryNest" "DisplayIcon" "$INSTDIR\FerryNest.exe"
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FerryNest" "Publisher" "FerryNest"
  WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FerryNest" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegDWORD HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FerryNest" "NoModify" 1
SectionEnd

Section "Uninstall"
  nsExec::Exec 'taskkill /IM FerryNest.exe /F'
  nsExec::Exec 'taskkill /IM syncthing.exe /F'
  Delete "$INSTDIR\FerryNest.exe"
  Delete "$INSTDIR\syncthing.exe"
  Delete "$INSTDIR\SYNCTHING-LICENSE.txt"
  Delete "$INSTDIR\LICENSE.txt"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR"
  Delete "$SMPROGRAMS\FerryNest.lnk"
  Delete "$DESKTOP\FerryNest.lnk"
  DeleteRegKey HKCU "Software\Classes\ferrynest"
  DeleteRegKey HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\FerryNest"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "app.ferrynest.desktop"
  ; user data (%APPDATA%\FerryNest) and synced folders are kept on purpose
SectionEnd
