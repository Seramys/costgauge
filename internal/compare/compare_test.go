package compare

import (
	"math"
	"testing"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

// 分位约定必须与 codeburn 一致：[1,2,4,8] 的中位数是 3，P90 是 6.8。
func TestPercentileLinearInterpolation(t *testing.T) {
	vals := []float64{1, 2, 4, 8}
	if got := percentile(vals, 0.5); got != 3 {
		t.Fatalf("median = %v, want 3", got)
	}
	if got := percentile(vals, 0.9); math.Abs(got-6.8) > 1e-9 {
		t.Fatalf("p90 = %v, want 6.8", got)
	}
	if got := percentile(nil, 0.5); got != 0 {
		t.Fatalf("empty percentile = %v, want 0", got)
	}
	if got := percentile([]float64{5}, 0.9); got != 5 {
		t.Fatalf("single percentile = %v, want 5", got)
	}
}

func TestMoversMarkNewAndUnused(t *testing.T) {
	a := map[string]float64{"x": 10, "gone": 5}
	b := map[string]float64{"x": 4, "fresh": 7}
	got := movers("model", a, b)
	notes := map[string]string{}
	for _, m := range got {
		notes[m.Key] = m.Note
	}
	if notes["fresh"] != "本周期新增" {
		t.Fatalf("fresh note = %q", notes["fresh"])
	}
	if notes["gone"] != "本周期未使用" {
		t.Fatalf("gone note = %q", notes["gone"])
	}
	// 绝对变动：fresh +7、x −6、gone −5，按绝对值排序 fresh 第一。
	if got[0].Key != "fresh" {
		t.Fatalf("largest mover = %q, want fresh", got[0].Key)
	}
	for _, m := range got {
		if m.Key == "x" {
			if m.Rel == nil || math.Abs(*m.Rel-(-60)) > 1e-9 {
				t.Fatalf("x rel = %v, want -60", m.Rel)
			}
		}
	}
}

func TestComparePeriodsBMinusA(t *testing.T) {
	now := time.Now()
	day := 24 * time.Hour
	evA := []model.Event{
		{Time: now.Add(-8 * day), CostUSD: 10, SessionID: "a1", Project: "p1", Model: "m1", Input: 1000, Output: 100},
		{Time: now.Add(-7 * day), CostUSD: 10, SessionID: "a2", Project: "p2", Model: "m1", Input: 1000, Output: 100},
	}
	evB := []model.Event{
		{Time: now.Add(-1 * day), CostUSD: 30, SessionID: "b1", Project: "p1", Model: "m1", Input: 3000, Output: 300},
	}
	fromA := now.Add(-14 * day)
	toA := now.Add(-8 * day)
	fromB := now.Add(-7 * day)
	toB := now.Add(-1 * day)
	rep := ComparePeriods(evA, evB, "A", "B", fromA, toA, fromB, toB)

	if rep.A.Cost != 20 || rep.B.Cost != 30 {
		t.Fatalf("costs A=%v B=%v", rep.A.Cost, rep.B.Cost)
	}
	var total Delta
	for _, d := range rep.Totals {
		if d.Metric == "总成本" {
			total = d
		}
	}
	if total.Abs != 10 {
		t.Fatalf("total delta = %v, want 10 (B-A)", total.Abs)
	}
	if total.Rel == nil || math.Abs(*total.Rel-50) > 1e-9 {
		t.Fatalf("total rel = %v, want +50%%", total.Rel)
	}
	if rep.A.Days != 7 || rep.B.Days != 7 {
		t.Fatalf("days A=%d B=%d, want 7/7", rep.A.Days, rep.B.Days)
	}
	if !rep.SameDuration {
		t.Fatal("expected same duration")
	}
	if rep.Overlap {
		t.Fatal("ranges should not overlap")
	}
}

func TestComparePeriodsUndefinedPercentIsNil(t *testing.T) {
	now := time.Now()
	rep := ComparePeriods(nil, []model.Event{{Time: now, CostUSD: 5}}, "A", "B",
		now.Add(-48*time.Hour), now.Add(-24*time.Hour), now.Add(-23*time.Hour), now)
	for _, d := range rep.Totals {
		if d.Metric == "总成本" {
			if d.Rel != nil {
				t.Fatalf("rel must be nil when A is zero, got %v", *d.Rel)
			}
			if d.Abs != 5 {
				t.Fatalf("abs = %v, want 5", d.Abs)
			}
			return
		}
	}
	t.Fatal("total cost delta missing")
}

func TestCompareFlagsOverlapAndDifferentDuration(t *testing.T) {
	now := time.Now()
	rep := ComparePeriods(nil, nil, "A", "B",
		now.Add(-10*24*time.Hour), now.Add(-4*24*time.Hour),
		now.Add(-5*24*time.Hour), now)
	if !rep.Overlap {
		t.Fatal("expected overlap flag")
	}
	if rep.SameDuration {
		t.Fatal("expected different durations")
	}
	if len(rep.Notes) < 2 {
		t.Fatalf("expected two caveat notes, got %v", rep.Notes)
	}
}

func TestEditTurnsMixedModelsExcluded(t *testing.T) {
	now := time.Now()
	// 一轮 = 从上次编辑之后到这次编辑为止的所有调用。
	// 第 1 轮只含 m1；第 2 轮同时含 m1 与 m2（跨模型，两边都不计入）；第 3 轮只含 m1。
	ev := []model.Event{
		{SessionID: "s1", Time: now, Model: "m1", Tools: []string{"Read"}, CostUSD: 1},
		{SessionID: "s1", Time: now.Add(time.Second), Model: "m1", Tools: []string{"Edit"}, Files: []string{"a.go"}, CostUSD: 2},
		{SessionID: "s1", Time: now.Add(2 * time.Second), Model: "m1", Tools: []string{"Read"}, CostUSD: 1},
		{SessionID: "s1", Time: now.Add(3 * time.Second), Model: "m2", Tools: []string{"Read"}, CostUSD: 1},
		{SessionID: "s1", Time: now.Add(4 * time.Second), Model: "m1", Tools: []string{"Edit"}, Files: []string{"b.go"}, CostUSD: 3},
		{SessionID: "s1", Time: now.Add(5 * time.Second), Model: "m1", Tools: []string{"Edit"}, Files: []string{"c.go"}, CostUSD: 4},
	}
	rep := BuildCohorts(ev, CohortOptions{ModelA: "m1", ModelB: "m2"})
	if rep.Excluded.MixedTurns != 1 {
		t.Fatalf("mixed turns = %d, want 1", rep.Excluded.MixedTurns)
	}
	if len(rep.A.Observations) != 2 {
		t.Fatalf("model A observations = %d, want 2", len(rep.A.Observations))
	}
	if len(rep.B.Observations) != 0 {
		t.Fatalf("model B observations = %d, want 0 (mixed turn excluded)", len(rep.B.Observations))
	}
}

func TestCohortOneShotAndRetry(t *testing.T) {
	now := time.Now()
	// 第一轮：改 a.go；跑命令；再改 a.go → 记为一次重试。
	ev := []model.Event{
		{SessionID: "s1", Time: now, Model: "m1", Tools: []string{"Edit"}, Files: []string{"a.go"}, CostUSD: 1},
		{SessionID: "s1", Time: now.Add(time.Second), Model: "m1", Tools: []string{"Bash"}, Bash: []string{"go test"}, CostUSD: 1},
		{SessionID: "s1", Time: now.Add(2 * time.Second), Model: "m1", Tools: []string{"Edit"}, Files: []string{"a.go"}, CostUSD: 1},
		{SessionID: "s1", Time: now.Add(3 * time.Second), Model: "m1", Tools: []string{"Edit"}, Files: []string{"b.go"}, CostUSD: 1},
	}
	rep := BuildCohorts(ev, CohortOptions{ModelA: "m1", ModelB: "m2"})
	if len(rep.A.Observations) != 3 {
		t.Fatalf("observations = %d, want 3", len(rep.A.Observations))
	}
	if rep.A.RetriesPerEdit <= 0 {
		t.Fatalf("expected a retry, got %v", rep.A.RetriesPerEdit)
	}
	if rep.A.OneShotRate >= 100 {
		t.Fatalf("one-shot rate should be < 100, got %v", rep.A.OneShotRate)
	}
}

func TestCohortVolumeBandExcludesAndCounts(t *testing.T) {
	now := time.Now()
	ev := []model.Event{
		{SessionID: "s1", Time: now, Model: "m1", Tools: []string{"Edit"}, Files: []string{"a.go"}, Output: 10, CostUSD: 1},
		{SessionID: "s1", Time: now.Add(time.Second), Model: "m1", Tools: []string{"Edit"}, Files: []string{"b.go"}, Output: 1000, CostUSD: 1},
	}
	rep := BuildCohorts(ev, CohortOptions{ModelA: "m1", ModelB: "m2", HasBand: true, BandMetric: "output", BandMin: 100, BandMax: 5000})
	if len(rep.A.Observations) != 1 {
		t.Fatalf("banded observations = %d, want 1", len(rep.A.Observations))
	}
	if len(rep.Notes) == 0 {
		t.Fatal("expected a note about excluded observations")
	}
}

func TestHistogramLastBucketOpenEnded(t *testing.T) {
	b := histogram([]float64{0.1, 0.2, 100})
	if len(b) == 0 {
		t.Fatal("empty histogram")
	}
	if b[len(b)-1].To != 0 {
		t.Fatalf("last bucket should be open-ended, got To=%v", b[len(b)-1].To)
	}
	total := 0
	for _, x := range b {
		total += x.Count
	}
	if total != 3 {
		t.Fatalf("histogram total = %d, want 3", total)
	}
}
