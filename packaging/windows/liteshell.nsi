; LiteShell Windows 安装包（NSIS）
; 版本号从 mygo.json 传入，不在这里写死：
;   makensis -DVERSION=0.1.33 -DSRCDIR=<exe/dll 所在目录> -DOUTFILE=<setup.exe 路径> liteshell.nsi
; 默认装到当前用户目录 %LocalAppData%\Programs\LiteShell，不要管理员权限。
; 目录可写，配置文件和 exe 同目录，整个文件夹拷走就跟着走；
; 卸载只删程序文件，配置留在安装目录。

Unicode True
RequestExecutionLevel user
SetCompressor /SOLID lzma

!ifndef VERSION
  !error "必须用 -DVERSION=<版本号> 传入版本（取自 mygo.json）"
!endif
!ifndef SRCDIR
  !define SRCDIR "..\..\dist\windows-amd64"
!endif
!ifndef OUTFILE
  !define OUTFILE "liteshell-${VERSION}-windows-amd64-setup.exe"
!endif

!define APPNAME "LiteShell"
!define PUBLISHER "Abcd789JK"
!define UNINSTALL_KEY "Software\Microsoft\Windows\CurrentVersion\Uninstall\LiteShell"

Name "${APPNAME} ${VERSION}"
OutFile "${OUTFILE}"
InstallDir "$LOCALAPPDATA\Programs\${APPNAME}"
InstallDirRegKey HKCU "${UNINSTALL_KEY}" "InstallLocation"
ShowInstDetails show
ShowUninstDetails show

VIProductVersion "${VERSION}.0"
VIAddVersionKey "ProductName" "${APPNAME}"
VIAddVersionKey "FileVersion" "${VERSION}"
VIAddVersionKey "ProductVersion" "${VERSION}"
VIAddVersionKey "CompanyName" "${PUBLISHER}"
VIAddVersionKey "FileDescription" "${APPNAME} 安装程序"

!include "MUI2.nsh"
!define MUI_ICON "..\..\assets\icon.ico"
!define MUI_UNICON "..\..\assets\icon.ico"
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN "$INSTDIR\LiteShell.exe"
!define MUI_FINISHPAGE_RUN_TEXT "立即运行 LiteShell"

!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_COMPONENTS
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "SimpChinese"

; 程序运行中覆盖 exe 会半更新：检测到先提示关闭，可重试
; 标签带调用方传入的唯一 ID：宏内 ${__LINE__} 各行展开不同，新版 NSIS 解析不了
!macro CheckNotRunning ID
  checkRunning_${ID}:
    nsExec::Exec 'cmd /C tasklist /FI "IMAGENAME eq LiteShell.exe" /NH | find /I "LiteShell.exe" >NUL'
    Pop $0
    IntCmp $0 0 +2 notRunning_${ID} notRunning_${ID}
    MessageBox MB_RETRYCANCEL|MB_ICONEXCLAMATION "LiteShell 正在运行，请先关闭它再继续。" IDRETRY checkRunning_${ID}
    Abort
  notRunning_${ID}:
!macroend

Section "LiteShell（必选）" SecMain
  SectionIn RO
  !insertmacro CheckNotRunning install
  ; 先装到暂存目录校验齐全，再换入：中途失败不留 exe/dll 版本错配
  SetOutPath "$INSTDIR\.liteshell-new"
  File "${SRCDIR}\LiteShell.exe"
  File "${SRCDIR}\ghostty-vt.dll"
  IfFileExists "$INSTDIR\.liteshell-new\LiteShell.exe" exeStaged 0
    Abort "安装文件不完整，已中止（旧版未动）"
  exeStaged:
  IfFileExists "$INSTDIR\.liteshell-new\ghostty-vt.dll" dllStaged 0
    Abort "安装文件不完整，已中止（旧版未动）"
  dllStaged:
  SetOutPath "$INSTDIR"
  Delete "$INSTDIR\LiteShell.exe.bak"
  Delete "$INSTDIR\ghostty-vt.dll.bak"
  IfFileExists "$INSTDIR\LiteShell.exe" 0 exeBakDone
    Rename "$INSTDIR\LiteShell.exe" "$INSTDIR\LiteShell.exe.bak"
  exeBakDone:
  IfFileExists "$INSTDIR\ghostty-vt.dll" 0 dllBakDone
    Rename "$INSTDIR\ghostty-vt.dll" "$INSTDIR\ghostty-vt.dll.bak"
  dllBakDone:
  ClearErrors
  Rename "$INSTDIR\.liteshell-new\LiteShell.exe" "$INSTDIR\LiteShell.exe"
  IfErrors exeSwapFailed dllSwap
  exeSwapFailed:
    Rename "$INSTDIR\LiteShell.exe.bak" "$INSTDIR\LiteShell.exe"
    Rename "$INSTDIR\ghostty-vt.dll.bak" "$INSTDIR\ghostty-vt.dll"
    Abort "换入新版失败，已恢复旧版"
  dllSwap:
  ClearErrors
  Rename "$INSTDIR\.liteshell-new\ghostty-vt.dll" "$INSTDIR\ghostty-vt.dll"
  IfErrors dllSwapFailed swapDone
  dllSwapFailed:
    Delete "$INSTDIR\LiteShell.exe"
    Rename "$INSTDIR\LiteShell.exe.bak" "$INSTDIR\LiteShell.exe"
    Rename "$INSTDIR\ghostty-vt.dll.bak" "$INSTDIR\ghostty-vt.dll"
    Abort "换入新版失败，已恢复旧版"
  swapDone:
  Delete "$INSTDIR\LiteShell.exe.bak"
  Delete "$INSTDIR\ghostty-vt.dll.bak"
  RMDir "$INSTDIR\.liteshell-new"
  ; 许可全文在设置「关于」里；只有旧版安装留下的松散许可才清
  ;（有旧卸载程序或本安装标记才删，不误删用户同名文件）
  IfFileExists "$INSTDIR\Uninstall.exe" cleanLicense checkMarker
  checkMarker:
  IfFileExists "$INSTDIR\.liteshell-installed" cleanLicense licenseDone
  cleanLicense:
    Delete "$INSTDIR\LICENSE"
    Delete "$INSTDIR\THIRD_PARTY_LICENSES.md"
  licenseDone:
  FileOpen $0 "$INSTDIR\.liteshell-installed" w
  FileWrite $0 "${VERSION}"
  FileClose $0
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateDirectory "$SMPROGRAMS\${APPNAME}"
  CreateShortcut "$SMPROGRAMS\${APPNAME}\LiteShell.lnk" "$INSTDIR\LiteShell.exe" "" "$INSTDIR\LiteShell.exe"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayName" "${APPNAME}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "Publisher" "${PUBLISHER}"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "DisplayIcon" "$INSTDIR\LiteShell.exe"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "InstallLocation" "$INSTDIR"
  WriteRegStr HKCU "${UNINSTALL_KEY}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoModify" 1
  WriteRegDWORD HKCU "${UNINSTALL_KEY}" "NoRepair" 1
SectionEnd

Section "桌面快捷方式" SecDesktop
    CreateShortcut "$DESKTOP\LiteShell.lnk" "$INSTDIR\LiteShell.exe" "" "$INSTDIR\LiteShell.exe"
SectionEnd

Section "Uninstall"
  !insertmacro CheckNotRunning uninstall
    Delete "$INSTDIR\LiteShell.exe"
  Delete "$INSTDIR\ghostty-vt.dll"
  Delete "$INSTDIR\LiteShell.exe.bak"
  Delete "$INSTDIR\ghostty-vt.dll.bak"
  RMDir /r "$INSTDIR\.liteshell-new"
  IfFileExists "$INSTDIR\.liteshell-installed" 0 skipLicense
    Delete "$INSTDIR\LICENSE"
    Delete "$INSTDIR\THIRD_PARTY_LICENSES.md"
  skipLicense:
  Delete "$INSTDIR\.liteshell-installed"
  Delete "$INSTDIR\Uninstall.exe"
  Delete "$SMPROGRAMS\${APPNAME}\LiteShell.lnk"
  RMDir "$SMPROGRAMS\${APPNAME}"
  Delete "$DESKTOP\LiteShell.lnk"
  DeleteRegKey HKCU "${UNINSTALL_KEY}"
  RMDir "$INSTDIR"
  ; 只删程序文件和快捷方式：config.json 等配置文件留在安装目录，
  ; RMDir 在目录非空时自动失败，不会误删配置
SectionEnd
