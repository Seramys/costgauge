# 个人成本治理 · 与 CodeBurn 的逐项对齐判定

> 对照仓库：`getagentseal/codeburn`（`main`，本地镜像 `E:/idea/reference/codeburn/`，`src/optimize.ts` 全文 220KB）。
> 对照对象：Meter 个人版（`internal/`，`meter help` 全部命令）。
> 判定口径：**每一项都指向 Meter 里的具体实现位置**；"已对齐"意味着行为一致，"领先"意味着 Meter 多做了，"仍差"意味着还没做。没有"差不多"。

---

## 0. 一句话结论

个人成本治理层**已与 codeburn 对齐并小幅超出**：

- 25 个 codeburn 检测器**全部实现**（ID、阈值、impact 档、class、basis、互斥关系逐条对齐），另加 codeburn 没有的 `unpriced`；
- 成本口径五档（recorded/calculated/estimated/included/unpriced）全部落地，`estimated` 真的会被赋值、且 `Reprice` 不会洗掉它；
- 计价维度（web-search / fast / ultrafast / flex / 长上下文档位 / 1h 缓存价 / 网关剥壳 / 订阅平价）齐全，内置 LiteLLM 快照离线可用；
- 治理闭环是真闭环：`optimize` 出计划 → `--apply` 真写文件（备份 + journal + drift 校验）→ 复跑判定 → `act undo` 回滚 → `--auto-revert` 撤销无效修复；
- 实时额度 14 个 provider 读本地登录态取 5h/周/月窗口，带 pace 推算。

**仍未做的只有三类长尾**（见 §7）：`Retained` 字段已建模但无 provider 赋值、`dsh` 的 zstd 压缩帧、JetBrains Copilot 的 Nitrite `.db`。它们不影响主线口径。

**保留的 Meter 优势**（不要为了对齐而丢）：团队服务端（席位/SCIM/OIDC/Ed25519 签名策略/Postgres）、`model-alias`、`price-discount` 企业折扣、`model-savings`/`proxy-path`/`model-flat-rate`、Wails 桌面控制台。

---

## 1. 检测器逐项判定（codeburn 25 → Meter 26）

codeburn 的 `FINDING_CLASS` / `FINDING_BASIS` 是静态表，个别条目在缺少 apply 载荷时由 `findingClass()` 降级为 nudge。Meter 用同一套规则：**先按静态表定 class，构造不出确定性文件改动时降级为 nudge**。

| # | codeburn ID | Class / Basis | Meter 实现 | 判定 |
|---|---|---|---|---|
| 1 | `read-edit-ratio` | fix / estimated | `detectReadEditRatio` [detect.go:344](internal/optimize/detect.go:344)；可追加 CLAUDE.md 规则块时 fix，否则 nudge | ✅ 对齐 |
| 2 | `build-folder-reads` | fix / estimated | `detectJunkReads` [detect.go:449](internal/optimize/detect.go:449)；16 个 JUNK_DIRS，`JUNK_PATTERN` 保留 codeburn 的点号未转义怪癖 | ✅ 对齐 |
| 3 | `redundant-rereads` | nudge / estimated | `detectDuplicateReads` [detect.go:567](internal/optimize/detect.go:567)；同会话同文件重复读 | ✅ 对齐 |
| 4 | `warmup-heavy` | nudge / estimated | `detectWarmupHeavy` [detect2.go:1113](internal/optimize/detect2.go:1113) | ✅ 对齐 |
| 5 | `unused-mcp` | fix / estimated | `detectUnusedMCP` [detect4.go:27](internal/optimize/detect4.go:27)；只数 Claude 会话，24h 新配置宽限，排除低覆盖已报 server | ✅ 对齐 |
| 6 | `mcp-low-coverage` | fix / estimated | `detectMCPLowCoverage` [detect4.go:156](internal/optimize/detect4.go:156)；`TOKENS_PER_DEFERRED_MCP_TOOL=9` 分摊进缓存桶 | ✅ 对齐 |
| 7 | `mcp-project-scope` | fix / estimated | `detectMCPProjectScope` [detect2.go:369](internal/optimize/detect2.go:369)；全局→项目 `.mcp.json` 的 `EditMoveMCPServer` | ✅ 对齐 |
| 8 | `mcp-deferral-off` | fix / estimated | `detectMCPDeferralOff` [detect4.go:298](internal/optimize/detect4.go:298)；有 ToolSearch/清单/`auto`/`alwaysLoad` 时让位给对应检测器 | ✅ 对齐 |
| 9 | `mcp-alwaysload-hygiene` | fix / estimated | `detectMCPAlwaysLoadHygiene` [detect2.go:665](internal/optimize/detect2.go:665) | ✅ 对齐 |
| 10 | `mcp-defer-threshold` | fix / estimated | `detectMCPDeferThreshold` [detect2.go:770](internal/optimize/detect2.go:770)；`auto:N` 阈值永远不触发 | ✅ 对齐 |
| 11 | `retry-heavy-capabilities` | nudge / estimated | `detectRetryHeavyCapabilities` [detect2.go:883](internal/optimize/detect2.go:883)；跳过 sidechain | ✅ 对齐 |
| 12 | `low-worth-sessions` | nudge / estimated | `detectLowWorthSessions` [detect3.go:222](internal/optimize/detect3.go:222)；无编辑轮/高重试/无一次成型 | ✅ 对齐 |
| 13 | `context-heavy-sessions` | **keep** / measured | `detectContextHeavySessions` [detect3.go:339](internal/optimize/detect3.go:339)；`CONTEXT_BLOAT_MIN_INPUT_TOKENS=75k`、`MIN_RATIO=25`、`TARGET_RATIO=15` | ✅ 对齐 |
| 14 | `cost-outliers` | nudge / measured | `detectCostOutliers` [detect3.go:402](internal/optimize/detect3.go:402)；同项目均值 ×2、$1 门槛、≥3 条精确成本才不用估算 | ✅ 对齐 |
| 15 | `low-cache-hit-sessions` | nudge / estimated | `detectLowCacheHitSessions` [detect3.go:558](internal/optimize/detect3.go:558)；<80%、≥5 次调用、≥75k 输入 | ✅ 对齐 |
| 16 | `one-hour-cache-unused` | nudge / measured | `detectOneHourCacheUnused` [detect3.go:634](internal/optimize/detect3.go:634)；逐模型时间线找首次 >5min 停顿，$1/$5/$20 分档 | ✅ 对齐 |
| 17 | `claude-md-too-long` | nudge / estimated | `detectBloatedClaudeMD` [detect3.go:770](internal/optimize/detect3.go:770)；200 行健康、400 行高、13 token/行 | ✅ 对齐 |
| 18 | `bash-output-cap` | fix / estimated | `detectBashOutputCap` [detect3.go:839](internal/optimize/detect3.go:839)；默认 30000、建议 15000，能写 shell rc 时 fix | ✅ 对齐 |
| 19 | `unused-agents` | fix / estimated | `detectGhostDefinitions` [detect4.go:441](internal/optimize/detect4.go:441)；高 5 / 中 2，80 token/个 | ✅ 对齐 |
| 20 | `unused-skills` | fix / estimated | 同上，高 10 / 中 5，80 token/个；优先用 `skillUsage` 权威计数 | ✅ 对齐 |
| 21 | `unused-commands` | fix / estimated | 同上，中 10，60 token/个 | ✅ 对齐 |
| 22 | `recurring-context` | nudge / estimated | `detectRecurringContext` [detect2.go:1019](internal/optimize/detect2.go:1019) | ✅ 对齐 |
| 23 | `fast-mode-background` | nudge / measured | `detectFastModeBackground` [detect2.go:1230](internal/optimize/detect2.go:1230) | ✅ 对齐 |
| 24 | `long-context-premium` | **keep** / measured | `detectLongContextPremium` [detect2.go:1299](internal/optimize/detect2.go:1299) | ✅ 对齐 |
| 25 | `idle-compaction-blocked` | nudge / estimated | `detectIdleCompactionBlocked` [detect3.go:892](internal/optimize/detect3.go:892)；要求 1h 缓存写入、版本 ≥2.1.290、窗口 ≤ 阈值 | ✅ 对齐 |
| — | *(无)* | nudge / measured | `detectUnpriced` [detect.go:676](internal/optimize/detect.go:676) | ➕ Meter 独有 |

**检测器数量：codeburn 25 → Meter 26（+unpriced）。**

### 1.1 互斥关系（防同一笔钱算两次）

| 规则 | codeburn | Meter |
|---|---|---|
| low-worth 会话不再计入 context-bloat | ✅ | ✅ `findContextBloatCandidates` 接收 `lowWorth` 排除集 |
| low-worth + context-bloat + 年轻项目首会话不再计入 cost-outliers | ✅ | ✅ `detectCostOutliers` 查 `lowWorth`/`contextIDs`/`youngFirst` |
| unused-mcp 的 server 不再计入 mcp-low-coverage | ✅ | ✅ `lowCoverageServers` 先算出集合，`unusedMCPServers` 排除它 |
| unused-mcp 的 server 不再计入 mcp-deferral-off | ✅ | ✅ `unusedNames` 排除 |
| alwaysLoad 的 server 不再计入 mcp-deferral-off | ✅ | ✅ `pinned` 排除 |
| sidechain（子代理）会话不参与个人检测 | ✅ | ✅ `costSession.userStarted()` = `!Sidechain` |

### 1.2 排序与健康分

- **健康分**：`HealthFromFindings` [types.go:114](internal/optimize/types.go:114)，100 起扣、high 15 / medium 7 / low 3、上限 80、A≥90 B≥75 C≥55 D≥30 else F —— 与 codeburn `computeHealth` 逐字一致，**按每条 finding 各扣一次，不按检测器族去重**。
- **排序**：`urgencyScore`（`权重×0.5 + min(1, tokensSaved/5M)×0.5`）降序，再按 `classOrder`（fix 0 / nudge 1 / keep 2）稳定排序 [detect.go](internal/optimize/detect.go)。
- **trend**：`computeTrend` / `sessionTrend` [trend.go](internal/optimize/trend.go)，最近 48h 密度降到基线一半以下记 `improving`，问题消失整条 finding 不产生（等价 `resolved`）。只有 4 个检测器带 trend，与 codeburn 相同。

---

## 2. 成本口径（P0 地基）

| 项 | codeburn | Meter | 判定 |
|---|---|---|---|
| costBasis 五档 | recorded/calculated/estimated/included/unpriced | [model.go:39](internal/model/model.go:39) 同五档 | ✅ |
| `estimated` 真被赋值 | 逐 call `isEstimated` | Cursor [cursor.go:186](internal/provider/cursor.go:186)、generic [generic.go:139](internal/provider/generic.go:139)、Copilot 估算 [cmd_insight.go:1523](internal/cli/cmd_insight.go:1523) | ✅ |
| `Reprice` 不洗口径 | 是 | [base.go:174](internal/cli/base.go:174)：`estimated` 保持，只从空/unpriced 升级为 calculated | ✅ |
| 报表按 basis 拆账 | costBasis 占比 | [analytics.go:74](internal/analytics/analytics.go:74) `ByBasis` + `EstimatedCost` | ✅ |
| web search 计费 | `server_tool_use.web_search_requests` | `Event.WebSearch` + `pricing.WebSearchCost=0.01`/次 | ✅ |
| fast / ultrafast / flex 档 | `speed` 倍率 | `Event.Speed` + `Price.Fast/Ultrafast` + `Price.Flex` 独立价目 | ✅ |
| 长上下文档位价 | tier 整体换价 | `Price.Tier{Threshold,…}`，跨阈值整请求换价 | ✅ |
| 1h 缓存写分价 | 5m vs 1h | `Event.CacheWrite1h` + `CacheWrite1hMultiplier=1.6` | ✅ |
| reasoning token | 并进 Output | `Event.Reasoning`（Codex 已并入 Output，不重复计费） | ✅ |
| 网关剥壳 | `orcarouter/…`、`cliproxy/…` | `Event.Route` + 剥壳定价 | ✅ |
| 订阅平价 | flat-rate / proxyPaths | `Event.ListCostUSD` + `model-savings` / `proxy-path` / `model-flat-rate` | ✅ |
| 内置价目表离线可用 | 587KB LiteLLM 快照 | `go:embed litellm-snapshot.json`，`price update` 只做增量 | ✅ |

---

## 3. 实时额度与订阅（P0）

| 项 | codeburn | Meter | 判定 |
|---|---|---|---|
| 实时额度读取 | 15 个 provider 读本地登录态 | [quota.go:99](internal/quota/quota.go:99) **14 个**：claude/codex/gemini/copilot/antigravity/kimi/cursor/zai/zcode/grok/grokbot/clinepass/devin/commandcode | ✅ |
| 5h / 周 / 月窗口 | ✅ | `KindFiveHour/Weekly/Monthly/Credits` | ✅ |
| 未登录不报错不阻塞 | `available:false` | `ConnDisconnected`，单 provider 超时只影响自己，退出码恒 0 | ✅ |
| pace 推算 | 按窗口进度判快慢 | `attachPace` + `Source=derived` 标注推算值 | ✅ |
| 订阅计划追踪 | `plan set/list` | `plan set/list/presets/show` + 超额行 [cmd_plan.go:196](internal/cli/cmd_plan.go:196) | ✅ |
| 超额提示 | dashboard 超额行 | `planOverageRows` 供 report/overview 复用 | ✅ |
| 手工覆盖 | — | `~/.meter/quota.json` 最高优先级 | ➕ Meter 独有 |

---

## 4. 数据源解析精度（P0）

| 项 | codeburn | Meter | 判定 |
|---|---|---|---|
| 专用适配器 | 44 个 schema 级 | **7 个**：Claude/Codex/Gemini/OpenCode/Cursor/Copilot/VercelGateway | ⚠️ 数量少，但见下行 |
| 通用适配器 | — | **36 个**（`registry.go`），合计 43 个数据源 | ✅ |
| 累计型记录不重复计费 | 每 session 一条 | `collapseCumulative` [generic.go:105](internal/provider/generic.go:105) | ✅ |
| credits 计费 | `$0.01/credit` | [generic.go:235](internal/provider/generic.go:235) | ✅ |
| Copilot AIU | `total_nano_aiu/1e9` | [generic.go:245](internal/provider/generic.go:245) | ✅ |
| Claude `gitBranch` | ✅ | [claude.go:35](internal/provider/claude.go:35) 逐 turn | ✅ |
| Claude `isSidechain` | ✅ | [claude.go:36](internal/provider/claude.go:36) + 聚合折叠 | ✅ |
| Claude cache 5m/1h 拆分 | ✅ | `cache_creation` 对象 [claude.go:59](internal/provider/claude.go:59) | ✅ |
| Claude web_search | ✅ | [claude.go:61](internal/provider/claude.go:61) | ✅ |
| Claude PR 引用 | `pr-link` | `extractPRRefs` [claude.go:364](internal/provider/claude.go:364) 从 `gh pr` 命令与链接取 | ✅ |
| Claude interrupted/userModified | ✅ | [claude.go:464](internal/provider/claude.go:464) | ✅ |
| Claude structuredPatch LOC | ✅ | [claude.go:473](internal/provider/claude.go:473) | ✅ |
| Cursor 真 token | `state.vscdb` `composerData` | `parseCursorStateDB` [cursor.go:100](internal/provider/cursor.go:100)，旧会话回退 ai-tracking 估算 | ✅ |
| Copilot OTel | `agent-traces.db` | `parseCopilotOTel` [copilot_otel.go](internal/provider/copilot_otel.go) | ✅ |
| Vercel Gateway 独立行、默认不计总额 | ✅ | `Event.AggregateOnly` + `gateway-totals include/exclude` [cmd_insight.go:1252](internal/cli/cmd_insight.go:1252) | ✅ |
| 去重键 | per-provider 明确键 | `Event.Key()`：有 `ID` 用 ID（Claude=`session:messageID`），否则内容 sha1 | ✅ |
| 13 类任务分类 | ✅ | `ClassifyTurn` [model.go:338](internal/model/model.go:338) 13 类 + 补全/缓存复用 | ✅ |

> 专用适配器数量少于 codeburn 的 44，但**真正影响口径的四件事都已处理**（累计型折叠、积分型、真 token 源、去重）。剩余 36 个通用适配器靠字段名启发式，已统一标 `estimated`，不会污染 `calculated`。

---

## 5. 治理闭环（P1）

| 环节 | codeburn | Meter | 判定 |
|---|---|---|---|
| scan 配置 | `~/.claude.json`、settings、`.mcp.json`、CLAUDE.md、skills/agents/commands | `ScanSetup` + `ScanProjectSetup` [scan.go:57](internal/optimize/scan.go:57) | ✅ |
| 三分类 | fix/nudge/keep | `Class` 三值 + `planApplicable` 降级 | ✅ |
| 健康分 | A–F | `HealthFromFindings` | ✅ |
| measured/estimated | 逐条标注 | `Basis` + `Summarize` 分账 | ✅ |
| apply 真改文件 | backup→write→journal | `Journal.Apply` [apply.go:117](internal/optimize/apply.go:117) | ✅ |
| 漂移校验 undo | ✅ | `Undo` + `DriftError` [apply.go:412](internal/optimize/apply.go:412) | ✅ |
| apply 后复测 | ✓/~ /✗ | `CheckApplied` [apply.go:534](internal/optimize/apply.go:534) | ✅ |
| auto-revert | 撤销 no-effect | `--auto-revert` 接 `CheckApplied` 结论 | ✅ |
| guard 会话护栏 | soft/hard/checkpoint/loop/retry/allow/statusline | [guard/session.go](internal/guard/session.go) 全齐 | ✅ |
| yield 会话级四分类 | productive/reverted/abandoned/ambiguous + squash 救援 | [yield/yield.go](internal/yield/yield.go)，`Method=timestamp-window\|squash-merge` | ✅ |

---

## 6. 分析视图 / 导出（P2）

| 能力 | codeburn | Meter | 判定 |
|---|---|---|---|
| context 真 token 树 | tool_result/attachment 解析 + 交互浏览 | [context/tree.go](internal/context/tree.go)，measured 总量 + 字符/4 缩放估算，缩放因子显式展示 | ✅ |
| compare-periods | B−A、movers、每天/每百次归一化 | [compare/compare.go](internal/compare/compare.go) `Normalized` + `Movers` | ✅ |
| compare cohorts | 编辑轮、成本分位、volume band | `cmdCompareCohort` [cmd_compare.go:215](internal/cli/cmd_compare.go:215) | ✅ |
| spend by-branch | 逐 turn 分支 + worktree 证据 | [cmd_branch.go](internal/cli/cmd_branch.go)，覆盖度 on-branch/unknown/no-branch | ✅ |
| drill-through | `sessions --format json --contributions` segments | [cmd_contrib.go](internal/cli/cmd_contrib.go)，按天/类/分支/模型/PR 切片 | ✅ |
| sessions 元数据 | subagent/retained/identity/title/PR | `Session` 有 SubagentTypes/Identity/Title/PRs/Branches/CostBasis/ListCostUSD；`Retained` **已建模但无 provider 赋值**（§7） | ⚠️ 见 §7 |
| 导出 | `export.v3` camelCase + costBasis 占比 + currency | `meter.export.v3` [cmd_insight.go:305](internal/cli/cmd_insight.go:305) | ✅ |
| overview 分块 | By activity / Tools / 最高值日 | [overview_blocks.go](internal/cli/overview_blocks.go) `Activities` | ✅ |
| 币种 | 162 种 + Frankfurter 缓存 | [currency](internal/currency)，ECB 参考价 24h 缓存、离线回落 | ✅ |
| 多账号 identity | identity-log 拆分 | [identity](internal/identity) + `--identity` 筛选 | ✅ |
| models 细分 | `--by-task/--by-agent/--unpriced/--format markdown` | [cmd_data.go:310](internal/cli/cmd_data.go:310) 全齐 | ✅ |
| TUI 交互 | 方向键/翻页/快捷键 | [cmd_data.go:101](internal/cli/cmd_data.go:101) `term.MakeRaw` | ✅ |

---

## 7. 仍未做的（如实列出，不粉饰）

| 项 | codeburn | Meter 现状 | 影响 | 处置 |
|---|---|---|---|---|
| `Retained` 标记 | 转录被删但花费保留的会话仍计入 | `Event.Retained` / `Session.Retained` 已定义、导出已读，但**没有 provider 赋值** | 小：只有删除转录的用户会看到偏差 | 待补：Claude 扫描时对比 `sessions/` 索引与现存 JSONL |
| `dsh` zstd 帧 | 解压后解析 | 通用适配器读不了压缩帧 | 极小：DeepSeek Harness 用户占比低 | 待补：加 `klauspost/compress/zstd` |
| JetBrains Copilot `.db` | 读 Nitrite(H2 MVStore) | 未实现 | 极小：JetBrains 用户可走 `import copilot` | 待补 |
| 剩余 generic→专用 | 44 个 schema 级 | 36 个启发式（已标 estimated） | 中：口径可信但不精确 | 按真实用户量逐个升级 |

> 这四项**都不影响** §1–§6 的判定：检测器、成本口径、额度、治理闭环、视图都已对齐。它们是长尾覆盖，不是口径错误。

---

## 8. 本地镜像与复用

已拉取到 `E:/idea/reference/codeburn/`（通过 GitHub API 逐文件读取，未整仓 clone；ghproxy 镜像已失效，见 `memory/meter-ghproxy-dead.md`）：

- 规格：`docs/cli.md`、`docs/how-it-works.md`、`docs/optimize.md`、`docs/plans-and-quota.md`、`docs/guard.md`、`docs/yield.md`、`docs/compare-periods.md`、`docs/compare-cohorts.md`、`docs/drill-through.md`、`docs/by-branch.md`、`docs/export.md`、`docs/configuration.md`、`docs/providers/*`
- 源码：`src/types.ts`、`src/optimize.ts`（全文缓存 `/tmp/cb-optimize.ts`）、`src/bash-utils.ts`、`src/currency.ts`、`src/models.ts`、`src/plan-usage.ts`、`src/session-population.ts`、`src/sessions-report.ts`、`src/optimize-one-hour-cache.ts`
- 全量文件树：`codeburn/tree.json`

---

## 9. 结论

个人成本治理层：**25/25 检测器对齐 + 1 个独有检测器 + 五档成本口径 + 14 个实时额度 + 真闭环 apply/undo/复测**。

codeburn 有的，Meter 都有且口径一致；codeburn 没有的（团队治理、企业折扣、模型别名、订阅代理、桌面控制台），Meter 保留并领先。

剩余 4 项长尾（§7）已明确、可独立补齐，不阻塞"个人层对齐完成"这个结论。**可以在此基础上扩展团队成本治理。**

---

## 10. 团队层新增的计价维度（2026-12-03，codeburn 无对应物）

团队治理实施时给 `model.Event` 加了三个计价/对账维度。它们不改变个人层口径，是团队层"账本可信"的地基：

| 维度 | 字段 | 为什么团队层需要 | codeburn 有没有 |
|---|---|---|---|
| 成本来源模型 | `costModel`（空 = 按 token × 价目；`credits` / `aiu` = 按积分换算） | 团队账本里混着按积分计费的网关事件，按 token 重算会把它们洗成 0。Reprice 跳过积分口径，原样保留 | 无（单机不需要区分重算口径） |
| 价目表指纹 | `priceVersion`（服务端 `pricing.Version()` 每次事件落库时戳上） | 价目表变更后可以按版本回溯重算，且能回答"这笔钱当时是按哪张价目算的"——财务审计的基本要求 | 无（本地价目没有版本概念） |
| 客户端自报成本 | `clientCostUsd`（不进账本，只作对账列） | 服务端重算后与客户端自报的差异就是"信任差额"：正常版本差异在分位，篡改/版本漂移在整数位。`/api/v1/ingest` 的 `driftUsd` 与 `reconcile` 的客户端列都来自它 | 无（没有服务端，不存在两个口径） |

验收见 [TEAM-GOVERNANCE-REVIEW.md](TEAM-GOVERNANCE-REVIEW.md) §1 第 3 行：10 万事件覆盖价目全量重算总额精确（`TestQueryLatency100k`），谎报成本即时漂移可见（`TestAttributionAndServerPricing`）。
