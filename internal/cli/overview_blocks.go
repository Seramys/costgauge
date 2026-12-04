package cli

import (
	"fmt"
	"os"
	"sort"
	"strings"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/util"
)

// ActivityRow 是「按活动分类」的一行：花费、占比、轮次。
type ActivityRow struct {
	Activity string  `json:"activity"`
	CostUSD  float64 `json:"costUsd"`
	Share    float64 `json:"share"`
	Turns    int     `json:"turns"`
}

// ToolCallRow 是工具 / MCP / shell 命令的一行。
type ToolCallRow struct {
	Name  string  `json:"name"`
	Kind  string  `json:"kind"` // tool | mcp | shell
	Calls int     `json:"calls"`
	Share float64 `json:"share"`
}

// toolCallsJSON 是 overview --format json 里的 tools 块。
func toolCallsJSON(ev []model.Event) map[string]any {
	tools, mcp, shell := ToolCalls(ev)
	return map[string]any{"tools": tools, "mcp": mcp, "shellCommands": shell}
}

// Activities 按活动分类汇总花费。turns 以「有分类的调用」计。
func Activities(ev []model.Event) []ActivityRow {
	m := map[string]*ActivityRow{}
	total := 0.0
	for _, e := range ev {
		k := e.Category
		if k == "" {
			k = "未分类"
		}
		r, ok := m[k]
		if !ok {
			r = &ActivityRow{Activity: k}
			m[k] = r
		}
		r.CostUSD += e.CostUSD
		r.Turns++
		total += e.CostUSD
	}
	out := make([]ActivityRow, 0, len(m))
	for _, r := range m {
		if total > 0 {
			r.Share = r.CostUSD / total * 100
		}
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CostUSD > out[j].CostUSD })
	return out
}

// ToolCalls 统计核心工具、MCP server 与 shell 命令的调用次数。
// 三类各自独立计数，share 以同一类内部的合计为分母。
func ToolCalls(ev []model.Event) (tools, mcp, shell []ToolCallRow) {
	toolCount := map[string]int{}
	mcpCount := map[string]int{}
	shellCount := map[string]int{}
	for _, e := range ev {
		for _, t := range e.Tools {
			low := strings.ToLower(t)
			if strings.HasPrefix(low, "mcp__") {
				mcpCount[mcpServer(t)]++
				continue
			}
			toolCount[t]++
		}
		for _, cmd := range e.Bash {
			shellCount[shellCommand(cmd)]++
		}
	}
	return rowsOf(toolCount, "tool"), rowsOf(mcpCount, "mcp"), rowsOf(shellCount, "shell")
}

// mcpServer 从 mcp__<server>__<tool> 取 server。
func mcpServer(tool string) string {
	rest := strings.TrimPrefix(tool, "mcp__")
	if i := strings.Index(rest, "__"); i > 0 {
		return rest[:i]
	}
	return rest
}

// shellCommand 取一条 shell 命令的可执行名（去掉 env 前缀与路径）。
func shellCommand(cmd string) string {
	fields := strings.Fields(cmd)
	for _, f := range fields {
		if strings.Contains(f, "=") && !strings.HasPrefix(f, "=") {
			continue // FOO=bar 形式的环境变量前缀
		}
		if f == "sudo" || f == "env" || f == "time" {
			continue
		}
		if i := strings.LastIndexAny(f, `/\`); i >= 0 {
			f = f[i+1:]
		}
		if f != "" {
			return f
		}
	}
	return "（空）"
}

func rowsOf(m map[string]int, kind string) []ToolCallRow {
	total := 0
	for _, v := range m {
		total += v
	}
	out := make([]ToolCallRow, 0, len(m))
	for k, v := range m {
		share := 0.0
		if total > 0 {
			share = float64(v) / float64(total) * 100
		}
		out = append(out, ToolCallRow{Name: k, Kind: kind, Calls: v, Share: share})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Calls != out[j].Calls {
			return out[i].Calls > out[j].Calls
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// TopDays 返回花费最高的若干天（按成本降序）。
func TopDays(ev []model.Event, n int) []model.Row {
	rows := model.GroupBy(ev, func(e model.Event) string { return e.Time.Format("2006-01-02") })
	sort.Slice(rows, func(i, j int) bool { return rows[i].CostUSD > rows[j].CostUSD })
	if n > 0 && len(rows) > n {
		rows = rows[:n]
	}
	return rows
}

// printActivityTable 打印活动分类表。
func printActivityTable(title string, rows []ActivityRow, limit int) {
	if len(rows) == 0 {
		return
	}
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	fmt.Println("\n" + title)
	data := [][]string{}
	for _, r := range rows {
		data = append(data, []string{r.Activity, util.Money(r.CostUSD), fmt.Sprintf("%.0f%%", r.Share), fmt.Sprint(r.Turns)})
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "Activity"}, {Name: "Cost", Align: 1}, {Name: "Share", Align: 1}, {Name: "Turns", Align: 1},
	}, data)
}

// printToolTable 打印工具调用表（三张同名结构的表）。
func printToolTable(title string, rows []ToolCallRow, limit int) {
	if len(rows) == 0 {
		return
	}
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	fmt.Println("\n" + title)
	data := [][]string{}
	for _, r := range rows {
		data = append(data, []string{r.Name, fmt.Sprint(r.Calls), fmt.Sprintf("%.0f%%", r.Share)})
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "Name"}, {Name: "Calls", Align: 1}, {Name: "Share", Align: 1},
	}, data)
}

// printTopDays 打印花费最高的几天。
func printTopDays(title string, rows []model.Row, limit int) {
	if len(rows) == 0 {
		return
	}
	if limit > 0 && len(rows) > limit {
		rows = rows[:limit]
	}
	fmt.Println("\n" + title)
	data := [][]string{}
	for _, r := range rows {
		data = append(data, []string{r.Name, util.Money(r.CostUSD), fmt.Sprint(r.Calls), util.Tokens(r.Input + r.Output + r.CacheRead)})
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "Date"}, {Name: "Cost", Align: 1}, {Name: "Calls", Align: 1}, {Name: "Tokens", Align: 1},
	}, data)
}
