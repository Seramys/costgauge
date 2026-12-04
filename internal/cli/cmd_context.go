package cli

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"

	ctxpkg "github.com/meter-dev/meter/internal/context"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/util"
)

func cmdContext(args []string) int {
	fs := flag.NewFlagSet("context", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "输出 JSON")
	top := fs.Int("top", 0, "只看前 N 个内容块（0 = 全部）")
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
	// 会话浏览器与逐轮明细都遵守同一套筛选（provider/project/exclude/identity）。
	events = f.apply(events)
	sessions := model.Aggregate(events)
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].CostUSD > sessions[j].CostUSD })

	if fs.NArg() == 0 {
		fmt.Println("选择一个会话：meter context <session-id>（下面是成本最高的 10 条）")
		fmt.Println()
		rows := [][]string{}
		for i, s := range sessions {
			if i >= 10 {
				break
			}
			rows = append(rows, []string{short(s.ID), trunc(s.Project, 20), s.Tool, strings.Join(s.Models, ","), util.Money(s.CostUSD)})
		}
		render.Table(os.Stdout, []render.Column{{Name: "会话"}, {Name: "项目"}, {Name: "工具"}, {Name: "模型"}, {Name: "成本", Align: 1}}, rows)
		return 0
	}

	key := fs.Arg(0)
	var target *model.Session
	for i := range sessions {
		if sessions[i].ID == key || strings.HasPrefix(sessions[i].ID, key) {
			target = &sessions[i]
			break
		}
	}
	if target == nil {
		fmt.Fprintf(os.Stderr, "没有找到会话 %q\n", key)
		return 1
	}

	// 逐轮明细：本会话的事件 + 去重后的源文件。
	measured := ctxpkg.Measured{}
	files := []string{}
	seenFile := map[string]bool{}
	models := []string{}
	for _, e := range events {
		if e.SessionID != target.ID {
			continue
		}
		measured.Input += e.Input
		measured.CacheRead += e.CacheRead
		measured.CacheWrite += e.CacheWrite
		measured.Output += e.Output
		measured.Calls++
		if e.SourceFile != "" && !seenFile[e.SourceFile] && strings.HasSuffix(strings.ToLower(e.SourceFile), ".jsonl") {
			seenFile[e.SourceFile] = true
			files = append(files, e.SourceFile)
		}
		if !containsStr(models, e.Model) {
			models = append(models, e.Model)
		}
	}

	tree := ctxpkg.Build(target.ID, target.Project, models, files, measured)
	residual := ctxpkg.Residual(tree)

	if *jsonOut {
		printJSON(map[string]any{
			"session":  tree,
			"residual": residual,
			"totals": map[string]any{
				"contextTokens": tree.ContextTokens,
				"inputTokens":   measured.Input,
				"cacheRead":     measured.CacheRead,
				"cacheWrite":    measured.CacheWrite,
				"outputTokens":  measured.Output,
				"calls":         measured.Calls,
			},
		})
		return 0
	}

	printContextTree(tree, residual, *top)
	return 0
}

func printContextTree(t ctxpkg.Tree, residual ctxpkg.Node, top int) {
	fmt.Printf("Session %s\n", t.SessionID)
	fmt.Printf("  project  %s\n", t.Project)
	fmt.Printf("  models   %s\n", strings.Join(t.Models, ", "))
	fmt.Printf("  测得     input %s · cache-read %s · cache-write %s · output %s · %d 次调用\n",
		util.Tokens(t.Measured.Input), util.Tokens(t.Measured.CacheRead),
		util.Tokens(t.Measured.CacheWrite), util.Tokens(t.Measured.Output), t.Measured.Calls)
	fmt.Printf("  上下文   %s tokens（input + cache-read + cache-write）\n", util.Tokens(t.ContextTokens))

	if len(t.Nodes) == 0 {
		fmt.Printf("\n%s\n", t.Note)
		return
	}

	nodes := append([]ctxpkg.Node{}, t.Nodes...)
	if residual.Tokens > 0 {
		nodes = append(nodes, residual)
	}
	sort.SliceStable(nodes, func(i, j int) bool { return nodes[i].Tokens > nodes[j].Tokens })
	shown := nodes
	if top > 0 && len(shown) > top {
		shown = shown[:top]
	}

	fmt.Println("\n上下文构成")
	rows := [][]string{}
	for _, n := range shown {
		share := fmt.Sprintf("%.1f%%", n.Share)
		bar := render.Bar(n.Share, 18)
		calls := ""
		if n.Calls > 0 {
			calls = fmt.Sprint(n.Calls)
		}
		rows = append(rows, []string{n.Name, util.Tokens(n.Tokens), share, bar, calls})
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "块"}, {Name: "Tokens", Align: 1}, {Name: "占比", Align: 1}, {Name: ""}, {Name: "次数", Align: 1},
	}, rows)

	if len(t.Nodes) > 0 && t.Scale > 0 && t.Scale != 1 {
		fmt.Printf("\n估算缩放 ×%.2f（内容块字符/4 → 测得 %s）\n", t.Scale, util.Tokens(t.ContextTokens))
	}
	if residual.Tokens > 0 {
		fmt.Printf("推断项 %s：%s\n", util.Tokens(residual.Tokens), residual.Note)
	}
	fmt.Printf("\n%s\n", t.Note)
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}
