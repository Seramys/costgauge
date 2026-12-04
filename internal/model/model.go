package model

import (
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Event 是一次模型调用的最小计费单元。只包含元数据，不包含 prompt / 代码 / 回复。
type Event struct {
	ID         string    `json:"id"`
	Time       time.Time `json:"time"`
	Tool       string    `json:"tool"`
	Provider   string    `json:"provider"`
	Model      string    `json:"model"`
	Project    string    `json:"project"`
	CWD        string    `json:"cwd,omitempty"`
	SessionID  string    `json:"sessionId"`
	Input      int64     `json:"inputTokens"`
	Output     int64     `json:"outputTokens"`
	CacheRead  int64     `json:"cacheReadTokens"`
	CacheWrite int64     `json:"cacheWriteTokens"`
	CostUSD    float64   `json:"costUsd"`
	Priced     bool      `json:"priced"`
	Category   string    `json:"category"`
	Tools      []string  `json:"tools,omitempty"`
	Bash       []string  `json:"bash,omitempty"`
	Files      []string  `json:"files,omitempty"`
	// ReadFiles 只收「读取类工具」（Read / FileReadTool）的 file_path。
	// Files 混着编辑目标，判断「读到了生成目录」和「同一文件反复读」时必须
	// 区分开，否则把 Edit 的路径算成读取会虚报浪费（对齐 codeburn isReadTool）。
	ReadFiles []string `json:"readFiles,omitempty"`
	SourceFile string    `json:"sourceFile"`
	DeviceID   string    `json:"deviceId"`
	RecordedAt time.Time `json:"recordedAt,omitempty"`
	CostBasis  string    `json:"costBasis"` // recorded | calculated | estimated | included | unpriced

	// —— 计价维度（P0-2）——
	// Speed 是服务档位：""/"standard"、"fast"、"flex"、"ultrafast"。
	Speed string `json:"speed,omitempty"`
	// WebSearch 是本次调用触发的服务端 web search 次数（按次计费）。
	WebSearch int64 `json:"webSearchRequests,omitempty"`
	// CacheWrite1h 是 CacheWrite 中按 1 小时缓存价计费的部分。
	CacheWrite1h int64 `json:"cacheWrite1hTokens,omitempty"`
	// Reasoning 是推理 token。已并入 Output 的 provider 不再重复计入成本。
	Reasoning int64 `json:"reasoningTokens,omitempty"`
	// ListCostUSD 是订阅平价（未打折/未覆盖）的等价成本，用于算「订阅省了多少」。
	ListCostUSD float64 `json:"listCostUsd,omitempty"`
	// SavingsUSD 是本地模型相对付费基线的节省额（model-savings）。
	SavingsUSD float64 `json:"savingsUsd,omitempty"`

	// —— 归因维度（P1/P2）——
	// GitBranch 是本轮所在分支（逐 turn 采集，用于 by-branch / yield）。
	GitBranch string `json:"gitBranch,omitempty"`
	// IsSidechain 标记 subagent / 子会话，聚合总量时需折叠以免重复计入。
	IsSidechain     bool   `json:"isSidechain,omitempty"`
	ParentSessionID string `json:"parentSessionId,omitempty"`
	AgentType       string `json:"agentType,omitempty"`
	AgentID         string `json:"agentId,omitempty"`
	// PRRefs 是本轮关联的 PR 编号（如 "#123"）。
	PRRefs []string `json:"prRefs,omitempty"`
	// LocAdded / LocRemoved 是本轮代码增删行数（产出强度）。
	LocAdded   int64 `json:"locAdded,omitempty"`
	LocRemoved int64 `json:"locRemoved,omitempty"`
	// Interrupted / UserModified / ToolErrors 用于「一次成型 vs 反复重试」判定。
	Interrupted  bool `json:"interrupted,omitempty"`
	UserModified bool `json:"userModified,omitempty"`
	ToolErrors   int  `json:"toolErrors,omitempty"`
	// Billing 是计费模型分层：per-usage | seat | plan | included | unpriced。
	Billing string `json:"billing,omitempty"`
	// Identity 是账号身份指纹（hash + 展示名），用于多账号拆分。
	Identity string `json:"identity,omitempty"`
	// Retained 表示原始转录已删除但花费仍保留。
	Retained bool `json:"retained,omitempty"`
	// Route 是网关路由 id（如 orcarouter/fusion），与定价后的上游模型区分。
	Route string `json:"route,omitempty"`
	// Requests 是这条事件代表的请求数。云报表按天聚合时，一行等于多次调用；
	// 缺省为 0 时按 1 次调用计。
	Requests int `json:"requests,omitempty"`
	// AggregateOnly 标记「只作单独一行展示、默认不计入总额」的聚合源
	// （Vercel AI Gateway 的云端日报）：指向网关的本地工具已经记过同一批请求。
	AggregateOnly bool `json:"aggregateOnly,omitempty"`
	// Turn 是所属用户轮次序号（同一会话内递增），用于把多次 API 调用合成一轮。
	Turn int `json:"turn,omitempty"`
	// Title 是会话标题（Claude Code 的 custom-title），同一会话内重复，便于单文件可读。
	Title string `json:"title,omitempty"`

	// —— 上下文治理维度（与 codeburn optimize 对齐）——
	// MCPInventory 是会话里真正加载过的 MCP 工具全名（mcp__<server>__<tool>）。
	// 只来自 deferred_tools_delta 附件——它只在工具检索延迟加载生效时出现，
	// 所以「有清单」本身就是延迟加载开着的证据。挂在会话首条事件上。
	MCPInventory []string `json:"mcpInventory,omitempty"`
	// Skills 是本轮调用的 skill 名（Skill 工具的 input.skill）。
	Skills []string `json:"skills,omitempty"`
	// Version 是写出这条记录的 CLI 版本（如 2.1.330），用于判断
	// alwaysLoad 这类「新版本才生效」的配置项是否有意义。
	Version string `json:"version,omitempty"`
	// OpenerHash / OpenerChars 是会话首条长输入（≥1500 字符）的归一化哈希与
	// 原始长度。只存哈希与长度，不存正文：用于发现「每条会话都在粘贴同一段
	// 背景」，同时不把用户内容落盘。
	OpenerHash  string `json:"openerHash,omitempty"`
	OpenerChars int    `json:"openerChars,omitempty"`

	// CostModel 说明成本怎么来的：留空 = 按价目表 × token；"credits" / "aiu" =
	// 按积分换算，与 token 无关。Reprice 只重算 token 口径，积分口径的原样保留。
	CostModel string `json:"costModel,omitempty"`

	// —— 团队归因（服务端 ingest 时落库，之后只读，不再从设备表反推）——
	// TeamID / MemberID 让「设备改绑、改团队」不影响已入账的历史。
	TeamID   string `json:"teamId,omitempty"`
	MemberID string `json:"memberId,omitempty"`
	// PriceVersion 是服务端计价时的价目表指纹，价目表变了可以按版本回溯重算。
	PriceVersion int `json:"priceVersion,omitempty"`
	// ClientCostUSD 是客户端自报成本，只用于对账差异，不进账本。
	ClientCostUSD float64 `json:"clientCostUsd,omitempty"`
}

// Aggregate 是 AggregateAt 的值版。
func Aggregate(events []Event) []Session {
	return AggregateAt(len(events), func(i int) *Event { return &events[i] })
}

// GroupBy 是 GroupByAt 的值版。
func GroupBy(events []Event, key func(Event) string) []Row {
	return GroupByAt(len(events), func(i int) *Event { return &events[i] }, func(e *Event) string { return key(*e) })
}

func (e Event) TotalTokens() int64 {
	return e.Input + e.Output + e.CacheRead + e.CacheWrite
}

// CallCount 是这条事件代表的调用次数：云报表的一行聚合了 Requests 次请求，
// 本地转录的一条就是一次调用。
func (e Event) CallCount() int {
	if e.Requests > 0 {
		return e.Requests
	}
	return 1
}

func (e Event) Key() string {
	if e.ID != "" {
		return e.ID
	}
	raw := fmt.Sprintf("%s|%s|%s|%s|%s|%d|%d|%d",
		e.Tool, e.Model, e.Project, e.SessionID,
		e.Time.UTC().Format(time.RFC3339Nano),
		e.Input, e.Output, e.CacheRead)
	sum := sha1.Sum([]byte(raw))
	return hex.EncodeToString(sum[:10])
}

// Session 由若干 Event 聚合而来，用于会话页与逐轮成本。
type Session struct {
	ID        string    `json:"id"`
	Tool      string    `json:"tool"`
	Provider  string    `json:"provider,omitempty"`
	Project   string    `json:"project"`
	Models    []string  `json:"models"`
	Start     time.Time `json:"start"`
	End       time.Time `json:"end"`
	Events    int       `json:"events"`
	Calls     int       `json:"calls"`
	Turns     int       `json:"turns"`
	Input     int64     `json:"inputTokens"`
	Output    int64     `json:"outputTokens"`
	CacheRead int64     `json:"cacheReadTokens"`
	CostUSD   float64   `json:"costUsd"`
	Category  string    `json:"category"`

	// —— 会话元数据（P2）——
	// SubagentTypes 是这条会话里出现过的子代理类型（Claude Code 的 agentId）。
	SubagentTypes []string `json:"subagentTypes,omitempty"`
	// Identity 是账号身份指纹（多账号时用于拆分）。
	Identity string `json:"identity,omitempty"`
	// Title 是会话标题（Claude Code 的 custom-title），没记到就为空。
	Title string `json:"title,omitempty"`
	// PRs 是这条会话关联的 PR 编号（从 gh 命令 / PR 链接里提取）。
	PRs []string `json:"prs,omitempty"`
	// Branches 是会话里出现过的 git 分支。
	Branches []string `json:"branches,omitempty"`
	// CostBasis 是成本口径占比（0~1），只保留非零项。
	CostBasis map[string]float64 `json:"costBasis,omitempty"`
	// ListCostUSD 是订阅平价合计。
	ListCostUSD float64 `json:"listCostUsd,omitempty"`
	// Retained 表示原始转录已删除但花费仍保留。
	Retained bool `json:"retained,omitempty"`
}

func (s *Session) Duration() time.Duration { return s.End.Sub(s.Start) }

// Aggregate 把事件按会话聚合成 Session 列表。
// AggregateAt 是 Aggregate 的指针版：与值版共用一套实现。
func AggregateAt(n int, at func(int) *Event) []Session {
	byID := map[string]*Session{}
	order := []string{}
	basis := map[string]map[string]float64{}
	total := map[string]float64{}
	// firstIdentityAt 记住每条会话「首条带身份的消息」的时间：
	// 会话视图一律按首条消息的身份，而不是最后一条（codeburn 口径）。
	firstIdentityAt := map[string]time.Time{}
	for i := 0; i < n; i++ {
		e := at(i)
		id := e.SessionID
		if id == "" {
			id = e.ID
		}
		s, ok := byID[id]
		if !ok {
			s = &Session{ID: id, Tool: e.Tool, Project: e.Project, Start: e.Time, End: e.Time}
			byID[id] = s
			order = append(order, id)
			basis[id] = map[string]float64{}
		}
		s.Events++
		s.Calls += e.CallCount()
		s.Input += e.Input
		s.Output += e.Output
		s.CacheRead += e.CacheRead
		s.CostUSD += e.CostUSD
		total[id] += e.CostUSD
		if e.ListCostUSD > 0 {
			s.ListCostUSD += e.ListCostUSD
		} else {
			s.ListCostUSD += e.CostUSD
		}
		b := e.CostBasis
		if b == "" {
			b = "calculated"
		}
		basis[id][b] += e.CostUSD
		if e.Provider != "" && s.Provider == "" {
			s.Provider = e.Provider
		}
		if e.Time.Before(s.Start) {
			s.Start = e.Time
		}
		if e.Time.After(s.End) {
			s.End = e.Time
		}
		if e.Category != "" {
			s.Category = e.Category
		}
		if e.Title != "" {
			s.Title = e.Title
		}
		if e.Identity != "" {
			if at, ok := firstIdentityAt[id]; !ok || e.Time.Before(at) {
				firstIdentityAt[id] = e.Time
				s.Identity = e.Identity
			}
		}
		if !contains(s.Models, e.Model) {
			s.Models = append(s.Models, e.Model)
		}
		if e.AgentType != "" && !contains(s.SubagentTypes, e.AgentType) {
			s.SubagentTypes = append(s.SubagentTypes, e.AgentType)
		}
		for _, pr := range e.PRRefs {
			if !contains(s.PRs, pr) {
				s.PRs = append(s.PRs, pr)
			}
		}
		if e.GitBranch != "" && !contains(s.Branches, e.GitBranch) {
			s.Branches = append(s.Branches, e.GitBranch)
		}
		if e.Turn > s.Turns {
			s.Turns = e.Turn
		}
	}
	out := make([]Session, 0, len(order))
	for _, id := range order {
		s := byID[id]
		if total[id] > 0 {
			s.CostBasis = map[string]float64{}
			for k, v := range basis[id] {
				if v != 0 {
					s.CostBasis[k] = v / total[id]
				}
			}
		}
		sort.Strings(s.PRs)
		out = append(out, *s)
	}
	return out
}

func contains(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

// Row 是聚合表的一行（按人 / 项目 / 模型 / 工具 / 分类）。
type Row struct {
	Name      string  `json:"name"`
	CostUSD   float64 `json:"costUsd"`
	Input     int64   `json:"inputTokens"`
	Output    int64   `json:"outputTokens"`
	CacheRead int64   `json:"cacheReadTokens"`
	Calls     int     `json:"calls"`
	Sessions  int     `json:"sessions"`
	Share     float64 `json:"share"`
}

// GroupByAt 是 GroupBy 的指针版：与值版共用一套实现，避免大切片逐份拷贝。
func GroupByAt(n int, at func(int) *Event, key func(*Event) string) []Row {
	m := map[string]*Row{}
	order := []string{}
	total := 0.0
	sessions := map[string]map[string]bool{}
	for i := 0; i < n; i++ {
		e := at(i)
		k := key(e)
		if k == "" {
			k = "未归类"
		}
		r, ok := m[k]
		if !ok {
			r = &Row{Name: k}
			m[k] = r
			order = append(order, k)
			sessions[k] = map[string]bool{}
		}
		r.CostUSD += e.CostUSD
		r.Input += e.Input
		r.Output += e.Output
		r.CacheRead += e.CacheRead
		r.Calls += e.CallCount()
		sessions[k][e.SessionID] = true
		total += e.CostUSD
	}
	out := make([]Row, 0, len(order))
	for _, k := range order {
		r := *m[k]
		r.Sessions = len(sessions[k])
		if total > 0 {
			r.Share = r.CostUSD / total * 100
		}
		out = append(out, r)
	}
	return out
}

// 任务分类：根据工具名与来源做确定性判断，不调用模型。
func Classify(tool string, cached bool) string {
	switch {
	case tool == "copilot":
		return "补全"
	case cached:
		return "缓存复用"
	default:
		return "编码"
	}
}

// ClassifyTurn 按本轮工具、shell 命令与用户文本做确定性分类。
// text 只用于即时分类，不写入磁盘。
func ClassifyTurn(tools, bash []string, text string) string {
	lowBash := strings.ToLower(strings.Join(bash, " ; "))
	lowText := strings.ToLower(text)
	has := func(names ...string) bool {
		for _, t := range tools {
			for _, n := range names {
				if strings.EqualFold(t, n) {
					return true
				}
			}
		}
		return false
	}
	contains := func(s string, words ...string) bool {
		for _, w := range words {
			if strings.Contains(s, w) {
				return true
			}
		}
		return false
	}
	switch {
	case strings.Contains(lowBash, "git "):
		return "Git Ops"
	case contains(lowBash, "pytest", "vitest", "jest", "go test", "cargo test", "npm test"):
		return "Testing"
	case contains(lowBash, "npm run build", "docker", "pm2", "make ", "cargo build", "go build"):
		return "Build/Deploy"
	case has("Agent", "Task", "dispatch_agent"):
		return "Delegation"
	case has("EnterPlanMode", "TaskCreate", "Plan", "exit_plan_mode"):
		return "Planning"
	case contains(lowText, "brainstorm", "what if", "idea", "设计一下", "有什么方案"):
		return "Brainstorming"
	case contains(lowText, "refactor", "rename", "simplify", "clean up", "restructure", "重构", "重命名"):
		return "Refactoring"
	case contains(lowText, "add ", "create ", "implement", "build ", "feature", "新增", "实现", "开发"):
		return "Feature Dev"
	case contains(lowText, "fix", "bug", "error", "issue", "broken", "debug", "修复", "报错"):
		return "Debugging"
	case has("Edit", "Write", "MultiEdit", "NotebookEdit", "str_replace", "apply_patch"):
		return "Coding"
	case has("Read", "Grep", "Glob", "WebSearch", "WebFetch", "Search"):
		return "Exploration"
	case len(tools) > 0:
		return "General"
	default:
		return "Conversation"
	}
}

func ParseTime(s string) time.Time {
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.000Z",
		"2006-01-02T15:04:05Z",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04:05",
		"2006-01-02",
	}
	for _, l := range layouts {
		if t, err := time.Parse(l, strings.TrimSpace(s)); err == nil {
			return t.Local()
		}
	}
	return time.Time{}
}
