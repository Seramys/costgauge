package optimize

// 本文件对齐 codeburn 的 MCP 配置类检测器：unused-mcp、mcp-low-coverage、
// mcp-deferral-off，以及 ghost 定义（unused-agents / unused-skills /
// unused-commands）。
//
// 与 codeburn 的三处刻意差异，都往「少报」方向偏：
//   1. codeburn 按 subagent_type / <command-name> 精确判定调用；Meter 只在
//      转录里完全找不到这个名字时才判为未使用（usageIndex），宁可漏报。
//   2. codeburn 的 mcp-low-coverage 按「未用工具数 × 9 token」分摊到缓存桶；
//      Meter 做同一套分摊，但只用会话内真实出现的清单，不用估算工具总数。
//   3. unused-mcp 只统计 Claude 会话（MCP 配置只对 Claude Code 生效）。

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ---------------- unused-mcp ----------------

// detectUnusedMCP：配置了但本期一次都没调用的 MCP server。
func detectUnusedMCP(c *detectCtx) []Finding {
	unused := unusedMCPServers(c)
	if len(unused) == 0 {
		return nil
	}
	x := c.idx
	// MCP 配置只对 Claude Code 生效，分母也只数 Claude 会话。
	claudeSessions := 0
	for _, sid := range x.order {
		if x.sessions[sid].Tool == "claude" {
			claudeSessions++
		}
	}
	if claudeSessions < 1 {
		claudeSessions = 1
	}
	perServer := int64(toolsPerMCPServer * tokensPerMCPTool)
	tokensSaved := perServer * int64(len(unused)) * int64(claudeSessions)
	impact := ImpactMedium
	if len(unused) >= unusedMCPHighThreshold {
		impact = ImpactHigh
	}
	names := make([]string, 0, len(unused))
	edits := []Edit{}
	for _, srv := range unused {
		names = append(names, srv.Name)
		edits = append(edits, Edit{
			Kind: EditRemoveMCPServer, Path: srv.File, Key: srv.Name,
			Note: "移除后可用 meter act undo 恢复",
		})
	}
	f := Finding{
		ID:         "unused-mcp",
		Class:      ClassFix,
		Impact:     impact,
		Basis:      BasisEstimated,
		Title:      fmt.Sprintf("%d 个 MCP server 配置了但从未使用", len(unused)),
		Desc: fmt.Sprintf("本期一次都没调用：%s。每个 server 都会把约 %d token 的工具 schema 注入每一条会话。",
			strings.Join(names, "、"), perServer),
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Evidence:   []string{"未调用：" + strings.Join(names, "、")},
	}
	plan := &Plan{Summary: fmt.Sprintf("移除 %d 个未使用的 MCP server", len(unused)), Edits: edits}
	if planApplicable(plan) {
		f.Plan = plan
	} else {
		f.Class = ClassNudge
		cmds := make([]string, 0, len(names))
		for _, n := range names {
			cmds = append(cmds, "claude mcp remove "+n)
		}
		f.Command = strings.Join(cmds, "\n")
	}
	return []Finding{f}
}

// unusedMCPServers 是 unused-mcp 的候选集，同时供 mcp-deferral-off 排除，
// 避免同一份 schema 被两条 finding 各算一次。
func unusedMCPServers(c *detectCtx) []MCPServer {
	if len(c.in.Setup.MCP) == 0 {
		return nil
	}
	x := c.idx
	if x == nil {
		return nil
	}
	// 延迟加载生效的会话有清单，清单里的 server 一定被加载过。
	loaded := map[string]bool{}
	for _, sid := range x.order {
		for _, inv := range x.sessions[sid].Inventory {
			if srv, _ := splitMCPTool(inv); srv != "" {
				loaded[srv] = true
			}
		}
	}
	// 实际调用过的 server。
	called := map[string]bool{}
	for i := range x.events {
		for _, t := range x.events[i].Tools {
			if srv, _ := splitMCPTool(t); srv != "" {
				called[srv] = true
			}
		}
	}
	if len(called) == 0 && len(loaded) == 0 {
		// 没有任何 MCP 证据时不下结论（可能是数据源没采到工具名）。
		return nil
	}
	// 覆盖率检测器已经报过的 server 归它管，避免同一笔 schema 算两次。
	coverage := lowCoverageServers(x)
	now := c.in.Now
	unused := []MCPServer{}
	seen := map[string]bool{}
	for _, srv := range c.in.Setup.MCP {
		if seen[srv.Name] || called[srv.Name] || loaded[srv.Name] || coverage[srv.Name] {
			continue
		}
		// 刚加的配置给一天缓冲期。
		if info, err := os.Stat(srv.File); err == nil && now.Sub(info.ModTime()) < mcpNewConfigGrace {
			continue
		}
		seen[srv.Name] = true
		unused = append(unused, srv)
	}
	return unused
}

// lowCoverageServers 返回会被 mcp-low-coverage 报出的 server 集合。
func lowCoverageServers(x *ctxIndex) map[string]bool {
	out := map[string]bool{}
	for name, u := range x.servers {
		if len(u.ToolsAvailable) <= mcpCoverageMinTools {
			continue
		}
		if u.LoadedSessions < mcpCoverageMinSessions {
			continue
		}
		if float64(len(u.InvokedTools))/float64(len(u.ToolsAvailable)) >= mcpCoverageLowRatio {
			continue
		}
		out[name] = true
	}
	return out
}

// ---------------- mcp-low-coverage ----------------

// detectMCPLowCoverage：server 加载了很多工具，实际只用了很少几个。
func detectMCPLowCoverage(c *detectCtx) []Finding {
	x := c.idx
	if x == nil || len(x.servers) == 0 {
		return nil
	}
	flagged := lowCoverageServers(x)
	if len(flagged) == 0 {
		return nil
	}
	names := make([]string, 0, len(flagged))
	for name := range flagged {
		names = append(names, name)
	}
	sort.SliceStable(names, func(i, j int) bool {
		ui, uj := x.servers[names[i]], x.servers[names[j]]
		di := len(ui.ToolsAvailable) - len(ui.InvokedTools)
		dj := len(uj.ToolsAvailable) - len(uj.InvokedTools)
		if di != dj {
			return di > dj
		}
		return names[i] < names[j]
	})

	// 未用工具数：优先用「清单里有、但没被调用」的精确集合。
	unusedCount := map[string]int{}
	for _, name := range names {
		u := x.servers[name]
		n := 0
		for tool := range u.ToolsAvailable {
			if !u.InvokedTools[tool] {
				n++
			}
		}
		if n == 0 {
			n = len(u.ToolsAvailable) - len(u.InvokedTools)
		}
		unusedCount[name] = n
	}

	var tokensSaved float64
	var usd float64
	for _, sid := range x.order {
		sc := x.sessions[sid]
		schemaTokens := 0
		for _, name := range names {
			if !sessionLoadedServer(sc, name) {
				continue
			}
			available := 0
			for _, inv := range sc.Inventory {
				if srv, _ := splitMCPTool(inv); srv == name {
					available++
				}
			}
			n := unusedCount[name]
			if available < n {
				n = available
			}
			schemaTokens += n * tokensPerDeferredMCPTool
		}
		if schemaTokens <= 0 {
			continue
		}
		for _, i := range sc.eventIdx {
			e := &x.events[i]
			total := e.Input + e.Output + e.CacheRead + e.CacheWrite
			if total <= 0 {
				continue
			}
			charged := 0
			if e.CacheRead > 0 {
				charged = int(math.Min(float64(schemaTokens), float64(e.CacheRead)))
				tokensSaved += float64(charged) * cacheReadDiscount
			} else if e.CacheWrite > 0 {
				charged = int(math.Min(float64(schemaTokens), float64(e.CacheWrite)))
				tokensSaved += float64(charged) * cacheWriteMultiplier
			}
			if charged > 0 {
				usd += e.CostUSD * float64(charged) / float64(total)
			}
		}
	}
	if tokensSaved <= 0 {
		return nil
	}
	lines := []string{}
	for _, name := range names {
		u := x.servers[name]
		pct := 0
		if len(u.ToolsAvailable) > 0 {
			pct = int(math.Round(float64(len(u.InvokedTools)) / float64(len(u.ToolsAvailable)) * 100))
		}
		lines = append(lines, fmt.Sprintf("%s：%d/%d 个工具被用到（%d%%），跨 %d 条会话",
			name, len(u.InvokedTools), len(u.ToolsAvailable), pct, u.LoadedSessions))
	}
	impact := ImpactMedium
	if tokensSaved >= mcpCoverageHighImpactTokens || len(names) >= unusedMCPHighThreshold {
		impact = ImpactHigh
	}
	f := Finding{
		ID:         "mcp-low-coverage",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Title:      fmt.Sprintf("%d 个 MCP server 的工具覆盖率偏低", len(names)),
		Desc: "每个没用到的工具都会在每条会话的提示里多留一行名字，而且跟着缓存前缀每轮重复。" +
			strings.Join(lines, "；") + "。删掉这些 server，或者在 MCP 配置里裁掉用不到的工具。",
		SaveUSD:    c.monthly(usd),
		SaveTokens: int64(math.Round(tokensSaved)),
		Evidence:   lines,
		Command:    "claude mcp remove '" + names[0] + "'",
	}
	// 能从配置文件里删掉时给可执行计划。
	edits := []Edit{}
	for _, name := range names {
		for _, srv := range c.in.Setup.MCP {
			if srv.Name != name {
				continue
			}
			if _, ok := mcpServerEntry(srv.File, srv.Name); !ok {
				continue
			}
			edits = append(edits, Edit{
				Kind: EditRemoveMCPServer, Path: srv.File, Key: srv.Name,
				Note: "移除后可用 meter act undo 恢复",
			})
			break
		}
	}
	if len(edits) == len(names) {
		plan := &Plan{Summary: fmt.Sprintf("移除 %d 个低覆盖率的 MCP server", len(edits)), Edits: edits}
		if planApplicable(plan) {
			f.Class = ClassFix
			f.Plan = plan
		}
	}
	return []Finding{f}
}

// ---------------- mcp-deferral-off ----------------

// detectMCPDeferralOff：装了 MCP，但没有启用工具检索延迟加载。
func detectMCPDeferralOff(c *detectCtx) []Finding {
	x := c.idx
	if x == nil || len(c.in.Setup.MCP) == 0 {
		return nil
	}
	// 有 ToolSearch 调用，说明延迟加载是开着的。
	for i := range x.events {
		for _, t := range x.events[i].Tools {
			if t == "ToolSearch" {
				return nil
			}
		}
	}
	// 有清单同样是延迟加载开着的直接证据。
	for _, sid := range x.order {
		if len(x.sessions[sid].Inventory) > 0 {
			return nil
		}
	}
	// auto / auto:N 归 mcp-defer-threshold 管。
	if v, ok := c.in.Setup.Env["ENABLE_TOOL_SEARCH"]; ok {
		if _, isAuto := parseAutoThreshold(v); isAuto {
			return nil
		}
		if v == "1" || strings.EqualFold(v, "true") {
			return nil
		}
	}
	// alwaysLoad 的 server 是「按设计」不延迟加载的，归 alwaysload-hygiene 管。
	pinned := map[string]bool{}
	for _, srv := range c.in.Setup.MCP {
		if srv.AlwaysLoad {
			pinned[srv.Name] = true
		}
	}
	// unused-mcp 已经为从未调用的 server 计过 schema，这里不能再算一遍。
	called := map[string]bool{}
	for i := range x.events {
		for _, t := range x.events[i].Tools {
			if srv, _ := splitMCPTool(t); srv != "" {
				called[srv] = true
			}
		}
	}
	unusedNames := map[string]bool{}
	for _, srv := range c.in.Setup.MCP {
		if !called[srv.Name] {
			unusedNames[srv.Name] = true
		}
	}

	servers := map[string]bool{}
	for _, srv := range c.in.Setup.MCP {
		if pinned[srv.Name] || unusedNames[srv.Name] {
			continue
		}
		servers[srv.Name] = true
	}
	for i := range x.events {
		for _, t := range x.events[i].Tools {
			if srv, _ := splitMCPTool(t); srv != "" && !pinned[srv] {
				servers[srv] = true
			}
		}
	}
	if len(servers) == 0 {
		return nil
	}

	claudeSessions := 0
	invocations := 0
	for _, sid := range x.order {
		sc := x.sessions[sid]
		if sc.Tool != "claude" {
			continue
		}
		claudeSessions++
		for _, i := range sc.eventIdx {
			for _, t := range x.events[i].Tools {
				if srv, _ := splitMCPTool(t); srv != "" && !pinned[srv] {
					invocations++
				}
			}
		}
	}
	if claudeSessions < deferralOffMinMCPSessions {
		return nil
	}
	perServer := int64(toolsPerMCPServer * tokensPerMCPTool)
	perSession := perServer * int64(len(servers))
	tokensSaved := perSession * int64(claudeSessions)
	rate := 0.0
	if claudeSessions > 0 {
		rate = float64(invocations) / float64(claudeSessions)
	}
	impact := ImpactMedium
	if tokensSaved >= deferralOffHighImpactTokens {
		impact = ImpactHigh
	}
	f := Finding{
		ID:         "mcp-deferral-off",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Title:      "MCP 工具延迟加载看起来没生效",
		Desc: fmt.Sprintf("约 %s token 的 MCP 工具 schema（%d 个 server，每个约 %s token）常驻在 %d 条会话的前缀里，"+
			"平均每条会话 %.1f 次 MCP 调用，却一次 ToolSearch 都没有、也没见过延迟加载清单。"+
			"开启工具检索延迟加载后，这部分 schema 基本都能移出前缀。",
			humanTokens(perSession), len(servers), humanTokens(perServer), claudeSessions, rate),
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Evidence:   []string{fmt.Sprintf("%d 个 server × %d 工具 × %d token × %d 条会话", len(servers), toolsPerMCPServer, tokensPerMCPTool, claudeSessions)},
		Command:    "在 settings.json 的 env 里加 \"ENABLE_TOOL_SEARCH\": \"1\"",
	}
	// 有可写的 settings.json 时给可执行计划。
	path := c.in.Setup.EnvFile["ENABLE_TOOL_SEARCH"]
	if path == "" {
		for _, p := range c.in.Setup.Settings {
			if fileExists(p) && strings.HasSuffix(p, "settings.json") {
				path = p
				break
			}
		}
	}
	if path != "" && fileExists(path) {
		plan := &Plan{
			Summary: "在 " + filepath.Base(path) + " 的 env 里设置 ENABLE_TOOL_SEARCH=1",
			Edits: []Edit{{
				Kind: EditSetSetting, Path: path, Key: "env.ENABLE_TOOL_SEARCH", Value: "1",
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

// ---------------- ghost 定义 ----------------

// detectGhostDefinitions：skills / agents / commands 里存在但从未被引用。
func detectGhostDefinitions(c *detectCtx) []Finding {
	out := []Finding{}
	groups := []struct {
		kind      string
		items     []SkillFile
		id        string
		label     string
		perItem   int64
		high      int
		medium    int
	}{
		{"agent", c.in.Setup.Agents, "unused-agents", "agent", tokensPerAgentDef, ghostAgentsHighThreshold, ghostAgentsMediumThreshold},
		{"skill", c.in.Setup.Skills, "unused-skills", "skill", tokensPerSkillDef, ghostSkillsHighThreshold, ghostSkillsMediumThreshold},
		{"command", c.in.Setup.Commands, "unused-commands", "command", tokensPerCommandDef, ghostCommandsHighThreshold, ghostCommandsMediumThreshold},
	}
	for _, g := range groups {
		ghosts := []SkillFile{}
		for _, item := range g.items {
			if g.kind == "skill" {
				if n, ok := c.in.SkillUsage[item.Name]; ok && n > 0 {
					continue
				}
			}
			used, ok := c.used.Used(item.Name)
			if ok && used {
				continue
			}
			// 无法判定时不冤枉用户；skill 有 skillUsage 权威计数，其余靠转录。
			if !ok && g.kind != "skill" {
				continue
			}
			ghosts = append(ghosts, item)
		}
		if len(ghosts) == 0 {
			continue
		}
		names := make([]string, 0, len(ghosts))
		edits := make([]Edit, 0, len(ghosts))
		seenUnit := map[string]bool{}
		for _, it := range ghosts {
			if seenUnit[it.Unit] {
				continue
			}
			seenUnit[it.Unit] = true
			names = append(names, it.Name)
			edits = append(edits, Edit{
				Kind: EditArchiveFile, Path: it.Unit,
				MoveTo: filepath.Join(it.ArchiveRoot, it.Name),
				Note:   "移到 " + it.ArchiveRoot + "，随时可还原",
			})
		}
		tokensSaved := int64(len(ghosts)) * g.perItem
		impact := ImpactLow
		if len(ghosts) >= g.high {
			impact = ImpactHigh
		} else if len(ghosts) >= g.medium {
			impact = ImpactMedium
		}
		f := Finding{
			ID:         g.id,
			Class:      ClassFix,
			Impact:     impact,
			Basis:      BasisEstimated,
			Title:      fmt.Sprintf("%d 个 %s 从未被使用", len(ghosts), g.label),
			Desc: fmt.Sprintf("这些 %s 定义在 ~/.claude/%ss/ 里，但本期一次都没被引用：%s。"+
				"每个都会出现在模型的可选清单里，不用的会稀释注意力、增加每轮开销。归档到 .archived/ 即可，不影响现有会话。",
				g.label, g.kind, strings.Join(names, "、")),
			SaveUSD:    c.monthly(c.usd(tokensSaved)),
			SaveTokens: tokensSaved,
			Evidence:   []string{"从未引用：" + strings.Join(names, "、")},
		}
		plan := &Plan{Summary: fmt.Sprintf("把 %d 个 %s 移到 .archived/", len(edits), g.label), Edits: edits}
		if planApplicable(plan) {
			f.Plan = plan
		} else {
			f.Class = ClassNudge
		}
		out = append(out, f)
	}
	return out
}

// ---------------- 其它常量 ----------------

const (
	tokensPerAgentDef   = 80
	tokensPerSkillDef   = 80
	tokensPerCommandDef = 60

	ghostAgentsHighThreshold    = 5
	ghostAgentsMediumThreshold  = 2
	ghostSkillsHighThreshold    = 10
	ghostSkillsMediumThreshold  = 5
	ghostCommandsHighThreshold  = 10
	ghostCommandsMediumThreshold = 10

	mcpCoverageHighImpactTokens = 200_000

	deferralOffMinMCPSessions = 2
	deferralOffHighImpactTokens = 200_000
)

var _ = time.Now
