package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/optimize"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/util"
)

// team 命令组：对着服务端的团队报表与治理面（预算/告警/审计/优化建议）。
// 数据全部来自服务端权威账本；本地只做展示。

func cmdTeam(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: meter team summary|members|budgets|alerts|audit|yield|optimize|pull")
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if !cfg.Linked() {
		fmt.Fprintln(os.Stderr, "未绑定团队。先 meter link --code XXX 或 meter link --server ... --token ...")
		return 2
	}
	switch args[0] {
	case "summary":
		return teamSummary(cfg, args[1:])
	case "members":
		return teamMembers(cfg)
	case "budgets":
		return teamBudgets(cfg)
	case "alerts":
		return teamAlerts(cfg)
	case "audit":
		if len(args) > 1 && args[1] == "verify" {
			return teamAuditVerify(cfg)
		}
		return teamAudit(cfg)
	case "yield":
		return teamYield(cfg)
	case "optimize":
		return teamOptimize(cfg, args[1:])
	case "pull":
		// 拉取策略 + guard pack：guard 的团队级预算从这里生效。
		if code := cmdPolicy([]string{"pull"}); code != 0 {
			return code
		}
		if err := pullGuardPack(cfg); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		fmt.Println("guard pack 已更新:", guardPackPath())
		return 0
	default:
		fmt.Fprintln(os.Stderr, "用法: meter team summary|members|budgets|alerts|audit|yield|optimize|pull")
		return 2
	}
}

func teamSummary(cfg *config.Config, args []string) int {
	fs := flag.NewFlagSet("team summary", flag.ContinueOnError)
	days := fs.Int("days", 30, "统计天数")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	var resp struct {
		Summary  analyticsSummaryView `json:"summary"`
		ByDay    []dayView            `json:"byDay"`
		Forecast float64              `json:"forecastMonth"`
		Unpriced float64              `json:"unpricedPct"`
		Members  []rowView            `json:"members"`
		Projects []rowView            `json:"projects"`
		Models   []rowView            `json:"models"`
	}
	url := fmt.Sprintf("%s/api/v1/summary?days=%d", cfg.ServerURL, *days)
	if err := getJSON(url, cfg.Token, &resp); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	s := resp.Summary
	fmt.Printf("团队 %d 天合计  %s   %d calls   %s tokens\n", *days,
		util.Money(s.CostUsd), s.Calls, util.Tokens(s.InputTokens+s.OutputTokens+s.CacheReadTokens))
	if s.UnpricedCalls > 0 {
		fmt.Printf("未计价    %d 次调用（%.1f%%）· 需要补价目表\n", s.UnpricedCalls, resp.Unpriced)
	}
	fmt.Printf("月度预测  %s\n", util.Money(resp.Forecast))
	fmt.Println()
	if len(resp.Members) > 0 {
		rows := [][]string{}
		for _, m := range resp.Members {
			rows = append(rows, []string{m.Name, m.CallsStr, util.Money(m.CostUsd), fmt.Sprintf("%.1f%%", m.Share)})
		}
		render.Table(os.Stdout, []render.Column{{Name: "成员"}, {Name: "调用", Align: 1}, {Name: "成本", Align: 1}, {Name: "占比", Align: 1}}, rows)
		fmt.Println()
	}
	rows := [][]string{}
	for i, d := range resp.ByDay {
		if i >= 14 {
			break
		}
		// 服务端的 date 是时间戳；展示只留日期部分。
		rows = append(rows, []string{strings.SplitN(d.Date, "T", 2)[0], util.Money(d.CostUsd), fmt.Sprint(d.Calls)})
	}
	render.Table(os.Stdout, []render.Column{{Name: "日期"}, {Name: "成本", Align: 1}, {Name: "调用", Align: 1}}, rows)
	return 0
}

// 三个视图结构体只挑 CLI 要展示的字段（服务端字段是超集，JSON 解码按名匹配）。
type analyticsSummaryView struct {
	CostUsd         float64 `json:"costUsd"`
	InputTokens     int64   `json:"inputTokens"`
	OutputTokens    int64   `json:"outputTokens"`
	CacheReadTokens int64   `json:"cacheReadTokens"`
	Calls           int     `json:"calls"`
	UnpricedCalls   int     `json:"unpriced"`
}
type dayView struct {
	Date    string  `json:"date"`
	CostUsd float64 `json:"costUsd"`
	Calls   int     `json:"calls"`
}
type rowView struct {
	Name     string  `json:"name"`
	CostUsd  float64 `json:"costUsd"`
	Calls    int     `json:"calls"`
	Share    float64 `json:"share"`
	CallsStr string  `json:"-"`
}

func teamMembers(cfg *config.Config) int {
	var resp struct {
		Users []struct {
			ID        string    `json:"id"`
			Name      string    `json:"name"`
			Email     string    `json:"email"`
			Role      string    `json:"role"`
			Active    bool      `json:"active"`
			LastSeen  time.Time `json:"lastSeen"`
			CostMonth float64   `json:"costMonth"`
		} `json:"users"`
	}
	if err := getJSON(cfg.ServerURL+"/api/v1/users", cfg.Token, &resp); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	rows := [][]string{}
	for _, u := range resp.Users {
		state := "在册"
		if !u.Active {
			state = "停用"
		}
		rows = append(rows, []string{u.Name, u.Email, u.Role, util.Money(u.CostMonth), state, timeAgo(u.LastSeen)})
	}
	render.Table(os.Stdout, []render.Column{{Name: "成员"}, {Name: "邮箱"}, {Name: "角色"}, {Name: "本月", Align: 1}, {Name: "状态"}, {Name: "最后在线"}}, rows)
	return 0
}

func teamBudgets(cfg *config.Config) int {
	var resp struct {
		Budgets []struct {
			Name   string  `json:"name"`
			Scope  string  `json:"scope"`
			Target string  `json:"target"`
			Period string  `json:"period"`
			Limit  float64 `json:"limit"`
			Warn   float64 `json:"warn"`
			Block  bool    `json:"block"`
			Status struct {
				Spent   float64 `json:"spent"`
				Carry   float64 `json:"carry"`
				Percent float64 `json:"percent"`
				Warned  bool    `json:"warned"`
				Over    bool    `json:"over"`
				Blocked int     `json:"blocked"`
			} `json:"status"`
		} `json:"budgets"`
	}
	if err := getJSON(cfg.ServerURL+"/api/v1/budgets", cfg.Token, &resp); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	rows := [][]string{}
	for _, b := range resp.Budgets {
		state := "正常"
		if b.Status.Over {
			state = "超支"
		} else if b.Status.Warned {
			state = "预警"
		}
		rows = append(rows, []string{
			b.Name, b.Scope, b.Target, b.Period,
			util.Money(b.Limit + b.Status.Carry), util.Money(b.Status.Spent),
			fmt.Sprintf("%.0f%% %s", b.Status.Percent, render.Bar(b.Status.Percent, 12)),
			state + fmt.Sprintf(" · 拦截%d", b.Status.Blocked),
		})
	}
	render.Table(os.Stdout, []render.Column{{Name: "名称"}, {Name: "范围"}, {Name: "对象"}, {Name: "周期"}, {Name: "预算", Align: 1}, {Name: "已用", Align: 1}, {Name: "进度"}, {Name: "状态"}}, rows)
	return 0
}

func teamAlerts(cfg *config.Config) int {
	var resp struct {
		Events []struct {
			ID       string    `json:"id"`
			At       time.Time `json:"at"`
			Rule     string    `json:"ruleName"`
			Metric   string    `json:"metric"`
			Severity string    `json:"severity"`
			Subject  string    `json:"subject"`
			Message  string    `json:"message"`
			Value    float64   `json:"value"`
		} `json:"events"`
	}
	if err := getJSON(cfg.ServerURL+"/api/v1/alerts/events?limit=30", cfg.Token, &resp); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	if len(resp.Events) == 0 {
		fmt.Println("还没有告警事件。")
		return 0
	}
	rows := [][]string{}
	for _, e := range resp.Events {
		rows = append(rows, []string{timeOrEmpty(e.At), e.Severity, e.Rule, e.Subject, e.Message})
	}
	render.Table(os.Stdout, []render.Column{{Name: "时间"}, {Name: "级别"}, {Name: "规则"}, {Name: "对象"}, {Name: "内容"}}, rows)
	return 0
}

// teamAuditVerify 校验服务端审计哈希链有没有被人改过。
// 合规最常问："日志能不能自证清白？"——这里给出可验证的答案。
func teamAuditVerify(cfg *config.Config) int {
	var res struct {
		Verified    bool   `json:"verified"`
		Entries     int    `json:"entries"`
		BrokenAtSeq int64  `json:"brokenAtSeq"`
		Note        string `json:"note"`
	}
	if err := getJSON(cfg.ServerURL+"/api/v1/audit?verify=1", cfg.Token, &res); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	if res.Verified {
		fmt.Printf("审计链完整 ✓（校验 %d 条，逐条链式哈希匹配）\n", res.Entries)
		return 0
	}
	fmt.Printf("审计链在第 %d 条断开 ✗ — 有人改动过历史记录\n", res.BrokenAtSeq)
	return 1
}
func teamAudit(cfg *config.Config) int {
	var resp struct {
		Entries []struct {
			Seq    int64     `json:"seq"`
			Time   time.Time `json:"time"`
			Actor  string    `json:"actor"`
			Action string    `json:"action"`
			Object string    `json:"object"`
			Result string    `json:"result"`
		} `json:"entries"`
	}
	if err := getJSON(cfg.ServerURL+"/api/v1/audit?limit=30", cfg.Token, &resp); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	rows := [][]string{}
	for _, e := range resp.Entries {
		rows = append(rows, []string{fmt.Sprint(e.Seq), timeOrEmpty(e.Time), e.Actor, e.Action, e.Object, e.Result})
	}
	render.Table(os.Stdout, []render.Column{{Name: "#"}, {Name: "时间"}, {Name: "操作者"}, {Name: "动作"}, {Name: "对象"}, {Name: "结果"}}, rows)
	return 0
}

func teamYield(cfg *config.Config) int {
	if len(cfg.ServerURL) == 0 {
		return 2
	}
	var resp struct {
		Members []struct {
			Name       string  `json:"name"`
			CostUsd    float64 `json:"costUsd"`
			Sessions   int     `json:"sessions"`
			Attributed int     `json:"attributed"`
			Totals     map[string]struct {
				Sessions int     `json:"sessions"`
				CostUsd  float64 `json:"costUsd"`
				Commits  int     `json:"commits"`
			} `json:"totals"`
		} `json:"members"`
		AttributionRate float64 `json:"attributionRate"`
	}
	period := time.Now().Format("2006-01")
	if err := getJSON(cfg.ServerURL+"/api/v1/yield/report?period="+period, cfg.Token, &resp); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	rows := [][]string{}
	for _, m := range resp.Members {
		coding := m.Totals["coding"].CostUsd + m.Totals["Coding"].CostUsd
		rows = append(rows, []string{m.Name, util.Money(m.CostUsd), fmt.Sprint(m.Sessions),
			fmt.Sprintf("%d (%.0f%%)", m.Attributed, attrRate(m.Sessions, m.Attributed)),
			util.Money(coding)})
	}
	render.Table(os.Stdout, []render.Column{{Name: "成员"}, {Name: "成本", Align: 1}, {Name: "会话", Align: 1}, {Name: "已归因", Align: 1}, {Name: "编码类", Align: 1}}, rows)
	fmt.Printf("\n归因率 %.0f%%（明细: meter yield 本地跑, meter team yield 由服务端汇总）\n", resp.AttributionRate)
	return 0
}

func teamOptimize(cfg *config.Config, args []string) int {
	if len(args) > 0 && args[0] == "scan" {
		var resp struct {
			Report struct {
				Health struct {
					Score int    `json:"score"`
					Grade string `json:"grade"`
				} `json:"health"`
				Period   string `json:"period"`
				Findings []struct {
					ID      string  `json:"id"`
					Title   string  `json:"title"`
					Class   string  `json:"class"`
					Impact  string  `json:"impact"`
					SaveUSD float64 `json:"saveUsd"`
				} `json:"findings"`
			} `json:"report"`
		}
		if err := postJSON(cfg.ServerURL+"/api/v1/optimize", cfg.Token, map[string]any{}, &resp); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		fmt.Printf("团队健康分 %d (%s) · %s · %d 条发现\n\n",
			resp.Report.Health.Score, resp.Report.Health.Grade, resp.Report.Period, len(resp.Report.Findings))
		rows := [][]string{}
		for _, f := range resp.Report.Findings {
			rows = append(rows, []string{f.ID, f.Title, f.Class, f.Impact, util.Money(f.SaveUSD)})
		}
		render.Table(os.Stdout, []render.Column{{Name: "检测项"}, {Name: "标题"}, {Name: "处置"}, {Name: "影响"}, {Name: "可省", Align: 1}}, rows)
		return 0
	}
	var resp struct {
		Recommendations []struct {
			FindingID  string  `json:"findingId"`
			Title      string  `json:"title"`
			Prevalence int     `json:"prevalence"`
			SaveUSD    float64 `json:"saveUsd"`
			Auto       bool    `json:"auto"`
			Status     string  `json:"status"`
		} `json:"recommendations"`
	}
	if err := getJSON(cfg.ServerURL+"/api/v1/recommendations", cfg.Token, &resp); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	if len(resp.Recommendations) == 0 {
		fmt.Println("还没有聚合建议。成员本地 meter optimize 后会自动上报摘要。")
		return 0
	}
	rows := [][]string{}
	for _, r := range resp.Recommendations {
		auto := ""
		if r.Auto {
			auto = "可自动修复"
		}
		rows = append(rows, []string{r.FindingID, r.Title, fmt.Sprint(r.Prevalence), util.Money(r.SaveUSD), r.Status, auto})
	}
	render.Table(os.Stdout, []render.Column{{Name: "检测项"}, {Name: "标题"}, {Name: "命中人数", Align: 1}, {Name: "合计可省", Align: 1}, {Name: "状态"}, {Name: ""}}, rows)
	return 0
}

func attrRate(total, part int) float64 {
	if total == 0 {
		return 0
	}
	return float64(part) / float64(total) * 100
}

// ---------------- guard pack（团队预算的客户端执行） ----------------

func guardPackPath() string { return filepath.Join(config.Dir(), "guardpack.json") }

type teamGuardPack struct {
	TeamID        string           `json:"teamId"`
	TeamName      string           `json:"teamName,omitempty"`
	MemberID      string           `json:"memberId,omitempty"`
	PolicyVersion int              `json:"policyVersion"`
	BundleVersion int              `json:"bundleVersion"`
	IssuedAt      time.Time        `json:"issuedAt"`
	ExpiresAt     time.Time        `json:"expiresAt"`
	Limits        []teamGuardLimit `json:"limits"`
	SessionCaps   teamSessionCaps  `json:"sessionCaps"`
}

type teamGuardLimit struct {
	BudgetID string  `json:"budgetId"`
	Name     string  `json:"name"`
	Scope    string  `json:"scope"`
	Target   string  `json:"target,omitempty"`
	Period   string  `json:"period"`
	Limit    float64 `json:"limit"`
	Carry    float64 `json:"carry"`
	Spent    float64 `json:"spent"`
	Hard     bool    `json:"hard"`
	Warn     float64 `json:"warn"`
}

type teamSessionCaps struct {
	SoftCapUSD    float64 `json:"softCapUsd,omitempty"`
	HardCapUSD    float64 `json:"hardCapUsd,omitempty"`
	CheckpointUSD float64 `json:"checkpointUsd,omitempty"`
}

func pullGuardPack(cfg *config.Config) error {
	var resp struct {
		GuardPack       json.RawMessage      `json:"guardPack"`
		Recommendations []teamRecommendation `json:"recommendations"`
	}
	if err := getJSON(cfg.ServerURL+"/api/v1/bundle", cfg.Token, &resp); err != nil {
		return err
	}
	if len(resp.GuardPack) == 0 {
		return fmt.Errorf("服务端未返回 guard pack")
	}
	if err := os.WriteFile(guardPackPath(), resp.GuardPack, 0o600); err != nil {
		return err
	}
	// 团队建议一并落盘：本地 meter optimize 以它为默认标注（只有摘要，无文件内容）。
	if resp.Recommendations == nil {
		resp.Recommendations = []teamRecommendation{}
	}
	if data, err := json.Marshal(resp.Recommendations); err == nil {
		_ = os.WriteFile(teamRecsPath(), data, 0o600)
	}
	return nil
}

func teamRecsPath() string { return filepath.Join(config.Dir(), "recommendations.json") }

// teamRecommendation 是服务端聚合后的团队建议摘要（无文件内容，只有计数与金额）。
type teamRecommendation struct {
	FindingID  string  `json:"findingId"`
	Title      string  `json:"title"`
	Prevalence int     `json:"prevalence"`
	SaveUSD    float64 `json:"saveUsd"`
	Auto       bool    `json:"auto"`
	Status     string  `json:"status"`
}

// loadTeamRecs 读团队推荐；未绑定团队或文件损坏时返回 nil（本地行为不变）。
func loadTeamRecs() []teamRecommendation {
	data, err := os.ReadFile(teamRecsPath())
	if err != nil {
		return nil
	}
	var recs []teamRecommendation
	if json.Unmarshal(data, &recs) != nil {
		return nil
	}
	out := recs[:0]
	for _, r := range recs {
		if r.Status == "open" {
			out = append(out, r)
		}
	}
	return out
}

// uploadFindings 把本地 optimize 扫描的脱敏摘要报给服务端，团队建议由它聚合。
// 只上报 id/标题/档位/金额与自动修复计划（路径级）；证据明细不出本机。
// 静默执行：上报失败不影响 sync 本身，下轮再试。
func uploadFindings(cfg *config.Config) {
	_, allEvents, err := LoadDataset()
	if err != nil {
		return
	}
	now := time.Now()
	from, to, _ := analytics.RangeFor("30d", now)
	ev := FilterEvents(allEvents, from, to)
	setup := optimize.ScanSetup(home())
	seen := map[string]bool{}
	for _, e := range ev {
		if e.CWD == "" || seen[e.CWD] {
			continue
		}
		seen[e.CWD] = true
		if fileExists(e.CWD) {
			setup.Merge(optimize.ScanProjectSetup(home(), e.CWD))
		}
	}
	rep := optimize.Build(ev, setup, optimize.LoadSkillUsage(home()), "30d", to.Sub(from), now)
	for i := range rep.Findings {
		rep.Findings[i].Evidence = nil
	}
	var out struct {
		Accepted int `json:"accepted"`
	}
	_ = postJSON(cfg.ServerURL+"/api/v1/findings", cfg.Token,
		map[string]any{"findings": rep.Findings, "generated": now}, &out)
}

// loadGuardPack 读本地 guard pack；过期（>72h）视为不可用，客户端回落本地预算。
func loadGuardPack() *teamGuardPack {
	data, err := os.ReadFile(guardPackPath())
	if err != nil {
		return nil
	}
	var gp teamGuardPack
	if json.Unmarshal(data, &gp) != nil {
		return nil
	}
	if !gp.ExpiresAt.IsZero() && time.Now().After(gp.ExpiresAt.Add(72*time.Hour)) {
		return nil
	}
	return &gp
}

// teamSpendFor 计算 guard pack 某条限制在本地的「未同步增量」：
// 服务端 spent 只到上次同步，最后一次同步之后本地新花的要补上。
func teamSpendFor(gp *teamGuardPack, cfg *config.Config, events []model.Event, l teamGuardLimit, now time.Time) float64 {
	since := cfg.LastSync
	if since.IsZero() {
		since = now.AddDate(0, 0, -1)
	}
	var from, to time.Time
	switch l.Period {
	case "day":
		from = time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		to = now
	case "quarter":
		qm := (int(now.Month())-1)/3*3 + 1
		from = time.Date(now.Year(), time.Month(qm), 1, 0, 0, 0, 0, now.Location())
		to = now
	default: // month
		from = time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, now.Location())
		to = now
	}
	total := 0.0
	for i := range events {
		e := &events[i]
		if e.Time.Before(from) || e.Time.After(to) || e.Time.Before(since) {
			continue
		}
		if !guardLimitMatches(l, gp.MemberID, e) {
			continue
		}
		total += e.CostUSD
	}
	return l.Spent + total
}

func guardLimitMatches(l teamGuardLimit, memberID string, e *model.Event) bool {
	switch l.Scope {
	case "team":
		return true
	case "member":
		return memberID == "" || strings.EqualFold(l.Target, memberID)
	case "project":
		return strings.EqualFold(l.Target, e.Project)
	case "model":
		return strings.EqualFold(l.Target, e.Model)
	case "tool":
		return strings.EqualFold(l.Target, e.Tool)
	}
	return false
}

// checkTeamLimits 是 guardCheck 里团队预算的执行点：先硬后软。
// 返回 (blockReason, warnText, budgetID)；budgetID 让阻断回执能落到
// 具体那条预算上，管理员才看得出「哪条红线拦的」。
func checkTeamLimits(gp *teamGuardPack, cfg *config.Config, events []model.Event, now time.Time) (string, string, string) {
	if gp == nil {
		return "", "", ""
	}
	// 会话级上限直接映射到今天的本地花费。
	if gp.SessionCaps.HardCapUSD > 0 {
		dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		today := 0.0
		for i := range events {
			if !events[i].Time.Before(dayStart) {
				today += events[i].CostUSD
			}
		}
		if today >= gp.SessionCaps.HardCapUSD {
			return fmt.Sprintf("Meter Guard（团队）：今日已花 %s，达到团队日上限 %s。", util.Money(today), util.Money(gp.SessionCaps.HardCapUSD)), "", "session-day"
		}
		if gp.SessionCaps.SoftCapUSD > 0 && today >= gp.SessionCaps.SoftCapUSD {
			return "", fmt.Sprintf("今日已花 %s，接近团队日上限 %s。", util.Money(today), util.Money(gp.SessionCaps.SoftCapUSD)), ""
		}
	}
	for _, l := range gp.Limits {
		if !l.Hard || l.Limit <= 0 {
			continue
		}
		total := teamSpendFor(gp, cfg, events, l, now)
		limit := l.Limit + l.Carry
		if l.Warn > 0 && l.Warn < 100 && total >= limit*l.Warn/100 && total < limit {
			return "", fmt.Sprintf("%s 已用 %s / %s（%.0f%%），接近团队预算。", l.Name, util.Money(total), util.Money(limit), total/limit*100), ""
		}
		if total >= limit {
			return fmt.Sprintf("Meter Guard（团队）：%s 已超预算（%s / %s）。", l.Name, util.Money(total), util.Money(limit)), "", l.BudgetID
		}
	}
	return "", "", ""
}

// ---------------- 阻断回执 ----------------

func receiptsPath() string { return filepath.Join(config.Dir(), "receipts.jsonl") }

// recordBlockReceipt 把一次真实阻断记在本地，sync 时上报服务端，
// 管理员就能核对「策略下发后到底拦了几次」。
func recordBlockReceipt(kind, reason, budgetID string) {
	rec := map[string]any{
		"scope": kind, "reason": reason, "at": time.Now().UTC(),
		"sessionId": os.Getenv("CLAUDE_SESSION_ID"),
	}
	if budgetID != "" {
		rec["budgetId"] = budgetID
	}
	data, err := json.Marshal(rec)
	if err != nil {
		return
	}
	f, err := os.OpenFile(receiptsPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return
	}
	defer f.Close()
	_, _ = f.Write(append(data, '\n'))
}

// flushReceipts 把本地攒的回执交给服务端，成功后清空。
func flushReceipts(cfg *config.Config) {
	data, err := os.ReadFile(receiptsPath())
	if err != nil || len(data) == 0 {
		return
	}
	type receiptIn struct {
		Scope     string    `json:"scope"`
		Reason    string    `json:"reason"`
		SessionID string    `json:"sessionId"`
		At        time.Time `json:"at"`
	}
	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	receipts := []receiptIn{}
	for _, ln := range lines {
		var r receiptIn
		if json.Unmarshal([]byte(ln), &r) == nil {
			receipts = append(receipts, r)
		}
	}
	if len(receipts) == 0 {
		return
	}
	var out struct {
		Accepted int `json:"accepted"`
	}
	if err := postJSON(cfg.ServerURL+"/api/v1/receipts", cfg.Token, map[string]any{"receipts": receipts}, &out); err != nil {
		return // 下次 sync 再试，不丢
	}
	_ = os.Remove(receiptsPath())
}

// sortRows 按第一列排序（审计/明细的稳定输出）。
func sortRows(rows [][]string) {
	sort.Slice(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
}
