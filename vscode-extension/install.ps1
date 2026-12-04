# Meter VS Code / Cursor 扩展安装脚本
$ErrorActionPreference = "Stop"

$src = Split-Path -Parent $MyInvocation.MyCommand.Path
$targets = @(
    (Join-Path $env:USERPROFILE ".vscode\extensions\meter-dev.meter-vscode-0.1.0"),
    (Join-Path $env:USERPROFILE ".cursor\extensions\meter-dev.meter-vscode-0.1.0")
)

foreach ($dest in $targets) {
    $parent = Split-Path -Parent $dest
    if (-not (Test-Path $parent)) {
        Write-Host "skip (not installed): $parent"
        continue
    }
    if (Test-Path $dest) { Remove-Item -Recurse -Force $dest }
    New-Item -ItemType Directory -Force $dest | Out-Null
    Copy-Item -Recurse -Force (Join-Path $src "*") $dest
    Write-Host "installed: $dest"
}

Write-Host ""
Write-Host "重启 VS Code / Cursor 后生效。"
Write-Host "如果扩展找不到 meter，请在设置里填 meter.binaryPath，或把 bin 加入 PATH。"