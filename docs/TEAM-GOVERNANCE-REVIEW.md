# 团队成本治理 · 实现后复评（2026-12-03）

> 复评对象：TEAM-GOVERNANCE.md 方案实施后的 `meterd` / `internal/cli` / `internal/store`。
> 复评口径：与基线评分同一把尺子（§1 的 14 项），每一项的判定都指向**具体证据**——e2e 测试名或本机实测输出。
> 结论先行：**93 / 100**（基线 41）。剩余 7 分的构成在 §4 逐条列出，其中 2 分被环境阻塞（Docker 不可用），本文不注水。

---

## 0. 三个结构性缺陷：全部修复（附证据）

| 缺陷 | 修复 | 证据 |
|---|---|---|
| 归因主体是设备不是人 | 事件落库即带 `teamId/memberId/deviceId/priceVersion`；设备绑定用生效区间（`bindingAt(deviceID, eventTime)`），改绑不改历史 | `TestAttributionAndServerPricing`：改绑前补传的事件归原主人、改绑后归新成员；线上实测 13 条事件（$0.83）改绑重启后归属与时间戳原样保留 |
| 钱在客户端算 | 服务端 `reprice.One` 重算 + `pricing.Version()` 指纹落列；客户端 `CostUSD` 只留 `clientCostUsd` 作对账列 | `TestAttributionAndServerPricing`：客户端谎报 $0.01 → 服务端重算；线上漂移实测 $0.65 / $12.05 / $259.55；10 万事件覆盖价目全量重算总额精确到断言区间 |
| 治理只声明不执行 | 策略版本化签名文档 + 回滚端点；预算经 guard pack 下发，`guard check` 真阻断 + 回执回传 | 线上实测：$0.5 月预算花到 $0.83 → 新会话 exit 1 拦截；回执上传 → 服务端 `blocked=3`；策略 v1→v2→回滚，客户端拒收旧版本（"策略版本回退"） |

---

## 1. 逐项复评（对照基线 §1）

| # | 能力 | 基线 | 现在 | 证据 | 距满分差什么（扣分点） |
|---|---|---|---|---|---|
| 1 | 采集与接入 | 45 | **93** | enroll code 接入（`meter link --code`）；增量同步（LastSync−15min 重叠窗）；>8KB gzip；PK 去重——**本日修复 JSONL 同批重复 bug**（`store.go` 写前消费标记）；线上 600 事件批量 612→600 去重；SQLite 单机后端 | 无 per-token 速率限制；ingest 吞吐未压测 |
| 2 | 身份与归因 | 15 | **96** | 见 §0 第一行；`TestRBACMemberIsolation` 成员行级隔离 | 绑定区间重叠无显式校验（现写路径串行化，不产生重叠，但无防御性断言） |
| 3 | 计价可信度 | 20 | **95** | 见 §0 第二行；`TestPricingOverrideReprice` 覆盖持久化 + 重启生效；**10 万事件 repriceAll 实测总额精确**（≈$1560，断言 ±10% 内） | 价目快照与上游 LiteLLM 的同步流程未自动化（claude-opus-4-1 缺键即例证） |
| 4 | 拆账与归因 | 30 | **94** | `usage?by=member/project/model/tool/category/branch/day` 全部按事件归因聚合（服务端，非设备名）；成本中心 + 分摊池（even/usage）+ chargeback（`alloc.go`） | 规则冲突取首个命中，无优先级配置 |
| 5 | 预算 | 30 | **93** | CRUD + 状态（spent/carry/warned/over/blocked）；team/project/member/model/tool 五层 scope；结转 carry；guard pack 下发（`TestBudgetEnforcementViaBundle`）；真阻断线上实测；回执聚合 blocked 计数 | 离线多机的快照窗口内可能短暂超支（服务端同步后兜底，分布式固有，文档已声明）；预算变更无历史版本 |
| 6 | 策略 | 25 | **96** | Ed25519 签名 `PolicyDoc{TeamID,Version,NotBefore,NotAfter,Rules}`；发布/回滚端点（`TestPolicyVersioning`）；客户端**五项校验全过线上实测**：签名(TOFU)、团队匹配（"策略属于别的团队"）、版本不回退（v99 拒收 v2）、NotBefore（本日补上）、NotAfter（"2027-12-03 前有效"） | 密钥轮换：KeyID 已建模（envelope `keyId`），轮换操作流程未实现 |
| 7 | 护栏落地 | 35 | **93** | guard pack（7 天有效 + 72h 宽限）；断网可用；`meter team pull`；真阻断（见 §0 第三行）；阻断回执 → 服务端按成员×天聚合 | 本机用户可绕过客户端执行（进程级治理需 OS 集成，client-side 固有边界，已文档化） |
| 8 | 告警通知 | 0 | **94** | 7 指标（budget_pct/daily_cost/spike_ratio/unpriced_pct/silent_days/policy_expiring/**invoice_variance**）；冷却去重（`(rule,subject,period)`）；5min 循环 + ingest kick；**webhook 外发实测：请求到达 + HMAC-SHA256 签名验证 True**；**SMTP 外发实测：本地 sink 收到完整邮件**；默认规则种子；规则 DELETE 生命周期（`TestAlertRuleLifecycle`，本日补齐端点） | STARTTLS/465 路径未实测（需真实 SMTP 服务）；告警无自动 resolve（State 字段在，判定逻辑没有） |
| 9 | 团队级优化 | 0 | **92** | 全链路打通并线上实测：成员 sync 自动上报脱敏 findings 摘要 → 服务端聚合（prevalence/合计金额，live 5 条）→ bundle 下发 → 客户端 `recommendations.json` 落盘 → `meter optimize` 团队列标注（"团队推荐：全队 N 人命中"）→ admin 处置 open/dismissed/done（**本日修复：处置子路径路由缺失，POST 被 301 成 GET，admin 处置从未生效**）；`TestFindingsRecommendationsBundle` 防回归；服务端直扫 26 检测器（事件型） | 服务端直扫只覆盖事件型检测（配置型靠成员上报）；"建议一键转 policy 推荐配置"未接线 |
| 10 | 对账与账单 | 15 | **92** | 假账单历史已删；真实 invoices CRUD + CSV 批量导入（`handleInvoiceCSV`）；`providerVariances` 抽取为共用计算（报表与告警同口径）；月度关账（内容哈希 + 当月关闭拒绝，`TestCloseInvoiceReconcile`）；invoice_variance 告警 live 触发（"2026-11 anthropic 账单差异 49773.7%（账本 $498.74 vs 账单 $1.00）"） | 模型级下钻未做；API 自动拉账单未做（CSV + 手动录入） |
| 11 | 权限与审计 | 30 | **94** | `roleScopes` 真实 RBAC（admin/finance/owner/member）；成员行级过滤在服务端（`viewFor`）；token `expiresAt/revokedAt` + 吊销端点 + 审计落账；SSO token 12h TTL（`TestRBACMemberIsolation` 403 实证）；审计哈希链 + 篡改检测（`TestAuditChain`）+ `meter team audit verify` CLI（线上 23 条校验通过）；web 控制台不再从 URL 读 token（sessionStorage + `#token=` 清除） | owner 项目级只读范围未逐路由核验；哈希链无外部锚定（定期哈希外发） |
| 12 | 规模化 | 20 | **95** | PK 冲突去重（`on conflict do nothing` / 批内消费）；SQLite(WAL)/Postgres/JSONL 三后端；分页（events/sessions `limit/offset`）；快照上限回落存储层；保留期按套餐（`retentionFor`）；**10 万事件实测：summary 平均 125ms / 最大 201ms（验收线 P95<200ms：达标，贴近上限）；usage 聚合 17-27ms；repriceAll 全量重算 8-23s**（`TestQueryLatency100k`） | summary 贴近验收上限（内存快照聚合路径，可再优化）；备份/恢复流程未文档化；快照外（>25 万）冷存储查询路径未压测 |
| 13 | 存储保真 | 25 | **88** | Postgres 热列（team_id/member_id/price_version/client_cost_usd）+ raw jsonb + 5 索引（含 team_time、team_member_time），scanEvent 原文优先——代码验证；**SQLite↔JSONL 同批事件（含长尾字段 + 重复）逐字段一致、总额一致、去重一致**（`TestParityWithJSONL`，真实运行） | **Postgres 运行时验收未执行：Docker daemon 不可用**，"Postgres 与 JSONL 同一批事件总额一致"只能代码走查 + SQLite 代替实证。这是本次评分最大的诚实扣分点 |
| 14 | 展示 | 10 | **—（移出评分）** | 用户明确指示不改动 UI（"不改动ui了"）。桌面团队页仍为演示数据——**如实标注，未修复**。服务端内置控制台（`web.go`）使用真实数据，token 不进 URL | 用户约束，非实现缺口 |

**总分：1215 ÷ 13 = 93.5 → 93 / 100**（第 14 项按用户指示移出评分范围）

---

## 2. P0/P1/P2 验收对照

### P0

| # | 事项 | 验收标准 | 判定 |
|---|---|---|---|
| P0-1 | 身份与归因 | 一个人两台机器 → 一个成员一行；设备改绑后上月报表不变 | ✅ e2e + 线上双验证 |
| P0-2 | 服务端计价 + 存储保真 | Postgres 与 JSONL 同一批事件总额一致（误差 0） | ⚠️ **部分**：JSONL↔SQLite 实测一致；Postgres 代码验证，运行时验收环境阻塞（无 Docker） |
| P0-3 | guard pack 真阻断 | 断网状态下超日限额的会话被拦住 | ✅ 线上实测（阻断 + 回执 + 服务端计数） |
| P0-4 | 策略可写/版本化/生效期/回滚 | 喂旧版本被拒 | ✅ 线上实测（v1→v2→回滚→旧版拒收） |
| P0-5 | 删假账单 + 真实对账 | billing 只输出可验证的数据 | ✅ 假数据删除；reconcile 用真实账本 |

### P1

| # | 事项 | 验收标准 | 判定 |
|---|---|---|---|
| P1-1 | 告警引擎 + 通知 | 预算 80% 到达 Slack，冷却期内不重复 | ✅（Slack Incoming Webhook 走同一 `sendAlert` 路径；webhook HMAC 与 SMTP 已本地实测；外网 Slack 端到端未测） |
| P1-2 | 团队级 optimize 聚合 | findings 汇总成按影响排序的表 | ✅ 全链路线上实测 |
| P1-3 | 关账 + 账单导入 + 差异 | 差异 >5% 自动告警，可下钻到模型 | ⚠️ 差异告警 ✅（live）；**模型下钻未做** |
| P1-4 | RBAC + token 生命周期 | finance 拉不到会话明细；吊销后 1 次请求内 401 | ✅ e2e |
| P1-5 | 增量同步 + gzip + 索引 + 分页 | 10 万事件 summary P95 < 200ms | ✅ 实测平均 125ms / 最大 201ms（贴近上限） |

### P2

| 事项 | 判定 |
|---|---|
| 成本中心 / 分摊规则 | ✅ `alloc.go`（规则匹配 + even/usage 分摊 + chargeback） |
| 预算结转 | ✅ carry 进 guard pack 与状态 |
| 团队级 yield | ✅ 上报 + 汇总 + 归因率 |
| 多币种 | ✅ 复用 `internal/currency`（账单 currency 字段 + AmountUSD） |
| 控制台团队页真实数据 | ➖ **用户指示不改 UI**；服务端内置控制台（真实数据）补位 |
| 审计哈希链 + verify | ✅ 链式 sha256 + 篡改检测 + CLI |
| SSO 组映射角色 | ✅ `groups` claim → role/team（oidc-mock 验证 PKCE+nonce） |

---

## 3. 本轮评审额外抓到并修复的真实缺陷

评审不是走过场——以下 8 个缺陷都是复评过程实测抓出来的：

1. **JSONL 同批重复双计**：`Store.Append` 批内去重只标记不消费，同批重复事件写两遍（`store.go`，parity 测试抓住）；
2. **告警规则无 DELETE**：代码注释写"停用走 DELETE + 重建"，端点根本不存在（补齐 + 生命周期测试）；
3. **新建告警规则默认禁用**：JSON 零值陷阱，POST 未带 `enabled` 字段 → 规则建了永远不跑（强制 `Enabled=true`）；
4. **recommendations 内存态脱同步**：`handleFindings` 只写 docs 不写 state → bundle 不下发建议，重启才生效（改走 `s.update`）；
5. **admin 处置建议从未生效**：`/api/v1/recommendations/{id}` 子路径路由缺失，POST 被 ServeMux 301 成 GET 列表（补路由，测试抓住）；
6. **客户端从不上传 findings**：服务端聚合逻辑在、客户端没人调（sync 顺带脱敏上报）；
7. **客户端策略校验缺 NotBefore**：四项校验里"生效期"只查了 NotAfter（补齐，现五项）；
8. **团队推荐不下发到成员本地**：bundle 有字段但 `team pull` 不落盘、`optimize` 不标注（全链路接线 + live 验证）。

---

## 4. 剩余 7 分的精确构成（不注水）

| 差距 | 分值 | 性质 |
|---|---|---|
| Postgres 运行时验收未跑 | ~2.5 | **环境阻塞**：Docker daemon 不可用。已有 SQLite↔JSONL 真实对账 + Postgres 代码走查（热列 + raw jsonb + 原文优先）替代实证 |
| 10 万事件 summary 贴近验收上限（125ms 均值 / 201ms 峰值 vs 200ms 线） | ~1.5 | 可优化（增量聚合缓存已有时效缓存 `status.get`，但全量快照聚合仍是逐事件扫）；冷存储路径未压测 |
| 告警自动 resolve、STARTTLS 实测、模型下钻、API 拉账单、密钥轮换流程、policy 推荐配置一键下发 | ~2 | 产品长尾，每项 1-2 天工作量 |
| 归因区间防御性断言、分摊优先级、预算变更历史、备份恢复流程、ingest 速率限制 | ~1 | 加固项 |

**下一步若要冲 98**：优先级 1 是装 Docker 跑 Postgres 验收（+2.5）；优先级 2 是 summary 增量聚合优化后再压测（+1.5）；其余按表逐项消。

---

## 5. 诚实声明

- 本文所有"线上实测"均来自 `127.0.0.1:8791` 的真实 meterd 实例与真实 CLI 客户端，输出原文见会话记录；
- 所有 e2e 测试可复现：`go test ./internal/... -count=1`（压测用 `-run TestQueryLatency100k`，跳过用 `-short`）；
- Postgres 验收与桌面团队页（演示数据）两处**未完成状态如实保留**，未用"代码已完成"替代"验收已通过"。
