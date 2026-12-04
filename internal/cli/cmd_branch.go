package cli

import (
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/branch"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/util"
)

// cmdSpendBranch 实现 `spend --format branch-json` 与人类可读的分支视图。
func cmdSpendBranch(args []string) int {
	fs := flag.NewFlagSet("spend-branch", flag.ContinueOnError)
	period := fs.String("period", "month", "周期")
	fromS := fs.String("from", "", "开始日期 YYYY-MM-DD")
	toS := fs.String("to", "", "结束日期 YYYY-MM-DD")
	var f filterSpec
	addFilterFlags(fs, &f)
	addIdentityFlag(fs, &f)
	jsonOut := fs.Bool("json", true, "输出 JSON")
	expand := fs.Bool("expand", false, "展开到会话")
	cleaned := make([]string, 0, len(args))
	format := "branch-json"
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--format" || args[i] == "-format":
			if i+1 < len(args) {
				format = args[i+1]
				i++
			}
			continue
		case strings.HasPrefix(args[i], "--format="):
			format = strings.TrimPrefix(args[i], "--format=")
			continue
		case strings.HasPrefix(args[i], "-format="):
			format = strings.TrimPrefix(args[i], "-format=")
			continue
		}
		cleaned = append(cleaned, args[i])
	}
	if format == "branch" {
		*jsonOut = false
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
	label := *period
	if *fromS != "" {
		from = parseDate(*fromS, time.Now().AddDate(0, -1, 0))
		to = parseDateEnd(*toS, time.Now())
		label = from.Format("2006-01-02") + " → " + to.Format("2006-01-02")
	} else {
		from, to, label = analytics.RangeFor(*period, time.Now())
	}
	ev := f.apply(FilterEvents(events, from, to))
	rep := branch.Build(ev, label)

	if *jsonOut {
		printJSON(rep)
		return 0
	}
	printBranchReport(rep, *expand)
	return 0
}

func printBranchReport(rep branch.Report, expand bool) {
	fmt.Printf("支出 · 按分支 · %s · 合计 %s\n", rep.Period, util.Money(rep.Totals.CostUSD))
	if len(rep.Projects) == 0 {
		fmt.Println("\n没有可归因的事件：需要 Claude Code 的 JSONL（它逐轮记录 gitBranch）。")
		return
	}
	for _, pr := range rep.Projects {
		fmt.Printf("\n%s · %s\n", pr.Project, util.Money(pr.Total))
		rows := [][]string{}
		for _, b := range pr.Branches {
			rows = append(rows, []string{
				trunc(b.Branch, 34), util.Money(b.CostUSD), fmt.Sprint(b.Calls),
				fmt.Sprint(b.Sessions), util.Tokens(b.Input + b.Output + b.CacheRead),
				fmt.Sprintf("%s → %s", b.First.Format("01/02 15:04"), b.Last.Format("01/02 15:04")),
			})
		}
		render.Table(os.Stdout, []render.Column{
			{Name: "分支"}, {Name: "成本", Align: 1}, {Name: "调用", Align: 1},
			{Name: "会话", Align: 1}, {Name: "Tokens", Align: 1}, {Name: "活跃窗口"},
		}, rows)

		c := pr.Coverage
		fmt.Printf("\n覆盖  ● 有分支 %s  ○ 未知（首个分支之前）%s  · 无分支数据 %s",
			util.Money(c.OnBranches), util.Money(c.UnknownBefore), util.Money(c.NoBranchData))
		if len(c.NoBranchProviders) > 0 {
			fmt.Printf("（%s，%d 条会话）", strings.Join(c.NoBranchProviders, ", "), c.NoBranchSessions)
		}
		fmt.Println()
		if len(c.NoBranchProviders) > 0 {
			fmt.Println("      「无分支数据」不会被当成 main。")
		}

		if expand {
			for _, b := range pr.Branches {
				fmt.Printf("\n  %s\n", b.Branch)
				if len(b.Worktrees) > 0 {
					fmt.Printf("    工作目录  %s\n", strings.Join(b.Worktrees, " · "))
				}
				srows := [][]string{}
				for _, s := range b.Detail {
					srows = append(srows, []string{
						short(s.SessionID), s.Tool, trunc(strings.Join(s.Models, ","), 20),
						util.Money(s.CostUSD), fmt.Sprint(s.Calls), s.First.Format("01/02 15:04"),
					})
				}
				render.Table(os.Stdout, []render.Column{
					{Name: "会话"}, {Name: "工具"}, {Name: "模型"}, {Name: "成本", Align: 1},
					{Name: "调用", Align: 1}, {Name: "开始"},
				}, srows)
			}
		}
	}
	for _, n := range rep.Notes {
		fmt.Printf("\n注意：%s\n", n)
	}
	fmt.Println("\n口径：逐轮归因——一条会话中途切分支，会在两条分支行上各出现一次，各拿自己那段；行之间不求和。")
}
