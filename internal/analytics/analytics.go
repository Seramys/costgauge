package analytics

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
)

// Basis 是同一口径下的一档金额与调用数。
type Basis struct {
	Calls int     `json:"calls"`
	Cost  float64 `json:"costUsd"`
}

type Summary struct {
	Cost      float64 `json:"costUsd"`
	Input     int64   `json:"inputTokens"`
	Output    int64   `json:"outputTokens"`
	CacheRead int64   `json:"cacheReadTokens"`
	Calls     int     `json:"calls"`
	Sessions  int     `json:"sessions"`
	Days      int     `json:"days"`
	AvgPerDay float64 `json:"avgPerDay"`
	CacheHit  float64 `json:"cacheHit"`
	Priced    int     `json:"priced"`
	Unpriced  int     `json:"unpriced"`

	// ListCost 是订阅平价合计（未打折的等价成本）。
	ListCost float64 `json:"listCostUsd"`
	// ByBasis 按 costBasis 拆分：recorded / calculated / estimated / included / unpriced。
	// 团队对账时「哪些是估算出来的钱」必须能一眼筛掉。
	ByBasis map[string]Basis `json:"byBasis,omitempty"`
	// IncludedCost 是订阅已覆盖部分的等价成本，Cost 里已包含它。
	IncludedCost float64 `json:"includedUsd"`
	// EstimatedCost 是估算口径部分的金额。
	EstimatedCost float64 `json:"estimatedUsd"`
	// WebSearch 是 web search 请求次数合计。
	WebSearch int64 `json:"webSearchRequests"`
}

// SummarizeAt 是 Summarize 的指针版：与值版共用一套实现。
func SummarizeAt(n int, at func(int) *model.Event) Summary {
	var s Summary
	seen := map[string]bool{}
	days := map[string]bool{}
	s.ByBasis = map[string]Basis{}
	for i := 0; i < n; i++ {
		e := at(i)
		s.Cost += e.CostUSD
		s.Input += e.Input
		s.Output += e.Output
		s.CacheRead += e.CacheRead
		s.Calls += e.CallCount()
		s.WebSearch += e.WebSearch
		if e.ListCostUSD > 0 {
			s.ListCost += e.ListCostUSD
		} else {
			s.ListCost += e.CostUSD
		}
		b := e.CostBasis
		if b == "" {
			b = "calculated"
		}
		acc := s.ByBasis[b]
		acc.Calls += e.CallCount()
		acc.Cost += e.CostUSD
		s.ByBasis[b] = acc
		switch b {
		case "included":
			s.IncludedCost += e.CostUSD
		case "estimated":
			s.EstimatedCost += e.CostUSD
		}
		if e.SessionID != "" {
			seen[e.SessionID] = true
		}
		days[e.Time.Format("2006-01-02")] = true
		if e.Priced {
			s.Priced++
		} else {
			s.Unpriced++
		}
	}
	s.Sessions = len(seen)
	s.Days = len(days)
	if s.Days > 0 {
		s.AvgPerDay = s.Cost / float64(s.Days)
	}
	totalIn := s.Input + s.CacheRead
	if totalIn > 0 {
		s.CacheHit = float64(s.CacheRead) / float64(totalIn) * 100
	}
	return s
}

// RangeFor 返回本地时区下的时间范围。label 用于展示。
func RangeFor(period string, now time.Time) (time.Time, time.Time, string) {
	loc := now.Location()
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	switch strings.ToLower(period) {
	case "today", "day":
		return startOfDay, now, "今日"
	case "week", "7d":
		offset := (int(now.Weekday()) + 6) % 7
		from := startOfDay.AddDate(0, 0, -offset)
		if period == "7d" {
			from = startOfDay.AddDate(0, 0, -6)
		}
		return from, now, "本周"
	case "30d":
		return startOfDay.AddDate(0, 0, -29), now, "30 天"
	case "month":
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc), now, "本月"
	case "lastmonth":
		first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc)
		return first.AddDate(0, -1, 0), first.Add(-time.Nanosecond), "上月"
	case "6m":
		return startOfDay.AddDate(0, -6, 0), now, "6 个月"
	case "life", "all":
		return time.Time{}, now, "全部"
	default:
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc), now, "本月"
	}
}

type Day struct {
	Date   time.Time `json:"date"`
	Cost   float64   `json:"costUsd"`
	Calls  int       `json:"calls"`
	Tokens int64     `json:"tokens"`
	Hot    bool      `json:"hot"`
}

// ByDayAt 是 ByDay 的指针版：与值版共用一套实现。
func ByDayAt(n int, at func(int) *model.Event, from, to time.Time) []Day {
	m := map[string]*Day{}
	for i := 0; i < n; i++ {
		e := at(i)
		k := e.Time.Format("2006-01-02")
		d, ok := m[k]
		if !ok {
			d = &Day{Date: time.Date(e.Time.Year(), e.Time.Month(), e.Time.Day(), 0, 0, 0, 0, e.Time.Location())}
			m[k] = d
		}
		d.Cost += e.CostUSD
		d.Calls += e.CallCount()
		d.Tokens += e.TotalTokens()
	}
	out := make([]Day, 0, len(m))
	for _, d := range m {
		out = append(out, *d)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Date.Before(out[j].Date) })
	if from.IsZero() && len(out) > 0 {
		from = out[0].Date
	}
	if len(out) > 0 {
		avg := 0.0
		for _, d := range out {
			avg += d.Cost
		}
		avg /= float64(len(out))
		for i := range out {
			out[i].Hot = out[i].Cost > avg*1.6 && out[i].Cost > 0
		}
	}
	return out
}

// Summarize 是 SummarizeAt 的值版。
func Summarize(events []model.Event) Summary {
	return SummarizeAt(len(events), func(i int) *model.Event { return &events[i] })
}

// ByDay 是 ByDayAt 的值版。
func ByDay(events []model.Event, from, to time.Time) []Day {
	return ByDayAt(len(events), func(i int) *model.Event { return &events[i] }, from, to)
}

func ForecastMonth(events []model.Event, now time.Time) float64 {
	return ForecastAt(len(events), func(i int) *model.Event { return &events[i] }, now)
}

// ForecastAt 是 ForecastMonth 的指针版：与值版共用一套实现。
func ForecastAt(n int, at func(int) *model.Event, now time.Time) float64 {
	first := time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
	next := first.AddDate(0, 1, 0)
	elapsed := now.Sub(first).Hours() / 24
	total := next.Sub(first).Hours() / 24
	if elapsed < 1 {
		elapsed = 1
	}
	sum := 0.0
	for i := 0; i < n; i++ {
		e := at(i)
		if !e.Time.Before(first) {
			sum += e.CostUSD
		}
	}
	return sum / elapsed * total
}

type BudgetStatus struct {
	Budget  config.Budget
	Spent   float64
	Percent float64
	Over    bool
	Warn    bool
	Period  string
}

func Budgets(cfg *config.Config, events []model.Event, now time.Time) []BudgetStatus {
	out := []BudgetStatus{}
	for _, b := range cfg.Budgets {
		from, to := periodRange(b.Period, now)
		spent := 0.0
		for _, e := range events {
			if e.Time.Before(from) || e.Time.After(to) {
				continue
			}
			if !matchBudget(b, e) {
				continue
			}
			spent += e.CostUSD
		}
		st := BudgetStatus{Budget: b, Spent: spent, Percent: 0, Period: b.Period}
		if b.Limit > 0 {
			st.Percent = spent / b.Limit * 100
			st.Warn = st.Percent >= b.Warn
			st.Over = st.Percent >= 100
		}
		out = append(out, st)
	}
	return out
}

func periodRange(period string, now time.Time) (time.Time, time.Time) {
	if period == "day" {
		return time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()), now
	}
	return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location()), now
}

func matchBudget(b config.Budget, e model.Event) bool {
	switch b.Scope {
	case "global":
		return true
	case "project":
		return strings.EqualFold(b.Target, e.Project)
	case "tool":
		return strings.EqualFold(b.Target, e.Tool)
	case "member":
		return strings.EqualFold(b.Target, e.DeviceID) || strings.EqualFold(b.Target, e.SessionID)
	default:
		return true
	}
}

func CheckBudget(cfg *config.Config, events []model.Event, project string, now time.Time) (BudgetStatus, bool) {
	for _, b := range cfg.Budgets {
		if b.Scope == "project" && strings.EqualFold(b.Target, project) {
			st := Budgets(cfg, events, now)
			for _, s := range st {
				if s.Budget.Target == b.Target && s.Budget.Scope == b.Scope {
					return s, s.Over
				}
			}
		}
	}
	for _, b := range cfg.Budgets {
		if b.Scope == "global" {
			for _, s := range Budgets(cfg, events, now) {
				if s.Budget.Scope == "global" {
					return s, s.Over
				}
			}
		}
	}
	return BudgetStatus{}, false
}

// Finding 是可直接执行的一条优化建议。
type Finding struct {
	ID       string
	Level    string
	Title    string
	Desc     string
	SaveUSD  float64
	Command  string
	Resolved bool
}

func Findings(events []model.Event) []Finding {
	out := []Finding{}
	if len(events) == 0 {
		return out
	}
	byModel := model.GroupBy(events, func(e model.Event) string { return e.Model })
	total := 0.0
	for _, r := range byModel {
		total += r.CostUSD
	}
	for _, r := range byModel {
		n := pricing.Normalize(r.Name)
		if strings.Contains(n, "opus") && r.Share > 12 {
			out = append(out, Finding{
				ID:      "expensive-model",
				Level:   "高",
				Title:   fmt.Sprintf("%s 占总成本 %.0f%%", r.Name, r.Share),
				Desc:    "Opus 单价约为 Sonnet 的 5 倍。补全、注释、确定性改写切到 Sonnet，复杂推理保留 Opus。团队版可用 meter policy pull 下发模型默认值。",
				SaveUSD: r.CostUSD * 0.55,
				Command: "meter policy pull",
			})
		}
	}

	sum := Summarize(events)
	if sum.CacheHit > 0 && sum.CacheHit < 60 {
		out = append(out, Finding{
			ID:      "low-cache",
			Level:   "中",
			Title:   fmt.Sprintf("缓存命中率只有 %.0f%%", sum.CacheHit),
			Desc:    "项目规则文件过长或每轮重新注入上下文，导致缓存无法复用。把稳定的规则放进 CLAUDE.md 前缀，减少动态注入。",
			SaveUSD: sum.Cost * 0.12,
			Command: "meter optimize --apply",
		})
	}

	sessions := model.Aggregate(events)
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].CostUSD > sessions[j].CostUSD })
	if len(sessions) > 0 && sessions[0].CostUSD > 20 {
		out = append(out, Finding{
			ID:      "costly-session",
			Level:   "中",
			Title:   fmt.Sprintf("最贵的一条会话花了 %s", fmt.Sprintf("$%.2f", sessions[0].CostUSD)),
			Desc:    "单条会话成本超过 $20，通常来自重复读取或长上下文。用 meter context <session> 看 token 花在哪。",
			SaveUSD: sessions[0].CostUSD * 0.35,
			Command: "meter context " + sessions[0].ID,
		})
	}

	projects := model.GroupBy(events, func(e model.Event) string { return e.Project })
	for _, p := range projects {
		if p.Share > 45 && p.CostUSD > 100 {
			out = append(out, Finding{
				ID:      "concentrated",
				Level:   "低",
				Title:   fmt.Sprintf("%s 占总成本 %.0f%%", p.Name, p.Share),
				Desc:    "支出高度集中。给这个项目单独设预算和负责人，比团队级预算更早发现异常。",
				SaveUSD: p.CostUSD * 0.08,
				Command: "meter budget add --project \"" + p.Name + "\" --limit 2600",
			})
			break
		}
	}

	if sum.Unpriced > 0 {
		out = append(out, Finding{
			ID:      "unpriced",
			Level:   "低",
			Title:   fmt.Sprintf("%d 次调用没有匹配到价格", sum.Unpriced),
			Desc:    "未知模型会被记为 $0。设置价格覆盖，否则报表会低估成本。",
			SaveUSD: 0,
			Command: "meter price set <model> --input 3 --output 15",
		})
	}
	return out
}
