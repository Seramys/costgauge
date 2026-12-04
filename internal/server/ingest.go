package server

import (
	"math"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/reprice"
	"github.com/meter-dev/meter/internal/store"
)

const (
	ingestMaxBody   = 64 << 20
	ingestMaxEvents = 20000
)

type ingestReq struct {
	DeviceID      string        `json:"deviceId"`
	DeviceName    string        `json:"deviceName"`
	Team          string        `json:"team,omitempty"` // 兼容 v1 字段，服务端以 token 为准
	SentAt        time.Time     `json:"sentAt"`
	Events        []model.Event `json:"events"`
	ClientVersion string        `json:"clientVersion,omitempty"`
	// GatewayTotals 是这台设备的网关聚合行是否计入团队合计。
	GatewayTotals string         `json:"gatewayTotals,omitempty"`
	Receipts      []BlockReceipt `json:"receipts,omitempty"`
}

// BlockReceipt 是客户端 guard 真正执行了一次阻断的回执：管理员能核对
// 「策略/预算下发之后到底拦了几次」，而不是只看报表。
type BlockReceipt struct {
	BudgetID  string    `json:"budgetId,omitempty"`
	Scope     string    `json:"scope,omitempty"`
	Target    string    `json:"target,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	SessionID string    `json:"sessionId,omitempty"`
	At        time.Time `json:"at"`
}

type ingestResp struct {
	Accepted      int     `json:"accepted"`
	Total         int     `json:"total"`
	Duplicates    int     `json:"duplicates"`
	Rejected      int     `json:"rejected"`
	RejectedWhy   string  `json:"rejectedWhy,omitempty"`
	Clamped       int     `json:"clamped"`
	DriftUSD      float64 `json:"driftUsd"` // 本批 |服务端价 − 客户端自报价| 的合计
	PriceVersion  int     `json:"priceVersion"`
	PolicyVersion int     `json:"policyVersion"`
}

// handleIngest 是账本入口：校验 → 归属 → 服务端计价 → 去重落库 → 设备登记。
func (s *Server) handleIngest(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	var req ingestReq
	if !s.decode(w, r, &req, ingestMaxBody) {
		return
	}
	req.DeviceID = strings.TrimSpace(req.DeviceID)
	if req.DeviceID == "" {
		// 未绑定设备的 token（旧式共享 token）：用 token 自身标识当设备
		req.DeviceID = "tok_" + p.TokenID
	}
	if p.DeviceID != "" && p.DeviceID != req.DeviceID {
		fail(w, 403, "token 绑定的设备与上报的 deviceId 不符")
		return
	}
	if len(req.Events) > ingestMaxEvents {
		fail(w, 413, "单批事件过多，请分批上报（上限 20000）")
		return
	}
	now := time.Now()
	if len(req.Receipts) > 500 {
		fail(w, 413, "单批回执过多（上限 500）")
		return
	}

	var resp ingestResp
	var herr *httpError
	err := s.ingestBatch(p, req, now, &resp, &herr)
	if err != nil {
		s.writeErr(w, err)
		return
	}
	s.seen.touchMember(p.MemberID, now)
	s.audit(r, Principal{TokenID: p.TokenID, TeamID: p.TeamID, DeviceID: req.DeviceID}, "ingest",
		req.DeviceID+" +"+itoa(resp.Accepted), "success")
	if herr == nil && resp.Accepted > 0 {
		s.kickAlerts(p.TeamID)
	}
	writeJSON(w, resp)
}

// ingestBatch 在入库互斥区里完成整批处理。
func (s *Server) ingestBatch(p Principal, req ingestReq, now time.Time, resp *ingestResp, herr **httpError) error {
	s.ing.Lock()
	defer s.ing.Unlock()

	teamID := p.TeamID
	st := s.load()
	// 事件归属按发生时间落在哪段绑定区间，而不是设备当前的主人。
	fallbackMember := p.MemberID

	staged := make([]model.Event, 0, len(req.Events))
	dup := map[string]bool{}
	for i := range req.Events {
		e := req.Events[i]
		if msg := sanitizeEvent(&e); msg != "" {
			resp.Rejected++
			if resp.RejectedWhy == "" {
				resp.RejectedWhy = msg
			}
			continue
		}
		if e.Time.IsZero() {
			e.Time = now
		}
		if e.Time.After(now.Add(24 * time.Hour)) {
			// 未来时间会躲开按日/按月预算的账期，统一压回现在。
			e.Time = now
			resp.Clamped++
		}
		e.DeviceID = req.DeviceID
		if b, ok := st.bindingAt(e.DeviceID, e.Time); ok {
			e.TeamID, e.MemberID = b.TeamID, b.MemberID
		} else {
			e.TeamID = teamID
			e.MemberID = fallbackMember
		}
		// 服务端计价：与个人层同一份算法。客户端自报成本只留在对账列。
		client := e.CostUSD
		reprice.One(&e)
		e.PriceVersion = pricing.Version()
		if !e.Priced || math.Abs(client-e.CostUSD) > 1e-6 {
			e.ClientCostUSD = client
		} else {
			e.ClientCostUSD = 0
		}
		k := e.Key()
		if dup[k] {
			resp.Duplicates++
			continue
		}
		dup[k] = true
		staged = append(staged, e)
	}

	var fresh []*model.Event
	outOfWindow := []model.Event{}
	snap, coldFrom := s.ledger.snapshot()
	coldFrom = s.ledger.coldFromOf(snap)
	for i := range staged {
		if coldFrom.IsZero() || !staged[i].Time.Before(coldFrom) {
			if s.ledger.has(staged[i].Key()) {
				resp.Duplicates++
				continue
			}
			fresh = append(fresh, &staged[i])
		} else {
			outOfWindow = append(outOfWindow, staged[i])
		}
	}

	toStore := make([]model.Event, 0, len(fresh)+len(outOfWindow))
	for _, e := range fresh {
		toStore = append(toStore, *e)
	}
	toStore = append(toStore, outOfWindow...)
	n, err := s.events.Append(toStore)
	if err != nil {
		return err
	}
	resp.Accepted = n
	resp.Total = len(req.Events)
	// duplicates 用总数倒推，保证 total = accepted + duplicates + rejected 恒成立：
	// 批内重复、快照重复、存储层主键去重都算重复。
	resp.Duplicates = resp.Total - resp.Accepted - resp.Rejected
	var drift float64
	for i := range staged {
		drift += math.Abs(staged[i].CostUSD - staged[i].ClientCostUSD)
	}
	resp.DriftUSD = math.Round(drift*100) / 100
	resp.PriceVersion = pricing.Version()
	if pol, ok := st.currentPolicy(teamID); ok {
		resp.PolicyVersion = pol.Version
	}

	s.ledger.add(fresh)

	// 设备与回执的元数据更新。
	err = s.update(func(nx *state) error {
		dev := nx.devices[req.DeviceID]
		dev.ID = req.DeviceID
		if strings.TrimSpace(req.DeviceName) != "" {
			dev.Name = cleanText(req.DeviceName, 120)
		}
		dev.TeamID = teamID
		if t := nx.team(teamID); t != nil {
			dev.Team = t.Name
		}
		if p.MemberID != "" {
			dev.MemberID, dev.Member = p.MemberID, nx.memberName(p.MemberID)
		}
		if strings.TrimSpace(req.ClientVersion) != "" {
			dev.Version = cleanText(req.ClientVersion, 40)
		}
		if req.GatewayTotals != "" {
			low := strings.ToLower(strings.TrimSpace(req.GatewayTotals))
			if low == "include" || low == "exclude" {
				dev.GatewayTotals = low
			}
		}
		if dev.FirstSeen.IsZero() {
			dev.FirstSeen = now
		}
		dev.LastSeen = now
		dev.Status = "active"
		var cost float64
		for _, e := range fresh {
			cost += e.CostUSD
		}
		dev.Events += n
		dev.CostUSD += cost
		nx.devices[req.DeviceID] = dev
		if err := s.docs.Put(docDevice, req.DeviceID, dev); err != nil {
			return err
		}
		// 设备 token 的滑动续期：快到期仍在活跃使用的设备自动续 90 天，
		// 不活跃的设备自然过期（重新入队即可）。
		for _, t := range nx.deviceTokens(req.DeviceID) {
			if t.Kind == "enroll" && t.RevokedAt.IsZero() && !t.ExpiresAt.IsZero() &&
				t.ExpiresAt.Before(now.Add(30*24*time.Hour)) && t.ExpiresAt.After(now) {
				t.ExpiresAt = now.AddDate(0, 0, 90)
				if err := s.docs.Put(docToken, t.ID, t); err != nil {
					return err
				}
			}
		}
		return s.recordReceipts(nx, p, req.Receipts, now)
	})
	return err
}

// recordReceipts 把客户端回执按（成员 × 日）聚合落盘。
func (s *Server) recordReceipts(nx *state, p Principal, receipts []BlockReceipt, now time.Time) error {
	if len(receipts) == 0 {
		return nil
	}
	byScope := map[string]map[string]int{} // day → scope:target → count
	for _, rc := range receipts {
		at := rc.At
		if at.IsZero() {
			at = now
		}
		day := at.In(s.loc).Format("2006-01-02")
		key := ifEmptyStr(rc.Scope, "unknown") + ":" + ifEmptyStr(rc.Target, ifEmptyStr(rc.BudgetID, "-"))
		m := byScope[day]
		if m == nil {
			m = map[string]int{}
			byScope[day] = m
		}
		m[key]++
	}
	for day, scopes := range byScope {
		id := p.MemberID + "|" + day
		if p.MemberID == "" {
			id = p.DeviceID + "|" + day
		}
		var rec receipt
		if found, _ := s.docs.Get(docReceipt, id, &rec); !found {
			rec = receipt{TeamID: p.TeamID, MemberID: p.MemberID, DeviceID: p.DeviceID, Day: day, ByScope: map[string]int{}}
		}
		for k, v := range scopes {
			rec.ByScope[k] += v
		}
		if err := s.docs.Put(docReceipt, id, rec); err != nil {
			return err
		}
	}
	return nil
}

type receipt struct {
	TeamID   string         `json:"teamId"`
	MemberID string         `json:"memberId,omitempty"`
	DeviceID string         `json:"deviceId,omitempty"`
	Day      string         `json:"day"`
	ByScope  map[string]int `json:"byScope"`
}

// blockedCount 统计某预算作用域在某账期内的阻断次数（回执聚合）。
func (s *Server) blockedCount(teamID, memberID, day string) int {
	recs, err := store.LoadDocs[receipt](s.docs, docReceipt)
	if err != nil {
		return 0
	}
	prefix := ifEmptyStr(memberID, "") + "|"
	if day != "" && memberID != "" {
		var rec receipt
		if found, _ := s.docs.Get(docReceipt, memberID+"|"+day, &rec); found {
			return rec.total()
		}
		return 0
	}
	total := 0
	for _, rec := range recs {
		if rec.TeamID != teamID {
			continue
		}
		// memberID 为空（team 作用域）时统计全队回执；否则只算该成员的。
		if memberID != "" && !strings.HasPrefix(rec.MemberID+"|", prefix) {
			continue
		}
		total += rec.total()
	}
	return total
}

func (rc receipt) total() int {
	n := 0
	for _, v := range rc.ByScope {
		n += v
	}
	return n
}

// ---------------- 事件清洗 ----------------

var (
	secretInCmd = regexp.MustCompile(`(?i)(api[_-]?key|access[_-]?token|secret|password|passwd|pwd|authorization:\s*bearer)\s*[=:]\s*\S+`)
	ctlRe       = regexp.MustCompile(`[\x00-\x08\x0b\x0c\x0e-\x1f\x7f]`)
)

// sanitizeEvent 校验并清洗一条事件：负数 token、非法成本、超长字符串、
// 命令里的明文密钥都在这里处理。返回非空表示这条事件被拒收。
func sanitizeEvent(e *model.Event) string {
	if e.Input < 0 || e.Output < 0 || e.CacheRead < 0 || e.CacheWrite < 0 {
		return "token 数不能为负"
	}
	if math.IsNaN(e.CostUSD) || math.IsInf(e.CostUSD, 0) {
		e.CostUSD = 0
	}
	if e.CostUSD < 0 {
		e.CostUSD = 0
	}
	e.Tool = cleanText(e.Tool, 60)
	e.Model = cleanText(e.Model, 200)
	e.Project = cleanText(e.Project, 200)
	e.CWD = cleanText(e.CWD, 1024)
	e.SessionID = cleanText(e.SessionID, 128)
	e.Category = cleanText(e.Category, 60)
	e.Title = cleanText(e.Title, 300)
	e.SourceFile = cleanText(e.SourceFile, 300)
	if e.SourceFile == "" {
		e.SourceFile = e.SessionID
	}
	// Bash 命令是最容易夹带密钥的元数据：默认清洗明显是密钥的片段。
	for i, b := range e.Bash {
		if i >= 50 {
			e.Bash = e.Bash[:50]
			break
		}
		e.Bash[i] = secretInCmd.ReplaceAllString(ctlRe.ReplaceAllString(b, ""), "$1=***")
		if len(e.Bash[i]) > 300 {
			e.Bash[i] = e.Bash[i][:300]
		}
	}
	if len(e.Files) > 100 {
		e.Files = e.Files[:100]
	}
	if len(e.ReadFiles) > 100 {
		e.ReadFiles = e.ReadFiles[:100]
	}
	if len(e.Tools) > 60 {
		e.Tools = e.Tools[:60]
	}
	return ""
}

// handleReceipts 让客户端补交回执（sync 失败重试时不丢数据）。
func (s *Server) handleReceipts(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	var in struct {
		Receipts []BlockReceipt `json:"receipts"`
	}
	if !s.decode(w, r, &in, 4<<20) {
		return
	}
	now := time.Now()
	err := s.update(func(nx *state) error { return s.recordReceipts(nx, p, in.Receipts, now) })
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"ok": true, "accepted": len(in.Receipts)})
}

// sortEvents 按时间排序（原地去重后的展示需要）。
func sortEvents(ev []*model.Event) {
	sort.SliceStable(ev, func(i, j int) bool { return ev[i].Time.Before(ev[j].Time) })
}
