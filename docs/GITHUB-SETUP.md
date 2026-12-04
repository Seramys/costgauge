# 发布到 GitHub · 仓库信息与创建步骤（SEO 定制）

仓库信息按「自带搜索热度 + 不撞车 + 精准长尾」打磨，对标并差异化 codeburn。

## 1. 仓库名

**首选：`costgauge`**（GitHub 全站 0 重名，产品/CLI/安装器一致）。

备选：`ai-cost-gauge`（更直白含关键词）、`costgauge-desktop`。

## 2. 描述（About / Description）

> 控制在 350 字符内，直接粘：

```
看得清每一分 AI 成本，管得住每一个 Agent —— 自托管的 AI 用量采集与成本治理平台。43 个编码工具自动采数，个人省钱 + 团队预算/告警/对账/策略/审计一体，按角色（成员/管理员/财务）门控。Self-hosted AI cost governance for Claude Code, Codex, Cursor, Copilot: token usage, budgets, reconciliation, audit, RBAC, Go.
```

**Website**：产品页/文档站（有则填）。

## 3. Topics（最多 20，按曝光优先级）

```
ai-cost
llm-cost
cost-governance
token-usage
finops
observability
claude-code
codex
cursor
copilot
openai
anthropic
usage-tracking
billing
reconciliation
budget-alerts
audit-log
self-hosted
golang
desktop-app
```

> 前 6 = 意图词（找成本治理/FinOps 的人）；中段 = 工具词（Claude Code/Cursor/Codex 用户会搜）；后段 = 工程词（Go/自托管/桌面）。相比 codeburn（偏个人 menubar），我们额外覆盖 `finops / reconciliation / budget-alerts / audit-log / self-hosted`，承接「团队治理」搜索流量，差异化且不与其正面撞词。

## 4. 创建步骤

1. github.com/new → Owner（你的账号）→ Name `costgauge`。
2. Description 粘贴第 2 节文案。
3. Public；**初始化选项全不勾**（README/LICENSE/.gitignore 已在本地）。
4. Create repository。
5. 仓库页 **About ⚙️**：填 Description、加上第 3 节 Topics、上传 `docs/assets/banner.png` 作 Social preview。
6. 推送本地：

```powershell
git init
git add .
git commit -m "feat: CostGauge — self-hosted AI cost governance (personal + team)"
git branch -M main
git remote add origin https://github.com/<owner>/costgauge.git
git push -u origin main
```

## 5. 发布 Release（强烈建议）

- Releases → Draft a new release → Tag `v0.4.1` → 标题 `CostGauge v0.4.1 — 个人 + 团队成本治理`。
- 上传资产：`installer-app/dist/CostGauge-Setup-0.4.1.exe`（Windows 安装包）、`bin/meter`、`bin/meterd`。
- 勾选 Set as latest release。

## 6. 曝光小贴士

- Topics 齐全 + Social preview（横幅）是搜索与分享点击的第一杠杆。
- README 已用「美化窗口框截图 + 与 codeburn 差异表」增强说服力（差异化卖点：团队治理/RBAC/自托管）。
- 提交到 Awesome 列表：awesome-claude-code、awesome-llmops、awesome-finops、awesome-go。
- 发一条带 3~4 张美化截图的推文，正文带 `#LLM #FinOps #ClaudeCode` 并 @ 相关社区。
- 可选 Star History 徽章：
  ```md
  [![Star History Chart](https://api.star-history.com/svg?repos=<owner>/costgauge&type=Date)](https://star-history.com/#<owner>/costgauge&Date)
  ```
