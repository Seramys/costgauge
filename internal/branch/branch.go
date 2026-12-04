// Package branch 按 git 分支归因 AI 花费。
//
// 归因是逐轮（逐 API 调用）的：一轮发生在哪个分支，这一轮的钱就算给哪个分支。
// 一条会话中途切分支，会同时出现在两条分支行上，各拿自己那段，绝不重复整笔。
//
// 覆盖度必须显式分三档，否则「没采到分支」会被误读成「在 main 上」：
//   - 有分支：落在具名分支上的花费；
//   - 未知（首个分支之前）：会话里有分支数据，但这段花费发生在它记录的第一个分支之前；
//   - 无分支数据：整条会话都没记分支（非 Claude 数据源）。
//
// 三档之和必须等于项目总花费——这是报告能自证的前提。
package branch

import (
	"sort"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

// SessionSlice 是一条会话在某条分支上的贡献。
type SessionSlice struct {
	SessionID string    `json:"sessionId"`
	Tool      string    `json:"tool,omitempty"`
	CWD       string    `json:"cwd,omitempty"`
	Models    []string  `json:"models,omitempty"`
	CostUSD   float64   `json:"costUsd"`
	Calls     int       `json:"calls"`
	Input     int64     `json:"inputTokens"`
	Output    int64     `json:"outputTokens"`
	Reasoning int64     `json:"reasoningTokens,omitempty"`
	CacheRead int64     `json:"cacheReadTokens"`
	CacheWrite int64    `json:"cacheWriteTokens"`
	First     time.Time `json:"firstAt"`
	Last      time.Time `json:"lastAt"`
}

// BranchRow 是一条分支的汇总。
type BranchRow struct {
	Branch   string         `json:"branch"`
	CostUSD  float64        `json:"costUsd"`
	Calls    int            `json:"calls"`
	Input    int64          `json:"inputTokens"`
	Output   int64          `json:"outputTokens"`
	CacheRead int64         `json:"cacheReadTokens"`
	CacheWrite int64        `json:"cacheWriteTokens"`
	Sessions int            `json:"distinctSessions"`
	First    time.Time      `json:"firstAt"`
	Last     time.Time      `json:"lastAt"`
	// Worktrees 是本分支上记录到的工作目录（来自事件 cwd）。
	Worktrees []string      `json:"worktrees,omitempty"`
	Detail   []SessionSlice `json:"sessions,omitempty"`
}

// Coverage 是覆盖度三档。
type Coverage struct {
	OnBranches      float64 `json:"onBranchesUsd"`
	UnknownBefore   float64 `json:"unknownBeforeFirstBranchUsd"`
	NoBranchData    float64 `json:"noBranchDataUsd"`
	NoBranchProviders []string `json:"noBranchProviders,omitempty"`
	NoBranchSessions  int      `json:"noBranchSessions"`
}

// ProjectReport 是一个项目的分支分布。
type ProjectReport struct {
	Project  string      `json:"project"`
	Total    float64     `json:"totalUsd"`
	Branches []BranchRow `json:"branches"`
	Coverage Coverage    `json:"coverage"`
}

// Report 是全部项目的分支分布。
type Report struct {
	Period   string          `json:"period"`
	Projects []ProjectReport `json:"projects"`
	Totals   struct {
		CostUSD  float64  `json:"costUsd"`
		Sessions int      `json:"distinctSessions"`
		Coverage Coverage `json:"coverage"`
	} `json:"totals"`
	Notes []string `json:"notes,omitempty"`
}

// Build 计算分支分布。events 已按时间范围与项目过滤。
func Build(events []model.Event, period string) Report {
	rep := Report{Period: period}

	byProject := map[string][]model.Event{}
	projectOrder := []string{}
	for _, e := range events {
		p := e.Project
		if p == "" {
			p = "未归类"
		}
		if _, ok := byProject[p]; !ok {
			projectOrder = append(projectOrder, p)
		}
		byProject[p] = append(byProject[p], e)
	}
	sort.Strings(projectOrder)

	globalSessions := map[string]bool{}
	var totalCoverage Coverage
	noBranchProviders := map[string]bool{}
	noBranchSessions := 0

	for _, p := range projectOrder {
		pr := buildProject(p, byProject[p])
		rep.Projects = append(rep.Projects, pr)
		rep.Totals.CostUSD += pr.Total
		for _, s := range sessionIDs(byProject[p]) {
			globalSessions[s] = true
		}
		totalCoverage.OnBranches += pr.Coverage.OnBranches
		totalCoverage.UnknownBefore += pr.Coverage.UnknownBefore
		totalCoverage.NoBranchData += pr.Coverage.NoBranchData
		for _, t := range pr.Coverage.NoBranchProviders {
			noBranchProviders[t] = true
		}
		noBranchSessions += pr.Coverage.NoBranchSessions
	}
	rep.Totals.Sessions = len(globalSessions)
	totalCoverage.NoBranchSessions = noBranchSessions
	for t := range noBranchProviders {
		totalCoverage.NoBranchProviders = append(totalCoverage.NoBranchProviders, t)
	}
	sort.Strings(totalCoverage.NoBranchProviders)
	rep.Totals.Coverage = totalCoverage

	// 自证：三档之和必须等于总额。
	sum := totalCoverage.OnBranches + totalCoverage.UnknownBefore + totalCoverage.NoBranchData
	if diff := rep.Totals.CostUSD - sum; diff > 0.005 || diff < -0.005 {
		rep.Notes = append(rep.Notes,
			"覆盖度三档之和与总额有 "+moneyText(diff)+" 的差异，说明存在未归类的花费（数据缺失）。")
	}
	if totalCoverage.NoBranchData > 0 {
		rep.Notes = append(rep.Notes,
			"「无分支数据」的花费来自没有记录 git 分支的数据源（如 Codex / Cursor），它们不会被当成 main。")
	}
	if totalCoverage.UnknownBefore > 0 {
		rep.Notes = append(rep.Notes,
			"「未知（首个分支之前）」是会话已记分支、但这段花费早于它记录的第一个分支；跨期延续的分支会顺延进来。")
	}
	return rep
}

func buildProject(name string, events []model.Event) ProjectReport {
	pr := ProjectReport{Project: name}
	sort.SliceStable(events, func(i, j int) bool { return events[i].Time.Before(events[j].Time) })

	// 每条会话记录的第一个分支时间点：早于它的花费记为「未知」。
	firstBranchAt := map[string]time.Time{}
	hasBranch := map[string]bool{}
	for _, e := range events {
		if e.GitBranch == "" || e.SessionID == "" {
			continue
		}
		hasBranch[e.SessionID] = true
		if t, ok := firstBranchAt[e.SessionID]; !ok || e.Time.Before(t) {
			firstBranchAt[e.SessionID] = e.Time
		}
	}

	rows := map[string]*BranchRow{}
	rowOrder := []string{}
	worktrees := map[string]map[string]bool{}
	sessionsPerBranch := map[string]map[string]bool{}
	noBranchProv := map[string]bool{}
	noBranchSess := map[string]bool{}

	addSlice := func(key string, e model.Event) {
		row, ok := rows[key]
		if !ok {
			row = &BranchRow{Branch: key}
			rows[key] = row
			rowOrder = append(rowOrder, key)
			worktrees[key] = map[string]bool{}
			sessionsPerBranch[key] = map[string]bool{}
		}
		row.CostUSD += e.CostUSD
		row.Calls++
		row.Input += e.Input
		row.Output += e.Output
		row.CacheRead += e.CacheRead
		row.CacheWrite += e.CacheWrite
		if row.First.IsZero() || e.Time.Before(row.First) {
			row.First = e.Time
		}
		if e.Time.After(row.Last) {
			row.Last = e.Time
		}
		if e.CWD != "" {
			worktrees[key][e.CWD] = true
		}
		sessionsPerBranch[key][e.SessionID] = true

		// 会话切片：同一会话在同一分支上合并成一条。
		var slice *SessionSlice
		for i := range row.Detail {
			if row.Detail[i].SessionID == e.SessionID {
				slice = &row.Detail[i]
				break
			}
		}
		if slice == nil {
			row.Detail = append(row.Detail, SessionSlice{
				SessionID: e.SessionID, Tool: e.Tool, CWD: e.CWD, First: e.Time, Last: e.Time,
			})
			slice = &row.Detail[len(row.Detail)-1]
		}
		slice.CostUSD += e.CostUSD
		slice.Calls++
		slice.Input += e.Input
		slice.Output += e.Output
		slice.CacheRead += e.CacheRead
		slice.CacheWrite += e.CacheWrite
		if e.Time.Before(slice.First) {
			slice.First = e.Time
		}
		if e.Time.After(slice.Last) {
			slice.Last = e.Time
		}
		if !containsStr(slice.Models, e.Model) && e.Model != "" {
			slice.Models = append(slice.Models, e.Model)
		}
	}

	for _, e := range events {
		pr.Total += e.CostUSD
		switch {
		case e.GitBranch != "":
			addSlice(e.GitBranch, e)
			pr.Coverage.OnBranches += e.CostUSD
		case hasBranch[e.SessionID] && e.Time.Before(firstBranchAt[e.SessionID]):
			pr.Coverage.UnknownBefore += e.CostUSD
		default:
			pr.Coverage.NoBranchData += e.CostUSD
			if e.Tool != "" {
				noBranchProv[e.Tool] = true
			}
			if e.SessionID != "" {
				noBranchSess[e.SessionID] = true
			}
		}
	}
	pr.Coverage.NoBranchSessions = len(noBranchSess)
	for t := range noBranchProv {
		pr.Coverage.NoBranchProviders = append(pr.Coverage.NoBranchProviders, t)
	}
	sort.Strings(pr.Coverage.NoBranchProviders)

	for _, key := range rowOrder {
		row := rows[key]
		row.Sessions = len(sessionsPerBranch[key])
		for w := range worktrees[key] {
			row.Worktrees = append(row.Worktrees, w)
		}
		sort.Strings(row.Worktrees)
		sort.Slice(row.Detail, func(i, j int) bool { return row.Detail[i].CostUSD > row.Detail[j].CostUSD })
		pr.Branches = append(pr.Branches, *row)
	}
	sort.Slice(pr.Branches, func(i, j int) bool { return pr.Branches[i].CostUSD > pr.Branches[j].CostUSD })
	return pr
}

func sessionIDs(events []model.Event) []string {
	set := map[string]bool{}
	for _, e := range events {
		if e.SessionID != "" {
			set[e.SessionID] = true
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	return out
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func moneyText(v float64) string {
	neg := ""
	if v < 0 {
		neg = "-"
		v = -v
	}
	cents := int64(v*100 + 0.5)
	return neg + "$" + itoa(int(cents/100)) + "." + pad2(int(cents%100))
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	buf := [20]byte{}
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func pad2(n int) string {
	if n < 10 {
		return "0" + itoa(n)
	}
	return itoa(n)
}
