// Package context 把一条会话的上下文拆成树：哪些 token 花在系统提示、工具定义、
// 用户消息、工具结果、附件、思考、助手输出上。
//
// 口径分两层：
//   - 测得的（measured）：JSONL 里 usage 字段自己记的 input / cacheRead / cacheWrite / output；
//   - 估算的（estimated）：内容块按字符/4 估算，再整体缩放，使各块之和等于测得的总量。
//
// 缩放因子会在报告里显示，避免把「估出来的占比」当成精确值。
package context

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

// Kind 是内容块类型。
type Kind string

const (
	KindSystem     Kind = "system"
	KindTools      Kind = "tools"
	KindMCP        Kind = "mcp"
	KindUser       Kind = "user"
	KindToolResult Kind = "tool_result"
	KindAttachment Kind = "attachment"
	KindThinking   Kind = "thinking"
	KindAssistant  Kind = "assistant"
	KindToolUse    Kind = "tool_use"
)

// Node 是上下文树的一个节点。
type Node struct {
	Name     string `json:"name"`
	Kind     Kind   `json:"kind"`
	Tokens   int64  `json:"tokens"`
	Share    float64 `json:"share"`
	Calls    int    `json:"calls,omitempty"`
	Children []Node `json:"children,omitempty"`
	Note     string `json:"note,omitempty"`
}

// Measured 是会话自己记账的 token。
type Measured struct {
	Input      int64 `json:"inputTokens"`
	CacheRead  int64 `json:"cacheReadTokens"`
	CacheWrite int64 `json:"cacheWriteTokens"`
	Output     int64 `json:"outputTokens"`
	Calls      int   `json:"calls"`
}

// Tree 是一条会话的上下文构成。
type Tree struct {
	SessionID string   `json:"sessionId"`
	Project   string   `json:"project"`
	Models    []string `json:"models"`
	Measured  Measured `json:"measured"`
	// ContextTokens 是「进入上下文的量」：input + cacheRead + cacheWrite。
	ContextTokens int64 `json:"contextTokens"`
	// Scale 是估算缩放因子：各块估算之和 × Scale = ContextTokens。
	Scale float64 `json:"scale"`
	// UniqueTokens 是内容块去重后的估算总量（首次进入上下文的量）。
	UniqueTokens int64 `json:"uniqueTokens"`
	// Repeat 是缓存复用倍数：ContextTokens / UniqueTokens。
	Repeat float64 `json:"repeatFactor"`
	Nodes []Node  `json:"nodes"`
	// Note 说明数据来源与局限。
	Note string `json:"note,omitempty"`
	// SourceFiles 是参与解析的 JSONL。
	SourceFiles []string `json:"sourceFiles,omitempty"`
}

// Build 从一组 JSONL 文件构建上下文树。measured 由调用方从事件聚合传入。
func Build(sessionID, project string, models []string, files []string, measured Measured) Tree {
	t := Tree{SessionID: sessionID, Project: project, Models: models, Measured: measured}
	t.ContextTokens = measured.Input + measured.CacheRead + measured.CacheWrite

	acc := newAccumulator()
	for _, f := range files {
		acc.parseFile(f)
		t.SourceFiles = append(t.SourceFiles, f)
	}

	nodes := acc.nodes()
	if len(nodes) == 0 {
		t.Note = "没有逐轮内容明细：该数据源只记了总量。"
		return t
	}

	// 估算总量。内容块只统计「首次进入上下文」的量，而测得总量是逐次调用累加的
	// （含缓存复用），所以两者不是同一口径：估算通常远小于测得。
	// 只有当估算超过测得（说明字符/4 高估）时才向下缩放，绝不向上放大——
	// 放大等于凭空造 token。
	var est int64
	for _, n := range nodes {
		est += n.Tokens
	}
	target := t.ContextTokens
	if target <= 0 {
		target = est
	}
	if est > target && target > 0 {
		t.Scale = float64(target) / float64(est)
		for i := range nodes {
			nodes[i].Tokens = int64(float64(nodes[i].Tokens) * t.Scale)
		}
		scaleRounding(nodes, target)
	}
	t.UniqueTokens = est
	if est > 0 && target > 0 {
		t.Repeat = float64(target) / float64(est)
	}
	// 占比的分母是测得总量：这样「未解析余量」不会被忽略掉。
	denom := target
	if denom <= 0 {
		denom = est
	}
	for i := range nodes {
		if denom > 0 {
			nodes[i].Share = float64(nodes[i].Tokens) / float64(denom) * 100
		}
	}
	sort.Slice(nodes, func(i, j int) bool { return nodes[i].Tokens > nodes[j].Tokens })
	t.Nodes = nodes
	t.Note = "内容块按字符/4 估算，分母是会话自身记账的 input+cacheRead+cacheWrite；" +
		"差额是系统提示、工具定义与缓存复用，见「未解析余量」。占比是估算，不是精确计量。"
	return t
}

// scaleRounding 把缩放取整的误差补给最大的一块。
func scaleRounding(nodes []Node, target int64) {
	if len(nodes) == 0 || target <= 0 {
		return
	}
	var sum int64
	idx := 0
	for i := range nodes {
		sum += nodes[i].Tokens
		if nodes[i].Tokens > nodes[idx].Tokens {
			idx = i
		}
	}
	if diff := target - sum; diff != 0 {
		nodes[idx].Tokens += diff
		if nodes[idx].Tokens < 0 {
			nodes[idx].Tokens = 0
		}
	}
}

// ---------- 解析 ----------

type accumulator struct {
	// 每类内容的字符数；tool result 按工具名分组。
	chars map[string]*block
	order []string
	// toolUseID → 工具名，用于把 tool_result 归到发起它的工具。
	toolNames map[string]string
	// toolUseChars 是工具调用入参的字符数。
	toolUseChars map[string]int64
	// mcpServers 记录出现过的 MCP 服务名。
	mcpServers map[string]int64
}

type block struct {
	kind  Kind
	chars int64
	calls int
}

func newAccumulator() *accumulator {
	return &accumulator{
		chars:        map[string]*block{},
		toolNames:    map[string]string{},
		toolUseChars: map[string]int64{},
		mcpServers:   map[string]int64{},
	}
}

func (a *accumulator) add(key string, kind Kind, chars int64, calls int) {
	if chars <= 0 && calls == 0 {
		return
	}
	b, ok := a.chars[key]
	if !ok {
		b = &block{kind: kind}
		a.chars[key] = b
		a.order = append(a.order, key)
	}
	b.chars += chars
	b.calls += calls
}

func (a *accumulator) parseFile(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)

	for sc.Scan() {
		raw := strings.TrimSpace(sc.Text())
		if raw == "" {
			continue
		}
		var line struct {
			Type      string `json:"type"`
			IsMeta    bool   `json:"isMeta"`
			IsCompact bool   `json:"isCompactSummary"`
			Message   struct {
				Content json.RawMessage `json:"content"`
			} `json:"message"`
			Attachment json.RawMessage `json:"attachment"`
		}
		if json.Unmarshal([]byte(raw), &line) != nil {
			continue
		}
		if len(line.Attachment) > 0 && string(line.Attachment) != "null" {
			a.add("附件", KindAttachment, jsonLen(line.Attachment), 1)
		}
		if len(line.Message.Content) == 0 || string(line.Message.Content) == "null" {
			continue
		}
		switch line.Type {
		case "assistant":
			a.parseAssistant(line.Message.Content)
		case "user":
			a.parseUser(line.Message.Content, line.IsMeta)
		}
	}
}

func (a *accumulator) parseAssistant(raw json.RawMessage) {
	var parts []map[string]any
	if json.Unmarshal(raw, &parts) != nil {
		return
	}
	for _, p := range parts {
		switch str(p["type"]) {
		case "text":
			a.add("助手输出", KindAssistant, int64(len(str(p["text"]))), 1)
		case "thinking":
			a.add("思考", KindThinking, int64(len(str(p["thinking"]))), 1)
		case "tool_use":
			name := str(p["name"])
			if name == "" {
				name = "tool"
			}
			id := str(p["id"])
			if id != "" {
				a.toolNames[id] = name
			}
			n := jsonLen(p["input"])
			if strings.HasPrefix(strings.ToLower(name), "mcp__") {
				server := mcpServerOf(name)
				a.mcpServers[server] += n
				a.add("MCP 调用 · "+server, KindMCP, n, 1)
			} else {
				a.toolUseChars[name] += n
				a.add("工具调用入参", KindToolUse, n, 1)
			}
		}
	}
}

func (a *accumulator) parseUser(raw json.RawMessage, isMeta bool) {
	// content 可能是字符串，也可能是块数组。
	var text string
	if json.Unmarshal(raw, &text) == nil {
		if isMeta {
			a.add("系统注入", KindSystem, int64(len(text)), 1)
		} else {
			a.add("用户消息", KindUser, int64(len(text)), 1)
		}
		return
	}
	var parts []map[string]any
	if json.Unmarshal(raw, &parts) != nil {
		return
	}
	for _, p := range parts {
		switch str(p["type"]) {
		case "tool_result":
			name := a.toolNames[str(p["tool_use_id"])]
			if name == "" {
				name = "未知工具"
			}
			key := "工具结果 · " + name
			if strings.HasPrefix(strings.ToLower(name), "mcp__") {
				key = "MCP 结果 · " + mcpServerOf(name)
			}
			a.add(key, KindToolResult, jsonLen(p["content"]), 1)
		case "text":
			if isMeta {
				a.add("系统注入", KindSystem, int64(len(str(p["text"]))), 1)
			} else {
				a.add("用户消息", KindUser, int64(len(str(p["text"]))), 1)
			}
		case "image", "document":
			a.add("附件", KindAttachment, jsonLen(p), 1)
		}
	}
}

func (a *accumulator) nodes() []Node {
	out := make([]Node, 0, len(a.order))
	for _, key := range a.order {
		b := a.chars[key]
		if b == nil {
			continue
		}
		out = append(out, Node{Name: key, Kind: b.kind, Tokens: b.chars / 4, Calls: b.calls})
	}
	// 工具定义本身没有出现在 JSONL 里，但 Claude Code 每次都会带；
	// 用「测得总量 - 已解释部分」的余量单列，明确标注为推断。
	return out
}

// Residual 计算未被内容块解释的部分（系统提示 + 工具定义 + 框架开销）。
func Residual(t Tree) Node {
	var explained int64
	for _, n := range t.Nodes {
		explained += n.Tokens
	}
	rest := t.ContextTokens - explained
	if rest < 0 {
		rest = 0
	}
	n := Node{Name: "未解析余量（系统提示 / 工具定义 / 缓存复用）", Kind: KindSystem, Tokens: rest}
	if t.ContextTokens > 0 {
		n.Share = float64(rest) / float64(t.ContextTokens) * 100
	}
	n.Note = "JSONL 不含系统提示与工具定义正文，这部分由「测得总量 − 已解析内容」得到；缓存复用会放大它"
	return n
}

func mcpServerOf(tool string) string {
	// mcp__<server>__<tool>
	rest := strings.TrimPrefix(tool, "mcp__")
	if i := strings.Index(rest, "__"); i > 0 {
		return rest[:i]
	}
	return rest
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func jsonLen(v any) int64 {
	if v == nil {
		return 0
	}
	b, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return int64(len(b))
}

// String 用于调试。
func (n Node) String() string { return fmt.Sprintf("%s %d", n.Name, n.Tokens) }
