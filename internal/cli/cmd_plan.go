package cli

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/plan"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/util"
)

func cmdPlan(args []string) int {
	if len(args) == 0 {
		return planShow(false)
	}
	switch args[0] {
	case "list", "show", "status":
		jsonOut := len(args) > 1 && args[1] == "--json"
		return planShow(jsonOut)
	case "presets":
		rows := [][]string{}
		for _, p := range plan.Presets {
			credits := "—"
			if p.Credits > 0 {
				credits = fmt.Sprintf("%.0f", p.Credits)
			}
			rows = append(rows, []string{p.ID, p.Name, p.Provider, util.Money(p.MonthlyUSD), credits})
		}
		fmt.Println("订阅预设 · meter plan set <id> 使用")
		fmt.Println()
		render.Table(os.Stdout, []render.Column{{Name: "ID"}, {Name: "名称"}, {Name: "Provider"}, {Name: "月费", Align: 1}, {Name: "积分", Align: 1}}, rows)
		return 0
	case "set":
		return planSet(args[1:])
	case "reset", "remove", "unset":
		return planReset(args[1:])
	default:
		fmt.Fprintln(os.Stderr, "用法: meter plan [show] | plan set <preset|custom|none> [--monthly-usd N] [--provider P] [--credits N] [--reset-day D] | plan reset [--provider P] | plan presets")
		return 2
	}
}

func planSet(args []string) int {
	fs := flag.NewFlagSet("plan set", flag.ContinueOnError)
	monthly := fs.Float64("monthly-usd", 0, "月费（美元）")
	provider := fs.String("provider", "", "claude|codex|cursor|copilot|antigravity|grok|all")
	credits := fs.Float64("credits", 0, "额度（积分/次数），0 表示不限")
	unit := fs.String("credit-unit", "credits", "credits|requests")
	resetDay := fs.Int("reset-day", 1, "计费周期起始日 1–28")
	note := fs.String("note", "", "备注")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	id := ""
	if fs.NArg() > 0 {
		id = strings.ToLower(strings.TrimSpace(fs.Arg(0)))
	}
	if id == "" {
		fmt.Fprintln(os.Stderr, "用法: meter plan set <preset|custom|none> [--monthly-usd N] [--provider P]")
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	if id == "none" {
		cfg.Plans = nil
		if err := cfg.Save(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println("已关闭订阅计划视图。")
		return 0
	}

	var p config.Plan
	if preset, ok := plan.LookupPreset(id); ok {
		p = config.Plan{
			Provider:   preset.Provider,
			Name:       preset.Name,
			MonthlyUSD: preset.MonthlyUSD,
			Credits:    preset.Credits,
		}
		if preset.Credits > 0 {
			p.CreditUnit = "credits"
		}
	} else if id == "custom" {
		if *monthly <= 0 {
			fmt.Fprintln(os.Stderr, "自定义计划需要 --monthly-usd")
			return 2
		}
		if *provider == "" || !plan.IsProvider(*provider) {
			fmt.Fprintf(os.Stderr, "自定义计划需要 --provider（%s）\n", strings.Join(plan.Providers, "|"))
			return 2
		}
		p = config.Plan{
			Provider:   strings.ToLower(*provider),
			Name:       "Custom",
			MonthlyUSD: *monthly,
			Credits:    *credits,
			CreditUnit: *unit,
		}
	} else {
		fmt.Fprintf(os.Stderr, "未知计划 %q。运行 `meter plan presets` 查看预设，或 plan set custom --monthly-usd N --provider P\n", id)
		return 2
	}
	// 显式参数覆盖预设。
	if *monthly > 0 {
		p.MonthlyUSD = *monthly
	}
	if *credits > 0 {
		p.Credits = *credits
		p.CreditUnit = *unit
	}
	if *provider != "" {
		if !plan.IsProvider(*provider) {
			fmt.Fprintf(os.Stderr, "provider 必须是 %s\n", strings.Join(plan.Providers, "|"))
			return 2
		}
		p.Provider = strings.ToLower(*provider)
	}
	p.ResetDay = plan.ClampResetDay(*resetDay)
	p.SetAt = time.Now().Format(time.RFC3339)
	p.Note = *note

	// 同一 provider 只保留一个计划（后设置的替换）。
	replaced := false
	for i := range cfg.Plans {
		if strings.EqualFold(cfg.Plans[i].Provider, p.Provider) {
			cfg.Plans[i] = p
			replaced = true
			break
		}
	}
	if !replaced {
		cfg.Plans = append(cfg.Plans, p)
	}
	if err := cfg.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("已设置订阅：%s（%s）· %s/月 · 周期从每月 %d 日起算\n", p.Name, p.Provider, util.Money(p.MonthlyUSD), p.ResetDay)
	return 0
}

func planReset(args []string) int {
	fs := flag.NewFlagSet("plan reset", flag.ContinueOnError)
	provider := fs.String("provider", "", "只移除某个 provider 的计划")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if *provider == "" {
		cfg.Plans = nil
		if err := cfg.Save(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Println("已移除全部订阅计划。")
		return 0
	}
	kept := cfg.Plans[:0]
	removed := 0
	for _, p := range cfg.Plans {
		if strings.EqualFold(p.Provider, *provider) {
			removed++
			continue
		}
		kept = append(kept, p)
	}
	cfg.Plans = kept
	if err := cfg.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if removed == 0 {
		fmt.Printf("没有找到 %s 的订阅计划\n", *provider)
	} else {
		fmt.Printf("已移除 %s 的订阅计划\n", *provider)
	}
	return 0
}

func planShow(jsonOut bool) int {
	cfg, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	now := time.Now()
	usages := plan.ComputeAll(cfg.Plans, events, now)
	if jsonOut {
		printJSON(map[string]any{
			"plans":  usages,
			"active": len(usages),
			"today":  now.Format("2006-01-02"),
		})
		return 0
	}
	if len(usages) == 0 {
		fmt.Println("还没有配置订阅计划。")
		fmt.Println()
		fmt.Println("  meter plan set claude-max          # Claude Max 20x，$200/月")
		fmt.Println("  meter plan set copilot-pro         # Copilot Pro，1500 积分")
		fmt.Println("  meter plan set custom --monthly-usd 200 --provider codex")
		fmt.Println("  meter plan presets                 # 查看全部预设")
		return 0
	}

	totalSpent, totalBudget, totalNet := 0.0, 0.0, 0.0
	rows := [][]string{}
	for _, u := range usages {
		totalSpent += u.SpentAPIUSD
		totalBudget += u.BudgetUSD
		totalNet += u.NetValueUSD
		bar := fmt.Sprintf("%.0f%%", u.PercentUsed)
		if u.Status == plan.StatusOver {
			bar += " 超额"
		}
		rows = append(rows, []string{
			u.Plan.Name,
			u.Plan.Provider,
			util.Money(u.BudgetUSD),
			util.Money(u.SpentAPIUSD),
			bar,
			util.Money(u.ProjectedMonthUSD),
			fmt.Sprintf("%d 天", u.DaysUntilReset),
			valueMark(u.NetValueUSD),
		})
	}
	fmt.Printf("订阅计划 · %s · %d 个 · 月费合计 %s · API 等价 %s\n\n",
		now.Format("2006-01"), len(usages), util.Money(totalBudget), util.Money(totalSpent))
	render.Table(os.Stdout, []render.Column{
		{Name: "计划"}, {Name: "Provider"}, {Name: "月费", Align: 1}, {Name: "API 等价", Align: 1},
		{Name: "用掉", Align: 1}, {Name: "预计月底", Align: 1}, {Name: "距重置", Align: 1}, {Name: "订阅价值", Align: 1},
	}, rows)

	fmt.Printf("\n订阅净收益 %s（API 等价 − 月费；正数 = 这个月订阅划算）\n", util.Money(totalNet))

	// 口径构成：让「这个数字是怎么来的」一眼可查。
	fmt.Println("\n口径构成")
	basisRows := [][]string{}
	for _, u := range usages {
		basisRows = append(basisRows, []string{
			u.Plan.Name,
			fmt.Sprintf("%d", u.Calls),
			util.Money(u.CalculatedUSD),
			util.Money(u.EstimatedUSD),
			util.Money(u.IncludedUSD),
			fmt.Sprintf("%d", u.UnpricedCalls),
		})
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "计划"}, {Name: "调用", Align: 1}, {Name: "实算", Align: 1},
		{Name: "估算", Align: 1}, {Name: "订阅覆盖", Align: 1}, {Name: "无价", Align: 1},
	}, basisRows)

	for _, u := range usages {
		if u.BudgetCredits > 0 {
			fmt.Printf("\n%s 积分：%.0f / %.0f（%.0f%%）\n", u.Plan.Name, u.SpentCredits, u.BudgetCredits, u.PercentUsed)
		}
		if u.Status == plan.StatusOver {
			fmt.Printf("\n⚠ %s 已超额 %s：API 等价成本超过订阅月费，继续用等于按量付费。\n",
				u.Plan.Name, util.Money(u.SpentAPIUSD-u.BudgetUSD))
		} else if u.Status == plan.StatusNear {
			fmt.Printf("\n· %s 已用 %.0f%%，接近额度上限。\n", u.Plan.Name, u.PercentUsed)
		}
	}
	return 0
}

func valueMark(net float64) string {
	if net >= 0 {
		return "+" + util.Money(net)
	}
	return "-" + util.Money(-net)
}

// planOverageRows 供 report/overview 复用：返回超额行文本（无超额返回 nil）。
func planOverageRows(cfg *config.Config, events []model.Event, now time.Time) []string {
	out := []string{}
	for _, u := range plan.ComputeAll(cfg.Plans, events, now) {
		if u.Status != plan.StatusOver {
			continue
		}
		out = append(out, fmt.Sprintf("%s 超额 %s（API 等价 %s / 月费 %s）",
			u.Plan.Name, util.Money(u.SpentAPIUSD-u.BudgetUSD), util.Money(u.SpentAPIUSD), util.Money(u.BudgetUSD)))
	}
	sort.Strings(out)
	return out
}
