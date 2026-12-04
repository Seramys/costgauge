package cli

import (
	"fmt"
	"os"

	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/currency"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/provider"
)

// configLoadCurrency 只读配置里的币种代码，读失败就按 USD。
// 启动路径不能因为配置文件损坏而失败。
func configLoadCurrency() string {
	cfg, err := config.Load()
	if err != nil {
		return "USD"
	}
	return cfg.Currency
}

func Run(args []string) int {
	pricing.Init(config.Dir())
	currency.Init(configLoadCurrency())
	if len(args) == 0 {
		return cmdDash(nil)
	}
	cmd := args[0]
	rest := args[1:]
	switch cmd {
	case "help", "-h", "--help":
		printHelp()
		return 0
	case "version", "-v", "--version":
		fmt.Println("meter " + Version)
		return 0
	case "scan", "sync-local":
		return cmdScan(rest)
	case "dash", "dashboard":
		return cmdDash(rest)
	case "today":
		return cmdPeriod(rest, "today")
	case "week":
		return cmdPeriod(rest, "week")
	case "month":
		return cmdPeriod(rest, "month")
	case "report":
		return cmdReport(rest)
	case "sessions":
		return cmdSessions(rest)
	case "context":
		return cmdContext(rest)
	case "models":
		return cmdModels(rest)
	case "projects":
		return cmdProjects(rest)
	case "tools":
		return cmdTools(rest)
	case "spend":
		return cmdSpend(rest)
	case "compare":
		return cmdCompare(rest)
	case "compare-periods":
		return cmdComparePeriods(rest)
	case "optimize", "opt":
		return cmdOptimize(rest)
	case "act":
		return cmdAct(rest)
	case "yield":
		return cmdYield(rest)
	case "stats":
		return cmdStats(rest)
	case "quota":
		return cmdQuota(rest)
	case "plan":
		return cmdPlan(rest)
	case "overview":
		return cmdOverview(rest)
	case "model-alias":
		return cmdModelAlias(rest)
	case "price-discount":
		return cmdPriceDiscount(rest)
	case "identity":
		return cmdIdentity(rest)
	case "identity-label":
		return cmdIdentityLabel(rest)
	case "price-override":
		return cmdPriceOverride(rest)
	case "model-flat-rate":
		return cmdModelFlatRate(rest)
	case "model-savings":
		return cmdModelSavings(rest)
	case "proxy-path":
		return cmdProxyPath(rest)
	case "gateway-totals":
		return cmdGatewayTotals(rest)
	case "export":
		return cmdExport(rest)
	case "currency":
		return cmdCurrency(rest)
	case "audit":
		return cmdAudit(rest)
	case "doctor":
		return cmdDoctor(rest)
	case "config":
		return cmdConfig(rest)
	case "budget":
		return cmdBudget(rest)
	case "link":
		return cmdLink(rest)
	case "unlink":
		return cmdUnlink(rest)
	case "sync":
		return cmdSync(rest)
	case "status":
		return cmdStatus(rest)
	case "whoami":
		return cmdWhoami(rest)
	case "devices":
		return cmdDevices(rest)
	case "policy":
		return cmdPolicy(rest)
	case "team":
		return cmdTeam(rest)
	case "guard":
		return cmdGuard(rest)
	case "mcp":
		return cmdMCP(rest)
	case "web":
		return cmdWeb(rest)
	case "app":
		return cmdApp(rest)
	case "providers":
		return cmdProviders(rest)
	case "import":
		return cmdImport(rest)
	case "price":
		return cmdPrice(rest)
	case "demo":
		return cmdDemo(rest)
	default:
		fmt.Fprintf(os.Stderr, "未知命令 %q。运行 `meter help` 查看全部命令。\n", cmd)
		return 2
	}
}

func printHelp() {
	fmt.Printf(`Meter · AI 成本治理 CLI

用法:
  meter                         打开控制台（可交互）
  meter <命令> [参数]

个人用量:
  today | week | month          快速看某个周期
  report [--period month] [--from 2026-11-01] [--to ...] [--format table|json|csv]
  overview [--period month]     可粘贴的月报
  sessions [--top 10] [--project X] [--json]
  context <session>             看一条会话的上下文构成
  models | projects | tools [--json]
  spend [--by project|model|tool|category]
  compare <a> <b>               比较两个模型或两个周期
  context <session>             看一条会话的 token 构成

优化:
  optimize [--apply]            配置扫描 + 健康分 + 可执行修复
  act list|show|undo|report     优化事务日志、漂移校验撤销、实测复核
  yield [--period 30d]          成本 vs git 产出（提交 / revert）
  stats [--period 30d]          one-shot 率、重试与分类分布
  quota [--json]                实时额度窗口（6 provider）
  plan [show|set|reset|presets] 订阅计划与超额
  export --format csv|json      导出原始事件
  audit                         每个数字的来源
  scan [--full=false]           扫描本地 Agent 数据
  import cursor <file>          导入 Cursor 用量导出
  import copilot --org X --token Y
  price list|set|update         价格表
  price-override <m> --input ...  精确价目（USD/1M token）
  model-alias <from> <to>       模型别名（代理改写模型名时用）
  model-flat-rate <sku>         订阅制 SKU（$0 即正确，不再提示缺价）
  model-savings <local> <base>  本地模型按付费基线算节省额
  proxy-path <dir>              订阅代理项目（成本记为订阅已覆盖）
  price-discount set|list       企业合同折扣
  identity [list|label]         多账号身份（--identity 筛选）
  gateway-totals include|exclude  网关花费是否计入总额
  providers [--json]            查看 %d 个数据源与路径

团队:
  link --server URL --token T   绑定工作区
  unlink
  sync [--once]                 上报到团队服务端
  status                        连接与采集状态
  whoami
  devices                       多机列表
  budget list|add|check
  policy pull|list              拉取签名策略
  guard install|status|uninstall  PreToolUse 护栏（软/硬上限·循环·重试）
  guard allow|checkpoint|statusline  单会话放行 / 收尾提示 / 状态栏
  web [--port 8787]             本地 Web 控制台
  app [--port 8787]             桌面窗口（Edge/Chrome 应用模式）

工具:
  config get|set|list
  doctor                        自检
  demo                          写入演示数据
  mcp                           以 MCP stdio server 运行

退出码:
  0 正常 · 1 超预算/策略拒绝 · 2 参数错误 · 3 网络失败 · 4 权限不足
`, len(provider.All()))
}
