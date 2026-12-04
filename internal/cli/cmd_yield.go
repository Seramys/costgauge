package cli

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/util"
	"github.com/meter-dev/meter/internal/yield"
)

func cmdYield(args []string) int {
	fs := flag.NewFlagSet("yield", flag.ContinueOnError)
	period := fs.String("period", "7d", "周期")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	format := fs.String("format", "", "json 或留空")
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

	sessions := yield.SessionsFromEvents(ev)
	repos, notes := loadRepos(sessions, from, to)
	rep := yield.Attribute(sessions, repos)
	rep.Period = label
	rep.Notes = notes

	if *jsonOut || strings.EqualFold(*format, "json") {
		printJSON(rep)
		return 0
	}
	printYieldReport(rep)
	return 0
}

// loadRepos 按会话 cwd 找到 git 仓库并读取提交。
// 只读一次每个目录，避免同目录多条会话重复跑 git。
func loadRepos(sessions []yield.Session, from, to time.Time) (map[string][]yield.Commit, []string) {
	dirs := map[string]bool{}
	for _, s := range sessions {
		if s.CWD != "" && !s.Sidechain {
			dirs[s.CWD] = true
		}
	}
	repos := map[string][]yield.Commit{}
	notes := []string{}
	missing := 0
	for dir := range dirs {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err != nil {
			// 子目录里也可能有仓库，向上找一层。
			parent := filepath.Dir(dir)
			if _, err2 := os.Stat(filepath.Join(parent, ".git")); err2 != nil {
				missing++
				continue
			}
			dir = parent
			if _, ok := repos[dir]; ok {
				continue
			}
		}
		commits, err := yield.LoadRepo(dir, from, to)
		if err != nil {
			notes = append(notes, "读取 "+dir+" 的 git 历史失败")
			continue
		}
		commits = yield.MarkInMain(dir, commits)
		repos[dir] = commits
	}
	if len(repos) == 0 {
		notes = append(notes, "没有找到可关联的 git 仓库：事件需要带 cwd，且该目录是 git 仓库")
	} else if missing > 0 {
		notes = append(notes, fmt.Sprintf("%d 个目录不是 git 仓库，已跳过", missing))
	}
	return repos, notes
}

func printYieldReport(rep yield.Report) {
	fmt.Printf("Yield · %s · 成本 vs 交付（归因方式 %s）\n\n", rep.Period, rep.Methodology)

	order := []yield.Category{yield.Productive, yield.Reverted, yield.Abandoned, yield.Ambiguous}
	rows := [][]string{}
	var totalCost float64
	var totalSessions int
	for _, c := range order {
		t := rep.Totals[c]
		rows = append(rows, []string{categoryLabel(c), fmt.Sprint(t.Sessions), fmt.Sprint(t.Commits), util.Money(t.CostUSD), "—"})
	}
	for _, c := range order {
		t := rep.Totals[c]
		totalSessions += t.Sessions
		totalCost += t.CostUSD
	}
	// 重新按总额算占比。
	for i, c := range order {
		t := rep.Totals[c]
		if totalCost > 0 {
			rows[i][4] = fmt.Sprintf("%.0f%%", t.CostUSD/totalCost*100)
		}
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "分类"}, {Name: "会话", Align: 1}, {Name: "提交", Align: 1},
		{Name: "成本", Align: 1}, {Name: "占比", Align: 1},
	}, rows)
	fmt.Printf("\n合计 %d 条会话 · %s\n", totalSessions, util.Money(totalCost))

	if len(rep.Results) > 0 {
		fmt.Println("\n逐会话")
		srows := [][]string{}
		for _, r := range rep.Results {
			if len(srows) >= 15 {
				break
			}
			commits := "—"
			if len(r.Commits) > 0 {
				commits = strings.Join(r.Commits, " ")
			}
			srows = append(srows, []string{
				categoryLabel(r.Category), trunc(r.Session.Project, 16), trunc(r.Session.ID, 10),
				util.Money(r.Session.CostUSD), commits, r.Method,
			})
		}
		render.Table(os.Stdout, []render.Column{
			{Name: "分类"}, {Name: "项目"}, {Name: "会话"}, {Name: "成本", Align: 1},
			{Name: "提交"}, {Name: "依据"},
		}, srows)
	}

	for _, n := range rep.Notes {
		fmt.Println("\n" + n)
	}
	fmt.Println("\n口径：timestamp-window——提交落在会话窗口内就归给窗口更紧的那条会话；" +
		"分支 tip 的 tree 与主分支某提交相同则按 squash-merge 救援。这是启发式，不是精确归因。")
}

func categoryLabel(c yield.Category) string {
	switch c {
	case yield.Productive:
		return "Productive 已交付"
	case yield.Reverted:
		return "Reverted 被回滚"
	case yield.Abandoned:
		return "Abandoned 未落地"
	case yield.Ambiguous:
		return "Ambiguous 无法判定"
	}
	return string(c)
}
