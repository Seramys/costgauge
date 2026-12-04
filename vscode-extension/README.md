# Meter · VS Code / Cursor 扩展

在编辑器里看今日 AI 成本，不必切到终端。

## 安装

### 方式一：脚本安装（推荐）

```powershell
.\install.ps1
```

会同时复制到 VS Code 与 Cursor 的扩展目录（存在才复制），然后重启编辑器。

### 方式二：手动

把整个 `vscode-extension` 目录复制到：

```
%USERPROFILE%\.vscode\extensions\meter-dev.meter-vscode-0.1.0
%USERPROFILE%\.cursor\extensions\meter-dev.meter-vscode-0.1.0
```

重启编辑器。

### 方式三：打包 vsix

```bash
npm install -g @vscode/vsce
cd vscode-extension
vsce package
code --install-extension meter-vscode-0.1.0.vsix
```

## 先准备 meter

扩展本身不含采集逻辑，它调用 `meter` 可执行文件：

1. 构建：在仓库根目录运行 `.\build.ps1`
2. 让扩展能找到它，任选一种：
   - 把 `bin` 加入 PATH
   - 在设置里填 `meter.binaryPath` 的绝对路径
   - 把 `meter.exe` 放到当前工作区的 `bin/` 下（扩展会自动发现）

## 功能

| 功能 | 位置 |
|---|---|
| 今日成本 | 右下角状态栏 `$(pulse) $x.xx`，点击打开仪表盘 |
| 侧边栏 | 活动栏 Meter 图标 → AI 成本面板 |
| 周期报表 | 侧边栏按 今日 / 本周 / 本月 / 30 天 / 6 月 / 全部 切换 |
| 命令 | `Meter: 刷新用量`、`Meter: 扫描本地用量`、`Meter: 打开仪表盘`、`Meter: 安装 Guard` |

## 设置

| 键 | 默认 | 说明 |
|---|---|---|
| `meter.binaryPath` | `meter` | CLI 路径 |
| `meter.refreshSeconds` | `60` | 状态栏刷新间隔，0 关闭 |
| `meter.period` | `month` | 侧边栏统计周期 |

## 说明

- 扩展只读，不修改代码。
- 数据来自 `meter` 本地解析，不读取 prompt 与回复内容。
- Cursor 的扩展市场与 VS Code 不完全一致，脚本安装最稳。
- 如果没有数据，先在终端运行 `meter demo` 或 `meter scan`。