package optimize

// 本文件是 codeburn src/optimize.ts 检测器的逐条对齐版本。
//
// 与 detect.go / detect2.go 的分工：detect.go 保留 Meter 自有的模型组合
// 检测（expensive-model / opus-for-small-turns / unpriced），detect2.go 保留
// 已对齐的 MCP 阈值族与能力族；本文件重写「会话级聚合」类检测器，因为
// codeburn 的口径是「每条检测器只产出一条 finding」，而 Meter 早期版本
// 是「每条会话产出一条」，两者对健康分和节省额的算法完全不同。
//
// 对齐要点：
//   - 会话级检测器先剔除 sidechain（子代理不是用户发起的工作会话）；
//   - context-heavy / cost-outliers / low-worth 三者互斥，避免同一笔钱算两次；
//   - 节省额用「超额部分」而不是「会话全款」；
//   - 所有阈值常量与 codeburn 同名同值。

import (
	"encoding/json"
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

const (
	// 延迟加载下的工具名只占一行，约 9 token；schema 全量前置时是 400。
	tokensPerDeferredMCPTool = 9

	unusedMCPHighThreshold = 3
	mcpNewConfigGrace      = 24 * time.Hour

	// context-heavy-sessions
	contextBloatMinInputTokens   = 75_000
	contextBloatMinRatio         = 25
	contextBloatTargetRatio      = 15
	contextBloatPreview          = 5
	contextBloatLowInputTokens   = 200_000
	contextBloatHighInputTokens  = 500_000
	contextBloatLowMaxCandidates = 2
	contextBloatHighMinCandidates = 10
	contextBloatGrowthRatio      = 2
	contextBloatGrowthMaxGap     = 7 * 24 * time.Hour
	contextBloatRatioDisplayCap  = 1000

	// cost-outliers
	minSessionsForOutlier   = 3
	youngProjectSessionLimit = 2 * minSessionsForOutlier
	sessionOutlierMultiplier = 2
	minSessionOutlierCostUSD = 1
	sessionOutlierPreview    = 5

	// low-cache-hit-sessions
	lowCacheHitTargetPercent = 80
	lowCacheHitMinInputTokens = contextBloatMinInputTokens
	lowCacheHitMinCalls       = 5
	lowCacheHitPreview        = 5

	// one-hour-cache-unused
	fiveMinuteTTL = 5 * time.Minute
	oneHourTTL    = time.Hour
	oneHourMinUSD    = 1
	oneHourHighUSD   = 20
	oneHourMediumUSD = 5

	// claude-md-too-long
	claudeMDHealthyLines    = 200
	claudeMDHighThreshold   = 400
	claudeMDTokensPerLine   = 13

	// bash-output-cap
	bashDefaultLimit     = 30000
	bashRecommendedLimit = 15000

	// idle-compaction-blocked
	idleCompactDefaultMinTokens = 200_000
	idleCompactFloorTokens      = 100_000
	idleCompactMinVersion       = "2.1.290"
	autoCompactWindowMaxTokens  = 1_000_000
	autoCompactWindowVar        = "CLAUDE_CODE_AUTO_COMPACT_WINDOW"
	idleCompactMinTokensVar     = "CLAUDE_CODE_IDLE_COMPACT_MIN_TOKENS"

	contextHeavyOpener = "Start fresh before continuing. Use only the current goal, the relevant files, the failing command/output, and the constraints below. Restate the working context in under 10 bullets before editing."
)

// ---------------- 会话级公共视图 ----------------

// costSession 是会话级检测器需要的聚合视图。与 detectCtx.sessions 的区别：
// 这里剔除 sidechain、带 apiCalls 与估算成本，供 codeburn 的「peer 平均」
// 类算法使用。
type costSession struct {
	ID         string
	Project    string
	Start      time.Time
	Cost       float64
	EstCost    float64
	Input      int64
	Output     int64
	CacheRead  int64
	CacheWrite int64
	CacheWrite1h int64
	ApiCalls   int
	Edits      int
	EditTurns  int
	Retries    int
	OneShot    int
	Commits    int
	Sidechain  bool
}

func (s *costSession) totalTokens() int64 {
	return s.Input + s.Output + s.CacheRead + s.CacheWrite
}

// effectiveContext 与 codeburn sessionEffectiveContextTokens 一致：
// 缓存读按 0.1 折、缓存写按 1.25 折。
func (s *costSession) effectiveContext() float64 {
	return float64(s.Input) + float64(s.CacheRead)*cacheReadDiscount + float64(s.CacheWrite)*cacheWriteMultiplier
}

// userStarted 与 codeburn isOptimizeSession 一致。
func (s *costSession) userStarted() bool { return !s.Sidechain }

// costSessions 构建会话级视图，保持首次出现顺序。
func (c *detectCtx) costSessions() []*costSession {
	x := c.idx
	if x == nil {
		return nil
	}
	out := make([]*costSession, 0, len(x.order))
	for _, sid := range x.order {
		sc := x.sessions[sid]
		cs := &costSession{
			ID: sc.ID, Project: sc.projectKey(), Start: sc.Start,
			Cost: sc.Cost, Input: sc.Input, Output: sc.Output,
			CacheRead: sc.CacheRead, CacheWrite: sc.CacheWrite,
			// codeburn 的 sessionEditTurns 只认带 tool_use 的编辑轮；
			// sc.Edits 来自事件里的工具名，口径一致。
			Edits: sc.Edits, Commits: sc.Commits, Sidechain: sc.Sidechain,
		}
		if len(sc.eventIdx) > 0 && (cs.Start.IsZero() || x.events[sc.eventIdx[0]].Time.Before(cs.Start)) {
			cs.Start = x.events[sc.eventIdx[0]].Time
		}
		for _, i := range sc.eventIdx {
			e := &x.events[i]
			cs.ApiCalls += e.CallCount()
			cs.CacheWrite1h += e.CacheWrite1h
			if e.CostBasis == "estimated" {
				cs.EstCost += e.CostUSD
			}
		}
		for _, ts := range x.bySession[sid] {
			cs.Retries += ts.Retries
			if !ts.HasEdits {
				continue
			}
			cs.EditTurns++
			if ts.Retries == 0 {
				cs.OneShot++
			}
		}
		out = append(out, cs)
	}
	return out
}

// ---------------- low-worth-sessions（先算，供其它检测器排除） ----------------

type lowWorthCand struct {
	s          *costSession
	reasons    []string
	tokens     int64
	recoverUSD float64
}

// findLowWorthCandidates 是 codeburn findLowWorthCandidates 的移植。
func findLowWorthCandidates(sessions []*costSession) []lowWorthCand {
	out := []lowWorthCand{}
	for _, s := range sessions {
		if !s.userStarted() || s.Cost < worthItMinCostUSD {
			continue
		}
		if s.Commits > 0 {
			continue
		}
		reasons := []string{}
		if s.EditTurns == 0 && s.Cost >= worthItNoEditMinCostUSD {
			reasons = append(reasons, "没有编辑轮")
		}
		if s.Retries >= worthItMinRetries {
			reasons = append(reasons, fmt.Sprintf("%d 次重试", s.Retries))
		}
		if s.EditTurns > 0 && s.OneShot == 0 && s.Retries >= worthItRetryWithEditMin {
			reasons = append(reasons, "没有一次成型的编辑轮")
		}
		if len(reasons) == 0 {
			continue
		}
		fraction := worthItNoEditRecovery
		if s.EditTurns > 0 {
			if s.Edits <= 0 {
				fraction = 0
			} else {
				fraction = math.Min(1, float64(s.Retries)/float64(s.Edits))
			}
		}
		out = append(out, lowWorthCand{
			s: s, reasons: reasons,
			tokens:     int64(math.Round(float64(s.totalTokens()) * fraction)),
			recoverUSD: s.Cost * fraction,
		})
	}
	return out
}

// detectLowWorthSessions：花了不少钱、但交付信号很弱的会话。
func detectLowWorthSessions(c *detectCtx) []Finding {
	candidates := findLowWorthCandidates(c.costSessions())
	if len(candidates) == 0 {
		return nil
	}
	sort.SliceStable(candidates, func(i, j int) bool {
		if candidates[i].s.Cost != candidates[j].s.Cost {
			return candidates[i].s.Cost > candidates[j].s.Cost
		}
		return candidates[i].s.ID < candidates[j].s.ID
	})
	var tokensSaved int64
	var recoverUSD, totalCost float64
	for _, cand := range candidates {
		tokensSaved += cand.tokens
		recoverUSD += cand.recoverUSD
		totalCost += cand.s.Cost
	}
	impact := ImpactMedium
	if len(candidates) >= worthItHighMinCandidates || totalCost >= worthItHighTotalCostUSD {
		impact = ImpactHigh
	} else if len(candidates) <= worthItLowMaxCandidates && totalCost < worthItLowMaxTotalCostUSD {
		impact = ImpactLow
	}
	preview := candidates
	if len(preview) > worthItPreview {
		preview = preview[:worthItPreview]
	}
	lines := []string{}
	for _, cand := range preview {
		lines = append(lines, fmt.Sprintf("%s/%s：%s（%s）",
			cand.s.Project, shortID(cand.s.ID), moneyUSD(cand.s.Cost), strings.Join(cand.reasons, "，")))
	}
	return []Finding{{
		ID:         "low-worth-sessions",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Title:      fmt.Sprintf("%d 条高花费会话的交付信号偏弱", len(candidates)),
		Desc: "这些会话花了有意义的钱，但没有编辑轮、重试偏多、或没有交付命令：" + strings.Join(lines, "；") +
			"。这是复核候选，不是浪费的证明——先判断这笔钱值不值，再决定要不要变成习惯。下次开会话可以用下面这句开场：" + lowWorthOpener,
		SaveUSD:    c.monthly(recoverUSD),
		SaveTokens: tokensSaved,
		Evidence:   lines,
		Command:    "meter context " + candidates[0].s.ID,
	}}
}

// ---------------- context-heavy-sessions ----------------

// contextBloatCand 是一条上下文过重的会话候选。
type contextBloatCand struct {
	s         *costSession
	input     float64
	ratio     float64
	excess    float64
	growth    float64
	hasGrowth bool
}

// findContextBloatCandidates 是 codeburn findContextBloatCandidates 的移植，
// 同时剔除 low-worth 会话（那笔钱归 low-worth 报）。
func findContextBloatCandidates(sessions []*costSession, lowWorth map[string]bool) []contextBloatCand {
	sessions = append([]*costSession(nil), sessions...)
	// 每个项目内按时间排序，用于算「比上一条会话大多少倍」。
	byProject := map[string][]*costSession{}
	for _, s := range sessions {
		byProject[s.Project] = append(byProject[s.Project], s)
	}
	cands := []contextBloatCand{}
	for _, list := range byProject {
		sort.SliceStable(list, func(i, j int) bool {
			if !list[i].Start.Equal(list[j].Start) {
				return list[i].Start.Before(list[j].Start)
			}
			return list[i].ID < list[j].ID
		})
		var prevInput float64
		var prevTime time.Time
		hasPrev := false
		for _, s := range list {
			if !s.userStarted() {
				continue
			}
			input := s.effectiveContext()
			output := float64(s.Output)
			ratio := input / math.Max(output, 1)
			growth, hasGrowth := 0.0, false
			if hasPrev && prevInput > 0 && s.Start.Sub(prevTime) <= contextBloatGrowthMaxGap {
				growth, hasGrowth = input/prevInput, true
			}
			prevInput, prevTime, hasPrev = input, s.Start, true

			if input < contextBloatMinInputTokens || ratio < contextBloatMinRatio {
				continue
			}
			if lowWorth[s.ID] {
				continue
			}
			cands = append(cands, contextBloatCand{
				s: s, input: input, ratio: ratio,
				excess: math.Max(0, input-output*contextBloatTargetRatio),
				growth: growth, hasGrowth: hasGrowth,
			})
		}
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].excess != cands[j].excess {
			return cands[i].excess > cands[j].excess
		}
		return cands[i].s.ID < cands[j].s.ID
	})
	return cands
}

// detectContextHeavySessions：有效输入远大于输出，且上下文本身是主要成本。
// 与 codeburn 一致：一条聚合 finding，节省额只算超出 15:1 健康线的部分。
func detectContextHeavySessions(c *detectCtx) []Finding {
	sessions := c.costSessions()
	lowWorth := map[string]bool{}
	for _, cand := range findLowWorthCandidates(sessions) {
		lowWorth[cand.s.ID] = true
	}
	cands := findContextBloatCandidates(sessions, lowWorth)
	if len(cands) == 0 {
		return nil
	}
	var tokensSaved, totalInput float64
	for _, cd := range cands {
		tokensSaved += cd.excess
		totalInput += cd.input
	}
	impact := ImpactMedium
	if len(cands) >= contextBloatHighMinCandidates || totalInput >= contextBloatHighInputTokens {
		impact = ImpactHigh
	} else if len(cands) <= contextBloatLowMaxCandidates && totalInput < contextBloatLowInputTokens {
		impact = ImpactLow
	}
	preview := cands
	if len(preview) > contextBloatPreview {
		preview = preview[:contextBloatPreview]
	}
	lines := []string{}
	for _, cd := range preview {
		growth := ""
		if cd.hasGrowth && cd.growth >= contextBloatGrowthRatio {
			growth = fmt.Sprintf("，是上一条会话的 %.1f 倍", cd.growth)
		}
		lines = append(lines, fmt.Sprintf("%s/%s：有效输入 %s vs 输出 %s（%s:1%s）",
			cd.s.Project, shortID(cd.s.ID), humanTokens(int64(cd.input)),
			humanTokens(cd.s.Output), formatContextRatio(cd.ratio), growth))
	}
	return []Finding{{
		ID:         "context-heavy-sessions",
		Class:      ClassKeep,
		Impact:     impact,
		Basis:      BasisMeasured,
		Title:      fmt.Sprintf("%d 条会话的上下文压过了产出", len(cands)),
		Desc: "这些会话的有效输入（含缓存）远大于输出：" + strings.Join(lines, "；") +
			"。可能来自残留的旧上下文、本身就吃上下文的任务，或跑偏后灌了太多内容的会话；" +
			"只带当前目标、相关文件和失败输出重开一条会话，能省掉重复的提示开销。",
		SaveUSD:    c.monthly(c.usd(int64(math.Round(tokensSaved)))),
		SaveTokens: int64(math.Round(tokensSaved)),
		Evidence:   lines,
		Command:    "meter context " + cands[0].s.ID,
	}}
}

// formatContextRatio 与 codeburn 一致：超过 1000 倍显示 1000+。
func formatContextRatio(ratio float64) string {
	if ratio >= contextBloatRatioDisplayCap {
		return "1000+"
	}
	return fmt.Sprintf("%.1f", ratio)
}

// ---------------- cost-outliers ----------------

// detectCostOutliers：同一项目里成本远高于同类会话均值的离群会话。
// 已由 low-worth / context-heavy 报过的会话不再重复报。
func detectCostOutliers(c *detectCtx) []Finding {
	sessions := c.costSessions()
	lowWorth := map[string]bool{}
	for _, cand := range findLowWorthCandidates(sessions) {
		lowWorth[cand.s.ID] = true
	}
	contextIDs := map[string]bool{}
	for _, cd := range findContextBloatCandidates(sessions, lowWorth) {
		contextIDs[cd.s.ID] = true
	}
	youngFirst := youngProjectFirstSessions(sessions)

	byProject := map[string][]*costSession{}
	for _, s := range sessions {
		if !s.userStarted() || s.Cost <= 0 {
			continue
		}
		byProject[s.Project] = append(byProject[s.Project], s)
	}

	type outlier struct {
		s        *costSession
		avg      float64
		ratio    float64
		tokenExcess int64
	}
	outliers := []outlier{}
	usedEstimated := false
	for _, list := range byProject {
		exact := []*costSession{}
		for _, s := range list {
			if s.EstCost == 0 {
				exact = append(exact, s)
			}
		}
		use := list
		fellBack := false
		if len(exact) >= minSessionsForOutlier {
			use = exact
		} else if len(exact) < len(list) {
			fellBack = true
		}
		if len(use) < minSessionsForOutlier {
			continue
		}
		var totalCost float64
		var totalTokens int64
		for _, s := range use {
			totalCost += s.Cost
			totalTokens += s.totalTokens()
		}
		for _, s := range use {
			n := len(use) - 1
			if n <= 0 {
				continue
			}
			avgCost := (totalCost - s.Cost) / float64(n)
			if avgCost <= 0 {
				continue
			}
			ratio := s.Cost / avgCost
			if ratio <= sessionOutlierMultiplier || s.Cost < minSessionOutlierCostUSD {
				continue
			}
			if lowWorth[s.ID] || contextIDs[s.ID] || youngFirst[s.ID] {
				continue
			}
			if fellBack {
				usedEstimated = true
			}
			avgTokens := float64(totalTokens-s.totalTokens()) / float64(n)
			outliers = append(outliers, outlier{
				s: s, avg: avgCost, ratio: ratio,
				tokenExcess: int64(math.Max(0, float64(s.totalTokens())-avgTokens)),
			})
		}
	}
	if len(outliers) == 0 {
		return nil
	}
	sort.SliceStable(outliers, func(i, j int) bool {
		if outliers[i].s.Cost != outliers[j].s.Cost {
			return outliers[i].s.Cost > outliers[j].s.Cost
		}
		return outliers[i].s.ID < outliers[j].s.ID
	})
	preview := outliers
	if len(preview) > sessionOutlierPreview {
		preview = preview[:sessionOutlierPreview]
	}
	lines := []string{}
	var tokensSaved int64
	var totalExcessCost float64
	for _, o := range outliers {
		tokensSaved += o.tokenExcess
		totalExcessCost += math.Max(0, o.s.Cost-o.avg)
	}
	for _, o := range preview {
		lines = append(lines, fmt.Sprintf("%s/%s：%s（是同项目均值的 %.1f 倍）",
			o.s.Project, shortID(o.s.ID), moneyUSD(o.s.Cost), o.ratio))
	}
	impact := ImpactMedium
	if len(outliers) >= 3 || totalExcessCost >= 10 {
		impact = ImpactHigh
	}
	basis := BasisMeasured
	if usedEstimated {
		basis = BasisEstimated
	}
	return []Finding{{
		ID:         "cost-outliers",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      basis,
		Title:      fmt.Sprintf("%d 条会话的成本远超同项目平均水平", len(outliers)),
		Desc: fmt.Sprintf("这些会话的成本超过同项目其它会话均值的 %d 倍：%s。"+
			"通常来自过宽的提示、跑飞的循环，或该拆成多条小会话的大活。下次先给出最小可行计划，收窄范围，跑通第一版就停下来复核。",
			sessionOutlierMultiplier, strings.Join(lines, "；")),
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Evidence:   lines,
		Command:    "meter context " + outliers[0].s.ID,
	}}
}

// youngProjectFirstSessions 返回「会话数不足 6 条的项目」里最早的一条会话，
// 这类会话的基线还没建立，不适合当离群值。
func youngProjectFirstSessions(sessions []*costSession) map[string]bool {
	byProject := map[string][]*costSession{}
	for _, s := range sessions {
		if !s.userStarted() || s.Cost <= 0 {
			continue
		}
		byProject[s.Project] = append(byProject[s.Project], s)
	}
	out := map[string]bool{}
	for _, list := range byProject {
		if len(list) >= youngProjectSessionLimit {
			continue
		}
		var first *costSession
		for _, s := range list {
			if first == nil || s.Start.Before(first.Start) {
				first = s
			}
		}
		if first != nil {
			out[first.ID] = true
		}
	}
	return out
}

// ---------------- low-cache-hit-sessions ----------------

// detectLowCacheHitSessions：缓存命中率低于 80% 的会话。
func detectLowCacheHitSessions(c *detectCtx) []Finding {
	type cand struct {
		s        *costSession
		hit      float64
		total    int64
		missed   float64
	}
	cands := []cand{}
	for _, s := range c.costSessions() {
		if !s.userStarted() {
			continue
		}
		if s.CacheRead+s.CacheWrite == 0 {
			continue
		}
		if s.ApiCalls < lowCacheHitMinCalls {
			continue
		}
		total := s.Input + s.CacheRead + s.CacheWrite
		if total < lowCacheHitMinInputTokens {
			continue
		}
		hit := float64(s.CacheRead) / float64(total) * 100
		if hit >= lowCacheHitTargetPercent {
			continue
		}
		missed := float64(total)*lowCacheHitTargetPercent/100 - float64(s.CacheRead)
		cands = append(cands, cand{s: s, hit: hit, total: total, missed: missed})
	}
	if len(cands) == 0 {
		return nil
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].missed != cands[j].missed {
			return cands[i].missed > cands[j].missed
		}
		return cands[i].s.ID < cands[j].s.ID
	})
	preview := cands
	if len(preview) > lowCacheHitPreview {
		preview = preview[:lowCacheHitPreview]
	}
	lines := []string{}
	var missedSum float64
	for _, cd := range cands {
		missedSum += cd.missed
	}
	for _, cd := range preview {
		lines = append(lines, fmt.Sprintf("%s/%s：%s 输入里只有 %.1f%% 命中缓存",
			cd.s.Project, shortID(cd.s.ID), humanTokens(cd.total), cd.hit))
	}
	tokensSaved := int64(math.Round(missedSum * (1 - cacheReadDiscount)))
	impact := ImpactMedium
	if len(cands) >= 3 || tokensSaved >= contextBloatHighInputTokens {
		impact = ImpactHigh
	}
	return []Finding{{
		ID:         "low-cache-hit-sessions",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Title:      fmt.Sprintf("%d 条会话的缓存命中率偏低", len(cands)),
		Desc: fmt.Sprintf("这些会话从提示缓存里读到的输入不足 %d%%：%s。健康的 agent 会话通常在 %d%% 以上。"+
			"命中率低一般是会话中途换了模型或工具、改了指令文件，或停顿太久让缓存过期，导致整段前缀重新计费。",
			lowCacheHitTargetPercent, strings.Join(lines, "；"), lowCacheHitTargetPercent),
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Evidence:   lines,
		Command:    "保持单会话单模型；改了指令文件或 MCP 配置后新开一条会话，而不是接着旧的继续。",
	}}
}

// ---------------- one-hour-cache-unused ----------------

// detectOneHourCacheUnused：写了 1 小时缓存，但下一次请求没等到 5 分钟以上的
// 停顿，多付的 60% 一点用没有。
func detectOneHourCacheUnused(c *detectCtx) []Finding {
	x := c.idx
	if x == nil {
		return nil
	}
	type write struct {
		session string
		tokens  int64
		premium float64
		nextGap *time.Duration
		wasted  bool
	}
	writes := []write{}
	for _, sid := range x.order {
		sc := x.sessions[sid]
		type call struct {
			e  *model.Event
			ts time.Time
		}
		byModel := map[string][]call{}
		for _, i := range sc.eventIdx {
			e := &x.events[i]
			if e.CacheWrite1h <= 0 {
				continue
			}
			byModel[e.Model] = append(byModel[e.Model], call{e: e, ts: e.Time})
		}
		for _, timeline := range byModel {
			sort.SliceStable(timeline, func(i, j int) bool { return timeline[i].ts.Before(timeline[j].ts) })
			var firstPauseAfter *time.Duration
			for i := len(timeline) - 1; i >= 0; i-- {
				c := timeline[i]
				if c.e.CacheWrite1h > 0 {
					if premium := oneHourPremiumUSD(*c.e); premium > 0 {
						w := write{session: sid, tokens: c.e.CacheWrite1h, premium: premium}
						if i+1 < len(timeline) {
							g := timeline[i+1].ts.Sub(c.ts)
							w.nextGap = &g
						}
						w.wasted = firstPauseAfter == nil || *firstPauseAfter > oneHourTTL
						writes = append(writes, w)
					}
				}
				if i > 0 {
					gap := c.ts.Sub(timeline[i-1].ts)
					if gap > fiveMinuteTTL {
						g := gap
						firstPauseAfter = &g
					}
				}
			}
		}
	}
	wasted := []write{}
	var savingsUSD float64
	var tokensSaved, allTokens int64
	for _, w := range writes {
		allTokens += w.tokens
		if !w.wasted {
			continue
		}
		wasted = append(wasted, w)
		savingsUSD += w.premium
		tokensSaved += w.tokens
	}
	if savingsUSD < oneHourMinUSD {
		return nil
	}
	sessions := map[string]bool{}
	gaps := []time.Duration{}
	for _, w := range wasted {
		sessions[w.session] = true
		if w.nextGap != nil {
			gaps = append(gaps, *w.nextGap)
		}
	}
	sort.Slice(gaps, func(i, j int) bool { return gaps[i] < gaps[j] })
	typical := ""
	if len(gaps) > 0 {
		typical = " 下一次请求通常出现在 " + formatGap(gaps[len(gaps)/2]) + " 之后。"
	}
	impact := ImpactLow
	if savingsUSD > oneHourHighUSD {
		impact = ImpactHigh
	} else if savingsUSD > oneHourMediumUSD {
		impact = ImpactMedium
	}
	share := 0
	if allTokens > 0 {
		share = int(math.Round(float64(tokensSaved) / float64(allTokens) * 100))
	}
	return []Finding{{
		ID:         "one-hour-cache-unused",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisMeasured,
		Title:      fmt.Sprintf("%d 次 1 小时缓存写，下一次请求根本用不上", len(wasted)),
		Desc: fmt.Sprintf("1 小时缓存写比 5 分钟档贵 60%%，只有会话在 5 分钟到 1 小时之间回来才划算。"+
			"%d 次写入分布在 %d 条会话里（占 1 小时写 token 的 %d%%），之后都没有这样的停顿，多付的 60%% 白花了。%s"+
			"订阅账号上这部分计入额度而不是账单。",
			len(wasted), len(sessions), share, typical),
		SaveUSD:    c.monthly(savingsUSD),
		SaveTokens: tokensSaved,
		Evidence:   []string{fmt.Sprintf("1 小时写溢价合计 %s", moneyUSD(savingsUSD))},
		Command:    "让快节奏/脚本化的会话保持 5 分钟内连续请求，让 5 分钟缓存覆盖它们；只有真正会停顿的会话才值得 1 小时档。",
	}}
}

// oneHourPremiumUSD 用同一价目表算 1 小时档相对 5 分钟档的溢价。
func oneHourPremiumUSD(e model.Event) float64 {
	if e.CostBasis == "recorded" {
		return 0
	}
	billed := func(h int64) (float64, bool) {
		return pricing.CostEx(e.Model, e.Input, 0, e.CacheRead, e.CacheWrite, pricing.Opts{
			Speed: e.Speed, CacheWrite1h: h, Tool: e.Tool, Discount: true,
		})
	}
	withHour, ok1 := billed(e.CacheWrite1h)
	without, ok2 := billed(0)
	if !ok1 || !ok2 {
		return 0
	}
	return withHour - without
}

func formatGap(d time.Duration) string {
	if d < time.Minute {
		return fmt.Sprintf("%d 秒", int(math.Round(d.Seconds())))
	}
	return fmt.Sprintf("%.1f 分钟", d.Minutes())
}

// ---------------- claude-md-too-long ----------------

// detectBloatedClaudeMD：CLAUDE.md（含 @import）展开后超过 200 行。
func detectBloatedClaudeMD(c *detectCtx) []Finding {
	type bloated struct {
		path  string
		lines int
	}
	list := []bloated{}
	seen := map[string]bool{}
	for path, lines := range c.in.Setup.ClaudeMDSize {
		if seen[path] || lines <= claudeMDHealthyLines {
			continue
		}
		seen[path] = true
		list = append(list, bloated{path: path, lines: lines})
	}
	if len(list) == 0 {
		return nil
	}
	sort.SliceStable(list, func(i, j int) bool {
		if list[i].lines != list[j].lines {
			return list[i].lines > list[j].lines
		}
		return list[i].path < list[j].path
	})
	var extra int64
	for _, b := range list {
		extra += int64(b.lines - claudeMDHealthyLines)
	}
	tokensSaved := extra * claudeMDTokensPerLine
	preview := list
	if len(preview) > topItemsPreview {
		preview = preview[:topItemsPreview]
	}
	lines := []string{}
	for _, b := range preview {
		lines = append(lines, fmt.Sprintf("%s（展开 %d 行）", shortHomePath(c.in.Setup.Home, b.path), b.lines))
	}
	impact := ImpactMedium
	if list[0].lines > claudeMDHighThreshold {
		impact = ImpactHigh
	}
	return []Finding{{
		ID:         "claude-md-too-long",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Title:      "CLAUDE.md 太长了",
		Desc: fmt.Sprintf("%s。CLAUDE.md 连同所有 @import 的文件都会进每一次 API 调用。"+
			"压到 %d 行以内，每次调用大约能省 %s token。",
			strings.Join(lines, "、"), claudeMDHealthyLines, humanTokens(tokensSaved)),
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Evidence:   lines,
		Command:    fmt.Sprintf("通读 CLAUDE.md 和所有 @import 的文件，把展开内容压到 %d 行以内；删掉模型自己能看懂的，只留规则、坑和非显然的约定。", claudeMDHealthyLines),
	}}
}

// shortHomePath 把 home 前缀换成 ~，避免把绝对路径整个打出来。
func shortHomePath(home, p string) string {
	if home != "" {
		if rel, err := filepath.Rel(home, p); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.Join("~", rel)
		}
	}
	return p
}

// ---------------- bash-output-cap ----------------

// detectBashOutputCap：shell 输出上限设得太大（或没设，默认 30K 字符）。
func detectBashOutputCap(c *detectCtx) []Finding {
	configured := -1
	if v, ok := c.in.Setup.Env["BASH_MAX_OUTPUT_LENGTH"]; ok {
		configured = parseIntSafe(v)
	}
	if configured >= 0 && configured <= bashRecommendedLimit {
		return nil
	}
	limit := bashDefaultLimit
	if configured > 0 {
		limit = configured
	}
	extraChars := int64(limit - bashRecommendedLimit)
	tokensSaved := int64(math.Round(float64(extraChars) * bashTokensPerChar))
	f := Finding{
		ID:         "bash-output-cap",
		Class:      ClassNudge,
		Impact:     ImpactMedium,
		Basis:      BasisEstimated,
		Title:      "把 bash 输出上限调小",
		Desc: fmt.Sprintf("当前 bash 输出上限是 %dK 字符（%s）。大多数输出 %dK 以内就够。"+
			"多出来的约 %s token 是纯噪音，每次 bash 调用都要付一遍。",
			limit/1000, map[bool]string{true: "已配置", false: "默认值"}[configured > 0],
			bashRecommendedLimit/1000, humanTokens(tokensSaved)),
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Command:    fmt.Sprintf("export BASH_MAX_OUTPUT_LENGTH=%d", bashRecommendedLimit),
	}
	// 有 shell rc 文件时直接追加（幂等 marker）。
	for _, rc := range []string{".zshrc", ".bashrc", ".bash_profile", ".profile"} {
		p := filepath.Join(c.in.Setup.Home, rc)
		if fileExists(p) {
			f.Class = ClassFix
			f.Plan = &Plan{
				Summary: "在 ~/" + rc + " 追加 BASH_MAX_OUTPUT_LENGTH",
				Edits: []Edit{{
					Kind: EditAppendBlock, Path: p, Marker: "meter:optimize:bash-output-cap",
					Block: fmt.Sprintf("# meter:optimize:bash-output-cap\nexport BASH_MAX_OUTPUT_LENGTH=%d\n", bashRecommendedLimit),
				}},
			}
			break
		}
	}
	return []Finding{f}
}

// ---------------- idle-compaction-blocked ----------------

// detectIdleCompactionBlocked：自动压缩窗口 ≤ 空闲压缩阈值，空闲压缩永远
// 触发不了，上下文只能靠手动清理。
//
// codeburn 的成立条件比 Meter 早期版本严格得多：必须真的在用 1 小时缓存、
// CLI 版本支持空闲压缩、相关开关没有被关掉、窗口在合法区间内。
func detectIdleCompactionBlocked(c *detectCtx) []Finding {
	x := c.idx
	if x == nil {
		return nil
	}
	onOneHour := false
	modernVersion := false
	for i := range x.events {
		e := &x.events[i]
		if e.CacheWrite1h > 0 {
			onOneHour = true
		}
		if e.Version != "" && !versionPredates(e.Version, idleCompactMinVersion) && parseSemver(e.Version) != nil {
			modernVersion = true
		}
	}
	if !onOneHour || !modernVersion {
		return nil
	}
	if v, ok := c.in.Setup.SettingsMap["idleCompaction"]; ok {
		if b, isBool := v.(bool); isBool && !b {
			return nil
		}
	}
	if v, ok := c.in.Setup.SettingsMap["autoCompactEnabled"]; ok {
		if b, isBool := v.(bool); isBool && !b {
			return nil
		}
	}
	if v, ok := c.in.Setup.Env["DISABLE_AUTO_COMPACT"]; ok && !isEnvFalse(v) {
		return nil
	}

	window, windowFrom := 0, ""
	if v, ok := c.in.Setup.Env[autoCompactWindowVar]; ok {
		if n := parseAutoCompactWindow(v); n > 0 {
			window, windowFrom = n, autoCompactWindowVar+"="+v
		}
	}
	if window == 0 {
		if v, ok := c.in.Setup.SettingsMap["autoCompactWindow"]; ok {
			if n := parseAutoCompactWindow(fmt.Sprint(v)); n > 0 {
				window, windowFrom = n, fmt.Sprintf("\"autoCompactWindow\": %v", v)
			}
		}
	}
	if window == 0 {
		return nil
	}

	threshold := idleCompactDefaultMinTokens
	thresholdSet := false
	if v, ok := c.in.Setup.Env[idleCompactMinTokensVar]; ok {
		if n := parseIntSafe(v); n > 0 {
			threshold = n
			if threshold < idleCompactFloorTokens {
				threshold = idleCompactFloorTokens
			}
			thresholdSet = true
		}
	}
	if window > threshold {
		return nil
	}
	where := "默认值"
	if thresholdSet {
		where = fmt.Sprintf("%s=%d", idleCompactMinTokensVar, threshold)
	}
	return []Finding{{
		ID:         "idle-compaction-blocked",
		Class:      ClassNudge,
		Impact:     ImpactLow,
		Basis:      BasisEstimated,
		Title:      "自动压缩窗口挡住了空闲压缩",
		Desc: fmt.Sprintf("%s 在 %s token 就压缩，正好不高于 %s token 的空闲压缩阈值（%s）。"+
			"空闲压缩（Claude Code v%s 起默认开启）只在上下文达到该阈值后才运行，所以永远不会触发："+
			"会话放着一小时不动，缓存过期前没有被压缩，下一条消息会把整段上下文重新写进缓存。",
			windowFrom, humanTokens(int64(window)), humanTokens(int64(threshold)), where, idleCompactMinVersion),
		SaveUSD:    0,
		SaveTokens: 0,
		Command: fmt.Sprintf("在 settings.json 的 env 里设 \"%s\": \"%d\"，把空闲压缩阈值压到窗口之下。",
			idleCompactMinTokensVar, idleCompactFloorTokens),
	}}
}

// parseAutoCompactWindow 解析 "150k" / "150000" 这类写法；越界返回 0。
func parseAutoCompactWindow(v string) int {
	v = strings.TrimSpace(strings.ToLower(v))
	mult := 1
	if strings.HasSuffix(v, "k") {
		mult = 1000
		v = strings.TrimSuffix(v, "k")
	}
	n := parseIntSafe(v)
	if n <= 0 {
		return 0
	}
	n *= mult
	if n < idleCompactFloorTokens || n > autoCompactWindowMaxTokens {
		return 0
	}
	return n
}

// isEnvFalse 判断一个布尔型环境变量是否被显式关掉。
func isEnvFalse(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "0", "false", "no", "off":
		return true
	}
	return false
}

// ---------------- 小工具（与 codeburn 共用） ----------------

func moneyUSD(v float64) string { return fmt.Sprintf("$%.2f", v) }

// mcpServerEntry 从配置文件的 mcpServers 里取某个 server 的原始定义。
func mcpServerEntry(file, name string) (json.RawMessage, bool) {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil, false
	}
	var doc struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return nil, false
	}
	raw, ok := doc.MCPServers[name]
	return raw, ok
}

// versionPredates 判断 v 是否早于 reference；任一方不可解析时返回 false
// （与 codeburn 一致：解析不了就不下结论）。
func versionPredates(v, reference string) bool {
	a, b := parseSemver(v), parseSemver(reference)
	if a == nil || b == nil {
		return false
	}
	for i := 0; i < 3; i++ {
		if a[i] != b[i] {
			return a[i] < b[i]
		}
	}
	return false
}

// parseSemver 取版本号的前三段数字；不足三段或含非数字时返回 nil。
func parseSemver(v string) []int {
	v = strings.TrimSpace(v)
	if v == "" {
		return nil
	}
	parts := strings.SplitN(v, ".", 4)
	out := make([]int, 3)
	for i := 0; i < 3; i++ {
		if i >= len(parts) {
			return nil
		}
		digits := parts[i]
		end := 0
		for end < len(digits) && digits[end] >= '0' && digits[end] <= '9' {
			end++
		}
		if end == 0 {
			return nil
		}
		n := 0
		for _, ch := range digits[:end] {
			n = n*10 + int(ch-'0')
		}
		out[i] = n
	}
	return out
}
