# Meter Windows 托盘
# 用法: powershell -ExecutionPolicy Bypass -File .\tray\meter-tray.ps1
# 需要 meter.exe 在本仓库 bin 下，或已加入 PATH。

$ErrorActionPreference = "Stop"
Add-Type -AssemblyName System.Windows.Forms
Add-Type -AssemblyName System.Drawing

$root = Split-Path -Parent (Split-Path -Parent $MyInvocation.MyCommand.Path)
$meter = Join-Path $root "bin\meter.exe"
if (-not (Test-Path $meter)) {
    $cmd = Get-Command "meter" -ErrorAction SilentlyContinue
    if ($cmd) { $meter = $cmd.Source }
}
if (-not (Test-Path $meter)) {
    [System.Windows.Forms.MessageBox]::Show("找不到 meter.exe。先运行 build.ps1，或把 bin 加入 PATH。", "Meter")
    exit 1
}

$port = 8787
$url = "http://127.0.0.1:$port/"

function Test-Port {
    try {
        $c = New-Object System.Net.Sockets.TcpClient
        $c.Connect("127.0.0.1", $port)
        $c.Close()
        return $true
    } catch { return $false }
}

if (-not (Test-Port)) {
    Start-Process -FilePath $meter -ArgumentList "app --no-open --port $port" -WindowStyle Hidden
    $i = 0
    while (-not (Test-Port) -and $i -lt 30) { Start-Sleep -Milliseconds 200; $i++ }
}

$notify = New-Object System.Windows.Forms.NotifyIcon
$notify.Icon = [System.Drawing.SystemIcons]::Information
$notify.Text = "Meter · 正在读取"
$notify.Visible = $true

$menu = New-Object System.Windows.Forms.ContextMenuStrip
$open = $menu.Items.Add("打开控制台")
$open.Add_Click({ Start-Process $url })
$today = $menu.Items.Add("今日用量")
$today.Add_Click({
    try {
        $d = & $meter today --json | ConvertFrom-Json
        $cost = [double]$d.summary.costUsd
        [System.Windows.Forms.MessageBox]::Show(("今日 {0:C2} · {1} 次调用 · {2} 条会话" -f $cost, $d.summary.calls, $d.summary.sessions), "Meter")
    } catch {
        [System.Windows.Forms.MessageBox]::Show("读取失败：$($_.Exception.Message)", "Meter")
    }
})
$refresh = $menu.Items.Add("刷新")
$refresh.Add_Click({
    try {
        $d = & $meter today --json | ConvertFrom-Json
        $cost = [double]$d.summary.costUsd
        $notify.Text = ("Meter · 今日 " + $cost.ToString("C2"))
    } catch {
        $notify.Text = "Meter · 读取失败"
    }
})
$scan = $menu.Items.Add("扫描本地用量")
$scan.Add_Click({ Start-Process -FilePath $meter -ArgumentList "scan" -WindowStyle Hidden })
$menu.Items.Add("-") | Out-Null
$quit = $menu.Items.Add("退出")
$quit.Add_Click({
    $notify.Visible = $false
    $notify.Dispose()
    [System.Windows.Forms.Application]::Exit()
})

$notify.ContextMenuStrip = $menu
$notify.Add_DoubleClick({ Start-Process $url })

function Update-Text {
    try {
        $d = & $meter today --json | ConvertFrom-Json
        $cost = [double]$d.summary.costUsd
        $notify.Text = ("Meter · 今日 " + $cost.ToString("C2"))
    } catch {
        $notify.Text = "Meter · 未就绪"
    }
}

Update-Text
$timer = New-Object System.Windows.Forms.Timer
$timer.Interval = 60000
$timer.Add_Tick({ Update-Text })
$timer.Start()

[System.Windows.Forms.Application]::Run()