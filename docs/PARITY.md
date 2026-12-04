# 个人版对齐清单（对照 codeburn）

基线：codeburn `main`（本地镜像 `E:/idea/reference/codeburn/`，含 `src/optimize.ts` 全文、`docs/optimize.md`、`docs/plans-and-quota.md`、`docs/guard.md`、`docs/yield.md`、`docs/by-branch.md`、`docs/export.md`、`docs/providers/*`）。
逐项判定见 [GAP-vs-codeburn.md](GAP-vs-codeburn.md)。

## 已对齐 / 已实现

| 能力 | Meter | 备注 |
|---|---|---|
| 仪表盘 | `meter` | 简化版终端仪表盘，非全屏三栏 |
| 今日 / 本周 / 本月 | `today` / `week` / `month` | |
| 可粘贴月报 | `overview` | 含 By activity / Tools / 最高值日 |
| 一行状态 | `status [--json]` | 今日 + 本月 + 团队状态 |
| 报表 | `report --format table\|json\|csv` | 支持 `--from/--to`，按 costBasis 拆账 |
| 会话 | `sessions --top --project` | `--format json --contributions` 逐轮切片 |
| 模型 / 项目 / 工具 | `models` / `projects` / `tools` | `models --by-task/--by-agent/--unpriced/--format markdown` |
| 支出拆账 | `spend --by project\|model\|tool\|category` | `--format branch-json` 按分支归因 |
| 对比 | `compare` | 模型对模型、周期对周期（B−A/movers/归一化）、cohort |
| 优化 | `optimize [--apply] [--auto-revert]` | 26 个检测器，真写文件 + 备份 + journal + drift 校验 |
| 配置变更 | `act list/undo/report` | undo 带漂移校验，apply 后复测 ✓/~ /✗ |
| 导出 | `export --format csv\|json [-o]` | `meter.export.v3`，固定 camelCase + costBasis 占比 |
| 上下文构成 | `context [id] --json` | 真 token 总量 + 字符/4 缩放估算，缩放因子显式展示 |
| 成本 vs 产出 | `yield` | 会话级四分类 + squash-merge 救援 |
| 来源审计 | `audit` | |
| 价格 | `price list/set/update` | 内置 LiteLLM 快照（`go:embed`）+ 覆盖 |
| 模型别名 | `model-alias` | 修复 `pricing.Init` 未调用导致覆盖不生效 |
| 企业折扣 | `price-discount` | |
| 订阅 / 超额 | `plan set/list/presets/show` | per-provider 月费 + API 等价成本 + 超额行 |
| 实时额度 | `quota` | 14 个 provider 读本地登录态取 5h/周/月窗口 + pace |
| 货币 | `currency` | 162 种 + Frankfurter（ECB）24h 缓存、离线回落 |
| 多账号 | `identity [list\|label]` | `--identity` 筛选 |
| 自检 | `doctor` | 43 个数据源探测 |
| Web / 桌面 | `web` / `app` | Edge/Chrome app 模式；另有 Wails 桌面控制台 |
| MCP | `mcp` | `get_usage` / `get_savings` |
| Guard | `guard install/status/uninstall/check/allow/checkpoint/statusline` | 预算 + force push + 外发 + 敏感文件 + 会话级 soft/hard/loop/retry |
| 团队同步 | `link/sync/status/whoami/devices` | |
| 策略 | `policy pull/list/audit/check` | Ed25519 验签 |
| TUI 交互 | 方向键 / 1-6 / r / q | `term.MakeRaw` 纯 Go raw mode |

## 检测器对齐（25/25 + 1）

codeburn 的 25 个检测器全部实现，另加 `unpriced`。ID、阈值、impact 档、class、basis、互斥关系逐条对齐；健康分按 codeburn `computeHealth` 逐条扣分（high 15 / med 7 / low 3，上限 80）。详见 [GAP-vs-codeburn.md §1](GAP-vs-codeburn.md)。

## 成本口径

五档 `costBasis`（recorded / calculated / estimated / included / unpriced）全部落地；计价维度含 web-search、fast/ultrafast/flex、长上下文档位、1h 缓存价、网关剥壳、订阅平价。

## 仍未做的长尾（4 项，不影响主线口径）

| 项 | codeburn | Meter 现状 | 处置 |
|---|---|---|---|
| `Retained` 标记 | 转录删后花费仍保留 | 字段已建模、导出已读，无 provider 赋值 | 待补：Claude 扫描对比 `sessions/` 索引与现存 JSONL |
| `dsh` zstd 帧 | 解压后解析 | 通用适配器读不了压缩帧 | 待补：加 `klauspost/compress/zstd` |
| JetBrains Copilot `.db` | 读 Nitrite(H2 MVStore) | 未实现 | 待补（可先走 `import copilot`） |
| 剩余 generic→专用 | 44 个 schema 级 | 36 个启发式（统一标 estimated） | 按真实用户量逐个升级 |

## 事实澄清

1. **Cursor 在 codeburn 里也是估算**。它读 `state.vscdb` 的 `composerData.promptTokenBreakdown` 拿输入 token，输出是回复文本估算，缓存 token 在服务端；官方明确标注 estimated。Meter 已改读 `state.vscdb`，token 为 0 的旧会话回退 `ai-tracking.db` 估算。
2. **Copilot 在 codeburn 里不是全估算**。它优先读 VS Code 的 OTel SQLite `agent-traces.db`（真实 input/output/cache）。Meter 已实现 `parseCopilotOTel`，其他来源才按内容长度估算。
3. **codeburn 的存储也是文件**。`~/.cache/codeburn/` 下的 JSON 缓存，没有 Postgres/ClickHouse。Meter 默认 JSONL，团队版可切 Postgres。
4. **codeburn 的 Guard 没有模型白名单**。它只做软/硬预算、checkpoint、循环检测、重试检测、guard allow。Meter 的策略引擎额外做模型白名单（团队优势）。
5. **CLI 不是 Windows 专用**。Go 代码已交叉编译通过 Linux amd64、macOS arm64、Windows arm64。

## 需要你提供

| 事项 | 用途 |
|---|---|
| IdP 信息（issuer / client_id / client_secret / redirect_uri / authorize / token / jwks） | OIDC 真实登录联调；也可用本地 Keycloak |
| 任一高频工具的真实会话文件（脱敏） | 校准通用适配器 |
| 带 zstd 帧的 `dsh` 样本 | 补压缩帧解析 |
| JetBrains Copilot 的 Nitrite `.db`（只读副本） | 补 Nitrite 解析 |

## 历史完成记录

### 第四批（2026-11-20，真实集成）

- **Postgres**：Docker `postgres:16-alpine`，`meterd --db` 连接成功；2 条 Copilot 事件入库，`sum(cost_usd)=0.0839` 一致，`/api/v1/summary` 正常。
- **Keycloak**：`quay.io/keycloak/keycloak:26.0`，realm `meter` / client `meter-cli` / user `alice`；RS256 + JWKS 验签通过，自动建 `Alice Doe`，签发 `mtr_sso_...`。
- **Copilot 仿真**：构造 `agent-traces.db`（spans + span_attributes），`meter scan` 解析 2 条 span，成本 $0.08。

### 第三批（2026-11-20）

- **13 类分类**：Coding / Debugging / Feature Dev / Refactoring / Testing / Exploration / Planning / Delegation / Git Ops / Build/Deploy / Brainstorming / Conversation / General。
- **one-shot**：Claude Code JSONL 样本 → `编辑 3 · 重试 1 · one-shot 66.7%`。
- **存储抽象**：`store.Backend` 接口；JSONL 与 Postgres（pgx）双实现。

### 第二批（2026-11-20）

- **Cursor**：接入 `state.vscdb` 的 `composerHeaders` / `composerData` / `bubbleId.tokenCount`。
- **Copilot**：接入 `agent-traces.db` 的 OTel span。
- **context / act / yield / stats / quota / TUI / SSO** 首版落地。

### 第一批

- `pricing.Init` 修复（启动即加载，报表读取时按当前价格/别名/折扣重算）；新增 `overview`、`status`、`model-alias`、`price-discount`；交叉编译验证 Linux/macOS/Windows ARM64。
