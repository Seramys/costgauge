package yield

import (
	"testing"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

func at(hour int) time.Time {
	return time.Date(2026, 3, 2, hour, 0, 0, 0, time.UTC)
}

// TestSessionsFromEvents 校验窗口、成本与 sidechain 折叠。
func TestSessionsFromEvents(t *testing.T) {
	ev := []model.Event{
		{SessionID: "a", Project: "p", CWD: "/repo", Tool: "claude", Time: at(10), CostUSD: 1, GitBranch: "feat/x"},
		{SessionID: "a", Project: "p", CWD: "/repo", Tool: "claude", Time: at(11), CostUSD: 2},
		{SessionID: "b", Project: "p", CWD: "/repo", Tool: "claude", Time: at(12), CostUSD: 4, IsSidechain: true},
		{SessionID: "", Time: at(13), CostUSD: 99}, // 没有会话 id 的事件不参与
	}
	got := SessionsFromEvents(ev)
	if len(got) != 2 {
		t.Fatalf("sessions = %d, want 2", len(got))
	}
	a := got[0]
	if a.ID != "a" || a.CostUSD != 3 {
		t.Fatalf("a = %+v", a)
	}
	if !a.Start.Equal(at(10)) || !a.End.Equal(at(11)) {
		t.Fatalf("window = %v..%v", a.Start, a.End)
	}
	if a.Branch != "feat/x" || a.CWD != "/repo" {
		t.Fatalf("branch/cwd = %q/%q", a.Branch, a.CWD)
	}
	if !got[1].Sidechain {
		t.Fatal("b should be sidechain")
	}
}

// TestAttributeProductiveAndReverted 覆盖三类主要判定。
func TestAttributeProductiveAndReverted(t *testing.T) {
	sessions := []Session{
		{ID: "s1", CWD: "/repo", Start: at(9), End: at(12), CostUSD: 10},
		{ID: "s2", CWD: "/repo", Start: at(13), End: at(15), CostUSD: 5},
		{ID: "s3", CWD: "/repo", Start: at(16), End: at(18), CostUSD: 7},
	}
	commits := []Commit{
		{Hash: "aaaa1111", Time: at(10), Subject: "add feature"},
		{Hash: "bbbb2222", Time: at(14), Subject: "broken change"},
		{Hash: "cccc3333", Time: at(17), Subject: "Revert \"broken change\"",
			Body: "This reverts commit bbbb2222.", Revert: true},
	}
	rep := Attribute(sessions, map[string][]Commit{"/repo": commits})

	byID := map[string]Result{}
	for _, r := range rep.Results {
		byID[r.Session.ID] = r
	}
	if got := byID["s1"]; got.Category != Productive || len(got.Commits) != 1 || got.Method != "timestamp-window" {
		t.Fatalf("s1 = %+v", got)
	}
	if got := byID["s2"]; got.Category != Reverted {
		t.Fatalf("s2 = %+v", got)
	}
	if got := byID["s3"]; got.Category != Abandoned {
		t.Fatalf("s3 = %+v", got)
	}
	if tot := rep.Totals[Productive]; tot.Sessions != 1 || tot.CostUSD != 10 {
		t.Fatalf("productive totals = %+v", tot)
	}
	if tot := rep.Totals[Reverted]; tot.Sessions != 1 || tot.CostUSD != 5 {
		t.Fatalf("reverted totals = %+v", tot)
	}
	// 分类合计必须等于全部参与归因的会话成本。
	sum := 0.0
	for _, tot := range rep.Totals {
		sum += tot.CostUSD
	}
	if sum != 22 {
		t.Fatalf("totals sum = %v, want 22", sum)
	}
}

// TestAttributeTightestWindowWins 校验重叠会话时归给窗口更紧的那条。
func TestAttributeTightestWindowWins(t *testing.T) {
	sessions := []Session{
		{ID: "wide", CWD: "/repo", Start: at(8), End: at(20), CostUSD: 3},
		{ID: "tight", CWD: "/repo", Start: at(11), End: at(12), CostUSD: 4},
	}
	commits := []Commit{{Hash: "dddd4444", Time: at(11).Add(30 * time.Minute), Subject: "fix"}}
	rep := Attribute(sessions, map[string][]Commit{"/repo": commits})
	for _, r := range rep.Results {
		if r.Session.ID == "tight" {
			if r.Category != Productive || len(r.Commits) != 1 {
				t.Fatalf("tight = %+v", r)
			}
			return
		}
	}
	t.Fatal("tight session missing")
}

// TestAttributeSidechainExcluded 校验 subagent 会话不参与归因。
func TestAttributeSidechainExcluded(t *testing.T) {
	sessions := []Session{
		{ID: "main", CWD: "/repo", Start: at(9), End: at(12), CostUSD: 10},
		{ID: "sub", CWD: "/repo", Start: at(9), End: at(12), CostUSD: 2, Sidechain: true},
	}
	commits := []Commit{{Hash: "eeee5555", Time: at(10), Subject: "work"}}
	rep := Attribute(sessions, map[string][]Commit{"/repo": commits})
	for _, r := range rep.Results {
		if r.Session.ID == "sub" {
			t.Fatalf("sidechain session must not be attributed: %+v", r)
		}
	}
	if len(rep.Results) != 1 || rep.Results[0].Session.ID != "main" {
		t.Fatalf("results = %+v", rep.Results)
	}
}

// TestAttributeNoCommits 校验仓库没有提交时全部记 Abandoned，而不是丢掉。
func TestAttributeNoCommits(t *testing.T) {
	sessions := []Session{{ID: "s", CWD: "/repo", Start: at(9), End: at(10), CostUSD: 1.5}}
	rep := Attribute(sessions, map[string][]Commit{"/repo": nil})
	if len(rep.Results) != 1 {
		t.Fatalf("results = %d", len(rep.Results))
	}
	r := rep.Results[0]
	if r.Category != Abandoned || r.Method != "none" {
		t.Fatalf("r = %+v", r)
	}
	if rep.Totals[Abandoned].CostUSD != 1.5 {
		t.Fatalf("totals = %+v", rep.Totals)
	}
}

// TestRevertOf 校验 revert 提交能识别被撤销的提交。
func TestRevertOf(t *testing.T) {
	orig := Commit{Hash: "0123456789abcdef", Time: at(10), Subject: "change"}
	cases := []struct {
		subject string
		after   time.Time
		want    bool
	}{
		{"Revert \"change\"", at(11), false}, // 标题只有描述、没有 hash，不能认定
		{"Revert \"change\"", at(9), false},  // 早于原提交
		{"another change", at(11), false},   // 不是 revert
	}
	for _, c := range cases {
		other := Commit{Hash: "ffff0000", Time: c.after, Subject: c.subject, Revert: isRevertSubject(c.subject)}
		if got := orig.RevertOf([]Commit{orig, other}); got != c.want {
			t.Errorf("%q after %v = %v, want %v", c.subject, c.after, got, c.want)
		}
	}
	// 标准 revert 把被撤销的 hash 写在正文里。
	std := Commit{Hash: "ffff1111", Time: at(11), Subject: "Revert \"change\"",
		Body: "This reverts commit 0123456789abcdef.", Revert: true}
	if !orig.RevertOf([]Commit{orig, std}) {
		t.Error("standard revert body must mark the original as reverted")
	}
}

// TestIsRevertSubject 校验 revert 主题识别。
func TestIsRevertSubject(t *testing.T) {
	yes := []string{"Revert \"x\"", "revert: x", "This reverts commit abc"}
	no := []string{"Add revert button", "fix reverting", ""}
	for _, s := range yes {
		if !isRevertSubject(s) {
			t.Errorf("%q should be a revert", s)
		}
	}
	for _, s := range no {
		if isRevertSubject(s) {
			t.Errorf("%q should not be a revert", s)
		}
	}
}

// TestShortHash 校验短 hash 截断。
func TestShortHash(t *testing.T) {
	if got := shortHash("0123456789abcdef"); got != "01234567" {
		t.Fatalf("shortHash = %q", got)
	}
	if got := shortHash("abc"); got != "abc" {
		t.Fatalf("shortHash(short) = %q", got)
	}
}
