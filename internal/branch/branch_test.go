package branch

import (
	"math"
	"testing"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

func TestMidSessionBranchSwitchSplitsCost(t *testing.T) {
	now := time.Now()
	ev := []model.Event{
		{SessionID: "s1", Project: "p", Time: now, GitBranch: "feat/auth", CostUSD: 3, CWD: "/w/p"},
		{SessionID: "s1", Project: "p", Time: now.Add(time.Minute), GitBranch: "fix/parser", CostUSD: 5, CWD: "/w/p"},
	}
	rep := Build(ev, "7d")
	pr := rep.Projects[0]
	if len(pr.Branches) != 2 {
		t.Fatalf("branches = %d, want 2", len(pr.Branches))
	}
	got := map[string]float64{}
	for _, b := range pr.Branches {
		got[b.Branch] = b.CostUSD
	}
	if got["feat/auth"] != 3 || got["fix/parser"] != 5 {
		t.Fatalf("split costs = %v, want feat/auth 3, fix/parser 5", got)
	}
	if pr.Total != 8 {
		t.Fatalf("project total = %v, want 8 (no double counting)", pr.Total)
	}
	// 两条分支上都只有一条会话，但 distinct session 各算一次。
	for _, b := range pr.Branches {
		if b.Sessions != 1 {
			t.Fatalf("branch %s sessions = %d, want 1", b.Branch, b.Sessions)
		}
	}
}

func TestCoverageThreeBucketsSumToTotal(t *testing.T) {
	now := time.Now()
	ev := []model.Event{
		// 有分支之前的花费 → 未知
		{SessionID: "s1", Project: "p", Time: now, CostUSD: 1},
		{SessionID: "s1", Project: "p", Time: now.Add(time.Minute), GitBranch: "main", CostUSD: 2},
		// 整条会话无分支数据 → no branch data
		{SessionID: "s2", Project: "p", Time: now, CostUSD: 4, Tool: "codex"},
	}
	rep := Build(ev, "7d")
	c := rep.Totals.Coverage
	sum := c.OnBranches + c.UnknownBefore + c.NoBranchData
	if math.Abs(sum-rep.Totals.CostUSD) > 1e-9 {
		t.Fatalf("coverage sum %v != total %v", sum, rep.Totals.CostUSD)
	}
	if c.OnBranches != 2 {
		t.Fatalf("on branches = %v, want 2", c.OnBranches)
	}
	if c.UnknownBefore != 1 {
		t.Fatalf("unknown before = %v, want 1", c.UnknownBefore)
	}
	if c.NoBranchData != 4 {
		t.Fatalf("no branch data = %v, want 4", c.NoBranchData)
	}
	if len(c.NoBranchProviders) != 1 || c.NoBranchProviders[0] != "codex" {
		t.Fatalf("no-branch providers = %v, want [codex]", c.NoBranchProviders)
	}
}

func TestWorktreesRecorded(t *testing.T) {
	now := time.Now()
	ev := []model.Event{
		{SessionID: "s1", Project: "p", Time: now, GitBranch: "main", CostUSD: 1, CWD: "/w/p"},
		{SessionID: "s2", Project: "p", Time: now, GitBranch: "main", CostUSD: 1, CWD: "/w/p-wt2"},
	}
	rep := Build(ev, "7d")
	b := rep.Projects[0].Branches[0]
	if len(b.Worktrees) != 2 {
		t.Fatalf("worktrees = %v, want 2", b.Worktrees)
	}
	if b.Sessions != 2 {
		t.Fatalf("sessions = %d, want 2", b.Sessions)
	}
}

func TestBranchSortedByCost(t *testing.T) {
	now := time.Now()
	ev := []model.Event{
		{SessionID: "s1", Project: "p", Time: now, GitBranch: "small", CostUSD: 1},
		{SessionID: "s1", Project: "p", Time: now, GitBranch: "big", CostUSD: 9},
	}
	rep := Build(ev, "7d")
	if rep.Projects[0].Branches[0].Branch != "big" {
		t.Fatalf("first branch = %s, want big", rep.Projects[0].Branches[0].Branch)
	}
}
