# 团队成本治理 · 现状评估与实现方案

> **状态更新（2026-12-03）**：本方案已实施完毕。三个结构性缺陷全部修复，P0 全部达成、P1 全部达成（模型下钻除外）、P2 全部达成（含控制台团队页：演示数据已清空，团队五页接真实服务端数据，空态诚实标注）。
> 复评 **93 / 100**（基线 41），逐项证据与剩余差距构成见 [TEAM-GOVERNANCE-REVIEW.md](TEAM-GOVERNANCE-REVIEW.md)。
> 复测入口：`go test ./internal/... -count=1`；规模化压测 `-run TestQueryLatency100k`。
> **桌面性能（2026-12-03）**：`app.go` 引入两级缓存（事件切片 + 整份快照，键 = events.jsonl mtime+size / config.json mtime / 价目版本），10 万事件刷新 **0.57s → 3.8~5.1ms**（冷首次 794ms 为必然成本）；会话表窗口化渲染（首屏 80 行 + 滚动增量 50 行），300 行页面 **107ms → ~22ms**，DOM 常驻 ≤130 行。`TeamSnapshot` 桥接（desktop/team.go）并行拉取服务端 12 个治理端点，单端点 4s 超时独立降级，token 不出 Go 侧；`live-team.js` 回填前端，未接入时显示真实空态而非演示数据。

> 评估对象：`meterd`（`internal/server`，1104 行）、`internal/store`、`internal/cli/cmd_team.go`（597 行）、`internal/policy`、`internal/guard`、`desktop`。
> 评估口径：一个团队愿意为「成本治理」付钱，是因为它能回答四个问题——**谁花的、花在哪、该不该花、超了怎么办**。
> 本文按这四条打分，再给出实现方案。个人层已与 codeburn 对齐（见 [GAP-vs-codeburn.md](GAP-vs-codeburn.md)），团队层是在此之上的放大。

---

## 0. 一句话结论

**现在是一个能跑通演示的团队服务端，不是一个能上生产的成本治理系统。**

骨架是对的（多租户、席位、SCIM、OIDC、Ed25519 签名、Postgres 双存储），但有三处**结构性错位**，不修的话在上面加任何功能都会继承错误：

1. **归因主体是设备，不是人** —— 成员、预算、席位、告警全部挂错对象；
2. **钱在客户端算，服务端不验** —— 信任边界放反了；
3. **策略是常量、预算是摆设** —— 治理是"声明"而不是"执行"。

评分：**41 / 100**。骨架 70 分，口径 30 分，闭环 15 分，规模化 20 分。

---

## 1. 逐项打分

| # | 能力 | 现状（证据） | 分数 | 判定 |
|---|---|---|---|---|
| 1 | 采集与接入 | `link`/`sync` 可用；每次 `st.All()` 全量重传（`cmd_team.go:105`），无游标、无压缩 | 45 | 能用，不扩 |
| 2 | 身份与归因 | 事件只带 `DeviceID`；`teamEvents` 按设备查团队（`server.go:400`）；`User` 与事件**无任何关联** | **15** | ❌ 根本缺陷 |
| 3 | 计价可信度 | 服务端不 import `pricing`；直接用客户端 `CostUSD` | **20** | ❌ 根本缺陷 |
| 4 | 拆账与归因 | `usage?by=member` 实际按 `DeviceID` 分组（`server.go:523`）；无成本中心/分摊 | 30 | 名不符实 |
| 5 | 预算 | `Budget` 是扁平列表（`server.go:101`）；仅算 spent/percent；**客户端从不拉取**（`cmdBudget` 只读本地 `cfg.Budgets`，`cmd_team.go:281`） | 30 | ❌ 根本缺陷 |
| 6 | 策略 | `s.rules = defaultRules()` 每次启动重置（`server.go:178`），**没有写接口**；`model-allowlist` 永远 disabled | 25 | 演示级 |
| 7 | 护栏落地 | `guard` 读本地 `cfg.Guard*`（`cmd_ext.go:276`），团队预算/策略到不了机器 | 35 | 断链 |
| 8 | 告警通知 | 无 webhook / Slack / SMTP，零代码 | **0** | ❌ 缺失 |
| 9 | 团队级治理闭环 | `internal/optimize` 只扫本机 `~/.claude`；服务端无聚合 | **0** | ❌ 缺失（最大差异点） |
| 10 | 对账与账单 | `handleBilling` 用循环编造 3 个月"paid"（`server.go:788`） | 15 | 假数据 |
| 11 | 权限与审计 | `finance` 角色只在注释里（`server.go:40`），无任何判定；token 无过期无吊销；审计无防篡改 | 30 | 有壳无实 |
| 12 | 规模化 | `Append` 为去重把全表读进内存（`store.go:96`）；`teamEvents` 每次全量；无分页；无保留期 | 20 | 会先崩 |
| 13 | 存储保真 | Postgres 只存 18 列（`postgres.go:36`），丢掉 `Identity/AggregateOnly/ListCostUSD/Requests/WebSearch/Retained/Route` 等 | 25 | ❌ 静默错账 |
| 14 | 展示 | 桌面控制台团队页是硬编码演示数据（`console.js:11` 的 `D`），`live.js` 只回填个人快照 | 10 | 假界面 |

---

## 2. 三个结构性缺陷（先说这个，否则后面全是补丁）

### 2.1 归因主体错位：设备 ≠ 人

```
事件 → DeviceID → devices.json → teamID
                      ↑
        User(member/email/role) 完全不在链路上
```

后果是连锁的：

- `member` 作用域的预算匹配 `DeviceID` 或 `SessionID`（`analytics.go:238`），**永远匹配不到人**；
- 一个人两台机器算两个"人"，一台共享机器把两个人合成一个；
- 席位按 `Users` 计、成本按 `Devices` 计，两个账本对不上；
- 设备改团队后，**历史事件跟着改团队**——上个月的账单会变。

> 财务视角的致命点：**已经关账的月份可以被追溯篡改**。

### 2.2 钱在客户端算

`meterd` 不引入 `pricing`。客户端送来什么 `CostUSD` 就记什么。三个问题：

- CLI 版本不同 → 价目表不同 → 同一笔调用不同价；
- 客户端可篡改（哪怕不是恶意，本地 `price set` 也会污染团队账）；
- 价目表更新后无法回溯重算。

### 2.3 治理只声明不执行

| 声明 | 实际 |
|---|---|
| "预算 100% 时阻断新会话"（默认规则 `budget-guard`） | 服务端无评估；客户端 `policy.Evaluate` 不实现该规则；`guardCheck` 只看本地预算 |
| "策略由服务端签名下发" | 策略是硬编码常量，没有写接口，版本恒为 1 |
| "席位/角色" | `finance` 角色无任何权限差异；token 永不过期、无法吊销 |

---

## 3. 目标架构：一个账本 + 三条链路

```
            ┌──────────────────────────── meterd ────────────────────────────┐
  设备        │                                                                │
 ┌──────┐     │  ┌──────────┐   ┌──────────┐   ┌──────────┐   ┌───────────┐  │
 │meter │─────┼─▶│ 接入     │──▶│ 账本     │──▶│ 治理     │──▶│ 对账      │  │
 │ CLI  │◀────┼──│ enroll   │   │ ledger   │   │ policy   │   │ close     │  │
 └──────┘     │  │ 增量/压缩 │   │ 服务端计价│   │ 预算/告警 │   │ 账单/差异 │  │
   │          │  └──────────┘   └──────────┘   └──────────┘   └───────────┘  │
   │          │        ▲              ▲              │               │       │
   │          │        │              │              ▼               ▼       │
   │          │   guard pack      findings 摘要   控制台 / 导出    财务视图   │
   └── guard ─┘   (预算+策略)     (团队优化)
```

**核心原则：服务端只记账和决策，执行必须下发到客户端。** 因为钱是在客户端花掉的，服务端事后阻断没有意义——它必须把"你还能花多少"提前送下去。

---

### 3.1 账本（P0，一切的地基）

**事件落库时补齐四个字段**，之后任何查询都不再"推导"归属：

| 字段 | 来源 | 为什么 |
|---|---|---|
| `team_id` | token 解析 | 关账后设备改团队不影响历史 |
| `member_id` | 设备绑定关系（生效期） | 人的口径 |
| `device_id` | enroll 时签发 | 机器口径 |
| `price_version` | 服务端价目表版本 | 可回溯重算 |

**设备绑定用生效期，不用可变字段：**

```sql
create table device_bindings (
  device_id  text not null,
  member_id  text not null,
  team_id    text not null,
  from_ts    timestamptz not null,
  to_ts      timestamptz,               -- null = 当前
  primary key (device_id, from_ts)
);
```

改绑 = 关闭旧行、开新行。**历史事件的 `member_id` 不变。**

**服务端计价**：`meterd` 启动 `pricing.Init`，ingest 时用 token 重算：

```go
// 客户端送来的是 clientCostUSD，仅用于对账差异，不进入账本
cost, ok := pricing.CostEx(e.Model, e.Input, e.Output, e.CacheRead, e.CacheWrite, pricing.Opts{...})
```

同时保留客户端原值 → `reconcile` 能报"客户端与服务端差 $X"。

**存储保真**：Postgres 用「热字段列 + 全量 jsonb」双写，长尾字段不再丢：

```sql
alter table meter_events add column if not exists team_id  text not null default '';
alter table meter_events add column if not exists member_id text not null default '';
alter table meter_events add column if not exists price_version int not null default 0;
alter table meter_events add column if not exists raw jsonb;          -- 完整 Event
alter table meter_events add column if not exists client_cost_usd double precision default 0;
create index if not exists meter_events_team_time on meter_events (team_id, time);
create index if not exists meter_events_team_member_time on meter_events (team_id, member_id, time);
```

> 这一条不修，Postgres 模式下 `AggregateOnly` 丢失 → **网关花费重复计入**，团队总额直接错。

---

### 3.2 采集链路（P0）

**enroll 取代共享 token：**

```
管理员: POST /api/v1/enroll-codes        → {code, expiresIn: 24h, maxUses: 50}
成员:   meter link --code ABC123         → {deviceId, deviceToken, memberId, teamId}
        deviceToken 作用域 = ingest + read:self，90 天有效，可吊销
```

**增量同步**（现在是每轮全量重传，`cmd_team.go:105`）：

- 客户端记 `lastSyncedAt`，只发 `Time > lastSyncedAt - 5min` 的事件；
- 请求体 gzip，服务端 `Content-Encoding` 解压；
- 去重靠主键 `(team_id, id)` 的 `on conflict do nothing`，**不再把全表读进内存**（`store.go:96` 的 O(n²) 是当前最可能先炸的地方）。

---

### 3.3 治理链路（P0/P1）

**策略 = 有版本、有生效期、可回滚的签名文档：**

```go
type PolicyDoc struct {
    TeamID     string    // 绑定团队，防跨团队重放
    Version    int       // 单调递增，客户端拒绝降级
    NotBefore  time.Time
    NotAfter   time.Time
    KeyID      string    // 支持轮换
    Rules      []Rule
    Budgets    []BudgetSnapshot
}
```

客户端校验四件事：**签名 → 团队匹配 → 版本不回退 → 未过期**。当前只做了签名和 TOFU 公钥（`cmd_team.go:434`），其余三项都是空的。

**预算必须下发成 guard pack**，这是"阻断"能生效的唯一路径：

```json
{
  "memberId": "u_8f3a",
  "period": "day",
  "limitUsd": 80,
  "spentUsd": 61.2,
  "hardBlock": true,
  "policyVersion": 7,
  "expiresAt": "2026-12-04T00:00:00Z"
}
```

`guard check` 的逻辑变成：`本地今日花费 + pack.spentUsd`（多机场景）`≥ pack.limitUsd` → block。断网也能用，因为 pack 是最后一次同步的快照。

**预算层级**（现在只有扁平的 global/project/tool/member）：

```
组织 ─┬─ 团队（总盘）
      ├─ 项目（成本中心）
      ├─ 成员（日/月限额）
      └─ 模型/工具（品类上限）
```

规则：成员超限只挡该成员；项目超限挡该项目下所有成员；团队总盘超限只告警不挡（否则一个人拖垮全组）。**父级超限可以压子级，反之不行。**

**告警**（P1，零代码 → 必须有）：

```go
type AlertRule struct {
    Scope   string  // team | project | member
    Target  string
    Metric  string  // budget_pct | daily_cost | spike_ratio | unpriced_pct | silent_days
    Op      string  // gte | lte
    Value   float64
    Window  string  // 1h | 1d | 7d
    Channel string  // webhook | slack | email | console
    Cooldown string
}
```

- 评估器 5 分钟一轮，按 `(rule, subject, period)` 去重，冷却期内不重复发；
- 内置 5 条默认规则：预算 80%/100%、成员 7 日均值 ×2、新项目单日 >$200、未计价占比 >10%、设备 7 天失联。

**团队级优化（最大差异点，P1）：**

个人层已经有 26 个检测器，团队层不该重写，而是**聚合**：

- 客户端 `sync` 时附带一份 **findings 摘要**（`id / impact / saveUsd / evidence 计数`，**不上传文件内容、不上传代码**）；
- 服务端汇总成团队视图：`"12/30 人启用了未使用的 MCP server，预计 $1,240/月"`，按团队影响排序；
- 管理员可一键把某条建议转成**推荐配置**，随 policy 下发（`CLAUDE.md` 规则块 / `.mcp.json` 收窄），客户端 `optimize --apply` 时以团队推荐为默认。

> 这是 codeburn 结构上做不到的事——它是单机工具。团队层存在的唯一理由就是"一个人省 $20 不够看，三十个人省 $600 才值得开会"。

---

### 3.4 对账链路（P1）

**关账（monthly close）**：每月 1 日把上月账本冻结成快照，之后任何重算产生的是 `revision`，不是就地改：

```sql
create table period_closes (
  team_id text, period text,           -- 2026-11
  frozen jsonb,                         -- 完整汇总
  hash text,                            -- 内容哈希，供外部核对
  closed_at timestamptz,
  closed_by text,
  primary key (team_id, period)
);
```

**账单对账**：`invoices(provider, period, amount, currency, source)`，支持 CSV 导入和 API 拉取。`reconcile` 输出：

| 项 | 账本 | 账单 | 差异 |
|---|---|---|---|
| Anthropic | $4,120 | $4,398 | +$278 (6.7%) |
| GitHub Copilot | $240 | $240 | 0 |

差异 >5% 触发告警，并按模型下钻定位。**这是财务真正会用的功能**，比任何漂亮图表都值钱。

**删掉编造的账单历史**（`server.go:788`）——财务界面上的假数据比没有数据危险得多。

---

### 3.5 权限与审计（P0/P1）

**角色要真的生效**（现在 `finance` 只是个字符串）：

| 角色 | 权限 |
|---|---|
| admin | 全部 |
| finance | 账单、对账、报表只读；**看不到会话明细** |
| member | 只看自己的行（服务端按 `member_id` 过滤，不是前端隐藏） |
| owner(项目) | 该项目预算与明细 |

**token 生命周期**：`tokenId / memberId / scopes / expiresAt / revokedAt`，管理端可列出、吊销。SSO 签发的 token 现在永不过期（`sso.go:186`），必须加 `expiresAt`。

**审计防篡改**：`audit.jsonl` 加哈希链（`prevHash`），管理端提供 `meter audit verify` 校验断点。合规团队会问这一条。

**顺手修的安全问题**：`serverHTML` 从 URL query 读 token（`server.go:1097`）——token 会进浏览器历史和 Referer。改成一次性 code 换 cookie。

---

### 3.6 规模化（P1）

| 问题 | 现在 | 改法 |
|---|---|---|
| 去重 | 全表读进内存 | 主键冲突忽略 |
| 查询 | `teamEvents` 每次全量 | 按 `(team_id, from, to)` 走索引 |
| 分页 | 无 | `limit/cursor` |
| 保留期 | 无（`Prune` 从没被服务端调用） | 按套餐：starter 90d / team 13mo / business 36mo |
| 单机部署 | JSONL，O(n²) | 加 SQLite（`modernc.org/sqlite`，纯 Go 无 cgo）作为单机默认 |
| 测试 | `internal/server` **0 个测试文件** | 至少覆盖 auth/ingest/SCIM/budget 四条路径 |

---

## 4. 分期实施

### P0（不做就没法给客户看）— 约 4 个迭代

| # | 事项 | 验收标准 |
|---|---|---|
| P0-1 | 身份与归因：enroll code、device_bindings 生效期、事件落 `team_id/member_id` | 一个人两台机器 → 一个成员一行；设备改绑后上月报表不变 |
| P0-2 | 服务端计价 + 存储保真（热列 + raw jsonb） | Postgres 与 JSONL 两种模式同一批事件总额一致（误差 0） |
| P0-3 | 预算下发 guard pack，`guard check` 真阻断 | 断网状态下超日限额的会话被拦住 |
| P0-4 | 策略可写、版本化、生效期、回滚保护 | 改策略 → 客户端 5 分钟内生效；喂旧版本被拒 |
| P0-5 | 删假账单 + 真实席位/用量对账 | `billing` 只输出可验证的数据 |

### P1（能卖钱）— 约 4 个迭代

| # | 事项 | 验收标准 |
|---|---|---|
| P1-1 | 告警引擎 + webhook/Slack/邮件 | 预算 80% 5 分钟内到达 Slack，冷却期内不重复 |
| P1-2 | 团队级 optimize 聚合 | 30 台设备的 findings 汇总成一张按影响排序的表 |
| P1-3 | 关账 + 账单导入 + 差异报告 | 差异 >5% 自动告警，可下钻到模型 |
| P1-4 | RBAC 真实生效 + token 生命周期 | `finance` 拉不到会话明细；吊销后 1 次请求内 401 |
| P1-5 | 增量同步 + gzip + 索引 + 分页 | 10 万事件下 `summary` P95 < 200ms |

### P2（拉开差距）

- 成本中心 / 分摊规则（共享基础设施按人头或按调用摊）
- 预算结转与季度池
- 团队级 yield（合并 PR / revert 率 / 人均产出成本）
- 多币种（复用个人层 `internal/currency`）
- 控制台团队页接真实数据（**需要你确认，会动 `desktop/frontend/dist`**）
- 审计哈希链 + `audit verify`
- SSO 组映射到角色（`groups` claim → role）

---

## 5. 我会怎么排顺序（如果只做三件事）

1. **P0-1 归因**——不做这个，后面每个功能都要返工；
2. **P0-2 服务端计价 + 存储保真**——不做这个，账是错的，治理无从谈起；
3. **P0-3 guard pack**——不做这个，"治理"就只是报表，客户会问"然后呢"。

这三件做完，产品从"演示"变成"可信"。P1 的告警和团队优化做完，从"可信"变成"值得付费"。

---

## 6. 明确不做（避免过度建设）

- **不做** agent 端的实时流式上报（成本收益比差，5 分钟批量足够）；
- **不做** 自建 IdP（OIDC 接现成的就好，Keycloak/Okta/Entra）；
- **不做** 每家的 API 账单自动拉取全量（先做 CSV 导入 + 2–3 家主流 API）；
- **不做** 实时协作编辑策略（版本化文档 + 发布即可）。

---

## 7. 与个人层的关系

个人层的 26 个检测器、五档 costBasis、14 个额度读取器**原样复用**，团队层只做三件个人层做不到的事：

1. **跨人聚合**（谁的哪类浪费最贵）；
2. **跨机归因**（一个人多台设备、多账号）；
3. **组织级执行**（预算下压、策略下发、关账冻结）。

> 个人层错了，团队层全错；个人层对了，团队层才有意义。这也是先对齐 codeburn 的原因。
