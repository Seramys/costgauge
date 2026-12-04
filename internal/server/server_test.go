package server

// 端到端测试：不 mock 内部状态，直接 HTTP 打路由，验证三个结构性缺陷的修复
// 与 P0/P1 治理面的真实行为。

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"crypto/ed25519"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/store/sqlitebackend"
)

func newTestServer(t *testing.T) (*Server, *httptest.Server, string) {
	t.Helper()
	s, err := New(Options{
		DataDir: t.TempDir(), Token: "test-admin-token",
		Team: "Test Team", Seats: 5, NoBackground: true, Quiet: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	ts := httptest.NewServer(s.routes())
	t.Cleanup(func() { ts.Close(); s.Close() })
	return s, ts, "test-admin-token"
}

func do(t *testing.T, method, url, token string, body any, out any) int {
	t.Helper()
	var rd *bytes.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	} else {
		rd = bytes.NewReader(nil)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil && resp.StatusCode < 300 {
			t.Fatalf("decode %s: %v", url, err)
		}
	}
	return resp.StatusCode
}

func mustCode(t *testing.T, want int, got int, ctx ...string) {
	t.Helper()
	if want != got {
		c := "request"
		if len(ctx) > 0 {
			c = ctx[0]
		}
		t.Fatalf("%s: HTTP %d, want %d", c, got, want)
	}
}

// enrollDevice 走完整的入队流程：管理员发码 → 匿名入队 → 拿设备 token。
func enrollDevice(t *testing.T, ts *httptest.Server, admin, memberID, deviceID string) string {
	t.Helper()
	var code struct {
		Code string `json:"code"`
	}
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/enroll-codes", admin,
		map[string]any{"memberId": memberID, "maxUses": 5}, &code), "enroll-codes")
	if code.Code == "" {
		t.Fatal("enroll code 为空")
	}
	var resp struct {
		Token    string `json:"token"`
		MemberID string `json:"memberId"`
		TeamID   string `json:"teamId"`
	}
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/enroll", "",
		map[string]any{"code": code.Code, "deviceId": deviceID, "deviceName": "dev-" + deviceID}, &resp), "enroll")
	if resp.Token == "" || resp.MemberID == "" {
		t.Fatalf("入队响应缺字段: %+v", resp)
	}
	return resp.Token
}

func adminMemberID(t *testing.T, ts *httptest.Server, admin string) string {
	t.Helper()
	var users struct {
		Users []struct {
			ID    string `json:"id"`
			Role  string `json:"role"`
			Email string `json:"email"`
		} `json:"users"`
	}
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/users", admin, nil, &users), "users")
	for _, u := range users.Users {
		if u.Role == "admin" {
			return u.ID
		}
	}
	t.Fatal("找不到管理员成员")
	return ""
}

func ev(t time.Time, model_, project, session string, in, out int64, cost float64) model.Event {
	return model.Event{
		Time: t, Tool: "claude", Provider: "anthropic", Model: model_, Project: project,
		SessionID: session, Input: in, Output: out, CostUSD: cost, CostBasis: "calculated",
	}
}

// TestAttributionAndServerPricing 是两个结构性缺陷的核心回归：
// 事件在服务端按事件时间归到人（设备改绑不改历史），成本由服务端重算。
func TestAttributionAndServerPricing(t *testing.T) {
	s, ts, admin := newTestServer(t)
	mid := adminMemberID(t, ts, admin)
	devTok := enrollDevice(t, ts, admin, mid, "dev-1")
	now := time.Now()

	ing := func(token, device string, events []model.Event) (int, map[string]any) {
		var resp map[string]any
		code := do(t, "POST", ts.URL+"/api/v1/ingest", token,
			map[string]any{"deviceId": device, "deviceName": "d", "events": events}, &resp)
		return code, resp
	}

	// 1) 客户端谎报成本 $0.01：服务端按价目表重算，并把差异留在对账列。
	t1 := now.Add(-2 * time.Hour)
	st, resp := ing(devTok, "dev-1", []model.Event{ev(t1, "claude-sonnet-4-5", "api", "s1", 10000, 1000, 0.01)})
	mustCode(t, 200, st, "ingest")
	if resp["accepted"].(float64) != 1 {
		t.Fatalf("accepted=%v", resp["accepted"])
	}

	v := s.teamView(s.load().cfg.Teams[0].ID, time.Time{}, time.Time{})
	if len(v.ev) != 1 {
		t.Fatalf("团队视图应有 1 条事件，得到 %d", len(v.ev))
	}
	e := v.ev[0]
	if e.TeamID == "" || e.MemberID != mid {
		t.Fatalf("归因缺失: team=%q member=%q want %q", e.TeamID, e.MemberID, mid)
	}
	if e.CostUSD <= 0 {
		t.Fatal("服务端计价后成本仍为 0")
	}
	if e.CostUSD == 0.01 {
		t.Fatal("客户端自报价直接进了账本")
	}
	if e.ClientCostUSD != 0.01 {
		t.Fatalf("对账列应保留客户端自报价 0.01，得到 %v", e.ClientCostUSD)
	}
	if e.PriceVersion == 0 {
		t.Fatal("PriceVersion 未落库")
	}

	// 2) 设备改绑到另一个成员：按事件时间归因——改绑前发生的事件补传
	//    仍归原主人，改绑后的事件归新主人。
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/users", admin,
		map[string]any{"email": "bob@example.com", "name": "Bob", "role": "member"}, nil), "create user")
	bobID := findUserID(t, ts, admin, "bob@example.com")
	_ = enrollDevice(t, ts, admin, bobID, "dev-2")

	t2 := now.Add(-1 * time.Hour)
	// 管理员把 dev-1 改绑给 bob（从此刻起的新事件归 bob）。
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/devices/dev-1", admin,
		map[string]any{"memberId": bobID}, nil), "rebind dev-1")

	// (a) 补传一条改绑之前的事件：绑定区间按事件时间命中旧主人。
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/ingest", devTok,
		map[string]any{"deviceId": "dev-1", "events": []model.Event{ev(t2, "claude-sonnet-4-5", "api", "s2", 5000, 500, 0)}}, nil), "ingest-2")
	// (b) 改绑之后的新事件归 bob。
	t3 := now.Add(10 * time.Minute)
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/ingest", devTok,
		map[string]any{"deviceId": "dev-1", "events": []model.Event{ev(t3, "claude-sonnet-4-5", "api", "s3", 5000, 500, 0)}}, nil), "ingest-3")

	v = s.teamView(s.load().cfg.Teams[0].ID, time.Time{}, time.Time{})
	if len(v.ev) != 3 {
		t.Fatalf("应有 3 条事件，得到 %d", len(v.ev))
	}
	byTime := map[string]string{}
	for _, e := range v.ev {
		byTime[e.Time.Format("15:04:05")] = e.MemberID
	}
	if byTime[t1.Format("15:04:05")] != mid {
		t.Fatalf("历史事件应保持原归属 %q，得到 %q", mid, byTime[t1.Format("15:04:05")])
	}
	if byTime[t2.Format("15:04:05")] != mid {
		t.Fatalf("改绑前补传的事件应归原主人 %q，得到 %q", mid, byTime[t2.Format("15:04:05")])
	}
	if byTime[t3.Format("15:04:05")] != bobID {
		t.Fatalf("改绑后的事件应归 bob %q，得到 %q", bobID, byTime[t3.Format("15:04:05")])
	}
}

func findUserID(t *testing.T, ts *httptest.Server, admin, email string) string {
	t.Helper()
	var users struct {
		Users []struct {
			ID    string `json:"id"`
			Email string `json:"email"`
		} `json:"users"`
	}
	do(t, "GET", ts.URL+"/api/v1/users", admin, nil, &users)
	for _, u := range users.Users {
		if u.Email == email {
			return u.ID
		}
	}
	t.Fatalf("找不到 %s", email)
	return ""
}

// TestRBACMemberIsolation：成员只能看自己；member 聚合需要 read:team。
func TestRBACMemberIsolation(t *testing.T) {
	_, ts, admin := newTestServer(t)
	mid := adminMemberID(t, ts, admin)
	adminTok := enrollDevice(t, ts, admin, mid, "dev-a")
	alice := map[string]any{"email": "alice@example.com", "name": "Alice", "role": "member"}
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/users", admin, alice, nil), "create alice")
	aliceID := findUserID(t, ts, admin, "alice@example.com")
	aliceTok := enrollDevice(t, ts, admin, aliceID, "dev-b")

	now := time.Now()
	do(t, "POST", ts.URL+"/api/v1/ingest", adminTok,
		map[string]any{"deviceId": "dev-a", "events": []model.Event{ev(now.Add(-time.Hour), "claude-sonnet-4-5", "p1", "sa", 1000, 100, 0.5)}}, nil)
	do(t, "POST", ts.URL+"/api/v1/ingest", aliceTok,
		map[string]any{"deviceId": "dev-b", "events": []model.Event{ev(now.Add(-30*time.Minute), "claude-sonnet-4-5", "p1", "sb", 1000, 100, 0.5)}}, nil)

	var sum map[string]any
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/summary?days=7", aliceTok, nil, &sum))
	sm := sum["summary"].(map[string]any)
	if sm["costUsd"].(float64) > 1.0 {
		t.Fatalf("alice 只应看到自己的花费，得到 %v", sm["costUsd"])
	}
	// 管理员能看到两人的（调用数=2）；alice 只看到自己的（=1）。
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/summary?days=7", adminTok, nil, &sum))
	if int(sum["summary"].(map[string]any)["calls"].(float64)) != 2 {
		t.Fatalf("管理员应看到全队 2 次调用，得到 %v", sum["summary"].(map[string]any)["calls"])
	}
	// member 聚合需要 read:team。
	mustCode(t, 403, do(t, "GET", ts.URL+"/api/v1/usage?by=member", aliceTok, nil, nil))
	// events 明细：alice 不能看别人的 session。
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/events?limit=100", aliceTok, nil, &sum))
	evs := sum["events"].([]any)
	for _, x := range evs {
		e := x.(map[string]any)
		if e["memberId"] != aliceID {
			t.Fatalf("alice 看到了别人的事件: memberId=%v", e["memberId"])
		}
	}
}

// TestBudgetEnforcementViaBundle：预算下发 → bundle 里有 hard 限制 → 回执计数。
func TestBudgetEnforcementViaBundle(t *testing.T) {
	_, ts, admin := newTestServer(t)
	mid := adminMemberID(t, ts, admin)
	devTok := enrollDevice(t, ts, admin, mid, "dev-1")

	var created struct {
		Budget struct {
			ID string `json:"id"`
		} `json:"budget"`
	}
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/budgets", admin,
		map[string]any{"name": "月度红线", "scope": "team", "period": "month", "limit": 10, "warn": 50, "block": true}, &created), "budget create")
	bid := created.Budget.ID
	if bid == "" {
		t.Fatal("预算 id 为空")
	}

	// bundle：guard pack 必须带着这条预算（含服务端算好的 spent）。
	var bundle struct {
		GuardPack struct {
			TeamID  string `json:"teamId"`
			Limits  []struct {
				BudgetID string  `json:"budgetId"`
				Hard     bool    `json:"hard"`
				Limit    float64 `json:"limit"`
				Spent    float64 `json:"spent"`
			} `json:"limits"`
			SessionCaps struct {
				HardCapUSD float64 `json:"hardCapUsd"`
			} `json:"sessionCaps"`
		} `json:"guardPack"`
		Policy struct {
			Payload   json.RawMessage `json:"payload"`
			Signature string          `json:"signature"`
			PublicKey string          `json:"publicKey"`
		} `json:"policy"`
	}
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/bundle", devTok, nil, &bundle))
	found := false
	for _, l := range bundle.GuardPack.Limits {
		if l.BudgetID == bid {
			found = true
			if !l.Hard || l.Limit != 10 {
				t.Fatalf("guard limit 配置不符: %+v", l)
			}
		}
	}
	if !found {
		t.Fatal("bundle 的 guard pack 里没有团队预算")
	}

	// 签名可验：CLI 侧的验签逻辑在这里复现一次。
	pub, err := base64.StdEncoding.DecodeString(bundle.Policy.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		t.Fatalf("公钥无效: %v", err)
	}
	sig, err := base64.StdEncoding.DecodeString(bundle.Policy.Signature)
	if err != nil {
		t.Fatalf("签名无效: %v", err)
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), bundle.Policy.Payload, sig) {
		t.Fatal("策略 envelope 验签失败")
	}

	// 回执：guard 拦了一次 → 预算状态里的 blocked 计数 +1。
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/receipts", devTok,
		map[string]any{"receipts": []map[string]any{{"budgetId": bid, "scope": "team", "reason": "test", "at": time.Now().UTC()}}}, nil), "receipts")
	var bstats struct {
		Status []struct {
			ID     string `json:"id"`
			Blocked int  `json:"blocked"`
		} `json:"status"`
	}
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/budgets", admin, nil, &bstats))
	for _, b := range bstats.Status {
		if b.ID == bid && b.Blocked != 1 {
			t.Fatalf("回执未计数: blocked=%d", b.Blocked)
		}
	}
}

// TestPolicyVersioning：发布 → 带版本 → 指定版本可拉 → 回滚产生更高版本。
func TestPolicyVersioning(t *testing.T) {
	_, ts, admin := newTestServer(t)
	// 每个团队都有 seed 的 v1；发布一个 v2。
	var pub struct {
		Version int `json:"version"`
	}
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/policies", admin,
		map[string]any{"rules": []map[string]any{{"id": "model-allowlist", "name": "模型白名单", "enabled": true, "action": "block", "value": "claude-*"}}, "note": "test"}, &pub), "publish")
	if pub.Version < 2 {
		t.Fatalf("发布版本应递增，得到 %d", pub.Version)
	}
	var env struct {
		Payload struct {
			Version int `json:"version"`
		} `json:"payload"`
	}
	mustCode(t, 200, do(t, "GET", fmt.Sprintf("%s/api/v1/policies?version=1", ts.URL), admin, nil, &env))
	if env.Payload.Version != 1 {
		t.Fatalf("?version=1 应返回 v1，得到 %d", env.Payload.Version)
	}
	// 回滚到 v1 → 产生 v(N+1)。
	var rb struct {
		Version int `json:"version"`
	}
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/policies/rollback", admin,
		map[string]any{"to": 1}, &rb), "rollback")
	if rb.Version <= pub.Version {
		t.Fatalf("回滚应产生更高版本 %d，得到 %d", pub.Version+1, rb.Version)
	}
}

// TestAuditChain：管理动作落审计，链可验证；篡改能被发现。
func TestAuditChain(t *testing.T) {
	s, ts, admin := newTestServer(t)
	mid := adminMemberID(t, ts, admin)
	_ = enrollDevice(t, ts, admin, mid, "dev-1")
	var res map[string]any
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/audit?verify=1", admin, nil, &res))
	if res["verified"] != true {
		t.Fatalf("审计链应完整: %v", res)
	}
	// 人工篡改内存里的一条 → verify 应该报断点。
	if n := len(s.auditLog.mem); n == 0 {
		t.Fatal("审计内存为空")
	}
	s.auditLog.mem[0].Object = "被篡改"
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/audit?verify=1", admin, nil, &res))
	if res["verified"] == true {
		t.Fatal("篡改后验证应失败")
	}
}

// TestCloseInvoiceReconcile：关账冻结 + 哈希核对 + 账单对账。
func TestCloseInvoiceReconcile(t *testing.T) {
	_, ts, admin := newTestServer(t)
	mid := adminMemberID(t, ts, admin)
	devTok := enrollDevice(t, ts, admin, mid, "dev-1")
	prev := time.Now().AddDate(0, -1, 0).Format("2006-01")
	// 上一账期的事件。
	t0 := time.Now().AddDate(0, -1, -1)
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/ingest", devTok,
		map[string]any{"deviceId": "dev-1", "events": []model.Event{ev(t0, "claude-sonnet-4-5", "p", "s0", 1000, 100, 0)}}, nil), "ingest-last-month")

	var cls struct {
		Close struct {
			Period string `json:"period"`
			Hash   string `json:"hash"`
		} `json:"close"`
	}
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/closes", admin,
		map[string]any{"period": prev, "note": "test close"}, &cls), "close")
	if cls.Close.Hash == "" || cls.Close.Period != prev {
		t.Fatalf("关账响应异常: %+v", cls.Close)
	}
	// 当月不能再关。
	nowPeriod := time.Now().Format("2006-01")
	mustCode(t, 400, do(t, "POST", ts.URL+"/api/v1/closes", admin,
		map[string]any{"period": nowPeriod}, nil), "close current month")

	var detail struct {
		HashVerified bool    `json:"hashVerified"`
		DriftUSD     float64 `json:"driftUsd"`
	}
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/closes/"+prev, admin, nil, &detail), "close detail")
	if !detail.HashVerified {
		t.Fatal("关账哈希核对失败")
	}
	// 账单 + 对账。
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/invoices", admin,
		map[string]any{"period": prev, "provider": "anthropic", "amount": 100, "status": "paid"}, nil), "invoice")
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/reconcile?period="+prev, admin, nil, nil), "reconcile")
}

// TestAlertBudgetRule：花费越过预算预警线后，评估产生告警事件且去重。
func TestAlertBudgetRule(t *testing.T) {
	s, ts, admin := newTestServer(t)
	mid := adminMemberID(t, ts, admin)
	devTok := enrollDevice(t, ts, admin, mid, "dev-1")
	// 100 美元预算，预警 50%；价目覆盖成确定值后注入 >50 美元的事件。
	mustCode(t, 200, do(t, "PUT", ts.URL+"/api/v1/pricing", admin,
		map[string]any{"model": "alert-model", "price": map[string]any{"input": 10, "output": 30}}, nil), "pricing")
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/budgets", admin,
		map[string]any{"name": "月度", "scope": "team", "period": "month", "limit": 100, "warn": 50}, nil), "budget")
	now := time.Now()
	events := []model.Event{}
	for i := 0; i < 70; i++ { // 0.1M in + 0.01M out ≈ $1.3/条 × 70 ≈ $91，越过默认 80% 告警线
		events = append(events, ev(now.Add(-time.Duration(i)*time.Minute), "alert-model", "p", fmt.Sprintf("s%d", i), 100000, 10000, 0))
	}
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/ingest", devTok,
		map[string]any{"deviceId": "dev-1", "events": events}, nil), "ingest bulk")
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/alerts/evaluate", admin, nil, nil), "evaluate")
	var evr struct {
		Events []map[string]any `json:"events"`
	}
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/alerts/events", admin, nil, &evr), "alert events")
	if len(evr.Events) == 0 {
		var stats []BudgetStatus
		v := s.teamView(s.load().cfg.Teams[0].ID, time.Time{}, time.Time{})
		stats = s.budgetStatus(s.load().cfg.Teams[0].ID, v.ev, now)
		t.Fatalf("应产生告警；预算状态: %+v", stats)
	}
}

// TestPricingOverrideReprice：覆盖价目 → 新事件用新价 → 存量重算。
func TestPricingOverrideReprice(t *testing.T) {
	s, ts, admin := newTestServer(t)
	mid := adminMemberID(t, ts, admin)
	devTok := enrollDevice(t, ts, admin, mid, "dev-1")
	now := time.Now()
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/ingest", devTok,
		map[string]any{"deviceId": "dev-1", "events": []model.Event{ev(now.Add(-time.Hour), "custom-model-x", "p", "s", 1000000, 1000000, 0)}}, nil), "ingest unpriced")

	// 未收录模型 → unpriced。
	v := s.teamView(s.load().cfg.Teams[0].ID, time.Time{}, time.Time{})
	if len(v.ev) != 1 || v.ev[0].Priced {
		t.Fatalf("未收录模型应 unpriced: %+v", v.ev)
	}

	// 覆盖价目：input 3/M、output 15/M → 事件应重算为 18 美元。
	mustCode(t, 200, do(t, "PUT", ts.URL+"/api/v1/pricing", admin,
		map[string]any{"model": "custom-model-x", "price": map[string]any{"input": 3, "output": 15}}, nil), "pricing put")
	v = s.teamView(s.load().cfg.Teams[0].ID, time.Time{}, time.Time{})
	if len(v.ev) != 1 || !v.ev[0].Priced {
		t.Fatalf("覆盖后应已计价: %+v", v.ev)
	}
	if got := v.ev[0].CostUSD; got < 17.9 || got > 18.1 {
		t.Fatalf("重算成本应≈18，得到 %v", got)
	}
	// 覆盖要落盘：重启后价目覆盖仍在，后续事件按覆盖价计。
	s2, err := New(Options{DataDir: s.opts.DataDir, NoBackground: true, Quiet: true})
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if len(s2.load().pricing.Overrides) == 0 {
		t.Fatal("价目覆盖未落盘")
	}
}

// TestAlertRuleLifecycle：新建规则默认启用；DELETE 能下线规则；非 admin 不能删。
func TestAlertRuleLifecycle(t *testing.T) {
	_, ts, admin := newTestServer(t)
	alice := map[string]any{"email": "alice@example.com", "name": "Alice", "role": "member"}
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/users", admin, alice, nil), "create alice")
	aliceID := findUserID(t, ts, admin, "alice@example.com")
	aliceTok := enrollDevice(t, ts, admin, aliceID, "dev-b")

	var created struct {
		Rule map[string]any `json:"rule"`
	}
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/alerts/rules", admin,
		map[string]any{"name": "单日花费上限", "scope": "team", "metric": "daily_cost", "op": "gte", "value": 100}, &created), "create rule")
	id, _ := created.Rule["id"].(string)
	if id == "" {
		t.Fatal("创建规则应返回 id")
	}
	if en, _ := created.Rule["enabled"].(bool); !en {
		t.Fatal("新建规则应默认启用（JSON 零值陷阱）")
	}

	// member 无 admin 权限，删除应 403。
	mustCode(t, 403, do(t, "DELETE", ts.URL+"/api/v1/alerts/rules?id="+id, aliceTok, nil, nil), "member delete")
	// admin 删除成功，再查列表应消失。
	mustCode(t, 200, do(t, "DELETE", ts.URL+"/api/v1/alerts/rules?id="+id, admin, nil, nil), "admin delete")
	mustCode(t, 404, do(t, "DELETE", ts.URL+"/api/v1/alerts/rules?id="+id, admin, nil, nil), "double delete")
	var list struct {
		Rules []map[string]any `json:"rules"`
	}
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/alerts/rules", admin, nil, &list), "list rules")
	for _, r := range list.Rules {
		if r["id"] == id {
			t.Fatal("删除后规则仍在列表里")
		}
	}
}

// TestFindingsRecommendationsBundle：成员上报脱敏摘要 → 服务端聚合（命中人数/合计金额）
// → bundle 的 recommendations 即时可见（内存态与 docs 一致，不需要重启）。
func TestFindingsRecommendationsBundle(t *testing.T) {
	_, ts, admin := newTestServer(t)
	mid := adminMemberID(t, ts, admin)
	devTok := enrollDevice(t, ts, admin, mid, "dev-1")
	findings := []map[string]any{
		{"id": "low-worth-sessions", "title": "低价值会话", "class": "nudge", "impact": "high", "basis": "measured", "saveUsd": 12.5, "saveTokens": 1000},
		{"id": "unused-skills", "title": "未使用 skills", "class": "fix", "impact": "low", "basis": "estimated", "saveUsd": 0.5},
	}
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/findings", devTok, map[string]any{"findings": findings}, nil), "upload findings")

	// 不重启，bundle 立即可见（内存态同步维护）。
	var bundle struct {
		Recommendations []map[string]any `json:"recommendations"`
	}
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/bundle", devTok, nil, &bundle), "bundle")
	if len(bundle.Recommendations) != 2 {
		t.Fatalf("bundle 应即时带 2 条建议，得到 %d", len(bundle.Recommendations))
	}

	var recs struct {
		Recommendations []map[string]any `json:"recommendations"`
	}
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/recommendations", devTok, nil, &recs), "list recs")
	var recID string
	for _, r := range recs.Recommendations {
		if r["findingId"] == "low-worth-sessions" {
			if r["saveUsd"].(float64) != 12.5 {
				t.Fatalf("聚合金额错误: %v", r["saveUsd"])
			}
			recID, _ = r["id"].(string)
		}
	}
	if recID == "" {
		t.Fatal("未找到 low-worth-sessions 建议")
	}
	// admin 置为 dismissed → bundle 不再下发（默认只发 open）。
	mustCode(t, 200, do(t, "POST", ts.URL+"/api/v1/recommendations/"+recID, admin, map[string]any{"status": "dismissed"}, nil), "dismiss")
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/bundle", devTok, nil, &bundle), "bundle2")
	if len(bundle.Recommendations) != 1 {
		for _, r := range bundle.Recommendations {
			t.Logf("still in bundle: id=%v status=%v prev=%v", r["id"], r["status"], r["prevalence"])
		}
		t.Fatalf("dismiss 后 bundle 应只剩 1 条，得到 %d", len(bundle.Recommendations))
	}
}

// TestQueryLatency100k 是 P1-5 的规模化验收：10 万事件（SQLite 后端，30 天窗口、
// 8 成员 6 项目 3 模型的真实分布）下，summary / usage 聚合查询的延迟量级。
// 事件直接灌库（不走 HTTP ingest，排除传输干扰），HTTP 层只测查询。
// 两阶段起服务：先空库拿真实 teamID，灌库后重启（快照装载）再测。
func TestQueryLatency100k(t *testing.T) {
	if testing.Short() {
		t.Skip("short 模式跳过压测")
	}
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "events.db")
	opts := Options{DataDir: dir, DB: "sqlite:" + dbPath, Token: "t",
		Team: "Load Team", Seats: 10, NoBackground: true, Quiet: true}

	// 阶段 1：空库起服务，取真实 teamID（事件必须带它，否则被团队视图过滤）。
	s0, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	ts0 := httptest.NewServer(s0.routes())
	var teamResp struct {
		Team struct {
			ID string `json:"id"`
		} `json:"team"`
	}
	mustCode(t, 200, do(t, "GET", ts0.URL+"/api/v1/teams", "t", nil, &teamResp), "teams")
	teamID := teamResp.Team.ID
	if teamID == "" {
		t.Fatal("无团队")
	}
	ts0.Close()
	s0.Close()

	// 阶段 2：直灌 10 万事件（真实 teamID）。
	sq, err := sqlitebackend.NewSQLite(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	base := time.Now().AddDate(0, 0, -30)
	members := []string{"u1", "u2", "u3", "u4", "u5", "u6", "u7", "u8"}
	projects := []string{"api", "web", "infra", "docs", "mobile", "batch"}
	models := []string{"claude-sonnet-4-5", "claude-haiku-4-5", "claude-opus-4-5"}
	batch := make([]model.Event, 0, 5000)
	for i := 0; i < 100000; i++ {
		batch = append(batch, model.Event{
			ID: fmt.Sprintf("ev%d", i),
			Time: base.Add(time.Duration(i%30) * 24 * time.Hour).
				Add(time.Duration(i%1440) * time.Minute),
			Tool: "claude", Provider: "anthropic",
			Model: models[i%len(models)], Project: projects[i%len(projects)],
			SessionID: fmt.Sprintf("s%d", i/40), Input: 3000, Output: 400, CacheRead: 2000,
			CostUSD: 0.02, Priced: true, CostBasis: "calculated",
			DeviceID: "d1", TeamID: teamID, MemberID: members[i%len(members)], PriceVersion: 3,
		})
		if len(batch) == 5000 {
			if _, err := sq.Append(batch); err != nil {
				t.Fatal(err)
			}
			batch = batch[:0]
		}
	}
	if len(batch) > 0 {
		if _, err := sq.Append(batch); err != nil {
			t.Fatal(err)
		}
	}
	sq.Close()

	// 阶段 3：重开服务（快照装载 10 万条），只测查询延迟。
	s, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ts := httptest.NewServer(s.routes())
	defer ts.Close()

	admin := "t"
	// 预热一次（首查含统计缓存填充），之后连续测查询延迟。
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/summary?days=30", admin, nil, nil), "warmup")
	timeit := func(name, url string, runs int) {
		var total time.Duration
		var max time.Duration
		for i := 0; i < runs; i++ {
			st := time.Now()
			mustCode(t, 200, do(t, "GET", url, admin, nil, nil), name)
			d := time.Since(st)
			total += d
			if d > max {
				max = d
			}
		}
		t.Logf("%s ×%d（10 万事件）: 平均 %v，最大 %v", name, runs, total/time.Duration(runs), max)
		if max > 2*time.Second {
			t.Fatalf("%s 最大延迟 %v 超过 2s 红线", name, max)
		}
	}
	timeit("summary", ts.URL+"/api/v1/summary?days=30", 10)
	timeit("usage(member)", ts.URL+"/api/v1/usage?by=member&days=30", 10)
	timeit("usage(day)", ts.URL+"/api/v1/usage?by=day&days=30", 10)

	// 覆盖价目 → repriceAll 对 10 万事件全量重算，计时 + 结果 sanity。
	st := time.Now()
	mustCode(t, 200, do(t, "PUT", ts.URL+"/api/v1/pricing", admin,
		map[string]any{"model": models[0], "price": map[string]any{"input": 3, "output": 15}}, nil), "pricing put")
	t.Logf("repriceAll（10 万事件）+ 落盘: %v", time.Since(st))
	var sum map[string]any
	mustCode(t, 200, do(t, "GET", ts.URL+"/api/v1/summary?days=30", admin, nil, &sum), "post-reprice summary")
	// 三个模型都在价目快照内（sonnet 被覆盖重算，haiku/opus 按快照价重算）。
	// 期望 ≈ 33333×(0.0156+0.0052+0.026) ≈ $1560（区间放宽到 ±10%）。
	if got := sum["summary"].(map[string]any)["costUsd"].(float64); got < 1400 || got > 1700 {
		t.Fatalf("重算后总额异常: %v（期望 ≈$1560）", got)
	}
}
