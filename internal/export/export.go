// Package export 生成与 codeburn.export.v3 同形的导出文件。
//
// 设计约束（与 codeburn 对齐）：
//   - 顶层 `schema` 固定为 meter.export.v3，所有行用固定 camelCase 键，钱不带单位；
//   - 币种只在 `currency` 里声明一次，所有金额都已换算成该币种；
//   - 除 records 外，金额按币种官方小数位取整；records 保留未取整值；
//   - records 是「一次被服务的 API 调用一行」，supplementary 行不是请求，计数时要跳过；
//   - 默认导出 Today / 7 Days / 30 Days 三个周期；给了 --from/--to 就只有一个周期；
//   - projects/sessions/records/tools/mcp/shellCommands 只覆盖 30 天（或自定义区间），
//     所以不能把它们加起来去对 Today 总额。
package export

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/compare"
	"github.com/meter-dev/meter/internal/currency"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/projsel"
)

// Schema 是导出格式版本。
const Schema = "meter.export.v3"

// Currency 是币种声明。
type Currency struct {
	Code   string  `json:"code"`
	Rate   float64 `json:"rate"`
	Symbol string  `json:"symbol"`
}

// SummaryRow 是每个周期的合计。
type SummaryRow struct {
	Period   string  `json:"period"`
	Cost     float64 `json:"cost"`
	Saved    float64 `json:"saved"`
	APICalls int     `json:"apiCalls"`
	Sessions int     `json:"sessions"`
	Projects int     `json:"projects"`
}

// DailyRow 是本地自然日的一行。
type DailyRow struct {
	Period          string             `json:"period"`
	Date            string             `json:"date"`
	Cost            float64            `json:"cost"`
	Saved           float64            `json:"saved"`
	APICalls        int                `json:"apiCalls"`
	Sessions        int                `json:"sessions"`
	InputTokens     int64              `json:"inputTokens"`
	OutputTokens    int64              `json:"outputTokens"`
	CacheReadTokens int64              `json:"cacheReadTokens"`
	CacheWriteTokens int64             `json:"cacheWriteTokens"`
	CostBasis       map[string]float64 `json:"costBasis,omitempty"`
}

// ActivityRow 是按活动分类的一行。
type ActivityRow struct {
	Period   string  `json:"period"`
	Activity string  `json:"activity"`
	Cost     float64 `json:"cost"`
	Share    float64 `json:"share"`
	Turns    int     `json:"turns"`
}

// ModelRow 是按模型的一行（模型名用展示名，records/sessions 用原始 id）。
type ModelRow struct {
	Period          string   `json:"period"`
	Model           string   `json:"model"`
	Cost            float64  `json:"cost"`
	Saved           float64  `json:"saved"`
	Share           float64  `json:"share"`
	APICalls        int      `json:"apiCalls"`
	EditTurns       int      `json:"editTurns"`
	OneShotRate     *float64 `json:"oneShotRate,omitempty"`
	RetriesPerEdit  *float64 `json:"retriesPerEdit,omitempty"`
	CostPerEdit     *float64 `json:"costPerEdit,omitempty"`
	InputTokens     int64    `json:"inputTokens"`
	OutputTokens    int64    `json:"outputTokens"`
	CacheReadTokens int64    `json:"cacheReadTokens"`
	CacheWriteTokens int64   `json:"cacheWriteTokens"`
}

// Period 是一个周期的日/活动/模型明细。
type Period struct {
	Label    string        `json:"label"`
	Daily    []DailyRow    `json:"daily"`
	Activity []ActivityRow `json:"activity"`
	Models   []ModelRow    `json:"models"`
}

// ProjectRow 是项目一行。
type ProjectRow struct {
	Project       string   `json:"project"`
	Cost          float64  `json:"cost"`
	Saved         float64  `json:"saved"`
	AvgPerSession *float64 `json:"avgPerSession,omitempty"`
	Share         float64  `json:"share"`
	APICalls      int      `json:"apiCalls"`
	Sessions      int      `json:"sessions"`
}

// SessionRow 是会话一行。
type SessionRow struct {
	Project       string             `json:"project"`
	SessionID     string             `json:"sessionId"`
	StartedAt     string             `json:"startedAt"`
	Cost          float64            `json:"cost"`
	Saved         float64            `json:"saved"`
	APICalls      int                `json:"apiCalls"`
	Turns         int                `json:"turns"`
	SubagentType  string             `json:"subagentType,omitempty"`
	Model         string             `json:"model,omitempty"`
	CostBasis     map[string]float64 `json:"costBasis,omitempty"`
	Retained      bool               `json:"retained,omitempty"`
	Identity      string             `json:"identity,omitempty"`
}

// RecordRow 是原始账本的一行。
type RecordRow struct {
	Project        string  `json:"project"`
	SessionID      string  `json:"sessionId"`
	Timestamp      string  `json:"timestamp,omitempty"`
	Category       string  `json:"category"`
	Provider       string  `json:"provider"`
	SubagentType   string  `json:"subagentType,omitempty"`
	Model          string  `json:"model,omitempty"`
	InputTokens    int64   `json:"inputTokens"`
	OutputTokens   int64   `json:"outputTokens"`
	ReasoningTokens int64  `json:"reasoningTokens"`
	CacheWriteTokens int64 `json:"cacheWriteTokens"`
	CacheReadTokens int64  `json:"cacheReadTokens"`
	Cost           float64 `json:"cost"`
	Savings        float64 `json:"savings"`
	CostBasis      string  `json:"costBasis,omitempty"`
	Supplementary  bool    `json:"supplementary,omitempty"`
	Estimated      bool    `json:"estimated,omitempty"`
	Unpriced       bool    `json:"unpriced,omitempty"`
	Retained       bool    `json:"retained,omitempty"`
	ListCost       float64 `json:"listCost,omitempty"`
	Identity       string  `json:"identity,omitempty"`
}

// CallRow 是 tools / mcp / shellCommands 共用的一行。
type CallRow struct {
	Name  string  `json:"-"`
	Calls int     `json:"calls"`
	Share float64 `json:"share"`
}

// Report 是完整导出。
type Report struct {
	Schema         string        `json:"schema"`
	Generated      string        `json:"generated"`
	Currency       Currency      `json:"currency"`
	Summary        []SummaryRow  `json:"summary"`
	Periods        []Period      `json:"periods"`
	Projects       []ProjectRow  `json:"projects"`
	Sessions       []SessionRow  `json:"sessions"`
	Records        []RecordRow   `json:"records"`
	Tools          []NamedCalls  `json:"tools"`
	MCP            []NamedCalls  `json:"mcp"`
	ShellCommands  []NamedCalls  `json:"shellCommands"`
}

// NamedCalls 是带首字段名的调用行。
type NamedCalls struct {
	Tool    string  `json:"tool,omitempty"`
	Server  string  `json:"server,omitempty"`
	Command string  `json:"command,omitempty"`
	Calls   int     `json:"calls"`
	Share   float64 `json:"share"`
}

// Options 控制导出范围。
type Options struct {
	// From/To 非零时只导出这一个周期。
	From, To time.Time
	// Provider 只导出一个工具。
	Provider string
	// Route 只导出一个计费路由：direct（含未知）/ bedrock / openrouter / vertex。
	Route string
	// Billing 只导出 metered（按量）或 subscription（席位/套餐/订阅已覆盖）。
	Billing string
	// Projects/Exclude 与报告筛选同义。
	Projects []string
	Exclude  []string
	// Identity 把身份 hash 换成展示名；nil 时原样输出 hash。
	// 只有在观察到 2 个及以上身份时才应传入（codeburn 口径）。
	Identity func(hash string) string
	// Now 用于计算默认三个周期与 generated 时间。
	Now time.Time
}

// detailRange 返回「明细部分」覆盖的周期：自定义区间或最近 30 天。
func (o Options) detailRange() (time.Time, time.Time, string) {
	if !o.From.IsZero() || !o.To.IsZero() {
		from, to := o.From, o.To
		// 只给了一端时，另一端按 codeburn 的规则补全：缺 --to 到此刻，
		// 缺 --from 往前 6 个月。
		label := "all"
		if !from.IsZero() {
			label = from.Format("2006-01-02")
		}
		label += " to "
		if !to.IsZero() {
			label += to.Format("2006-01-02")
		} else {
			label += "today"
		}
		if from.IsZero() {
			base := to
			if base.IsZero() {
				base = o.Now
			}
			startOfDay := time.Date(base.Year(), base.Month(), base.Day(), 0, 0, 0, 0, base.Location())
			from = startOfDay.AddDate(0, -6, 0)
		}
		return from, to, label
	}
	now := o.Now
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	return startOfDay.AddDate(0, 0, -29), now, "30 Days"
}

// Filter 按工具、路由、计费方式与项目筛事件。
func (o Options) Filter(ev []model.Event) []model.Event {
	out := make([]model.Event, 0, len(ev))
	for _, e := range ev {
		if o.Provider != "" && !strings.EqualFold(e.Tool, o.Provider) {
			continue
		}
		if !routeMatches(e.Route, o.Route) {
			continue
		}
		if !billingMatches(e.Billing, o.Billing) {
			continue
		}
		if !matchProject(e.Project, e.CWD, o.Projects, false) {
			continue
		}
		if !matchProject(e.Project, e.CWD, o.Exclude, true) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// routeMatches：direct 包含没有路由信息的调用；其余按前缀/包含匹配。
func routeMatches(route, want string) bool {
	want = strings.ToLower(strings.TrimSpace(want))
	if want == "" || want == "all" {
		return true
	}
	r := strings.ToLower(strings.TrimSpace(route))
	if want == "direct" {
		return r == "" || r == "direct"
	}
	return r == want || strings.HasPrefix(r, want+"/") || strings.Contains(r, want)
}

// billingMatches：metered 是按量计费；subscription 是席位/套餐/订阅已覆盖。
func billingMatches(billing, want string) bool {
	want = strings.ToLower(strings.TrimSpace(want))
	if want == "" || want == "all" {
		return true
	}
	b := strings.ToLower(strings.TrimSpace(billing))
	switch want {
	case "metered":
		return b == "" || b == "per-usage" || b == "usage"
	case "subscription":
		return b == "seat" || b == "plan" || b == "included" || b == "subscription"
	}
	return b == want
}

// matchProject 复用 CLI 的项目筛选语义：普通词子串匹配，绝对路径按 cwd 前缀。
func matchProject(project, cwd string, list []string, exclude bool) bool {
	if len(list) == 0 {
		return true
	}
	hit := projsel.MatchAny(project, cwd, list)
	if exclude {
		return !hit
	}
	return hit
}

// Build 生成完整导出。events 是全部事件（未筛选）。
func Build(events []model.Event, opts Options) Report {
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	ev := opts.Filter(events)
	cur := currency.Current()
	rep := Report{
		Schema:    Schema,
		Generated: opts.Now.UTC().Format(time.RFC3339),
		Currency:  Currency{Code: cur.Code, Rate: cur.Rate, Symbol: cur.Symbol},
		Summary:   []SummaryRow{},
		Periods:   []Period{},
		Projects:  []ProjectRow{},
		Sessions:  []SessionRow{},
		Records:   []RecordRow{},
		Tools:     []NamedCalls{},
		MCP:       []NamedCalls{},
		ShellCommands: []NamedCalls{},
	}

	type periodRange struct {
		label      string
		from, to   time.Time
		detailOnly bool
	}
	var ranges []periodRange
	if !opts.From.IsZero() || !opts.To.IsZero() {
		f, t, label := opts.detailRange()
		ranges = []periodRange{{label: label, from: f, to: t, detailOnly: true}}
	} else {
		now := opts.Now
		startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		ranges = []periodRange{
			{label: "Today", from: startOfDay, to: now},
			{label: "7 Days", from: startOfDay.AddDate(0, 0, -7), to: now},
			{label: "30 Days", from: startOfDay.AddDate(0, 0, -30), to: now},
		}
	}

	for _, r := range ranges {
		subset := inRange(ev, r.from, r.to)
		rep.Summary = append(rep.Summary, summaryOf(r.label, subset))
		rep.Periods = append(rep.Periods, periodOf(r.label, subset, r.from, r.to))
	}

	// 明细部分只覆盖一个周期（30 天或自定义区间）。
	detail := ev
	if len(ranges) > 0 {
		detail = inRange(ev, ranges[len(ranges)-1].from, ranges[len(ranges)-1].to)
	}
	rep.Projects = projectsOf(detail)
	rep.Sessions = sessionsOf(detail, opts.Identity)
	rep.Records = recordsOf(detail, opts.Identity)
	rep.Tools, rep.MCP, rep.ShellCommands = callsOf(detail)
	return rep
}

func inRange(ev []model.Event, from, to time.Time) []model.Event {
	out := make([]model.Event, 0, len(ev))
	for _, e := range ev {
		if !from.IsZero() && e.Time.Before(from) {
			continue
		}
		if !to.IsZero() && e.Time.After(to) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func money(usd float64) float64 { return currency.Round(usd) }

func raw(usd float64) float64 { return currency.Convert(usd) }

func savedOf(e model.Event) float64 {
	if e.SavingsUSD > 0 {
		return e.SavingsUSD
	}
	if e.CostUSD == 0 && e.ListCostUSD > 0 {
		return e.ListCostUSD
	}
	return 0
}

func summaryOf(label string, ev []model.Event) SummaryRow {
	row := SummaryRow{Period: label}
	sessions := map[string]bool{}
	projects := map[string]bool{}
	var cost, saved float64
	for _, e := range ev {
		cost += e.CostUSD
		saved += savedOf(e)
		row.APICalls++
		if e.SessionID != "" {
			sessions[e.SessionID] = true
		}
		// 「有成本或有节省」的项目才算，与 codeburn 的定义一致。
		if e.Project != "" && (e.CostUSD != 0 || savedOf(e) != 0) {
			projects[e.Project] = true
		}
	}
	row.Cost = money(cost)
	row.Saved = money(saved)
	row.Sessions = len(sessions)
	row.Projects = len(projects)
	return row
}

func periodOf(label string, ev []model.Event, from, to time.Time) Period {
	return Period{
		Label:    label,
		Daily:    dailyOf(label, ev, from, to),
		Activity: activityOf(label, ev),
		Models:   modelsOf(label, ev),
	}
}

func dailyOf(label string, ev []model.Event, from, to time.Time) []DailyRow {
	type acc struct {
		cost, saved                 float64
		calls                       int
		sessions                    map[string]bool
		in, out, cr, cw             int64
		basis                       map[string]float64
	}
	m := map[string]*acc{}
	for _, e := range ev {
		d := e.Time.Format("2006-01-02")
		a, ok := m[d]
		if !ok {
			a = &acc{sessions: map[string]bool{}, basis: map[string]float64{}}
			m[d] = a
		}
		a.cost += e.CostUSD
		a.saved += savedOf(e)
		a.calls++
		a.in += e.Input
		a.out += e.Output
		a.cr += e.CacheRead
		a.cw += e.CacheWrite
		if e.SessionID != "" {
			a.sessions[e.SessionID] = true
		}
		b := e.CostBasis
		if b == "" {
			b = "calculated"
		}
		a.basis[b] += e.CostUSD
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	out := make([]DailyRow, 0, len(keys))
	for _, k := range keys {
		a := m[k]
		row := DailyRow{
			Period: label, Date: k,
			Cost: money(a.cost), Saved: money(a.saved), APICalls: a.calls,
			Sessions: len(a.sessions),
			InputTokens: a.in, OutputTokens: a.out,
			CacheReadTokens: a.cr, CacheWriteTokens: a.cw,
		}
		if a.cost > 0 {
			row.CostBasis = map[string]float64{}
			for b, v := range a.basis {
				if v != 0 {
					row.CostBasis[b] = round4(v / a.cost)
				}
			}
		}
		out = append(out, row)
	}
	return out
}

func round4(v float64) float64 { return math.Round(v*10000) / 10000 }

func activityOf(label string, ev []model.Event) []ActivityRow {
	m := map[string]*ActivityRow{}
	var total float64
	for _, e := range ev {
		k := e.Category
		if k == "" {
			k = "General"
		}
		r, ok := m[k]
		if !ok {
			r = &ActivityRow{Period: label, Activity: k}
			m[k] = r
		}
		r.Cost += e.CostUSD
		r.Turns++
		total += e.CostUSD
	}
	out := make([]ActivityRow, 0, len(m))
	for _, r := range m {
		usd := r.Cost
		r.Cost = money(usd)
		if total > 0 {
			r.Share = round2(usd / total * 100)
		}
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Cost != out[j].Cost {
			return out[i].Cost > out[j].Cost
		}
		return out[i].Activity < out[j].Activity
	})
	return out
}

func round2(v float64) float64 { return math.Round(v*100) / 100 }

func modelsOf(label string, ev []model.Event) []ModelRow {
	type acc struct {
		cost, saved float64
		calls       int
		in, out, cr, cw int64
	}
	m := map[string]*acc{}
	var total float64
	for _, e := range ev {
		k := displayModel(e.Model)
		a, ok := m[k]
		if !ok {
			a = &acc{}
			m[k] = a
		}
		a.cost += e.CostUSD
		a.saved += savedOf(e)
		a.calls++
		a.in += e.Input
		a.out += e.Output
		a.cr += e.CacheRead
		a.cw += e.CacheWrite
		total += e.CostUSD
	}
	// 编辑轮指标按模型分别计算。
	turns := compare.EditTurns(ev)
	type turnStat struct {
		edits, retries int
		cost           float64
	}
	ts := map[string]*turnStat{}
	for _, t := range turns {
		if len(t.Models) != 1 {
			continue
		}
		k := displayModel(t.Models[0])
		s, ok := ts[k]
		if !ok {
			s = &turnStat{}
			ts[k] = s
		}
		s.edits++
		s.retries += t.Retries
		s.cost += t.Cost
	}

	out := make([]ModelRow, 0, len(m))
	for k, a := range m {
		row := ModelRow{
			Period: label, Model: k,
			Cost: money(a.cost), Saved: money(a.saved), APICalls: a.calls,
			InputTokens: a.in, OutputTokens: a.out,
			CacheReadTokens: a.cr, CacheWriteTokens: a.cw,
		}
		if total > 0 {
			row.Share = round2(a.cost / total * 100)
		}
		if s, ok := ts[k]; ok && s.edits > 0 {
			row.EditTurns = s.edits
			oneShot := round2(float64(s.edits-s.retries) / float64(s.edits) * 100)
			retries := round2(float64(s.retries) / float64(s.edits))
			perEdit := currency.Round(s.cost / float64(s.edits))
			row.OneShotRate = &oneShot
			row.RetriesPerEdit = &retries
			row.CostPerEdit = &perEdit
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Cost != out[j].Cost {
			return out[i].Cost > out[j].Cost
		}
		return out[i].Model < out[j].Model
	})
	return out
}

// displayModel 把原始模型 id 变成短展示名（claude-sonnet-4-5 → Sonnet 4.5）。
func displayModel(id string) string {
	low := strings.ToLower(id)
	for _, fam := range []string{"sonnet", "opus", "haiku", "fable"} {
		if i := strings.Index(low, fam); i >= 0 {
			name := strings.ToUpper(fam[:1]) + fam[1:]
			rest := strings.TrimLeft(low[i+len(fam):], "-_")
			parts := strings.FieldsFunc(rest, func(r rune) bool { return r == '-' || r == '_' })
			if len(parts) >= 2 && isDigits(parts[0]) && isDigits(parts[1]) {
				return name + " " + parts[0] + "." + parts[1]
			}
			if len(parts) >= 1 && isDigits(parts[0]) {
				return name + " " + parts[0]
			}
			return name
		}
	}
	return id
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func projectsOf(ev []model.Event) []ProjectRow {
	type acc struct {
		cost, saved float64
		calls       int
		sessions    map[string]bool
	}
	m := map[string]*acc{}
	var total float64
	for _, e := range ev {
		k := e.Project
		if k == "" {
			k = "未归类"
		}
		a, ok := m[k]
		if !ok {
			a = &acc{sessions: map[string]bool{}}
			m[k] = a
		}
		a.cost += e.CostUSD
		a.saved += savedOf(e)
		a.calls++
		if e.SessionID != "" {
			a.sessions[e.SessionID] = true
		}
		total += e.CostUSD
	}
	out := make([]ProjectRow, 0, len(m))
	for k, a := range m {
		row := ProjectRow{Project: k, Cost: money(a.cost), Saved: money(a.saved), APICalls: a.calls, Sessions: len(a.sessions)}
		if total > 0 {
			row.Share = round2(a.cost / total * 100)
		}
		if len(a.sessions) > 0 {
			v := currency.Round(a.cost / float64(len(a.sessions)))
			row.AvgPerSession = &v
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Cost != out[j].Cost {
			return out[i].Cost > out[j].Cost
		}
		return out[i].Project < out[j].Project
	})
	return out
}

func sessionsOf(ev []model.Event, label func(string) string) []SessionRow {
	sessions := model.Aggregate(ev)
	out := make([]SessionRow, 0, len(sessions))
	for _, s := range sessions {
		row := SessionRow{
			Project:   s.Project,
			SessionID: s.ID,
			Cost:      money(s.CostUSD),
			APICalls:  s.Calls,
			Turns:     s.Turns,
			Identity:  identityLabel(label, s.Identity),
			Retained:  s.Retained,
			CostBasis: s.CostBasis,
		}
		if !s.Start.IsZero() {
			row.StartedAt = s.Start.UTC().Format(time.RFC3339)
		}
		if row.Turns == 0 {
			row.Turns = 1
		}
		row.Saved = money(s.ListCostUSD - s.CostUSD)
		if len(s.SubagentTypes) > 0 {
			row.SubagentType = strings.Join(s.SubagentTypes, ",")
		}
		if len(s.Models) == 1 {
			row.Model = s.Models[0]
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Cost != out[j].Cost {
			return out[i].Cost > out[j].Cost
		}
		return out[i].SessionID < out[j].SessionID
	})
	return out
}

// identityLabel 把身份 hash 换成展示名；label 为 nil（只观察到一个身份）时返回空，
// 这样 records/sessions 不会出现 identity 字段，CSV 也不会多出一列。
func identityLabel(label func(string) string, hash string) string {
	if label == nil || hash == "" {
		return ""
	}
	return label(hash)
}

func recordsOf(ev []model.Event, label func(string) string) []RecordRow {
	out := make([]RecordRow, 0, len(ev))
	for _, e := range ev {
		row := RecordRow{
			Project:   e.Project,
			SessionID: e.SessionID,
			Category:  strings.ToLower(categoryID(e.Category)),
			Provider:  e.Tool,
			Model:     e.Model,
			InputTokens: e.Input,
			OutputTokens: e.Output,
			ReasoningTokens: e.Reasoning,
			CacheWriteTokens: e.CacheWrite,
			CacheReadTokens:  e.CacheRead,
			Cost:      raw(e.CostUSD),
			Savings:   raw(savedOf(e)),
			CostBasis: e.CostBasis,
			Retained:  e.Retained,
			Identity:  identityLabel(label, e.Identity),
		}
		if !e.Time.IsZero() {
			row.Timestamp = e.Time.UTC().Format(time.RFC3339)
		}
		if e.AgentType != "" {
			row.SubagentType = e.AgentType
		}
		switch e.CostBasis {
		case "estimated":
			row.Estimated = true
		case "unpriced":
			row.Unpriced = true
		}
		if e.ListCostUSD > e.CostUSD && e.ListCostUSD > 0 {
			row.ListCost = raw(e.ListCostUSD)
		}
		out = append(out, row)
	}
	return out
}

// categoryID 把分类名转成 codeburn 的小写 id。
func categoryID(cat string) string {
	switch cat {
	case "Coding":
		return "coding"
	case "Debugging":
		return "debugging"
	case "Feature Dev":
		return "feature"
	case "Refactoring":
		return "refactoring"
	case "Testing":
		return "testing"
	case "Exploration":
		return "exploration"
	case "Planning":
		return "planning"
	case "Delegation":
		return "delegation"
	case "Git Ops":
		return "git"
	case "Build/Deploy":
		return "build/deploy"
	case "Conversation":
		return "conversation"
	case "Brainstorming":
		return "brainstorming"
	case "General", "":
		return "general"
	}
	return strings.ToLower(cat)
}

func callsOf(ev []model.Event) (tools, mcp, shell []NamedCalls) {
	toolCount := map[string]int{}
	mcpCount := map[string]int{}
	shellCount := map[string]int{}
	for _, e := range ev {
		for _, t := range e.Tools {
			low := strings.ToLower(t)
			if strings.HasPrefix(low, "mcp__") {
				rest := strings.TrimPrefix(t, "mcp__")
				server := rest
				if i := strings.Index(rest, "__"); i > 0 {
					server = rest[:i]
				}
				mcpCount[server]++
				continue
			}
			toolCount[t]++
		}
		for _, cmd := range e.Bash {
			shellCount[shellName(cmd)]++
		}
	}
	tools = namedRows(toolCount, "tool")
	mcp = namedRows(mcpCount, "server")
	shell = namedRows(shellCount, "command")
	return
}

func shellName(cmd string) string {
	for _, f := range strings.Fields(cmd) {
		if strings.Contains(f, "=") && !strings.HasPrefix(f, "=") {
			continue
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

func namedRows(m map[string]int, kind string) []NamedCalls {
	total := 0
	for _, v := range m {
		total += v
	}
	out := make([]NamedCalls, 0, len(m))
	for k, v := range m {
		share := 0.0
		if total > 0 {
			share = round2(float64(v) / float64(total) * 100)
		}
		row := NamedCalls{Calls: v, Share: share}
		switch kind {
		case "tool":
			row.Tool = k
		case "server":
			row.Server = k
		default:
			row.Command = k
		}
		out = append(out, row)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Calls != out[j].Calls {
			return out[i].Calls > out[j].Calls
		}
		return firstField(out[i]) < firstField(out[j])
	})
	return out
}

func firstField(r NamedCalls) string {
	switch {
	case r.Tool != "":
		return r.Tool
	case r.Server != "":
		return r.Server
	}
	return r.Command
}

// CountRequests 统计真正的请求数（跳过 supplementary 行）。
func (r Report) CountRequests() int {
	n := 0
	for _, rec := range r.Records {
		if !rec.Supplementary {
			n++
		}
	}
	return n
}

// Validate 自检导出的一致性：summary 里 30 天的成本应等于明细之和。
func (r Report) Validate() []string {
	var notes []string
	if len(r.Summary) == 0 {
		return notes
	}
	last := r.Summary[len(r.Summary)-1]
	var sum float64
	for _, p := range r.Projects {
		sum += p.Cost
	}
	if math.Abs(sum-last.Cost) > 0.02 {
		notes = append(notes, fmt.Sprintf("projects 合计 %s 与 %s 周期合计 %s 不一致（取整或筛选差异）",
			currency.Format(sum), last.Period, currency.Format(last.Cost)))
	}
	return notes
}
