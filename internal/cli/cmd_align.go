package cli

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/util"
)

// cmdOverview 输出可粘贴的纯文本月报。
func cmdOverview(args []string) int {
	fs := flag.NewFlagSet("overview", flag.ContinueOnError)
	period := fs.String("period", "month", "today|week|month|30d|6m|life")
	fromS := fs.String("from", "", "开始日期 2006-01-02")
	toS := fs.String("to", "", "结束日期 2006-01-02")
	var f filterSpec
	addFilterFlags(fs, &f)
	addIdentityFlag(fs, &f)
	format := fs.String("format", "", "json 或留空")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var from, to time.Time
	label := *period
	if *fromS != "" {
		from, _ = time.ParseInLocation("2006-01-02", *fromS, time.Local)
		to = time.Now()
		if *toS != "" {
			to, _ = time.ParseInLocation("2006-01-02", *toS, time.Local)
			to = to.Add(24*time.Hour - time.Second)
		}
		label = *fromS + " → " + to.Format("2006-01-02")
	} else {
		from, to, label = analytics.RangeFor(*period, time.Now())
	}
	ev := f.apply(FilterEvents(events, from, to))

	if strings.EqualFold(*format, "json") {
		byTool := model.GroupBy(ev, func(e model.Event) string { return e.Tool })
		byModel := model.GroupBy(ev, func(e model.Event) string { return e.Model })
		byProject := model.GroupBy(ev, func(e model.Event) string { return e.Project })
		printJSON(map[string]any{
			"period":     label,
			"from":       from,
			"to":         to,
			"summary":    analytics.Summarize(ev),
			"byTool":     byTool,
			"byModel":    byModel,
			"byProject":  byProject,
			"topDays":    TopDays(ev, 5),
			"activity":   Activities(ev),
			"tools":      toolCallsJSON(ev),
			"perDay":     analytics.ByDay(ev, from, to),
			"identities": identityRowsFor(ev),
		})
		return 0
	}
	sum := analytics.Summarize(ev)

	fmt.Printf("Meter  %s\n\n", label)
	fmt.Println("Totals")
	fmt.Printf("  Cost       %s\n", util.Money(sum.Cost))
	fmt.Printf("  Tokens     %s   in %s / out %s / cache-r %s\n",
		util.Tokens(sum.Input+sum.Output+sum.CacheRead),
		util.Tokens(sum.Input), util.Tokens(sum.Output), util.Tokens(sum.CacheRead))
	fmt.Printf("  Calls      %d   sessions %d\n", sum.Calls, sum.Sessions)
	fmt.Printf("  Cache hit  %.1f%%\n", sum.CacheHit)
	if sum.ListCost > sum.Cost+0.0001 {
		fmt.Printf("  List       %s  (subscription-equivalent, before discounts)\n", util.Money(sum.ListCost))
	}
	if sum.IncludedCost > 0 {
		fmt.Printf("  Included   %s  covered by subscription\n", util.Money(sum.IncludedCost))
	}
	if sum.EstimatedCost > 0 {
		fmt.Printf("  Estimated  %s  (%.0f%% of total, from heuristic sources)\n",
			util.Money(sum.EstimatedCost), sum.EstimatedCost/sum.Cost*100)
	}
	if sum.Unpriced > 0 {
		fmt.Printf("  Unpriced   %d calls counted as $0\n", sum.Unpriced)
	}
	for _, line := range planOverageRows(cfg, ev, time.Now()) {
		fmt.Printf("  Overage    %s\n", line)
	}

	byTool := model.GroupBy(ev, func(e model.Event) string { return e.Tool })
	printOverviewTable("By tool", byTool, 10)
	byModel := model.GroupBy(ev, func(e model.Event) string { return e.Model })
	printOverviewTable("Top models", byModel, 6)
	byProject := model.GroupBy(ev, func(e model.Event) string { return e.Project })
	printOverviewTable("Top projects", byProject, 6)
	if rows := identityRowsFor(ev); len(rows) > 0 {
		fmt.Println("\nBy identity")
		data := [][]string{}
		for _, r := range rows {
			data = append(data, []string{r.Label, r.Hash, util.Money(r.CostUSD), fmt.Sprint(r.Sessions)})
		}
		render.Table(os.Stdout, []render.Column{{Name: "Identity"}, {Name: "Hash"}, {Name: "Cost", Align: 1}, {Name: "Sessions", Align: 1}}, data)
	}

	// 与 codeburn overview 对齐的三块：最高值日、按活动、工具使用。
	printTopDays("Highest-value days", TopDays(ev, 5), 5)
	printActivityTable("By activity", Activities(ev), 8)

	tools, mcp, shell := ToolCalls(ev)
	printToolTable("Tools", tools, 8)
	printToolTable("MCP servers", mcp, 6)
	printToolTable("Shell commands", shell, 8)

	days := analytics.ByDay(ev, from, to)
	if len(days) > 0 {
		fmt.Println("\nPer day")
		rows := [][]string{}
		for _, d := range days {
			rows = append(rows, []string{d.Date.Format("01/02"), util.Money(d.Cost), fmt.Sprint(d.Calls), util.Tokens(d.Tokens)})
		}
		render.Table(os.Stdout, []render.Column{{Name: "Date"}, {Name: "Cost", Align: 1}, {Name: "Calls", Align: 1}, {Name: "Tokens", Align: 1}}, rows)
	}
	return 0
}

func printOverviewTable(title string, rows []model.Row, limit int) {
	if len(rows) == 0 {
		return
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].CostUSD > rows[j].CostUSD })
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	fmt.Println("\n" + title)
	data := [][]string{}
	for _, r := range rows {
		data = append(data, []string{r.Name, util.Money(r.CostUSD), fmt.Sprintf("%.0f%%", r.Share), util.Tokens(r.Input + r.Output + r.CacheRead)})
	}
	render.Table(os.Stdout, []render.Column{{Name: "Name"}, {Name: "Cost", Align: 1}, {Name: "Share", Align: 1}, {Name: "Tokens", Align: 1}}, data)
}

func filterTool(ev []model.Event, tool string) []model.Event {
	out := []model.Event{}
	for _, e := range ev {
		if strings.EqualFold(e.Tool, tool) {
			out = append(out, e)
		}
	}
	return out
}

func filterProject(ev []model.Event, match string, exclude bool) []model.Event {
	out := []model.Event{}
	m := strings.ToLower(match)
	for _, e := range ev {
		hit := strings.Contains(strings.ToLower(e.Project), m)
		if exclude {
			hit = !hit
		}
		if hit {
			out = append(out, e)
		}
	}
	return out
}

// cmdModelAlias 管理模型别名（代理改写模型名时用）。
func cmdModelAlias(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if cfg.Aliases == nil {
		cfg.Aliases = map[string]string{}
	}
	if len(args) == 0 || args[0] == "list" || args[0] == "--list" {
		if len(cfg.Aliases) == 0 {
			fmt.Println("没有配置别名。用法: meter model-alias <原名> <目标模型>")
			return 0
		}
		rows := [][]string{}
		for k, v := range cfg.Aliases {
			rows = append(rows, []string{k, v})
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
		render.Table(os.Stdout, []render.Column{{Name: "原名"}, {Name: "目标"}}, rows)
		return 0
	}
	if args[0] == "remove" || args[0] == "--remove" {
		if len(args) < 2 {
			return 2
		}
		delete(cfg.Aliases, strings.ToLower(strings.TrimSpace(args[1])))
	} else {
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "用法: meter model-alias <原名> <目标模型>")
			return 2
		}
		cfg.Aliases[strings.ToLower(strings.TrimSpace(args[0]))] = args[1]
	}
	if err := cfg.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	pricing.SetAliases(cfg.Aliases)
	fmt.Println("已更新模型别名")
	return 0
}

// cmdPriceDiscount 管理企业合同折扣。
func cmdPriceDiscount(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if cfg.Discounts == nil {
		cfg.Discounts = map[string]float64{}
	}
	if len(args) == 0 || args[0] == "list" {
		if len(cfg.Discounts) == 0 {
			fmt.Println("没有配置折扣。用法: meter price-discount set <scope> <percent>")
			return 0
		}
		rows := [][]string{}
		for k, v := range cfg.Discounts {
			rows = append(rows, []string{k, fmt.Sprintf("%.1f%%", v)})
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
		render.Table(os.Stdout, []render.Column{{Name: "范围"}, {Name: "折扣", Align: 1}}, rows)
		return 0
	}
	switch args[0] {
	case "set":
		if len(args) < 3 {
			fmt.Fprintln(os.Stderr, "用法: meter price-discount set <model|provider> <percent>")
			return 2
		}
		var pct float64
		fmt.Sscanf(args[2], "%f", &pct)
		if pct < 0 || pct >= 100 {
			fmt.Fprintln(os.Stderr, "折扣百分比应在 0~100 之间")
			return 2
		}
		cfg.Discounts[strings.ToLower(strings.TrimSpace(args[1]))] = pct
	case "remove":
		if len(args) < 2 {
			return 2
		}
		delete(cfg.Discounts, strings.ToLower(strings.TrimSpace(args[1])))
	default:
		fmt.Fprintln(os.Stderr, "用法: meter price-discount set|remove|list")
		return 2
	}
	if err := cfg.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	pricing.SetDiscounts(cfg.Discounts)
	fmt.Println("已更新折扣")
	return 0
}
