; SPDX-License-Identifier: GPL-2.0-or-later
Unicode true
!include "MUI2.nsh"
!include "x64.nsh"
!include "StrFunc.nsh"
${StrStr}
Name "OBS Link 双人连线 · IPv6"
OutFile "build/OBS-Link-IPv6-Setup-x64.exe"
RequestExecutionLevel admin
SetCompressor /SOLID lzma
ShowInstDetails nevershow
BrandingText "OBS Link"
!define MUI_WELCOMEPAGE_TITLE "安装 OBS 双人连线 · IPv6"
!define MUI_WELCOMEPAGE_TEXT "请先完全退出 OBS。此版本单独安装，不会启动 OBS、修改直播场景或更改防火墙。"
!define MUI_FINISHPAGE_TITLE "IPv6 双人连线已安装"
!define MUI_FINISHPAGE_TEXT "在 OBS 来源中添加「双人连线 · IPv6」。房主创建房间并复制房间号，对方粘贴加入。"
!insertmacro MUI_PAGE_WELCOME
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_LANGUAGE "SimpChinese"

Function .onInit
    ${IfNot} ${RunningX64}
        MessageBox MB_OK|MB_ICONSTOP "需要 64 位 Windows。"
        Abort
    ${EndIf}
FunctionEnd

Section
    ; Never close OBS or replace a running plugin.
    nsExec::ExecToStack '"$SYSDIR\tasklist.exe" /FI "IMAGENAME eq obs64.exe" /NH /FO CSV'
    Pop $0
    Pop $1
    ${StrStr} $2 "$1" "obs64.exe"
    ${If} $0 != "0"
    ${OrIf} $2 != ""
        MessageBox MB_OK|MB_ICONSTOP "无法确认 OBS 已退出。请完全关闭 OBS 后再安装。"
        SetErrorLevel 1
        Abort
    ${EndIf}
    SetShellVarContext all
    StrCpy $0 "$APPDATA\obs-studio\plugins\obs-link-ipv6"
    CreateDirectory "$0\data"
    SetOutPath "$0\bin\64bit"
    File "build\windows\obs-link-ipv6\bin\64bit\obs-link-ipv6.dll"
    File "build\windows\obs-link-ipv6\bin\64bit\obs-link-peer6.exe"
    SetOutPath "$0"
    File "README.md"
    File /oname=source.zip "build\obs-link-ipv6-source.zip"
    File /oname=licenses.zip "build\licenses.zip"
SectionEnd
