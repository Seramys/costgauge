package server

import (
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/optimize"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/store"
	"github.com/meter-dev/meter/internal/yield"
)

// ---------------- 团队级 optimize ----------------

// Recommendation 是团队层的一条优化建议：成员本地的 optimize 扫描把「脱敏
// 摘要」（finding id + 影响档位 + 节省额）上报上来，服务端按 finding 聚合出
// 「多少人中招、合计能省多少」，再决定哪些值得团队统一推。
// 只收摘要与金额，不收会话内容 / 文件路径 / prompt。
type Recommendation struct {
	ID         string         `json:"id"`
	TeamID     string         `json:"teamId"`
	FindingID  string         `json:"findingId"`
	Title      string         `json:"title"`
	Desc       string         `json:"desc,omitempty"`
	Class      string         `json:"class"`
	Impact     string         `json:"impact"`
	Basis      string         `json:"basis"`
	SaveUSD    float64        `json:"saveUsd"` // 团队合计（各成员上报之和）
	SaveTokens int64          `json:"saveTokens"`
	Prevalence int            `json:"prevalence"` // 命中成员数
	Members    []string       `json:"members,omitempty"`
	Plan       *optimize.Plan `json:"plan,omitempty"`
	// Auto 表示有确定性 Plan，可以由管理员推 / 团队统一应用。
	Auto      bool      `json:"auto"`
	Status    string    `json:"status"` // open | dismissed | done
	FirstSeen time.Time `json:"firstSeen"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func (s *Server) handleOptimize(w http.ResponseWriter, r *http.Request, p Principal) {
	// 服务端直接对团队账本跑检测器：只覆盖事件型检测（上下文过重、重试、
	// 垃圾读取……）；配置型检测（CLAUDE.md 过大、MCP 治理）需要读成员本机
	// 的文件，服务端没有那些文件，成员本地 `meter optimize` + findings 上报
	// 才是全量口径。
	if r.Method == http.MethodGet {
		key := "report|" + p.TeamID
		var rep teamScan
		if found, _ := s.docs.Get(docRecommend, key, &rep); found && time.Since(rep.Generated) < time.Hour {
			writeJSON(w, map[string]any{"report": rep, "cached": true})
			return
		}
		fail(w, 404, "暂无团队扫描结果，POST /api/v1/optimize 触发一次")
		return
	}
	if r.Method != http.MethodPost || !p.can("admin") && !p.can("manage:project") {
		fail(w, 405, "method not allowed / 需要 admin 或 owner")
		return
	}
	now := s.now()
	from := now.AddDate(0, 0, -30)
	if d, err := strconv.Atoi(r.URL.Query().Get("days")); err == nil && d > 0 && d <= 365 {
		from = now.AddDate(0, 0, -d)
	}
	v := s.teamView(p.TeamID, from, now.Add(time.Minute))
	// 指针视图 → 值切片：Detectors 的入参是值切片（30 天窗口量级可控）。
	events := make([]model.Event, 0, len(v.ev))
	for _, e := range v.ev {
		events = append(events, *e)
	}
	findings := optimize.Detectors(optimize.Input{
		Events:      events,
		Setup:       optimize.Setup{}, // 服务端无成员配置文件，配置型检测不会产生结果
		Now:         now,
		PeriodStart: from,
		Window:      now.Sub(from),
	})
	rep := teamScan{
		TeamID: p.TeamID, Generated: now,
		Period:   from.Format("2006-01-02") + "~" + now.Format("2006-01-02"),
		Health:   optimize.HealthFromFindings(findings),
		Findings: findings,
		Scanned:  len(events),
	}
	if err := s.docs.Put(docRecommend, "report|"+p.TeamID, rep); err != nil {
		fail(w, 500, err.Error())
		return
	}
	s.audit(r, p, "optimize-scan", p.TeamID+" "+rep.Period, "success")
	writeJSON(w, map[string]any{"report": rep, "cached": false})
}

// teamScan 是团队级扫描报告的落盘形态。
type teamScan struct {
	TeamID    string             `json:"teamId"`
	Generated time.Time          `json:"generated"`
	Period    string             `json:"period"`
	Health    optimize.Health    `json:"health"`
	Findings  []optimize.Finding `json:"findings"`
	Scanned   int                `json:"scannedEvents"`
}

// handleFindings 是成员上报本地扫描摘要的入口（POST /api/v1/findings）。
// 成员只能上报自己的；memberID 取 principal，不信任 body。
func (s *Server) handleFindings(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	var in struct {
		Findings  []optimize.Finding `json:"findings"`
		Generated time.Time          `json:"generated"`
	}
	if !s.decode(w, r, &in, 4<<20) {
		return
	}
	if len(in.Findings) > 200 {
		fail(w, 413, "findings 过多（上限 200）")
		return
	}
	now := time.Now()
	err := s.update(func(nx *state) error {
		for _, f := range in.Findings {
			if strings.TrimSpace(f.ID) == "" || f.SaveUSD < 0 {
				continue
			}
			id := p.TeamID + "|" + f.ID
			var rec Recommendation
			found := false
			for i := range nx.recommends {
				if nx.recommends[i].ID == "rec|"+id {
					rec = nx.recommends[i]
					found = true
					break
				}
			}
			if !found {
				rec = Recommendation{
					ID: "rec|" + id, TeamID: p.TeamID, FindingID: f.ID,
					Title: cleanText(f.Title, 200), Desc: cleanText(f.Desc, 600),
					Class: string(f.Class), Impact: string(f.Impact), Basis: string(f.Basis),
					Plan: f.Plan, Auto: f.Plan != nil && len(f.Plan.Edits) > 0,
					Status: "open", FirstSeen: now,
				}
			}
			if !containsStr(rec.Members, ifEmptyStr(p.MemberID, p.TokenID)) {
				rec.Members = append(rec.Members, ifEmptyStr(p.MemberID, p.TokenID))
			}
			rec.Prevalence = len(rec.Members)
			rec.SaveUSD = round2(rec.SaveUSD + f.SaveUSD)
			rec.SaveTokens += f.SaveTokens
			rec.UpdatedAt = now
			// 内存态同步维护：bundle / 推荐列表直接读 state，不能只落 docs。
			replaced := false
			for i := range nx.recommends {
				if nx.recommends[i].ID == rec.ID {
					nx.recommends[i] = rec
					replaced = true
					break
				}
			}
			if !replaced {
				nx.recommends = append(nx.recommends, rec)
			}
			if err := s.docs.Put(docRecommend, "rec|"+id, rec); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	s.audit(r, p, "findings-upload", p.TeamID+" "+itoa(len(in.Findings))+" 条", "success")
	writeJSON(w, map[string]any{"ok": true, "accepted": len(in.Findings)})
}

// handleRecommendations 输出聚合后的团队建议列表（GET），管理员可改状态
// （POST /api/v1/recommendations/{id} → {status: dismissed|done}）。
func (s *Server) handleRecommendations(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method == http.MethodGet {
		recs, err := store.LoadDocs[Recommendation](s.docs, docRecommend)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		out := []Recommendation{}
		statusFilter := r.URL.Query().Get("status")
		for _, rec := range recs {
			if rec.TeamID != p.TeamID || !strings.HasPrefix(rec.ID, "rec|") {
				continue
			}
			if statusFilter != "" && rec.Status != statusFilter {
				continue
			}
			out = append(out, rec)
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].SaveUSD != out[j].SaveUSD {
				return out[i].SaveUSD > out[j].SaveUSD
			}
			return out[i].Prevalence > out[j].Prevalence
		})
		writeJSON(w, map[string]any{"recommendations": out})
		return
	}
	if r.Method != http.MethodPost || !p.can("admin") && !p.can("manage:project") {
		fail(w, 405, "method not allowed / 需要 admin 或 owner")
		return
	}
	id := pathID(r, "/api/v1/recommendations/")
	var in struct {
		Status string `json:"status"`
	}
	if !s.decode(w, r, &in, 64<<10) {
		return
	}
	if in.Status != "open" && in.Status != "dismissed" && in.Status != "done" {
		fail(w, 400, "status 只能是 open / dismissed / done")
		return
	}
	var rec Recommendation
	foundRec := false
	if err := s.update(func(nx *state) error {
		for i := range nx.recommends {
			if nx.recommends[i].ID == id && nx.recommends[i].TeamID == p.TeamID {
				rec = nx.recommends[i]
				foundRec = true
				rec.Status, rec.UpdatedAt = in.Status, time.Now()
				nx.recommends[i] = rec
				break
			}
		}
		if !foundRec {
			return errf(404, "建议不存在")
		}
		return s.docs.Put(docRecommend, id, rec)
	}); err != nil {
		s.writeErr(w, err)
		return
	}
	s.audit(r, p, "recommendation-status", id+" → "+in.Status, "success")
	writeJSON(w, map[string]any{"recommendation": rec})
}

func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }

// ---------------- 团队 yield（投入产出） ----------------

// handleYieldUpload 收成员本地 `meter yield --json` 的报告（服务端读不到
// 成员仓库的 git 历史，归因只能在本地做）。按 团队|账期|成员 落盘。
func (s *Server) handleYieldUpload(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	var rep yield.Report
	if !s.decode(w, r, &rep, 8<<20) {
		return
	}
	if rep.Period == "" {
		fail(w, 400, "report.period 必填")
		return
	}
	// 成员身份从 token 推，不信任 body 里的任何字段。
	doc := yieldDoc{
		TeamID: p.TeamID, MemberID: p.MemberID,
		Report: rep, UploadedAt: time.Now(),
	}
	id := p.TeamID + "|" + rep.Period + "|" + ifEmptyStr(p.MemberID, p.TokenID)
	if err := s.docs.Put(docYield, id, doc); err != nil {
		fail(w, 500, err.Error())
		return
	}
	s.audit(r, p, "yield-upload", id, "success")
	writeJSON(w, map[string]any{"ok": true})
}

// yieldDoc 是成员上报 yield 报告的落盘形态（key 归属写在文档里，
// 因为 DocStore 读回来只有值、没有 key）。
type yieldDoc struct {
	TeamID     string       `json:"teamId"`
	MemberID   string       `json:"memberId"`
	Report     yield.Report `json:"report"`
	UploadedAt time.Time    `json:"uploadedAt"`
}

// handleYieldReport 把成员上报的 yield 报告汇总成团队口径：四类金额合计、
// 每人每会话平均、归因率（有 commits 的会话占比）。
func (s *Server) handleYieldReport(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	period := r.URL.Query().Get("period")
	docs, err := store.LoadDocs[yieldDoc](s.docs, docYield)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	st := s.load()
	type memberYield struct {
		MemberID   string                          `json:"memberId"`
		Name       string                          `json:"name"`
		Period     string                          `json:"period"`
		Totals     map[yield.Category]yield.Totals `json:"totals"`
		Sessions   int                             `json:"sessions"`
		Attributed int                             `json:"attributed"`
	}
	byMember := map[string]*memberYield{}
	for _, doc := range docs {
		if period != "" && doc.Report.Period != period {
			continue
		}
		if doc.TeamID != p.TeamID {
			continue
		}
		memberID := ifEmptyStr(doc.MemberID, "unknown")
		my := byMember[memberID]
		if my == nil {
			my = &memberYield{MemberID: memberID, Name: st.memberName(memberID), Totals: map[yield.Category]yield.Totals{}}
			byMember[memberID] = my
		}
		if doc.Report.Period > my.Period {
			my.Period = doc.Report.Period
		}
		for cat, t := range doc.Report.Totals {
			agg := my.Totals[cat]
			agg.Sessions += t.Sessions
			agg.CostUSD += t.CostUSD
			agg.Commits += t.Commits
			my.Totals[cat] = agg
		}
		for _, res := range doc.Report.Results {
			my.Sessions++
			if len(res.Commits) > 0 {
				my.Attributed++
			}
		}
	}
	out := []memberYield{}
	for _, my := range byMember {
		out = append(out, *my)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MemberID < out[j].MemberID })
	var cost float64
	var sessions, attributed int
	for _, my := range out {
		for _, t := range my.Totals {
			cost += t.CostUSD
		}
		sessions += my.Sessions
		attributed += my.Attributed
	}
	rate := 0.0
	if sessions > 0 {
		rate = float64(attributed) / float64(sessions) * 100
	}
	writeJSON(w, map[string]any{
		"period":          period,
		"members":         out,
		"costUsd":         round2(cost),
		"sessions":        sessions,
		"attributed":      attributed,
		"attributionRate": rate,
		"note":            "归因在成员本地完成（git 历史在成员机器上），这里只汇总各成员上报的结果。",
	})
}

// ---------------- 价目表管理（write:finance / admin） ----------------

// PricingConfig 是服务端价目覆盖的落盘形态（docPricing "server"）：
// 别名、折扣、单模型覆盖。启动时经 applyPricing 应用，重算走 repriceAll。
type PricingConfig struct {
	Aliases   map[string]string        `json:"aliases,omitempty"`
	Discounts map[string]float64       `json:"discounts,omitempty"`
	Overrides map[string]pricing.Price `json:"overrides,omitempty"`
	Note      string                   `json:"note,omitempty"`
}

func (s *Server) applyPricing(pc PricingConfig) {
	if len(pc.Aliases) > 0 {
		pricing.SetAliases(pc.Aliases)
	}
	if len(pc.Discounts) > 0 {
		pricing.SetDiscounts(pc.Discounts)
	}
	for m, p := range pc.Overrides {
		_ = pricing.Override(m, p)
	}
}

func (s *Server) handlePricing(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		entries := pricing.List()
		type entryView struct {
			Model  string        `json:"model"`
			Price  pricing.Price `json:"price"`
			Source string        `json:"source"`
		}
		out := []entryView{}
		for _, e := range entries {
			out = append(out, entryView{e.Model, e.Price, e.Source})
		}
		writeJSON(w, map[string]any{
			"version":     pricing.Version(),
			"fingerprint": pricing.Fingerprint(),
			"catalogSize": pricing.CatalogSize(),
			"entries":     out,
		})
	case http.MethodPut:
		if !p.can("admin") && !p.can("write:finance") {
			fail(w, 403, "forbidden: 需要 admin 或 write:finance")
			return
		}
		var in struct {
			Model string         `json:"model"`
			Price *pricing.Price `json:"price"` // null = 移除覆盖
		}
		if !s.decode(w, r, &in, 64<<10) {
			return
		}
		in.Model = pricing.Normalize(strings.TrimSpace(in.Model))
		if in.Model == "" {
			fail(w, 400, "model 必填")
			return
		}
		before := pricing.Fingerprint()
		var err error
		if in.Price == nil {
			err = pricing.RemoveOverride(in.Model)
		} else {
			err = pricing.Override(in.Model, *in.Price)
		}
		if err != nil {
			fail(w, 400, err.Error())
			return
		}
		// 覆盖进 state + 落盘，重启后仍生效。
		if err := s.update(func(nx *state) error {
			if nx.pricing.Overrides == nil {
				nx.pricing.Overrides = map[string]pricing.Price{}
			}
			if in.Price == nil {
				delete(nx.pricing.Overrides, in.Model)
			} else {
				nx.pricing.Overrides[in.Model] = *in.Price
			}
			return s.docs.Put(docPricing, "server", nx.pricing)
		}); err != nil {
			fail(w, 500, err.Error())
			return
		}
		changed := s.repriceAll(p.TeamID)
		s.audit(r, p, "pricing-set", in.Model+" (重算 "+itoa(changed)+" 条)", "success")
		writeJSON(w, map[string]any{
			"ok": true, "model": in.Model, "removed": in.Price == nil,
			"repricedEvents": changed,
			"version":        pricing.Version(), "fingerprintBefore": before, "fingerprint": pricing.Fingerprint(),
		})
	default:
		fail(w, 405, "method not allowed")
	}
}
