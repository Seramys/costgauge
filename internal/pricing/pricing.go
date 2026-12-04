package pricing

import (
	"crypto/sha1"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
)

//go:embed litellm-snapshot.json
var snapshotData []byte

// WebSearchCost is the flat per-request charge vendors bill for a server-side
// web search. Every priced model carries it; it is not a per-token rate.
const WebSearchCost = 0.01

// CacheWrite1hMultiplier scales the 5-minute cache-write rate for a 1-hour
// cache write. Anthropic publishes 1.6x; it is a single global constant
// because no other vendor bills a separate 1-hour cache tier.
const CacheWrite1hMultiplier = 1.6

// Tier is a published long-context price bracket. Rates are USD per 1M tokens,
// like Price. A request whose prompt crosses Threshold is billed at these
// rates instead of the base ones — a whole-request swap, not a marginal rate.
type Tier struct {
	Threshold  int64   `json:"threshold"`
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheWrite float64 `json:"cacheWrite,omitempty"`
	CacheRead  float64 `json:"cacheRead,omitempty"`
	HasCache   bool    `json:"-"`
	Fast       float64 `json:"fast,omitempty"`
	HasFast    bool    `json:"-"`
}

// Price 的单位是「美元 / 百万 token」。
type Price struct {
	Input      float64 `json:"input"`
	Output     float64 `json:"output"`
	CacheRead  float64 `json:"cacheRead"`
	CacheWrite float64 `json:"cacheWrite"`

	// WebSearch 是每次服务端 web search 的单价（美元/次）。
	WebSearch float64 `json:"webSearch,omitempty"`
	// Fast / Ultrafast 是加速档位倍率；0 或 1 表示无加速档。
	Fast      float64 `json:"fast,omitempty"`
	Ultrafast float64 `json:"ultrafast,omitempty"`
	// CacheWriteExplicit 表示价目源显式给出了 cache write 价，而非按 1.25x 推导。
	CacheWriteExplicit bool `json:"cacheWriteExplicit,omitempty"`
	// Tier 是长上下文档位；nil 表示该模型没有发布分档价。
	Tier *Tier `json:"tier,omitempty"`
	// Flex 是服务等级 flex 的独立价目；nil 表示该模型 flex 按标准价计。
	Flex *Price `json:"flex,omitempty"`
}

func (p Price) fastMul() float64 {
	if p.Fast > 0 {
		return p.Fast
	}
	return 1
}

// fillDefaults 补齐价目源未给出的推导价（cache write = 1.25x input,
// cache read = 0.1x input），与 codeburn 的 buildCosts 一致。
func (p *Price) fillDefaults() {
	if p.WebSearch == 0 {
		p.WebSearch = WebSearchCost
	}
	if p.CacheWrite == 0 && p.Input > 0 {
		p.CacheWrite = p.Input * 1.25
		p.CacheWriteExplicit = false
	} else if p.CacheWrite > 0 {
		p.CacheWriteExplicit = true
	}
	if p.CacheRead == 0 && p.Input > 0 {
		p.CacheRead = p.Input * 0.1
	}
}

// 手写覆盖：价目源给的是转售价或缺失，这里用厂商公布价修正。
var builtinOverrides = map[string]Price{
	"deepseek-v3.2":            {Input: 0.28, Output: 0.42, CacheRead: 0.028},
	"swe-2":                    {Input: 3, Output: 15, CacheRead: 0.3},
	"composer-2.5":             {Input: 0.5, Output: 2.5, CacheWrite: 0.5, CacheRead: 0.2},
	"composer-2":               {Input: 0.5, Output: 2.5, CacheWrite: 0.5, CacheRead: 0.2},
	"composer-1.5":             {Input: 3.5, Output: 17.5, CacheWrite: 3.5, CacheRead: 0.35},
	"composer-1":               {Input: 1.25, Output: 10, CacheWrite: 1.25, CacheRead: 0.125},
	"kimi-k2.7-code-highspeed": {Input: 1.9, Output: 8, CacheRead: 0.38},
	// Cursor 自家小模型
	"cursor-small": {Input: 0.25, Output: 1, CacheRead: 0.06},
}

// 内置别名：客户端/网关的写法 → 价目表里的规范 id。
var builtinAliases = map[string]string{
	"anthropic--claude-4.6-opus":   "claude-opus-4-6",
	"anthropic--claude-4.6-sonnet": "claude-sonnet-4-6",
	"anthropic--claude-4.5-opus":   "claude-opus-4-5",
	"anthropic--claude-4.5-sonnet": "claude-sonnet-4-5",
	"anthropic--claude-4.5-haiku":  "claude-haiku-4-5",
	"claude-haiku-4.5":             "claude-haiku-4-5",
	"claude-3.5-sonnet":            "claude-3-5-sonnet",
	"claude-3.7-sonnet":            "claude-3-7-sonnet",
	"claude-3.7-sonnet-thought":    "claude-3-7-sonnet",
	"claude-opus-4.1":              "claude-opus-4-1",
	"claude-opus-4.5":              "claude-opus-4-5",
	"claude-opus-4.6":              "claude-opus-4-6",
	"claude-opus-4.7":              "claude-opus-4-7",
	"claude-sonnet-4.5":            "claude-sonnet-4-5",
	"claude-sonnet-4.6":            "claude-sonnet-4-6",
	"claude-4-sonnet":              "claude-sonnet-4",
	"claude-4-sonnet-1m":           "claude-sonnet-4",
	"claude-4-sonnet-thinking":     "claude-sonnet-4",
	"claude-4.5-sonnet":            "claude-sonnet-4-5",
	"claude-4.5-sonnet-thinking":   "claude-sonnet-4-5",
	"claude-4.6-sonnet":            "claude-sonnet-4-6",
	"claude-4.6-sonnet-high":       "claude-sonnet-4-6",
	"claude-4.6-sonnet-low":        "claude-sonnet-4-6",
	"claude-4.6-sonnet-thinking":   "claude-sonnet-4-6",
	"claude-4-opus":                "claude-opus-4",
	"claude-4.5-opus":              "claude-opus-4-5",
	"claude-4.5-opus-high":         "claude-opus-4-5",
	"claude-4.5-opus-low":          "claude-opus-4-5",
	"claude-4.5-opus-medium":       "claude-opus-4-5",
	"claude-4.6-opus":              "claude-opus-4-6",
	"claude-4.6-opus-fast-mode":    "claude-opus-4-6",
	"claude-4.6-opus-high":         "claude-opus-4-6",
	"claude-4.6-opus-low":          "claude-opus-4-6",
	"claude-4.6-opus-medium":       "claude-opus-4-6",
	"claude-4.7-opus":              "claude-opus-4-7",
	"claude-4.7-opus-xhigh":        "claude-opus-4-7",
	"claude-4.5-haiku":             "claude-haiku-4-5",
	"claude-4.6-haiku":             "claude-haiku-4-5",
	"claude-4-6-sonnet-high":       "claude-sonnet-4-6",
	"claude-4-6-sonnet-low":        "claude-sonnet-4-6",
	"claude-4-6-sonnet-medium":     "claude-sonnet-4-6",
	"claude-4-6-sonnet-high-fast":  "claude-sonnet-4-6",
	"claude-opus-4-7-thinking-high": "claude-opus-4-7",
	"Claude Sonnet 4.6":            "claude-sonnet-4-6",
	"Claude Sonnet 4.5":            "claude-sonnet-4-5",
	"Claude Haiku 4.5":             "claude-haiku-4-5",
	"Claude Opus 4.6":              "claude-opus-4-6",

	// 各客户端的 auto 档：落到该客户端实际路由的模型。
	"cursor-auto":       "claude-sonnet-4-5",
	"cursor-agent-auto": "claude-sonnet-4-5",
	"copilot-auto":      "claude-sonnet-4-5",
	"copilot-openai-auto":    "gpt-5.3-codex",
	"copilot-anthropic-auto": "claude-sonnet-4-5",
	"ibm-bob-auto":           "claude-sonnet-4-5",
	"kiro-auto":              "claude-sonnet-4-5",
	"quickdesk-auto":         "claude-sonnet-4-5",
	"cline-auto":             "claude-sonnet-4-5",
	"openclaw-auto":          "claude-sonnet-4-5",
	"qwen-auto":              "claude-sonnet-4-5",
	"warp-auto-efficient":    "gpt-5.3-codex",
	"warp-auto-powerful":     "claude-opus-4-6",
	"codex-auto-review":      "gpt-5.6-luna",
	"gpt-reserve":            "gpt-5.6-luna",
	"gpt-5.3-spark":          "gpt-5.3-codex-spark",
	"grok-build":             "grok-build-0.1",
	"grokbot-auto":           "grok-4.6",
	"grok-bot-automation":    "grok-4.6",
	"grok-bot-cua":           "grok-4.6",
	"grok-bot-default":       "grok-4.6",
	"grok-4.6-high":          "grok-4.6",
	"grok-4.6-high-fast":     "grok-4.6",
	"cursor-grok-4.6-high":      "grok-4.6",
	"cursor-grok-4.6-high-fast": "grok-4.6",
	"kimi-auto":              "kimi-k2-thinking",
	"kimi-code":              "kimi-k2.7-code",
	"kimi-for-coding":        "kimi-k2.7-code",
	"kimi-for-coding-highspeed": "kimi-k2.7-code-highspeed",
	"k3":        "kimi-k3",
	"k3-agent":  "kimi-k3",
	"k2d6-agent": "kimi-k2p6",
	"mimo-v2-flash":   "xiaomi/mimo-v2-flash",
	"mimo-v2.5-pro":   "xiaomi/mimo-v2.5-pro",
	"mimo-v2.5":       "xiaomi/mimo-v2.5",
	"kat-coder-pro-v1": "kwaipilot/kat-coder-pro",
	"orcarouter/fusion":       "openai/gpt-oss-120b",
	"orcarouter/fusion-flash": "openai/gpt-oss-120b",
	"orcarouter/fusion-mini":  "openai/gpt-oss-120b",

	// OpenAI / Gemini 客户端的变体写法
	"gpt-5-fast":          "gpt-5",
	"gpt-5.2-low":         "gpt-5",
	"gpt-5.1-codex-high":  "gpt-5.3-codex",
	"gemini-3.1-pro":      "gemini-3.1-pro-preview",
	"gemini-3-flash":      "gemini-3-flash-preview",
	"gemini-3.1-pro-high": "gemini-3.1-pro-preview",
	"gemini-3.1-pro-low":  "gemini-3.1-pro-preview",
	"gemini-3-flash-agent": "gemini-3-flash-preview",
	"gemini-3.5-flash-high":   "gemini-3.5-flash",
	"gemini-3.5-flash-medium": "gemini-3.5-flash",
	"gemini-3.5-flash-low":    "gemini-3.5-flash",
	"gemini-3-pro":            "gemini-3-pro-preview",
	"gemini-3.1-flash-image":  "gemini-3.1-flash-image-preview",
	"gemini-3.1-flash-lite":   "gemini-3.1-flash-lite-preview",

	// glm 的裸 id 在快照里已有正确行（zai/ 与裸 id 同为实付价），
	// 不要指向 z-ai/（那是 OpenRouter 转售价，输出价高一个量级）。
}

var (
	mu        sync.RWMutex
	overlay   = map[string]Price{}
	aliases   = map[string]string{}
	discounts = map[string]float64{}
	priceDir  string

	// flatRate / flatRateRemoved 是订阅制 SKU（$0 是正确的成本）。
	flatRate        = map[string]bool{}
	flatRateRemoved = map[string]bool{}
	// localSavings 是本地模型 → 付费基线（本地调用记 $0，节省额按基线算）。
	localSavings = map[string]string{}
	// proxyPaths 是走订阅代理的项目路径（API 等价成本标为订阅已覆盖）。
	proxyPaths = []string{}

	// catalog 是价目主表（内嵌快照 + 手写覆盖 + 用户覆盖），键为规范化 id。
	catalog   = map[string]Price{}
	lowerIdx  map[string]string // 小写 id → 主表键
	sortedKey []string          // 按长度倒序，供最长前缀匹配
	nsSet     map[string]bool   // 价目表里出现过的厂商命名空间
	loaded    bool
)

// Init 加载用户价格覆盖、模型别名与企业折扣（~/.meter）。
func Init(dir string) {
	priceDir = dir
	mu.Lock()
	defer mu.Unlock()
	ensureLoaded()
	if data, err := os.ReadFile(filepath.Join(dir, "prices.json")); err == nil {
		var raw map[string]Price
		if json.Unmarshal(data, &raw) == nil {
			for k, v := range raw {
				n := Normalize(k)
				v.fillDefaults()
				overlay[n] = v
				catalog[n] = v
			}
			rebuildIndex()
		}
	}
	var cfg struct {
		Aliases           map[string]string  `json:"aliases"`
		Discounts         map[string]float64 `json:"discounts"`
		FlatRateModels    []string           `json:"flatRateModels"`
		FlatRateRemoved   []string           `json:"flatRateModelsRemoved"`
		LocalModelSavings map[string]string  `json:"localModelSavings"`
		ProxyPaths        []string           `json:"proxyPaths"`
	}
	if data, err := os.ReadFile(filepath.Join(dir, "config.json")); err == nil {
		if json.Unmarshal(data, &cfg) == nil {
			if cfg.Aliases != nil {
				aliases = cfg.Aliases
			}
			if cfg.Discounts != nil {
				discounts = cfg.Discounts
			}
			setFlatRateLocked(cfg.FlatRateModels, cfg.FlatRateRemoved)
			if cfg.LocalModelSavings != nil {
				localSavings = cfg.LocalModelSavings
			}
			proxyPaths = cfg.ProxyPaths
		}
	}
}

func SetAliases(m map[string]string) {
	mu.Lock()
	aliases = m
	mu.Unlock()
}

func SetDiscounts(m map[string]float64) {
	mu.Lock()
	discounts = m
	mu.Unlock()
}

// SetFlatRate 设置订阅制 SKU 集合（含内置族）与显式排除集。
func SetFlatRate(models, removed []string) {
	mu.Lock()
	setFlatRateLocked(models, removed)
	mu.Unlock()
}

func setFlatRateLocked(models, removed []string) {
	flatRate = map[string]bool{}
	flatRateRemoved = map[string]bool{}
	for _, m := range models {
		if k := flatRateLeaf(m); k != "" {
			flatRate[k] = true
		}
	}
	for _, m := range removed {
		if k := flatRateLeaf(m); k != "" {
			flatRateRemoved[k] = true
		}
	}
}

// SetLocalSavings 设置本地模型 → 付费基线映射。
func SetLocalSavings(m map[string]string) {
	mu.Lock()
	localSavings = m
	mu.Unlock()
}

// SetProxyPaths 设置走订阅代理的项目路径。
func SetProxyPaths(paths []string) {
	mu.Lock()
	proxyPaths = paths
	mu.Unlock()
}

// flatRateLeaf 取 SKU 叶子名：去 @ 后缀、日期后缀、路径前缀，小写。
func flatRateLeaf(model string) string {
	m := strings.TrimSpace(model)
	if i := strings.Index(m, "@"); i > 0 {
		m = m[:i]
	}
	if i := strings.LastIndex(m, "-"); i > 0 && len(m)-i == 9 && isDigits(m[i+1:]) {
		m = m[:i]
	}
	if i := strings.LastIndex(m, "/"); i >= 0 && i < len(m)-1 {
		m = m[i+1:]
	}
	return strings.ToLower(m)
}

// builtinFlatRateLeaf 判断叶子是否属于内置的订阅制 SKU 族。
func builtinFlatRateLeaf(leaf string) bool {
	if leaf == "auto" || leaf == "auto-genius" {
		return true
	}
	return strings.HasPrefix(leaf, "grok-composer-") || strings.HasPrefix(leaf, "warp-auto-")
}

// IsFlatRate 判断模型是否按订阅计费（$0 是正确的成本，不是缺价）。
func IsFlatRate(model string) bool {
	mu.RLock()
	defer mu.RUnlock()
	leaf := flatRateLeaf(model)
	if leaf == "" {
		return false
	}
	if flatRateRemoved[leaf] {
		return false
	}
	return flatRate[leaf] || builtinFlatRateLeaf(leaf)
}

// LocalSavingsBaseline 返回本地模型映射的付费基线；没有映射返回空。
func LocalSavingsBaseline(model string) string {
	mu.RLock()
	defer mu.RUnlock()
	if b, ok := localSavings[model]; ok {
		return b
	}
	// 原始 id 未命中时用叶子名再试一次。
	if b, ok := localSavings[flatRateLeaf(model)]; ok {
		return b
	}
	return ""
}

// LocalSavings 计算本地调用的基线等价成本（即「省了多少」）。
// 没有映射或基线未知时返回 0, false。
func LocalSavings(model string, input, output, cacheRead, cacheWrite int64, o Opts) (float64, bool) {
	baseline := LocalSavingsBaseline(model)
	if baseline == "" {
		return 0, false
	}
	return CostEx(baseline, input, output, cacheRead, cacheWrite, o)
}

// IsProxyPath 判断项目 cwd 是否在订阅代理路径下。
func IsProxyPath(cwd string) bool {
	if cwd == "" {
		return false
	}
	mu.RLock()
	defer mu.RUnlock()
	clean := filepath.Clean(cwd)
	for _, p := range proxyPaths {
		want := filepath.Clean(expandHome(p))
		if clean == want || strings.HasPrefix(clean, want+string(filepath.Separator)) {
			return true
		}
	}
	return false
}

func expandHome(p string) string {
	if !strings.HasPrefix(p, "~") {
		return p
	}
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return p
	}
	rest := strings.TrimPrefix(p, "~")
	rest = strings.TrimLeft(rest, `/\`)
	if rest == "" {
		return h
	}
	return filepath.Join(h, rest)
}

// snapshotEntry 是内嵌快照的元组：
// [input, output, cacheWrite, cacheRead, fast, tier, flex, ultrafast]
// 费率单位是「美元/token」。
type snapshotEntry []any

func num(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	}
	return 0, false
}

func tupleToPrice(raw snapshotEntry) (Price, bool) {
	if len(raw) < 2 {
		return Price{}, false
	}
	in, ok1 := num(raw[0])
	out, ok2 := num(raw[1])
	if !ok1 || !ok2 {
		return Price{}, false
	}
	if in < 0 || out < 0 {
		return Price{}, false
	}
	p := Price{Input: in * 1e6, Output: out * 1e6}
	explicit := false
	if len(raw) > 2 {
		if v, ok := num(raw[2]); ok {
			p.CacheWrite = v * 1e6
			explicit = true
		}
	}
	if len(raw) > 3 {
		if v, ok := num(raw[3]); ok {
			p.CacheRead = v * 1e6
		}
	}
	if len(raw) > 4 {
		if v, ok := num(raw[4]); ok && v > 0 {
			p.Fast = v
		}
	}
	if len(raw) > 5 {
		if t, ok := raw[5].(map[string]any); ok {
			tier := &Tier{}
			if v, ok := num(t["threshold"]); ok {
				tier.Threshold = int64(v)
			}
			if v, ok := num(t["input"]); ok {
				tier.Input = v * 1e6
			}
			if v, ok := num(t["output"]); ok {
				tier.Output = v * 1e6
			}
			if v, ok := num(t["cacheWrite"]); ok {
				tier.CacheWrite = v * 1e6
				tier.HasCache = true
			}
			if v, ok := num(t["cacheRead"]); ok {
				tier.CacheRead = v * 1e6
				tier.HasCache = true
			}
			if v, ok := num(t["fast"]); ok && v > 0 {
				tier.Fast = v
				tier.HasFast = true
			}
			if tier.Threshold > 0 {
				p.Tier = tier
			}
		}
	}
	if len(raw) > 6 {
		if flex, ok := raw[6].([]any); ok {
			if fp, ok := tupleToPrice(snapshotEntry(flex)); ok {
				p.Flex = &fp
			}
		}
	}
	if len(raw) > 7 {
		if v, ok := num(raw[7]); ok && v > 0 {
			p.Ultrafast = v
		}
	}
	p.CacheWriteExplicit = explicit
	if !explicit {
		p.CacheWrite = 0
	}
	p.fillDefaults()
	return p, true
}

// ensureLoaded 解析内嵌快照，构建价目主表与索引。调用方需持锁。
func ensureLoaded() {
	if loaded {
		return
	}
	loaded = true
	catalog = map[string]Price{}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(snapshotData, &raw); err == nil {
		for name, body := range raw {
			var tuple snapshotEntry
			if json.Unmarshal(body, &tuple) != nil {
				continue
			}
			if p, ok := tupleToPrice(tuple); ok && (p.Input > 0 || p.Output > 0) {
				catalog[name] = p
			}
		}
	}
	for k, v := range builtinOverrides {
		v.fillDefaults()
		catalog[k] = v
	}
	rebuildIndex()
}

// rebuildIndex 重算「按长度倒序的键」与「小写索引」。调用方需持锁。
func rebuildIndex() {
	sortedKey = sortedKey[:0]
	lowerIdx = map[string]string{}
	for k := range catalog {
		sortedKey = append(sortedKey, k)
		lk := strings.ToLower(k)
		if _, ok := lowerIdx[lk]; !ok {
			lowerIdx[lk] = k
		}
	}
	sort.Slice(sortedKey, func(i, j int) bool { return len(sortedKey[i]) > len(sortedKey[j]) })
	nsSet = map[string]bool{}
	for _, extra := range []string{
		"cp", "cline-pass", "cline-free", "cmd", "antigravity", "orcarouter", "cliproxy",
		"litellm_proxy", "openai_like", "zhipu", "mimo", "kimi", "zcode",
	} {
		nsSet[extra] = true
	}
	for k := range catalog {
		if i := strings.Index(k, "/"); i > 0 {
			nsSet[strings.ToLower(k[:i])] = true
		}
	}
	delete(nsSet, "ollama")
}

// Normalize 做最小规范化：小写、去 models/ 前缀、下划线转连字符。
// 注意它不剥厂商命名空间——剥壳在 lookup 流程里按已知命名空间进行。
func Normalize(m string) string {
	s := strings.ToLower(strings.TrimSpace(m))
	s = strings.TrimPrefix(s, "models/")
	s = strings.ReplaceAll(s, "_", "-")
	return s
}

// stripVariant 去掉常见的非语义后缀：@xxx、-20250929、[1m]。
func stripVariant(m string) string {
	if i := strings.Index(m, "@"); i > 0 {
		m = m[:i]
	}
	if i := strings.Index(m, "["); i > 0 {
		m = m[:i]
	}
	if i := strings.LastIndex(m, "-"); i > 0 && len(m)-i == 9 {
		if isDigits(m[i+1:]) {
			m = m[:i]
		}
	}
	return m
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// routerPrefixes 是网关/路由器的包装前缀，剥掉后才是真实上游 id。
var routerPrefixes = []string{
	"omniroute:", "cp/", "cline-pass/", "cline-free/", "cmd/",
	"antigravity/", "orcarouter/", "cliproxy/",
}

func peelRouter(m string) []string {
	out := []string{}
	seen := map[string]bool{}
	push := func(v string) {
		if v == "" || seen[v] {
			return
		}
		seen[v] = true
		out = append(out, v)
	}
	push(m)
	cur := m
	for {
		peeled := false
		for _, p := range routerPrefixes {
			if strings.HasPrefix(strings.ToLower(cur), p) {
				cur = cur[len(p):]
				push(cur)
				peeled = true
			}
		}
		if !peeled {
			break
		}
	}
	return out
}

// stripKnownNamespace 只剥一层「价目表认识的厂商命名空间」。
// 不认识的 provider/model 原样保留，避免把未知 id 误配到同名模型上。
func stripKnownNamespace(m string) string {
	i := strings.Index(m, "/")
	if i <= 0 {
		return m
	}
	if nsSet[strings.ToLower(m[:i])] {
		return m[i+1:]
	}
	return m
}

func canonicalName(m string) string {
	c := stripVariant(strings.TrimSpace(m))
	if _, ok := builtinAliases[c]; ok {
		return c
	}
	if _, ok := builtinAliases[strings.ToLower(c)]; ok {
		return c
	}
	return stripKnownNamespace(c)
}

// resolveAlias 依次查用户别名、内置别名。
func resolveAlias(m string) string {
	mu.RLock()
	defer mu.RUnlock()
	return resolveAliasLocked(m)
}

// resolveAliasLocked 同 resolveAlias，但要求调用方已持锁。
func resolveAliasLocked(m string) string {
	if u, ok := aliases[m]; ok && u != "" {
		return u
	}
	if b, ok := builtinAliases[m]; ok {
		return b
	}
	if b, ok := builtinAliases[strings.ToLower(m)]; ok {
		return b
	}
	return m
}

// CanonicalID 返回用于报表合并的规范模型 id（别名解析 + 去壳到叶子）。
func CanonicalID(model string) string {
	mu.RLock()
	defer mu.RUnlock()
	ensureLoaded()
	n := Normalize(model)
	id := resolveAliasLocked(canonicalName(n))
	if i := strings.LastIndex(id, "/"); i >= 0 && i < len(id)-1 {
		id = resolveAliasLocked(canonicalName(id[i+1:]))
	}
	return id
}

// lookupLocked 在主表里按 codeburn 的顺序解析：精确 → 规范 → 路由剥壳 → 最长前缀 → 大小写兜底。
// 调用方需持锁。
func lookupLocked(model string) (Price, bool) {
	withPrefix := stripVariant(strings.TrimSpace(model))
	cn := canonicalName(model)
	canon := resolveAliasLocked(cn)

	if p, ok := catalog[withPrefix]; ok {
		return p, true
	}
	if p, ok := catalog[canon]; ok {
		return p, true
	}
	for _, cand := range peelRouter(model) {
		for _, form := range []string{cand, canonicalName(cand)} {
			aliased := resolveAliasLocked(form)
			if p, ok := catalog[aliased]; ok {
				return p, true
			}
			if p, ok := catalog[form]; ok {
				return p, true
			}
		}
	}
	for _, k := range sortedKey {
		if canon == k {
			return catalog[k], true
		}
		if strings.HasPrefix(canon, k+"-") {
			rest := canon[len(k)+1:]
			// claude-opus-4-9 不是 claude-opus-4
			if len(rest) <= 2 && isDigits(strings.TrimRight(rest, ".")) {
				continue
			}
			return catalog[k], true
		}
	}
	if key, ok := lowerIdx[strings.ToLower(canon)]; ok {
		return catalog[key], true
	}
	if key, ok := lowerIdx[strings.ToLower(withPrefix)]; ok {
		return catalog[key], true
	}
	// 去 :thinking / :cloud / -TEE 变体后缀后再试一次
	for _, suffix := range []string{":thinking", ":cloud", "-tee"} {
		if strings.HasSuffix(strings.ToLower(canon), suffix) {
			if p, ok := catalog[canon[:len(canon)-len(suffix)]]; ok {
				return p, true
			}
		}
	}
	return Price{}, false
}

// Lookup 返回模型价目。未命中返回 ok=false。
func Lookup(model string) (Price, bool) {
	mu.Lock()
	defer mu.Unlock()
	ensureLoaded()
	return lookupLocked(model)
}

// Opts 描述一次调用中影响计价的额外维度。
type Opts struct {
	// Speed 是服务档位："" / "standard"、"fast"、"flex"、"ultrafast"。
	Speed string
	// WebSearch 是本次调用的服务端 web search 次数。
	WebSearch int64
	// CacheWrite1h 是 cache write 中按 1 小时价计费的部分（含于 CacheWrite 总量）。
	CacheWrite1h int64
	// Tool 是采集来源（claude/codex/antigravity…）。长上下文档位只对这些
	// 已验证会转嫁厂商加价的来源生效。
	Tool string
	// TierPromptTokens 覆盖分档判断用的 prompt token 数；0 表示用
	// input + cacheRead + cacheWrite。
	TierPromptTokens int64
	// Discount 为 true 时应用企业合同折扣。
	Discount bool
}

// tieredPricingTools 是已验证「厂商长上下文加价会转嫁到账单」的来源。
var tieredPricingTools = map[string]bool{"codex": true, "antigravity": true, "claude": true}

// tiersFor 在 prompt 超过阈值时返回该请求适用的档位价目。
func tiersFor(p Price, promptTokens int64, tool string) Price {
	if !tieredPricingTools[strings.ToLower(tool)] || p.Tier == nil {
		return p
	}
	t := p.Tier
	if promptTokens <= t.Threshold {
		return p
	}
	out := p
	out.Input = t.Input
	out.Output = t.Output
	if t.HasCache {
		if t.CacheWrite > 0 {
			out.CacheWrite = t.CacheWrite
		}
		if t.CacheRead > 0 {
			out.CacheRead = t.CacheRead
		}
	}
	if t.HasFast {
		out.Fast = t.Fast
	}
	return out
}

// Cost 返回美元成本与是否命中价格表（基础四价，兼容旧调用点）。
func Cost(model string, input, output, cacheRead, cacheWrite int64) (float64, bool) {
	return CostEx(model, input, output, cacheRead, cacheWrite, Opts{})
}

// CostEx 是完整计价：分档、加速档、缓存 1h 分价、web search、按 token 类折扣。
func CostEx(model string, input, output, cacheRead, cacheWrite int64, o Opts) (float64, bool) {
	p, ok := Lookup(model)
	if !ok {
		return 0, false
	}
	return costWithPrice(model, p, input, output, cacheRead, cacheWrite, o), true
}

func costWithPrice(model string, p Price, input, output, cacheRead, cacheWrite int64, o Opts) float64 {
	safe := func(n int64) float64 {
		if n <= 0 {
			return 0
		}
		return float64(n)
	}
	cw1h := o.CacheWrite1h
	if cw1h > cacheWrite {
		cw1h = cacheWrite
	}
	if cw1h < 0 {
		cw1h = 0
	}
	cw5m := cacheWrite - cw1h

	prompt := o.TierPromptTokens
	if prompt == 0 {
		prompt = input + cacheRead + cacheWrite
	}

	speed := strings.ToLower(o.Speed)
	base := p
	if speed == "flex" && p.Flex != nil {
		base = *p.Flex
	}
	eff := tiersFor(base, prompt, o.Tool)

	mult := 1.0
	switch speed {
	case "fast":
		mult = eff.fastMul()
	case "ultrafast":
		if eff.Ultrafast > 0 {
			mult = eff.Ultrafast
		}
	}

	dIn, dOut, dCW, dCR, dOther := 1.0, 1.0, 1.0, 1.0, 1.0
	if o.Discount {
		dIn = discountFactor(model, o.Tool, "input")
		dOut = discountFactor(model, o.Tool, "output")
		dCW = discountFactor(model, o.Tool, "cacheWrite")
		dCR = discountFactor(model, o.Tool, "cacheRead")
		dOther = discountFactor(model, o.Tool, "")
	}

	c := safe(input)*eff.Input/1e6*dIn +
		safe(output)*eff.Output/1e6*dOut +
		safe(cw5m)*eff.CacheWrite/1e6*dCW +
		safe(cw1h)*eff.CacheWrite*CacheWrite1hMultiplier/1e6*dCW +
		safe(cacheRead)*eff.CacheRead/1e6*dCR +
		safe(o.WebSearch)*eff.WebSearch*dOther
	return round6(mult * c)
}

// discountFactor 解析按 token 类的折扣。作用域优先级：
// model:kind > model > provider:kind > provider。
func discountFactor(model, tool, kind string) float64 {
	mu.RLock()
	defer mu.RUnlock()
	if len(discounts) == 0 {
		return 1
	}
	cn := canonicalName(model)
	ids := []string{model, stripVariant(model), cn, resolveAliasLocked(cn)}
	scopes := []string{}
	if kind != "" {
		for _, id := range ids {
			scopes = append(scopes, id+":"+kind)
		}
	}
	scopes = append(scopes, ids...)
	if tool != "" {
		if kind != "" {
			scopes = append(scopes, tool+":"+kind)
		}
		scopes = append(scopes, tool)
	}
	for _, s := range scopes {
		if d, ok := discounts[s]; ok {
			return 1 - d/100
		}
	}
	return 1
}

func round6(v float64) float64 {
	return float64(int64(v*1e6+0.5)) / 1e6
}

// SetAll 批量写入覆盖价格并持久化。
func SetAll(m map[string]Price) error {
	mu.Lock()
	ensureLoaded()
	for k, v := range m {
		n := Normalize(k)
		v.fillDefaults()
		overlay[n] = v
		catalog[n] = v
	}
	rebuildIndex()
	mu.Unlock()
	return save()
}

// Override 写入用户价格覆盖并持久化。
func Override(model string, p Price) error {
	mu.Lock()
	ensureLoaded()
	n := Normalize(model)
	p.fillDefaults()
	overlay[n] = p
	catalog[n] = p
	rebuildIndex()
	mu.Unlock()
	return save()
}

// RemoveOverride 删除用户价目覆盖（内置价目不受影响）。
func RemoveOverride(model string) error {
	mu.Lock()
	ensureLoaded()
	n := Normalize(model)
	delete(overlay, n)
	// 内存主表也要回退到内置价目，否则本进程内仍是旧覆盖价。
	if b, ok := builtinOverrides[n]; ok {
		b.fillDefaults()
		catalog[n] = b
	} else {
		delete(catalog, n)
	}
	rebuildIndex()
	mu.Unlock()
	return save()
}

func save() error {
	if priceDir == "" {
		return nil
	}
	mu.RLock()
	data, err := json.MarshalIndent(overlay, "", "  ")
	mu.RUnlock()
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(priceDir, "prices.json"), data, 0o600)
}

// Entry 是价目表的一行。
type Entry struct {
	Model string
	Price Price
	// Source 为 builtin（内嵌快照/手写）、overlay（用户覆盖）。
	Source string
}

// List 返回内置（精选）+ 用户覆盖价格表（按名称排序）。
func List() []Entry {
	mu.RLock()
	defer mu.RUnlock()
	ensureLoaded()
	out := []Entry{}
	seen := map[string]bool{}
	for k, v := range builtinOverrides {
		out = append(out, Entry{Model: k, Price: v, Source: "builtin"})
		seen[k] = true
	}
	for k, v := range overlay {
		out = append(out, Entry{Model: k, Price: v, Source: "overlay"})
		seen[k] = true
	}
	_ = seen
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	return out
}

// CatalogSize 返回内置快照收录的模型数。
func CatalogSize() int {
	mu.RLock()
	defer mu.RUnlock()
	ensureLoaded()
	return len(catalog)
}

// Fingerprint 返回当前价目配置的稳定指纹：覆盖、别名、折扣、订阅 SKU、
// 本地节省基线任一变化都会改变它。服务端把它记进每条事件（PriceVersion），
// 之后「按当时的价格重算」就有依据。
func Fingerprint() string {
	mu.RLock()
	defer mu.RUnlock()
	ensureLoaded()
	h := sha1.New()
	fmt.Fprintf(h, "catalog=%d\n", len(catalog))
	writeSorted := func(title string, pairs []string) {
		fmt.Fprintf(h, "[%s]\n", title)
		sort.Strings(pairs)
		for _, p := range pairs {
			h.Write([]byte(p))
			h.Write([]byte("\n"))
		}
	}
	ov := make([]string, 0, len(overlay))
	for k, v := range overlay {
		b, _ := json.Marshal(v)
		ov = append(ov, k+"="+string(b))
	}
	writeSorted("overlay", ov)
	al := make([]string, 0, len(aliases))
	for k, v := range aliases {
		al = append(al, k+"="+v)
	}
	writeSorted("aliases", al)
	ds := make([]string, 0, len(discounts))
	for k, v := range discounts {
		ds = append(ds, fmt.Sprintf("%s=%v", k, v))
	}
	writeSorted("discounts", ds)
	fr := make([]string, 0, len(flatRate)+len(flatRateRemoved))
	for k := range flatRate {
		fr = append(fr, "+"+k)
	}
	for k := range flatRateRemoved {
		fr = append(fr, "-"+k)
	}
	writeSorted("flatrate", fr)
	ls := make([]string, 0, len(localSavings))
	for k, v := range localSavings {
		ls = append(ls, k+"="+v)
	}
	writeSorted("localsavings", ls)
	pp := append([]string(nil), proxyPaths...)
	writeSorted("proxypaths", pp)
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// Version 是指纹的整数形式，落在事件的 priceVersion 字段里。
func Version() int {
	f := Fingerprint()
	var v int64
	for i := 0; i+8 <= len(f); i += 8 {
		n, err := strconv.ParseInt(f[i:i+8], 16, 64)
		if err != nil {
			return 0
		}
		v ^= n
	}
	return int(v & 0x7fffffff)
}

// Search 在完整价目表里按子串搜索模型（供 price list 使用）。
func Search(q string, limit int) []Entry {
	mu.RLock()
	defer mu.RUnlock()
	ensureLoaded()
	q = strings.ToLower(strings.TrimSpace(q))
	out := []Entry{}
	for k, v := range catalog {
		if q != "" && !strings.Contains(strings.ToLower(k), q) {
			continue
		}
		out = append(out, Entry{Model: k, Price: v, Source: "builtin"})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Model < out[j].Model })
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// LiteLLM 价格拉取（可选，失败不影响内嵌价目）。
type litellmEntry struct {
	InputCostPerToken           float64 `json:"input_cost_per_token"`
	OutputCostPerToken          float64 `json:"output_cost_per_token"`
	CacheReadInputTokenCost     float64 `json:"cache_read_input_token_cost"`
	CacheCreationInputTokenCost float64 `json:"cache_creation_input_token_cost"`
}

func ParseLiteLLM(data []byte) (map[string]Price, error) {
	var raw map[string]litellmEntry
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, err
	}
	out := map[string]Price{}
	for k, v := range raw {
		if v.InputCostPerToken == 0 && v.OutputCostPerToken == 0 {
			continue
		}
		p := Price{
			Input:      v.InputCostPerToken * 1e6,
			Output:     v.OutputCostPerToken * 1e6,
			CacheRead:  v.CacheReadInputTokenCost * 1e6,
			CacheWrite: v.CacheCreationInputTokenCost * 1e6,
		}
		p.fillDefaults()
		out[Normalize(k)] = p
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("price payload is empty")
	}
	return out, nil
}
