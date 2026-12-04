package optimize

import (
	"bufio"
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

// Input 是一次检测所需的全部材料。
type Input struct {
	Events []model.Event
	Setup  Setup
	// ProjectDirs 是本周期出现过的 cwd，用于项目级配置检查。
	ProjectDirs []string
	// SkillUsage 是 ~/.claude.json 里 skillUsage 的计数。
	SkillUsage map[string]int
	// Now 是扫描基准时间。
	Now time.Time
	// PeriodStart 是扫描周期起点，用于复跑趋势的基线窗口。零值时按
	// now−30 天处理（codeburn DEFAULT_TREND_PERIOD_DAYS）。
	PeriodStart time.Time
	// Window 是周期长度，用于把节省额折算成月度金额。
	Window time.Duration
}

// session 是检测器用的会话视图。
type session struct {
	ID        string
	Tool      string
	Project   string
	CWD       string
	Start     time.Time
	End       time.Time
	Cost      float64
	Input     int64
	Output    int64
	CacheRead int64
	CacheWrite int64
	Tools     map[string]int
	Bash      []string
	Files     []string
	Edits     int
	Reads     int
	Errors    int
	Retries   int
	Sidechain bool
	Commits   int
}

// Detectors 返回全部检测器的结果，已按影响排序。
func Detectors(in Input) []Finding {
	sessions := buildSessions(in.Events)
	rate := blendedUSDPerToken(in.Events)
	ctx := &detectCtx{in: in, sessions: sessions, rate: rate, used: newUsageIndex(in.Events), idx: buildContextIndex(in.Events)}

	out := []Finding{}
	// 顺序即 codeburn 的检测器顺序：会话级聚合先算，配置类后算，
	// 保证「同一笔钱只算一次」的排除集合已经就绪。
	for _, d := range []func(*detectCtx) []Finding{
		detectWarmupHeavy,
		detectReadEditRatio,
		detectJunkReads,
		detectDuplicateReads,
		detectUnusedMCP,
		detectMCPLowCoverage,
		detectMCPProjectScope,
		detectMCPDeferralOff,
		detectMCPAlwaysLoadHygiene,
		detectMCPDeferThreshold,
		detectRetryHeavyCapabilities,
		detectLowWorthSessions,
		detectContextHeavySessions,
		detectCostOutliers,
		detectLowCacheHitSessions,
		detectFastModeBackground,
		detectLongContextPremium,
		detectOneHourCacheUnused,
		detectBloatedClaudeMD,
		detectBashOutputCap,
		detectRecurringContext,
		detectGhostDefinitions,
		detectIdleCompactionBlocked,
		detectUnpriced,
	} {
		out = append(out, d(ctx)...)
	}
	// 与 codeburn 一致：先按紧迫度降序，再按 fix → nudge → keep 稳定排序。
	// 两趟稳定排序保证同档内保持紧迫度顺序。
	sort.SliceStable(out, func(i, j int) bool {
		return urgencyScore(out[i]) > urgencyScore(out[j])
	})
	sort.SliceStable(out, func(i, j int) bool {
		return classOrder(out[i].Class) < classOrder(out[j].Class)
	})
	return out
}

// urgencyScore 与 codeburn urgencyScore 一致：影响档位占一半权重，
// 节省 token（按 5M 归一）占另一半。只看影响档位会让「high + 0 token」
// 排在「medium + 上亿 token」前面，和 codeburn 的顺序不同。
func urgencyScore(f Finding) float64 {
	weight := 0.2
	switch f.Impact {
	case ImpactHigh:
		weight = 1
	case ImpactMedium:
		weight = 0.5
	}
	normalized := math.Min(1, float64(f.SaveTokens)/5_000_000)
	return weight*0.5 + normalized*0.5
}

func classOrder(c Class) int {
	switch c {
	case ClassFix:
		return 0
	case ClassNudge:
		return 1
	default:
		return 2
	}
}


type detectCtx struct {
	in       Input
	sessions []*session
	rate     float64
	used     *usageIndex
	// idx 是第二批检测器用的会话/轮次索引（含 MCP 清单与 skill）。
	idx *ctxIndex
}

func (c *detectCtx) usd(tokens int64) float64 { return float64(tokens) * c.rate }

// projectDir 返回第一个真实存在、且带 CLAUDE.md 的项目目录：往 CLAUDE.md
// 追加规则块时用它定位文件。都没有时退回第一个存在的 CWD。
func (c *detectCtx) projectDir() string {
	fallback := ""
	for _, s := range c.sessions {
		if s.CWD == "" || !fileExists(s.CWD) {
			continue
		}
		if fallback == "" {
			fallback = s.CWD
		}
		if fileExists(filepath.Join(s.CWD, "CLAUDE.md")) {
			return s.CWD
		}
	}
	return fallback
}

// monthly 把周期内的金额折算成 30 天金额。
func (c *detectCtx) monthly(v float64) float64 {
	days := c.in.Window.Hours() / 24
	if days <= 0 {
		days = 30
	}
	return v / days * 30
}

func buildSessions(events []model.Event) []*session {
	byID := map[string]*session{}
	order := []string{}
	for _, e := range events {
		id := e.SessionID
		if id == "" {
			id = e.ID
		}
		s, ok := byID[id]
		if !ok {
			s = &session{ID: id, Tool: e.Tool, Project: e.Project, CWD: e.CWD, Start: e.Time, End: e.Time, Tools: map[string]int{}}
			byID[id] = s
			order = append(order, id)
		}
		s.Cost += e.CostUSD
		s.Input += e.Input
		s.Output += e.Output
		s.CacheRead += e.CacheRead
		s.CacheWrite += e.CacheWrite
		s.Errors += e.ToolErrors
		if e.IsSidechain {
			s.Sidechain = true
		}
		if e.Time.Before(s.Start) {
			s.Start = e.Time
		}
		if e.Time.After(s.End) {
			s.End = e.Time
		}
		for _, t := range e.Tools {
			s.Tools[t]++
			switch t {
			case "Read", "read", "read_file":
				s.Reads++
			case "Edit", "Write", "MultiEdit", "NotebookEdit", "apply_patch", "str_replace":
				s.Edits++
			}
		}
		for _, b := range e.Bash {
			s.Bash = append(s.Bash, b)
			if strings.Contains(b, "git commit") || strings.Contains(b, "git push") ||
				strings.Contains(b, "gh pr create") || strings.Contains(b, "gh pr merge") {
				s.Commits++
			}
		}
		s.Files = append(s.Files, e.Files...)
	}
	out := make([]*session, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out
}

// blendedUSDPerToken 用本期真实数据算「未命中缓存的输入」单价。
// 缓存读只有普通输入的十分之一，直接按总 token 平均会把单价压得极低，
// 让「省下 N token」的金额失真。这里按缓存读 0.1 折算后求单价，
// 并夹在 [$0.5/M, $30/M] 之间，避免极端样本带偏估算。
func blendedUSDPerToken(events []model.Event) float64 {
	var cost float64
	var weighted float64
	for _, e := range events {
		cost += e.CostUSD
		weighted += float64(e.Input+e.Output+e.CacheWrite) + float64(e.CacheRead)*0.1
	}
	if weighted > 0 && cost > 0 {
		r := cost / weighted
		if r > 0.5e-6 && r < 30e-6 {
			return r
		}
	}
	return 3.0 / 1e6
}

// usageIndex 用来判断一个 skill/agent/command 名字是否在任何会话里出现过。
// 只读事件对应的源文件，命中即停，避免全量读取。
type usageIndex struct {
	files []string
	cache map[string]bool
	scanned map[string]string
}

func newUsageIndex(events []model.Event) *usageIndex {
	seen := map[string]bool{}
	files := []string{}
	for _, e := range events {
		if e.SourceFile == "" || seen[e.SourceFile] {
			continue
		}
		seen[e.SourceFile] = true
		files = append(files, e.SourceFile)
		if len(files) >= 400 {
			break
		}
	}
	return &usageIndex{files: files, cache: map[string]bool{}, scanned: map[string]string{}}
}

// Used 判断名字是否在会话转录里出现过。找不到源文件时返回 (false, false) 表示不可判定。
func (u *usageIndex) Used(name string) (bool, bool) {
	if name == "" {
		return false, false
	}
	if v, ok := u.cache[name]; ok {
		return v, true
	}
	scannedAny := false
	needle := strings.ToLower(name)
	for _, f := range u.files {
		text, ok := u.scanned[f]
		if !ok {
			text = readTextLimited(f, 4<<20)
			u.scanned[f] = text
		}
		if text == "" {
			continue
		}
		scannedAny = true
		if strings.Contains(strings.ToLower(text), needle) {
			u.cache[name] = true
			return true, true
		}
	}
	if !scannedAny {
		return false, false
	}
	u.cache[name] = false
	return false, true
}

func readTextLimited(path string, limit int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || info.Size() > limit {
		return ""
	}
	var sb strings.Builder
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		sb.WriteString(sc.Text())
		sb.WriteByte('\n')
	}
	return sb.String()
}

// ---------------- 检测器 ----------------

// detectUnusedMCP：声明了但本期一次都没调用的 MCP server。
// detectMCPDeferral：装了 MCP 但没开工具检索延迟加载（ENABLE_TOOL_SEARCH）。
// detectMCPCoverage：MCP 装了多个，但调用集中在一个，其余几乎不用。
// detectGhostSkills：skills/agents/commands 里存在但从未被引用。
// detectBashOutputCap：shell 输出没有上限。
// 读:写比例检测的阈值，与 codeburn detectLowReadEditRatio 一致。
const (
	minEditsForRatio       = 10
	healthyReadEditRatio   = 4
	lowRatioHighThreshold  = 2
	lowRatioMediumThreshold = 3
	avgTokensPerRead       = 600
)

// detectReadEditRatio：读得比写得少，说明在盲改。
//
// 判定口径逐条对齐 codeburn：读 = Read/Grep/Glob + 只读型 shell（rg/cat/
// git log…），写 = Edit/NotebookEdit（不含 Write——新建文件前本来就无可读）。
// 最近 48 小时的编辑数够样本时再看趋势：比例已经健康 → resolved（不报）；
// 比例降到基线的一半以下 → improving。
func detectReadEditRatio(c *detectCtx) []Finding {
	reads, edits, recentReads, recentEdits := 0, 0, 0, 0
	for _, e := range c.in.Events {
		recent := isRecent(e.Time, c.in.Now)
		for _, t := range e.Tools {
			switch {
			case isRatioReadTool(t):
				reads++
				if recent {
					recentReads++
				}
			case isRatioEditTool(t):
				edits++
				if recent {
					recentEdits++
				}
			}
		}
		for _, cmd := range e.Bash {
			if isReadShapedBashCommand(cmd) {
				reads++
				if recent {
					recentReads++
				}
			}
		}
	}
	if edits < minEditsForRatio {
		return nil
	}
	ratio := float64(reads) / float64(edits)
	if ratio >= healthyReadEditRatio {
		return nil
	}
	trend := TrendActive
	if recentEdits >= minEditsForRatio {
		recentRatio := float64(recentReads) / float64(recentEdits)
		if recentRatio >= healthyReadEditRatio {
			return nil // 最近 48 小时已经健康：问题已解决，不再报
		}
		if recentRatio > ratio/improvingThreshold {
			trend = TrendImproving
		}
	}
	impact := ImpactLow
	switch {
	case ratio < lowRatioHighThreshold:
		impact = ImpactHigh
	case ratio < lowRatioMediumThreshold:
		impact = ImpactMedium
	}
	extra := int(math.Round(float64(edits)*healthyReadEditRatio)) - reads
	if extra < 0 {
		extra = 0
	}
	tokensSaved := int64(extra) * avgTokensPerRead

	f := Finding{
		ID:         "read-edit-ratio",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Trend:      trend,
		Title:      fmt.Sprintf("写多于读：读:写 = %.1f:1（%d 次读 / %d 次写）", ratio, reads, edits),
		Desc: fmt.Sprintf("健康的比例是每次编辑前至少读 %d 次。没读就改会带来返工和重复尝试。"+
			"在 CLAUDE.md 里写明：改任何文件前先读它，改函数前先 grep 所有调用方。", healthyReadEditRatio),
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Evidence:   []string{fmt.Sprintf("Read/Grep/Glob %d 次 · Edit %d 次 · 健康线 %d:1", reads, edits, healthyReadEditRatio)},
	}
	// codeburn 把这条归为 fix（可往 CLAUDE.md 追加规则块）；找不到项目目录时
	// 仍是 nudge。
	dir := ""
	for _, s := range c.sessions {
		if s.CWD != "" && fileExists(s.CWD) {
			dir = s.CWD
			break
		}
	}
	if dir != "" {
		md := filepath.Join(dir, "CLAUDE.md")
		f.Class = ClassFix
		f.Plan = &Plan{
			Summary: "在 " + md + " 追加「先读后改」规则块",
			Edits: []Edit{{
				Kind: EditAppendBlock, Path: md, Marker: "meter:optimize:read-edit-ratio",
				Block: "\n<!-- meter:optimize:read-edit-ratio -->\n## 先读后改\n\n" +
					"- 编辑任何文件前先读它；改函数前先 grep 出所有调用方。\n" +
					"- 先调研再动手，不要边猜边改。\n" +
					"<!-- /meter:optimize:read-edit-ratio -->\n",
			}},
		}
	}
	return []Finding{f}
}

// 生成目录读取的阈值，与 codeburn detectJunkReads 一致。
const (
	minJunkReadsToFlag    = 3
	junkReadsHighThreshold = 20
	junkReadsMediumThreshold = 5
	topItemsPreview       = 3
)

// detectJunkReads：读到了 node_modules / dist / .git 之类的生成目录。
func detectJunkReads(c *detectCtx) []Finding {
	dirCounts := map[string]int{}
	total, recent := 0, 0
	hasRecent := false
	for _, e := range c.in.Events {
		isRec := isRecent(e.Time, c.in.Now)
		if isRec {
			hasRecent = true
		}
		for _, f := range e.ReadFiles {
			if !isJunkPath(f) {
				continue
			}
			total++
			if isRec {
				recent++
			}
			if d := junkDirOf(f); d != "" {
				dirCounts[d]++
			}
		}
	}
	if total < minJunkReadsToFlag {
		return nil
	}
	trend := sessionTrend(recent, total, c.in.PeriodStart, c.in.Now, hasRecent)
	if trend == "resolved" {
		return nil
	}
	type kv struct {
		dir string
		n   int
	}
	sorted := make([]kv, 0, len(dirCounts))
	for d, n := range dirCounts {
		sorted = append(sorted, kv{d, n})
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].n != sorted[j].n {
			return sorted[i].n > sorted[j].n
		}
		return sorted[i].dir < sorted[j].dir
	})
	preview := sorted
	if len(preview) > topItemsPreview {
		preview = preview[:topItemsPreview]
	}
	lines := make([]string, 0, len(preview))
	detected := make([]string, 0, len(sorted))
	for _, it := range sorted {
		detected = append(detected, it.dir)
	}
	for _, it := range preview {
		lines = append(lines, fmt.Sprintf("%s/ (%d 次)", it.dir, it.n))
	}
	// codeburn 会在建议文本里补齐几个常见目录，让规则一次覆盖到位。
	common := []string{"node_modules", ".git", "dist", "__pycache__"}
	have := map[string]bool{}
	for _, d := range detected {
		have[d] = true
	}
	dirsToAvoid := append([]string(nil), detected...)
	for _, d := range common {
		if len(dirsToAvoid) >= 6 {
			break
		}
		if !have[d] {
			dirsToAvoid = append(dirsToAvoid, d)
		}
	}
	impact := ImpactLow
	switch {
	case total > junkReadsHighThreshold:
		impact = ImpactHigh
	case total > junkReadsMediumThreshold:
		impact = ImpactMedium
	}
	tokensSaved := int64(total) * avgTokensPerRead
	f := Finding{
		ID:         "build-folder-reads",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Trend:      trend,
		Title:      fmt.Sprintf("%d 次读取落在生成目录里", total),
		Desc: "读进了 " + strings.Join(lines, "、") + "。这些是生成物/依赖目录，不是你的代码，却会成倍放大上下文。" +
			"在 CLAUDE.md 里明确禁止读取这些目录。",
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Evidence:   []string{"禁止读取：" + strings.Join(dirsToAvoid, ", ")},
	}
	if dir := c.projectDir(); dir != "" {
		md := filepath.Join(dir, "CLAUDE.md")
		f.Class = ClassFix
		f.Plan = &Plan{
			Summary: "在 " + md + " 追加「不要读生成目录」规则块",
			Edits: []Edit{{
				Kind: EditAppendBlock, Path: md, Marker: "meter:optimize:build-folder-reads",
				Block: "\n<!-- meter:optimize:build-folder-reads -->\n" +
					"除非我明确要求，不要读取或搜索这些目录下的文件：" + strings.Join(dirsToAvoid, ", ") + "。\n" +
					"<!-- /meter:optimize:build-folder-reads -->\n",
			}},
		}
	}
	return []Finding{f}
}

// 重复读取的阈值，与 codeburn detectDuplicateReads 一致。
const (
	minDuplicateReadsToFlag       = 5
	duplicateReadsHighThreshold   = 30
	duplicateReadsMediumThreshold = 10
)

// detectDuplicateReads：同一会话里同一个文件被反复读取。
//
// 与 codeburn 一致：子会话重读父会话读过的文件不算重复（子代理从空上下文
// 起步，本来就得重读），所以先剔除 sidechain。
func detectDuplicateReads(c *detectCtx) []Finding {
	type entry struct{ count, recent int }
	sessionFiles := map[string]map[string]*entry{}
	sessionOrder := []string{}
	for _, e := range c.in.Events {
		if e.IsSidechain {
			continue
		}
		sid := e.SessionID
		if sid == "" {
			sid = e.ID
		}
		key := e.Project + "\x00" + sid
		files := sessionFiles[key]
		if files == nil {
			files = map[string]*entry{}
			sessionFiles[key] = files
			sessionOrder = append(sessionOrder, key)
		}
		isRec := isRecent(e.Time, c.in.Now)
		for _, f := range e.ReadFiles {
			if isJunkPath(f) {
				continue
			}
			en := files[f]
			if en == nil {
				en = &entry{}
				files[f] = en
			}
			en.count++
			if isRec {
				en.recent++
			}
		}
	}
	total, recent := 0, 0
	fileDupes := map[string]int{}
	hasRecent := false
	for _, e := range c.in.Events {
		if isRecent(e.Time, c.in.Now) {
			hasRecent = true
			break
		}
	}
	for _, key := range sessionOrder {
		for file, en := range sessionFiles[key] {
			if en.count <= 1 {
				continue
			}
			extra := en.count - 1
			total += extra
			if en.recent > 1 {
				recent += en.recent - 1
			}
			fileDupes[filepath.Base(file)] += extra
		}
	}
	if total < minDuplicateReadsToFlag {
		return nil
	}
	trend := sessionTrend(recent, total, c.in.PeriodStart, c.in.Now, hasRecent)
	if trend == "resolved" {
		return nil
	}
	type kv struct {
		name string
		n    int
	}
	sorted := make([]kv, 0, len(fileDupes))
	for name, n := range fileDupes {
		sorted = append(sorted, kv{name, n})
	}
	sort.SliceStable(sorted, func(i, j int) bool {
		if sorted[i].n != sorted[j].n {
			return sorted[i].n > sorted[j].n
		}
		return sorted[i].name < sorted[j].name
	})
	preview := sorted
	if len(preview) > topItemsPreview {
		preview = preview[:topItemsPreview]
	}
	names := make([]string, 0, len(preview))
	for _, it := range preview {
		names = append(names, fmt.Sprintf("%s (%d 次)", it.name, it.n+1))
	}
	impact := ImpactLow
	switch {
	case total > duplicateReadsHighThreshold:
		impact = ImpactHigh
	case total > duplicateReadsMediumThreshold:
		impact = ImpactMedium
	}
	tokensSaved := int64(total) * avgTokensPerRead
	return []Finding{{
		ID:         "redundant-rereads",
		Class:      ClassNudge,
		Impact:     impact,
		Basis:      BasisEstimated,
		Trend:      trend,
		Title:      fmt.Sprintf("%d 次冗余重读（同一会话同一文件）", total),
		Desc:       "重复最多的文件：" + strings.Join(names, "、") + "。每次重读都把同样的内容再灌一遍上下文。在提示里直接指向精确位置（文件 + 行号 + 函数名）能避免反复读整份文件。",
		SaveUSD:    c.monthly(c.usd(tokensSaved)),
		SaveTokens: tokensSaved,
		Command:    "在提示里写：在 <file> 的第 <start>-<end> 行，看 <function> 函数。",
	}}
}

// detectUnpriced：有调用没匹配到价格。
func detectUnpriced(c *detectCtx) []Finding {
	unpriced := 0
	models := map[string]bool{}
	for _, e := range c.in.Events {
		if !e.Priced {
			unpriced++
			models[e.Model] = true
		}
	}
	if unpriced == 0 {
		return nil
	}
	names := make([]string, 0, len(models))
	for m := range models {
		names = append(names, m)
	}
	sort.Strings(names)
	return []Finding{{
		ID:         "unpriced",
		Class:      ClassNudge,
		Impact:     ImpactLow,
		Basis:      BasisMeasured,
		Title:      fmt.Sprintf("%d 次调用没有匹配到价格", unpriced),
		Desc:       "未知模型会被记为 $0，报表会低估成本。给这些模型补价格覆盖。",
		SaveUSD:    0,
		SaveTokens: 0,
		Command:    "meter price set <model> --input 3 --output 15",
		Evidence:   []string{strings.Join(names, "、")},
	}}
}

// ---------------- 小工具 ----------------

// planApplicable 确认计划里每处改动都真的能落地（文件存在、JSON 可解析、条目在）。
func planApplicable(p *Plan) bool {
	if p == nil || len(p.Edits) == 0 {
		return false
	}
	for _, e := range p.Edits {
		switch e.Kind {
		case EditArchiveFile:
			if !fileExists(e.Path) {
				return false
			}
		case EditAppendBlock:
			if !fileExists(e.Path) {
				return false
			}
		case EditSetSetting, EditRemoveMCPServer, EditMoveMCPServer:
			data, err := os.ReadFile(e.Path)
			if err != nil {
				return false
			}
			var doc map[string]any
			if json.Unmarshal(data, &doc) != nil {
				return false
			}
			if e.Kind == EditRemoveMCPServer || e.Kind == EditMoveMCPServer {
				servers, ok := doc["mcpServers"].(map[string]any)
				if !ok {
					return false
				}
				if _, ok := servers[e.Key]; !ok {
					return false
				}
			}
			if e.Kind == EditMoveMCPServer {
				if e.MoveTo == "" || !dirExists(filepath.Dir(e.MoveTo)) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}

func looksNoisy(cmd string) bool {
	lower := strings.ToLower(cmd)
	for _, p := range []string{"cat ", "less ", "tail -f", "npm install", "yarn install", "pnpm install",
		"go build", "go test ./...", "pytest", "cargo build", "docker logs", "kubectl logs",
		"git log", "find /", "ls -r", "tree "} {
		if strings.Contains(lower, p) {
			return !strings.Contains(lower, "| head") && !strings.Contains(lower, "| tail")
		}
	}
	return false
}

func shortID(id string) string {
	if len(id) <= 8 {
		return id
	}
	return id[:8]
}

func median(v []float64) float64 {
	if len(v) == 0 {
		return 0
	}
	cp := append([]float64(nil), v...)
	sort.Float64s(cp)
	return cp[len(cp)/2]
}

func humanTokens(v int64) string {
	switch {
	case v >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(v)/1e9)
	case v >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(v)/1e6)
	case v >= 1_000:
		return fmt.Sprintf("%.1fK", float64(v)/1e3)
	default:
		return fmt.Sprintf("%d", v)
	}
}

func parseIntSafe(s string) int {
	n := 0
	for _, r := range s {
		if r < '0' || r > '9' {
			break
		}
		n = n*10 + int(r-'0')
	}
	return n
}

// normalize 让价格表在检测里可用（避免未使用 import 时被误删）。
var _ = pricing.Normalize
