param([string]$Exe = "D:\dev-cache\meter-test\meter-desktop.exe")
$ErrorActionPreference = 'Stop'
$here = Split-Path -Parent $MyInvocation.MyCommand.Path
if (-not (Test-Path $Exe)) { Write-Error "Executable not found: $Exe (build desktop first, or pass -Exe path)"; exit 1 }
Copy-Item -Force $Exe (Join-Path $here "dist\meter-desktop.exe")
$iscc = "C:\Program Files (x86)\Inno Setup 6\ISCC.exe"
if (-not (Test-Path $iscc)) { $iscc = "C:\Program Files\Inno Setup 6\ISCC.exe" }
if (-not (Test-Path $iscc)) { Write-Error "Inno Setup 6 not found. Install it first:  winget install -e --id JRSoftware.InnoSetup"; exit 1 }
& $iscc (Join-Path $here "CostGauge.iss")
Write-Host "Installer generated in deploy\installer\output\"
