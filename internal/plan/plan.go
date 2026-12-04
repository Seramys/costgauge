// Package plan 做订阅计划追踪：我这个月买了多少钱的订阅，按 API 等价成本
// 已经用掉多少，是否已经「用回本」，以及月底预计会走到哪。
//
// 与 codeburn 的 plan-usage 对齐：
//   - 按 provider 分别追踪，周期从 resetDay 起算；
//   - Copilot 按积分（AI credits）而不是 token 价；
//   - 给出 projectedMonthUsd（用最近 7 天日成本中位数外推）；
//   - under / near(≥80%) / over(>100%) 三档。
package plan

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/model"
)

// NearThreshold 是「接近超额」的百分比阈值。
const NearThreshold = 80.0

// Status 三档：under / near / over。
type Status string

const (
	StatusUnder Status = "under"
	StatusNear  Status = "near"
	StatusOver  Status = "over"
)

// Usage 是一个 provider 计划在当期内的用量。
type Usage struct {
	Plan              config.Plan `json:"plan"`
	PeriodStart       time.Time   `json:"periodStart"`
	PeriodEnd         time.Time   `json:"periodEnd"`
	SpentAPIUSD       float64     `json:"spentApiEquivalentUsd"`
	BudgetUSD         float64     `json:"budgetUsd"`
	PercentUsed       float64     `json:"percentUsed"`
	Status            Status      `json:"status"`
	ProjectedMonthUSD float64     `json:"projectedMonthUsd"`
	DaysUntilReset    int         `json:"daysUntilReset"`
	Calls             int         `json:"calls"`

	// 订阅「用回本」视角：API 等价成本减去月费。
	// 正数表示这个月靠订阅省下的钱（订阅划算），负数表示还没用回本。
	NetValueUSD float64 `json:"netValueUsd"`

	// 口径构成，团队对账时要能一眼看出钱是怎么来的。
	CalculatedUSD float64 `json:"calculatedUsd"`
	EstimatedUSD  float64 `json:"estimatedUsd"`
	IncludedUSD   float64 `json:"includedUsd"`
	UnpricedCalls int     `json:"unpricedCalls"`

	// Copilot 积分口径（仅 copilot 计划）。
	SpentCredits  float64 `json:"spentCredits,omitempty"`
	BudgetCredits float64 `json:"budgetCredits,omitempty"`
}

// Preset 是内置订阅预设。价格取公开标价（2026 年）。
type Preset struct {
	ID         string
	Name       string
	Provider   string
	MonthlyUSD float64
	Credits    float64
}

// Presets 与 codeburn 的 PRESET_PLANS 对齐；Copilot 按官方积分额度
// （Pro 1500 / Pro+ 7000 / Max 20000，每积分 $0.01）折算成美元预算。
var Presets = []Preset{
	{ID: "claude-pro", Name: "Claude Pro", Provider: "claude", MonthlyUSD: 20},
	{ID: "claude-max-5x", Name: "Claude Max 5x", Provider: "claude", MonthlyUSD: 100},
	{ID: "claude-max", Name: "Claude Max 20x", Provider: "claude", MonthlyUSD: 200},
	{ID: "cursor-pro", Name: "Cursor Pro", Provider: "cursor", MonthlyUSD: 20},
	{ID: "supergrok", Name: "SuperGrok", Provider: "grok", MonthlyUSD: 30},
	{ID: "supergrok-heavy", Name: "SuperGrok Heavy", Provider: "grok", MonthlyUSD: 300},
	{ID: "copilot-pro", Name: "Copilot Pro", Provider: "copilot", MonthlyUSD: 15, Credits: 1500},
	{ID: "copilot-pro-plus", Name: "Copilot Pro+", Provider: "copilot", MonthlyUSD: 70, Credits: 7000},
	{ID: "copilot-max", Name: "Copilot Max", Provider: "copilot", MonthlyUSD: 200, Credits: 20000},
	{ID: "google-ai-pro", Name: "Google AI Pro", Provider: "antigravity", MonthlyUSD: 19.99},
	{ID: "google-ai-ultra-5x", Name: "Google AI Ultra 5x", Provider: "antigravity", MonthlyUSD: 99.99},
	{ID: "google-ai-ultra-20x", Name: "Google AI Ultra 20x", Provider: "antigravity", MonthlyUSD: 199.99},
}

// LookupPreset 按 id 找预设（大小写不敏感）。
func LookupPreset(id string) (Preset, bool) {
	l := strings.ToLower(strings.TrimSpace(id))
	for _, p := range Presets {
		if p.ID == l {
			return p, true
		}
	}
	return Preset{}, false
}

// Providers 是计划支持的 provider 列表。
var Providers = []string{"all", "claude", "codex", "cursor", "copilot", "antigravity", "grok"}

// IsProvider 判断字符串是不是合法 provider。
func IsProvider(v string) bool {
	l := strings.ToLower(strings.TrimSpace(v))
	for _, p := range Providers {
		if p == l {
			return true
		}
	}
	return false
}

// toolsForProvider 把一个 provider 映射到事件里的 Tool 集合。
// 订阅是按厂商买的，一个 provider 可能对应多个本地工具。
func toolsForProvider(provider string) map[string]bool {
	switch strings.ToLower(provider) {
	case "claude":
		return map[string]bool{"claude": true, "openclaude": true}
	case "codex":
		return map[string]bool{"codex": true}
	case "cursor":
		return map[string]bool{"cursor": true, "cursor-agent": true}
	case "copilot":
		return map[string]bool{"copilot": true}
	case "antigravity":
		return map[string]bool{"antigravity": true, "gemini": true}
	case "grok":
		return map[string]bool{"grok-bot": true, "grok-build": true}
	default:
		return nil
	}
}

// Matches 判断一条事件是否计入该计划。
func Matches(plan config.Plan, e model.Event) bool {
	if strings.EqualFold(plan.Provider, "all") || plan.Provider == "" {
		return true
	}
	set := toolsForProvider(plan.Provider)
	if set == nil {
		// 未识别的 provider 退化成按 Provider 字段匹配（anthropic/openai/google…）。
		return strings.EqualFold(e.Provider, plan.Provider)
	}
	return set[e.Tool]
}

// ClampResetDay 把 resetDay 夹到 1–28，避免月份长度问题。
func ClampResetDay(d int) int {
	if d < 1 {
		return 1
	}
	if d > 28 {
		return 28
	}
	return d
}

// PeriodFromResetDay 返回包含 today 的计费周期。
func PeriodFromResetDay(resetDay int, today time.Time) (time.Time, time.Time) {
	day := ClampResetDay(resetDay)
	y, m, _ := today.Date()
	loc := today.Location()
	if today.Day() >= day {
		return time.Date(y, m, day, 0, 0, 0, 0, loc),
			time.Date(y, m+1, day, 0, 0, 0, 0, loc)
	}
	return time.Date(y, m-1, day, 0, 0, 0, 0, loc),
		time.Date(y, m, day, 0, 0, 0, 0, loc)
}

func dayIndex(t time.Time) int {
	y, m, d := t.Date()
	return int(time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Unix() / 86400)
}

func diffDays(from, to time.Time) int { return dayIndex(to) - dayIndex(from) }

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	s := append([]float64(nil), v...)
	sort.Float64s(s)
	mid := len(s) / 2
	if len(s)%2 == 0 {
		return (s[mid-1] + s[mid]) / 2
	}
	return s[mid]
}

// listCost 取订阅平价：优先 ListCostUSD（未打折的等价成本），否则 CostUSD。
func listCost(e model.Event) float64 {
	if e.ListCostUSD > 0 {
		return e.ListCostUSD
	}
	return e.CostUSD
}

// Compute 计算一个计划在 today 当期的用量。
func Compute(p config.Plan, events []model.Event, today time.Time) Usage {
	start, end := PeriodFromResetDay(p.ResetDay, today)
	u := Usage{Plan: p, PeriodStart: start, PeriodEnd: end, BudgetUSD: p.MonthlyUSD}
	u.DaysUntilReset = diffDays(today, end)
	if u.DaysUntilReset < 0 {
		u.DaysUntilReset = 0
	}

	dayCost := map[string]float64{}
	for _, e := range events {
		if !Matches(p, e) {
			continue
		}
		if e.Time.Before(start) || e.Time.After(today) {
			continue
		}
		u.Calls++
		c := listCost(e)
		u.SpentAPIUSD += c
		switch e.CostBasis {
		case "estimated":
			u.EstimatedUSD += c
		case "included":
			u.IncludedUSD += c
		case "unpriced":
			u.UnpricedCalls++
			u.CalculatedUSD += c
		default:
			u.CalculatedUSD += c
		}
		dayCost[e.Time.Format("2006-01-02")] += c
	}

	if u.BudgetUSD > 0 {
		u.PercentUsed = u.SpentAPIUSD / u.BudgetUSD * 100
	}
	u.Status = statusFor(u.PercentUsed)
	u.NetValueUSD = u.SpentAPIUSD - u.BudgetUSD
	u.ProjectedMonthUSD = projectEnd(dayCost, start, end, today, u.SpentAPIUSD)

	if strings.EqualFold(p.Provider, "copilot") && p.Credits > 0 {
		u.BudgetCredits = p.Credits
		// Copilot 事件按 AIU 记 cost（1e9 nano AIU = 1 credit，$0.01）。
		u.SpentCredits = u.SpentAPIUSD / 0.01
	}
	return u
}

func statusFor(pct float64) Status {
	switch {
	case pct > 100:
		return StatusOver
	case pct >= NearThreshold:
		return StatusNear
	default:
		return StatusUnder
	}
}

// projectEnd 用最近 7 个已过日的中位日成本外推月底。
func projectEnd(dayCost map[string]float64, start, end, today time.Time, spent float64) float64 {
	elapsed := diffDays(start, today) + 1
	if elapsed < 1 {
		elapsed = 1
	}
	daily := make([]float64, 0, elapsed)
	for i := 0; i < elapsed; i++ {
		d := start.AddDate(0, 0, i)
		daily = append(daily, dayCost[d.Format("2006-01-02")])
	}
	tail := daily
	if len(tail) > 7 {
		tail = tail[len(tail)-7:]
	}
	remaining := diffDays(today, end) - 1
	if remaining < 0 {
		remaining = 0
	}
	return spent + median(tail)*float64(remaining)
}

// Active 返回配置里所有生效的计划（月费 > 0）。
// 与 codeburn 一致：一旦存在具体 provider 的计划，聚合的 all 计划不再参与，
// 避免超额行重复计算。
func Active(plans []config.Plan) []config.Plan {
	out := make([]config.Plan, 0, len(plans))
	hasSpecific := false
	for _, p := range plans {
		if p.MonthlyUSD > 0 && !strings.EqualFold(p.Provider, "all") {
			hasSpecific = true
			break
		}
	}
	for _, p := range plans {
		if p.MonthlyUSD <= 0 {
			continue
		}
		if hasSpecific && strings.EqualFold(p.Provider, "all") {
			continue
		}
		out = append(out, p)
	}
	return out
}

// ComputeAll 计算所有生效计划。
func ComputeAll(plans []config.Plan, events []model.Event, today time.Time) []Usage {
	active := Active(plans)
	out := make([]Usage, 0, len(active))
	for _, p := range active {
		out = append(out, Compute(p, events, today))
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Status != out[j].Status {
			return statusRank(out[i].Status) > statusRank(out[j].Status)
		}
		return out[i].SpentAPIUSD > out[j].SpentAPIUSD
	})
	return out
}

func statusRank(s Status) int {
	switch s {
	case StatusOver:
		return 2
	case StatusNear:
		return 1
	default:
		return 0
	}
}

// Round2 保留两位小数，展示用。
func Round2(v float64) float64 { return math.Round(v*100) / 100 }
