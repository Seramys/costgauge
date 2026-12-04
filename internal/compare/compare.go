// Package compare 做确定性对比：A 是参照期，B 是被分析期，所有差值一律 B − A。
//
// 两个口径：
//   - 周期对比（periods）：总成本/调用/会话/各类 token 的绝对与相对变化，
//     再按每天、每 100 次调用归一化，并按项目/模型列出最大变动项（movers）。
//   - 队列对比（cohorts）：只取「编辑轮」观测，比较两个模型的成本分位
//     （P50/P90/均值）、一次成型率与重试率，并给出可复现的观测列表。
//
// 所有数字都从完整事件集合算，不做抽样、不剔除离群值、不自动评「谁赢」。
package compare

import (
	"sort"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

// Metrics 是一期内的总量。
type Metrics struct {
	Cost      float64 `json:"costUsd"`
	Calls     int     `json:"apiCalls"`
	Sessions  int     `json:"sessions"`
	Days      int     `json:"days"`
	Input     int64   `json:"inputTokens"`
	Output    int64   `json:"outputTokens"`
	CacheRead int64   `json:"cacheReadTokens"`
	CacheWrite int64 `json:"cacheWriteTokens"`
	Estimated float64 `json:"estimatedCostUsd"`
}

// Delta 是一个指标的 B − A。
type Delta struct {
	Metric string  `json:"metric"`
	A      float64 `json:"a"`
	B      float64 `json:"b"`
	Abs    float64 `json:"abs"`
	// Rel 是相对变化（%）。A 为 0 时是 nil —— 显示「—」，绝不编造。
	Rel *float64 `json:"rel,omitempty"`
	// Note 标注「新出现」「本周期未使用」等情况。
	Note string `json:"note,omitempty"`
}

// Mover 是一个维度上的变动项。
type Mover struct {
	Dimension string  `json:"dimension"` // project | model
	Key       string  `json:"key"`
	A         float64 `json:"a"`
	B         float64 `json:"b"`
	Abs       float64 `json:"abs"`
	Rel       *float64 `json:"rel,omitempty"`
	Note      string   `json:"note,omitempty"`
}

// DayPoint 是归一化后的逐日成本；两期按「第 N 天」对齐，不按日期对齐。
type DayPoint struct {
	Index int     `json:"index"`
	DateA string  `json:"dateA,omitempty"`
	DateB string  `json:"dateB,omitempty"`
	A     float64 `json:"a"`
	B     float64 `json:"b"`
}

// PeriodReport 是周期对比结果。
type PeriodReport struct {
	LabelA string `json:"labelA"`
	LabelB string `json:"labelB"`
	FromA  string `json:"fromA"`
	ToA    string `json:"toA"`
	FromB  string `json:"fromB"`
	ToB    string `json:"toB"`
	DaysA  int    `json:"daysA"`
	DaysB  int    `json:"daysB"`
	// Overlap 说明两期是否有重叠日期（重叠的日期两边都算）。
	Overlap bool `json:"overlap"`
	// SameDuration 说明两期天数是否相同。
	SameDuration bool `json:"sameDuration"`

	A Metrics `json:"a"`
	B Metrics `json:"b"`

	Totals     []Delta `json:"totals"`
	Normalized []Delta `json:"normalized"`
	Movers     struct {
		Projects []Mover `json:"projects"`
		Models   []Mover `json:"models"`
	} `json:"movers"`
	Daily []DayPoint `json:"daily"`

	Notes []string `json:"notes,omitempty"`
}

// Options 是两期共用的过滤条件。
type Options struct {
	Provider string
	Projects []string
	Exclude  []string
}

// Apply 按过滤条件筛事件。
func (o Options) Apply(events []model.Event) []model.Event {
	out := make([]model.Event, 0, len(events))
	for _, e := range events {
		if o.Provider != "" && !equalFold(e.Tool, o.Provider) {
			continue
		}
		if len(o.Projects) > 0 && !matchAny(e.Project, o.Projects) {
			continue
		}
		if len(o.Exclude) > 0 && matchAny(e.Project, o.Exclude) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// ComparePeriods 比较两期。
func ComparePeriods(eventsA, eventsB []model.Event, labelA, labelB string, fromA, toA, fromB, toB time.Time) PeriodReport {
	rep := PeriodReport{
		LabelA: labelA, LabelB: labelB,
		FromA: fmtDate(fromA), ToA: fmtDate(toA),
		FromB: fmtDate(fromB), ToB: fmtDate(toB),
	}
	rep.DaysA = daySpan(fromA, toA, eventsA)
	rep.DaysB = daySpan(fromB, toB, eventsB)
	rep.SameDuration = rep.DaysA == rep.DaysB
	rep.Overlap = rangesOverlap(fromA, toA, fromB, toB)
	rep.A = summarize(eventsA, rep.DaysA)
	rep.B = summarize(eventsB, rep.DaysB)

	rep.Totals = []Delta{
		moneyDelta("总成本", rep.A.Cost, rep.B.Cost),
		intDelta("API 调用", rep.A.Calls, rep.B.Calls),
		intDelta("会话", rep.A.Sessions, rep.B.Sessions),
		intDelta("输入 token", int(rep.A.Input), int(rep.B.Input)),
		intDelta("输出 token", int(rep.A.Output), int(rep.B.Output)),
		intDelta("缓存读 token", int(rep.A.CacheRead), int(rep.B.CacheRead)),
		intDelta("缓存写 token", int(rep.A.CacheWrite), int(rep.B.CacheWrite)),
		moneyDelta("估算成本", rep.A.Estimated, rep.B.Estimated),
	}

	// 归一化：每天、每 100 次调用。分母是各期自己的天数/调用数，
	// 分母为 0 时给 nil（显示「—」），不是 0。
	rep.Normalized = []Delta{
		perDayDelta("每天成本", rep.A.Cost, rep.B.Cost, rep.DaysA, rep.DaysB),
		perDayDelta("每天调用", float64(rep.A.Calls), float64(rep.B.Calls), rep.DaysA, rep.DaysB),
		per100Delta("每 100 次调用成本", rep.A.Cost, rep.B.Cost, rep.A.Calls, rep.B.Calls),
		per100Delta("每 100 次调用 token", float64(rep.A.Input+rep.A.Output), float64(rep.B.Input+rep.B.Output), rep.A.Calls, rep.B.Calls),
	}

	rep.Movers.Projects = movers("project", groupCost(eventsA, byProject), groupCost(eventsB, byProject))
	rep.Movers.Models = movers("model", groupCost(eventsA, byModel), groupCost(eventsB, byModel))
	rep.Daily = dailyPairs(eventsA, fromA, eventsB, fromB)

	if !rep.SameDuration {
		rep.Notes = append(rep.Notes,
			"两期天数不同（A "+itoa(rep.DaysA)+" 天，B "+itoa(rep.DaysB)+" 天）：绝对差值会被时长差异放大，优先看「每天」归一化。")
	}
	if rep.Overlap {
		rep.Notes = append(rep.Notes,
			"两期日期有重叠：重叠日期在 A、B 两侧各算一次，差值不代表真实变化。")
	}
	return rep
}

func summarize(events []model.Event, days int) Metrics {
	var m Metrics
	seen := map[string]bool{}
	for _, e := range events {
		m.Cost += e.CostUSD
		m.Calls++
		m.Input += e.Input
		m.Output += e.Output
		m.CacheRead += e.CacheRead
		m.CacheWrite += e.CacheWrite
		if e.CostBasis == "estimated" {
			m.Estimated += e.CostUSD
		}
		if e.SessionID != "" {
			seen[e.SessionID] = true
		}
	}
	m.Sessions = len(seen)
	m.Days = days
	return m
}

// daySpan 返回一期覆盖的天数。优先用日期区间，区间缺失时按事件推算。
func daySpan(from, to time.Time, events []model.Event) int {
	if !from.IsZero() && !to.IsZero() {
		d := int(to.Sub(from).Hours()/24) + 1
		if d < 1 {
			d = 1
		}
		return d
	}
	if len(events) == 0 {
		return 0
	}
	seen := map[string]bool{}
	for _, e := range events {
		seen[e.Time.Format("2006-01-02")] = true
	}
	return len(seen)
}

func rangesOverlap(a1, a2, b1, b2 time.Time) bool {
	if a1.IsZero() || a2.IsZero() || b1.IsZero() || b2.IsZero() {
		return false
	}
	return !a2.Before(b1) && !b2.Before(a1)
}

func dailyPairs(eventsA []model.Event, fromA time.Time, eventsB []model.Event, fromB time.Time) []DayPoint {
	da := byDate(eventsA)
	db := byDate(eventsB)
	n := len(da)
	if len(db) > n {
		n = len(db)
	}
	if n == 0 {
		return nil
	}
	// 按日期排序后按「第 N 天」对齐。
	keysA := sortedKeys(da)
	keysB := sortedKeys(db)
	out := make([]DayPoint, 0, n)
	for i := 0; i < n; i++ {
		p := DayPoint{Index: i + 1}
		if i < len(keysA) {
			p.DateA = keysA[i]
			p.A = da[keysA[i]]
		}
		if i < len(keysB) {
			p.DateB = keysB[i]
			p.B = db[keysB[i]]
		}
		out = append(out, p)
	}
	return out
}

func byDate(events []model.Event) map[string]float64 {
	m := map[string]float64{}
	for _, e := range events {
		m[e.Time.Format("2006-01-02")] += e.CostUSD
	}
	return m
}

func sortedKeys(m map[string]float64) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func groupCost(events []model.Event, key func(model.Event) string) map[string]float64 {
	m := map[string]float64{}
	for _, e := range events {
		k := key(e)
		if k == "" {
			k = "未归类"
		}
		m[k] += e.CostUSD
	}
	return m
}

func byProject(e model.Event) string { return e.Project }
func byModel(e model.Event) string   { return e.Model }

// movers 返回按绝对变动排序的变动项，最多 5 条，并标注新出现/未使用。
func movers(dim string, a, b map[string]float64) []Mover {
	keys := map[string]bool{}
	for k := range a {
		keys[k] = true
	}
	for k := range b {
		keys[k] = true
	}
	out := []Mover{}
	for k := range keys {
		va, vb := a[k], b[k]
		m := Mover{Dimension: dim, Key: k, A: va, B: vb, Abs: vb - va}
		switch {
		case va == 0 && vb > 0:
			m.Note = "本周期新增"
		case vb == 0 && va > 0:
			m.Note = "本周期未使用"
		default:
			if va > 0 {
				rel := (vb - va) / va * 100
				m.Rel = &rel
			}
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		ai, aj := abs(out[i].Abs), abs(out[j].Abs)
		if ai == aj {
			return out[i].Key < out[j].Key
		}
		return ai > aj
	})
	if len(out) > 5 {
		out = out[:5]
	}
	return out
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

func moneyDelta(name string, a, b float64) Delta {
	d := Delta{Metric: name, A: a, B: b, Abs: b - a}
	if a > 0 {
		rel := (b - a) / a * 100
		d.Rel = &rel
	}
	return d
}

func intDelta(name string, a, b int) Delta { return moneyDelta(name, float64(a), float64(b)) }

func perDayDelta(name string, a, b float64, daysA, daysB int) Delta {
	if daysA == 0 || daysB == 0 {
		return Delta{Metric: name, A: a, B: b, Abs: b - a}
	}
	return moneyDelta(name, a/float64(daysA), b/float64(daysB))
}

func per100Delta(name string, a, b float64, callsA, callsB int) Delta {
	if callsA == 0 || callsB == 0 {
		return Delta{Metric: name, A: a, B: b, Abs: b - a, Note: "一期没有调用，无法按次归一化"}
	}
	return moneyDelta(name, a/float64(callsA)*100, b/float64(callsB)*100)
}

func fmtDate(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02")
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	buf := [20]byte{}
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

func equalFold(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := 0; i < len(a); i++ {
		ca, cb := a[i], b[i]
		if 'A' <= ca && ca <= 'Z' {
			ca += 32
		}
		if 'A' <= cb && cb <= 'Z' {
			cb += 32
		}
		if ca != cb {
			return false
		}
	}
	return true
}

func matchAny(project string, patterns []string) bool {
	lp := lower(project)
	for _, p := range patterns {
		if p != "" && contains(lp, lower(p)) {
			return true
		}
	}
	return false
}

func lower(s string) string {
	b := []byte(s)
	for i := range b {
		if 'A' <= b[i] && b[i] <= 'Z' {
			b[i] += 32
		}
	}
	return string(b)
}

func contains(s, sub string) bool {
	if len(sub) > len(s) {
		return false
	}
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
