package render

import (
	"fmt"
	"io"
	"os"
	"strings"
	"time"
	"unicode"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/util"
)

const (
	Reset  = "\x1b[0m"
	Bold   = "\x1b[1m"
	Dim    = "\x1b[2m"
	Red    = "\x1b[31m"
	Green  = "\x1b[32m"
	Yellow = "\x1b[33m"
	Blue   = "\x1b[34m"
	Cyan   = "\x1b[36m"
	Gray   = "\x1b[90m"
)

func ColorEnabled() bool {
	if os.Getenv("NO_COLOR") != "" || strings.EqualFold(os.Getenv("TERM"), "dumb") {
		return false
	}
	info, err := os.Stdout.Stat()
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	return true
}

func paint(on bool, code, s string) string {
	if !on {
		return s
	}
	return code + s + Reset
}

type Column struct {
	Name  string
	Width int // 0 = 自动
	Align int // 0 左，1 右
}

func Table(w io.Writer, cols []Column, rows [][]string) {
	widths := make([]int, len(cols))
	for i, c := range cols {
		widths[i] = DisplayWidth(c.Name)
		if c.Width > widths[i] {
			widths[i] = c.Width
		}
	}
	for _, r := range rows {
		for i := range cols {
			if i < len(r) && DisplayWidth(r[i]) > widths[i] {
				widths[i] = DisplayWidth(r[i])
			}
		}
	}

	var b strings.Builder
	for i, c := range cols {
		b.WriteString(pad(c.Name, widths[i], c.Align))
		if i < len(cols)-1 {
			b.WriteString("  ")
		}
	}
	fmt.Fprintln(w, strings.TrimRight(b.String(), " "))

	total := 0
	for _, v := range widths {
		total += v + 2
	}
	fmt.Fprintln(w, strings.Repeat("─", total-2))

	for _, r := range rows {
		b.Reset()
		for i, c := range cols {
			cell := ""
			if i < len(r) {
				cell = r[i]
			}
			b.WriteString(pad(cell, widths[i], c.Align))
			if i < len(cols)-1 {
				b.WriteString("  ")
			}
		}
		fmt.Fprintln(w, strings.TrimRight(b.String(), " "))
	}
}

func pad(s string, width, align int) string {
	gap := width - DisplayWidth(s)
	if gap <= 0 {
		return s
	}
	if align == 1 {
		return strings.Repeat(" ", gap) + s
	}
	return s + strings.Repeat(" ", gap)
}

// DisplayWidth 按东亚宽字符计 2 列，用于中文对齐。
func DisplayWidth(s string) int {
	w := 0
	for _, r := range s {
		w += RuneWidth(r)
	}
	return w
}

func RuneWidth(r rune) int {
	if r == 0 {
		return 0
	}
	if unicode.Is(unicode.Mn, r) || unicode.Is(unicode.Me, r) || unicode.Is(unicode.Cf, r) {
		return 0
	}
	if r < 0x1100 {
		return 1
	}
	switch {
	case r <= 0x115F,
		r == 0x2329, r == 0x232A,
		r >= 0x2E80 && r <= 0xA4CF && r != 0x303F,
		r >= 0xAC00 && r <= 0xD7A3,
		r >= 0xF900 && r <= 0xFAFF,
		r >= 0xFE10 && r <= 0xFE19,
		r >= 0xFE30 && r <= 0xFE6F,
		r >= 0xFF00 && r <= 0xFF60,
		r >= 0xFFE0 && r <= 0xFFE6,
		r >= 0x1F300 && r <= 0x1F64F,
		r >= 0x1F900 && r <= 0x1F9FF,
		r >= 0x20000 && r <= 0x3FFFD:
		return 2
	}
	return 1
}

func Bar(percent float64, width int) string {
	if width < 1 {
		width = 10
	}
	if percent < 0 {
		percent = 0
	}
	if percent > 100 {
		percent = 100
	}
	filled := int(percent / 100 * float64(width))
	return strings.Repeat("█", filled) + strings.Repeat("░", width-filled)
}

func Spark(values []float64) string {
	levels := []rune{'▁', '▂', '▃', '▄', '▅', '▆', '▇', '█'}
	if len(values) == 0 {
		return ""
	}
	max := 0.0
	for _, v := range values {
		if v > max {
			max = v
		}
	}
	if max == 0 {
		return strings.Repeat("▁", len(values))
	}
	var b strings.Builder
	for _, v := range values {
		idx := int(v / max * 7)
		if idx < 0 {
			idx = 0
		}
		if idx > 7 {
			idx = 7
		}
		b.WriteRune(levels[idx])
	}
	return b.String()
}

type DashData struct {
	Team       string
	User       string
	Period     string
	Summary    analytics.Summary
	Budget     float64
	Forecast   float64
	Days       []analytics.Day
	Projects   []model.Row
	Models     []model.Row
	Tools      []model.Row
	Sessions   []model.Session
	Findings   int
	Linked     bool
	ServerURL  string
	LastSync   time.Time
	DeviceName string
}

func Dashboard(w io.Writer, d DashData, color bool) {
	line := strings.Repeat("─", 74)
	title := "Meter"
	if d.Team != "" {
		title += " · " + d.Team
	}
	fmt.Fprintln(w, paint(color, Bold, title)+"   "+paint(color, Gray, "AI 成本 · 只读元数据"))
	fmt.Fprintln(w, paint(color, Gray, line))

	cost := util.Money(d.Summary.Cost)
	fmt.Fprintf(w, "%s %s   %s   %s\n",
		paint(color, Gray, d.Period),
		paint(color, Bold, cost),
		paint(color, Gray, fmt.Sprintf("%d calls · %d sessions · %s tokens",
			d.Summary.Calls, d.Summary.Sessions, util.Tokens(d.Summary.Input+d.Summary.Output+d.Summary.CacheRead))),
		paint(color, Gray, fmt.Sprintf("cache %.0f%%", d.Summary.CacheHit)))

	if d.Budget > 0 {
		p := d.Summary.Cost / d.Budget * 100
		col := Green
		if p >= 80 {
			col = Yellow
		}
		if p >= 100 {
			col = Red
		}
		fmt.Fprintf(w, "预算 %s  %s %s\n",
			paint(color, Bold, util.Money(d.Budget)),
			paint(color, col, Bar(p, 24)),
			paint(color, col, fmt.Sprintf("%.0f%%", p)))
		if d.Forecast > 0 {
			extra := ""
			if d.Forecast > d.Budget {
				extra = paint(color, Red, fmt.Sprintf("  预计超支 %s", util.Money(d.Forecast-d.Budget)))
			}
			fmt.Fprintf(w, "预计月底 %s%s\n", paint(color, Bold, util.Money(d.Forecast)), extra)
		}
	}

	if len(d.Days) > 1 {
		vals := make([]float64, 0, len(d.Days))
		for _, day := range d.Days {
			vals = append(vals, day.Cost)
		}
		fmt.Fprintln(w, paint(color, Gray, line))
		fmt.Fprintf(w, "%s  %s\n", paint(color, Gray, "每日支出"), paint(color, Cyan, Spark(vals)))
		// 最近 7 天
		start := len(d.Days) - 7
		if start < 0 {
			start = 0
		}
		for _, day := range d.Days[start:] {
			fmt.Fprintf(w, "  %s  %s  %s\n",
				paint(color, Gray, day.Date.Format("01/02")),
				paint(color, colorForDay(color, day), Bar(safePct(day.Cost, maxDay(d.Days)), 20)),
				paint(color, Gray, util.Money(day.Cost)))
		}
	}

	section := func(name string, rows []model.Row, limit int) {
		if len(rows) == 0 {
			return
		}
		fmt.Fprintln(w, paint(color, Gray, line))
		fmt.Fprintf(w, "%s\n", paint(color, Bold, name))
		if limit > 0 && len(rows) > limit {
			rows = rows[:limit]
		}
		for _, r := range rows {
			fmt.Fprintf(w, "  %s %10s  %s  %s\n",
				pad(truncate(r.Name, 18), 18, 0), util.Money(r.CostUSD),
				paint(color, Gray, Bar(r.Share*2, 12)),
				paint(color, Gray, fmt.Sprintf("%.0f%%", r.Share)))
		}
	}
	section("项目", sortRows(d.Projects), 5)
	section("模型", sortRows(d.Models), 4)
	section("工具", sortRows(d.Tools), 4)

	if len(d.Sessions) > 0 {
		fmt.Fprintln(w, paint(color, Gray, line))
		fmt.Fprintf(w, "%s\n", paint(color, Bold, "最贵的会话"))
		for i, s := range d.Sessions {
			if i >= 3 {
				break
			}
			fmt.Fprintf(w, "  %s %s %s %8s  %s\n",
				pad(shortID(s.ID), 10, 0), pad(truncate(s.Project, 18), 18, 0), pad(truncate(strings.Join(s.Models, ","), 14), 14, 0),
				util.Money(s.CostUSD), paint(color, Gray, s.Start.Format("01/02 15:04")))
		}
	}

	fmt.Fprintln(w, paint(color, Gray, line))
	status := paint(color, Green, "● 已连接")
	if !d.Linked {
		status = paint(color, Yellow, "○ 本地模式 · 未接入团队")
	}
	fmt.Fprintf(w, "%s  %s  %s\n", status,
		paint(color, Gray, fmt.Sprintf("设备 %s", d.DeviceName)),
		paint(color, Gray, fmt.Sprintf("建议 %d 条", d.Findings)))
	fmt.Fprintln(w, paint(color, Gray, "[1-6] 周期  [←/→] 切换  [r] 刷新  [q] 退出"))
}

func colorForDay(color bool, d analytics.Day) string {
	if d.Hot {
		return Red
	}
	return Cyan
}

func maxDay(days []analytics.Day) float64 {
	m := 0.0
	for _, d := range days {
		if d.Cost > m {
			m = d.Cost
		}
	}
	if m == 0 {
		m = 1
	}
	return m
}

func safePct(v, max float64) float64 {
	if max == 0 {
		return 0
	}
	return v / max * 100
}

func sortRows(rows []model.Row) []model.Row {
	out := make([]model.Row, len(rows))
	copy(out, rows)
	for i := 0; i < len(out); i++ {
		for j := i + 1; j < len(out); j++ {
			if out[j].CostUSD > out[i].CostUSD {
				out[i], out[j] = out[j], out[i]
			}
		}
	}
	return out
}

func truncate(s string, n int) string {
	if DisplayWidth(s) <= n {
		return s
	}
	w := 0
	var b strings.Builder
	for _, r := range s {
		rw := RuneWidth(r)
		if w+rw > n-1 {
			break
		}
		w += rw
		b.WriteRune(r)
	}
	b.WriteString("…")
	return b.String()
}

func shortID(id string) string {
	if len(id) <= 18 {
		return id
	}
	return id[:18]
}
