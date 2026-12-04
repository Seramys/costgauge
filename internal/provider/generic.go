package provider

import (
	"bufio"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/store"
	"github.com/meter-dev/meter/internal/util"
)

// Generic 用启发式字段匹配解析「JSONL / JSON 里带 usage 或 tokens」的工具。
// 新增一个工具通常只需要在 registry 里加一行路径。
type Generic struct {
	Key          string
	DisplayName  string
	ProviderName string
	RootPaths    []string
}

func (g *Generic) ID() string   { return g.Key }
func (g *Generic) Name() string { return g.DisplayName }

func (g *Generic) Root(home string) []string {
	out := make([]string, 0, len(g.RootPaths))
	for _, p := range g.RootPaths {
		if strings.HasPrefix(p, "~/") {
			out = append(out, filepath.Join(home, strings.TrimPrefix(p, "~/")))
		} else if strings.HasPrefix(p, "~") {
			out = append(out, filepath.Join(home, strings.TrimPrefix(p, "~")))
		} else {
			out = append(out, p)
		}
	}
	return out
}

func (g *Generic) Scan(ctx Context) (Result, error) {
	res := Result{Tool: g.Key}
	all := walkFiles(g.Root(ctx.Home), func(p string) bool {
		low := strings.ToLower(p)
		return strings.HasSuffix(low, ".json") || strings.HasSuffix(low, ".jsonl") || strings.HasSuffix(low, ".ndjson")
	})
	if len(all) == 0 {
		return res, nil
	}
	files := all
	if ctx.Changed && ctx.State != nil {
		files = store.ChangedFiles(*ctx.State, all)
	}
	for _, f := range files {
		res.Events = append(res.Events, parseGenericToolFile(ctx, g.Key, g.ProviderName, f)...)
	}
	if ctx.State != nil {
		store.MarkScanned(ctx.State, files)
	}
	res.Files = files
	return res, nil
}

func parseGenericToolFile(ctx Context, tool, providerName, path string) []model.Event {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 || len(data) > 64<<20 {
		return nil
	}
	info, _ := os.Stat(path)
	fallback := time.Now()
	if info != nil {
		fallback = info.ModTime()
	}

	// 先尝试整文件 JSON（数组或对象），失败则按 JSONL 逐行。
	var root any
	if json.Unmarshal(data, &root) == nil {
		return collapseCumulative(parseGenericValue(ctx, tool, providerName, path, root, fallback))
	}
	out := []model.Event{}
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		raw := strings.TrimSpace(sc.Text())
		if raw == "" {
			continue
		}
		var v any
		if json.Unmarshal([]byte(raw), &v) != nil {
			continue
		}
		out = append(out, parseGenericValue(ctx, tool, providerName, path, v, fallback)...)
	}
	return collapseCumulative(out)
}

// collapseCumulative 处理「每条记录是整个会话累计量」的数据源
// （CodeWhale / Mistral Vibe 等）：同会话内 token 单调不减且至少 3 条时，
// 只保留最后一条，避免逐条累加造成多倍计费。
func collapseCumulative(events []model.Event) []model.Event {
	if len(events) < 3 {
		return events
	}
	bySession := map[string][]int{}
	for i, e := range events {
		bySession[e.SessionID] = append(bySession[e.SessionID], i)
	}
	drop := map[int]bool{}
	for _, idxs := range bySession {
		if len(idxs) < 3 {
			continue
		}
		cumulative := true
		for k := 1; k < len(idxs); k++ {
			prev := events[idxs[k-1]]
			cur := events[idxs[k]]
			if cur.Input < prev.Input || cur.Output < prev.Output || cur.CacheRead < prev.CacheRead {
				cumulative = false
				break
			}
			if cur.Input == prev.Input && cur.Output == prev.Output && cur.CacheRead == prev.CacheRead {
				continue
			}
		}
		if !cumulative {
			continue
		}
		// 只保留最后一条；其余丢弃，并把口径标成估算。
		for k := 0; k < len(idxs)-1; k++ {
			drop[idxs[k]] = true
		}
		last := &events[idxs[len(idxs)-1]]
		if last.CostBasis == "calculated" {
			last.CostBasis = "estimated"
		}
	}
	if len(drop) == 0 {
		return events
	}
	out := make([]model.Event, 0, len(events)-len(drop))
	for i, e := range events {
		if !drop[i] {
			out = append(out, e)
		}
	}
	return out
}

func parseGenericValue(ctx Context, tool, providerName, path string, v any, fallback time.Time) []model.Event {
	if arr, ok := v.([]any); ok {
		out := []model.Event{}
		for _, item := range arr {
			out = append(out, parseGenericValue(ctx, tool, providerName, path, item, fallback)...)
		}
		return out
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return nil
	}
	usage, ok := findUsage(obj, 0)
	if !ok {
		return nil
	}
	in := firstNum(usage, "input_tokens", "inputTokens", "prompt_tokens", "promptTokens", "input_token_count", "input")
	output := firstNum(usage, "output_tokens", "outputTokens", "completion_tokens", "completionTokens", "output_token_count", "output")
	cacheRead := firstNum(usage, "cache_read_input_tokens", "cacheReadInputTokens", "cache_read_tokens", "cacheReadTokens", "cached_tokens", "cachedTokens", "cached")
	cacheWrite := firstNum(usage, "cache_creation_input_tokens", "cacheCreationInputTokens", "cache_write_tokens", "cacheWriteTokens")
	if in+output+cacheRead+cacheWrite == 0 {
		return nil
	}
	if c, ok := usage["cache"].(map[string]any); ok {
		if cacheRead == 0 {
			cacheRead = firstNum(c, "read", "read_tokens", "readTokens", "cacheRead")
		}
		if cacheWrite == 0 {
			cacheWrite = firstNum(c, "write", "write_tokens", "writeTokens", "cacheWrite")
		}
	}

	name := firstStr(obj, "model", "modelID", "modelId", "model_name", "modelName", "llm")
	if name == "" {
		if m, ok := usage["model"].(string); ok {
			name = m
		}
	}
	if name == "" {
		name = firstStrFromAny(obj, "model")
	}
	if name == "" {
		name = "unknown"
	}

	ts := parseAnyTime(obj)
	if ts.IsZero() {
		ts = fallback
	}
	cwd := firstStr(obj, "cwd", "workspace", "workspacePath", "project", "projectPath", "path")
	if cwd == "" {
		cwd = firstStrFromAny(obj, "cwd")
	}
	session := firstStr(obj, "sessionId", "session_id", "conversationId", "conversation_id", "id", "requestId", "uuid")
	if session == "" {
		session = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	}
	billable := in
	if cacheRead > 0 && strings.Contains(strings.ToLower(tool), "codex") {
		billable = in - cacheRead
		if billable < 0 {
			billable = 0
		}
	}
	cost, priced := pricing.CostEx(name, billable, output, cacheRead, cacheWrite,
		pricing.Opts{Tool: tool, Discount: true})
	// generic 解析器靠字段名猜测，且对累计型/积分型记录无法保证口径，
	// 因此一律标 estimated：报表里能一眼筛掉，不进人均成本的实算分母。
	basis := "estimated"
	if !priced {
		basis = "unpriced"
	}
	if v, ok := obj["costUsd"]; ok {
		if f, ok := v.(float64); ok && f > 0 {
			cost = f
			priced = true
			basis = "recorded"
		}
	}
	// 积分制计费（如 Codebuff $0.01/credit）：直接按积分换算成美元。
	// costModel 记下「这笔钱不是 token 算的」，Reprice 才不会把它洗成 0。
	costModel := ""
	if basis != "recorded" {
		if credits := firstNum(usage, "credits", "credit", "credits_used", "creditsUsed"); credits > 0 {
			per := 0.01
			if v, ok := obj["creditUsd"].(float64); ok && v > 0 {
				per = v
			}
			cost = float64(credits) * per
			priced = true
			basis = "estimated"
			costModel = "credits"
		}
		// Copilot 的 AIU（nano AIU / 1e9）：按积分而非 token 价计。
		if aiu := firstNum(usage, "total_nano_aiu", "totalNanoAiu", "nano_aiu", "nanoAiu"); aiu > 0 {
			cost = float64(aiu) / 1e9
			priced = true
			basis = "estimated"
			costModel = "aiu"
		}
	}
	sum := sha1.Sum([]byte(fmt.Sprintf("%s|%s|%s|%d|%d|%d", path, session, name, in, output, cacheRead)))
	return []model.Event{{
		ID:         tool + ":" + hex.EncodeToString(sum[:8]),
		Time:       ts,
		Tool:       tool,
		Provider:   providerName,
		Model:      name,
		Project:    util.ProjectFromPath(cwd, ctx.Cfg.ProjectMap),
		CWD:        cwd,
		SessionID:  session,
		Input:      billable,
		Output:     output,
		CacheRead:  cacheRead,
		CacheWrite: cacheWrite,
		CostUSD:    cost,
		ListCostUSD: cost,
		Priced:     priced,
		Category:   model.Classify(tool, cacheRead > 0),
		SourceFile: path,
		CostBasis:  basis,
		CostModel:  costModel,
		Billing:    "per-usage",
	}}
}

func findUsage(v any, depth int) (map[string]any, bool) {
	if depth > 6 {
		return nil, false
	}
	switch x := v.(type) {
	case map[string]any:
		if hasTokenField(x) {
			return x, true
		}
		for _, k := range []string{"usage", "tokens", "token_usage", "tokenUsage", "metrics", "stats", "cost"} {
			if child, ok := x[k]; ok {
				if u, ok := findUsage(child, depth+1); ok {
					return u, true
				}
			}
		}
	case []any:
		for _, child := range x {
			if u, ok := findUsage(child, depth+1); ok {
				return u, true
			}
		}
	}
	return nil, false
}

func hasTokenField(m map[string]any) bool {
	for _, k := range []string{"input_tokens", "inputTokens", "prompt_tokens", "promptTokens", "input_token_count", "output_tokens", "outputTokens", "completion_tokens", "completionTokens", "cache_read_input_tokens", "cacheReadTokens"} {
		if _, ok := m[k]; ok {
			return true
		}
	}
	return false
}

func firstNum(m map[string]any, keys ...string) int64 {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			switch x := v.(type) {
			case float64:
				return int64(x)
			case int64:
				return x
			case int:
				return int64(x)
			case json.Number:
				if n, err := x.Int64(); err == nil {
					return n
				}
			}
		}
	}
	return 0
}

func firstStr(m map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, ok := m[k]; ok {
			if s, ok := v.(string); ok && s != "" {
				return s
			}
		}
	}
	return ""
}

func firstStrFromAny(v any, key string) string {
	switch x := v.(type) {
	case map[string]any:
		if s, ok := x[key].(string); ok {
			return s
		}
		for _, child := range x {
			if s := firstStrFromAny(child, key); s != "" {
				return s
			}
		}
	case []any:
		for _, child := range x {
			if s := firstStrFromAny(child, key); s != "" {
				return s
			}
		}
	}
	return ""
}

func parseAnyTime(m map[string]any) time.Time {
	for _, k := range []string{"timestamp", "time", "created_at", "createdAt", "ts", "startTime", "start_time", "date"} {
		v, ok := m[k]
		if !ok {
			continue
		}
		switch x := v.(type) {
		case string:
			if t := model.ParseTime(x); !t.IsZero() {
				return t
			}
		case float64:
			return fromEpoch(int64(x))
		case int64:
			return fromEpoch(x)
		case int:
			return fromEpoch(int64(x))
		}
	}
	return time.Time{}
}

func fromEpoch(v int64) time.Time {
	switch {
	case v > 1e12:
		return time.UnixMilli(v)
	case v > 1e9:
		return time.Unix(v, 0)
	default:
		return time.Time{}
	}
}