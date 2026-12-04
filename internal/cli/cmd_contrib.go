package cli

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/util"
)

// Segment 是会话在某个维度上的一个切片：按天 / 分类 / 分支 / 模型 / PR。
// 一次会话跨多天、多分类时会有多段，每段只拿自己那份钱；段之间可以相加，
// 但不同维度的段不能相加（它们是同一笔钱的不同切法）。
type Segment struct {
	Day       string   `json:"day,omitempty"`
	Category  string   `json:"category,omitempty"`
	Branch    string   `json:"branch,omitempty"`
	Model     string   `json:"model,omitempty"`
	PRs       []string `json:"prs,omitempty"`
	CostUSD   float64  `json:"costUsd"`
	Calls     int      `json:"calls"`
	Input     int64    `json:"inputTokens"`
	Output    int64    `json:"outputTokens"`
	CacheRead int64    `json:"cacheReadTokens"`
}

// Contributions 是一条会话的逐轮切片。
type Contributions struct {
	ByDay      []Segment `json:"byDay"`
	ByCategory []Segment `json:"byCategory"`
	ByBranch   []Segment `json:"byBranch"`
	ByModel    []Segment `json:"byModel"`
	ByPR       []Segment `json:"byPR"`
	// Unattributed 是无法归到所选维度的花费（例如没有 PR 关联的轮次）。
	Unattributed float64 `json:"unattributedUsd,omitempty"`
}

// SessionRow 是 drill-through 报告的一行。
type SessionRow struct {
	model.Session
	InSelection   float64        `json:"inSelectionUsd"`
	Contributions *Contributions `json:"contributions,omitempty"`
}

// ContributionReport 是 `sessions --format json --contributions` 的输出。
type ContributionReport struct {
	Period   string       `json:"period"`
	Filter   Selection    `json:"selection"`
	Sessions []SessionRow `json:"sessions"`
	Summary  struct {
		CostUSD         float64 `json:"costUsd"`
		InSelectionUSD  float64 `json:"inSelectionUsd"`
		FullCostUSD     float64 `json:"fullCostUsd"`
		Sessions        int     `json:"sessions"`
		Unattributed    int     `json:"sessionsNotAttributed"`
		UnattributedUSD float64 `json:"sessionsNotAttributedUsd"`
	} `json:"summary"`
	Notes []string `json:"notes,omitempty"`
}

// Selection 是 drill-through 的筛选条件（与报告筛选同义）。
type Selection struct {
	Day      string   `json:"day,omitempty"`
	Category string   `json:"category,omitempty"`
	Branch   string   `json:"branch,omitempty"`
	Model    string   `json:"model,omitempty"`
	PR       string   `json:"pr,omitempty"`
	Project  string   `json:"project,omitempty"`
	Provider string   `json:"provider,omitempty"`
	From     string   `json:"from,omitempty"`
	To       string   `json:"to,omitempty"`
	Multi    []string `json:"multi,omitempty"` // 同维度并集：day=2026-01-01,2026-01-02
}

// Empty 判断筛选条件是否为空。
func (s Selection) Empty() bool {
	return s.Day == "" && s.Category == "" && s.Branch == "" && s.Model == "" &&
		s.PR == "" && s.Project == "" && s.Provider == "" && len(s.Multi) == 0
}

// matches 判断一条事件是否落在筛选内。
func (s Selection) matches(e model.Event) bool {
	if s.Provider != "" && !strings.EqualFold(e.Tool, s.Provider) {
		return false
	}
	if s.Project != "" && !strings.Contains(strings.ToLower(e.Project), strings.ToLower(s.Project)) {
		return false
	}
	if s.Day != "" && e.Time.Format("2006-01-02") != s.Day {
		return false
	}
	if s.Category != "" && !strings.EqualFold(e.Category, s.Category) {
		return false
	}
	if s.Branch != "" && e.GitBranch != s.Branch {
		return false
	}
	if s.Model != "" && !strings.Contains(strings.ToLower(e.Model), strings.ToLower(s.Model)) {
		return false
	}
	if s.PR != "" && !hasPR(e.PRRefs, s.PR) {
		return false
	}
	return true
}

func hasPR(refs []string, pr string) bool {
	for _, r := range refs {
		if r == pr || strings.TrimPrefix(r, "#") == strings.TrimPrefix(pr, "#") {
			return true
		}
	}
	return false
}

// cmdSessionsContributions 实现 `sessions --format json --contributions`。
func cmdSessionsContributions(args []string) int {
	fs := flag.NewFlagSet("sessions-contrib", flag.ContinueOnError)
	period := fs.String("period", "30d", "周期")
	fromS := fs.String("from", "", "开始日期")
	toS := fs.String("to", "", "结束日期")
	var f filterSpec
	addFilterFlags(fs, &f)
	addIdentityFlag(fs, &f)
	day := fs.String("day", "", "只算某一天 YYYY-MM-DD")
	category := fs.String("category", "", "只看某个活动分类")
	branch := fs.String("branch", "", "只看某个 git 分支")
	modelF := fs.String("model", "", "只看某个模型")
	pr := fs.String("pr", "", "只看某个 PR，如 #123")
	jsonOut := fs.Bool("json", true, "输出 JSON")
	top := fs.Int("top", 0, "只显示前 N 条（0 为全部）")

	// `--format` 已由上层消费；这里吞掉它的值，兼容 `--format json`。
	cleaned := stripFormatFlag(args)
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
		from = parseDate(*fromS, time.Now().AddDate(0, 0, -30))
		to = parseDateEnd(*toS, time.Now())
		label = from.Format("2006-01-02") + " → " + to.Format("2006-01-02")
	} else {
		from, to, label = analytics.RangeFor(*period, time.Now())
	}
	ev := FilterEvents(events, from, to)
	if f.Identity != "" {
		ev = filterIdentity(ev, f.Identity)
	}
	sel := Selection{Day: *day, Category: *category, Branch: *branch, Model: *modelF,
		PR: *pr, Project: strings.Join(f.Projects, ","), Provider: f.Provider,
		From: from.Format("2006-01-02"), To: to.Format("2006-01-02")}

	rep := BuildContributions(ev, sel, label, f.Excludes)
	if *top > 0 && len(rep.Sessions) > *top {
		rep.Sessions = rep.Sessions[:*top]
	}
	if *jsonOut {
		printJSON(rep)
		return 0
	}
	printContributions(rep)
	return 0
}

// stripFormatFlag 去掉 --format/-format 与 --contributions 及其取值。
func stripFormatFlag(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		switch {
		case args[i] == "--format" || args[i] == "-format":
			i++
			continue
		case strings.HasPrefix(args[i], "--format="), strings.HasPrefix(args[i], "-format="):
			continue
		case args[i] == "--contributions" || args[i] == "-contributions":
			continue
		}
		out = append(out, args[i])
	}
	return out
}

// BuildContributions 计算会话列表及其逐轮切片。
func BuildContributions(events []model.Event, sel Selection, label string, exclude []string) ContributionReport {
	rep := ContributionReport{Period: label, Filter: sel}

	// 先按筛选条件挑出「入选事件」，再按会话归组。
	bySession := map[string][]model.Event{}
	allBySession := map[string][]model.Event{}
	order := []string{}
	for _, e := range events {
		if matchExclude(e.Project, exclude) {
			continue
		}
		id := e.SessionID
		if id == "" {
			id = e.ID
		}
		if _, ok := allBySession[id]; !ok {
			order = append(order, id)
		}
		allBySession[id] = append(allBySession[id], e)
		if sel.matches(e) {
			bySession[id] = append(bySession[id], e)
		}
	}

	for _, id := range order {
		selEv := bySession[id]
		if len(selEv) == 0 {
			// 该会话与选择无关：不计入列表，但计入「无法归因」。
			if !sel.Empty() {
				rep.Summary.Unattributed++
				rep.Summary.UnattributedUSD += sumCost(allBySession[id])
			}
			continue
		}
		row := SessionRow{InSelection: sumCost(selEv), Contributions: buildContrib(selEv, allBySession[id], sel)}
		sessions := model.Aggregate(allBySession[id])
		if len(sessions) > 0 {
			row.Session = sessions[0]
		}
		// 只有全量会话整条落在筛选内，才把 full cost 视为可对齐；
		// 否则 full cost 一定大于 in-selection，这是设计如此。
		rep.Sessions = append(rep.Sessions, row)
		rep.Summary.CostUSD += row.InSelection
		rep.Summary.FullCostUSD += row.Session.CostUSD
	}
	rep.Summary.InSelectionUSD = rep.Summary.CostUSD
	rep.Summary.Sessions = len(rep.Sessions)
	sort.Slice(rep.Sessions, func(i, j int) bool {
		if rep.Sessions[i].InSelection != rep.Sessions[j].InSelection {
			return rep.Sessions[i].InSelection > rep.Sessions[j].InSelection
		}
		return rep.Sessions[i].CostUSD > rep.Sessions[j].CostUSD
	})
	if rep.Summary.Unattributed > 0 {
		rep.Notes = append(rep.Notes, fmt.Sprintf(
			"%d 条会话没有逐轮明细可用于该筛选，已排除并单列（%s），而不是静默丢弃或记 0。",
			rep.Summary.Unattributed, util.Money(rep.Summary.UnattributedUSD)))
	}
	if !sel.Empty() {
		rep.Notes = append(rep.Notes, "in-selection 是会话落在筛选内的部分；full cost 是整条会话的全部花费，两者不可混用。")
	}
	return rep
}

func matchExclude(project string, exclude []string) bool {
	for _, x := range exclude {
		if strings.Contains(strings.ToLower(project), strings.ToLower(x)) {
			return true
		}
	}
	return false
}

func sumCost(ev []model.Event) float64 {
	t := 0.0
	for _, e := range ev {
		t += e.CostUSD
	}
	return t
}

// buildContrib 为一条会话构造五个维度的切片。selected 是入选事件，
// all 是整条会话的事件（用于「未归因」占比）。
func buildContrib(selected, all []model.Event, sel Selection) *Contributions {
	c := &Contributions{}
	days := map[string]*Segment{}
	cats := map[string]*Segment{}
	brs := map[string]*Segment{}
	mods := map[string]*Segment{}
	prs := map[string]*Segment{}

	add := func(m map[string]*Segment, key string, e model.Event) *Segment {
		s, ok := m[key]
		if !ok {
			s = &Segment{}
			m[key] = s
		}
		s.CostUSD += e.CostUSD
		s.Calls++
		s.Input += e.Input
		s.Output += e.Output
		s.CacheRead += e.CacheRead
		return s
	}

	for _, e := range selected {
		d := add(days, e.Time.Format("2006-01-02"), e)
		d.Day = e.Time.Format("2006-01-02")
		cg := e.Category
		if cg == "" {
			cg = "未分类"
		}
		add(cats, cg, e).Category = cg
		br := e.GitBranch
		if br == "" {
			br = "（无分支数据）"
		}
		add(brs, br, e).Branch = br
		md := e.Model
		if md == "" {
			md = "unknown"
		}
		add(mods, md, e).Model = md
		if len(e.PRRefs) == 0 {
			s := add(prs, "（未关联 PR）", e)
			s.PRs = nil
		} else {
			for _, pr := range e.PRRefs {
				s := add(prs, pr, e)
				s.PRs = []string{pr}
			}
		}
	}
	c.ByDay = sortedSegments(days, func(s Segment) string { return s.Day })
	c.ByCategory = sortedSegments(cats, func(s Segment) string { return s.Category })
	c.ByBranch = sortedSegments(brs, func(s Segment) string { return s.Branch })
	c.ByModel = sortedSegments(mods, func(s Segment) string { return s.Model })
	c.ByPR = sortedSegments(prs, func(s Segment) string { return s.PRs[0] })

	// 未归因：整条会话里不满足筛选的部分。
	if !sel.Empty() {
		c.Unattributed = sumCost(all) - sumCost(selected)
		if c.Unattributed < 0 {
			c.Unattributed = 0
		}
	}
	return c
}

func sortedSegments(m map[string]*Segment, key func(Segment) string) []Segment {
	out := make([]Segment, 0, len(m))
	for _, s := range m {
		out = append(out, *s)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CostUSD != out[j].CostUSD {
			return out[i].CostUSD > out[j].CostUSD
		}
		return key(out[i]) < key(out[j])
	})
	return out
}

func printContributions(rep ContributionReport) {
	title := "会话 · 逐轮明细"
	if !rep.Filter.Empty() {
		title += " · " + describeSelection(rep.Filter)
	}
	fmt.Printf("%s · %s\n", title, rep.Period)
	if rep.Summary.Sessions == 0 {
		fmt.Println("\n没有会话落在该筛选内。")
		return
	}
	fmt.Printf("\n入选 %s（%d 条会话）· 这些会话的全部花费 %s\n",
		util.Money(rep.Summary.InSelectionUSD), rep.Summary.Sessions, util.Money(rep.Summary.FullCostUSD))

	rows := [][]string{}
	for _, s := range rep.Sessions {
		rows = append(rows, []string{
			short(s.ID), trunc(s.Project, 18), s.Tool,
			fmt.Sprintf("%s / %s", util.Money(s.InSelection), util.Money(s.CostUSD)),
			fmt.Sprint(s.Calls), trunc(s.Title, 24), s.Start.Format("01/02 15:04"),
		})
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "会话"}, {Name: "项目"}, {Name: "工具"}, {Name: "入选 / 全部", Align: 1},
		{Name: "调用", Align: 1}, {Name: "标题"}, {Name: "开始"},
	}, rows)

	for _, s := range rep.Sessions {
		if s.Contributions == nil || s.Contributions.Unattributed <= 0 {
			continue
		}
		fmt.Printf("  %s 另有 %s 不在该筛选内\n", short(s.ID), util.Money(s.Contributions.Unattributed))
	}
	for _, n := range rep.Notes {
		fmt.Printf("\n注意：%s\n", n)
	}
	fmt.Println("\n口径：切片按同一笔钱的不同切法，各维度内部可相加，跨维度不可相加。")
}

func describeSelection(sel Selection) string {
	parts := []string{}
	if sel.Day != "" {
		parts = append(parts, "日期 "+sel.Day)
	}
	if sel.Category != "" {
		parts = append(parts, "活动 "+sel.Category)
	}
	if sel.Branch != "" {
		parts = append(parts, "分支 "+sel.Branch)
	}
	if sel.Model != "" {
		parts = append(parts, "模型 "+sel.Model)
	}
	if sel.PR != "" {
		parts = append(parts, "PR "+sel.PR)
	}
	if sel.Project != "" {
		parts = append(parts, "项目 "+sel.Project)
	}
	if sel.Provider != "" {
		parts = append(parts, "工具 "+sel.Provider)
	}
	return strings.Join(parts, " · ")
}
