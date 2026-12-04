package provider

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/store"
	"github.com/meter-dev/meter/internal/util"
)

type Claude struct{}

func (c *Claude) ID() string   { return "claude" }
func (c *Claude) Name() string { return "Claude Code" }
func (c *Claude) Root(home string) []string {
	return []string{filepath.Join(home, ".claude", "projects")}
}

// claudeLine 是 ~/.claude/projects/*.jsonl 的一行。只解析元数据，不保留正文。
type claudeLine struct {
	Type             string          `json:"type"`
	Subtype          string          `json:"subtype"`
	Timestamp        string          `json:"timestamp"`
	SessionID        string          `json:"sessionId"`
	Cwd              string          `json:"cwd"`
	UUID             string          `json:"uuid"`
	ParentUUID       string          `json:"parentUuid"`
	GitBranch        string          `json:"gitBranch"`
	IsSidechain      bool            `json:"isSidechain"`
	AgentID          string          `json:"agentId"`
	CustomTitle      string          `json:"customTitle"`
	AgentName        string          `json:"agentName"`
	CostUSD          float64         `json:"costUSD"`
	RequestID        string          `json:"requestId"`
	Version          string          `json:"version"`
	Attachment       json.RawMessage `json:"attachment"`
	ToolUseResult    json.RawMessage `json:"toolUseResult"`
	IsApiErrorMessage bool           `json:"isApiErrorMessage"`
	Message          struct {
		ID      string          `json:"id"`
		Model   string          `json:"model"`
		Content json.RawMessage `json:"content"`
		Usage   struct {
			Input         int64 `json:"input_tokens"`
			Output        int64 `json:"output_tokens"`
			CacheCreation int64 `json:"cache_creation_input_tokens"`
			CacheRead     int64 `json:"cache_read_input_tokens"`
			// 新版 usage 把缓存写拆成 5 分钟 / 1 小时两档。
			CacheCreationDetail struct {
				Ephemeral5m int64 `json:"ephemeral_5m_input_tokens"`
				Ephemeral1h int64 `json:"ephemeral_1h_input_tokens"`
			} `json:"cache_creation"`
			ServerToolUse struct {
				WebSearchRequests int64 `json:"web_search_requests"`
				WebFetchRequests  int64 `json:"web_fetch_requests"`
			} `json:"server_tool_use"`
			Speed string `json:"speed"`
		} `json:"usage"`
	} `json:"message"`
}

func (c *Claude) Scan(ctx Context) (Result, error) {
	res := Result{Tool: c.ID()}
	roots := c.Root(ctx.Home)
	all := walkFiles(roots, func(p string) bool { return strings.HasSuffix(p, ".jsonl") })
	if len(all) == 0 {
		res.Notes = append(res.Notes, "未找到 ~/.claude/projects 下的会话文件")
		return res, nil
	}
	files := all
	if ctx.Changed && ctx.State != nil {
		files = store.ChangedFiles(*ctx.State, all)
	}
	for _, f := range files {
		res.Events = append(res.Events, parseClaudeFile(ctx, f)...)
	}
	if ctx.State != nil {
		store.MarkScanned(ctx.State, files)
	}
	res.Files = files
	return res, nil
}

// claudeTurnResult 汇总同一轮 tool_use 的回执信息：LOC 增删、是否被打断、
// 是否被用户改写、工具错误数。
type claudeTurnResult struct {
	locAdded     int64
	locRemoved   int64
	interrupted  bool
	userModified bool
	toolErrors   int
}

func parseClaudeFile(ctx Context, path string) []model.Event {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	info, _ := f.Stat()
	fallbackTime := info.ModTime()
	fallbackSession := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	out := []model.Event{}
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	lastUserText := ""
	// 最近一次 assistant 轮的 tool_use id → 本轮结果（tool_result 回执）。
	pending := map[string]*claudeTurnResult{}
	var lastAssistant *model.Event
	var lastAssistantTurn *claudeTurnResult
	identity := claudeIdentity(ctx.Home)
	branchFallback := ""
	title := ""
	turnNo := 0
	// 会话级上下文治理信息：MCP 工具清单（只在延迟加载生效时出现）、
	// 首条长输入的哈希（发现反复粘贴同一段背景）、CLI 版本。
	inventory := []string{}
	seenInventory := map[string]bool{}
	openerHash, openerChars := "", 0
	version := ""

	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var l claudeLine
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			continue
		}
		if l.Version != "" {
			version = l.Version
		}
		// deferred_tools_delta 只有工具检索延迟加载开着才会写，里面的
		// mcp__<server>__<tool> 就是该会话真实加载的 MCP 工具清单。
		if l.Type == "attachment" && len(l.Attachment) > 0 {
			for _, name := range claudeAttachmentTools(l.Attachment) {
				if strings.HasPrefix(name, "mcp__") && !seenInventory[name] {
					seenInventory[name] = true
					inventory = append(inventory, name)
				}
			}
			continue
		}
		if l.GitBranch != "" {
			branchFallback = l.GitBranch
		}
		// 标题行可能出现在任何位置，记录后统一回填。
		if l.CustomTitle != "" {
			title = l.CustomTitle
		}
		if l.AgentName != "" && title == "" {
			title = l.AgentName
		}
		if l.Type == "user" {
			// tool_result 回执：解析 LOC / 打断 / 用户改写 / 错误。
			readClaudeToolResults(l.Message.Content, pending, &lastAssistantTurn)
			if !isToolResultOnly(l.Message.Content) {
				lastUserText = claudeText(l.Message.Content)
				if openerHash == "" {
					openerHash, openerChars = claudeOpener(lastUserText)
				}
				// 一条真实用户输入开启新一轮。
				turnNo++
			}
			continue
		}
		if l.Type != "assistant" {
			continue
		}
		u := l.Message.Usage
		if u.Input == 0 && u.Output == 0 && u.CacheRead == 0 && u.CacheCreation == 0 {
			continue
		}
		ts := model.ParseTime(l.Timestamp)
		if ts.IsZero() {
			ts = fallbackTime
		}
		session := l.SessionID
		if session == "" {
			session = fallbackSession
		}
		cwd := l.Cwd
		if cwd == "" {
			cwd = decodeClaudeDir(filepath.Dir(path))
		}
		proj := util.ProjectFromPath(cwd, ctx.Cfg.ProjectMap)

		// 缓存写拆分：detail 给出 5m/1h 时以 detail 为准，否则全部按 5m 计。
		cw1h := u.CacheCreationDetail.Ephemeral1h
		cw := u.CacheCreation
		if cw == 0 {
			cw = u.CacheCreationDetail.Ephemeral5m + cw1h
		}

		opts := pricing.Opts{
			Speed:        u.Speed,
			WebSearch:    u.ServerToolUse.WebSearchRequests,
			CacheWrite1h: cw1h,
			Tool:         "claude",
			Discount:     true,
		}
		cost, priced := pricing.CostEx(l.Message.Model, u.Input, u.Output, u.CacheRead, cw, opts)
		basis := "calculated"
		if l.CostUSD > 0 {
			cost = l.CostUSD
			priced = true
			basis = "recorded"
		} else if !priced {
			basis = "unpriced"
		}
		id := l.Message.ID
		if id == "" {
			id = l.UUID
		}
		if id == "" {
			id = fallbackSession + ":" + strings.TrimPrefix(ts.Format("20060102150405.000"), ".")
		}
		tools, bashCmds, files, skills, readFiles := claudeTools(l.Message.Content)
		ev := model.Event{
			ID:           "claude:" + session + ":" + id,
			Time:         ts,
			Tool:         "claude",
			Provider:     "anthropic",
			Model:        cleanModel(l.Message.Model),
			Project:      proj,
			CWD:          cwd,
			SessionID:    session,
			Input:        u.Input,
			Output:       u.Output,
			CacheRead:    u.CacheRead,
			CacheWrite:   cw,
			CacheWrite1h: cw1h,
			WebSearch:    u.ServerToolUse.WebSearchRequests,
			Speed:        u.Speed,
			CostUSD:      cost,
			ListCostUSD:  cost,
			Priced:       priced,
			Category:     model.ClassifyTurn(tools, bashCmds, lastUserText),
			Tools:        tools,
			Bash:         bashCmds,
			Files:        files,
			ReadFiles:    readFiles,
			Skills:       skills,
			Version:      l.Version,
			SourceFile:   path,
			CostBasis:    basis,
			GitBranch:    l.GitBranch,
			IsSidechain:  l.IsSidechain,
			AgentID:      l.AgentID,
			Identity:     identity,
			Billing:      "per-usage",
			Turn:         turnNo,
			PRRefs:       extractPRRefs(bashCmds),
		}
		if ev.Turn == 0 {
			ev.Turn = 1
		}
		if l.IsSidechain && l.AgentID != "" {
			ev.AgentType = l.AgentID
		}
		if ev.GitBranch == "" && !l.IsSidechain {
			ev.GitBranch = branchFallback
		}
		// 这一轮的 tool_use id 登记为待回执，供后续 user 行的 tool_result 填充。
		turn := &claudeTurnResult{}
		for _, tid := range claudeToolUseIDs(l.Message.Content) {
			pending[tid] = turn
		}
		lastAssistantTurn = turn
		// 之前一轮的回执已收齐，回填 LOC / 打断 / 错误数。
		if lastAssistant != nil {
			lastAssistant.LocAdded = lastAssistantTurn.locAdded
			lastAssistant.LocRemoved = lastAssistantTurn.locRemoved
			lastAssistant.Interrupted = lastAssistantTurn.interrupted
			lastAssistant.UserModified = lastAssistantTurn.userModified
			lastAssistant.ToolErrors = lastAssistantTurn.toolErrors
		}
		out = append(out, ev)
		lastAssistant = &out[len(out)-1]
	}
	// 文件结束：把最后一轮的回执也回填。
	if lastAssistant != nil && lastAssistantTurn != nil {
		lastAssistant.LocAdded = lastAssistantTurn.locAdded
		lastAssistant.LocRemoved = lastAssistantTurn.locRemoved
		lastAssistant.Interrupted = lastAssistantTurn.interrupted
		lastAssistant.UserModified = lastAssistantTurn.userModified
		lastAssistant.ToolErrors = lastAssistantTurn.toolErrors
	}
	// 会话级字段回填到首条事件：MCP 清单、首条长输入的哈希、CLI 版本。
	// 放在首条而不是每条，是因为它们描述的是整条会话，逐条重复会放大文件。
	if len(out) > 0 {
		out[0].MCPInventory = inventory
		out[0].OpenerHash = openerHash
		out[0].OpenerChars = openerChars
		if version == "" {
			version = out[len(out)-1].Version
		}
		for i := range out {
			if out[i].Version == "" {
				out[i].Version = version
			}
		}
	}
	if title != "" {
		for i := range out {
			out[i].Title = title
		}
	}
	return out
}

// claudeAttachmentTools 从 attachment 里取本轮新增的工具名。
// deferred_tools_delta.addedNames 是工具检索延迟加载写出的清单；
// 其它附件没有这个字段时返回 nil。
func claudeAttachmentTools(raw json.RawMessage) []string {
	var a struct {
		Type        string   `json:"type"`
		AddedNames  []string `json:"addedNames"`
		ReaddedNames []string `json:"readdedNames"`
	}
	if json.Unmarshal(raw, &a) != nil {
		return nil
	}
	if a.Type != "deferred_tools_delta" {
		return nil
	}
	out := make([]string, 0, len(a.AddedNames)+len(a.ReaddedNames))
	out = append(out, a.AddedNames...)
	out = append(out, a.ReaddedNames...)
	return out
}

// claudeOpener 是会话首条真实用户输入的归一化哈希：只保留「是否同一段
// 背景」与长度，不保留正文。短输入（<1500 字符）不算「粘贴了一整段」，
// 系统提示与斜杠命令包装也不计入——它们本来就不是用户手写的正文。
func claudeOpener(text string) (string, int) {
	trimmed := strings.TrimSpace(text)
	if len(trimmed) < 1500 {
		return "", 0
	}
	for _, prefix := range []string{"<system-reminder>", "<command-name>", "<command-message>"} {
		if strings.HasPrefix(trimmed, prefix) {
			return "", 0
		}
	}
	// 空白归一：同一段文字换行/缩进不同仍算同一段。
	normalized := strings.Join(strings.Fields(trimmed), " ")
	if len(normalized) > 8000 {
		normalized = normalized[:8000]
	}
	sum := sha256.Sum256([]byte(normalized))
	return hex.EncodeToString(sum[:]), len(trimmed)
}

// extractPRRefs 从 shell 命令里取 PR 编号：gh pr view/create/merge 与 GitHub PR 链接。
func extractPRRefs(bash []string) []string {
	var refs []string
	seen := map[string]bool{}
	add := func(n string) {
		if n == "" || seen[n] {
			return
		}
		seen[n] = true
		refs = append(refs, n)
	}
	for _, cmd := range bash {
		low := strings.ToLower(cmd)
		if !strings.Contains(low, "gh pr ") && !strings.Contains(low, "github.com/") {
			continue
		}
		// github.com/<owner>/<repo>/pull/<n>
		if i := strings.Index(low, "/pull/"); i >= 0 {
			rest := low[i+len("/pull/"):]
			n := 0
			for n < len(rest) && rest[n] >= '0' && rest[n] <= '9' {
				n++
			}
			if n > 0 {
				add("#" + rest[:n])
			}
		}
		// gh pr <verb> <n> 或 --head / --number <n>
		fields := strings.Fields(low)
		for i, f := range fields {
			if (f == "--number" || f == "-n") && i+1 < len(fields) {
				if isDigits(fields[i+1]) {
					add("#" + fields[i+1])
				}
				continue
			}
			if i > 0 && fields[i-1] == "pr" && isDigits(strings.TrimPrefix(f, "#")) {
				add("#" + strings.TrimPrefix(f, "#"))
			}
		}
	}
	return refs
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// readClaudeToolResults 从 user 行的 content 里取 tool_result 回执，
// 回填对应 assistant 轮的 LOC / 打断 / 改写 / 错误。
func readClaudeToolResults(raw json.RawMessage, pending map[string]*claudeTurnResult, last **claudeTurnResult) {
	if len(raw) == 0 {
		return
	}
	var parts []struct {
		Type      string          `json:"type"`
		ToolUseID string          `json:"tool_use_id"`
		IsError   bool            `json:"is_error"`
		Content   json.RawMessage `json:"content"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return
	}
	for _, p := range parts {
		if p.Type != "tool_result" {
			continue
		}
		turn := pending[p.ToolUseID]
		if turn == nil {
			if last != nil && *last != nil {
				turn = *last
			} else {
				continue
			}
		}
		if p.IsError {
			turn.toolErrors++
		}
		readToolResultMeta(p.Content, turn)
	}
}

// readToolResultMeta 解析 tool_result 内容里的结构化补丁与打断标记。
func readToolResultMeta(raw json.RawMessage, turn *claudeTurnResult) {
	if len(raw) == 0 {
		return
	}
	var obj map[string]any
	if json.Unmarshal(raw, &obj) != nil {
		// content 可能是字符串或数组，不含结构化字段时直接跳过。
		return
	}
	if v, ok := obj["interrupted"].(bool); ok && v {
		turn.interrupted = true
	}
	if v, ok := obj["userModified"].(bool); ok && v {
		turn.userModified = true
	}
	if v, ok := obj["is_error"].(bool); ok && v {
		turn.toolErrors++
	}
	// structuredPatch 是编辑类工具的 diff 片段数组，按增删行统计 LOC。
	if patches, ok := obj["structuredPatch"].([]any); ok {
		for _, p := range patches {
			m, ok := p.(map[string]any)
			if !ok {
				continue
			}
			if lines, ok := m["lines"].([]any); ok {
				for _, ln := range lines {
					s, _ := ln.(string)
					switch {
					case strings.HasPrefix(s, "+"):
						turn.locAdded++
					case strings.HasPrefix(s, "-"):
						turn.locRemoved++
					}
				}
			}
		}
	}
}

// isToolResultOnly 判断 user 行是否只有 tool_result（没有真实用户输入）。
func isToolResultOnly(raw json.RawMessage) bool {
	if len(raw) == 0 {
		return false
	}
	var parts []struct {
		Type string `json:"type"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return false
	}
	if len(parts) == 0 {
		return false
	}
	for _, p := range parts {
		if p.Type != "tool_result" {
			return false
		}
	}
	return true
}

func claudeToolUseIDs(raw json.RawMessage) []string {
	if len(raw) == 0 {
		return nil
	}
	var parts []struct {
		Type string `json:"type"`
		ID   string `json:"id"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return nil
	}
	out := []string{}
	for _, p := range parts {
		if p.Type == "tool_use" && p.ID != "" {
			out = append(out, p.ID)
		}
	}
	return out
}

// claudeText 提取 user 消息的文本，仅用于即时分类，不落盘。
func claudeText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) == nil {
		out := ""
		for _, p := range parts {
			if p.Type == "text" && p.Text != "" {
				out += p.Text + " "
			}
		}
		return out
	}
	return ""
}

// claudeTools 从一轮 assistant 的 content 里取工具名、shell 命令、涉及文件、
// 本轮调用的 skill 名（Skill 工具的 input.skill / input.name），以及只属于
// 读取类工具的 file_path。最后一个单独返回，因为「读到了生成目录」「同一
// 文件反复读」必须只统计真正的读取，不能把 Edit 的目标路径算进去。
func claudeTools(raw json.RawMessage) (tools, bash, files, skills, readFiles []string) {
	if len(raw) == 0 {
		return nil, nil, nil, nil, nil
	}
	var parts []struct {
		Type  string `json:"type"`
		Name  string `json:"name"`
		Input struct {
			Command  string `json:"command"`
			FilePath string `json:"file_path"`
			Skill    string `json:"skill"`
			Name     string `json:"name"`
		} `json:"input"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return nil, nil, nil, nil, nil
	}
	tools = []string{}
	bash = []string{}
	files = []string{}
	skills = []string{}
	readFiles = []string{}
	for _, p := range parts {
		if p.Type != "tool_use" {
			continue
		}
		if p.Name != "" {
			tools = append(tools, p.Name)
		}
		if p.Input.Command != "" {
			bash = append(bash, p.Input.Command)
		}
		if p.Input.FilePath != "" {
			files = append(files, p.Input.FilePath)
			// 与 codeburn isReadTool 对齐：只有 Read / FileReadTool 算读取。
			if p.Name == "Read" || p.Name == "FileReadTool" {
				readFiles = append(readFiles, p.Input.FilePath)
			}
		}
		if strings.EqualFold(p.Name, "Skill") {
			name := strings.TrimSpace(p.Input.Skill)
			if name == "" {
				name = strings.TrimSpace(p.Input.Name)
			}
			if name != "" {
				skills = append(skills, name)
			}
		}
	}
	return tools, bash, files, skills, readFiles
}

func cleanModel(m string) string {
	if m == "" {
		return "unknown"
	}
	return m
}

// ClaudeAccount 返回本机 Claude 登录快照：账号指纹、组织名、配置目录。
// 原始账号、邮箱、token 一律不落盘；日志不出本机。
func ClaudeAccount(home string) (hash, label, configDir string) {
	for _, p := range []string{
		filepath.Join(home, ".claude", ".claude.json"),
		filepath.Join(home, ".claude.json"),
	} {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		var cfg struct {
			OAuthAccount struct {
				AccountUUID      string `json:"accountUuid"`
				EmailAddress     string `json:"emailAddress"`
				OrganizationUUID string `json:"organizationUuid"`
				OrganizationName string `json:"organizationName"`
			} `json:"oauthAccount"`
		}
		if json.Unmarshal(data, &cfg) != nil {
			continue
		}
		acc := cfg.OAuthAccount
		seed := acc.AccountUUID
		if seed == "" {
			seed = acc.EmailAddress
		}
		if seed == "" {
			continue
		}
		// 身份 = 一个组织里的一个账号，所以组织 id 也参与指纹。
		org := acc.OrganizationUUID
		sum := sha256.Sum256([]byte(seed + "\x00" + org))
		hash = hex.EncodeToString(sum[:6])
		label = acc.OrganizationName
		return hash, label, filepath.Dir(p)
	}
	return "", "", ""
}

// claudeIdentity 返回本机 Claude 账号的指纹（sha256 前 12 位）。
func claudeIdentity(home string) string {
	hash, _, _ := ClaudeAccount(home)
	return hash
}

// ~/.claude/projects/-Users-alice-code-foo 这种目录名是路径编码，仅作兜底。
func decodeClaudeDir(dir string) string {
	base := filepath.Base(dir)
	if !strings.HasPrefix(base, "-") {
		return ""
	}
	parts := strings.Split(strings.TrimPrefix(base, "-"), "-")
	if len(parts) < 2 {
		return ""
	}
	return "/" + strings.Join(parts, "/")
}
