<div align="center">
  <img src="docs/assets/banner.png" alt="CostGauge · AI 成本治理" width="100%">
</div>

<h1 align="center">CostGauge · AI 成本治理</h1>

<p align="center"><a href="README_EN.md">English</a> · <b>简体中文</b></p>

<p align="center">
  <a href="LICENSE"><img alt="License" src="https://img.shields.io/badge/License-Apache%202.0-C2410C.svg"></a>
  <img alt="Go" src="https://img.shields.io/badge/Go-1.22%2B-00ADD8.svg">
  <img alt="Platform" src="https://img.shields.io/badge/Platform-Windows%20%7C%20macOS%20%7C%20Linux-2F5BFF.svg">
  <img alt="Self-hosted" src="https://img.shields.io/badge/Self--hosted-100%25-0B8F5A.svg">
  <img alt="Sources" src="https://img.shields.io/badge/Sources-43-0F0F0D.svg">
  <img alt="PRs" src="https://img.shields.io/badge/PRs-welcome-brightgreen.svg">
</p>

<p align="center"><b>看得清每一分 AI 成本，管得住每一个 Agent。</b><br>
自托管的 AI 用量采集与成本治理平台 —— 43 个编码工具自动采数，<br>
个人省钱 + 团队预算、告警、对账、策略、审计，一个二进制搞定。本地只读，绝不外传内容。</p>

<p align="center">
  <a href="#问题">问题</a> · <a href="#一眼看见">看见</a> · <a href="#看懂花在哪">看懂</a> ·
  <a href="#把它省下来">省钱</a> · <a href="#团队一起治理">团队</a> · <a href="#常驻托盘">常驻</a> · <a href="#安装">安装</a>
</p>

---

## 问题

你每月的 AI 账单只有一个总数。它不告诉你这笔钱花在哪个项目、哪个模型、哪个任务上，也不告诉你其中有哪部分是浪费掉的。

Claude Code、Codex、Cursor、Copilot……每个工具每用一次都会在本地写一个会话文件，里面是每一次模型调用的 token 和价格。**CostGauge 读这些文件，把账单拆开给你看**——从头到尾只读本地、只取元数据，不碰 prompt、代码和回复。

## 一眼看见

打开就是一个页面：本月花了多少、预算用到哪、有没有异常。

<img src="docs/assets/readme/overview.png" alt="总览" width="100%">

今日、昨日、7 日均、预测月底，加上 130 天的活跃热力图和整月趋势——所有数字都是你本机真实发生的。

## 看懂花在哪

每一分钱都能按 **人 / 项目 / 模型 / 工具** 四个维度拆到具体的一条会话、一次调用。

<img src="docs/assets/readme/usage.png" alt="用量" width="100%">

缓存命中率、一次通过率、环比——不只是花了多少，更是花得值不值。

## 把它省下来

```bash
meter optimize              # 26 个检测器，A–F 健康分
meter optimize --apply      # 真改配置（备份 + journal）
meter act undo <id>         # 带漂移校验地回滚
```

读写比、冗余重读、MCP 长期未用、CLAUDE.md 过长、上下文过重、低缓存命中……每条建议都标注能省多少钱、以及可回滚。

## 团队一起治理

个人看清了，团队的问题才浮上来：谁在超支、账单和实际对不对得上、有没有人外发了敏感文件。CostGauge 把这一层也做了。

<img src="docs/assets/readme/budgets.png" alt="团队治理" width="100%">

- **预算 / 告警**：五层 scope，7 指标 × webhook/Slack/SMTP/控制台，超支即本地阻断（`guard check`，断网 72h 宽限）。
- **月度对账**：账本 vs 供应商账单，差异 >5% 自动告警，月度关账内容哈希冻结。
- **策略**：Ed25519 签名策略下发，客户端验签（团队/版本/生效期/过期）。
- **审计**：JSONL 哈希链，`?verify=1` 一键校验篡改。
- **角色**：成员看个人、管理员看完全体、财务只读对账——页面与面板同一套门控。

服务端 `meterd` 是单文件、可自托管：数据在你自己手里，默认 JSONL，可换 SQLite / Postgres。

## 常驻托盘

关掉窗口不是退出——缩到系统托盘（猫头鹰图标）。点一下，弹出**带动画的多标签面板**：环形预算图、较上月、每日柱状、模型占比条，随点随看。

<div align="center"><img src="docs/assets/readme/panel.png" alt="托盘面板" width="46%"></div>

也可以在「设置 → 关闭时后台运行」里切换成真退出。面板内容按角色渲染——成员只看个人，管理员/财务多一个团队分区。

## 架构

<img src="docs/assets/readme/architecture.png" alt="架构" width="100%">

采集（43 源，只读元数据）→ 计价（离线价目、五档口径）→ 治理（`meterd`：重算计价、预算、签名策略、告警、对账、哈希链审计）→ 呈现（CLI、无边框桌面控制台 + 托盘面板、VS Code / Cursor 扩展）。

## 安装

**Windows（推荐）**：下载 `CostGauge-Setup-*.exe` 双击，走你自己的安装向导——默认装非 C 盘、建快捷方式、可选开机自启、注册"应用和功能"卸载项。

**从源码（Go 1.22+）**

```bash
git clone https://github.com/<your-name>/costgauge.git
cd costgauge
./build.sh            # macOS / Linux（Windows 用 .\build.ps1）
```

**60 秒**

```bash
./bin/meter demo     # 写入 30 天演示数据
./bin/meter          # 交互式控制台
```

## 隐私与安全

- 只读本地文件；只有 `guard install` 会显式改 Claude Code hooks，并先备份。
- 只采集元数据：token、模型、项目、时间，**不读 prompt / 代码 / 回复**。
- 服务端只收事件、不做内容聚合；token 不下发到前端；默认仅监听 `127.0.0.1`。

## License

[Apache-2.0](LICENSE)

<p align="center"><sub>CostGauge · 看得清每一分 AI 成本，管得住每一个 Agent。</sub></p>