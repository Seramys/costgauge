package sqlitebackend

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/store"
)

// parityEvents 构造一批带长尾字段的事件（P0-2 存储保真的验收样本）：
// 聚合源 AggregateOnly、订阅平价 ListCostUSD、网关 Requests、身份 Identity、
// 保留标记 Retained、路由 Route、服务端归因列 TeamID/MemberID/PriceVersion。
func parityEvents(n int) []model.Event {
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	events := make([]model.Event, 0, n)
	for i := 0; i < n; i++ {
		events = append(events, model.Event{
			ID: fmt.Sprintf("ev%d", i), Time: base.Add(time.Duration(i) * time.Minute),
			Tool: "claude", Provider: "anthropic", Model: "claude-sonnet-4-5",
			Project: "p", SessionID: "s", Input: 1000, Output: 100, CacheRead: 500, CacheWrite: 10,
			CostUSD: 0.01 * float64(i+1), ListCostUSD: 0.02 * float64(i+1),
			Requests: i%5 + 1, AggregateOnly: i%3 == 0, Retained: i%7 == 0,
			Identity: "id-hash-" + fmt.Sprint(i%4), Route: "orcarouter",
			TeamID: "t1", MemberID: "u1", DeviceID: "d1", PriceVersion: 7,
			CostBasis: "calculated", ClientCostUSD: 0.005 * float64(i+1),
		})
	}
	return events
}

// TestParityWithJSONL 是 P0-2 的存储保真验收：同一批事件（含 20 条重复）写
// JSONL 与 SQLite，读回的条数、逐字段内容、金额总额必须完全一致。
// Postgres 与 SQLite 共用「热列 + 原文 doc」设计；Postgres 的运行时验收需要
// Docker（本环境无法运行），SQLite 版在本测试中真实执行。
func TestParityWithJSONL(t *testing.T) {
	events := parityEvents(100)
	events = append(events, events[:20]...) // 20 条重复，验证去重口径一致

	js := store.New(t.TempDir())
	nj, err := js.Append(events)
	if err != nil {
		t.Fatal(err)
	}
	sq, err := NewSQLite(filepath.Join(t.TempDir(), "events.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer sq.Close()
	ns, err := sq.Append(events)
	if err != nil {
		t.Fatal(err)
	}
	if nj != 100 || ns != 100 {
		t.Fatalf("去重后新增数应各为 100：jsonl=%d sqlite=%d", nj, ns)
	}

	aj, err := js.All()
	if err != nil {
		t.Fatal(err)
	}
	as, err := sq.All()
	if err != nil {
		t.Fatal(err)
	}
	if len(aj) != len(as) {
		t.Fatalf("条数不一致: jsonl=%d sqlite=%d", len(aj), len(as))
	}
	var sumJ, sumS, listJ float64
	for i := range aj {
		bj, _ := json.Marshal(aj[i])
		bs, _ := json.Marshal(as[i])
		if string(bj) != string(bs) {
			t.Fatalf("第 %d 条字段不一致:\njsonl:  %s\nsqlite: %s", i, bj, bs)
		}
		if !aj[i].AggregateOnly { // 与总额口径一致：聚合源不计入
			sumJ += aj[i].CostUSD
			sumS += as[i].CostUSD
		}
		listJ += aj[i].ListCostUSD
	}
	if sumJ != sumS {
		t.Fatalf("总额不一致: %v vs %v", sumJ, sumS)
	}
	if sumJ <= 0 {
		t.Fatal("样本总额为 0，测试无意义")
	}

	// 时间范围查询一致（SQLite 走热列索引，JSONL 全量过滤——结果必须相同）。
	base := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	rj, _ := js.Range(base.Add(10*time.Minute), base.Add(20*time.Minute))
	rs, _ := sq.Range(base.Add(10*time.Minute), base.Add(20*time.Minute))
	if len(rj) == 0 || len(rj) != len(rs) {
		t.Fatalf("Range 条数不一致: jsonl=%d sqlite=%d", len(rj), len(rs))
	}

	// 再跑一遍 Append：幂等（全重复）。
	nj2, _ := js.Append(events[:50])
	ns2, _ := sq.Append(events[:50])
	if nj2 != 0 || ns2 != 0 {
		t.Fatalf("重复 Append 应全部去重: jsonl=%d sqlite=%d", nj2, ns2)
	}
}
