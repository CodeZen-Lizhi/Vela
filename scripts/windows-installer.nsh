; Microsoft Edge WebView2 Evergreen Runtime 的客户端标识，用于安装前检测。
!define VELA_WEBVIEW2_CLIENT_GUID "{F3017226-FE2A-4295-8BDF-00C3A9A7E4C5}"

; 安装流程开始前检查 WebView2；缺失时调用微软官方引导程序补齐，无法完成则中止安装。
!macro customInit
  Call VelaEnsureWebView2
!macroend

; 查询 64 位 Machine 和当前用户范围；非空的 pv 且不是 0.0.0.0 才表示运行时可被应用使用。
Function VelaWebView2Installed
  Push $1
  SetRegView 64
  ReadRegStr $1 HKLM "SOFTWARE\WOW6432Node\Microsoft\EdgeUpdate\Clients\${VELA_WEBVIEW2_CLIENT_GUID}" "pv"
  StrCmp $1 "" 0 VelaWebView2Validate
  ReadRegStr $1 HKLM "SOFTWARE\Microsoft\EdgeUpdate\Clients\${VELA_WEBVIEW2_CLIENT_GUID}" "pv"
  StrCmp $1 "" 0 VelaWebView2Validate
  ReadRegStr $1 HKCU "SOFTWARE\Microsoft\EdgeUpdate\Clients\${VELA_WEBVIEW2_CLIENT_GUID}" "pv"
  StrCmp $1 "" 0 VelaWebView2Validate
  StrCpy $0 ""
  Goto VelaWebView2CheckDone

VelaWebView2Validate:
  StrCmp $1 "0.0.0.0" 0 VelaWebView2Present
  StrCpy $0 ""
  Goto VelaWebView2CheckDone

VelaWebView2Present:
  StrCpy $0 "1"

VelaWebView2CheckDone:
  SetRegView lastused
  Pop $1
FunctionEnd

; 缺失运行时先下载微软官方引导程序，再按安装模式运行并复核注册结果。
Function VelaEnsureWebView2
  Push $0
  Push $1
  Push $2
  Call VelaWebView2Installed
  StrCmp $0 "1" VelaWebView2Done

  IfSilent VelaWebView2Download
  MessageBox MB_OK|MB_ICONINFORMATION "Vela needs Microsoft Edge WebView2 Runtime to display its window. The installer will now download and install it from Microsoft. Keep this computer connected to the Internet."

VelaWebView2Download:
  DetailPrint "Downloading Microsoft Edge WebView2 Runtime..."
  nsExec::ExecToStack `powershell.exe -NoLogo -NoProfile -NonInteractive -Command "$$ErrorActionPreference='Stop'; $$ProgressPreference='SilentlyContinue'; [Net.ServicePointManager]::SecurityProtocol=[Net.SecurityProtocolType]::Tls12; $$out=Join-Path $$env:TEMP 'Vela-WebView2-Setup.exe'; Invoke-WebRequest -UseBasicParsing -TimeoutSec 60 -Uri 'https://go.microsoft.com/fwlink/p/?LinkId=2124703' -OutFile $$out"`
  Pop $0
  Pop $1
  StrCmp $0 "0" 0 VelaWebView2DownloadFailed
  StrCpy $1 "$TEMP\Vela-WebView2-Setup.exe"
  IfFileExists "$1" 0 VelaWebView2DownloadFailed

  StrCpy $2 ""
  IfSilent VelaWebView2SilentArgs
  Goto VelaWebView2RunBootstrapper

VelaWebView2SilentArgs:
  StrCpy $2 "/silent /install"

VelaWebView2RunBootstrapper:
  DetailPrint "Installing Microsoft Edge WebView2 Runtime..."
  ExecWait '"$1" $2' $0
  Delete "$1"
  StrCmp $0 "0" 0 VelaWebView2InstallFailed
  Call VelaWebView2Installed
  StrCmp $0 "1" VelaWebView2Done
  MessageBox MB_OK|MB_ICONSTOP "Microsoft installed the WebView2 bootstrapper, but Microsoft Edge WebView2 Runtime is still unavailable. Install the runtime from Microsoft and run the Vela installer again: https://developer.microsoft.com/microsoft-edge/webview2/"
  Abort

VelaWebView2DownloadFailed:
  Delete "$TEMP\Vela-WebView2-Setup.exe"
  MessageBox MB_OK|MB_ICONSTOP "Vela could not download Microsoft Edge WebView2 Runtime because this computer is offline or Microsoft's download service is unavailable. Connect to the Internet and run the Vela installer again, or install the runtime from Microsoft: https://developer.microsoft.com/microsoft-edge/webview2/ (PowerShell exit code: $0)"
  Abort

VelaWebView2InstallFailed:
  MessageBox MB_OK|MB_ICONSTOP "Microsoft Edge WebView2 Runtime could not be installed (exit code: $0). Install the runtime from Microsoft and run the Vela installer again: https://developer.microsoft.com/microsoft-edge/webview2/"
  Abort

VelaWebView2Done:
  Pop $2
  Pop $1
  Pop $0
FunctionEnd
