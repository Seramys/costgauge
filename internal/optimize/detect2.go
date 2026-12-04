package optimize

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
)

// 本文件是 codeburn optimize 检测器的第二批移植：MCP 作用域/常驻/阈值、
// 能力重试、重复开场、预热、fast 档、长上下文档、低价值会话。
// 常量与判定阈值逐条对齐 codeburn 的 src/optimize.ts。

const (
	tokensPerMCPTool    = 400
	toolsPerMCPServer   = 5
	cacheWriteMultiplier = 1.25
	cacheReadDiscount    = 0.10
	bashTokensPerChar    = 0.25

	// MCP coverage（与 mcp-low-coverage / mcp-project-scope 共用）。
	mcpCoverageMinTools    = 10
	mcpCoverageMinSessions = 2
	mcpCoverageLowRatio    = 0.20

	// mcp-project-scope
	mcpProfileMinProjects          = 3
	mcpProfileMinHotInvocations    = 2
	mcpProfileHotInvocationShare   = 0.80
	mcpProfileMinColdLoadedSession = 2
	mcpProfileHighImpactTokens     = 200_000
	mcpProfilePreview              = 3

	// mcp-alwaysload-hygiene
	alwaysLoadMaxCallsPerSession = 0.2
	alwaysLoadMinVersion         = "2.1.121"
	alwaysLoadHighImpactTokens   = 200_000
	alwaysLoadStartupCapSeconds  = 5

	// mcp-defer-threshold
	deferThresholdContextWindowTokens = 200_000
	deferThresholdDefaultPercent      = 10
	deferThresholdMaxPercent          = 100
	deferThresholdMinTokensPerSession = 5_000
	deferThresholdMediumImpactTokens  = 200_000

	// retry-heavy-capabilities
	capabilityMinEditTurns    = 5
	capabilityMinRetryTurns   = 3
	capabilityMinRetryRate    = 0.50
	capabilityRecoveryFraction = 0.50
	capabilityPreview         = 5
	capabilityLowMaxCandidates = 1
	capabilityLowMaxTokens    = 50_000
	capabilityHighMinCandidates = 5
	capabilityHighImpactTokens  = 200_000

	// recurring-context
	recurringContextMinSessions       = 5
	recurringContextPreview           = 3
	recurringContextMediumImpactTokens = 50_000
	recurringContextHighImpactTokens  = 200_000

	// warmup-heavy
	minAPICallsForCache      = 10
	defaultCacheBaseline     = 50_000
	cacheBaselineQuantile    = 0.25
	cacheBloatMultiplier     = 1.4
	cacheExcessHighThreshold = 15_000
	cacheVersionMinSamples   = 5
	cacheVersionDiff         = 10_000

	// fast-mode-background / long-context-premium
	premiumMinUSD    = 1
	premiumHighUSD   = 20
	premiumMediumUSD = 5

	// low-worth-sessions
	worthItMinCostUSD          = 2
	worthItNoEditMinCostUSD    = 3
	worthItNoEditRecovery      = 0.5
	worthItMinRetries          = 3
	worthItRetryWithEditMin    = 2
	worthItPreview             = 5
	worthItLowMaxCandidates    = 2
	worthItLowMaxTotalCostUSD  = 10
	worthItHighMinCandidates   = 10
	worthItHighTotalCostUSD    = 50
)

// lowWorthOpener 与 codeburn 的 LOW_WORTH_OPENER 逐字一致，作为习惯建议原文。
const lowWorthOpener = "Before continuing, name the deliverable in one sentence (PR title, file changed, command output you expect). Stop and check with me if (a) you spend more than 10 minutes without an edit, or (b) the same approach fails twice. Do not retry past two attempts on any single fix."

// ---------------- 会话/轮次索引 ----------------

type turnKey struct {
	Session string
	Turn    int
}

// sessionCtx 是检测器用的会话视图，比 session 多带上下文治理字段。
type sessionCtx struct {
	ID          string
	Tool        string
	Project     string
	CWD         string
	Start       time.Time
	End         time.Time
	Cost        float64
	Input       int64
	Output      int64
	CacheRead   int64
	CacheWrite  int64
	Sidechain   bool
	Inventory   []string
	Version     string
	OpenerHash  string
	OpenerChars int
	Edits       int
	Commits     int
	eventIdx    []int
}

func (s *sessionCtx) totalTokens() int64 {
	return s.Input + s.Output + s.CacheRead + s.CacheWrite
}

func (s *sessionCtx) projectKey() string {
	if s.Project != "" {
		return s.Project
	}
	if s.CWD != "" {
		return s.CWD
	}
	return "未归类"
}

// turnStat 汇总同一会话同一用户轮次的所有 API 调用。
type turnStat struct {
	Session   string
	Turn      int
	HasEdits  bool
	Retries   int
	Effective int64
	Cost      float64
	Caps      map[string]bool
}

// mcpUsage 是单个 MCP server 的覆盖度与调用量。
type mcpUsage struct {
	Server         string
	Invocations    int
	InvokedTools   map[string]bool
	ToolsAvailable map[string]bool
	LoadedSessions int
}

type ctxIndex struct {
	events     []model.Event
	sessions   map[string]*sessionCtx
	order      []string
	turns      map[turnKey]*turnStat
	turnOrder  []turnKey
	bySession  map[string][]*turnStat
	byProject  map[string][]*sessionCtx
	servers    map[string]*mcpUsage
}

func buildContextIndex(events []model.Event) *ctxIndex {
	x := &ctxIndex{
		events:    events,
		sessions:  map[string]*sessionCtx{},
		turns:     map[turnKey]*turnStat{},
		bySession: map[string][]*turnStat{},
		byProject: map[string][]*sessionCtx{},
		servers:   map[string]*mcpUsage{},
	}
	for i := range events {
		e := &events[i]
		sid := e.SessionID
		if sid == "" {
			sid = e.ID
		}
		sc := x.sessions[sid]
		if sc == nil {
			sc = &sessionCtx{ID: sid, Tool: e.Tool, Project: e.Project, CWD: e.CWD, Start: e.Time, End: e.Time}
			x.sessions[sid] = sc
			x.order = append(x.order, sid)
			x.byProject[sc.projectKey()] = append(x.byProject[sc.projectKey()], sc)
		}
		sc.Cost += e.CostUSD
		sc.Input += e.Input
		sc.Output += e.Output
		sc.CacheRead += e.CacheRead
		sc.CacheWrite += e.CacheWrite
		if e.Time.Before(sc.Start) {
			sc.Start = e.Time
		}
		if e.Time.After(sc.End) {
			sc.End = e.Time
		}
		if e.IsSidechain {
			sc.Sidechain = true
		}
		if sc.Project == "" && e.Project != "" {
			sc.Project = e.Project
		}
		if sc.CWD == "" && e.CWD != "" {
			sc.CWD = e.CWD
		}
		if e.Version != "" {
			sc.Version = e.Version
		}
		if sc.OpenerHash == "" && e.OpenerHash != "" {
			sc.OpenerHash, sc.OpenerChars = e.OpenerHash, e.OpenerChars
		}
		for _, inv := range e.MCPInventory {
			if !containsStr(sc.Inventory, inv) {
				sc.Inventory = append(sc.Inventory, inv)
			}
			if srv, _ := splitMCPTool(inv); srv != "" {
				x.server(srv).ToolsAvailable[inv] = true
			}
		}
		sc.eventIdx = append(sc.eventIdx, i)
		for _, t := range e.Tools {
			if isEditTool(t) {
				sc.Edits++
			}
			if srv, _ := splitMCPTool(t); srv != "" {
				u := x.server(srv)
				u.Invocations++
				u.InvokedTools[t] = true
			}
		}
		for _, b := range e.Bash {
			if isDeliveryCommand(b) {
				sc.Commits++
			}
		}

		turnNo := e.Turn
		if turnNo <= 0 {
			turnNo = 1
		}
		tk := turnKey{sid, turnNo}
		ts := x.turns[tk]
		if ts == nil {
			ts = &turnStat{Session: sid, Turn: turnNo, Caps: map[string]bool{}}
			x.turns[tk] = ts
			x.turnOrder = append(x.turnOrder, tk)
			x.bySession[sid] = append(x.bySession[sid], ts)
		}
		ts.Effective += e.Input + e.Output +
			int64(math.Round(float64(e.CacheWrite)*cacheWriteMultiplier)) +
			int64(math.Round(float64(e.CacheRead)*cacheReadDiscount))
		ts.Cost += e.CostUSD
		ts.Retries += e.ToolErrors
		for _, t := range e.Tools {
			if isEditTool(t) {
				ts.HasEdits = true
			}
			if srv, _ := splitMCPTool(t); srv != "" {
				ts.Caps["mcp:"+srv] = true
			}
		}
		for _, s := range e.Skills {
			if strings.TrimSpace(s) != "" {
				ts.Caps["skill:"+strings.TrimSpace(s)] = true
			}
		}
	}
	// loadedSessions 只认「有清单」的会话：清单是延迟加载生效的直接证据。
	for _, sid := range x.order {
		sc := x.sessions[sid]
		seen := map[string]bool{}
		for _, inv := range sc.Inventory {
			srv, _ := splitMCPTool(inv)
			if srv == "" || seen[srv] {
				continue
			}
			seen[srv] = true
			x.server(srv).LoadedSessions++
		}
	}
	return x
}

func (x *ctxIndex) server(name string) *mcpUsage {
	u := x.servers[name]
	if u == nil {
		u = &mcpUsage{Server: name, InvokedTools: map[string]bool{}, ToolsAvailable: map[string]bool{}}
		x.servers[name] = u
	}
	return u
}

// splitMCPTool 把 mcp__<server>__<tool> 拆成 server 与 tool。
func splitMCPTool(name string) (string, string) {
	parts := strings.Split(name, "__")
	if len(parts) < 3 || parts[0] != "mcp" || parts[1] == "" {
		return "", ""
	}
	return parts[1], strings.Join(parts[2:], "__")
}

func isEditTool(name string) bool {
	switch name {
	case "Edit", "Write", "MultiEdit", "NotebookEdit", "apply_patch", "str_replace":
		return true
	}
	return false
}

// isDeliveryCommand 判断一条 shell 命令是否是交付动作（提交/推送/建 PR）。
// --dry-run 不算交付。
func isDeliveryCommand(cmd string) bool {
	low := strings.ToLower(cmd)
	if strings.Contains(low, "--dry-run") {
		return false
	}
	for _, p := range []string{"git commit", "git push", "gh pr create", "gh pr merge"} {
		if strings.Contains(low, p) {
			return true
		}
	}
	return false
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// ---------------- mcp-project-scope ----------------

// projectStat 是一个项目里某个 server 的加载与调用统计。
type projectStat struct {
	Project        string
	CWD            string
	LoadedSessions int
	Invocations    int
}

// scopeCandidate 是一个建议收窄作用域的 server。
type scopeCandidate struct {
	server         string
	toolsAvailable int
	hot            []*projectStat
	cold           []*projectStat
	invocations    int
	hotShare       float64
	tokens         int64
	usd            float64
}

// detectMCPProjectScope：MCP server 只在少数项目里被调用，却在所有加载它的
// 项目里占着工具 schema。把它收窄到热项目即可。
func detectMCPProjectScope(c *detectCtx) []Finding {
	x := c.idx
	if x == nil || len(x.servers) == 0 {
		return nil
	}
	suppressed := map[string]bool{}
	for name, u := range x.servers {
		if len(u.ToolsAvailable) > mcpCoverageMinTools &&
			u.LoadedSessions >= mcpCoverageMinSessions &&
			float64(len(u.InvokedTools))/float64(len(u.ToolsAvailable)) < mcpCoverageLowRatio {
			suppressed[name] = true
		}
	}

	stats := map[string]map[string]*projectStat{}
	for _, sid := range x.order {
		sc := x.sessions[sid]
		proj := sc.projectKey()
		seen := map[string]bool{}
		for _, inv := range sc.Inventory {
			srv, _ := splitMCPTool(inv)
			if srv == "" || seen[srv] {
				continue
			}
			seen[srv] = true
			m := stats[srv]
			if m == nil {
				m = map[string]*projectStat{}
				stats[srv] = m
			}
			p := m[proj]
			if p == nil {
				p = &projectStat{Project: proj, CWD: sc.CWD}
				m[proj] = p
			}
			p.LoadedSessions++
		}
		invoked := map[string]int{}
		for _, i := range sc.eventIdx {
			for _, t := range x.events[i].Tools {
				if srv, _ := splitMCPTool(t); srv != "" {
					invoked[srv]++
				}
			}
		}
		for srv, n := range invoked {
			m := stats[srv]
			if m == nil {
				continue
			}
			p := m[proj]
			if p == nil {
				p = &projectStat{Project: proj, CWD: sc.CWD}
				m[proj] = p
			}
			p.Invocations += n
		}
	}

	candidates := []scopeCandidate{}
	for srv, projects := range stats {
		if suppressed[srv] {
			continue
		}
		u := x.servers[srv]
		if u == nil || len(u.ToolsAvailable) == 0 {
			continue
		}
		loaded := []*projectStat{}
		for _, p := range projects {
			if p.LoadedSessions > 0 {
				loaded = append(loaded, p)
			}
		}
		if len(loaded) < mcpProfileMinProjects {
			continue
		}
		totalInv := 0
		for _, p := range loaded {
			totalInv += p.Invocations
		}
		if totalInv < mcpProfileMinHotInvocations {
			continue
		}
		sort.SliceStable(loaded, func(i, j int) bool {
			if loaded[i].Invocations != loaded[j].Invocations {
				return loaded[i].Invocations > loaded[j].Invocations
			}
			if loaded[i].LoadedSessions != loaded[j].LoadedSessions {
				return loaded[i].LoadedSessions > loaded[j].LoadedSessions
			}
			return loaded[i].Project < loaded[j].Project
		})
		hot := []*projectStat{}
		cold := []*projectStat{}
		for _, p := range loaded {
			if p.Invocations > 0 && len(hot) < 2 {
				hot = append(hot, p)
			}
		}
		for _, p := range loaded {
			if p.Invocations == 0 {
				cold = append(cold, p)
			}
		}
		if len(hot) == 0 {
			continue
		}
		hotInv := 0
		for _, p := range hot {
			hotInv += p.Invocations
		}
		hotShare := float64(hotInv) / float64(totalInv)
		if hotShare < mcpProfileHotInvocationShare {
			continue
		}
		coldLoaded := 0
		for _, p := range cold {
			coldLoaded += p.LoadedSessions
		}
		if coldLoaded < mcpProfileMinColdLoadedSession {
			continue
		}

		// 冷项目里这些工具是延迟加载的一行名字，不是全量 schema（codeburn
		// TOKENS_PER_DEFERRED_MCP_TOOL）。
		schema := int64(len(u.ToolsAvailable)) * tokensPerDeferredMCPTool
		var cr, cw int64
		var usd float64
		coldKeys := map[string]bool{}
		for _, p := range cold {
			coldKeys[p.Project] = true
		}
		for _, sid := range x.order {
			sc := x.sessions[sid]
			if !coldKeys[sc.projectKey()] || !sessionLoadedServer(sc, srv) {
				continue
			}
			for _, i := range sc.eventIdx {
				e := &x.events[i]
				total := e.Input + e.Output + e.CacheRead + e.CacheWrite
				if total <= 0 {
					continue
				}
				if e.CacheRead > 0 {
					charged := minInt64(schema, e.CacheRead)
					cr += charged
					usd += e.CostUSD * float64(charged) / float64(total)
				} else if e.CacheWrite > 0 {
					charged := minInt64(schema, e.CacheWrite)
					cw += charged
					usd += e.CostUSD * float64(charged) / float64(total)
				}
			}
		}
		effective := int64(math.Round(float64(cw)*cacheWriteMultiplier + float64(cr)*cacheReadDiscount))
		if effective <= 0 {
			continue
		}
		candidates = append(candidates, scopeCandidate{
			server: srv, toolsAvailable: len(u.ToolsAvailable),
			hot: hot, cold: cold, invocations: totalInv, hotShare: hotShare,
			tokens: effective, usd: usd,
		})
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].tokens != candidates[j].tokens {
			return candidates[i].tokens > candidates[j].tokens
		}
		if len(candidates[i].cold) != len(candidates[j].cold) {
			return len(candidates[i].cold) > len(candidates[j].cold)
		}
		return candidates[i].server < candidates[j].server
	})

	var tokensSaved int64
	var usd float64
	lines := []string{}
	preview := candidates
	if len(preview) > mcpProfilePreview {
		preview = preview[:mcpProfilePreview]
	}
	for _, cand := range candidates {
		tokensSaved += cand.tokens
		usd += cand.usd
	}
	for _, cand := range preview {
		hot := make([]string, 0, len(cand.hot))
		for _, p := range cand.hot {
			hot = append(hot, fmt.Sprintf("%s（%d 次调用）", p.Project, p.Invocations))
		}
		cold := make([]string, 0, 3)
		for _, p := range cand.cold {
			if len(cold) >= 3 {
				break
			}
			cold = append(cold, fmt.Sprintf("%s（%d 条会话加载）", p.Project, p.LoadedSessions))
		}
		extra := ""
		if len(cand.cold) > 3 {
			extra = fmt.Sprintf(" 等 %d 个项目", len(cand.cold))
		}
		lines = append(lines, fmt.Sprintf("%s：%.0f%% 的调用在 %s；但在 %s%s 里加载后零调用",
			cand.server, cand.hotShare*100, strings.Join(hot, "、"), strings.Join(cold, "、"), extra))
	}

	impact := ImpactMedium
	if tokensSaved >= mcpProfileHighImpactTokens || len(candidates) >= 3 {
		impact = ImpactHigh
	}

	f := Finding{
		ID:         "mcp-project-scope",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Title:      fmt.Sprintf("%d 个 MCP server 应该收窄到具体项目", len(candidates)),
		Desc:       "这些 server 只在少数项目里真正被调用，却在其它项目里照样加载工具 schema。把它们移进热项目的 .mcp.json，既保留热项目的工作流，又不再为冷项目付 schema 钱。" + strings.Join(lines, "；"),
		SaveUSD:    c.monthly(usd),
		SaveTokens: tokensSaved,
		Evidence:   lines,
	}
	if plan := projectScopePlan(c, candidates); plan != nil && planApplicable(plan) {
		f.Class = ClassFix
		f.Plan = plan
	}
	return []Finding{f}
}

// projectScopePlan 构造「从全局配置移除 + 写进热项目 .mcp.json」的改动。
// 只有在热项目唯一、目录存在、且 server 确实声明在可写的全局配置文件里时
// 才给出计划——半套迁移（全局删了、项目没写上）比不迁移更糟。
func projectScopePlan(c *detectCtx, candidates []scopeCandidate) *Plan {
	edits := []Edit{}
	for _, cand := range candidates {
		if len(cand.hot) != 1 {
			return nil
		}
		hot := cand.hot[0]
		if hot.CWD == "" || !dirExists(hot.CWD) {
			return nil
		}
		src := ""
		for _, srv := range c.in.Setup.MCP {
			if srv.Name != cand.server || srv.Scope != "global" {
				continue
			}
			if _, ok := mcpServerEntry(srv.File, srv.Name); !ok {
				continue
			}
			src = srv.File
			break
		}
		if src == "" {
			return nil
		}
		edits = append(edits, Edit{
			Kind: EditMoveMCPServer, Path: src, Key: cand.server,
			MoveTo: filepath.Join(hot.CWD, ".mcp.json"),
			Note:   "全局声明移到热项目 " + hot.Project + " 的 .mcp.json，其它项目不再加载",
		})
	}
	if len(edits) == 0 {
		return nil
	}
	return &Plan{Summary: fmt.Sprintf("把 %d 个 MCP server 收窄到各自的热项目", len(edits)), Edits: edits}
}

func dirExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.IsDir()
}

func sessionLoadedServer(sc *sessionCtx, server string) bool {
	for _, inv := range sc.Inventory {
		if srv, _ := splitMCPTool(inv); srv == server {
			return true
		}
	}
	return false
}

func minInt64(a, b int64) int64 {
	if a < b {
		return a
	}
	return b
}

// ---------------- mcp-alwaysload-hygiene ----------------

// detectMCPAlwaysLoadHygiene：被 "alwaysLoad": true 钉住的 server，调用率
// 配不上这个钉子。钉子让 schema 常驻每条会话前缀，并阻塞会话启动。
func detectMCPAlwaysLoadHygiene(c *detectCtx) []Finding {
	pinned := []MCPServer{}
	seen := map[string]bool{}
	for _, srv := range c.in.Setup.MCP {
		if !srv.AlwaysLoad {
			continue
		}
		key := srv.File + "\x00" + srv.Name
		if seen[key] {
			continue
		}
		seen[key] = true
		pinned = append(pinned, srv)
	}
	if len(pinned) == 0 {
		return nil
	}
	versions := []string{}
	for _, e := range c.in.Events {
		if e.Version != "" {
			versions = append(versions, e.Version)
		}
	}
	if len(versions) > 0 {
		allOld := true
		for _, v := range versions {
			if !versionPredates(v, alwaysLoadMinVersion) {
				allOld = false
				break
			}
		}
		if allOld {
			return nil
		}
	}
	x := c.idx
	if x == nil || len(x.order) == 0 {
		return nil
	}
	totalSessions := len(x.order)

	var tokensSaved int64
	lines := []string{}
	edits := []Edit{}
	for _, srv := range pinned {
		u := x.servers[srv.Name]
		invocations := 0
		toolsAvailable := toolsPerMCPServer
		loadedSessions := totalSessions
		if u != nil {
			invocations = u.Invocations
			if len(u.ToolsAvailable) > 0 {
				toolsAvailable = len(u.ToolsAvailable)
			}
			if u.LoadedSessions > 0 {
				loadedSessions = u.LoadedSessions
			}
		}
		if float64(invocations)/float64(totalSessions) >= alwaysLoadMaxCallsPerSession {
			continue
		}
		serverTokens := int64(toolsAvailable) * tokensPerMCPTool * int64(loadedSessions)
		tokensSaved += serverTokens
		lines = append(lines, fmt.Sprintf("%s：%d 条会话里调用 %d 次（%s）",
			srv.Name, totalSessions, invocations, filepath.Base(srv.File)))
		edits = append(edits, Edit{
			Kind: EditSetSetting, Path: srv.File,
			Key:  "mcpServers." + srv.Name + ".alwaysLoad",
			Note: "移除 alwaysLoad 后该 server 重新走延迟加载，工具仍可被检索到",
		})
	}
	if len(lines) == 0 {
		return nil
	}
	impact := ImpactMedium
	if tokensSaved >= alwaysLoadHighImpactTokens {
		impact = ImpactHigh
	}
	f := Finding{
		ID:         "mcp-alwaysload-hygiene",
		Class:      ClassFix,
		Impact:     impact,
		Basis:      BasisEstimated,
		Title:      fmt.Sprintf("%d 个 alwaysLoad server 的调用率撑不起常驻", len(lines)),
		Desc: fmt.Sprintf("这些 server 用 alwaysLoad 钉在每条会话的前缀里，延迟加载对它们不生效，"+
			"会话启动还要等它们的连接（最多 %d 秒）。移除这个钉子后工具依然可以按需检索到。", alwaysLoadStartupCapSeconds),
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Evidence:   lines,
	}
	// alwaysLoad 键只存在于 Claude Code ≥2.1.121 的配置里；文件里没有这个键
	// （比如只写在 shell profile 或插件里）就不给计划，降级为建议。
	plan := &Plan{Summary: fmt.Sprintf("移除 %d 处 \"alwaysLoad\": true", len(edits)), Edits: edits}
	if planApplicable(plan) {
		f.Plan = plan
	} else {
		f.Class = ClassNudge
	}
	return []Finding{f}
}

// ---------------- mcp-defer-threshold ----------------

// detectMCPDeferThreshold：ENABLE_TOOL_SEARCH=auto(:N) 的阈值高到永远
// 触发不了，工具定义依然全量前置。
func detectMCPDeferThreshold(c *detectCtx) []Finding {
	value, ok := c.in.Setup.Env["ENABLE_TOOL_SEARCH"]
	if !ok {
		return nil
	}
	percent, isAuto := parseAutoThreshold(value)
	if !isAuto {
		return nil
	}
	x := c.idx
	if x == nil {
		return nil
	}
	// 任何一条会话有清单，说明 auto 阈值确实触发过，无需调整。
	for _, sid := range x.order {
		if len(x.sessions[sid].Inventory) > 0 {
			return nil
		}
	}
	servers := map[string]bool{}
	for _, srv := range c.in.Setup.MCP {
		servers[srv.Name] = true
	}
	claudeSessions := 0
	for _, sid := range x.order {
		sc := x.sessions[sid]
		if sc.Tool != "claude" {
			continue
		}
		claudeSessions++
	}
	for name := range x.servers {
		servers[name] = true
	}
	if len(servers) == 0 || claudeSessions == 0 {
		return nil
	}
	defsPerSession := int64(len(servers) * toolsPerMCPServer * tokensPerMCPTool)
	onePercent := int64(deferThresholdContextWindowTokens / 100)
	threshold := int64(percent) * onePercent
	// 只有超过阈值才会延迟加载；不超过就是全量前置。
	if defsPerSession > threshold || defsPerSession < deferThresholdMinTokensPerSession {
		return nil
	}
	tokensSaved := defsPerSession * int64(claudeSessions)
	recommended := int(math.Ceil(float64(defsPerSession)/float64(onePercent))) - 1
	if recommended < 0 {
		recommended = 0
	}
	removeOverride := defsPerSession > deferThresholdDefaultPercent*onePercent
	impact := ImpactLow
	if tokensSaved >= deferThresholdMediumImpactTokens {
		impact = ImpactMedium
	}
	f := Finding{
		ID:         "mcp-defer-threshold",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Title:      "MCP 工具检索的 auto 阈值永远不会触发",
		Desc: fmt.Sprintf("ENABLE_TOOL_SEARCH=%s 只在工具定义超过上下文窗口的 %d%%（约 %s token）时才延迟加载；"+
			"你每会话约 %s token 的定义正好卡在阈值之下，于是 %d 条会话全部全量前置。",
			value, percent, humanTokens(threshold), humanTokens(defsPerSession), claudeSessions),
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Evidence:   []string{fmt.Sprintf("当前值 %s，建议 auto:%d", value, recommended)},
	}
	path := c.in.Setup.EnvFile["ENABLE_TOOL_SEARCH"]
	if path != "" && strings.HasSuffix(path, "settings.json") && fileExists(path) {
		newValue := any(fmt.Sprintf("auto:%d", recommended))
		summary := "把 " + filepath.Base(path) + " 的 ENABLE_TOOL_SEARCH 收紧到 auto:" + fmt.Sprintf("%d", recommended)
		if removeOverride {
			newValue = nil
			summary = "移除 " + filepath.Base(path) + " 里的 ENABLE_TOOL_SEARCH 覆盖（默认 10% 已能触发延迟加载）"
		}
		plan := &Plan{
			Summary: summary,
			Edits: []Edit{{
				Kind: EditSetSetting, Path: path, Key: "env.ENABLE_TOOL_SEARCH", Value: newValue,
				Note: "只改变 MCP 工具的加载时机，不改变工具行为",
			}},
		}
		if planApplicable(plan) {
			f.Class = ClassFix
			f.Plan = plan
		}
	}
	return []Finding{f}
}

// parseAutoThreshold 解析 ENABLE_TOOL_SEARCH 的 auto / auto:N 形式。
func parseAutoThreshold(v string) (int, bool) {
	v = strings.TrimSpace(v)
	if v == "auto" {
		return deferThresholdDefaultPercent, true
	}
	if !strings.HasPrefix(v, "auto:") {
		return 0, false
	}
	n := parseIntSafe(strings.TrimPrefix(v, "auto:"))
	if n == 0 && strings.TrimPrefix(v, "auto:") != "0" {
		return 0, false
	}
	if n > deferThresholdMaxPercent {
		n = deferThresholdMaxPercent
	}
	return n, true
}

// ---------------- retry-heavy-capabilities ----------------

// detectRetryHeavyCapabilities：带编辑的轮次里，某个 MCP server / skill 反复
// 出现在重试轮。这是相关性报告，不是因果证明。
func detectRetryHeavyCapabilities(c *detectCtx) []Finding {
	x := c.idx
	if x == nil {
		return nil
	}
	type acc struct {
		Kind       string
		Name       string
		EditTurns  int
		RetryTurns int
		OneShot    int
		Retries    int
		Projects   map[string]bool
		RetryKeys  map[turnKey]bool
	}
	stats := map[string]*acc{}
	for _, k := range x.turnOrder {
		ts := x.turns[k]
		if !ts.HasEdits || len(ts.Caps) == 0 {
			continue
		}
		sc := x.sessions[ts.Session]
		if sc == nil || sc.Sidechain {
			continue
		}
		for cap := range ts.Caps {
			a := stats[cap]
			if a == nil {
				kind, name, _ := strings.Cut(cap, ":")
				a = &acc{Kind: kind, Name: name, Projects: map[string]bool{}, RetryKeys: map[turnKey]bool{}}
				stats[cap] = a
			}
			a.EditTurns++
			a.Projects[sc.projectKey()] = true
			if ts.Retries > 0 {
				a.RetryTurns++
				a.Retries += ts.Retries
				a.RetryKeys[k] = true
			} else {
				a.OneShot++
			}
		}
	}
	type capCandidate struct {
		key  string
		a    *acc
		rate float64
	}
	candidates := []capCandidate{}
	flagged := map[string]bool{}
	for key, a := range stats {
		if a.EditTurns < capabilityMinEditTurns || a.RetryTurns < capabilityMinRetryTurns {
			continue
		}
		rate := float64(a.RetryTurns) / float64(a.EditTurns)
		if rate < capabilityMinRetryRate {
			continue
		}
		candidates = append(candidates, capCandidate{key: key, a: a, rate: rate})
		flagged[key] = true
	}
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].rate != candidates[j].rate {
			return candidates[i].rate > candidates[j].rate
		}
		if candidates[i].a.Retries != candidates[j].a.Retries {
			return candidates[i].a.Retries > candidates[j].a.Retries
		}
		return candidates[i].key < candidates[j].key
	})

	// 只按「唯一重试轮」计一次节省，避免同轮多能力重复计。
	seenTurns := map[turnKey]bool{}
	var tokensSaved int64
	var usd float64
	for _, k := range x.turnOrder {
		ts := x.turns[k]
		if !ts.HasEdits || ts.Retries <= 0 || seenTurns[k] {
			continue
		}
		hit := false
		for cap := range ts.Caps {
			if flagged[cap] {
				hit = true
				break
			}
		}
		if !hit {
			continue
		}
		seenTurns[k] = true
		tokensSaved += int64(math.Round(float64(ts.Effective) * capabilityRecoveryFraction))
		usd += ts.Cost * capabilityRecoveryFraction
	}

	impact := ImpactMedium
	if len(candidates) >= capabilityHighMinCandidates || tokensSaved >= capabilityHighImpactTokens {
		impact = ImpactHigh
	} else if len(candidates) <= capabilityLowMaxCandidates && tokensSaved < capabilityLowMaxTokens {
		impact = ImpactLow
	}

	preview := candidates
	if len(preview) > capabilityPreview {
		preview = preview[:capabilityPreview]
	}
	lines := []string{}
	for _, cand := range preview {
		kind := "MCP server"
		if cand.a.Kind == "skill" {
			kind = "skill"
		}
		lines = append(lines, fmt.Sprintf("%s %s：%d/%d 个编辑轮发生重试（%.0f%%），共 %d 次重试",
			kind, cand.a.Name, cand.a.RetryTurns, cand.a.EditTurns, cand.rate*100, cand.a.Retries))
	}
	return []Finding{{
		ID:         "retry-heavy-capabilities",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Title:      fmt.Sprintf("%d 个 MCP/skill 能力与重试型编辑高度相关", len(candidates)),
		Desc: "使用这些能力的编辑轮重试偏多：" + strings.Join(lines, "；") +
			"。这是相关性报告，不是因果证明：先对比重试轮与一次成型轮，再决定是否调整 MCP 作用域或 skill 说明，不要仅凭这份报告就删掉能力。",
		SaveUSD:    c.monthly(usd),
		SaveTokens: tokensSaved,
		Evidence:   lines,
	}}
}

// ---------------- recurring-context ----------------

// detectRecurringContext：同一段长开场被反复粘贴到多条会话开头。
// Meter 只存哈希与长度，不存正文，所以证据里不展示原文。
func detectRecurringContext(c *detectCtx) []Finding {
	x := c.idx
	if x == nil {
		return nil
	}
	type group struct {
		Sessions int
		Chars    int
		Projects map[string]bool
	}
	groups := map[string]*group{}
	for _, sid := range x.order {
		sc := x.sessions[sid]
		if sc.OpenerHash == "" || sc.OpenerChars <= 0 {
			continue
		}
		g := groups[sc.OpenerHash]
		if g == nil {
			groups[sc.OpenerHash] = &group{Sessions: 1, Chars: sc.OpenerChars, Projects: map[string]bool{sc.projectKey(): true}}
			continue
		}
		g.Sessions++
		if sc.OpenerChars < g.Chars {
			g.Chars = sc.OpenerChars
		}
		g.Projects[sc.projectKey()] = true
	}
	type repeated struct {
		Sessions int
		Chars    int
		Projects []string
		Tokens   int64
	}
	list := []repeated{}
	for _, g := range groups {
		if g.Sessions < recurringContextMinSessions {
			continue
		}
		projects := make([]string, 0, len(g.Projects))
		for p := range g.Projects {
			projects = append(projects, p)
		}
		sort.Strings(projects)
		list = append(list, repeated{
			Sessions: g.Sessions, Chars: g.Chars, Projects: projects,
			Tokens: int64(math.Round(float64(g.Sessions-1) * float64(g.Chars) * bashTokensPerChar)),
		})
	}
	if len(list) == 0 {
		return nil
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].Tokens > list[j].Tokens })
	var tokensSaved int64
	for _, r := range list {
		tokensSaved += r.Tokens
	}
	top := list[0]
	impact := ImpactLow
	if tokensSaved >= recurringContextHighImpactTokens {
		impact = ImpactHigh
	} else if tokensSaved >= recurringContextMediumImpactTokens {
		impact = ImpactMedium
	}
	preview := list
	if len(preview) > recurringContextPreview {
		preview = preview[:recurringContextPreview]
	}
	lines := []string{}
	for _, r := range preview {
		where := strings.Join(r.Projects, "、")
		if len(r.Projects) > 2 {
			where = fmt.Sprintf("%d 个项目", len(r.Projects))
		}
		lines = append(lines, fmt.Sprintf("%.1f KB 的开场 × %d 条会话（%s），约 %s token",
			float64(r.Chars)/1024, r.Sessions, where, humanTokens(r.Tokens)))
	}
	return []Finding{{
		ID:         "recurring-context",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Title:      fmt.Sprintf("同一段 %.1f KB 的开场被粘贴在 %d 条会话开头", float64(top.Chars)/1024, top.Sessions),
		Desc: "这些会话以同一段背景开场，同样的上下文每次都要按输入 token 付费：" + strings.Join(lines, "；") +
			"。长期规则应该写进 CLAUDE.md，参考资料应该放进按需读取的文件。只计重复的部分，第一次粘贴不算浪费。",
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Evidence:   lines,
	}}
}

// ---------------- warmup-heavy ----------------

// detectWarmupHeavy：每次调用的缓存写入中位数显著高于本机基线，
// 说明会话预热时灌进了过多前缀。
func detectWarmupHeavy(c *detectCtx) []Finding {
	events := c.in.Events
	if len(events) < minAPICallsForCache {
		return nil
	}
	writes := make([]float64, 0, len(events))
	for _, e := range events {
		writes = append(writes, float64(e.CacheWrite))
	}
	med := median(writes)
	baseline := cacheBaseline(c)
	threshold := baseline * cacheBloatMultiplier
	if med < threshold {
		return nil
	}
	excess := med - baseline
	tokensSaved := int64(math.Round(excess * float64(len(events))))
	impact := ImpactMedium
	if excess > cacheExcessHighThreshold {
		impact = ImpactHigh
	}

	// 复跑趋势：最近 48 小时超过阈值的调用数与总数对比。resolved 时不报。
	bloated, recentBloated, recentCalls := 0, 0, 0
	for _, e := range events {
		isRec := isRecent(e.Time, c.in.Now)
		if isRec {
			recentCalls++
		}
		if float64(e.CacheWrite) > threshold {
			bloated++
			if isRec {
				recentBloated++
			}
		}
	}
	trend := sessionTrend(recentBloated, bloated, c.in.PeriodStart, c.in.Now, recentCalls > 0)
	if trend == "resolved" {
		return nil
	}

	// 版本对照：不同 CLI 版本的缓存写入均值差距很大时，提示是版本变化。
	byVersion := map[string]struct {
		total int64
		count int
	}{}
	for _, e := range events {
		if e.Version == "" {
			continue
		}
		v := byVersion[e.Version]
		v.total += e.CacheWrite
		v.count++
		byVersion[e.Version] = v
	}
	type verAvg struct {
		version string
		avg     int64
	}
	avgs := []verAvg{}
	for v, d := range byVersion {
		if d.count < cacheVersionMinSamples {
			continue
		}
		avgs = append(avgs, verAvg{version: v, avg: d.total / int64(d.count)})
	}
	sort.SliceStable(avgs, func(i, j int) bool { return avgs[i].avg > avgs[j].avg })
	note := ""
	if len(avgs) >= 2 {
		high, low := avgs[0], avgs[len(avgs)-1]
		if high.avg-low.avg > cacheVersionDiff {
			note = fmt.Sprintf(" 版本 %s 平均 %s，%s 只有 %s。", high.version, humanTokens(high.avg), low.version, humanTokens(low.avg))
		}
	}

	return []Finding{{
		ID:         "warmup-heavy",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Trend:      trend,
		Title:      fmt.Sprintf("会话预热偏重：每次调用写入缓存中位数 %s", humanTokens(int64(med))),
		Desc: fmt.Sprintf("每次调用的 cache_creation 中位数是 %s，比本机基线 %s 高约 %s。%s"+
			"先确认是不是刚升级了 CLI、或加了很重的 MCP / skill；临时规避可在 shell 配置里固定 UA。",
			humanTokens(int64(med)), humanTokens(int64(baseline)), humanTokens(int64(excess)), note),
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Command:    "export ANTHROPIC_CUSTOM_HEADERS='User-Agent: claude-cli/2.1.98 (external, sdk-cli)'",
	}}
}

// cacheBaseline 取会话总缓存写的 25 分位；样本不足时用固定基线。
func cacheBaseline(c *detectCtx) float64 {
	vals := []float64{}
	for _, s := range c.sessions {
		if s.CacheWrite > 0 {
			vals = append(vals, float64(s.CacheWrite))
		}
	}
	if len(vals) < minAPICallsForCache {
		return defaultCacheBaseline
	}
	sort.Float64s(vals)
	idx := int(math.Floor(float64(len(vals)) * cacheBaselineQuantile))
	if idx >= len(vals) {
		idx = len(vals) - 1
	}
	if vals[idx] <= 0 {
		return defaultCacheBaseline
	}
	return vals[idx]
}

// ---------------- fast-mode-background ----------------

// detectFastModeBackground：子会话（后台 agent）里没人等结果，却按 fast 档
// 多付了钱。省的是美元，不是 token。
func detectFastModeBackground(c *detectCtx) []Finding {
	var calls int
	var premiumUSD float64
	models := map[string]bool{}
	for _, e := range c.in.Events {
		if !e.IsSidechain || !strings.EqualFold(e.Speed, "fast") {
			continue
		}
		fast, ok1 := repriceAtSpeed(e, "fast")
		standard, ok2 := repriceAtSpeed(e, "standard")
		if !ok1 || !ok2 {
			continue
		}
		premium := fast - standard
		if premium <= 0 {
			continue
		}
		calls++
		premiumUSD += premium
		models[e.Model] = true
	}
	if premiumUSD < premiumMinUSD {
		return nil
	}
	names := make([]string, 0, len(models))
	for m := range models {
		names = append(names, m)
	}
	sort.Strings(names)
	impact := ImpactLow
	if premiumUSD > premiumHighUSD {
		impact = ImpactHigh
	} else if premiumUSD > premiumMediumUSD {
		impact = ImpactMedium
	}
	return []Finding{{
		ID:         "fast-mode-background",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisMeasured,
		Title:      fmt.Sprintf("后台子会话的 fast 档多付了 %s", moneyUSD(premiumUSD)),
		Desc: fmt.Sprintf("%d 次 fast 档调用发生在子会话里（%s），那里没人等回复。同样的 token 按标准档计价能省 %s。"+
			"有些后台任务确实需要速度，所以这只是习惯检查，不是硬规则。",
			calls, strings.Join(names, "、"), moneyUSD(premiumUSD)),
		SaveUSD:    c.monthly(premiumUSD),
		SaveTokens: 0,
		Evidence:   []string{fmt.Sprintf("fast 溢价合计 %s（%d 次调用）", moneyUSD(premiumUSD), calls)},
	}}
}

// repriceAtSpeed 用同一价目表把一次调用按指定档位重新计价。
func repriceAtSpeed(e model.Event, speed string) (float64, bool) {
	if e.CostBasis == "recorded" {
		// 转录里直接记的成本没有档位明细，无法拆出溢价。
		return 0, false
	}
	return pricing.CostEx(e.Model, e.Input, e.Output, e.CacheRead, e.CacheWrite, pricing.Opts{
		Speed:        speed,
		WebSearch:    e.WebSearch,
		CacheWrite1h: e.CacheWrite1h,
		Tool:         e.Tool,
		Discount:     true,
	})
}

// ---------------- long-context-premium ----------------

// detectLongContextPremium：prompt 越过模型的长上下文阈值，整单按更高档价
// 计费。fast 档溢价归 fast-mode-background，这里只算档位溢价。
func detectLongContextPremium(c *detectCtx) []Finding {
	var totalCalls, tokensAbove int
	var premiumUSD float64
	sessions := map[string]bool{}
	type modelStat struct {
		threshold int64
		calls     int
	}
	byModel := map[string]*modelStat{}
	for _, e := range c.in.Events {
		totalCalls++
		p, ok := pricing.Lookup(e.Model)
		if !ok || p.Tier == nil || p.Tier.Threshold <= 0 {
			continue
		}
		speed := e.Speed
		if strings.EqualFold(speed, "fast") {
			speed = "standard"
		}
		tiered, ok1 := repricedWithTier(e, speed, false)
		untiered, ok2 := repricedWithTier(e, speed, true)
		if !ok1 || !ok2 {
			continue
		}
		premium := tiered - untiered
		if premium <= 0 {
			continue
		}
		prompt := e.Input + e.CacheRead + maxInt64(e.CacheWrite, e.CacheWrite1h)
		if prompt > p.Tier.Threshold {
			tokensAbove += int(prompt - p.Tier.Threshold)
		}
		premiumUSD += premium
		sessions[e.SessionID] = true
		st := byModel[e.Model]
		if st == nil {
			st = &modelStat{threshold: p.Tier.Threshold}
			byModel[e.Model] = st
		}
		st.calls++
	}
	if premiumUSD < premiumMinUSD {
		return nil
	}
	crossed := 0
	for _, st := range byModel {
		crossed += st.calls
	}
	names := make([]string, 0, len(byModel))
	for m := range byModel {
		names = append(names, m)
	}
	sort.Strings(names)
	lines := []string{}
	limits := []string{}
	for _, m := range names {
		st := byModel[m]
		lines = append(lines, fmt.Sprintf("%s 超过 %s：%d 次调用", m, humanTokens(st.threshold), st.calls))
		limits = append(limits, humanTokens(st.threshold))
	}
	impact := premiumImpact(premiumUSD)
	share := 0.0
	if totalCalls > 0 {
		share = float64(crossed) / float64(totalCalls) * 100
	}
	return []Finding{{
		ID:         "long-context-premium",
		Class:      ClassKeep,
		Impact:     impact,
		Basis:      BasisMeasured,
		Title:      fmt.Sprintf("%d 次调用越过长上下文价格线，多付 %s", crossed, moneyUSD(premiumUSD)),
		Desc: fmt.Sprintf("%d/%d 次调用（%.1f%%）分布在 %d 条会话里，prompt 超过模型的长上下文档位（%s），整单按更高价计。"+
			"上下文可能确实需要，这里只是告诉你它花了多少。",
			crossed, totalCalls, share, len(sessions), strings.Join(lines, "；")),
		SaveUSD:    c.monthly(premiumUSD),
		SaveTokens: int64(tokensAbove),
		Evidence:   []string{"阈值：" + strings.Join(limits, "、")},
		Command:    "在 prompt 超过 " + strings.Join(limits, " / ") + " 之前压缩或另开会话",
	}}
}

// repricedWithTier 按档位价或基础价重新计价；untiered=true 时强制用基础价。
func repricedWithTier(e model.Event, speed string, untiered bool) (float64, bool) {
	opts := pricing.Opts{
		Speed:        speed,
		WebSearch:    e.WebSearch,
		CacheWrite1h: e.CacheWrite1h,
		Tool:         e.Tool,
		Discount:     true,
	}
	if untiered {
		opts.TierPromptTokens = 1
	}
	return pricing.CostEx(e.Model, e.Input, e.Output, e.CacheRead, e.CacheWrite, opts)
}

func premiumImpact(usd float64) Impact {
	switch {
	case usd > premiumHighUSD:
		return ImpactHigh
	case usd > premiumMediumUSD:
		return ImpactMedium
	default:
		return ImpactLow
	}
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
