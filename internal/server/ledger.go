package server

import (
	"math"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/reprice"
	"github.com/meter-dev/meter/internal/store"
)

// ledger 是事件账本的内存快照：启动时全量加载，入库时增量追加，查询不再扫文件。
//
// 事件数超过上限后只留最新的 max 条（按事件时间），更早的「冷数据」留在存储层，
// 查询范围碰到冷数据时用 Range 补齐。快照里的切片只追加、不改写已有元素，
// 所以读方拿到切片头之后可以不加锁地遍历。
//
// 每条事件连同字符串大约 1KB，默认上限 15 万条约合 150MB 常驻；再大的团队
// 应该用 SQLite / Postgres，冷数据走索引查询。
type ledger struct {
	mu       sync.RWMutex
	events   []*model.Event
	seen     map[string]bool
	coldFrom time.Time // 非零 = 快照只覆盖这之后的事件
	max      int
}

func newLedger(events []*model.Event, max int) *ledger {
	l := &ledger{events: events, seen: make(map[string]bool, len(events)+1024), max: max}
	for _, e := range events {
		l.seen[e.Key()] = true
	}
	l.coldFrom = l.coldFromOf(events)
	return l
}

func (l *ledger) coldFromOf(events []*model.Event) time.Time {
	if len(events) == 0 {
		return time.Time{}
	}
	return events[0].Time
}

// snapshot 返回快照与冷数据起点。返回的切片只能读。
func (l *ledger) snapshot() ([]*model.Event, time.Time) {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.events, l.coldFrom
}

func (l *ledger) has(key string) bool {
	l.mu.RLock()
	defer l.mu.RUnlock()
	return l.seen[key]
}

// add 把确认落库的新事件追加进快照。调用方（ingest）已保证这些 key 不在快照里。
func (l *ledger) add(fresh []*model.Event) {
	if len(fresh) == 0 {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, fresh...)
	for _, e := range fresh {
		l.seen[e.Key()] = true
	}
	if len(l.events) > l.max+l.max/10 {
		l.compactLocked()
	}
}

// compactLocked 淘汰最旧的事件，把快照压回上限。
func (l *ledger) compactLocked() {
	sort.Slice(l.events, func(i, j int) bool { return l.events[i].Time.Before(l.events[j].Time) })
	if len(l.events) <= l.max {
		l.coldFrom = l.coldFromOf(l.events)
		return
	}
	kept := make([]*model.Event, l.max)
	copy(kept, l.events[len(l.events)-l.max:])
	l.events = kept
	l.seen = make(map[string]bool, l.max+l.max/8)
	for _, e := range kept {
		l.seen[e.Key()] = true
	}
	l.coldFrom = kept[0].Time
}

// apply 在快照上原地改写事件，返回改动条数。fn 必须只依赖事件本身：
// 同一个 fn 会分别作用在存储层全量和内存快照上，两边结果才一致。
func (l *ledger) apply(fn func(e *model.Event) bool) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	n := 0
	for _, e := range l.events {
		if fn(e) {
			n++
		}
	}
	return n
}

// loadLedger 启动时加载事件快照，并把 v1 没有 TeamID 的旧事件按设备表回填一次。
func (s *Server) loadLedger() error {
	all, err := s.events.All()
	if err != nil {
		return err
	}
	st := s.load()
	var backfill []model.Event
	for i := range all {
		if all[i].TeamID != "" {
			continue
		}
		if d, ok := st.devices[all[i].DeviceID]; ok && d.TeamID != "" {
			all[i].TeamID = d.TeamID
			backfill = append(backfill, all[i])
		}
	}
	if len(backfill) > 0 {
		if up, ok := s.events.(store.Updater); ok {
			if err := up.Update(backfill); err != nil {
				return err
			}
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Time.Before(all[j].Time) })
	if len(all) > s.opts.SnapshotMax {
		all = all[len(all)-s.opts.SnapshotMax:]
	}
	ptrs := make([]*model.Event, len(all))
	for i := range all {
		ptrs[i] = &all[i]
	}
	s.ledger = newLedger(ptrs, s.opts.SnapshotMax)
	return nil
}

// rewrite 全量改写账本（归因回填、按新价目表重算）：存储层与内存快照一起改。
// 与入库互斥，改写期间没有事件能插进来。
func (s *Server) rewrite(fn func(e *model.Event) bool) int {
	s.ing.Lock()
	defer s.ing.Unlock()
	n := 0
	if up, ok := s.events.(store.Updater); ok {
		all, err := s.events.All()
		if err == nil {
			var changed []model.Event
			for i := range all {
				if fn(&all[i]) {
					changed = append(changed, all[i])
				}
			}
			if len(changed) > 0 && up.Update(changed) == nil {
				n += len(changed)
			}
		}
	}
	n += s.ledger.apply(fn)
	return n
}

// closedRanges 返回团队已关账的账期区间。冻结期间的事件不参与重算。
func (s *Server) closedRanges(teamID string) []closedRange {
	closes, err := store.LoadDocs[Close](s.docs, docClose)
	if err != nil {
		return nil
	}
	out := []closedRange{}
	for _, c := range closes {
		if c.TeamID != teamID {
			continue
		}
		from, ok := parseMonth(c.Period, s.loc)
		if !ok {
			continue
		}
		out = append(out, closedRange{from: from, to: from.AddDate(0, 1, 0)})
	}
	return out
}

type closedRange struct{ from, to time.Time }

func (cr closedRange) holds(t time.Time) bool { return !t.Before(cr.from) && t.Before(cr.to) }

// repriceAll 用当前价目表重算团队账本：工具自己记录的成本、订阅已覆盖的、
// 积分口径的、已关账的都不动。返回改动条数。
func (s *Server) repriceAll(teamID string) int {
	closed := s.closedRanges(teamID)
	ver := pricing.Version()
	changed := s.rewrite(func(e *model.Event) bool {
		if e.TeamID != teamID || e.CostModel != "" || e.CostBasis == "recorded" || e.CostBasis == "included" {
			return false
		}
		for _, cr := range closed {
			if cr.holds(e.Time) {
				return false
			}
		}
		before := e.CostUSD
		reprice.One(e)
		e.PriceVersion = ver
		return math.Abs(before-e.CostUSD) > 1e-9 || e.PriceVersion != ver
	})
	return changed
}

func (s *Server) handleReprice(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodPost {
		fail(w, 405, "method not allowed")
		return
	}
	n := s.repriceAll(p.TeamID)
	s.audit(r, p, "reprice", p.TeamID, itoa(n))
	writeJSON(w, map[string]any{"ok": true, "changed": n, "priceVersion": pricing.Version()})
}

// ---------------- 读模型 ----------------

// teamView 是一个团队在一段时间内的账本切面：
//
//	ev  计入合计的事件；
//	gw  网关聚合行（默认不计入，按设备的 gateway-totals 设置另算）。
type teamView struct {
	st *state
	ev []*model.Event
	gw []*model.Event
}

// teamView 取团队的账本切片。from / to 为零值表示该侧不设界。
// 旧于该团队套餐保留期的事件不计入。
func (s *Server) teamView(teamID string, from, to time.Time) *teamView {
	st := s.load()
	all, cold := s.ledger.snapshot()
	if !from.IsZero() && !cold.IsZero() && from.Before(cold) {
		if extra, err := s.events.Range(from, cold); err == nil && len(extra) > 0 {
			merged := make([]*model.Event, 0, len(extra)+len(all))
			for i := range extra {
				merged = append(merged, &extra[i])
			}
			merged = append(merged, all...)
			all = merged
		}
	}
	v := &teamView{st: st}
	if t := st.team(teamID); t != nil {
		if days := retentionFor(t.Plan); days > 0 {
			cut := s.now().AddDate(0, 0, -days)
			if from.IsZero() || from.Before(cut) {
				from = cut
			}
		}
	}
	include := map[string]bool{}
	for id, d := range st.devices {
		if strings.EqualFold(d.GatewayTotals, "include") {
			include[id] = true
		}
	}
	for _, e := range all {
		if e.TeamID != teamID {
			continue
		}
		if !from.IsZero() && e.Time.Before(from) {
			continue
		}
		if !to.IsZero() && e.Time.After(to) {
			continue
		}
		if e.AggregateOnly && !include[e.DeviceID] {
			v.gw = append(v.gw, e)
			continue
		}
		v.ev = append(v.ev, e)
	}
	return v
}

// viewFor 按调用身份裁剪可见范围：只能看自己的人，拿到的是只含自己的切面。
func (s *Server) viewFor(p Principal, from, to time.Time) *teamView {
	v := s.teamView(p.TeamID, from, to)
	if p.teamWide() {
		return v
	}
	out := &teamView{st: v.st, gw: v.gw}
	for _, e := range v.ev {
		if e.MemberID == p.MemberID {
			out.ev = append(out.ev, e)
		}
	}
	return out
}

// each 遍历计入合计的事件。
func (v *teamView) each(fn func(e *model.Event)) {
	for _, e := range v.ev {
		fn(e)
	}
}

func (v *teamView) summary() analytics.Summary { return analytics.SummarizeAt(len(v.ev), v.at) }

func (v *teamView) at(i int) *model.Event { return v.ev[i] }

func (v *teamView) rows(key func(*model.Event) string) []model.Row {
	return model.GroupByAt(len(v.ev), v.at, key)
}

// pruneRetention 按全部团队里最长的套餐保留期清理事件。单个团队的可见范围
// 另由 teamView 按自己的套餐裁剪，所以磁盘上多留的数据不会被低套餐团队看到。
func (s *Server) pruneRetention() {
	days := 0
	for _, t := range s.load().cfg.Teams {
		if d := retentionFor(t.Plan); d > days {
			days = d
		}
	}
	if days <= 0 {
		return
	}
	s.ing.Lock()
	defer s.ing.Unlock()
	n, err := s.events.Prune(days)
	if err != nil || n == 0 {
		return
	}
	_ = s.loadLedger()
}
