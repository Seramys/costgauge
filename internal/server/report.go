package server

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/model"
)

// report.go 是只读报表层：summary（汇总+逐日+预测）、usage（by=member/project/
// model/tool/category）、events / sessions（分页明细）。全部走 viewFor——
// 只能看自己的人拿到的就是自己的切面，报表和权限共用一个裁剪入口。

// reportRange 解析 from/to/days 查询参数。默认最近 30 天。
func reportRange(r *http.Request, now time.Time) (time.Time, time.Time) {
	to := now
	if v := r.URL.Query().Get("to"); v != "" {
		if t := model.ParseTime(v); !t.IsZero() {
			to = t
		}
	}
	from := to.AddDate(0, 0, -30)
	if v := r.URL.Query().Get("from"); v != "" {
		if t := model.ParseTime(v); !t.IsZero() {
			from = t
		}
	}
	if v := r.URL.Query().Get("days"); v != "" {
		if d, err := strconv.Atoi(v); err == nil && d > 0 && d <= 365 {
			from = to.AddDate(0, 0, -d)
		}
	}
	if from.After(to) {
		from, to = to, from
	}
	return from, to
}

// handleSummary GET /api/v1/summary?from=&to=&days= → 汇总 + 逐日 + 月度预测
// + 分组榜。成员身份只看到自己的；member 榜只有 teamWide 的人能拿到。
func (s *Server) handleSummary(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	now := s.now()
	from, to := reportRange(r, now)
	v := s.viewFor(p, from, to.AddDate(0, 0, 1))
	sum := v.summary()
	byDay := analytics.ByDayAt(len(v.ev), v.at, from, to)
	st := s.load()

	var members []model.Row
	if p.teamWide() {
		members = s.memberRows(v, st)
	}
	// 未计价占比是治理健康度的一部分：>5% 说明有模型不在价目表里。
	unpricedPct := 0.0
	if sum.Calls > 0 {
		unpricedPct = float64(sum.Unpriced) / float64(sum.Calls) * 100
	}
	writeJSON(w, map[string]any{
		"from": from, "to": to,
		"summary":       sum,
		"unpricedPct":   unpricedPct,
		"byDay":         byDay,
		"forecastMonth": analytics.ForecastAt(len(v.ev), v.at, now),
		"members":       members,
		"projects":      v.rows(func(e *model.Event) string { return e.Project }),
		"models":        v.rows(func(e *model.Event) string { return e.Model }),
		"tools":         v.rows(func(e *model.Event) string { return e.Tool }),
		"categories":    v.rows(func(e *model.Event) string { return e.Category }),
	})
}

// memberRows 按成员聚合，带名字。p 传 nil 时不过滤（团队报表用）。
func (s *Server) memberRows(v *teamView, st *state) []model.Row {
	rows := v.rows(func(e *model.Event) string { return e.MemberID })
	for i := range rows {
		rows[i].Name = st.memberName(rows[i].Name)
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i].CostUSD > rows[j].CostUSD })
	return rows
}

// handleUsage GET /api/v1/usage?by=member|project|model|tool|category|branch|day
func (s *Server) handleUsage(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	now := s.now()
	from, to := reportRange(r, now)
	v := s.viewFor(p, from, to.AddDate(0, 0, 1))
	st := s.load()
	by := strings.ToLower(ifEmptyStr(r.URL.Query().Get("by"), "project"))
	if by == "member" && !p.teamWide() {
		fail(w, 403, "forbidden: 按成员聚合需要 read:team")
		return
	}
	var rows []model.Row
	switch by {
	case "member":
		rows = s.memberRows(v, st)
	case "project":
		rows = v.rows(func(e *model.Event) string { return e.Project })
	case "model":
		rows = v.rows(func(e *model.Event) string { return e.Model })
	case "tool":
		rows = v.rows(func(e *model.Event) string { return e.Tool })
	case "category":
		rows = v.rows(func(e *model.Event) string { return e.Category })
	case "branch":
		rows = v.rows(func(e *model.Event) string { return e.GitBranch })
	case "day":
		days := analytics.ByDayAt(len(v.ev), v.at, from, to)
		writeJSON(w, map[string]any{"by": by, "from": from, "to": to, "days": days})
		return
	default:
		fail(w, 400, "by 只能是 member / project / model / tool / category / branch / day")
		return
	}
	writeJSON(w, map[string]any{"by": by, "from": from, "to": to, "rows": rows})
}

// handleEvents GET /api/v1/events?limit=&offset=&session=&member=
// 分页明细。read:sessions 才能看逐条；成员只能看自己的。
func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	q := r.URL.Query()
	limit := 100
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 && n <= 1000 {
		limit = n
	}
	offset := 0
	if n, err := strconv.Atoi(q.Get("offset")); err == nil && n > 0 {
		offset = n
	}
	now := s.now()
	// 明细允许拉长窗口：默认 7 天，够排障用。
	from := now.AddDate(0, 0, -7)
	to := now
	if q.Get("from") != "" || q.Get("to") != "" || q.Get("days") != "" {
		from, to = reportRange(r, now)
	}
	v := s.viewFor(p, from, to.AddDate(0, 0, 1))
	st := s.load()
	session := q.Get("session")
	memberFilter := q.Get("member")
	if memberFilter != "" && !p.teamWide() && memberFilter != p.MemberID {
		fail(w, 403, "forbidden")
		return
	}
	out := []map[string]any{}
	i := 0
	for _, e := range v.ev {
		if session != "" && e.SessionID != session {
			continue
		}
		if memberFilter != "" && e.MemberID != memberFilter {
			continue
		}
		i++
		if i <= offset {
			continue
		}
		if len(out) >= limit {
			break
		}
		out = append(out, eventView(e, st))
	}
	writeJSON(w, map[string]any{
		"events": out, "offset": offset, "limit": limit,
		"scanned": len(v.ev), "from": from, "to": to,
	})
}

// handleSessions GET /api/v1/sessions?limit=&offset= → 会话聚合表。
func (s *Server) handleSessions(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	q := r.URL.Query()
	limit := 50
	if n, err := strconv.Atoi(q.Get("limit")); err == nil && n > 0 && n <= 500 {
		limit = n
	}
	offset := 0
	if n, err := strconv.Atoi(q.Get("offset")); err == nil && n > 0 {
		offset = n
	}
	now := s.now()
	from, to := reportRange(r, now)
	v := s.viewFor(p, from, to.AddDate(0, 0, 1))
	sessions := model.AggregateAt(len(v.ev), v.at)
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].Start.After(sessions[j].Start) })
	if offset < len(sessions) {
		sessions = sessions[offset:]
	} else {
		sessions = nil
	}
	if len(sessions) > limit {
		sessions = sessions[:limit]
	}
	// 成员标注（teamWide 才有意义；member 视图里自己的会话名字就是自己）。
	st := s.load()
	type sessView struct {
		model.Session
		MemberID string `json:"memberId,omitempty"`
		Member   string `json:"member,omitempty"`
	}
	out := []sessView{}
	for _, ss := range sessions {
		mid := ""
		for _, e := range v.ev {
			if (e.SessionID != "" && e.SessionID == ss.ID) || (e.SessionID == "" && e.ID == ss.ID) {
				mid = e.MemberID
				break
			}
		}
		out = append(out, sessView{ss, mid, st.memberName(mid)})
	}
	writeJSON(w, map[string]any{
		"sessions": out, "offset": offset, "limit": limit,
		"from": from, "to": to,
	})
}

// eventView 是单条事件的对外形态：保留治理需要的字段，剥掉设备本地路径之外的
// 无关细节并不改动原始值。
func eventView(e *model.Event, st *state) map[string]any {
	return map[string]any{
		"id": e.ID, "time": e.Time, "tool": e.Tool, "provider": e.Provider,
		"model": e.Model, "project": e.Project, "session": e.SessionID,
		"inputTokens": e.Input, "outputTokens": e.Output,
		"cacheReadTokens": e.CacheRead, "cacheWriteTokens": e.CacheWrite,
		"costUsd": e.CostUSD, "costBasis": e.CostBasis, "costModel": e.CostModel,
		"priced": e.Priced, "speed": e.Speed, "webSearchRequests": e.WebSearch,
		"teamId": e.TeamID, "memberId": e.MemberID, "member": st.memberName(e.MemberID),
		"priceVersion": e.PriceVersion, "clientCostUsd": e.ClientCostUSD,
		"deviceId": e.DeviceID, "gitBranch": e.GitBranch, "category": e.Category,
	}
}
