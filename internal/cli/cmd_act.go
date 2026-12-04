package cli

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"time"

	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/optimize"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/util"
)

// cmdAct 管理 optimize --apply 的事务日志：列出、撤销、复核节省。
func cmdAct(args []string) int {
	journal := optimize.NewJournal(config.Dir())
	if len(args) == 0 || args[0] == "list" {
		return actList(journal)
	}
	switch args[0] {
	case "undo":
		return actUndo(journal, args[1:])
	case "report":
		return actReport(journal)
	case "show":
		return actShow(journal, args[1:])
	default:
		fmt.Fprintln(os.Stderr, "用法: meter act list|undo [--last|<id>]|report|show <id>")
		return 2
	}
}

func actList(journal *optimize.Journal) int {
	list := journal.List()
	if len(list) == 0 {
		fmt.Println("还没有应用过优化。运行 meter optimize --apply")
		return 0
	}
	rows := [][]string{}
	for i := len(list) - 1; i >= 0; i-- {
		e := list[i]
		rows = append(rows, []string{
			e.ID, e.FindingID, trunc(e.Title, 32), util.Money(e.EstUSD),
			e.Status, fmt.Sprint(len(e.Edits)), e.At.Format("01/02 15:04"),
		})
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "ID"}, {Name: "建议"}, {Name: "标题"}, {Name: "节省/月", Align: 1},
		{Name: "状态"}, {Name: "改动", Align: 1}, {Name: "时间"},
	}, rows)
	return 0
}

func actShow(journal *optimize.Journal, args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: meter act show <id>")
		return 2
	}
	for _, e := range journal.List() {
		if e.ID != args[0] {
			continue
		}
		fmt.Printf("%s · %s\n", e.ID, e.Title)
		fmt.Printf("  建议 %s · 状态 %s · 应用 %s\n", e.FindingID, e.Status, e.At.Format(time.RFC3339))
		fmt.Printf("  估算节省 %s/月 · 基线 %.0f token/天 · 指标 %s\n", util.Money(e.EstUSD), e.Baseline, e.Metric)
		fmt.Println("  改动：")
		for _, ed := range e.Edits {
			extra := ""
			if ed.MovedTo != "" {
				extra = " → " + ed.MovedTo
			}
			if ed.Backup != "" {
				extra += "（备份 " + ed.Backup + "）"
			}
			fmt.Printf("    %s %s%s\n", ed.Kind, ed.Path, extra)
		}
		return 0
	}
	fmt.Fprintln(os.Stderr, "找不到动作 "+args[0])
	return 1
}

func actUndo(journal *optimize.Journal, args []string) int {
	fs := flag.NewFlagSet("act undo", flag.ContinueOnError)
	last := fs.Bool("last", false, "撤销最近一条")
	force := fs.Bool("force", false, "文件被改过也强制覆盖")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	list := journal.List()
	if len(list) == 0 {
		fmt.Println("没有可撤销的动作")
		return 0
	}
	id := ""
	if *last || fs.NArg() == 0 {
		for i := len(list) - 1; i >= 0; i-- {
			if list[i].Status == "applied" {
				id = list[i].ID
				break
			}
		}
	} else {
		id = fs.Arg(0)
	}
	if id == "" {
		fmt.Fprintln(os.Stderr, "找不到可撤销的动作")
		return 1
	}
	entry, err := journal.Undo(id, *force)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("已撤销 %s（%s），%d 处改动已还原。\n", entry.ID, entry.Title, len(entry.Edits))
	return 0
}

func actReport(journal *optimize.Journal) int {
	list := journal.List()
	if len(list) == 0 {
		fmt.Println("没有动作记录")
		return 0
	}
	_, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	now := time.Now()
	checks := optimize.CheckApplied(journal, events, now)

	// 每个 finding 取最新一次应用。
	latest := map[string]optimize.JournalEntry{}
	for _, e := range list {
		latest[e.FindingID] = e
	}
	ids := make([]string, 0, len(latest))
	for k := range latest {
		ids = append(ids, k)
	}
	sort.Strings(ids)

	active := 0
	total := 0.0
	rows := [][]string{}
	for _, id := range ids {
		e := latest[id]
		if e.Status == "applied" {
			active++
			total += e.EstUSD
		}
		rows = append(rows, []string{id, trunc(e.Title, 34), util.Money(e.EstUSD), e.Status, e.At.Format("01/02")})
	}
	fmt.Printf("动作报告 · %d 条建议 · 生效 %d 条 · 预计节省 %s/月\n\n", len(latest), active, util.Money(total))
	render.Table(os.Stdout, []render.Column{
		{Name: "建议"}, {Name: "标题"}, {Name: "节省/月", Align: 1}, {Name: "状态"}, {Name: "应用"},
	}, rows)

	if len(checks) > 0 {
		fmt.Println("\n实测复核（应用满 3 天后判定）")
		crows := [][]string{}
		for _, c := range checks {
			crows = append(crows, []string{verdictMark(c.Verdict), c.FindingID, c.AppliedAt.Format("01/02"), c.Detail})
		}
		render.Table(os.Stdout, []render.Column{
			{Name: "判定"}, {Name: "建议"}, {Name: "应用时间"}, {Name: "实测"},
		}, crows)
	}
	return 0
}
