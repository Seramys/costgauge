package server

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/policy"
)

// Rule 是团队策略里的一条规则。ID 必须是客户端认识的六种之一。
type Rule struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Action  string `json:"action"` // block | warn
	Value   string `json:"value,omitempty"`
}

var knownRules = map[string]string{
	"completion-model": "补全类任务的默认模型",
	"budget-guard":     "预算到线阻断",
	"customer-data":    "客户数据外发",
	"force-push":       "force push",
	"ctx-limit":        "单会话上下文上限",
	"model-allowlist":  "模型白名单",
}

func defaultRules() []Rule {
	return []Rule{
		{ID: "completion-model", Name: "补全类任务默认 Sonnet 4.5", Enabled: true, Action: "warn", Value: "claude-sonnet-4-5"},
		{ID: "budget-guard", Name: "预算 100% 时阻断新会话", Enabled: true, Action: "block"},
		{ID: "customer-data", Name: "阻断客户数据外发", Enabled: true, Action: "block"},
		{ID: "force-push", Name: "禁止 Agent 执行 force push", Enabled: true, Action: "block"},
		{ID: "ctx-limit", Name: "单会话上下文上限 120K", Enabled: false, Action: "warn", Value: "120000"},
		{ID: "model-allowlist", Name: "模型白名单", Enabled: false, Action: "warn", Value: "claude-sonnet-4-5,gpt-5.1,gemini-3-pro"},
	}
}

func validRules(rules []Rule) string {
	seen := map[string]bool{}
	for _, r := range rules {
		if _, ok := knownRules[r.ID]; !ok {
			return "未知规则 id: " + r.ID
		}
		if seen[r.ID] {
			return "规则重复: " + r.ID
		}
		seen[r.ID] = true
		if r.Action != "block" && r.Action != "warn" {
			return r.ID + " 的 action 只能是 block / warn"
		}
	}
	return ""
}

// PolicyDoc 是团队策略的一个版本。签名覆盖整篇（含生效区间与团队 ID），
// 客户端校验：验签 → 团队匹配 → 版本不回退 → 未过期。
type PolicyDoc struct {
	TeamID      string    `json:"teamId"`
	Version     int       `json:"version"`
	UpdatedAt   time.Time `json:"updatedAt"`
	UpdatedBy   string    `json:"updatedBy,omitempty"`
	NotBefore   time.Time `json:"notBefore"`
	NotAfter    time.Time `json:"notAfter"` // 过期后客户端回落本地默认策略
	Rules       []Rule    `json:"rules"`
	BudgetsHash string    `json:"budgetsHash,omitempty"`
	Note        string    `json:"note,omitempty"`
}

// Budget 是一条团队预算。Scope 决定匹配哪些事件，Period 决定账期边界，
// Block 决定超限是否在客户端阻断（团队总盘建议只告警不阻断）。
type Budget struct {
	ID        string    `json:"id"`
	TeamID    string    `json:"teamId"`
	Name      string    `json:"name"`
	Scope     string    `json:"scope"`            // team | project | member | model | tool | costcenter
	Target    string    `json:"target,omitempty"` // member 用成员 ID 或邮箱，其余用名称
	Period    string    `json:"period"`           // day | week | month | quarter
	Limit     float64   `json:"limit"`
	Warn      float64   `json:"warn"` // 0–100，预警线
	Block     bool      `json:"block"`
	Basis     string    `json:"basis,omitempty"`    // equivalent(默认) | cash（不含订阅已覆盖）
	Rollover  float64   `json:"rollover,omitempty"` // 0–1：上期未用额度结转比例
	CreatedBy string    `json:"createdBy,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func validBudgetScope(s string) bool {
	switch s {
	case "team", "project", "member", "model", "tool", "costcenter":
		return true
	}
	return false
}

func validPeriod(p string) bool {
	switch p {
	case "day", "week", "month", "quarter":
		return true
	}
	return false
}

// periodRange 返回一个账期的 [from, now]，边界按服务端时区取整。
func periodRange(period string, now time.Time) (time.Time, time.Time) {
	loc := now.Location()
	startOfDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, loc)
	switch period {
	case "day":
		return startOfDay, now
	case "week":
		return startOfDay.AddDate(0, 0, -(int(now.Weekday())+6)%7), now
	case "quarter":
		q := (int(now.Month()) - 1) / 3
		return time.Date(now.Year(), time.Month(q*3+1), 1, 0, 0, 0, 0, loc), now
	default:
		return time.Date(now.Year(), now.Month(), 1, 0, 0, 0, 0, loc), now
	}
}

// prevPeriod 返回上一个完整账期的 [from, to)（结转计算用）。
func prevPeriod(period string, from time.Time) (time.Time, time.Time) {
	loc := from.Location()
	switch period {
	case "day":
		d := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
		return d.AddDate(0, 0, -1), d
	case "week":
		return from.AddDate(0, 0, -7), from
	case "quarter":
		q := (int(from.Month()) - 1) / 3
		if q == 0 {
			return time.Date(from.Year()-1, time.October, 1, 0, 0, 0, 0, loc), time.Date(from.Year(), time.January, 1, 0, 0, 0, 0, loc)
		}
		return time.Date(from.Year(), time.Month((q-1)*3+1), 1, 0, 0, 0, 0, loc), time.Date(from.Year(), time.Month(q*3+1), 1, 0, 0, 0, 0, loc)
	default:
		return time.Date(from.Year(), from.Month()-1, 1, 0, 0, 0, 0, loc), time.Date(from.Year(), from.Month(), 1, 0, 0, 0, 0, loc)
	}
}

// periodKey 是账期的人类可读标识（告警去重、关账周期都用它）。
func periodKey(period string, t time.Time) string {
	switch period {
	case "day":
		return t.Format("2006-01-02")
	case "week":
		from, _ := periodRange("week", t)
		return from.Format("2006-01-02") + "/w"
	case "quarter":
		return t.Format("2006") + "Q" + itoa((int(t.Month())-1)/3+1)
	default:
		return t.Format("2006-01")
	}
}

// parseMonth 把 "2026-11" 解析成当月一号（团队时区）。
func parseMonth(period string, loc *time.Location) (time.Time, bool) {
	t, err := time.ParseInLocation("2006-01", strings.TrimSpace(period), loc)
	if err != nil {
		return time.Time{}, false
	}
	return t, true
}

func itoa(n int) string {
	return strconv.Itoa(n)
}

// ---------------- 预算状态 ----------------

// BudgetStatus 是一条预算在当前账期的实时状态。
type BudgetStatus struct {
	Budget
	From           time.Time `json:"from"`
	To             time.Time `json:"to"`
	Spent          float64   `json:"spent"`
	Carry          float64   `json:"carry"` // 结转进来的额度
	EffectiveLimit float64   `json:"effectiveLimit"`
	Percent        float64   `json:"percent"`
	Warned         bool      `json:"warned"`
	Over           bool      `json:"over"`
	// Projected 按当前速度推算的期末花费；ProjectedOver = 推算超限。
	Projected     float64 `json:"projected"`
	ProjectedOver bool    `json:"projectedOver"`
	Blocked       int     `json:"blocked"` // 客户端回执里该预算下的阻断次数
	PeriodKey     string  `json:"periodKey"`
}

// spentFor 统计一条预算在 [from, to] 内的花费。cash 口径剔除订阅已覆盖的等价成本。
func spentFor(st *state, b *Budget, ev []*model.Event, from, to time.Time) float64 {
	spent := 0.0
	for _, e := range ev {
		if !from.IsZero() && e.Time.Before(from) {
			continue
		}
		if !to.IsZero() && e.Time.After(to) {
			continue
		}
		if !budgetMatches(st, b, e) {
			continue
		}
		if strings.EqualFold(b.Basis, "cash") && e.CostBasis == "included" {
			continue
		}
		spent += e.CostUSD
	}
	return spent
}

// budgetMatches 判断事件是否落在预算范围内。target 匹配一律不区分大小写。
func budgetMatches(st *state, b *Budget, e *model.Event) bool {
	switch b.Scope {
	case "team":
		return true
	case "project":
		return strings.EqualFold(b.Target, e.Project)
	case "member":
		return strings.EqualFold(b.Target, e.MemberID)
	case "model":
		return strings.EqualFold(b.Target, e.Model)
	case "tool":
		return strings.EqualFold(b.Target, e.Tool)
	case "costcenter":
		return strings.EqualFold(b.Target, costcenterOf(st, e))
	}
	return false
}

// resolveMemberTarget 把「成员 ID 或邮箱」统一解析成成员 ID。
func (s *Server) resolveMemberTarget(st *state, teamID, target string) string {
	if u := st.user(target); u != nil && u.TeamID == teamID {
		return u.ID
	}
	if u := st.userByEmail(teamID, target); u != nil {
		return u.ID
	}
	return target
}

// statusCache 让频繁拉取的 guard pack 复用同一次预算计算（10 秒 TTL）。
type statusCache struct {
	mu    sync.Mutex
	team  string
	at    time.Time
	stats []BudgetStatus
}

func newStatusCache() *statusCache { return &statusCache{} }

func (c *statusCache) get(teamID string, maxAge time.Duration) ([]BudgetStatus, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.team == teamID && time.Since(c.at) < maxAge {
		return c.stats, true
	}
	return nil, false
}

func (c *statusCache) put(teamID string, stats []BudgetStatus) {
	c.mu.Lock()
	c.team, c.at, c.stats = teamID, time.Now(), stats
	c.mu.Unlock()
}

// budgetStatus 计算团队全部预算的当前状态。结转最多回看四个账期。
func (s *Server) budgetStatus(teamID string, ev []*model.Event, now time.Time) []BudgetStatus {
	st := s.load()
	out := make([]BudgetStatus, 0, len(st.budgets))
	for i := range st.budgets {
		b := st.budgets[i]
		if b.TeamID != teamID {
			continue
		}
		bs := BudgetStatus{Budget: b, PeriodKey: periodKey(ifEmptyStr(b.Period, "month"), now)}
		bs.From, bs.To = periodRange(ifEmptyStr(b.Period, "month"), now)
		bs.Spent = spentFor(st, &b, ev, bs.From, bs.To)
		// 结转：上一期没用完的额度按比例滚进来，最多回看四期。
		carry := 0.0
		if b.Rollover > 0 {
			pf, pt := prevPeriod(ifEmptyStr(b.Period, "month"), bs.From)
			for depth := 0; depth < 4; depth++ {
				prevSpent := spentFor(st, &b, ev, pf, pt.Add(-time.Nanosecond))
				left := b.Limit - prevSpent
				if left > 0 {
					carry += left * b.Rollover
					if carry > b.Limit {
						carry = b.Limit
					}
				}
				nf, nt := prevPeriod(ifEmptyStr(b.Period, "month"), pf)
				pf, pt = nf, nt
			}
		}
		bs.Carry = math.Round(carry)
		bs.EffectiveLimit = b.Limit + bs.Carry
		if bs.EffectiveLimit > 0 {
			bs.Percent = bs.Spent / bs.EffectiveLimit * 100
		}
		bs.Warned = bs.Percent >= b.Warn && b.Warn > 0
		bs.Over = bs.Percent >= 100
		span := bs.To.Sub(bs.From)
		if span > 0 && bs.Spent > 0 {
			bs.Projected = bs.Spent / max(span.Hours(), 1) * 24 * float64(max(daysIn(bs.From, ifEmptyStr(b.Period, "month")), 1))
			bs.ProjectedOver = bs.Projected > bs.EffectiveLimit
		}
		bs.Blocked = s.blockedCount(teamID, memberTargetOf(&b), bs.PeriodKey)
		out = append(out, bs)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Percent > out[j].Percent })
	return out
}

// memberTargetOf 返回 member 作用域预算的目标成员 ID（其余作用域没有单人目标）。
func memberTargetOf(b *Budget) string {
	if b.Scope == "member" {
		return b.Target
	}
	return ""
}

func daysIn(from time.Time, period string) int {
	switch period {
	case "day":
		return 1
	case "week":
		return 7
	case "quarter":
		return 91
	default:
		return 30
	}
}

// ---------------- 预算接口 ----------------

func (s *Server) handleBudgets(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		now := s.now()
		v := s.viewFor(p, time.Time{}, time.Time{})
		writeJSON(w, map[string]any{"budgets": s.visibleBudgets(p), "status": s.statusFor(p, v.ev, now)})
	case http.MethodPost:
		if !p.can("manage:project") && !p.can("admin") {
			fail(w, 403, "forbidden: 需要 admin 或项目 owner 权限")
			return
		}
		var b Budget
		if !s.decode(w, r, &b, 1<<20) {
			return
		}
		if b.Limit <= 0 {
			fail(w, 400, "limit required")
			return
		}
		b.Scope = strings.ToLower(b.Scope)
		if !validBudgetScope(b.Scope) {
			fail(w, 400, "scope 只能是 team / project / member / model / tool / costcenter")
			return
		}
		if b.Scope != "team" && strings.TrimSpace(b.Target) == "" {
			fail(w, 400, b.Scope+" 预算需要 target")
			return
		}
		if !validPeriod(ifEmptyStr(b.Period, "month")) {
			fail(w, 400, "period 只能是 day / week / month / quarter")
			return
		}
		if b.Scope == "member" {
			st := s.load()
			b.Target = s.resolveMemberTarget(st, p.TeamID, b.Target)
		}
		// owner 只能给自己的项目建预算，也建不了团队级预算。
		if !p.can("admin") {
			if b.Scope != "project" || !p.ownsProject(b.Target) {
				fail(w, 403, "forbidden: owner 只能管理自己名下项目的预算")
				return
			}
		}
		b.ID, b.TeamID = "b_"+randHex(4), p.TeamID
		b.CreatedBy, b.CreatedAt, b.UpdatedAt = p.TokenID, time.Now(), time.Now()
		if err := s.update(func(nx *state) error { return nx.putBudget(b, s.docs) }); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "budget-create", b.ID+" "+b.Name, "success")
		writeJSON(w, map[string]any{"budget": b})
	default:
		fail(w, 405, "method not allowed")
	}
}

// visibleBudgets 返回调用者可见的预算：member 只看到和自己相关的，
// owner 看到全部（只读），admin / finance 全部。
func (s *Server) visibleBudgets(p Principal) []Budget {
	st := s.load()
	out := []Budget{}
	for _, b := range st.teamBudgets(p.TeamID) {
		switch {
		case p.can("read:team") && p.MemberID == "":
			out = append(out, b)
		case p.can("admin") || p.can("read:finance"):
			out = append(out, b)
		case p.MemberID != "" && b.Scope == "member" && strings.EqualFold(b.Target, p.MemberID):
			out = append(out, b)
		case b.Scope == "team" || b.Scope == "project":
			// 团队盘与项目盘对成员可见（他们正被这些预算约束着），成员盘互相保密
			if !strings.EqualFold(b.Target, p.MemberID) || b.Scope == "team" {
				out = append(out, b)
			}
		default:
			out = append(out, b)
		}
	}
	return out
}

// statusFor 计算当前身份可见的预算状态。
func (s *Server) statusFor(p Principal, ev []*model.Event, now time.Time) []BudgetStatus {
	all := s.budgetStatus(p.TeamID, ev, now)
	if p.teamWide() {
		return all
	}
	out := []BudgetStatus{}
	for _, b := range all {
		if b.Scope == "member" && !strings.EqualFold(b.Target, p.MemberID) {
			continue
		}
		out = append(out, b)
	}
	return out
}

func (s *Server) handleBudget(w http.ResponseWriter, r *http.Request, p Principal) {
	id := pathID(r, "/api/v1/budgets/")
	st := s.load()
	b := st.budget(id)
	if b == nil || b.TeamID != p.TeamID {
		fail(w, 404, "预算不存在")
		return
	}
	if !p.can("admin") && !(p.can("manage:project") && b.Scope == "project" && p.ownsProject(b.Target)) {
		fail(w, 403, "forbidden")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]any{"budget": b})
	case http.MethodPut, http.MethodPatch:
		var in struct {
			Name     *string  `json:"name"`
			Limit    *float64 `json:"limit"`
			Warn     *float64 `json:"warn"`
			Block    *bool    `json:"block"`
			Basis    *string  `json:"basis"`
			Rollover *float64 `json:"rollover"`
			Period   *string  `json:"period"`
			Target   *string  `json:"target"`
		}
		if !s.decode(w, r, &in, 1<<20) {
			return
		}
		err := s.update(func(nx *state) error {
			for i := range nx.budgets {
				b := &nx.budgets[i]
				if b.ID != id || b.TeamID != p.TeamID {
					continue
				}
				if in.Name != nil && strings.TrimSpace(*in.Name) != "" {
					b.Name = cleanText(*in.Name, 80)
				}
				if in.Limit != nil {
					if *in.Limit <= 0 {
						return errf(400, "limit 必须大于 0")
					}
					b.Limit = *in.Limit
				}
				if in.Warn != nil {
					b.Warn = clampPct(*in.Warn)
				}
				if in.Block != nil {
					b.Block = *in.Block
				}
				if in.Basis != nil {
					if *in.Basis != "equivalent" && *in.Basis != "cash" {
						return errf(400, "basis 只能是 equivalent / cash")
					}
					b.Basis = *in.Basis
				}
				if in.Rollover != nil {
					b.Rollover = clampPct(*in.Rollover)
				}
				if in.Period != nil && !validPeriod(*in.Period) {
					return errf(400, "period 只能是 day / week / month / quarter")
				}
				if in.Target != nil && strings.TrimSpace(*in.Target) != "" && b.Scope != "team" {
					b.Target = *in.Target
				}
				b.UpdatedAt = time.Now()
				return nx.putBudget(*b, s.docs)
			}
			return nil
		})
		if err != nil {
			s.writeErr(w, err)
			return
		}
		s.audit(r, p, "budget-update", id, "success")
		writeJSON(w, map[string]any{"budget": s.load().budget(id)})
	case http.MethodDelete:
		if err := s.update(func(nx *state) error { return nx.dropBudget(id, s.docs) }); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "budget-delete", id, "success")
		writeJSON(w, map[string]any{"ok": true})
	default:
		fail(w, 405, "method not allowed")
	}
}

func clampPct(v float64) float64 {
	if v < 0 {
		return 0
	}
	if v > 100 {
		return 100
	}
	return v
}

// ---------------- 策略 ----------------

func (s *Server) handlePolicies(w http.ResponseWriter, r *http.Request, p Principal) {
	st := s.load()
	switch r.Method {
	case http.MethodGet:
		// 客户端拉取：返回当前版本的签名 envelope；?version=N 拉指定版本
		if vstr := r.URL.Query().Get("version"); vstr != "" {
			doc, ok := policyVersion(st, p.TeamID, vstr)
			if !ok {
				fail(w, 404, "版本不存在")
				return
			}
			writeJSON(w, s.signPolicy(doc))
			return
		}
		doc, ok := st.currentPolicy(p.TeamID)
		if !ok {
			fail(w, 404, "团队还没有策略")
			return
		}
		env := s.signPolicy(doc)
		if !p.can("read:team") {
			// 普通成员只拿签名与规则摘要，不暴露完整规则集？规则本来就是下发给客户端执行的，保留。
			_ = env
		}
		writeJSON(w, env)
	case http.MethodPost:
		s.publishPolicy(w, r, p)
	case http.MethodPut:
		s.publishPolicy(w, r, p)
	default:
		fail(w, 405, "method not allowed")
	}
}

func policyVersion(st *state, teamID, vstr string) (PolicyDoc, bool) {
	var v int
	for _, c := range vstr {
		if c < '0' || c > '9' {
			return PolicyDoc{}, false
		}
		v = v*10 + int(c-'0')
	}
	for _, doc := range st.policies[teamID] {
		if doc.Version == v {
			return doc, true
		}
	}
	return PolicyDoc{}, false
}

type policyEnvelope struct {
	Payload   json.RawMessage `json:"payload"`
	Signature string          `json:"signature"`
	PublicKey string          `json:"publicKey"`
	KeyID     string          `json:"keyId"`
}

// signPolicy 对策略整篇签名。签名覆盖 payload 原文，客户端验签通过才落盘。
func (s *Server) signPolicy(doc PolicyDoc) policyEnvelope {
	payload, _ := json.Marshal(doc)
	sig := ed25519.Sign(s.priv, payload)
	return policyEnvelope{
		Payload:   json.RawMessage(payload),
		Signature: base64.StdEncoding.EncodeToString(sig),
		PublicKey: base64.StdEncoding.EncodeToString(s.pub),
		KeyID:     keyID(s.pub),
	}
}

func keyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return base64.RawURLEncoding.EncodeToString(sum[:8])
}

func (s *Server) publishPolicy(w http.ResponseWriter, r *http.Request, p Principal) {
	if !p.can("admin") {
		fail(w, 403, "forbidden: 需要 admin 权限")
		return
	}
	var in struct {
		Rules []Rule `json:"rules"`
		Note  string `json:"note"`
	}
	if !s.decode(w, r, &in, 1<<20) {
		return
	}
	if msg := validRules(in.Rules); msg != "" {
		fail(w, 400, msg)
		return
	}
	ttl := time.Duration(s.opts.PolicyTTLDays) * 24 * time.Hour
	var out PolicyDoc
	err := s.update(func(nx *state) error {
		now := time.Now()
		cur, _ := nx.currentPolicy(p.TeamID)
		doc := PolicyDoc{
			TeamID: p.TeamID, Version: cur.Version + 1, UpdatedAt: now, UpdatedBy: p.TokenID,
			NotBefore: now, NotAfter: now.Add(ttl), Rules: in.Rules,
			BudgetsHash: budgetsHash(nx.teamBudgets(p.TeamID)), Note: cleanText(in.Note, 200),
		}
		if err := nx.putPolicy(doc, s.docs); err != nil {
			return err
		}
		out = doc
		return nil
	})
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	s.audit(r, p, "policy-publish", p.TeamID+" v"+itoa(out.Version), "success")
	writeJSON(w, map[string]any{"version": out.Version, "notAfter": out.NotAfter, "envelope": s.signPolicy(out)})
}

func budgetsHash(bs []Budget) string {
	data, _ := json.Marshal(bs)
	sum := sha256.Sum256(data)
	return base64.RawURLEncoding.EncodeToString(sum[:12])
}

func (s *Server) handlePolicyVersion(w http.ResponseWriter, r *http.Request, p Principal) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/policies/")
	if rest == "history" && r.Method == http.MethodGet {
		st := s.load()
		list := []PolicyDoc{}
		for _, doc := range st.policies[p.TeamID] {
			list = append(list, doc)
		}
		writeJSON(w, map[string]any{"versions": list, "keyId": keyID(s.pub), "publicKey": base64.StdEncoding.EncodeToString(s.pub)})
		return
	}
	if rest == "rollback" && r.Method == http.MethodPost {
		var in struct {
			To   int    `json:"to"`
			Note string `json:"note"`
		}
		if !s.decode(w, r, &in, 1<<20) {
			return
		}
		st := s.load()
		var src *PolicyDoc
		for i := range st.policies[p.TeamID] {
			if st.policies[p.TeamID][i].Version == in.To {
				src = &st.policies[p.TeamID][i]
			}
		}
		if src == nil {
			fail(w, 404, "版本不存在")
			return
		}
		ttl := time.Duration(s.opts.PolicyTTLDays) * 24 * time.Hour
		var out PolicyDoc
		err := s.update(func(nx *state) error {
			now := time.Now()
			cur, _ := nx.currentPolicy(p.TeamID)
			doc := PolicyDoc{TeamID: p.TeamID, Version: cur.Version + 1, UpdatedAt: now, UpdatedBy: p.TokenID,
				NotBefore: now, NotAfter: now.Add(ttl), Rules: append([]Rule(nil), src.Rules...),
				BudgetsHash: budgetsHash(nx.teamBudgets(p.TeamID)), Note: cleanText("回滚到 v"+itoa(in.To)+": "+in.Note, 200)}
			if err := nx.putPolicy(doc, s.docs); err != nil {
				return err
			}
			out = doc
			return nil
		})
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "policy-rollback", p.TeamID+" → v"+itoa(in.To), "success")
		writeJSON(w, map[string]any{"version": out.Version, "envelope": s.signPolicy(out)})
		return
	}
	fail(w, 404, "not found")
}

// handlePolicyCheck 是策略引擎的服务端入口（CI / 网关用）：
// 用团队当前策略评估一次工具调用，与客户端同一份 policy.Evaluate。
func (s *Server) handlePolicyCheck(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	var in struct {
		Tool  string         `json:"tool"`
		Input map[string]any `json:"input"`
	}
	if !s.decode(w, r, &in, 1<<20) {
		return
	}
	st := s.load()
	doc, _ := st.currentPolicy(p.TeamID)
	prules := make([]policy.Rule, len(doc.Rules))
	for i, rr := range doc.Rules {
		prules[i] = policy.Rule{ID: rr.ID, Name: rr.Name, Enabled: rr.Enabled, Action: rr.Action, Value: rr.Value}
	}
	dec := policy.Evaluate(prules, in.Tool, in.Input, nil)
	writeJSON(w, map[string]any{"block": dec.Block, "warn": dec.Warn, "rule": dec.RuleID, "reason": dec.Reason, "policyVersion": doc.Version})
}

// ---------------- guard pack / bundle ----------------

// GuardLimit 是 guard pack 里的一条预算：团队侧已算好的 spent + 客户端
// 未同步部分 = 本地有效值。Hard 预算超限时客户端直接阻断。
type GuardLimit struct {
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

type SessionCaps struct {
	SoftCapUSD    float64 `json:"softCapUsd,omitempty"`
	HardCapUSD    float64 `json:"hardCapUsd,omitempty"`
	CheckpointUSD float64 `json:"checkpointUsd,omitempty"`
	LoopStop      int     `json:"loopStop,omitempty"`
	RetryStop     int     `json:"retryStop,omitempty"`
}

// GuardPack 是给一台设备的治理包：策略版本 + 预算 + 会话级上限 + 建议有效期。
// expiresAt 之后客户端停止强制执行（继续本地统计），72 小时宽限期内会提醒。
type GuardPack struct {
	TeamID        string       `json:"teamId"`
	TeamName      string       `json:"teamName,omitempty"`
	MemberID      string       `json:"memberId,omitempty"`
	DeviceID      string       `json:"deviceId,omitempty"`
	PolicyVersion int          `json:"policyVersion"`
	BundleVersion int          `json:"bundleVersion"`
	IssuedAt      time.Time    `json:"issuedAt"`
	ExpiresAt     time.Time    `json:"expiresAt"`
	Limits        []GuardLimit `json:"limits"`
	SessionCaps   SessionCaps  `json:"sessionCaps"`
}

// handleBundle 一次拉齐策略 + guard pack + 团队建议，客户端 sync 之后调用。
func (s *Server) handleBundle(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	st := s.load()
	var stats []BudgetStatus
	if c, ok := s.status.get(p.TeamID, 10*time.Second); ok {
		stats = c
	} else {
		from, _ := periodRange("month", s.now())
		v := s.teamView(p.TeamID, from, time.Time{})
		stats = s.budgetStatus(p.TeamID, v.ev, s.now())
		s.status.put(p.TeamID, stats)
	}
	pack := s.guardPackFor(p, st, stats)
	var env *policyEnvelope
	if pol, ok := st.currentPolicy(p.TeamID); ok {
		e := s.signPolicy(pol)
		env = &e
	}
	pack.PolicyVersion = packBundleVersion(st, p.TeamID)
	recs := []Recommendation{}
	for _, rec := range st.recommends {
		if rec.TeamID == p.TeamID && rec.Status == "open" && rec.Prevalence > 0 {
			recs = append(recs, rec)
		}
	}
	writeJSON(w, map[string]any{
		"policy":          env,
		"guardPack":       pack,
		"recommendations": recs,
		"serverTime":      s.now(),
	})
}

func packBundleVersion(st *state, teamID string) int {
	doc, ok := st.currentPolicy(teamID)
	if ok {
		return doc.Version
	}
	return 0
}

// guardPackFor 组装一台设备的预算包。member 只拿到与自己相关的预算；
// 团队盘 / 项目盘全量下发（本地合计是全团队的）。
func (s *Server) guardPackFor(p Principal, st *state, stats []BudgetStatus) *GuardPack {
	pack := &GuardPack{
		TeamID: p.TeamID, MemberID: p.MemberID, DeviceID: p.DeviceID,
		IssuedAt: s.now(), ExpiresAt: s.now().Add(7 * 24 * time.Hour),
		Limits: []GuardLimit{}, SessionCaps: s.sessionCaps(st, p.TeamID),
	}
	if pol, ok := st.currentPolicy(p.TeamID); ok {
		pack.PolicyVersion = pol.Version
	}
	for _, bs := range stats {
		// member 只对自己的预算执行本地阻断；团队 / 项目 / 模型 / 工具盘要全队数据。
		if bs.Scope == "member" && !p.teamWide() && !strings.EqualFold(bs.Target, p.MemberID) {
			continue
		}
		pack.Limits = append(pack.Limits, GuardLimit{
			BudgetID: bs.ID, Name: bs.Name, Scope: bs.Scope, Target: bs.Target, Period: bs.Period,
			Limit: bs.Limit, Carry: bs.Carry, Spent: bs.Spent, Hard: bs.Block, Warn: bs.Warn,
		})
		if len(pack.Limits) >= 200 {
			break
		}
	}
	return pack
}

// sessionCaps 是团队下发的会话级上限（guard 的硬停与提示阈值）。
// 从团队预算里推：有一条硬预算就把预算额度折成日上限；没有则不下发。
func (s *Server) sessionCaps(st *state, teamID string) SessionCaps {
	caps := SessionCaps{}
	for _, b := range st.teamBudgets(teamID) {
		if !b.Block {
			continue
		}
		// 只有显式按日的预算才折算成会话级日上限。月/季预算若按天摊派，
		// 会出现「月初两天就把配额用完」的误伤——它们的硬阻断由 limits
		// 按账期实际花费判断，不在这里提前拦。
		if b.Period != "day" {
			continue
		}
		if caps.HardCapUSD <= 0 || b.Limit < caps.HardCapUSD {
			caps.HardCapUSD = b.Limit
		}
		if caps.SoftCapUSD <= 0 && b.Warn > 0 {
			caps.SoftCapUSD = b.Limit * b.Warn / 100
		}
	}
	return caps
}
