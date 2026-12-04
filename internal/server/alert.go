package server

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/smtp"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/store"
)

// AlertRule 是一条告警规则。触发条件是 metric 与 op/value 的组合，
// scope/target 决定观察对象，channels 决定通知谁。
type AlertRule struct {
	ID       string   `json:"id"`
	TeamID   string   `json:"teamId"`
	Name     string   `json:"name"`
	Enabled  bool     `json:"enabled"`
	Scope    string   `json:"scope"` // team | project | member | device | model | tool | budget
	Target   string   `json:"target,omitempty"`
	Metric   string   `json:"metric"` // budget_pct | daily_cost | spike_ratio | unpriced_pct | silent_days | policy_expiring | invoice_variance
	Op       string   `json:"op"`     // gte | lte
	Value    float64  `json:"value"`
	Channels []string `json:"channels"`
	// CooldownMinutes 是同一对象两次告警的最小间隔；0 = 只在本账期告警一次。
	CooldownMinutes int    `json:"cooldownMinutes,omitempty"`
	Severity        string `json:"severity,omitempty"` // info | warning | critical
}

// AlertChannel 是通知通道。Secret 用于 webhook 签名（HMAC-SHA256）。
type AlertChannel struct {
	ID        string    `json:"id"`
	TeamID    string    `json:"teamId"`
	Name      string    `json:"name"`
	Kind      string    `json:"kind"` // webhook | slack | email | console
	Target    string    `json:"target,omitempty"`
	Secret    string    `json:"secret,omitempty"`
	CreatedAt time.Time `json:"createdAt"`
}

func (c AlertChannel) view() map[string]any {
	secret := ""
	if c.Secret != "" {
		secret = c.Secret[:minInt(4, len(c.Secret))] + "…（已保存）"
	}
	return map[string]any{"id": c.ID, "name": c.Name, "kind": c.Kind, "target": c.Target, "secret": secret, "createdAt": c.CreatedAt}
}

// AlertEvent 是一次已触发的告警。落进文档库，控制台里能看到历史。
type AlertEvent struct {
	ID         string     `json:"id"`
	TeamID     string     `json:"teamId"`
	RuleID     string     `json:"ruleId"`
	RuleName   string     `json:"ruleName"`
	Severity   string     `json:"severity"`
	Scope      string     `json:"scope"`
	Subject    string     `json:"subject"`
	Metric     string     `json:"metric"`
	Value      float64    `json:"value"`
	Threshold  float64    `json:"threshold"`
	Message    string     `json:"message"`
	Period     string     `json:"period"`
	FirstAt    time.Time  `json:"firstAt"`
	LastAt     time.Time  `json:"lastAt"`
	Count      int        `json:"count"`
	State      string     `json:"state"` // open | resolved
	ResolvedAt time.Time  `json:"resolvedAt,omitempty"`
	Deliveries []Delivery `json:"deliveries,omitempty"`
}

type Delivery struct {
	ChannelID string    `json:"channelId"`
	At        time.Time `json:"at"`
	OK        bool      `json:"ok"`
	Error     string    `json:"error,omitempty"`
}

type alertMemo struct {
	Key     string    `json:"key"`
	FiredAt time.Time `json:"firedAt"`
	Count   int       `json:"count"`
	EventID string    `json:"eventId"`
	Subject string    `json:"subject"`
	Period  string    `json:"period"`
}

func defaultAlertRules(teamID string) []AlertRule {
	return []AlertRule{
		{ID: "al_" + randHex(3), TeamID: teamID, Name: "团队月预算 80%", Enabled: true, Scope: "budget", Metric: "budget_pct", Op: "gte", Value: 80, Severity: "warning", CooldownMinutes: 1440},
		{ID: "al_" + randHex(3), TeamID: teamID, Name: "团队月预算 100%", Enabled: true, Scope: "budget", Metric: "budget_pct", Op: "gte", Value: 100, Severity: "critical"},
		{ID: "al_" + randHex(3), TeamID: teamID, Name: "单日花费异常飙升", Enabled: true, Scope: "team", Metric: "spike_ratio", Op: "gte", Value: 3, Severity: "warning", CooldownMinutes: 720},
		{ID: "al_" + randHex(3), TeamID: teamID, Name: "设备 3 天没上报", Enabled: true, Scope: "device", Metric: "silent_days", Op: "gte", Value: 3, Severity: "info", CooldownMinutes: 1440},
		{ID: "al_" + randHex(3), TeamID: teamID, Name: "未定价事件占比过高", Enabled: true, Scope: "team", Metric: "unpriced_pct", Op: "gte", Value: 20, Severity: "warning", CooldownMinutes: 1440},
		{ID: "al_" + randHex(3), TeamID: teamID, Name: "策略签名快过期", Enabled: true, Scope: "team", Metric: "policy_expiring", Op: "lte", Value: 14, Severity: "warning", CooldownMinutes: 1440},
		{ID: "al_" + randHex(3), TeamID: teamID, Name: "账单与账本差异超 5%", Enabled: true, Scope: "team", Metric: "invoice_variance", Op: "gte", Value: 5, Severity: "warning", CooldownMinutes: 1440},
	}
}

// alertLoop 是周期评估任务，ingest 后也会被 kick 一次（有单飞保护）。
func (s *Server) alertLoop() {
	defer s.bg.Done()
	t := time.NewTicker(s.opts.AlertEvery)
	defer t.Stop()
	for {
		select {
		case <-s.stop:
			return
		case <-t.C:
			s.evaluateAll()
		case teamID := <-s.alertKick:
			s.evaluateTeam(teamID, s.now())
		}
	}
}

// kickAlerts 异步触发一次告警评估（不阻塞 ingest）。挂起任务多于缓冲时直接丢弃。
func (s *Server) kickAlerts(teamID string) {
	select {
	case s.alertKick <- teamID:
	default:
	}
}

func (s *Server) evaluateAll() {
	st := s.load()
	for _, t := range st.cfg.Teams {
		s.evaluateTeam(t.ID, s.now())
	}
}

// alertFlight 保证同一个团队同一时刻只有一次评估在跑。
var alertFlight sync.Map // teamID → bool

func (s *Server) evaluateTeam(teamID string, now time.Time) {
	if _, busy := alertFlight.LoadOrStore(teamID, true); busy {
		return
	}
	defer alertFlight.Delete(teamID)
	st := s.load()
	rules := []AlertRule{}
	for _, r := range st.alertRules {
		if r.TeamID == teamID && r.Enabled {
			rules = append(rules, r)
		}
	}
	if len(rules) == 0 {
		return
	}
	// 指标计算共用一份账本切面（本账期 + 近 8 天）。
	from, _ := periodRange("month", now)
	weekFrom := now.AddDate(0, 0, -8)
	v := s.teamView(teamID, from, now)
	wv := s.teamView(teamID, weekFrom, now)
	stats := s.budgetStatus(teamID, v.ev, now)
	now2 := now
	s.evaluatedRules(rules, teamID, v, wv, stats, st, now2)
}

// evaluate 在规则循环里产出 hit 并投递。独立成方法便于测试。
func (s *Server) evaluatedRules(rules []AlertRule, teamID string, v, wv *teamView, stats []BudgetStatus, st *state, now time.Time) {
	for _, rule := range rules {
		hits := s.ruleHits(rule, teamID, v, wv, stats, st, now)
		for _, h := range hits {
			s.fireAlert(rule, h, teamID, now)
		}
	}
}

type alertHit struct {
	Subject   string
	Metric    string
	Value     float64
	Threshold float64
	Message   string
	Period    string
	Severity  string
}

// ruleHits 计算一条规则当前的命中列表。
func (s *Server) ruleHits(rule AlertRule, teamID string, v, wv *teamView, stats []BudgetStatus, st *state, now time.Time) []alertHit {
	switch rule.Metric {
	case "budget_pct":
		var targets []BudgetStatus
		for _, bs := range stats {
			if rule.Scope == "budget" && rule.Target != "" && !strings.EqualFold(rule.Target, bs.Name) && !strings.EqualFold(rule.Target, bs.ID) {
				continue
			}
			targets = append(targets, bs)
		}
		out := []alertHit{}
		for _, bs := range targets {
			if hitNum(rule, bs.Percent) {
				out = append(out, alertHit{
					Subject: bs.Name, Metric: "budget_pct", Value: round1(bs.Percent), Threshold: rule.Value,
					Period: bs.PeriodKey, Severity: severityFor(rule, bs.Over),
					Message: fmt.Sprintf("预算「%s」已用 %.0f%%（%s / %s%s）", bs.Name, bs.Percent, money(bs.Spent), money(bs.EffectiveLimit), ifEmptyStr(blockNote(bs), "")),
				})
			}
		}
		return out
	case "daily_cost":
		if rule.Scope == "member" || rule.Scope == "device" {
			return []alertHit{}
		}
		byDay := analytics.ByDayAt(len(v.ev), v.at, time.Time{}, time.Time{})
		if len(byDay) == 0 {
			return nil
		}
		last := byDay[len(byDay)-1]
		if hitNum(rule, last.Cost) {
			return []alertHit{{Subject: "team", Metric: "daily_cost", Value: round1(last.Cost), Threshold: rule.Value, Period: now.Format("2006-01-02"),
				Severity: severityFor(rule, false), Message: fmt.Sprintf("团队单日花费 %s，超过阈值 %s", money(last.Cost), money(rule.Value))}}
		}
	case "spike_ratio":
		today := 0.0
		dayKey := now.Format("2006-01-02")
		for _, e := range v.ev {
			if e.Time.Format("2006-01-02") == dayKey {
				today += e.CostUSD
			}
		}
		// 基线：前 7 天的日均
		var sum float64
		var days int
		for _, d := range analytics.ByDayAt(len(wv.ev), wv.at, time.Time{}, time.Time{}) {
			if d.Date.Format("2006-01-02") == dayKey {
				continue
			}
			sum += d.Cost
			days++
		}
		if days == 0 || sum <= 0 {
			return nil
		}
		avg := sum / float64(days)
		if avg < 0.5 {
			return nil
		}
		ratio := today / avg
		if hitNum(rule, ratio) {
			return []alertHit{{Subject: "team", Metric: "spike_ratio", Value: round1(ratio), Threshold: rule.Value, Period: dayKey,
				Severity: severityFor(rule, false), Message: fmt.Sprintf("今日花费 %s 是近 7 天日均（%s）的 %.1f 倍", money(today), money(avg), ratio)}}
		}
	case "unpriced_pct":
		var unpriced float64
		for _, e := range v.ev {
			if !e.Priced {
				unpriced += e.CostUSD
			}
		}
		total := v.summary().Cost
		if total <= 0 {
			return nil
		}
		pct := unpriced / total * 100
		if hitNum(rule, pct) {
			return []alertHit{{Subject: "team", Metric: "unpriced_pct", Value: round1(pct), Threshold: rule.Value, Period: periodKey("month", now),
				Severity: severityFor(rule, false), Message: fmt.Sprintf("本月 %.0f%% 的花费（%s）没有定价数据：模型不在价目表或计费口径未识别", pct, money(unpriced))}}
		}
	case "invoice_variance":
		// 账单 vs 账本：对上一自然月的 provider 差异逐家核对（Value 是阈值 %，
		// 默认 5）。有账单可对才告警；没有账单是「missing-invoice」，由
		// reconcile 报表呈现，不在这里刷屏。
		prev := now.AddDate(0, -1, 0)
		period := prev.Format("2006-01")
		from, ok := parseMonth(period, now.Location())
		if !ok {
			return nil
		}
		v := s.teamView(teamID, from, from.AddDate(0, 1, 0))
		recon := s.providerVariances(teamID, v, period)
		out := []alertHit{}
		for _, pp := range recon.Providers {
			if pp.Flag != "variance>5%" && !(pp.InvoiceUSD > 0 && math_abs(pp.VariancePct) >= rule.Value) {
				continue
			}
			if !hitNum(rule, math_abs(pp.VariancePct)) {
				continue
			}
			out = append(out, alertHit{
				Subject: pp.Name, Metric: "invoice_variance", Value: round1(math_abs(pp.VariancePct)), Threshold: rule.Value,
				Period: period, Severity: severityFor(rule, math_abs(pp.VariancePct) >= 20),
				Message: fmt.Sprintf("%s %s 账单差异 %.1f%%（账本 %s vs 账单 %s，差 %s）",
					period, pp.Name, pp.VariancePct, money(pp.LedgerUSD), money(pp.InvoiceUSD), money(pp.Variance)),
			})
		}
		return out
	case "silent_days":
		lastSeen := map[string]time.Time{}
		for _, d := range st.devices {
			if d.TeamID != teamID {
				continue
			}
			if rule.Scope == "device" && rule.Target != "" && rule.Target != d.ID && !strings.EqualFold(rule.Target, d.Name) {
				continue
			}
			lastSeen[d.ID] = d.LastSeen
		}
		if rule.Scope == "member" {
			lastSeen = map[string]time.Time{}
			for _, u := range st.cfg.Users {
				if u.TeamID == teamID && u.LastSeen.After(time.Time{}) {
					if rule.Target != "" && rule.Target != u.ID && !strings.EqualFold(rule.Target, u.Email) {
						continue
					}
					lastSeen[u.ID] = u.LastSeen
				}
			}
		}
		out := []alertHit{}
		for id, at := range lastSeen {
			if at.IsZero() {
				continue
			}
			days := int(now.Sub(at).Hours() / 24)
			if hitNum(rule, float64(days)) {
				name := st.memberName(id)
				if name == "" {
					name = id
				}
				out = append(out, alertHit{Subject: id, Metric: "silent_days", Value: float64(days), Threshold: rule.Value, Period: now.Format("2006-01-02"),
					Severity: severityFor(rule, false), Message: fmt.Sprintf("%s 已 %d 天没有上报数据（最后在线 %s）：设备可能离线或没有采集到数据", name, days, at.Format("01-02 15:04"))})
			}
		}
		return out
	case "policy_expiring":
		doc, ok := st.currentPolicy(teamID)
		if !ok || doc.NotAfter.IsZero() {
			return nil
		}
		days := int(time.Until(doc.NotAfter).Hours() / 24)
		if hitNum(rule, float64(days)) {
			return []alertHit{{Subject: "policy", Metric: "policy_expiring", Value: float64(days), Threshold: rule.Value, Period: now.Format("2006-01"),
				Severity: severityFor(rule, false), Message: fmt.Sprintf("团队策略 v%d 将在 %d 天后过期（%s），过期后客户端回落本地默认策略，请重新发布", doc.Version, days, doc.NotAfter.Format("2006-01-02"))}}
		}
	}
	return nil
}

func hitNum(rule AlertRule, v float64) bool {
	if rule.Op == "lte" {
		return v <= rule.Value
	}
	return v >= rule.Value
}

func severityFor(rule AlertRule, over bool) string {
	if rule.Severity != "" {
		return rule.Severity
	}
	if over {
		return "critical"
	}
	return "warning"
}

func blockNote(bs BudgetStatus) string {
	if bs.Block {
		return "，超限将阻断新会话"
	}
	return ""
}

func round1(v float64) float64 { return math_round2(v) }

func math_round2(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}

func money(v float64) string {
	return fmt.Sprintf("$%.2f", v)
}

// fireAlert 去重 + 落库 + 投递。
func (s *Server) fireAlert(rule AlertRule, h alertHit, teamID string, now time.Time) {
	key := rule.ID + "|" + h.Subject + "|" + h.Period
	var memo alertMemo
	existing := false
	err := s.update(func(nx *state) error {
		m, ok := nx.alertMemo[key]
		existing = ok
		// 账期内第一次触发直接发；之后要等冷却时间。
		if ok && !s.canRefire(m, now, rule.CooldownMinutes) {
			memo = m
			return nil
		}
		ev := AlertEvent{ID: "ae_" + randHex(6), TeamID: teamID, RuleID: rule.ID, RuleName: rule.Name,
			Severity: h.Severity, Scope: rule.Scope, Subject: h.Subject, Metric: h.Metric,
			Value: h.Value, Threshold: h.Threshold, Message: h.Message, Period: h.Period,
			LastAt: now, State: "open", Deliveries: []Delivery{}}
		if ok {
			ev.FirstAt, ev.Count = m.FiredAt, m.Count+1
		} else {
			ev.FirstAt, ev.Count = now, 1
		}
		memo = alertMemo{Key: key, FiredAt: now, Count: ev.Count, EventID: ev.ID, Subject: h.Subject, Period: h.Period}
		nx.alertMemo[key] = memo
		if err := s.docs.Put(docAlertMemo, key, memo); err != nil {
			return err
		}
		if err := s.docs.Put(docAlertEvent, ev.ID, ev); err != nil {
			return err
		}
		return nil
	})
	if err != nil || (existing && !s.canRefire(memo, now, rule.CooldownMinutes)) {
		return
	}
	s.deliver(teamID, rule, memo.EventID, h, now)
}

// canRefire 判断是否冷却结束（冷却 0 = 本账期只告警一次）。
func (s *Server) canRefire(m alertMemo, now time.Time, cooldown int) bool {
	if cooldown <= 0 {
		return false
	}
	return now.Sub(m.FiredAt) >= time.Duration(cooldown)*time.Minute
}

// deliver 向规则的所有通道投递。channel 为空时事件留在控制台（站内告警）。
func (s *Server) deliver(teamID string, rule AlertRule, eventID string, h alertHit, now time.Time) {
	st := s.load()
	chans := []AlertChannel{}
	for _, id := range rule.Channels {
		if c := st.channel(id); c != nil && c.TeamID == teamID {
			chans = append(chans, *c)
		}
	}
	if len(chans) == 0 {
		return
	}
	title := fmt.Sprintf("[Meter][%s] %s", strings.ToUpper(h.Severity), rule.Name)
	body := h.Message + "\n\n对象: " + h.Subject + " · 指标: " + h.Metric + " · 当前值: " + fmt.Sprint(h.Value) +
		" · 阈值: " + fmt.Sprint(h.Threshold) + " · 账期: " + h.Period
	var wg sync.WaitGroup
	for _, c := range chans {
		wg.Add(1)
		go func(c AlertChannel) {
			defer wg.Done()
			ok, msg := s.sendAlert(c, title, body)
			_ = s.update(func(nx *state) error {
				var ev AlertEvent
				if found, _ := s.docs.Get(docAlertEvent, eventID, &ev); !found {
					return nil
				}
				ev.Deliveries = append(ev.Deliveries, Delivery{ChannelID: c.ID, At: now, OK: ok, Error: msg})
				return s.docs.Put(docAlertEvent, eventID, ev)
			})
		}(c)
	}
	wg.Wait()
}

// sendAlert 按 channel 类型投递。webhook 带 HMAC 签名，slack 用 Incoming Webhook，
// email 走 SMTP（METER_SMTP_URL / --smtp-url 配置）。
func (s *Server) sendAlert(c AlertChannel, title, body string) (bool, string) {
	switch c.Kind {
	case "slack":
		payload, _ := json.Marshal(map[string]any{"text": title + "\n" + body})
		return s.postJSON(c.Target, payload, "")
	case "webhook":
		payload, _ := json.Marshal(map[string]any{
			"alert": title, "message": body, "teamId": c.TeamID, "sentAt": time.Now(),
		})
		sig := ""
		if c.Secret != "" {
			mac := hmac.New(sha256.New, []byte(c.Secret))
			mac.Write(payload)
			sig = "sha256=" + hex.EncodeToString(mac.Sum(nil))
		}
		return s.postJSON(c.Target, payload, sig)
	case "email":
		if s.mailer == nil || !s.mailer.ok {
			return false, "未配置 SMTP（--smtp-url）"
		}
		return s.mailer.send(c.Target, title, body)
	default:
		return false, "未知通道类型 " + c.Kind
	}
}

// postJSON 投递 webhook。默认拒绝指向内网/本机的地址，--allow-private-webhooks 放开。
func (s *Server) postJSON(target string, payload []byte, signature string) (bool, string) {
	u, err := url.Parse(target)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false, "webhook 地址无效"
	}
	host := u.Hostname()
	if ip := net.ParseIP(host); ip != nil {
		if !s.opts.AllowPrivateHooks && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()) {
			return false, "webhook 指向内网地址被拒绝（--allow-private-webhooks 可放开）"
		}
	} else if !s.opts.AllowPrivateHooks && isPrivateHost(host) {
		return false, "webhook 指向内网主机被拒绝"
	}
	req, err := http.NewRequest(http.MethodPost, target, bytes.NewReader(payload))
	if err != nil {
		return false, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "meterd-alerts/"+Version)
	if signature != "" {
		req.Header.Set("X-Meter-Signature", signature)
	}
	resp, err := (&http.Client{Timeout: 10 * time.Second}).Do(req)
	if err != nil {
		return false, err.Error()
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 {
		return false, fmt.Sprintf("HTTP %d", resp.StatusCode)
	}
	return true, ""
}

func isPrivateHost(host string) bool {
	host = strings.ToLower(host)
	if host == "localhost" || strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return true
	}
	addrs, err := net.LookupHost(host)
	if err != nil {
		return false
	}
	for _, a := range addrs {
		if ip := net.ParseIP(a); ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
			return true
		}
	}
	return false
}

// ---------------- hook 投递器（预留，告警直接用 postJSON） ----------------

type hookSender struct{ allowPrivate bool }

func newHookSender(allowPrivate bool) *hookSender { return &hookSender{allowPrivate: allowPrivate} }

// ---------------- SMTP ----------------

type mailer struct {
	ok  bool
	url string
}

func newMailer(smtpURL string) *mailer { return &mailer{ok: smtpURL != "", url: smtpURL} }

// send 用 net/smtp 投递邮件。url 形如 smtp://user:pass@host:587。
func (m *mailer) send(to, subject, body string) (bool, string) {
	u, err := url.Parse(m.url)
	if err != nil || u.Scheme != "smtp" || u.Host == "" {
		return false, "SMTP 地址无效（smtp://user:pass@host:587）"
	}
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = "587"
	}
	from := u.User.Username()
	if from == "" {
		from = "meter@" + host
	}
	pass, _ := u.User.Password()
	addr := host + ":" + port
	msg := buildMail(from, to, subject, body)
	auth := smtpPlainAuth(host, from, pass)
	var conn net.Conn
	if port == "465" {
		conn, err = tls.Dial("tcp", addr, &tls.Config{ServerName: host})
		if err != nil {
			return false, err.Error()
		}
		ok, err2 := smtpSend(conn, host, auth, from, []string{to}, msg)
		conn.Close()
		return ok, errStr(err2)
	}
	ok, err2 := smtpSendWithStartTLS(addr, host, auth, from, []string{to}, msg)
	return ok, errStr(err2)
}

func errStr(err error) string {
	if err == nil {
		return ""
	}
	return err.Error()
}

func buildMail(from, to, subject, body string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "From: Meter <%s>\r\nTo: <%s>\r\nSubject: %s\r\nMIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\n%s\r\n", from, to, subject, body)
	return b.Bytes()
}

// ---------------- 告警接口 ----------------

func (s *Server) handleAlertRules(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		st := s.load()
		out := []AlertRule{}
		for _, rule := range st.alertRules {
			if rule.TeamID == p.TeamID {
				out = append(out, rule)
			}
		}
		writeJSON(w, map[string]any{"rules": out})
	case http.MethodPost:
		if !p.can("admin") {
			fail(w, 403, "forbidden: 需要 admin 权限")
			return
		}
		var rule AlertRule
		if !s.decode(w, r, &rule, 1<<20) {
			return
		}
		if msg := validAlert(rule); msg != "" {
			fail(w, 400, msg)
			return
		}
		rule.ID, rule.TeamID = "al_"+randHex(4), p.TeamID
		rule.Enabled = true // 新建的规则就是启用状态；停用走 DELETE + 重建
		if rule.Severity == "" {
			rule.Severity = "warning"
		}
		if err := s.update(func(nx *state) error {
			nx.alertRules = append(nx.alertRules, rule)
			return s.docs.Put(docAlertRule, rule.ID, rule)
		}); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "alert-rule-create", rule.ID+" "+rule.Name, "success")
		writeJSON(w, map[string]any{"rule": rule})
	case http.MethodDelete:
		// 停用/删除规则：?id=。规则要能下线，否则误建的规则永远在评估循环里跑。
		if !p.can("admin") {
			fail(w, 403, "forbidden: 需要 admin 权限")
			return
		}
		id := r.URL.Query().Get("id")
		if id == "" {
			fail(w, 400, "id required")
			return
		}
		var removed *AlertRule
		if err := s.update(func(nx *state) error {
			for i, rule := range nx.alertRules {
				if rule.ID == id && rule.TeamID == p.TeamID {
					removed = &nx.alertRules[i]
					nx.alertRules = append(nx.alertRules[:i], nx.alertRules[i+1:]...)
					break
				}
			}
			if removed == nil {
				return errf(404, "规则不存在")
			}
			return s.docs.Delete(docAlertRule, id)
		}); err != nil {
			s.writeErr(w, err)
			return
		}
		s.audit(r, p, "alert-rule-delete", id+" "+removed.Name, "success")
		writeJSON(w, map[string]any{"ok": true, "deleted": id})
	default:
		fail(w, 405, "method not allowed")
	}
}

func validAlert(rule AlertRule) string {
	if strings.TrimSpace(rule.Name) == "" {
		return "name required"
	}
	switch rule.Metric {
	case "budget_pct", "daily_cost", "spike_ratio", "unpriced_pct", "silent_days", "policy_expiring", "invoice_variance":
	default:
		return "metric 只支持 budget_pct / daily_cost / spike_ratio / unpriced_pct / silent_days / policy_expiring / invoice_variance"
	}
	if rule.Op != "gte" && rule.Op != "lte" {
		return "op 只能是 gte / lte"
	}
	return ""
}

func (s *Server) handleAlertEvents(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	events, err := s.loadAlertEvents(p.TeamID)
	if err != nil {
		fail(w, 500, err.Error())
		return
	}
	writeJSON(w, map[string]any{"events": events})
}

func (s *Server) loadAlertEvents(teamID string) ([]AlertEvent, error) {
	all, err := store.LoadDocs[AlertEvent](s.docs, docAlertEvent)
	if err != nil {
		return nil, err
	}
	out := []AlertEvent{}
	for _, e := range all {
		if e.TeamID == teamID {
			out = append(out, e)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].LastAt.After(out[j].LastAt) })
	if len(out) > 200 {
		out = out[:200]
	}
	return out, nil
}

func (s *Server) handleAlertChannels(w http.ResponseWriter, r *http.Request, p Principal) {
	switch r.Method {
	case http.MethodGet:
		st := s.load()
		out := []map[string]any{}
		for _, c := range st.alertChans {
			if c.TeamID == p.TeamID {
				out = append(out, c.view())
			}
		}
		writeJSON(w, map[string]any{"channels": out})
	case http.MethodPost:
		var c AlertChannel
		if !s.decode(w, r, &c, 1<<20) {
			return
		}
		switch c.Kind {
		case "webhook", "slack", "email", "console":
		default:
			fail(w, 400, "kind 只能是 webhook / slack / email / console")
			return
		}
		if c.Kind != "console" && strings.TrimSpace(c.Target) == "" {
			fail(w, 400, "target required")
			return
		}
		if strings.TrimSpace(c.Name) == "" {
			c.Name = c.Kind
		}
		c.ID, c.TeamID, c.CreatedAt = "ac_"+randHex(4), p.TeamID, time.Now()
		if err := s.update(func(nx *state) error {
			nx.alertChans = append(nx.alertChans, c)
			return s.docs.Put(docAlertChan, c.ID, c)
		}); err != nil {
			fail(w, 500, err.Error())
			return
		}
		s.audit(r, p, "alert-channel-create", c.ID+" "+c.Kind, "success")
		writeJSON(w, map[string]any{"channel": c.view()})
	default:
		fail(w, 405, "method not allowed")
	}
}

func (s *Server) handleAlertEvaluate(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	s.evaluateTeam(p.TeamID, s.now())
	writeJSON(w, map[string]any{"ok": true})
}

// handleAlertTest 发一条测试告警到指定通道。
func (s *Server) handleAlertTest(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	var in struct{ ChannelID string }
	if !s.decode(w, r, &in, 1<<20) {
		return
	}
	c := s.load().channel(in.ChannelID)
	if c == nil || c.TeamID != p.TeamID {
		fail(w, 404, "通道不存在")
		return
	}
	ok, msg := s.sendAlert(*c, "[Meter] 测试告警", "这是一条来自 Meter 的测试告警。收到它说明通道配置正确。")
	code := 200
	if !ok {
		code = 502
	}
	writeJSONStatus(w, code, map[string]any{"ok": ok, "error": msg})
}

func writeJSONStatus(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// ---------------- SMTP 传输 ----------------

func smtpPlainAuth(host, from, pass string) smtp.Auth {
	if pass == "" {
		return nil
	}
	return smtp.PlainAuth("", from, pass, host)
}

// smtpSend 在已建立的连接（隐式 TLS）上完成一次投递。
func smtpSend(conn net.Conn, host string, auth smtp.Auth, from string, to []string, msg []byte) (bool, error) {
	c, err := smtp.NewClient(conn, host)
	if err != nil {
		return false, err
	}
	defer c.Close()
	if auth != nil {
		if ok, _ := c.Extension("AUTH"); ok {
			if err := c.Auth(auth); err != nil {
				return false, err
			}
		}
	}
	if err := c.Mail(from); err != nil {
		return false, err
	}
	for _, rcpt := range to {
		if err := c.Rcpt(rcpt); err != nil {
			return false, err
		}
	}
	w, err := c.Data()
	if err != nil {
		return false, err
	}
	if _, err := w.Write(msg); err != nil {
		return false, err
	}
	if err := w.Close(); err != nil {
		return false, err
	}
	return c.Quit() == nil, nil
}

// smtpSendWithStartTLS 走 587 端口的标准投递（net/smtp 自带 STARTTLS）。
func smtpSendWithStartTLS(addr, host string, auth smtp.Auth, from string, to []string, msg []byte) (bool, error) {
	err := smtp.SendMail(addr, auth, from, to, msg)
	return err == nil, err
}
