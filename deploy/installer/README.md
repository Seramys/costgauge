# CostGauge 安装器（Inno Setup）

自定义品牌化的 Windows 安装向导：黑白猫头鹰风格、默认安装到非 C 盘、开始菜单/桌面快捷方式、可选开机启动。

## 构建

1. 安装 Inno Setup 6（一次性）：

```powershell
winget install -e --id JRSoftware.InnoSetup
```

2. 先构建桌面端可执行文件（在 `desktop/` 下）：

```powershell
cd ..\..\desktop
go build -tags desktop,production -o D:\dev-cache\meter-test\meter-desktop.exe .
```

3. 生成安装包：

```powershell
cd ..\..\deploy\installer
.\build.ps1
```

产物：`deploy\installer\output\CostGauge-Setup-0.4.1.exe`

## 特性

- **默认目录非 C 盘**：优先 `D:\Program Files\CostGauge`；无 D 盘则 E，再回退系统盘（可在向导中修改）。
- **品牌向导图**：`assets/wizard-large.bmp` / `wizard-small.bmp`（黑白猫头鹰）；`SetupIconFile=assets/appicon.ico`。
- **快捷方式**：开始菜单 + 可选桌面快捷方式。
- **可选开机启动**：写入 `HKCU\...\Run`（托盘常驻）。
- **中英双语**向导。

## 文件

- `CostGauge.iss` — 安装脚本
- `assets/` — 向导图与图标
- `build.ps1` — 一键构建
- `dist/` — 放入待打包的 meter-desktop.exe（build.ps1 会自动复制）
