Unicode true

!define WAILS_INSTALL_SCOPE "user"
!define UNINST_KEY_NAME "Gitika"
!include "wails_tools.nsh"
!include "MUI2.nsh"

Name "${INFO_PRODUCTNAME}"
OutFile "..\..\..\bin\Gitika-Setup.exe"
InstallDir "$LOCALAPPDATA\Programs\${INFO_PRODUCTNAME}"
ManifestDPIAware true

VIProductVersion "${INFO_PRODUCTVERSION}.0"
VIFileVersion "${INFO_PRODUCTVERSION}.0"
VIAddVersionKey "CompanyName" "${INFO_COMPANYNAME}"
VIAddVersionKey "FileDescription" "${INFO_PRODUCTNAME} Installer"
VIAddVersionKey "ProductVersion" "${INFO_PRODUCTVERSION}"
VIAddVersionKey "FileVersion" "${INFO_PRODUCTVERSION}"
VIAddVersionKey "LegalCopyright" "${INFO_COPYRIGHT}"
VIAddVersionKey "ProductName" "${INFO_PRODUCTNAME}"

!define MUI_ICON "..\icon.ico"
!define MUI_UNICON "..\icon.ico"
!define MUI_WELCOMEFINISHPAGE_BITMAP "side.bmp"
!define MUI_FINISHPAGE_RUN "$INSTDIR\${PRODUCT_EXECUTABLE}"
!define MUI_FINISHPAGE_TEXT "Gitika lives in the tray, next to the clock. Windows may keep its icon behind the arrow there: drag it out to see the number of things that need you."
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
!insertmacro MUI_LANGUAGE "English"

# Coding agents keep the program open too, and Windows neither replaces nor deletes an open one.
!macro stopGitika
    # The full path, as a program of this name next to the installer would come first.
    nsExec::Exec '"$SYSDIR\taskkill.exe" /F /IM ${PRODUCT_EXECUTABLE}'
    Pop $0
    Sleep 1000
!macroend

Function .onInit
    !insertmacro wails.checkArchitecture
FunctionEnd

Section
    !insertmacro wails.setShellContext
    !insertmacro stopGitika
    SetOutPath $INSTDIR
    !insertmacro wails.files
    CreateShortcut "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk" "$INSTDIR\${PRODUCT_EXECUTABLE}"
    !insertmacro wails.writeUninstaller
    # The app updates itself, after which this version would be wrong.
    DeleteRegValue HKCU "${UNINST_KEY}" "DisplayVersion"
SectionEnd

Section "uninstall"
    !insertmacro wails.setShellContext
    !insertmacro stopGitika
    # Otherwise Claude Code and Codex would go on calling a program that is gone.
    ExecWait '"$INSTDIR\${PRODUCT_EXECUTABLE}" disconnect'

    DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Run" "gitika"
    ReadRegStr $0 HKCU "Software\Classes\AppUserModelId\Gitika" "CustomActivator"
    ${If} $0 != ""
        DeleteRegKey HKCU "Software\Classes\CLSID\$0"
    ${EndIf}
    DeleteRegKey HKCU "Software\Classes\AppUserModelId\Gitika"

    RMDir /r "$LOCALAPPDATA\gitika"
    Delete "$SMPROGRAMS\${INFO_PRODUCTNAME}.lnk"
    # An agent may start the program again at any moment until it is gone.
    ${For} $1 1 5
        !insertmacro stopGitika
        # An update leaves the old program next to the new one while an agent still runs it.
        Delete "$INSTDIR\${PRODUCT_EXECUTABLE}*"
        ${IfNot} ${FileExists} "$INSTDIR\${PRODUCT_EXECUTABLE}*"
            ${Break}
        ${EndIf}
    ${Next}
    !insertmacro wails.deleteUninstaller
    RMDir "$INSTDIR"
SectionEnd
