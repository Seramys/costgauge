package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/cli"
	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/provider"
	"github.com/meter-dev/meter/internal/store"
)

// App 暴露给前端的桥接对象。只读聚合结果，不暴露原始对话内容。
type App struct {
	ctx context.Context

	// 两级缓存：
	//  1. loadCache —— events.jsonl 的 mtime+size 与价目表版本没变时，
	//     复用上一次读盘+重算的事件切片；
	//  2. snapCache —— 同一 period 的输入（事件文件、config.json、价目表）
	//     都没变时，整份 Snapshot 直接复用。10 万事件下把每次刷新的
	//     0.5~0.8s 全量重读 + 0.3s 聚合降到毫秒级。
	mu    sync.Mutex
	cache *loadCache

	smu    sync.Mutex
	scache *snapCache

	tmu    sync.Mutex
	tcache *teamCache
}

type loadCache struct {
	mtime      time.Time
	size       int64
	pricingVer int
	ev         []model.Event
}

type snapCache struct {
	key    string
	period string
	snap   *Snapshot
}

func NewApp() *App { return &App{} }

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	currentApp = a
	loadDesktopSettings()
	pricing.Init(config.Dir())
	if !backendMode { // 作为 Electron 后端运行时，窗口/托盘由外壳提供，后端不再自建
		showMainWindowWhenReady()
		startTray(a)
	}
	startAutoScan()
}

func (a *App) Version() string { return cli.Version }

// 窗口控制：无边框窗口没有系统标题栏，最小化/最大化/关闭由前端标题栏按钮调用。
// WinMinimise / WinMaximise 走 ShowWindowAsync（见 winafx.go）而不是 wails runtime：
// wails 在 WebView2 回调线程上直接调 ShowWindow，本机会被静默拒绝。
func (a *App) WinMinimise() { winShow(6) } // SW_MINIMIZE

func (a *App) WinMaximise() { // 最大化 / 还原切换
	h := winHWND()
	if h == 0 {
		return
	}
	z, _, _ := procIsZoomed.Call(h)
	if z != 0 {
		winShow(9) // SW_RESTORE
	} else {
		winShow(3) // SW_MAXIMIZE
	}
}

func (a *App) WinClose() { wailsruntime.Quit(a.ctx) }

// load 读配置与事件。事件部分带缓存：只有文件变化（扫描/同步追加）或
// 价目表更新时才重读重算，否则复用。配置很小，每次都读（预算可能刚改过）。
func (a *App) load() (*config.Config, []model.Event, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, err
	}
	st := store.New(config.Dir())

	var mtime time.Time
	var size int64
	if fi, err := os.Stat(st.EventsPath()); err == nil {
		mtime, size = fi.ModTime(), fi.Size()
	}
	pv := pricing.Version()

	a.mu.Lock()
	defer a.mu.Unlock()
	if c := a.cache; c != nil && len(c.ev) > 0 &&
		c.pricingVer == pv && c.size == size && c.mtime.Equal(mtime) {
		return cfg, c.ev, nil
	}

	ev, err := st.All()
	if err != nil {
		return cfg, nil, err
	}
	if len(ev) == 0 {
		_, _, _ = cli.ScanAll(true)
		ev, _ = st.All()
	}
	cli.Reprice(ev)
	a.cache = &loadCache{mtime: mtime, size: size, pricingVer: pv, ev: ev}
	return cfg, ev, nil
}

type DayPoint struct {
	Date  string  `json:"date"`
	Cost  float64 `json:"cost"`
	Calls int     `json:"calls"`
}

type GroupRow struct {
	Name        string  `json:"name"`
	Cost        float64 `json:"cost"`
	Calls       int     `json:"calls"`
	Sessions    int     `json:"sessions"`
	Input       int64   `json:"inputTokens"`
	Output      int64   `json:"outputTokens"`
	CacheRead   int64   `json:"cacheReadTokens"`
	Share       float64 `json:"share"`
	OneShot     float64 `json:"oneShot"`
	InputPrice  float64 `json:"inputPrice"`
	OutputPrice float64 `json:"outputPrice"`
}

type FindingRow struct {
	ID      string  `json:"id"`
	Level   string  `json:"level"`
	Title   string  `json:"title"`
	Desc    string  `json:"desc"`
	SaveUSD float64 `json:"saveUsd"`
	Command string  `json:"command"`
}

type BudgetRow struct {
	Name    string  `json:"name"`
	Scope   string  `json:"scope"`
	Target  string  `json:"target"`
	Period  string  `json:"period"`
	Limit   float64 `json:"limit"`
	Spent   float64 `json:"spent"`
	Percent float64 `json:"percent"`
	Warn    bool    `json:"warn"`
	Over    bool    `json:"over"`
}

type RangeInfo struct {
	Label    string  `json:"label"`
	From     string  `json:"from"`
	To       string  `json:"to"`
	Budget   float64 `json:"budget"`
	Calls    int     `json:"calls"`
	Sessions int     `json:"sessions"`
	Cache    float64 `json:"cache"`
	Avg      float64 `json:"avg"`
}

type Snapshot struct {
	Period      string            `json:"period"`
	Label       string            `json:"label"`
	Summary     analytics.Summary `json:"summary"`
	Previous    analytics.Summary `json:"previous"`
	Days        []DayPoint        `json:"days"`
	Forecast    float64           `json:"forecast"`
	Sessions    []model.Session   `json:"sessions"`
	Models      []GroupRow        `json:"models"`
	Projects    []GroupRow        `json:"projects"`
	Tools       []GroupRow        `json:"tools"`
	Categories  []GroupRow        `json:"categories"`
	Findings    []FindingRow      `json:"findings"`
	Budgets     []BudgetRow       `json:"budgets"`
	OneShot     float64           `json:"oneShot"`
	Range       RangeInfo         `json:"range"`
	Config      config.Config     `json:"config"`
	Events      int               `json:"events"`
	GeneratedAt time.Time         `json:"generatedAt"`
}

func (a *App) Snapshot(period string) (Snapshot, error) {
	cfg, all, err := a.load()
	if err != nil {
		return Snapshot{}, err
	}

	// 整份快照的缓存键：事件文件、配置文件、价目表版本任一变化即失效。
	var cfgMtime time.Time
	if fi, err := os.Stat(filepath.Join(config.Dir(), "config.json")); err == nil {
		cfgMtime = fi.ModTime()
	}
	key := a.cacheKey(cfgMtime)
	a.smu.Lock()
	if a.scache != nil && key != "" && a.scache.key == key && a.scache.period == period {
		snap := *a.scache.snap
		a.smu.Unlock()
		return snap, nil
	}
	a.smu.Unlock()

	now := time.Now()
	from, to, label := analytics.RangeFor(period, now)
	ev := FilterEvents(all, from, to)

	span := to.Sub(from)
	if span <= 0 {
		span = 24 * time.Hour
	}
	prevEv := FilterEvents(all, from.Add(-span), from.Add(-time.Nanosecond))

	days := []DayPoint{}
	for _, d := range analytics.ByDay(ev, from, to) {
		days = append(days, DayPoint{Date: d.Date.Format("01/02"), Cost: d.Cost, Calls: d.Calls})
	}

	sessions := model.Aggregate(ev)
	sort.Slice(sessions, func(i, j int) bool { return sessions[i].CostUSD > sessions[j].CostUSD })
	if len(sessions) > 300 {
		sessions = sessions[:300]
	}

	// 一次性算出全部维度（模型/项目/工具/类别/整体）的 one-shot，
	// 事件只按会话分组排序一遍，不再每个维度重扫全表。
	overallShots, modelShots, projectShots, toolShots, categoryShots := oneShotAll(ev)

	models := groupRows(ev, func(e model.Event) string { return e.Model }, modelShots)
	for i := range models {
		if p, ok := pricing.Lookup(models[i].Name); ok {
			models[i].InputPrice = p.Input
			models[i].OutputPrice = p.Output
		}
	}

	findings := []FindingRow{}
	for _, f := range analytics.Findings(ev) {
		findings = append(findings, FindingRow{
			ID: f.ID, Level: f.Level, Title: f.Title, Desc: f.Desc, SaveUSD: f.SaveUSD, Command: f.Command,
		})
	}

	budgets := []BudgetRow{}
	for _, b := range analytics.Budgets(cfg, ev, now) {
		budgets = append(budgets, BudgetRow{
			Name: b.Budget.Name, Scope: b.Budget.Scope, Target: b.Budget.Target, Period: b.Period,
			Limit: b.Budget.Limit, Spent: b.Spent, Percent: b.Percent, Warn: b.Warn, Over: b.Over,
		})
	}

	sum := analytics.Summarize(ev)
	limit := 0.0
	if b := cfg.BudgetFor(""); b != nil {
		limit = b.Limit
	}

	snap := Snapshot{
		Period:     period,
		Label:      label,
		Summary:    sum,
		Previous:   analytics.Summarize(prevEv),
		Days:       days,
		Forecast:   analytics.ForecastMonth(all, now),
		Sessions:   sessions,
		Models:     models,
		Projects:   groupRows(ev, func(e model.Event) string { return e.Project }, projectShots),
		Tools:      groupRows(ev, func(e model.Event) string { return e.Tool }, toolShots),
		Categories: groupRows(ev, func(e model.Event) string { return e.Category }, categoryShots),
		Findings:   findings,
		Budgets:    budgets,
		OneShot:    overallOneShot(overallShots),
		Range: RangeInfo{
			Label: label, From: from.Format("2006-01-02"), To: to.Format("2006-01-02"),
			Budget: limit, Calls: sum.Calls, Sessions: sum.Sessions, Cache: sum.CacheHit, Avg: sum.AvgPerDay,
		},
		Config:      *cfg,
		Events:      len(ev),
		GeneratedAt: now,
	}
	a.smu.Lock()
	a.scache = &snapCache{key: key, period: period, snap: &snap}
	a.smu.Unlock()
	return snap, nil
}

// cacheKey 事件切片缓存对应的快照键；load 缓存为空时返回空串（不缓存）。
func (a *App) cacheKey(cfgMtime time.Time) string {
	a.mu.Lock()
	c := a.cache
	a.mu.Unlock()
	if c == nil {
		return ""
	}
	return fmt.Sprintf("%d|%d|%d|%d", c.mtime.UnixNano(), c.size, cfgMtime.UnixNano(), c.pricingVer)
}

type ToolScan struct {
	ID     string   `json:"id"`
	Name   string   `json:"name"`
	Events int      `json:"events"`
	Notes  []string `json:"notes"`
}

type ScanResult struct {
	Added int        `json:"added"`
	Tools []ToolScan `json:"tools"`
}

func (a *App) Scan() (ScanResult, error) {
	n, results, err := cli.ScanAll(true)
	if err != nil {
		return ScanResult{}, err
	}
	out := ScanResult{Added: n, Tools: []ToolScan{}}
	for _, r := range results {
		name := r.Tool
		if p := provider.ByID(r.Tool); p != nil {
			name = p.Name()
		}
		out.Tools = append(out.Tools, ToolScan{ID: r.Tool, Name: name, Events: len(r.Events), Notes: r.Notes})
	}
	return out, nil
}

func (a *App) Config() (*config.Config, error) { return config.Load() }

func (a *App) SaveConfig(c config.Config) error { return c.Save() }

type ProviderInfo struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

func (a *App) Providers() []ProviderInfo {
	out := []ProviderInfo{}
	for _, p := range provider.All() {
		out = append(out, ProviderInfo{ID: p.ID(), Name: p.Name()})
	}
	return out
}

// FilterEvents 保留 [from, to] 区间内的事件。
func FilterEvents(ev []model.Event, from, to time.Time) []model.Event {
	out := make([]model.Event, 0, len(ev))
	for _, e := range ev {
		if !from.IsZero() && e.Time.Before(from) {
			continue
		}
		if !to.IsZero() && e.Time.After(to) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func groupRows(ev []model.Event, key func(model.Event) string, shots map[string][2]int) []GroupRow {
	rows := model.GroupBy(ev, key)
	out := make([]GroupRow, 0, len(rows))
	for _, r := range rows {
		g := GroupRow{
			Name: r.Name, Cost: r.CostUSD, Calls: r.Calls, Sessions: r.Sessions,
			Input: r.Input, Output: r.Output, CacheRead: r.CacheRead, Share: r.Share,
		}
		if s, ok := shots[r.Name]; ok && s[0] > 0 {
			g.OneShot = float64(s[0]-s[1]) / float64(s[0]) * 100
		}
		out = append(out, g)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Cost > out[j].Cost })
	return out
}

// shotTracker 跟踪单个维度内「编辑 → bash → 同文件编辑」的重试信号。
type shotTracker struct {
	lastFile  string
	bashSince bool
}

func trackShot(t *shotTracker, e model.Event, out map[string][2]int) {
	g := out[""]
	if isEditEvent(e) && len(e.Files) > 0 {
		f := e.Files[0]
		if t.lastFile == f && t.bashSince {
			g[1]++
		}
		g[0]++
		t.lastFile = f
		t.bashSince = false
	}
	if len(e.Bash) > 0 {
		t.bashSince = true
	}
	out[""] = g
}

// oneShotAll 把全部维度的 one-shot 统计合并为一次遍历：
// 事件按会话分组、排序各一次，每个维度独立维护重试状态。
// 之前 groupRows 每个维度各调一次 oneShotBy，等于把全表扫 5 遍。
func oneShotAll(ev []model.Event) (overall, modelShots, project, tool, category map[string][2]int) {
	newMap := func() map[string][2]int { return map[string][2]int{"": {}} }
	overall, modelShots, project, tool, category = newMap(), newMap(), newMap(), newMap(), newMap()

	bySession := map[string][]model.Event{}
	order := []string{}
	for _, e := range ev {
		if _, ok := bySession[e.SessionID]; !ok {
			order = append(order, e.SessionID)
		}
		bySession[e.SessionID] = append(bySession[e.SessionID], e)
	}

	type dims struct {
		key  func(model.Event) string
		out  map[string][2]int
		trks map[string]*shotTracker
	}
	ds := []dims{
		{func(model.Event) string { return "" }, overall, map[string]*shotTracker{}},
		{func(e model.Event) string { return e.Model }, modelShots, map[string]*shotTracker{}},
		{func(e model.Event) string { return e.Project }, project, map[string]*shotTracker{}},
		{func(e model.Event) string { return e.Tool }, tool, map[string]*shotTracker{}},
		{func(e model.Event) string { return e.Category }, category, map[string]*shotTracker{}},
	}

	for _, sid := range order {
		list := bySession[sid]
		sort.Slice(list, func(i, j int) bool { return list[i].Time.Before(list[j].Time) })
		for _, e := range list {
			for i := range ds {
				k := ds[i].key(e)
				if k == "" && i > 0 {
					continue // 空键不计入该维度（与原口径一致）
				}
				if ds[i].trks[k] == nil {
					ds[i].trks[k] = &shotTracker{}
				}
				trackShot(ds[i].trks[k], e, ds[i].out)
			}
		}
	}
	return overall, modelShots, project, tool, category
}

func overallOneShot(overall map[string][2]int) float64 {
	total := overall[""]
	if total[0] == 0 {
		return 0
	}
	return float64(total[0]-total[1]) / float64(total[0]) * 100
}

func isEditEvent(e model.Event) bool {
	for _, t := range e.Tools {
		switch t {
		case "Edit", "Write", "MultiEdit", "NotebookEdit", "str_replace", "apply_patch":
			return true
		}
	}
	return false
}
