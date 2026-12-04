package cli

import (
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"golang.org/x/term"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/identity"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/provider"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/util"
)

func cmdScan(args []string) int {
	fs := flag.NewFlagSet("scan", flag.ContinueOnError)
	full := fs.Bool("full", true, "全量扫描（false 时只读变化的文件）")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	all := fs.Bool("all", false, fmt.Sprintf("显示全部 %d 个工具（默认只显示有数据的）", len(provider.All())))
	if err := fs.Parse(args); err != nil {
		return 2
	}
	n, results, err := ScanAll(*full)
	if err != nil {
		fmt.Fprintln(os.Stderr, "扫描失败:", err)
		return 1
	}
	if *jsonOut {
		printJSON(results)
		return 0
	}
	rows := [][]string{}
	hidden := 0
	for _, r := range results {
		if !*all && len(r.Files) == 0 && len(r.Events) == 0 && len(r.Notes) == 0 {
			hidden++
			continue
		}
		note := strings.Join(r.Notes, "；")
		rows = append(rows, []string{r.Tool, fmt.Sprint(len(r.Files)), fmt.Sprint(len(r.Events)), note})
	}
	render.Table(os.Stdout,
		[]render.Column{{Name: "工具"}, {Name: "文件", Align: 1}, {Name: "解析事件", Align: 1}, {Name: "说明"}},
		rows)
	if hidden > 0 {
		fmt.Printf("\n另有 %d 个工具未发现数据（meter scan --all 查看全部）\n", hidden)
	}
	fmt.Printf("新增 %d 条事件 → %s\n", n, storePath())
	return 0
}

func storePath() string {
	return "events.jsonl（" + config.Dir() + "）"
}

func cmdPeriod(args []string, period string) int {
	fs := flag.NewFlagSet(period, flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "输出 JSON")
	var f filterSpec
	addFilterFlags(fs, &f)
	addIdentityFlag(fs, &f)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	from, to, label := analytics.RangeFor(period, time.Now())
	ev := f.apply(FilterEvents(events, from, to))
	if *jsonOut {
		printJSON(map[string]any{"period": label, "summary": analytics.Summarize(ev),
			"byProject": model.GroupBy(ev, func(e model.Event) string { return e.Project }),
			"byModel":   model.GroupBy(ev, func(e model.Event) string { return e.Model }),
		})
		return 0
	}
	printSummary(cfg, ev, label)
	return 0
}

func cmdDash(args []string) int {
	cfg, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	periods := []string{"today", "week", "month", "30d", "6m", "life"}
	idx := 2

	if !term.IsTerminal(int(os.Stdin.Fd())) || !term.IsTerminal(int(os.Stdout.Fd())) {
		printDash(cfg, events, periods[idx])
		return 0
	}

	old, err := term.MakeRaw(int(os.Stdin.Fd()))
	if err != nil {
		printDash(cfg, events, periods[idx])
		return 0
	}
	defer term.Restore(int(os.Stdin.Fd()), old)

	buf := make([]byte, 3)
	for {
		fmt.Print("\x1b[2J\x1b[H\x1b[?25l")
		printDash(cfg, events, periods[idx])
		fmt.Print("\x1b[?25h")
		n, _ := os.Stdin.Read(buf)
		if n == 0 {
			break
		}
		switch buf[0] {
		case 3, 'q', 'Q':
			fmt.Print("\x1b[?25h\x1b[0m")
			return 0
		case '1', '2', '3', '4', '5', '6':
			idx = int(buf[0] - '1')
		case 'r', 'R':
			ScanAll(false)
			events, _ = loadDataset2()
		case 27:
			if n >= 3 && buf[1] == '[' {
				switch buf[2] {
				case 'C':
					idx = (idx + 1) % len(periods)
				case 'D':
					idx = (idx + len(periods) - 1) % len(periods)
				}
			}
		}
	}
	return 0
}

func loadDataset2() ([]model.Event, error) {
	_, ev, err := LoadDataset()
	return ev, err
}

func printDash(cfg *config.Config, events []model.Event, period string) {
	now := time.Now()
	from, to, label := analytics.RangeFor(period, now)
	ev := FilterEvents(events, from, to)
	sum := analytics.Summarize(ev)
	days := analytics.ByDay(ev, from, to)
	budget := 0.0
	if b := cfg.BudgetFor(""); b != nil {
		budget = b.Limit
	}
	sessions := model.Aggregate(ev)
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].CostUSD > sessions[j].CostUSD })
	d := render.DashData{
		Team:       cfg.Team,
		Period:     label,
		Summary:    sum,
		Budget:     budget,
		Forecast:   analytics.ForecastMonth(events, now),
		Days:       days,
		Projects:   model.GroupBy(ev, func(e model.Event) string { return e.Project }),
		Models:     model.GroupBy(ev, func(e model.Event) string { return e.Model }),
		Tools:      model.GroupBy(ev, func(e model.Event) string { return e.Tool }),
		Sessions:   sessions,
		Findings:   len(analytics.Findings(ev)),
		Linked:     cfg.Linked(),
		ServerURL:  cfg.ServerURL,
		LastSync:   cfg.LastSync,
		DeviceName: cfg.DeviceName,
	}
	render.Dashboard(os.Stdout, d, render.ColorEnabled())
}

func cmdReport(args []string) int {
	fs := flag.NewFlagSet("report", flag.ContinueOnError)
	period := fs.String("period", "month", "周期：today|week|month|30d|6m|life")
	fromS := fs.String("from", "", "开始日期 2006-01-02")
	toS := fs.String("to", "", "结束日期 2006-01-02")
	format := fs.String("format", "table", "table|json|csv")
	by := fs.String("by", "project", "project|model|tool|category|identity")
	var f filterSpec
	addFilterFlags(fs, &f)
	addIdentityFlag(fs, &f)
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
	rows := groupByDimension(ev, *by)
	switch *format {
	case "json":
		out := map[string]any{
			"period": label, "from": from, "to": to,
			"summary": analytics.Summarize(ev),
			"by":      *by, "rows": rows,
		}
		// 与 codeburn 一致：观察到 2 个及以上身份时，报告 JSON 才带 identities。
		if ids := identityRowsFor(ev); len(ids) > 0 {
			out["identities"] = ids
		}
		printJSON(out)
	case "csv":
		w := csv.NewWriter(os.Stdout)
		_ = w.Write([]string{"name", "costUsd", "inputTokens", "outputTokens", "cacheReadTokens", "calls", "share"})
		for _, r := range rows {
			_ = w.Write([]string{r.Name, fmt.Sprintf("%.4f", r.CostUSD), fmt.Sprint(r.Input), fmt.Sprint(r.Output), fmt.Sprint(r.CacheRead), fmt.Sprint(r.Calls), fmt.Sprintf("%.2f", r.Share)})
		}
		w.Flush()
	default:
		printSummary(cfg, ev, label)
	}
	return 0
}

func cmdSessions(args []string) int {
	// `sessions --contributions` 走 drill-through：逐轮切片 + in-selection/全量双口径。
	for _, a := range args {
		if a == "--contributions" || a == "-contributions" {
			return cmdSessionsContributions(args)
		}
	}
	fs := flag.NewFlagSet("sessions", flag.ContinueOnError)
	top := fs.Int("top", 10, "显示条数")
	period := fs.String("period", "month", "周期")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	var f filterSpec
	addFilterFlags(fs, &f)
	addIdentityFlag(fs, &f)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	from, to, _ := analytics.RangeFor(*period, time.Now())
	ev := f.apply(FilterEvents(events, from, to))
	sessions := model.Aggregate(ev)
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].CostUSD > sessions[j].CostUSD })
	// 会话行里的身份是 hash；多账号时换成展示名（codeburn 的 sessions 视图口径）。
	log := identity.Load(config.Dir())
	showIdentity := multiIdentity(log)
	for i := range sessions {
		if !showIdentity {
			// 只有一个身份时任何视图都不带身份（codeburn 口径）。
			sessions[i].Identity = ""
			continue
		}
		if sessions[i].Identity != "" {
			sessions[i].Identity = identity.Label(log, sessions[i].Identity)
		}
	}
	if *jsonOut {
		printJSON(sessions)
		return 0
	}
	rows := [][]string{}
	for i, s := range sessions {
		if i >= *top {
			break
		}
		rows = append(rows, []string{
			s.Start.Format("01/02 15:04"),
			trunc(s.Project, 16),
			s.Tool,
			trunc(strings.Join(s.Models, ","), 18),
			util.Tokens(s.Input + s.Output + s.CacheRead),
			fmt.Sprint(s.Calls),
			util.Duration(s.Duration()),
			util.Money(s.CostUSD),
			short(s.ID),
		})
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "时间"}, {Name: "项目"}, {Name: "工具"}, {Name: "模型"},
		{Name: "Tokens", Align: 1}, {Name: "调用", Align: 1}, {Name: "时长", Align: 1},
		{Name: "成本", Align: 1}, {Name: "会话"},
	}, rows)
	fmt.Printf("\n共 %d 条会话 · 显示前 %d 条\n", len(sessions), min(*top, len(sessions)))
	return 0
}

func cmdModels(args []string) int {
	// 子视图：--by-task / --by-agent / --unpriced 走各自的表格，其余走通用分组。
	fs := flag.NewFlagSet("models", flag.ContinueOnError)
	period := fs.String("period", "month", "周期")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	format := fs.String("format", "", "table|json|markdown")
	byTask := fs.Bool("by-task", false, "按任务类型拆分")
	byAgent := fs.Bool("by-agent", false, "按子代理拆分（(main) 覆盖非子代理会话）")
	unpriced := fs.Bool("unpriced", false, "只列没有定价的模型（原始 ID，便于复制）")
	task := fs.String("task", "", "只看某个任务类型")
	top := fs.Int("top", 0, "只显示前 N 行（0 为全部）")
	minCost := fs.Float64("min-cost", 0, "隐藏低于该成本的行（按币种单位）")
	var f filterSpec
	addFilterFlags(fs, &f)
	addIdentityFlag(fs, &f)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	from, to, label := analytics.RangeFor(*period, time.Now())
	ev := f.apply(FilterEvents(events, from, to))
	if *task != "" {
		ev = filterCategory(ev, *task)
	}

	asJSON := *jsonOut || strings.EqualFold(*format, "json")
	markdown := strings.EqualFold(*format, "markdown")

	if *unpriced {
		return printUnpricedModels(ev, asJSON)
	}
	var rows []model.Row
	switch {
	case *byTask:
		rows = model.GroupBy(ev, func(e model.Event) string { return e.Category })
	case *byAgent:
		rows = model.GroupBy(ev, func(e model.Event) string { return agentLabel(e) })
	default:
		rows = groupByDimension(ev, "model")
	}
	rows = trimRows(rows, *top, *minCost)

	if asJSON {
		printJSON(rows)
		return 0
	}
	heading := "模型"
	if *byTask {
		heading = "任务"
	}
	if *byAgent {
		heading = "代理"
	}
	if markdown {
		printRowsMarkdown(heading, label, rows)
		return 0
	}
	fmt.Printf("%s · %s · %d 项 · 合计 %s\n\n", heading, label, len(rows), util.Money(totalCost(rows)))
	if !*byTask && !*byAgent {
		if peaks := analytics.PeakSplits(ev); len(peaks) > 0 {
			printRowsWithPeak(rows, peaks)
			return 0
		}
	}
	printRows(rows)
	return 0
}

// printRowsWithPeak 在模型表上追加 Peak / Off-peak 两列。
// 两列是该行存储成本按高峰/谷时段的份额，合计恒等于成本列。
func printRowsWithPeak(rows []model.Row, peaks map[string]analytics.PeakSplit) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].CostUSD > rows[j].CostUSD })
	data := [][]string{}
	anySplit := false
	for _, r := range rows {
		p, ok := peaks[r.Name]
		peak, off := "—", "—"
		if ok {
			peak = util.Money(p.PeakUSD)
			off = util.Money(p.OffPeakUSD)
			anySplit = true
		}
		data = append(data, []string{
			trunc(r.Name, 24), util.Money(r.CostUSD), peak, off,
			fmt.Sprintf("%.0f%%", r.Share),
			util.Tokens(r.Input + r.Output + r.CacheRead),
			fmt.Sprint(r.Calls), fmt.Sprint(r.Sessions),
		})
	}
	cols := []render.Column{
		{Name: "名称"}, {Name: "成本", Align: 1},
	}
	if anySplit {
		cols = append(cols, render.Column{Name: "Peak", Align: 1}, render.Column{Name: "Off-peak", Align: 1})
	}
	cols = append(cols,
		render.Column{Name: "占比", Align: 1},
		render.Column{Name: "Tokens", Align: 1},
		render.Column{Name: "调用", Align: 1},
		render.Column{Name: "会话", Align: 1},
	)
	if !anySplit {
		for i := range data {
			data[i] = append(data[i][:2], data[i][4:]...)
		}
	}
	render.Table(os.Stdout, cols, data)
}

func cmdProjects(args []string) int {
	return cmdGroup(args, "project")
}
func cmdTools(args []string) int {
	return cmdGroup(args, "tool")
}

// agentLabel 把事件归到子代理：(main) 表示非子代理轮次。
func agentLabel(e model.Event) string {
	if e.IsSidechain {
		if e.AgentType != "" {
			return e.AgentType
		}
		return "(subagent)"
	}
	return "(main)"
}

func filterCategory(ev []model.Event, task string) []model.Event {
	out := []model.Event{}
	for _, e := range ev {
		if strings.EqualFold(e.Category, task) || strings.Contains(strings.ToLower(e.Category), strings.ToLower(task)) {
			out = append(out, e)
		}
	}
	return out
}

// trimRows 按 --top 与 --min-cost 收敛行集（min-cost 允许 0 以看到不足一分的行）。
func trimRows(rows []model.Row, top int, minCost float64) []model.Row {
	sort.Slice(rows, func(i, j int) bool { return rows[i].CostUSD > rows[j].CostUSD })
	if minCost > 0 {
		kept := rows[:0]
		for _, r := range rows {
			if r.CostUSD >= minCost {
				kept = append(kept, r)
			}
		}
		rows = kept
	}
	if top > 0 && len(rows) > top {
		rows = rows[:top]
	}
	return rows
}

func printRowsMarkdown(heading, label string, rows []model.Row) {
	fmt.Printf("| %s | 成本 | 占比 | Tokens | 调用 | 会话 |\n|---|---:|---:|---:|---:|---:|\n", heading)
	for _, r := range rows {
		fmt.Printf("| %s | %s | %.1f%% | %s | %d | %d |\n",
			r.Name, util.Money(r.CostUSD), r.Share, util.Tokens(r.Input+r.Output+r.CacheRead), r.Calls, r.Sessions)
	}
	fmt.Printf("\n_%s · %d 项 · 合计 %s_\n", label, len(rows), util.Money(totalCost(rows)))
}

// printUnpricedModels 列出未定价模型（原始 ID，可直接复制进 model-alias）。
func printUnpricedModels(ev []model.Event, asJSON bool) int {
	type unpricedRow struct {
		Model    string `json:"model"`
		Calls    int    `json:"calls"`
		Tokens   int64  `json:"tokens"`
		Provider string `json:"provider,omitempty"`
	}
	m := map[string]*unpricedRow{}
	for _, e := range ev {
		if e.Priced {
			continue
		}
		r, ok := m[e.Model]
		if !ok {
			r = &unpricedRow{Model: e.Model, Provider: e.Provider}
			m[e.Model] = r
		}
		r.Calls++
		r.Tokens += e.TotalTokens()
	}
	rows := make([]unpricedRow, 0, len(m))
	for _, r := range m {
		rows = append(rows, *r)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].Calls > rows[j].Calls })
	if asJSON {
		printJSON(rows)
		return 0
	}
	if len(rows) == 0 {
		fmt.Println("没有未定价的模型。")
		return 0
	}
	fmt.Printf("未定价模型 · %d 个（用 meter price set 或 meter model-alias 修复）\n\n", len(rows))
	data := [][]string{}
	for _, r := range rows {
		data = append(data, []string{r.Model, r.Provider, fmt.Sprint(r.Calls), util.Tokens(r.Tokens)})
	}
	render.Table(os.Stdout, []render.Column{{Name: "模型 ID"}, {Name: "Provider"}, {Name: "调用", Align: 1}, {Name: "Tokens", Align: 1}}, data)
	return 0
}

func cmdGroup(args []string, dim string) int {
	fs := flag.NewFlagSet(dim, flag.ContinueOnError)
	period := fs.String("period", "month", "周期")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	format := fs.String("format", "", "table|json|markdown")
	top := fs.Int("top", 0, "只显示前 N 行（0 为全部）")
	minCost := fs.Float64("min-cost", 0, "隐藏低于该成本的行")
	var f filterSpec
	addFilterFlags(fs, &f)
	addIdentityFlag(fs, &f)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	from, to, label := analytics.RangeFor(*period, time.Now())
	ev := f.apply(FilterEvents(events, from, to))
	rows := trimRows(groupByDimension(ev, dim), *top, *minCost)
	if *jsonOut || strings.EqualFold(*format, "json") {
		printJSON(rows)
		return 0
	}
	if strings.EqualFold(*format, "markdown") {
		printRowsMarkdown(titleOf(dim), label, rows)
		return 0
	}
	fmt.Printf("%s · %s · %d 项 · 合计 %s\n\n", titleOf(dim), label, len(rows), util.Money(totalCost(rows)))
	printRows(rows)
	return 0
}

func cmdSpend(args []string) int {
	// `spend --format branch-json|branch` 走分支归因视图。
	for _, a := range args {
		if a == "branch-json" || a == "branch" {
			return cmdSpendBranch(args)
		}
	}
	fs := flag.NewFlagSet("spend", flag.ContinueOnError)
	by := fs.String("by", "project", "project|model|tool|category|identity")
	period := fs.String("period", "month", "周期")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	var f filterSpec
	addFilterFlags(fs, &f)
	addIdentityFlag(fs, &f)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	from, to, label := analytics.RangeFor(*period, time.Now())
	ev := f.apply(FilterEvents(events, from, to))
	rows := groupByDimension(ev, *by)
	if *jsonOut {
		printJSON(rows)
		return 0
	}
	fmt.Printf("支出 · %s · 按 %s · 合计 %s\n\n", label, titleOf(*by), util.Money(totalCost(rows)))
	printRows(rows)
	return 0
}

func cmdCompare(args []string) int {
	// `--format cohort-json` 走队列对比：同样的 --model-a/--model-b 语义。
	for _, a := range args {
		if a == "cohort-json" {
			return cmdCompareCohort(args)
		}
	}
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "用法: meter compare <a> <b>  （两个模型名，或两个周期：month week）")
		fmt.Fprintln(os.Stderr, "      meter compare --format cohort-json --model-a X --model-b Y")
		fmt.Fprintln(os.Stderr, "      meter compare-periods [--from-a ... --to-a ... --from-b ... --to-b ...]")
		return 2
	}
	a, b := args[0], args[1]
	_, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	periods := map[string]bool{"today": true, "week": true, "month": true, "30d": true, "6m": true, "life": true, "lastmonth": true}
	if periods[a] && periods[b] {
		fa, ta, la := analytics.RangeFor(a, time.Now())
		fb, tb, lb := analytics.RangeFor(b, time.Now())
		ea := FilterEvents(events, fa, ta)
		eb := FilterEvents(events, fb, tb)
		sa, sb := analytics.Summarize(ea), analytics.Summarize(eb)
		fmt.Printf("周期对比 · %s vs %s\n\n", la, lb)
		render.Table(os.Stdout, []render.Column{{Name: "指标"}, {Name: la, Align: 1}, {Name: lb, Align: 1}, {Name: "变化", Align: 1}}, [][]string{
			{"成本", util.Money(sa.Cost), util.Money(sb.Cost), delta(sa.Cost, sb.Cost)},
			{"调用", fmt.Sprint(sa.Calls), fmt.Sprint(sb.Calls), delta(float64(sa.Calls), float64(sb.Calls))},
			{"会话", fmt.Sprint(sa.Sessions), fmt.Sprint(sb.Sessions), delta(float64(sa.Sessions), float64(sb.Sessions))},
			{"缓存命中", fmt.Sprintf("%.0f%%", sa.CacheHit), fmt.Sprintf("%.0f%%", sb.CacheHit), fmt.Sprintf("%.0f pt", sa.CacheHit-sb.CacheHit)},
			{"每次调用成本", avg(sa.Cost, sa.Calls), avg(sb.Cost, sb.Calls), delta(perCall(sa), perCall(sb))},
		})
		return 0
	}
	ea := filterByModel(events, a)
	eb := filterByModel(events, b)
	if len(ea) == 0 && len(eb) == 0 {
		fmt.Fprintf(os.Stderr, "没有找到模型 %q 或 %q 的数据\n", a, b)
		return 1
	}
	sa, sb := analytics.Summarize(ea), analytics.Summarize(eb)
	fmt.Printf("模型对比 · %s vs %s\n\n", a, b)
	render.Table(os.Stdout, []render.Column{{Name: "指标"}, {Name: a, Align: 1}, {Name: b, Align: 1}, {Name: "变化", Align: 1}}, [][]string{
		{"成本", util.Money(sa.Cost), util.Money(sb.Cost), delta(sa.Cost, sb.Cost)},
		{"调用", fmt.Sprint(sa.Calls), fmt.Sprint(sb.Calls), delta(float64(sa.Calls), float64(sb.Calls))},
		{"Tokens", util.Tokens(sa.Input + sa.Output + sa.CacheRead), util.Tokens(sb.Input + sb.Output + sb.CacheRead), ""},
		{"缓存命中", fmt.Sprintf("%.0f%%", sa.CacheHit), fmt.Sprintf("%.0f%%", sb.CacheHit), fmt.Sprintf("%.0f pt", sa.CacheHit-sb.CacheHit)},
		{"每次调用成本", avg(sa.Cost, sa.Calls), avg(sb.Cost, sb.Calls), delta(perCall(sa), perCall(sb))},
	})
	return 0
}

// ---------- helpers ----------

func printSummary(cfg *config.Config, ev []model.Event, label string) {
	sum := analytics.Summarize(ev)
	fmt.Printf("\n%s  %s   %d 次调用 · %d 条会话 · 缓存命中 %.0f%%\n",
		label, util.Money(sum.Cost), sum.Calls, sum.Sessions, sum.CacheHit)
	if b := cfg.BudgetFor(""); b != nil && b.Limit > 0 {
		p := sum.Cost / b.Limit * 100
		fmt.Printf("预算 %s  %s %.0f%%\n", util.Money(b.Limit), render.Bar(p, 28), p)
	}
	printBasisLine(sum)
	for _, line := range planOverageRows(cfg, ev, time.Now()) {
		fmt.Printf("订阅 ⚠ %s\n", line)
	}
	if sum.Unpriced > 0 {
		fmt.Printf("注意：%d 次调用没有价格，成本被记为 $0（meter price set 可覆盖）\n", sum.Unpriced)
	}
	if note := gatewayExcludedNote(cfg); note != "" {
		fmt.Println(note)
	}
	fmt.Println()
	printRows(model.GroupBy(ev, func(e model.Event) string { return e.Project }))
	fmt.Println()
	printRows(model.GroupBy(ev, func(e model.Event) string { return e.Model }))
}

// printBasisLine 打印成本口径构成，让「这个钱是怎么算出来的」一眼可查。
func printBasisLine(sum analytics.Summary) {
	if len(sum.ByBasis) == 0 {
		return
	}
	order := []string{"recorded", "calculated", "estimated", "included", "unpriced"}
	labels := map[string]string{
		"recorded":   "工具实记",
		"calculated": "按价目实算",
		"estimated":  "估算",
		"included":   "订阅覆盖",
		"unpriced":   "无价格",
	}
	parts := []string{}
	for _, k := range order {
		if b, ok := sum.ByBasis[k]; ok && b.Calls > 0 {
			parts = append(parts, fmt.Sprintf("%s %s（%d）", labels[k], util.Money(b.Cost), b.Calls))
		}
	}
	if len(parts) == 0 {
		return
	}
	fmt.Printf("口径   %s\n", strings.Join(parts, " · "))
	if sum.EstimatedCost > 0 && sum.Cost > 0 {
		fmt.Printf("       其中估算占 %.0f%%，对账时可用 --format json 的 byBasis 精确筛除\n", sum.EstimatedCost/sum.Cost*100)
	}
}

func printRows(rows []model.Row) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].CostUSD > rows[j].CostUSD })
	data := [][]string{}
	for _, r := range rows {
		data = append(data, []string{
			trunc(r.Name, 24),
			util.Money(r.CostUSD),
			fmt.Sprintf("%.0f%%", r.Share),
			util.Tokens(r.Input + r.Output + r.CacheRead),
			fmt.Sprint(r.Calls),
			fmt.Sprint(r.Sessions),
		})
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "名称"}, {Name: "成本", Align: 1}, {Name: "占比", Align: 1},
		{Name: "Tokens", Align: 1}, {Name: "调用", Align: 1}, {Name: "会话", Align: 1},
	}, data)
}

func groupByDimension(ev []model.Event, dim string) []model.Row {
	switch dim {
	case "model":
		return model.GroupBy(ev, func(e model.Event) string { return e.Model })
	case "tool":
		return model.GroupBy(ev, func(e model.Event) string { return e.Tool })
	case "category":
		return model.GroupBy(ev, func(e model.Event) string { return e.Category })
	case "identity":
		log := identity.Load(config.Dir())
		return model.GroupBy(ev, func(e model.Event) string {
			id := e.Identity
			if id == "" {
				return identity.Unattributed
			}
			return identity.Label(log, id)
		})
	default:
		return model.GroupBy(ev, func(e model.Event) string { return e.Project })
	}
}

func FilterEvents(ev []model.Event, from, to time.Time) []model.Event {
	out := make([]model.Event, 0, len(ev))
	for _, e := range ev {
		if !from.IsZero() && e.Time.Before(from) {
			continue
		}
		if !to.IsZero() && e.Time.After(to) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func filterByModel(ev []model.Event, name string) []model.Event {
	out := []model.Event{}
	n := strings.ToLower(name)
	for _, e := range ev {
		if strings.Contains(strings.ToLower(e.Model), n) {
			out = append(out, e)
		}
	}
	return out
}

func totalCost(rows []model.Row) float64 {
	t := 0.0
	for _, r := range rows {
		t += r.CostUSD
	}
	return t
}

func perCall(s analytics.Summary) float64 {
	if s.Calls == 0 {
		return 0
	}
	return s.Cost / float64(s.Calls)
}

func avg(cost float64, calls int) string {
	if calls == 0 {
		return "—"
	}
	return util.Money(cost / float64(calls))
}

func delta(a, b float64) string {
	if b == 0 {
		return "—"
	}
	d := (a - b) / b * 100
	sign := ""
	if d > 0 {
		sign = "+"
	}
	return fmt.Sprintf("%s%.0f%%", sign, d)
}

func printJSON(v any) {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return
	}
	fmt.Println(string(data))
}

func titleOf(dim string) string {
	switch dim {
	case "model":
		return "模型"
	case "tool":
		return "工具"
	case "category":
		return "任务"
	case "identity":
		return "身份"
	default:
		return "项目"
	}
}

func trunc(s string, n int) string {
	if render.DisplayWidth(s) <= n {
		return s
	}
	r := []rune(s)
	if len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return s
}

func short(s string) string {
	if len(s) <= 18 {
		return s
	}
	return s[:18]
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func stdinIsTTY() bool {
	info, err := os.Stdin.Stat()
	if err != nil {
		return false
	}
	return info.Mode()&os.ModeCharDevice != 0
}
