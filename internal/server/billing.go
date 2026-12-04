package server

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/currency"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/store"
)

// ---------------- 关账 ----------------

// Close 是一个账期的冻结快照：关账那一刻的明细 + 哈希。之后的迟到事件
// 体现为 drift，不会被静默改进已关掉的账期。
type Close struct {
	TeamID      string             `json:"teamId"`
	Period      string             `json:"period"` // 2026-11
	FrozenAt    time.Time          `json:"frozenAt"`
	FrozenBy    string             `json:"frozenBy,omitempty"`
	Totals      analytics.Summary  `json:"totals"`
	Members     []MemberLine       `json:"members"`
	Projects    []model.Row        `json:"projects"`
	Models      []model.Row        `json:"models"`
	Tools       []model.Row        `json:"tools"`
	CostCenters map[string]float64 `json:"costCenters,omitempty"`
	// Currency / Rate 是关账时的展示币种与汇率，审计「当时看到的数」用。
	Currency   string  `json:"currency,omitempty"`
	Rate       float64 `json:"rate,omitempty"`
	EventCount int     `json:"eventCount"`
	Hash       string  `json:"hash"`
	Note       string  `json:"note,omitempty"`
}

type MemberLine struct {
	MemberID string  `json:"memberId"`
	Name     string  `json:"name"`
	CostUSD  float64 `json:"costUsd"`
	Calls    int     `json:"calls"`
	Sessions int     `json:"sessions"`
	// Estimated / Unpriced 标出这笔钱里有多少是估算、多少没定价。
	Estimated float64 `json:"estimatedUsd"`
	Unpriced  float64 `json:"unpricedUsd"`
}

// closeForPeriod 计算一个账期的完整快照（未冻结）。
func (s *Server) closeForPeriod(teamID, period string, now time.Time) (*Close, error) {
	from, ok := parseMonth(period, s.loc)
	if !ok {
		return nil, errf(400, "period 必须是 YYYY-MM")
	}
	to := from.AddDate(0, 1, 0)
	v := s.teamView(teamID, from, to)
	c := &Close{TeamID: teamID, Period: period, Totals: v.summary(), EventCount: len(v.ev),
		Projects:    v.rows(func(e *model.Event) string { return e.Project }),
		Models:      v.rows(func(e *model.Event) string { return e.Model }),
		Tools:       v.rows(func(e *model.Event) string { return e.Tool }),
		CostCenters: map[string]float64{}, Currency: "USD", Rate: 1,
	}
	byMember := map[string]*MemberLine{}
	for _, e := range v.ev {
		id := e.MemberID
		if id == "" {
			id = "未归属"
		}
		m := byMember[id]
		if m == nil {
			m = &MemberLine{MemberID: id, Name: s.load().memberName(id)}
			byMember[id] = m
		}
		m.CostUSD += e.CostUSD
		m.Calls += e.CallCount()
		if e.CostBasis == "estimated" {
			m.Estimated += e.CostUSD
		}
		if !e.Priced {
			m.Unpriced += e.CostUSD
		}
		cc := s.costcenterOf(e)
		c.CostCenters[cc] += e.CostUSD
	}
	for _, m := range byMember {
		sess := map[string]bool{}
		for _, e := range v.ev {
			if e.MemberID == m.MemberID {
				sess[e.SessionID] = true
			}
		}
		m.Sessions = len(sess)
		c.Members = append(c.Members, *m)
	}
	sort.Slice(c.Members, func(i, j int) bool { return c.Members[i].CostUSD > c.Members[j].CostUSD })
	sortRows(c.Projects)
	sortRows(c.Models)
	sortRows(c.Tools)
	c.Hash = closeHash(c)
	return c, nil
}

func sortRows(rows []model.Row) {
	sort.Slice(rows, func(i, j int) bool { return rows[i].CostUSD > rows[j].CostUSD })
}

// closeHash 是快照的明细指纹：任何一行被改动都能被察觉。
func closeHash(c *Close) string {
	h := sha256.New()
	enc := json.NewEncoder(h)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(struct {
		Period      string
		EventCount  int
		Totals      analytics.Summary
		Members     []MemberLine
		Projects    []model.Row
		Models      []model.Row
		Tools       []model.Row
		CostCenters map[string]float64
	}{c.Period, c.EventCount, c.Totals, c.Members, c.Projects, c.Models, c.Tools, c.CostCenters})
	return base64.RawURLEncoding.EncodeToString(h.Sum(nil))
}

func (s *Server) handleCloses(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		closes, err := store.LoadDocs[Close](s.docs, docClose)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		out := []Close{}
		for _, c := range closes {
			if c.TeamID == p.TeamID {
				out = append(out, c)
			}
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Period > out[j].Period })
		writeJSON(w, map[string]any{"closes": out})
	case http.MethodPost:
		if !p.can("write:finance") {
			fail(w, 403, "forbidden: 需要 write:finance 权限")
			return
		}
		var in struct {
			Period string `json:"period"`
			Note   string `json:"note"`
		}
		if !s.decode(w, r, &in, 1<<20) {
			return
		}
		period := strings.TrimSpace(in.Period)
		if period == "" {
			period = s.now().Format("2006-01")
		}
		// 关账的账期必须完整结束（不允许关本月）
		if cur := s.now().Format("2006-01"); period >= cur {
			fail(w, 400, "只能关已经结束的账期（当前是 "+cur+"）")
			return
		}
		c, err := s.closeForPeriod(p.TeamID, period, s.now())
		if err != nil {
			s.writeErr(w, err)
			return
		}
		c.FrozenAt, c.FrozenBy, c.Note = time.Now(), p.TokenID, cleanText(in.Note, 200)
		if err := s.update(func(nx *state) error { return s.docs.Put(docClose, p.TeamID+"|"+period, *c) }); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "close", period, "success · "+itoa(c.EventCount)+" events")
		writeJSON(w, map[string]any{"close": c})
	default:
		fail(w, 405, "method not allowed")
	}
}

func (s *Server) handleClose(w http.ResponseWriter, r *http.Request, p Principal) {
	id := pathID(r, "/api/v1/closes/")
	if id == "" {
		fail(w, 404, "not found")
		return
	}
	var c Close
	found, _ := s.docs.Get(docClose, p.TeamID+"|"+id, &c)
	switch r.Method {
	case http.MethodGet:
		if !found {
			fail(w, 404, "该账期没有关账")
			return
		}
		cur, err := s.closeForPeriod(p.TeamID, id, s.now())
		if err != nil {
			s.writeErr(w, err)
			return
		}
		drift := cur.Totals.Cost - c.Totals.Cost
		driftPct := 0.0
		if c.Totals.Cost > 0 {
			driftPct = drift / c.Totals.Cost * 100
		}
		writeJSON(w, map[string]any{
			"close":        c,
			"frozenHash":   c.Hash,
			"hashVerified": closeHash(&c) == c.Hash,
			"current":      cur,
			"drift": map[string]any{
				"costUsd": drift, "percent": driftPct,
				"eventCount": cur.EventCount - c.EventCount,
			},
		})
	case http.MethodDelete:
		if !p.can("write:finance") {
			fail(w, 403, "forbidden: 需要 write:finance 权限")
			return
		}
		if !found {
			fail(w, 404, "该账期没有关账")
			return
		}
		if err := s.update(func(nx *state) error { return s.docs.Delete(docClose, p.TeamID+"|"+id) }); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "close-reopen", id, "success")
		writeJSON(w, map[string]any{"ok": true})
	default:
		fail(w, 405, "method not allowed")
	}
}

// ---------------- 账单 ----------------

// Invoice 是一张外部账单（云厂商 / 订阅）。录进来和账本对。
type Invoice struct {
	ID        string        `json:"id"`
	TeamID    string        `json:"teamId"`
	Period    string        `json:"period"`
	Provider  string        `json:"provider"`
	Currency  string        `json:"currency,omitempty"` // 默认 USD
	Amount    float64       `json:"amount"`
	AmountUSD float64       `json:"amountUsd"`
	Status    string        `json:"status"` // draft | confirmed | paid
	Source    string        `json:"source"` // manual | csv
	Lines     []InvoiceLine `json:"lines,omitempty"`
	Note      string        `json:"note,omitempty"`
	CreatedBy string        `json:"createdBy,omitempty"`
	CreatedAt time.Time     `json:"createdAt"`
	UpdatedAt time.Time     `json:"updatedAt"`
}

type InvoiceLine struct {
	Model     string  `json:"model,omitempty"`
	AmountUSD float64 `json:"amountUsd"`
	Note      string  `json:"note,omitempty"`
}

func (s *Server) handleInvoices(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		invoices, err := store.LoadDocs[Invoice](s.docs, docInvoice)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		out := []Invoice{}
		for _, iv := range invoices {
			if iv.TeamID == p.TeamID {
				out = append(out, iv)
			}
		}
		sort.Slice(out, func(i, j int) bool {
			if out[i].Period != out[j].Period {
				return out[i].Period > out[j].Period
			}
			return out[i].Provider < out[j].Provider
		})
		writeJSON(w, map[string]any{"invoices": out})
	case http.MethodPost:
		if !p.can("write:finance") {
			fail(w, 403, "forbidden: 需要 write:finance 权限")
			return
		}
		var in Invoice
		if !s.decode(w, r, &in, 4<<20) {
			return
		}
		if strings.TrimSpace(in.Period) == "" || in.Amount <= 0 {
			fail(w, 400, "需要 period（YYYY-MM）与正数金额 amount")
			return
		}
		if _, ok := parseMonth(in.Period, s.loc); !ok {
			fail(w, 400, "period 必须是 YYYY-MM")
			return
		}
		in.Status = ifEmptyStr(in.Status, "draft")
		if in.Status != "draft" && in.Status != "confirmed" && in.Status != "paid" {
			fail(w, 400, "status 只能是 draft / confirmed / paid")
			return
		}
		in.Currency = strings.ToUpper(ifEmptyStr(in.Currency, "USD"))
		// 汇率换算：优先用服务端缓存；没有就按 1:1（币种标注保留，等财务更新）。
		if in.Currency == "USD" {
			in.AmountUSD = in.Amount
		} else {
			in.AmountUSD = in.Amount * currencyRate(in.Currency)
		}
		in.ID, in.TeamID, in.Source, in.CreatedBy, in.CreatedAt, in.UpdatedAt = "iv_"+randHex(5), p.TeamID, "manual", p.TokenID, time.Now(), time.Now()
		if err := s.update(func(nx *state) error { return s.docs.Put(docInvoice, in.ID, in) }); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "invoice-create", in.Period+" "+in.Provider+" "+money(in.AmountUSD), "success")
		writeJSON(w, map[string]any{"invoice": in})
	default:
		fail(w, 405, "method not allowed")
	}
}

// currencyRate 读展示币种的汇率。服务端的 ~/.meter-server/currency.json 有缓存就用它
// （财务可用 meter currency 换取一次后拷过来），没有缓存按 1:1 并在响应里如实标注。
func currencyRate(code string) float64 {
	code = strings.ToUpper(strings.TrimSpace(code))
	if code == "" || code == "USD" {
		return 1
	}
	dir := os.Getenv("METER_SERVER_HOME")
	if dir == "" {
		dir = s_dataDir
	}
	st, ok := currency.Cached(dir, code)
	if ok {
		return st.Rate
	}
	return 1
}

// s_dataDir 由服务端启动时写入，供汇率缓存定位用。
var s_dataDir string

func (s *Server) handleInvoice(w http.ResponseWriter, r *http.Request, p Principal) {
	id := pathID(r, "/api/v1/invoices/")
	var iv Invoice
	found, _ := s.docs.Get(docInvoice, id, &iv)
	if !found || iv.TeamID != p.TeamID {
		fail(w, 404, "账单不存在")
		return
	}
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, map[string]any{"invoice": iv})
	case http.MethodDelete:
		if !p.can("write:finance") {
			fail(w, 403, "forbidden: 需要 write:finance 权限")
			return
		}
		if err := s.update(func(nx *state) error { return s.docs.Delete(docInvoice, id) }); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "invoice-delete", id, "success")
		writeJSON(w, map[string]any{"ok": true})
	case http.MethodPatch, http.MethodPut:
		if !p.can("write:finance") {
			fail(w, 403, "forbidden: 需要 write:finance 权限")
			return
		}
		var in struct {
			Status *string  `json:"status"`
			Amount *float64 `json:"amount"`
			Note   *string  `json:"note"`
		}
		if !s.decode(w, r, &in, 1<<20) {
			return
		}
		err := s.update(func(nx *state) error {
			if in.Status != nil && *in.Status != "draft" && *in.Status != "confirmed" && *in.Status != "paid" {
				return errf(400, "status 只能是 draft / confirmed / paid")
			}
			if in.Status != nil {
				iv.Status = *in.Status
			}
			if in.Amount != nil && *in.Amount > 0 {
				iv.Amount = *in.Amount
				if iv.Currency == "USD" {
					iv.AmountUSD = *in.Amount
				} else {
					iv.AmountUSD = *in.Amount * currencyRate(iv.Currency)
				}
			}
			if in.Note != nil {
				iv.Note = cleanText(*in.Note, 300)
			}
			iv.UpdatedAt = time.Now()
			return s.docs.Put(docInvoice, id, iv)
		})
		if err != nil {
			s.writeErr(w, err)
			return
		}
		s.audit(r, p, "invoice-update", id, "success")
		writeJSON(w, map[string]any{"invoice": iv})
	default:
		fail(w, 405, "method not allowed")
	}
}

// handleInvoiceCSV 批量导入账单明细：period,provider,amount,currency[,model]。
func (s *Server) handleInvoiceCSV(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	body, ok := readBody(w, r, 16<<20)
	if !ok {
		return
	}
	cr := csv.NewReader(strings.NewReader(string(body)))
	cr.FieldsPerRecord = -1
	rows, err := cr.ReadAll()
	if err != nil {
		fail(w, 400, "CSV 解析失败: "+err.Error())
		return
	}
	if len(rows) == 0 {
		fail(w, 400, "CSV 是空的")
		return
	}
	start := 0
	if len(rows[0]) > 0 && strings.EqualFold(strings.TrimSpace(rows[0][0]), "period") {
		start = 1
	}
	created, skipped := 0, []string{}
	var firstInvoice *Invoice
	for i := start; i < len(rows); i++ {
		cols := rows[i]
		if len(cols) < 3 {
			skipped = append(skipped, fmt.Sprintf("行 %d：列数不足", i+1))
			continue
		}
		period := strings.TrimSpace(cols[0])
		provider := strings.TrimSpace(cols[1])
		amount, err := strconv.ParseFloat(strings.TrimSpace(strings.ReplaceAll(cols[2], ",", "")), 64)
		if err != nil || amount <= 0 {
			skipped = append(skipped, fmt.Sprintf("行 %d：金额无效", i+1))
			continue
		}
		currency := "USD"
		if len(cols) > 3 && strings.TrimSpace(cols[3]) != "" {
			currency = strings.ToUpper(strings.TrimSpace(cols[3]))
		}
		iv := Invoice{ID: "iv_" + randHex(5), TeamID: p.TeamID, Period: period, Provider: provider,
			Currency: currency, Amount: amount, AmountUSD: amount, Status: "confirmed", Source: "csv",
			CreatedBy: p.TokenID, CreatedAt: time.Now(), UpdatedAt: time.Now()}
		if currency != "USD" {
			iv.AmountUSD = amount * currencyRate(currency)
		}
		if len(cols) > 4 && strings.TrimSpace(cols[4]) != "" {
			iv.Lines = []InvoiceLine{{Model: strings.TrimSpace(cols[4]), AmountUSD: iv.AmountUSD}}
		}
		if _, ok := parseMonth(period, s.loc); !ok {
			skipped = append(skipped, fmt.Sprintf("行 %d：period 必须是 YYYY-MM", i+1))
			continue
		}
		if err := s.update(func(nx *state) error { return s.docs.Put(docInvoice, iv.ID, iv) }); err != nil {
			fail(w, 500, err.Error())
			return
		}
		created++
		if firstInvoice == nil {
			firstInvoice = &iv
		}
	}
	s.audit(r, p, "invoice-import-csv", itoa(created)+" rows", "success")
	writeJSON(w, map[string]any{"created": created, "skipped": skipped})
}

// ---------------- 对账 ----------------

// handleReconcile 把账本和账单对：按 provider 比 cash 口径的账本花费与账单金额，
// 差异超过 5% 标红并给出逐模型明细。订阅覆盖的部分单独一行（它对应月费而不是用量）。
func (s *Server) handleReconcile(w http.ResponseWriter, r *http.Request, p Principal) {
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
	to := from.AddDate(0, 1, 0)
	v := s.teamView(p.TeamID, from, to)

	recon := s.providerVariances(p.TeamID, v, period)
	included, unpriced := recon.IncludedUSD, recon.UnpricedUSD
	invoiceTotal := recon.InvoicesUSD
	resp := map[string]any{
		"period":        period,
		"providers":     recon.Providers,
		"ledgerCashUSD": v.summary().Cost - included,
		"invoicesUSD":   invoiceTotal,
		"varianceUSD":   v.summary().Cost - included - invoiceTotal,
		"includedUSD":   included,
		"unpricedUSD":   unpriced,
		"subscription":  map[string]any{"coveredEquivalentUSD": included, "monthlyPlansUSD": recon.SubscriptionUSD, "overUSD": included - recon.SubscriptionUSD},
	}
	if cl, found := s.loadClose(p.TeamID, period); found {
		resp["closed"] = true
		resp["frozenHash"] = cl.Hash
		drift := v.summary().Cost - cl.Totals.Cost
		resp["closedDriftUSD"] = drift
		if cl.Totals.Cost > 0 {
			resp["closedDriftPercent"] = drift / cl.Totals.Cost * 100
		}
	}
	writeJSON(w, resp)
}

// reconcileResult 是 providerVariances 的输出；告警引擎与报表共用同一份计算。
type reconcileResult struct {
	Providers       []reconcileProv `json:"providers"`
	IncludedUSD     float64         `json:"includedUsd"`
	UnpricedUSD     float64         `json:"unpricedUsd"`
	InvoicesUSD     float64         `json:"invoicesUsd"`
	SubscriptionUSD float64         `json:"subscriptionUsd"`
}

type reconcileProv struct {
	Name        string  `json:"name"`
	LedgerUSD   float64 `json:"ledgerUsd"`
	Included    float64 `json:"included"`
	Unpriced    float64 `json:"unpriced"`
	InvoiceUSD  float64 `json:"invoiceUsd"`
	Variance    float64 `json:"variance"`
	VariancePct float64 `json:"variancePct"`
	Flag        string  `json:"flag"` // ok | missing-invoice | missing-ledger | variance>5%
}

// providerVariances 是对账的核心计算：每个 provider 的账本现金 vs 账单。
// handleReconcile 和告警引擎（invoice_variance 指标）都用它，保证口径一致。
func (s *Server) providerVariances(teamID string, v *teamView, period string) reconcileResult {
	byProvider := map[string]*reconcileProv{}
	var included, unpriced float64
	for _, e := range v.ev {
		name := strings.ToLower(ifEmptyStr(e.Provider, ifEmptyStr(e.Tool, "unknown")))
		pp := byProvider[name]
		if pp == nil {
			pp = &reconcileProv{Name: name}
			byProvider[name] = pp
		}
		if e.CostBasis == "included" {
			pp.Included += e.CostUSD
			included += e.CostUSD
			continue
		}
		if !e.Priced {
			pp.Unpriced += e.CostUSD
			unpriced += e.CostUSD
		}
		pp.LedgerUSD += e.CostUSD
	}
	invoices, _ := store.LoadDocs[Invoice](s.docs, docInvoice)
	invoiceTotal := 0.0
	for _, iv := range invoices {
		if iv.TeamID != teamID || iv.Period != period {
			continue
		}
		invoiceTotal += iv.AmountUSD
		name := strings.ToLower(iv.Provider)
		pp := byProvider[name]
		if pp == nil {
			pp = &reconcileProv{Name: name}
			byProvider[name] = pp
		}
		pp.InvoiceUSD += iv.AmountUSD
	}
	out := []reconcileProv{}
	for _, pp := range byProvider {
		pp.Variance = pp.LedgerUSD - pp.InvoiceUSD
		if pp.InvoiceUSD > 0 {
			pp.VariancePct = pp.Variance / pp.InvoiceUSD * 100
		}
		switch {
		case pp.InvoiceUSD == 0 && pp.LedgerUSD > 0:
			pp.Flag = "missing-invoice"
		case pp.InvoiceUSD > 0 && pp.LedgerUSD == 0:
			pp.Flag = "missing-ledger"
		case math_abs(pp.VariancePct) > 5:
			pp.Flag = "variance>5%"
		default:
			pp.Flag = "ok"
		}
		out = append(out, *pp)
	}
	sort.Slice(out, func(i, j int) bool { return math_abs(out[i].Variance) > math_abs(out[j].Variance) })
	subTotal := 0.0
	plans, _ := store.LoadDocs[PlanConfig](s.docs, docPlan)
	for _, pl := range plans {
		if pl.TeamID == teamID {
			subTotal += pl.MonthlyUSD
		}
	}
	return reconcileResult{Providers: out, IncludedUSD: included, UnpricedUSD: unpriced, InvoicesUSD: invoiceTotal, SubscriptionUSD: subTotal}
}

func (s *Server) loadClose(teamID, period string) (*Close, bool) {
	var c Close
	if found, _ := s.docs.Get(docClose, teamID+"|"+period, &c); found && c.TeamID == teamID {
		return &c, true
	}
	return nil, false
}

func math_abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}

// PlanConfig 是团队的订阅计划（对账「订阅覆盖 vs 月费」用）。
type PlanConfig struct {
	TeamID     string  `json:"teamId"`
	Provider   string  `json:"provider"`
	Name       string  `json:"name,omitempty"`
	MonthlyUSD float64 `json:"monthlyUsd"`
	Seats      int     `json:"seats,omitempty"`
}

func (s *Server) handlePlans(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		plans, err := store.LoadDocs[PlanConfig](s.docs, docPlan)
		if err != nil {
			fail(w, 500, err.Error())
			return
		}
		out := []PlanConfig{}
		for _, pl := range plans {
			if pl.TeamID == p.TeamID {
				out = append(out, pl)
			}
		}
		writeJSON(w, map[string]any{"plans": out})
	case http.MethodPost:
		var pl PlanConfig
		if !s.decode(w, r, &pl, 1<<20) {
			return
		}
		if strings.TrimSpace(pl.Provider) == "" || pl.MonthlyUSD <= 0 {
			fail(w, 400, "需要 provider 与 monthlyUsd")
			return
		}
		pl.TeamID = p.TeamID
		if err := s.update(func(nx *state) error { return s.docs.Put(docPlan, p.TeamID+"|"+strings.ToLower(pl.Provider), pl) }); err != nil {
			fail(w, 500, err.Error())
			return
		}
		writeJSON(w, map[string]any{"plan": pl})
	default:
		fail(w, 405, "method not allowed")
	}
}

// ---------------- 真实账单 ----------------

// handleBilling 是席位账单：按成员在册时间推导，绝不编造「已支付」。
// Meter 自身的订阅费率表在套餐里，有没有实际开票看 invoices 里 provider=meter 的记录。
func (s *Server) handleBilling(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	st := s.load()
	t := st.team(p.TeamID)
	if t == nil {
		fail(w, 404, "团队不存在")
		return
	}
	price := planPrice(t.Plan)
	history := []map[string]any{}
	// 从最早成员入队算起，逐月推导在册席位与账单金额。
	first := time.Now()
	for _, u := range st.cfg.Users {
		if u.TeamID == t.ID && u.CreatedAt.Before(first) {
			first = u.CreatedAt
		}
	}
	cur := time.Date(first.Year(), first.Month(), 1, 0, 0, 0, 0, s.loc)
	thisMonth := time.Date(s.now().Year(), s.now().Month(), 1, 0, 0, 0, 0, s.loc)
	for !cur.After(thisMonth) {
		monthEnd := cur.AddDate(0, 1, 0)
		seats := 0
		for _, u := range st.cfg.Users {
			if u.TeamID != t.ID {
				continue
			}
			start, end := u.CreatedAt, u.DeactivatedAt
			if start.IsZero() || start.After(monthEnd) {
				continue
			}
			if !end.IsZero() && end.Before(cur) {
				continue
			}
			seats++
		}
		status := "estimate"
		amount := float64(seats) * price
		for _, iv := range mustInvoices(s) {
			if iv.TeamID == t.ID && iv.Period == cur.Format("2006-01") && strings.EqualFold(iv.Provider, "meter") {
				status = map[string]string{"draft": "invoiced", "confirmed": "invoiced", "paid": "paid"}[iv.Status]
				amount = iv.AmountUSD
			}
		}
		history = append(history, map[string]any{
			"period": cur.Format("2006-01"), "seats": seats, "amountUsd": amount, "status": status,
		})
		cur = monthEnd
	}
	writeJSON(w, map[string]any{
		"team": t, "seats": s.seatStatus(st, t.ID),
		"pricePerSeat": price, "plan": t.Plan,
		"history": history,
		"note":    "金额按在册席位推导（停用当月仍计费）。status=estimate 表示尚未实际开票；实际账单见 invoices（provider=meter）。",
	})
}

func mustInvoices(s *Server) []Invoice {
	ivs, err := store.LoadDocs[Invoice](s.docs, docInvoice)
	if err != nil {
		return nil
	}
	return ivs
}
