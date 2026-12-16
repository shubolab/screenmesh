Unicode true
!include "MUI2.nsh"
!include "x64.nsh"
Name "ScreenMesh"
OutFile "../dist/ScreenMesh-Windows-x64-Setup.exe"
InstallDir "$LOCALAPPDATA\Programs\ScreenMesh"
RequestExecutionLevel user
SetCompressor /SOLID lzma
Icon "../.build/ScreenMesh.ico"
UninstallIcon "../.build/ScreenMesh.ico"
!define MUI_ABORTWARNING
!define MUI_FINISHPAGE_RUN "$INSTDIR\ScreenMesh.exe"
!define MUI_FINISHPAGE_RUN_TEXT "启动 ScreenMesh"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "SimpChinese"

Function .onInit
  ${IfNot} ${RunningX64}
    MessageBox MB_ICONSTOP "ScreenMesh 需要 64 位 Windows。"
    Abort
  ${EndIf}
FunctionEnd

!define UninstallKey "Software\Microsoft\Windows\CurrentVersion\Uninstall\ScreenMesh"
Section "ScreenMesh"
  SetShellVarContext current
  SetOutPath "$INSTDIR"
  File "../.build/windows/ScreenMesh.exe"
  File "../.build/windows/WebView2Loader.dll"
  SetOutPath "$INSTDIR\Helpers"
  File "../.build/windows/Helpers/ScreenMeshEngine.exe"
  SetOutPath "$INSTDIR\Resources"
  File "../.build/windows/Resources/node-amd64.gz"
  File "../.build/windows/Resources/node-arm64.gz"
  File "../.build/windows/Resources/NOTICE.txt"
  SetOutPath "$INSTDIR"
  WriteUninstaller "$INSTDIR\Uninstall.exe"
  CreateShortCut "$SMPROGRAMS\ScreenMesh.lnk" "$INSTDIR\ScreenMesh.exe"
  CreateShortCut "$DESKTOP\ScreenMesh.lnk" "$INSTDIR\ScreenMesh.exe"
  WriteRegStr HKCU "${UninstallKey}" "DisplayName" "ScreenMesh"
  WriteRegStr HKCU "${UninstallKey}" "DisplayVersion" "${VERSION}"
  WriteRegStr HKCU "${UninstallKey}" "DisplayIcon" "$INSTDIR\ScreenMesh.exe"
  WriteRegStr HKCU "${UninstallKey}" "UninstallString" '"$INSTDIR\Uninstall.exe"'
SectionEnd

Section "Uninstall"
  SetShellVarContext current
  Delete "$DESKTOP\ScreenMesh.lnk"
  Delete "$SMPROGRAMS\ScreenMesh.lnk"
  DeleteRegKey HKCU "${UninstallKey}"
  Delete "$INSTDIR\ScreenMesh.exe"
  Delete "$INSTDIR\WebView2Loader.dll"
  Delete "$INSTDIR\Helpers\ScreenMeshEngine.exe"
  Delete "$INSTDIR\Resources\node-amd64.gz"
  Delete "$INSTDIR\Resources\node-arm64.gz"
  Delete "$INSTDIR\Resources\NOTICE.txt"
  Delete "$INSTDIR\Uninstall.exe"
  RMDir "$INSTDIR\Helpers"
  RMDir "$INSTDIR\Resources"
  RMDir "$INSTDIR"
SectionEnd
