package main

// TeamSnapshot 桥接：把已接入团队服务端（meter link）的治理数据并行拉回来，
// 供控制台团队页（成员 / 预算 / 策略 / 审计 / 对账 / PR）使用。
//
// 设计约束：
//   - 服务端 token 只留在 Go 侧，前端拿不到；
//   - 单端点失败只影响对应卡片（显示空态），不拖垮整页；
//   - 每个请求独立超时，避免一个慢端点阻塞全部；
//   - 10s TTL 缓存，防止页面刷新风暴打爆服务端。
//
// 响应按 map[string]any 透传，不与服务端结构体强耦合：服务端加字段
// 前端可直接用，服务端字段演进不会破坏桌面端编译。

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/meter-dev/meter/internal/config"
)

type TeamSnapshot struct {
	Available     bool             `json:"available"`
	Note          string           `json:"note,omitempty"`
	ServerURL     string           `json:"serverUrl,omitempty"`
	Team          map[string]any   `json:"team,omitempty"`
	Seats         map[string]any   `json:"seats,omitempty"`
	SSO           bool             `json:"sso,omitempty"`
	Users         []map[string]any `json:"users,omitempty"`
	Budgets       []map[string]any `json:"budgets,omitempty"`
	AlertRules    []map[string]any `json:"alertRules,omitempty"`
	Alerts        []map[string]any `json:"alerts,omitempty"`
	Audit         []map[string]any `json:"audit,omitempty"`
	AuditSeq      int64            `json:"auditSeq,omitempty"`
	AuditVerified *bool            `json:"auditVerified,omitempty"`
	Policies      map[string]any   `json:"policies,omitempty"`
	Reconcile     map[string]any   `json:"reconcile,omitempty"`
	UsageRows     []map[string]any `json:"usageRows,omitempty"`
	Recs          []map[string]any `json:"recommendations,omitempty"`
	Yield         map[string]any   `json:"yield,omitempty"`
	FetchedAt     time.Time        `json:"fetchedAt"`
}

type teamCache struct {
	at     time.Time
	period string
	snap   *TeamSnapshot
}

type teamFetcher struct {
	cfg    *config.Config
	client *http.Client
}

func (f *teamFetcher) get(path string) (map[string]any, error) {
	req, err := http.NewRequest(http.MethodGet, f.cfg.ServerURL+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+f.cfg.Token)
	resp, err := f.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", path, resp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

// getList 拉一个 {key: [ ... ]} 形状的列表端点，失败返回 nil（调用方降级为空态）。
func getList(f *teamFetcher, path, key string) []map[string]any {
	m, err := f.get(path)
	if err != nil {
		return nil
	}
	arr, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]map[string]any, 0, len(arr))
	for _, it := range arr {
		if o, ok := it.(map[string]any); ok {
			out = append(out, o)
		}
	}
	return out
}

// TeamSnapshot 聚合团队治理数据。period 为空时用当前月（对账口径）。
func (a *App) TeamSnapshot(period string) TeamSnapshot {
	if period == "" {
		period = time.Now().Format("2006-01")
	}

	a.tmu.Lock()
	if c := a.tcache; c != nil && c.period == period && time.Since(c.at) < 10*time.Second {
		snap := *c.snap
		a.tmu.Unlock()
		return snap
	}
	a.tmu.Unlock()

	out := TeamSnapshot{FetchedAt: time.Now()}
	cfg, err := config.Load()
	if err != nil || !cfg.Linked() {
		out.Note = "未接入团队服务端：执行 meter link --server <地址> --token <令牌> 后，这里显示真实团队数据"
		return out
	}
	out.ServerURL = cfg.ServerURL

	f := &teamFetcher{cfg: cfg, client: &http.Client{Timeout: 4 * time.Second}}

	var wg sync.WaitGroup
	var mu sync.Mutex
	set := func(fn func()) {
		wg.Add(1)
		go func() { defer wg.Done(); fn() }()
	}
	set(func() {
		if m, err := f.get("/api/v1/teams"); err == nil {
			mu.Lock()
			out.Team, _ = m["team"].(map[string]any)
			out.Seats, _ = m["seats"].(map[string]any)
			b, _ := m["sso"].(bool)
			out.SSO = b
			mu.Unlock()
		}
	})
	set(func() {
		if l := getList(f, "/api/v1/users", "users"); l != nil {
			mu.Lock()
			out.Users = l
			mu.Unlock()
		}
	})
	set(func() {
		if l := getList(f, "/api/v1/budgets", "budgets"); l != nil {
			mu.Lock()
			out.Budgets = l
			mu.Unlock()
		}
	})
	set(func() {
		if l := getList(f, "/api/v1/alerts/rules", "rules"); l != nil {
			mu.Lock()
			out.AlertRules = l
			mu.Unlock()
		}
	})
	set(func() {
		if l := getList(f, "/api/v1/alerts/events?limit=8", "events"); l != nil {
			mu.Lock()
			out.Alerts = l
			mu.Unlock()
		}
	})
	set(func() {
		if l := getList(f, "/api/v1/audit?limit=60", "entries"); l != nil {
			mu.Lock()
			out.Audit = l
			if len(l) > 0 { // recent 按 seq 降序，首条即最大序号 = 累计条数
				if s, ok := l[0]["seq"].(float64); ok {
					out.AuditSeq = int64(s)
				}
			}
			mu.Unlock()
		}
	})
	set(func() {
		if m, err := f.get("/api/v1/audit?verify=1"); err == nil {
			mu.Lock()
			b, _ := m["verified"].(bool)
			out.AuditVerified = &b
			mu.Unlock()
		}
	})
	set(func() {
		if m, err := f.get("/api/v1/policies"); err == nil {
			mu.Lock()
			out.Policies = m
			mu.Unlock()
		}
	})
	set(func() {
		if m, err := f.get("/api/v1/reconcile?period=" + period); err == nil {
			mu.Lock()
			out.Reconcile = m
			mu.Unlock()
		}
	})
	set(func() {
		if l := getList(f, "/api/v1/usage?by=member&days=30", "rows"); l != nil {
			mu.Lock()
			out.UsageRows = l
			mu.Unlock()
		}
	})
	set(func() {
		if l := getList(f, "/api/v1/recommendations", "recommendations"); l != nil {
			mu.Lock()
			out.Recs = l
			mu.Unlock()
		}
	})
	set(func() {
		if m, err := f.get("/api/v1/yield/report?period=" + period); err == nil {
			mu.Lock()
			out.Yield = m
			mu.Unlock()
		}
	})
	wg.Wait()

	out.Available = true
	a.tmu.Lock()
	a.tcache = &teamCache{at: time.Now(), period: period, snap: &out}
	a.tmu.Unlock()
	return out
}
