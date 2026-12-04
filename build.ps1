# Meter 构建脚本（Windows PowerShell）
# 用法: .\build.ps1
$ErrorActionPreference = "Stop"

$root = Split-Path -Parent $MyInvocation.MyCommand.Path
$go = "go"
if (Test-Path "E:\idea\.tools\go\bin\go.exe") {
    $go = "E:\idea\.tools\go\bin\go.exe"
}

New-Item -ItemType Directory -Force "$root\bin" | Out-Null

Write-Host "building meter..."
& $go build -trimpath -ldflags "-s -w" -o "$root\bin\meter.exe" "$root\cmd\meter"

Write-Host "building meterd..."
& $go build -trimpath -ldflags "-s -w" -o "$root\bin\meterd.exe" "$root\cmd\meterd"

Write-Host ""
Get-ChildItem "$root\bin" | Format-Table Name, Length

Write-Host "完成。"
Write-Host ""
Write-Host "快速开始："
Write-Host "  .\bin\meter.exe demo"
Write-Host "  .\bin\meter.exe"
Write-Host "  .\bin\meter.exe app"
Write-Host ""
Write-Host "团队版："
Write-Host "  .\bin\meterd.exe --data $env:USERPROFILE\.meter-server"
Write-Host ""
Write-Host "编辑器扩展："
Write-Host "  .\vscode-extension\install.ps1"
Write-Host ""
Write-Host "Windows 托盘："
Write-Host "  powershell -ExecutionPolicy Bypass -File .\tray\meter-tray.ps1"