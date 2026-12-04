package cli

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/compare"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/util"
)

// cmdComparePeriods 对比两个日期区间，所有差值一律 B − A。
func cmdComparePeriods(args []string) int {
	fs := flag.NewFlagSet("compare-periods", flag.ContinueOnError)
	format := fs.String("format", "table", "table|json")
	fromA := fs.String("from-a", "", "参照期开始 YYYY-MM-DD")
	toA := fs.String("to-a", "", "参照期结束 YYYY-MM-DD")
	fromB := fs.String("from-b", "", "分析期开始 YYYY-MM-DD")
	toB := fs.String("to-b", "", "分析期结束 YYYY-MM-DD")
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

	// 默认：B = 最近 7 个完整自然日，A = 再往前 7 个。今天不算完整日。
	now := time.Now()
	loc := now.Location()
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	var fa, ta, fb, tb time.Time
	la, lb := "", ""
	if *fromB == "" && *fromA == "" {
		fb = today.AddDate(0, 0, -7)
		tb = today.Add(-time.Second)
		fa = fb.AddDate(0, 0, -7)
		ta = fb.Add(-time.Second)
	} else {
		fb = parseDate(*fromB, today.AddDate(0, 0, -7))
		tb = parseDateEnd(*toB, today.Add(-time.Second))
		fa = parseDate(*fromA, fb.AddDate(0, 0, -7))
		ta = parseDateEnd(*toA, fb.Add(-time.Second))
	}
	la = fmt.Sprintf("%s → %s", fa.Format("2006-01-02"), ta.Format("2006-01-02"))
	lb = fmt.Sprintf("%s → %s", fb.Format("2006-01-02"), tb.Format("2006-01-02"))

	// 与 report/sessions 同一套筛选语义：provider → project → exclude → identity。
	evA := f.apply(FilterEvents(events, fa, ta))
	evB := f.apply(FilterEvents(events, fb, tb))
	rep := compare.ComparePeriods(evA, evB, la, lb, fa, ta, fb, tb)

	if *format == "json" {
		printJSON(rep)
		return 0
	}
	printComparePeriods(rep)
	return 0
}

func printComparePeriods(rep compare.PeriodReport) {
	fmt.Printf("周期对比 · B − A\n\n  A（参照） %s\n  B（分析） %s\n", rep.LabelA, rep.LabelB)
	if !rep.SameDuration {
		fmt.Printf("  ⚠ 两期天数不同：A %d 天 / B %d 天\n", rep.DaysA, rep.DaysB)
	}
	if rep.Overlap {
		fmt.Println("  ⚠ 两期日期重叠，重叠日两侧各算一次")
	}
	fmt.Println()

	fmt.Printf("总成本 %s → %s  %s\n\n", util.Money(rep.A.Cost), util.Money(rep.B.Cost), signedMoney(rep.B.Cost-rep.A.Cost))

	rows := [][]string{}
	for _, d := range rep.Totals {
		rows = append(rows, deltaRow(d))
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "指标"}, {Name: "A", Align: 1}, {Name: "B", Align: 1}, {Name: "B − A", Align: 1}, {Name: "相对", Align: 1},
	}, rows)

	fmt.Println("\n归一化（各期用自己的天数/调用数）")
	nrows := [][]string{}
	for _, d := range rep.Normalized {
		nrows = append(nrows, deltaRow(d))
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "指标"}, {Name: "A", Align: 1}, {Name: "B", Align: 1}, {Name: "B − A", Align: 1}, {Name: "相对", Align: 1},
	}, nrows)
	fmt.Printf("  分母：A %d 天 / %d 次调用 · B %d 天 / %d 次调用\n", rep.DaysA, rep.A.Calls, rep.DaysB, rep.B.Calls)

	if len(rep.Daily) > 0 {
		fmt.Println("\n逐日（按第 N 天对齐，不按日期对齐）")
		vals := []float64{}
		for _, p := range rep.Daily {
			vals = append(vals, p.A)
		}
		fmt.Printf("  A %s\n", render.Spark(vals))
		vals = vals[:0]
		for _, p := range rep.Daily {
			vals = append(vals, p.B)
		}
		fmt.Printf("  B %s\n", render.Spark(vals))
	}

	printMovers("项目", rep.Movers.Projects)
	printMovers("模型", rep.Movers.Models)

	for _, n := range rep.Notes {
		fmt.Printf("\n注意：%s\n", n)
	}
	fmt.Println("\n口径：所有差值是确定性计算 B − A，覆盖两期完整数据，不是抽样；A 为 0 时相对变化显示「—」。")
}

func printMovers(title string, movers []compare.Mover) {
	if len(movers) == 0 {
		return
	}
	fmt.Printf("\n最大变动 · %s\n", title)
	rows := [][]string{}
	for _, m := range movers {
		rel := "—"
		if m.Rel != nil {
			rel = fmt.Sprintf("%+.0f%%", *m.Rel)
		}
		if m.Note != "" {
			rel = m.Note
		}
		rows = append(rows, []string{trunc(m.Key, 32), util.Money(m.A), util.Money(m.B), signedMoney(m.Abs), rel})
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "名称"}, {Name: "A", Align: 1}, {Name: "B", Align: 1}, {Name: "B − A", Align: 1}, {Name: "相对", Align: 1},
	}, rows)
}

func deltaRow(d compare.Delta) []string {
	rel := "—"
	if d.Rel != nil {
		rel = fmt.Sprintf("%+.0f%%", *d.Rel)
	}
	if d.Note != "" && d.Rel == nil {
		rel = d.Note
	}
	a, b := fmtValue(d.Metric, d.A), fmtValue(d.Metric, d.B)
	abs := signedValue(d.Metric, d.Abs)
	return []string{d.Metric, a, b, abs, rel}
}

// fmtValue 按指标名决定用金额还是整数格式。
func fmtValue(metric string, v float64) string {
	if isMoneyMetric(metric) {
		return util.Money(v)
	}
	return fmt.Sprintf("%.0f", v)
}

func signedValue(metric string, v float64) string {
	if isMoneyMetric(metric) {
		return signedMoney(v)
	}
	if v > 0 {
		return fmt.Sprintf("+%.0f", v)
	}
	return fmt.Sprintf("%.0f", v)
}

func isMoneyMetric(metric string) bool {
	switch metric {
	case "总成本", "估算成本", "每天成本", "每 100 次调用成本", "每 100 次调用 token":
		return metric != "每 100 次调用 token"
	}
	return false
}

func signedMoney(v float64) string {
	if v > 0 {
		return "+" + util.Money(v)
	}
	if v < 0 {
		return "−" + util.Money(-v)
	}
	return util.Money(0)
}

func parseDate(s string, fallback time.Time) time.Time {
	if s == "" {
		return fallback
	}
	t, err := time.ParseInLocation("2006-01-02", s, time.Local)
	if err != nil {
		return fallback
	}
	return t
}

func parseDateEnd(s string, fallback time.Time) time.Time {
	if s == "" {
		return fallback
	}
	t, err := time.ParseInLocation("2006-01-02", s, time.Local)
	if err != nil {
		return fallback
	}
	return t.Add(24*time.Hour - time.Second)
}

// cmdCompareCohort 处理 `compare --format cohort-json`。
func cmdCompareCohort(args []string) int {
	fs := flag.NewFlagSet("compare-cohort", flag.ContinueOnError)
	modelA := fs.String("model-a", "", "模型 A")
	modelB := fs.String("model-b", "", "模型 B")
	period := fs.String("period", "30d", "周期")
	fromS := fs.String("from", "", "开始日期")
	toS := fs.String("to", "", "结束日期")
	project := fs.String("project", "", "项目包含匹配")
	category := fs.String("category", "", "活动分类")
	var f filterSpec
	addIdentityFlag(fs, &f)
	bandMetric := fs.String("band-metric", "output", "output|input|context")
	bandMin := fs.Float64("band-min", 0, "区间下界（token）")
	bandMax := fs.Float64("band-max", 0, "区间上界（token）")
	jsonOut := fs.Bool("json", true, "输出 JSON")
	// `compare --format cohort-json` 里 --format 是合法参数，单独吞掉。
	cleaned := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		if args[i] == "--format" || args[i] == "-format" {
			i++
			continue
		}
		if strings.HasPrefix(args[i], "--format=") || strings.HasPrefix(args[i], "-format=") {
			continue
		}
		cleaned = append(cleaned, args[i])
	}
	if err := fs.Parse(cleaned); err != nil {
		return 2
	}
	_, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	var from, to time.Time
	if *fromS != "" {
		from = parseDate(*fromS, time.Now().AddDate(0, 0, -30))
		to = parseDateEnd(*toS, time.Now())
	} else {
		from, to, _ = analytics.RangeFor(*period, time.Now())
	}
	ev := f.apply(FilterEvents(events, from, to))

	if *modelA == "" || *modelB == "" {
		// 只给 facets，方便上层挑选模型。
		rep := compare.BuildCohorts(ev, compare.CohortOptions{ModelA: "\x00none", ModelB: "\x00none"})
		printJSON(map[string]any{"facets": rep.Facets})
		return 0
	}

	rep := compare.BuildCohorts(ev, compare.CohortOptions{
		ModelA: *modelA, ModelB: *modelB,
		Project: *project, Category: *category,
		BandMetric: *bandMetric, BandMin: *bandMin, BandMax: *bandMax,
		HasBand: *bandMin > 0 || *bandMax > 0,
	})
	if *jsonOut {
		printJSON(rep)
		return 0
	}
	printCohort(rep)
	return 0
}

func printCohort(rep compare.CohortReport) {
	fmt.Printf("队列对比 · %s vs %s\n\n", rep.ModelA, rep.ModelB)
	rows := [][]string{
		{"观测（编辑轮）", fmt.Sprint(len(rep.A.Observations)), fmt.Sprint(len(rep.B.Observations))},
		{"来自会话", fmt.Sprint(rep.A.Sessions), fmt.Sprint(rep.B.Sessions)},
		{"成本已知", fmt.Sprint(rep.A.CostKnown), fmt.Sprint(rep.B.CostKnown)},
		{"成本未知（$0）", fmt.Sprint(rep.A.CostUnknown), fmt.Sprint(rep.B.CostUnknown)},
		{"每条编辑轮 中位成本", util.Money(rep.A.MedianCost), util.Money(rep.B.MedianCost)},
		{"每条编辑轮 P90 成本", util.Money(rep.A.P90Cost), util.Money(rep.B.P90Cost)},
		{"每条编辑轮 均值成本", util.Money(rep.A.MeanCost), util.Money(rep.B.MeanCost)},
		{"一次成型率", pct(rep.A.OneShotRate), pct(rep.B.OneShotRate)},
		{"每条编辑轮 重试次数", fmt.Sprintf("%.2f", rep.A.RetriesPerEdit), fmt.Sprintf("%.2f", rep.B.RetriesPerEdit)},
		{"输出 token 中位/P90", tokenPair(rep.A.MedianOutput, rep.A.P90Output), tokenPair(rep.B.MedianOutput, rep.B.P90Output)},
		{"上下文代理 中位/P90", tokenPair(rep.A.MedianContextProxy, rep.A.P90ContextProxy), tokenPair(rep.B.MedianContextProxy, rep.B.P90ContextProxy)},
	}
	render.Table(os.Stdout, []render.Column{{Name: "指标"}, {Name: rep.ModelA, Align: 1}, {Name: rep.ModelB, Align: 1}}, rows)
	if rep.Excluded.MixedTurns > 0 {
		fmt.Printf("\n排除：%d 轮跨模型编辑（合计 %s）· %d 轮无模型调用\n",
			rep.Excluded.MixedTurns, util.Money(rep.Excluded.MixedCost), rep.Excluded.NoModelTurns)
	}
	for _, n := range rep.Notes {
		fmt.Printf("\n%s\n", n)
	}
}

func pct(v float64) string { return fmt.Sprintf("%.1f%%", v) }

func tokenPair(median, p90 float64) string {
	return fmt.Sprintf("%s / %s", util.Tokens(int64(median)), util.Tokens(int64(p90)))
}
