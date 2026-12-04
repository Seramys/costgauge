package optimize

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

func TestHealthScoring(t *testing.T) {
	h := HealthFromFindings([]Finding{
		{ID: "a", Impact: ImpactHigh},
		{ID: "b", Impact: ImpactMedium},
		{ID: "c", Impact: ImpactLow},
	})
	if h.Score != 75 || h.Grade != "B" {
		t.Fatalf("got %+v, want score 75 grade B", h)
	}

	// 与 codeburn computeHealth 一致：每条 finding 各扣一次，不按族去重。
	h = HealthFromFindings([]Finding{
		{ID: "context-heavy-sessions", Impact: ImpactMedium},
		{ID: "cost-outliers", Impact: ImpactMedium},
		{ID: "low-worth-sessions", Impact: ImpactMedium},
	})
	if h.Score != 79 {
		t.Fatalf("per-finding penalty failed: %+v", h)
	}

	// 扣分上限 80。
	many := []Finding{}
	for i := 0; i < 20; i++ {
		many = append(many, Finding{ID: string(rune('a'+i)) + "-x", Impact: ImpactHigh})
	}
	if got := HealthFromFindings(many); got.Score != 20 {
		t.Fatalf("cap failed: %+v", got)
	}
}

func TestApplyRemoveMCPAndUndo(t *testing.T) {
	dir := t.TempDir()
	home := filepath.Join(dir, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(home, ".claude.json")
	orig := `{"mcpServers":{"dead":{"command":"node"}},"model":"opus"}`
	if err := os.WriteFile(cfgPath, []byte(orig), 0o600); err != nil {
		t.Fatal(err)
	}

	journal := NewJournal(filepath.Join(dir, "meter"))
	f := Finding{
		ID: "unused-mcp:dead", Class: ClassFix, Impact: ImpactMedium,
		Title: "dead unused", SaveTokens: 1200, SaveUSD: 0.01,
		Plan: &Plan{Summary: "remove", Edits: []Edit{{Kind: EditRemoveMCPServer, Path: cfgPath, Key: "dead"}}},
	}
	res := journal.Apply(f, nil, time.Now())
	if res.Err != nil {
		t.Fatalf("apply: %v", res.Err)
	}

	data, _ := os.ReadFile(cfgPath)
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		t.Fatal(err)
	}
	servers := doc["mcpServers"].(map[string]any)
	if _, ok := servers["dead"]; ok {
		t.Fatal("server not removed")
	}
	if doc["model"] != "opus" {
		t.Fatal("unrelated key lost")
	}

	// 漂移校验：文件被外部改过，undo 应拒绝。
	if err := os.WriteFile(cfgPath, []byte(`{"mcpServers":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := journal.Undo(res.Entry.ID, false); err == nil {
		t.Fatal("expected drift error")
	}
	if _, err := journal.Undo(res.Entry.ID, true); err != nil {
		t.Fatalf("force undo: %v", err)
	}
	back, _ := os.ReadFile(cfgPath)
	if string(back) != orig {
		t.Fatalf("restore mismatch: %s", back)
	}
}

func TestApplyAppendBlockIdempotent(t *testing.T) {
	dir := t.TempDir()
	md := filepath.Join(dir, "CLAUDE.md")
	if err := os.WriteFile(md, []byte("# rules\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	journal := NewJournal(filepath.Join(dir, "meter"))
	f := Finding{
		ID: "read-edit-ratio", Class: ClassFix,
		Plan: &Plan{Edits: []Edit{{
			Kind: EditAppendBlock, Path: md, Marker: "meter:optimize:read-edit-ratio",
			Block: "\n<!-- meter:optimize:read-edit-ratio -->\nnav\n",
		}}},
	}
	if res := journal.Apply(f, nil, time.Now()); res.Err != nil {
		t.Fatal(res.Err)
	}
	if res := journal.Apply(f, nil, time.Now()); res.Err != nil {
		t.Fatal(res.Err)
	}
	data, _ := os.ReadFile(md)
	if n := strings.Count(string(data), "meter:optimize:read-edit-ratio"); n != 1 {
		t.Fatalf("block appended more than once, marker count=%d\n%s", n, data)
	}
}

func TestApplySetSettingAndDelete(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "settings.json")
	if err := os.WriteFile(p, []byte(`{"env":{"A":"1"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	journal := NewJournal(filepath.Join(dir, "meter"))
	f := Finding{ID: "mcp-deferral-off", Class: ClassFix, Plan: &Plan{Edits: []Edit{
		{Kind: EditSetSetting, Path: p, Key: "env.ENABLE_TOOL_SEARCH", Value: "1"},
	}}}
	if res := journal.Apply(f, nil, time.Now()); res.Err != nil {
		t.Fatal(res.Err)
	}
	var doc map[string]any
	data, _ := os.ReadFile(p)
	_ = json.Unmarshal(data, &doc)
	env := doc["env"].(map[string]any)
	if env["ENABLE_TOOL_SEARCH"] != "1" || env["A"] != "1" {
		t.Fatalf("bad env: %v", env)
	}

	f2 := Finding{ID: "idle-compaction-blocked", Class: ClassFix, Plan: &Plan{Edits: []Edit{
		{Kind: EditSetSetting, Path: p, Key: "env.ENABLE_TOOL_SEARCH", Value: nil},
	}}}
	if res := journal.Apply(f2, nil, time.Now()); res.Err != nil {
		t.Fatal(res.Err)
	}
	data, _ = os.ReadFile(p)
	_ = json.Unmarshal(data, &doc)
	env = doc["env"].(map[string]any)
	if _, ok := env["ENABLE_TOOL_SEARCH"]; ok {
		t.Fatal("key not deleted")
	}
}

func TestDetectUnusedMCPDowngradesWhenNotApplicable(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".claude.json")
	// 没有 mcpServers 段，说明 server 来自别处。
	if err := os.WriteFile(cfgPath, []byte(`{"model":"opus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	events := []model.Event{{
		Tool: "claude", SessionID: "s1", Model: "m", CostUSD: 1,
		Tools: []string{"Read"}, Time: time.Now(),
	}}
	in := Input{
		Events: events,
		Setup:  Setup{MCP: []MCPServer{{Name: "ghost", Scope: "global", File: cfgPath}}},
		Now:    time.Now(), Window: 30 * 24 * time.Hour,
	}
	found := detectUnusedMCP(&detectCtx{in: in, rate: 3e-6, used: newUsageIndex(events)})
	if len(found) != 0 {
		t.Fatalf("expected no finding without MCP usage data, got %d", len(found))
	}
}

func TestDetectUnusedMCPFixWhenApplicable(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, ".claude.json")
	if err := os.WriteFile(cfgPath, []byte(`{"mcpServers":{"dead":{"command":"node"},"live":{"command":"node"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// 新加的配置有一天缓冲期（codeburn MCP_NEW_CONFIG_GRACE_MS），
	// 把 mtime 往前挪一天，让「从未使用」的判定成立。
	old := time.Now().AddDate(0, 0, -2)
	if err := os.Chtimes(cfgPath, old, old); err != nil {
		t.Fatal(err)
	}
	events := []model.Event{{
		Tool: "claude", SessionID: "s1", Model: "m", CostUSD: 1, Time: time.Now(),
		Tools: []string{"mcp__live__search"},
	}}
	in := Input{
		Events: events,
		Setup: Setup{MCP: []MCPServer{
			{Name: "dead", Scope: "global", File: cfgPath},
			{Name: "live", Scope: "global", File: cfgPath},
		}},
		Now: time.Now(), Window: 30 * 24 * time.Hour,
	}
	found := detectUnusedMCP(&detectCtx{in: in, rate: 3e-6, used: newUsageIndex(events), idx: buildContextIndex(events)})
	if len(found) != 1 || found[0].Class != ClassFix || found[0].Plan == nil {
		t.Fatalf("expected one fix finding, got %+v", found)
	}
	if found[0].Plan.Edits[0].Key != "dead" {
		t.Fatalf("wrong server: %+v", found[0].Plan.Edits)
	}
}

func TestCheckAppliedVerdicts(t *testing.T) {
	dir := t.TempDir()
	journal := NewJournal(dir)
	now := time.Now()
	entry := JournalEntry{
		ID: "act_x", FindingID: "unused-skills", Status: "applied",
		At: now.AddDate(0, 0, -5), Baseline: 1000, EstTokens: 300,
	}
	if err := journal.append(entry); err != nil {
		t.Fatal(err)
	}
	// 应用后 5 天，每天只剩 200 token。
	events := []model.Event{}
	for d := 0; d < 5; d++ {
		events = append(events, model.Event{Time: now.AddDate(0, 0, -d), CostUSD: 1})
	}
	checks := CheckApplied(journal, events, now)
	if len(checks) != 1 {
		t.Fatalf("want 1 check, got %d", len(checks))
	}
	// skill_tokens 每天固定 +150，基线 1000 -> 估算 300，实测 150，降幅 850 ≥ 210。
	if checks[0].Verdict != "worked" {
		t.Fatalf("want worked, got %+v", checks[0])
	}

	young := JournalEntry{ID: "act_y", FindingID: "bash-output-cap", Status: "applied", At: now.AddDate(0, 0, -1)}
	_ = journal.append(young)
	checks = CheckApplied(journal, events, now)
	for _, c := range checks {
		if c.ActionID == "act_y" && c.Verdict != "measuring" {
			t.Fatalf("young fix should be measuring, got %+v", c)
		}
	}
}

func TestScanSetupReadsConfig(t *testing.T) {
	dir := t.TempDir()
	os.MkdirAll(filepath.Join(dir, ".claude", "skills", "s1"), 0o755)
	os.WriteFile(filepath.Join(dir, ".claude", "skills", "s1", "SKILL.md"), []byte("x"), 0o644)
	os.MkdirAll(filepath.Join(dir, ".claude", "commands"), 0o755)
	os.WriteFile(filepath.Join(dir, ".claude", "commands", "c1.md"), []byte("x"), 0o644)
	os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(`{"mcpServers":{"a":{"command":"x"}}}`), 0o600)
	os.WriteFile(filepath.Join(dir, ".claude", "settings.json"), []byte(`{"env":{"ENABLE_TOOL_SEARCH":"1"}}`), 0o600)
	os.WriteFile(filepath.Join(dir, "CLAUDE.md"), []byte("l1\n@inc.md\n"), 0o644)
	os.WriteFile(filepath.Join(dir, "inc.md"), []byte("l2\nl3\n"), 0o644)
	// 用户级 ~/CLAUDE.md 若存在也会被计入，这里确保只统计本目录的。

	s := ScanSetup(dir)
	if len(s.MCP) != 1 || s.MCP[0].Name != "a" {
		t.Fatalf("mcp: %+v", s.MCP)
	}
	if len(s.Skills) != 1 || len(s.Commands) != 1 {
		t.Fatalf("skills/commands: %d/%d", len(s.Skills), len(s.Commands))
	}
	if s.Env["ENABLE_TOOL_SEARCH"] != "1" {
		t.Fatalf("env: %v", s.Env)
	}
	// l1 + @inc.md + inc.md 的两行 = 4 行
	if s.ClaudeMDSize[filepath.Join(dir, "CLAUDE.md")] != 4 {
		t.Fatalf("claude.md lines: %v", s.ClaudeMDSize)
	}
}

func TestComputeTrend(t *testing.T) {
	recent := 48 * time.Hour
	baseline := 28 * 24 * time.Hour
	cases := []struct {
		name          string
		recentCount   int
		baselineCount int
		hasRecent     bool
		want          string
	}{
		// 没有基线：不能说在变好，只能是 active。
		{"no-baseline", 5, 0, true, TrendActive},
		// 本期为 0 且有近期活动：问题消失，整条 finding 不产生。
		{"resolved", 0, 10, true, "resolved"},
		// 本期为 0 但近期没有任何活动：无法证明消失，仍是 active。
		{"no-activity", 0, 10, false, TrendActive},
		// 密度降到基线一半以下 → improving（1/48h vs 100/28d）。
		{"improving", 1, 100, true, TrendImproving},
		// 密度持平 → active。
		{"steady", 10, 10, true, TrendActive},
	}
	for _, c := range cases {
		got := computeTrend(c.recentCount, recent, c.baselineCount, baseline, c.hasRecent)
		if got != c.want {
			t.Fatalf("%s: want %q, got %q", c.name, c.want, got)
		}
	}
}

func TestSessionTrend(t *testing.T) {
	now := time.Date(2026, 12, 3, 12, 0, 0, 0, time.UTC)
	periodStart := now.AddDate(0, 0, -30)
	// 30 天里共 40 次，最近 48 小时 1 次 → 基线密度远高于本期。
	if got := sessionTrend(1, 40, periodStart, now, true); got != TrendImproving {
		t.Fatalf("want improving, got %q", got)
	}
	// 全部发生在最近 48 小时 → 基线为 0 → active。
	if got := sessionTrend(40, 40, periodStart, now, true); got != TrendActive {
		t.Fatalf("want active, got %q", got)
	}
	// 本期为 0 且近期有活动 → resolved。
	if got := sessionTrend(0, 40, periodStart, now, true); got != "resolved" {
		t.Fatalf("want resolved, got %q", got)
	}
	// 周期起点为零值时按 now−30 天处理，不应除零。
	if got := sessionTrend(1, 40, time.Time{}, now, true); got != TrendImproving {
		t.Fatalf("zero periodStart: want improving, got %q", got)
	}
}

func TestIsReadShapedBashCommand(t *testing.T) {
	read := []string{
		"cat a.go",
		"rg -n foo internal/",
		"git log --oneline -5",
		"git diff HEAD~1",
		"ls -la && cat go.mod",
		"cat a.go | grep foo",
		"sudo cat /etc/hosts",
		"FOO=1 cat a.go",
		`rg "a && b" .`,
		"jq . package.json",
	}
	for _, c := range read {
		if !isReadShapedBashCommand(c) {
			t.Fatalf("want read-shaped: %q", c)
		}
	}
	write := []string{
		"",
		"go build ./...",
		"cat x && sed -i s/a/b/ x",
		"git commit -m x",
		"git branch -D old",
		"rm -rf dist",
		"echo hi",
		"git stash",
	}
	for _, c := range write {
		if isReadShapedBashCommand(c) {
			t.Fatalf("want NOT read-shaped: %q", c)
		}
	}
}

func TestIsJunkPath(t *testing.T) {
	junk := []string{
		"/repo/node_modules/react/index.js",
		`E:\repo\dist\bundle.js`,
		"/repo/.git/HEAD",
		"/repo/__pycache__/x.pyc",
		"/repo/coverage/lcov.info",
	}
	for _, p := range junk {
		if !isJunkPath(p) {
			t.Fatalf("want junk: %q", p)
		}
		if junkDirOf(p) == "" {
			t.Fatalf("want junk dir: %q", p)
		}
	}
	clean := []string{
		"/repo/internal/optimize/detect.go",
		`E:\repo\cmd\meter\main.go`,
		"/repo/docs/GAP-vs-codeburn.md",
	}
	for _, p := range clean {
		if isJunkPath(p) {
			t.Fatalf("want clean: %q", p)
		}
	}
}
