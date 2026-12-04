package server

import (
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

// ---------------- 成本中心 ----------------

// CostCenter 是成本中心：一组确定性匹配规则把事件归到某个部门 / 产品线。
// 事件按声明顺序匹配，先命中先归属；都没命中归「未分配」。
type CostCenter struct {
	ID        string    `json:"id"`
	TeamID    string    `json:"teamId"`
	Name      string    `json:"name"`
	Code      string    `json:"code,omitempty"` // 财务编码（如 CC-0102）
	Owner     string    `json:"owner,omitempty"`
	Rules     []CCRule  `json:"rules"`
	CreatedAt time.Time `json:"createdAt"`
}

type CCRule struct {
	Field string `json:"field"` // project | cwd | model | tool | branch | member
	Op    string `json:"op"`    // eq | prefix | contains | regex
	Value string `json:"value"`
}

var ccReCache = map[string]*regexp.Regexp{}

func (cc *CostCenter) matches(e *model.Event) bool {
	for _, r := range cc.Rules {
		var field string
		switch strings.ToLower(r.Field) {
		case "project":
			field = e.Project
		case "cwd":
			field = e.CWD
		case "model":
			field = e.Model
		case "tool":
			field = e.Tool
		case "branch":
			field = e.GitBranch
		case "member":
			field = e.MemberID
		default:
			continue
		}
		if matchRule(r, field) {
			return true
		}
	}
	return false
}

func matchRule(r CCRule, v string) bool {
	switch r.Op {
	case "eq":
		return strings.EqualFold(v, r.Value)
	case "prefix":
		return strings.HasPrefix(strings.ToLower(v), strings.ToLower(r.Value))
	case "contains":
		return strings.Contains(strings.ToLower(v), strings.ToLower(r.Value))
	case "regex":
		re := ccReCache[r.Value]
		if re == nil {
			var err error
			re, err = regexp.Compile(r.Value)
			if err != nil {
				return false
			}
			ccReCache[r.Value] = re
		}
		return re.MatchString(v)
	}
	return false
}

func (s *Server) handleCostCenters(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		st := s.load()
		out := []CostCenter{}
		for _, cc := range st.costcenters {
			if cc.TeamID == p.TeamID {
				out = append(out, cc)
			}
		}
		writeJSON(w, map[string]any{"costCenters": out})
	case http.MethodPost:
		if !p.can("admin") {
			fail(w, 403, "forbidden: 需要 admin 权限")
			return
		}
		var cc CostCenter
		if !s.decode(w, r, &cc, 1<<20) {
			return
		}
		if strings.TrimSpace(cc.Name) == "" || len(cc.Rules) == 0 {
			fail(w, 400, "需要 name 与至少一条规则")
			return
		}
		for _, r := range cc.Rules {
			if _, err := regexp.Compile(r.Value); r.Op == "regex" && err != nil {
				fail(w, 400, "规则正则无效: "+r.Value)
				return
			}
		}
		cc.ID, cc.TeamID, cc.CreatedAt = "cc_"+randHex(4), p.TeamID, time.Now()
		if err := s.update(func(nx *state) error {
			nx.costcenters = append(nx.costcenters, cc)
			return s.docs.Put(docCostCtr, cc.ID, cc)
		}); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "costcenter-create", cc.ID+" "+cc.Name, "success")
		writeJSON(w, map[string]any{"costCenter": cc})
	default:
		fail(w, 405, "method not allowed")
	}
}

func (s *Server) handleCostCenter(w http.ResponseWriter, r *http.Request, p Principal) {
	id := pathID(r, "/api/v1/costcenters/")
	if r.Method != http.MethodDelete || !p.can("admin") {
		fail(w, 405, "method not allowed")
		return
	}
	err := s.update(func(nx *state) error {
		kept := nx.costcenters[:0]
		var removed bool
		for _, cc := range nx.costcenters {
			if cc.ID == id && cc.TeamID == p.TeamID {
				removed = true
				if err := s.docs.Delete(docCostCtr, id); err != nil {
					return err
				}
				continue
			}
			kept = append(kept, cc)
		}
		nx.costcenters = kept
		if !removed {
			return errf(404, "成本中心不存在")
		}
		return nil
	})
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.audit(r, p, "costcenter-delete", id, "success")
	writeJSON(w, map[string]any{"ok": true})
}

// costcenterOf 返回事件归属的成本中心名（没有配置或没命中 → 未分配）。
func (s *Server) costcenterOf(e *model.Event) string { return costcenterOf(s.load(), e) }

func costcenterOf(st *state, e *model.Event) string {
	for i := range st.costcenters {
		if st.costcenters[i].matches(e) {
			return ifEmptyStr(st.costcenters[i].Code, st.costcenters[i].Name)
		}
	}
	return "未分配"
}

// ---------------- 共享池分摊 ----------------

// Pool 是一笔要摊给大家的共享成本（网关月费、共享 API key、团队订阅）。
type Pool struct {
	ID        string  `json:"id"`
	TeamID    string  `json:"teamId"`
	Name      string  `json:"name"`
	Period    string  `json:"period,omitempty"` // 限定账期；空 = 每月
	AmountUSD float64 `json:"amountUsd"`
	// Basis 是分摊方式：even 平摊；usage 按各自账本用量占比。
	Basis     string    `json:"basis"`             // even | usage
	Members   []string  `json:"members,omitempty"` // 参与分摊的成员；空 = 全员
	CreatedAt time.Time `json:"createdAt"`
}

func (s *Server) handlePools(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		st := s.load()
		out := []Pool{}
		for _, pl := range st.pools {
			if pl.TeamID == p.TeamID {
				out = append(out, pl)
			}
		}
		writeJSON(w, map[string]any{"pools": out})
	case http.MethodPost:
		if !p.can("admin") && !p.can("write:finance") {
			fail(w, 403, "forbidden")
			return
		}
		var pl Pool
		if !s.decode(w, r, &pl, 1<<20) {
			return
		}
		if pl.AmountUSD <= 0 || strings.TrimSpace(pl.Name) == "" {
			fail(w, 400, "需要 name 与正数 amountUsd")
			return
		}
		pl.Basis = ifEmptyStr(strings.ToLower(pl.Basis), "even")
		if pl.Basis != "even" && pl.Basis != "usage" {
			fail(w, 400, "basis 只能是 even / usage")
			return
		}
		pl.ID, pl.TeamID, pl.CreatedAt = "pl_"+randHex(4), p.TeamID, time.Now()
		if err := s.update(func(nx *state) error {
			nx.pools = append(nx.pools, pl)
			return s.docs.Put(docPool, pl.ID, pl)
		}); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "pool-create", pl.ID+" "+pl.Name, "success")
		writeJSON(w, map[string]any{"pool": pl})
	default:
		fail(w, 405, "method not allowed")
	}
}

func (s *Server) handlePool(w http.ResponseWriter, r *http.Request, p Principal) {
	id := pathID(r, "/api/v1/pools/")
	if r.Method != http.MethodDelete || !p.can("admin") && !p.can("write:finance") {
		fail(w, 405, "method not allowed")
		return
	}
	err := s.update(func(nx *state) error {
		kept := nx.pools[:0]
		var removed bool
		for _, pl := range nx.pools {
			if pl.ID == id && pl.TeamID == p.TeamID {
				removed = true
				if err := s.docs.Delete(docPool, id); err != nil {
					return err
				}
				continue
			}
			kept = append(kept, pl)
		}
		nx.pools = kept
		if !removed {
			return errf(404, "共享池不存在")
		}
		return nil
	})
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.audit(r, p, "pool-delete", id, "success")
	writeJSON(w, map[string]any{"ok": true})
}

// handleAllocation 输出 chargeback 报表：直接成本 + 分摊后的每人 / 每成本中心金额。
func (s *Server) handleAllocation(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	period := ifEmptyStr(r.URL.Query().Get("period"), s.now().Format("2006-01"))
	from, ok := parseMonth(period, s.loc)
	if !ok {
		fail(w, 400, "period 必须是 YYYY-MM")
		return
	}
	v := s.teamView(p.TeamID, from, from.AddDate(0, 1, 0))
	st := s.load()

	type allocLine struct {
		MemberID  string  `json:"memberId"`
		Name      string  `json:"name"`
		DirectUSD float64 `json:"directUsd"`
		SharedUSD float64 `json:"sharedUsd"`
		TotalUSD  float64 `json:"totalUsd"`
	}
	byMember := map[string]*allocLine{}
	var totalDirect float64
	for _, e := range v.ev {
		id := e.MemberID
		if id == "" {
			id = "未归属"
		}
		line := byMember[id]
		if line == nil {
			line = &allocLine{MemberID: id, Name: st.memberName(id)}
			byMember[id] = line
		}
		line.DirectUSD += e.CostUSD
		totalDirect += e.CostUSD
	}
	// 共享池分摊
	sharedTotal := 0.0
	for _, pl := range st.pools {
		if pl.TeamID != p.TeamID || (pl.Period != "" && pl.Period != period) {
			continue
		}
		participants := pl.Members
		if len(participants) == 0 {
			for id := range byMember {
				participants = append(participants, id)
			}
		}
		if len(participants) == 0 {
			continue
		}
		sharedTotal += pl.AmountUSD
		if pl.Basis == "even" {
			share := pl.AmountUSD / float64(len(participants))
			for _, id := range participants {
				line := byMember[id]
				if line == nil {
					line = &allocLine{MemberID: id, Name: st.memberName(id)}
					byMember[id] = line
				}
				line.SharedUSD += share
			}
			continue
		}
		// usage：按参与者在账本里的占比分摊
		var partTotal float64
		partSpent := map[string]float64{}
		for _, id := range participants {
			spent := 0.0
			for _, e := range v.ev {
				if e.MemberID == id {
					spent += e.CostUSD
				}
			}
			partSpent[id] = spent
			partTotal += spent
		}
		if partTotal <= 0 {
			share := pl.AmountUSD / float64(len(participants))
			for _, id := range participants {
				line := byMember[id]
				if line == nil {
					line = &allocLine{MemberID: id, Name: st.memberName(id)}
					byMember[id] = line
				}
				line.SharedUSD += share
			}
			continue
		}
		for id, spent := range partSpent {
			line := byMember[id]
			if line == nil {
				line = &allocLine{MemberID: id, Name: st.memberName(id)}
				byMember[id] = line
			}
			line.SharedUSD += pl.AmountUSD * spent / partTotal
		}
	}
	lines := []allocLine{}
	for _, line := range byMember {
		line.TotalUSD = line.DirectUSD + line.SharedUSD
		lines = append(lines, *line)
	}
	sort.Slice(lines, func(i, j int) bool { return lines[i].TotalUSD > lines[j].TotalUSD })

	// 按成本中心
	byCC := map[string]float64{}
	for _, e := range v.ev {
		byCC[s.costcenterOf(e)] += e.CostUSD
	}
	writeJSON(w, map[string]any{
		"period":        period,
		"members":       lines,
		"directUSD":     totalDirect,
		"sharedUSD":     sharedTotal,
		"grandTotalUSD": totalDirect + sharedTotal,
		"costCenters":   byCC,
		"note":          "shared 为共享池分摊；成本中心按 costcenters 规则匹配（未配置的都在「未分配」）。",
	})
}
