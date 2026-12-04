package export

import (
	"encoding/csv"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

func ev(day int, tool, project, session string, cost float64) model.Event {
	return evAt(3, day, tool, project, session, cost)
}

func evAt(month time.Month, day int, tool, project, session string, cost float64) model.Event {
	t := time.Date(2026, month, day, 10, 0, 0, 0, time.Local)
	return model.Event{
		ID: session + "-" + t.Format("150405"), Time: t, Tool: tool, Provider: tool,
		Model: "claude-sonnet-4-5", Project: project, SessionID: session,
		Input: 1000, Output: 100, CostUSD: cost, Priced: true,
		Category: "Coding", CostBasis: "calculated", Turn: 1,
	}
}

func TestBuildPeriodsAndDetailScope(t *testing.T) {
	now := time.Date(2026, 3, 31, 12, 0, 0, 0, time.Local)
	events := []model.Event{
		ev(31, "claude", "A", "s-today", 1),
		ev(26, "claude", "A", "s-week", 2),
		ev(5, "claude", "B", "s-month", 4),
		evAt(2, 20, "claude", "B", "s-old", 8), // 30 天窗口之外
	}
	rep := Build(events, Options{Now: now})

	if rep.Schema != Schema {
		t.Fatalf("schema = %q", rep.Schema)
	}
	labels := []string{}
	for _, p := range rep.Periods {
		labels = append(labels, p.Label)
	}
	if strings.Join(labels, ",") != "Today,7 Days,30 Days" {
		t.Fatalf("periods = %v", labels)
	}
	if rep.Summary[0].Cost != 1 || rep.Summary[1].Cost != 3 || rep.Summary[2].Cost != 7 {
		t.Fatalf("summary = %+v", rep.Summary)
	}
	// 明细只覆盖 30 天，旧事件不该出现在 records/projects 里。
	if len(rep.Records) != 3 {
		t.Fatalf("records = %d, want 3", len(rep.Records))
	}
	for _, r := range rep.Records {
		if r.SessionID == "s-old" {
			t.Fatal("records must not include events older than the detail window")
		}
	}
	if len(rep.Projects) != 2 {
		t.Fatalf("projects = %+v", rep.Projects)
	}
}

func TestBuildCustomRangeSinglePeriod(t *testing.T) {
	events := []model.Event{ev(10, "claude", "A", "s1", 1), ev(20, "claude", "A", "s2", 2)}
	rep := Build(events, Options{
		From: time.Date(2026, 3, 5, 0, 0, 0, 0, time.Local),
		To:   time.Date(2026, 3, 15, 23, 59, 59, 0, time.Local),
		Now:  time.Date(2026, 3, 31, 0, 0, 0, 0, time.Local),
	})
	if len(rep.Periods) != 1 || rep.Periods[0].Label != "2026-03-05 to 2026-03-15" {
		t.Fatalf("periods = %+v", rep.Periods)
	}
	if rep.Summary[0].Cost != 1 || len(rep.Records) != 1 {
		t.Fatalf("summary=%+v records=%d", rep.Summary, len(rep.Records))
	}
}

func TestBuildOpenEndedRangeUsesSixMonths(t *testing.T) {
	events := []model.Event{ev(10, "claude", "A", "s1", 1)}
	rep := Build(events, Options{To: time.Date(2026, 3, 15, 0, 0, 0, 0, time.Local)})
	if len(rep.Periods) != 1 {
		t.Fatalf("periods = %d", len(rep.Periods))
	}
	if !strings.HasSuffix(rep.Periods[0].Label, "to 2026-03-15") {
		t.Fatalf("label = %q", rep.Periods[0].Label)
	}
	from, _, _ := Options{To: time.Date(2026, 3, 15, 0, 0, 0, 0, time.Local)}.detailRange()
	if from.Format("2006-01-02") != "2025-09-15" {
		t.Fatalf("from = %s, want 2025-09-15", from.Format("2006-01-02"))
	}
}

func TestFilterRouteAndBilling(t *testing.T) {
	a := ev(10, "claude", "A", "s1", 1)
	a.Route = "orcarouter/fusion"
	a.Billing = "per-usage"
	b := ev(10, "claude", "A", "s2", 1)
	b.Billing = "seat"
	c := ev(10, "claude", "A", "s3", 1)
	c.Route = "vertex"
	all := []model.Event{a, b, c}

	cases := []struct {
		opts Options
		want int
	}{
		{Options{}, 3},
		{Options{Route: "direct"}, 1}, // 只有没有路由信息的 c... 等等，c 是 vertex
		{Options{Route: "vertex"}, 1},
		{Options{Route: "orcarouter"}, 1},
		{Options{Billing: "metered"}, 2},
		{Options{Billing: "subscription"}, 1},
	}
	for i, c := range cases {
		got := len(c.opts.Filter(all))
		if i == 1 {
			// direct 只包含没有路由的调用；这里三条都带路由或计费信息，其中 b 无 Route。
			if got != 1 {
				t.Errorf("case %d: got %d, want 1", i, got)
			}
			continue
		}
		if got != c.want {
			t.Errorf("case %d %+v: got %d, want %d", i, c.opts, got, c.want)
		}
	}
}

func TestCostBasisSharesAreFractions(t *testing.T) {
	a := ev(10, "claude", "A", "s1", 3)
	a.CostBasis = "calculated"
	b := ev(10, "claude", "A", "s1", 1)
	b.CostBasis = "estimated"
	rep := Build([]model.Event{a, b}, Options{Now: time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)})
	day := rep.Periods[2].Daily[0]
	if day.CostBasis["calculated"] != 0.75 || day.CostBasis["estimated"] != 0.25 {
		t.Fatalf("daily costBasis = %+v", day.CostBasis)
	}
	if len(rep.Sessions) != 1 {
		t.Fatalf("sessions = %d", len(rep.Sessions))
	}
	sb := rep.Sessions[0].CostBasis
	if sb["calculated"] != 0.75 || sb["estimated"] != 0.25 {
		t.Fatalf("session costBasis = %+v", sb)
	}
	// records 保留未取整金额，且不因会话合并。
	if len(rep.Records) != 2 {
		t.Fatalf("records = %d", len(rep.Records))
	}
}

func TestRecordsUnroundedAndMoneyRounded(t *testing.T) {
	e := ev(10, "claude", "A", "s1", 1.23456789)
	rep := Build([]model.Event{e}, Options{Now: time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)})
	if rep.Records[0].Cost != 1.23456789 {
		t.Fatalf("record cost = %v, want unrounded", rep.Records[0].Cost)
	}
	if rep.Summary[2].Cost != 1.23 {
		t.Fatalf("summary cost = %v, want 2 decimals", rep.Summary[2].Cost)
	}
}

func TestValidateCatchesMismatch(t *testing.T) {
	rep := Report{
		Summary:  []SummaryRow{{Period: "30 Days", Cost: 10}},
		Projects: []ProjectRow{{Project: "A", Cost: 5}},
	}
	if len(rep.Validate()) == 0 {
		t.Fatal("expected a mismatch note")
	}
	rep.Projects[0].Cost = 10
	if len(rep.Validate()) != 0 {
		t.Fatal("expected no note when totals agree")
	}
}

func TestCountRequestsSkipsSupplementary(t *testing.T) {
	rep := Report{Records: []RecordRow{{}, {Supplementary: true}, {}}}
	if got := rep.CountRequests(); got != 2 {
		t.Fatalf("CountRequests = %d, want 2", got)
	}
}

func TestCSVFolderMarkerAndRefusal(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "out")
	rep := Build([]model.Event{ev(10, "claude", "A", "s1", 1)},
		Options{Now: time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)})
	if err := WriteCSVFolder(rep, target); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(target, MarkerName)); err != nil {
		t.Fatalf("marker missing: %v", err)
	}
	// 有标记的文件夹可被重写。
	if err := WriteCSVFolder(rep, target); err != nil {
		t.Fatalf("rewrite marked folder: %v", err)
	}
	// 没有标记的非空文件夹必须被拒绝。
	foreign := filepath.Join(dir, "foreign")
	_ = os.MkdirAll(foreign, 0o755)
	_ = os.WriteFile(filepath.Join(foreign, "keep.txt"), []byte("x"), 0o644)
	if err := WriteCSVFolder(rep, foreign); err == nil {
		t.Fatal("expected refusal for a folder Meter did not create")
	}
	if _, err := os.Stat(filepath.Join(foreign, "keep.txt")); err != nil {
		t.Fatal("foreign folder must be left untouched")
	}
	// 目标是文件时拒绝。
	file := filepath.Join(dir, "file")
	_ = os.WriteFile(file, []byte("x"), 0o644)
	if err := WriteCSVFolder(rep, file); err == nil {
		t.Fatal("expected refusal for a file target")
	}
}

func TestCSVFormulaEscaping(t *testing.T) {
	if got := safeText("=SUM(A1)"); got != "'=SUM(A1)" {
		t.Fatalf("safeText = %q", got)
	}
	if got := safeText("normal"); got != "normal" {
		t.Fatalf("safeText = %q", got)
	}
	for _, s := range []string{"+x", "-x", "@x", "\tx", "\rx"} {
		if !strings.HasPrefix(safeText(s), "'") {
			t.Errorf("%q must be escaped", s)
		}
	}
}

func TestCSVRecordsAlwaysHasFlagColumns(t *testing.T) {
	dir := t.TempDir()
	rep := Build([]model.Event{ev(10, "claude", "A", "s1", 1)},
		Options{Now: time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)})
	if err := WriteCSVFolder(rep, dir); err != nil {
		t.Fatal(err)
	}
	f, err := os.Open(filepath.Join(dir, "records.csv"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	head, _ := csv.NewReader(f).Read()
	joined := strings.Join(head, ",")
	for _, col := range []string{"supplementary", "estimated", "unpriced", "retained", "costBasis"} {
		if !strings.Contains(joined, col) {
			t.Errorf("records.csv header missing %q: %s", col, joined)
		}
	}
	if strings.Contains(joined, "listCost") {
		t.Error("listCost should be omitted when no record has one")
	}
}

// 只观察到单个身份时（调用方不传 Identity 映射），导出不出现 identity 列。
func TestIdentityHiddenWithSingleIdentity(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)
	e1 := ev(10, "claude", "A", "s1", 1)
	e1.Identity = "aaaa11112222"
	e2 := ev(10, "claude", "A", "s2", 2)
	e2.Identity = "aaaa11112222"
	rep := Build([]model.Event{e1, e2}, Options{Now: now})
	for _, s := range rep.Sessions {
		if s.Identity != "" {
			t.Fatalf("单身份不应写 identity，得到 %q", s.Identity)
		}
	}
}

// 两个身份时：sessions/records 写展示名，CSV 才多出 identity 列。
func TestIdentityShownWithTwoIdentities(t *testing.T) {
	now := time.Date(2026, 3, 10, 12, 0, 0, 0, time.Local)
	e1 := ev(10, "claude", "A", "s1", 1)
	e1.Identity = "aaaa11112222"
	e2 := ev(10, "claude", "B", "s2", 3)
	e2.Identity = "bbbb33334444"
	label := func(h string) string {
		if h == "aaaa11112222" {
			return "Personal"
		}
		return "Work"
	}
	rep := Build([]model.Event{e1, e2}, Options{Now: now, Identity: label})
	seen := map[string]bool{}
	for _, s := range rep.Sessions {
		seen[s.Identity] = true
	}
	if !seen["Personal"] || !seen["Work"] {
		t.Fatalf("sessions 应写展示名，得到 %v", seen)
	}
	for _, r := range rep.Records {
		if r.Identity == "" {
			t.Fatal("records 应带身份展示名")
		}
	}
}

func TestDisplayModel(t *testing.T) {
	cases := map[string]string{
		"claude-sonnet-4-5":        "Sonnet 4.5",
		"claude-opus-4-5-20251101": "Opus 4.5",
		"claude-haiku-4-5":         "Haiku 4.5",
		"gpt-5.1":                  "gpt-5.1",
	}
	for in, want := range cases {
		if got := displayModel(in); got != want {
			t.Errorf("displayModel(%q) = %q, want %q", in, got, want)
		}
	}
}
