package policy

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/model"
)

type Rule struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
	Action  string `json:"action"` // block | warn
	Value   string `json:"value,omitempty"`
}

type document struct {
	Version int    `json:"version"`
	Rules   []Rule `json:"rules"`
}

type Decision struct {
	Block  bool
	Warn   bool
	Reason string
	RuleID string
}

func DefaultRules() []Rule {
	return []Rule{
		{ID: "budget-guard", Name: "预算 100% 时阻断", Enabled: true, Action: "block"},
		{ID: "customer-data", Name: "阻断客户数据外发", Enabled: true, Action: "block"},
		{ID: "force-push", Name: "禁止 force push", Enabled: true, Action: "block"},
		{ID: "model-allowlist", Name: "模型白名单", Enabled: false, Action: "warn", Value: "claude-sonnet-4-5,gpt-5.1,gemini-3-pro"},
	}
}

func Load(dir string) []Rule {
	data, err := os.ReadFile(filepath.Join(dir, "policies.json"))
	if err != nil {
		return DefaultRules()
	}
	var d document
	if json.Unmarshal(data, &d) != nil || len(d.Rules) == 0 {
		return DefaultRules()
	}
	return d.Rules
}

func Find(rules []Rule, id string) *Rule {
	for i := range rules {
		if rules[i].ID == id {
			return &rules[i]
		}
	}
	return nil
}

func enabled(rules []Rule, id string) *Rule {
	r := Find(rules, id)
	if r != nil && r.Enabled {
		return r
	}
	return nil
}

var (
	forcePushRe = regexp.MustCompile(`git\s+push\b[^\n]*(--force\b|--force-with-lease\b|\s-f\b|\s-f$)`)
	outboundRe  = regexp.MustCompile(`\b(curl|wget|nc|netcat|scp|rsync|httpie|http)\b`)
	sensitiveRe = regexp.MustCompile(`(\.env\b|id_rsa|id_ed25519|\.ssh/|\.aws/credentials|\.kube/config|credentials\.json|secrets?\.(json|yaml|yml)|access[_-]?token|api[_-]?key)`)
	externalRe  = regexp.MustCompile(`https?://|ftp://|@[a-z0-9.-]+\.[a-z]{2,}`)
)

// Evaluate 根据策略与一次工具调用决定放行还是阻断。
// tool 是 Claude Code 的 tool_name，input 是 tool_input。
func Evaluate(rules []Rule, tool string, input map[string]any, cfg *config.Config) Decision {
	enforce := cfg == nil || cfg.PolicyEnforce
	block := func(rule *Rule, reason string) Decision {
		d := Decision{Reason: reason, RuleID: rule.ID}
		if enforce && rule.Action == "block" {
			d.Block = true
		} else {
			d.Warn = true
		}
		return d
	}

	cmd := strings.ToLower(fmt.Sprint(input["command"]))
	filePath := strings.ToLower(fmt.Sprint(input["file_path"]))
	if filePath == "<nil>" {
		filePath = strings.ToLower(fmt.Sprint(input["path"]))
	}

	switch tool {
	case "Bash", "Shell", "Terminal":
		if r := enabled(rules, "force-push"); r != nil && forcePushRe.MatchString(cmd) {
			return block(r, "检测到 git push --force。团队策略禁止强制推送，请改用普通 push 或新建分支。")
		}
		if r := enabled(rules, "customer-data"); r != nil && outboundRe.MatchString(cmd) && sensitiveRe.MatchString(cmd) {
			return block(r, "命令同时包含外发工具与敏感文件（密钥/凭证/环境变量）。团队策略禁止把这类数据发到外部。")
		}
		if r := enabled(rules, "customer-data"); r != nil && externalRe.MatchString(cmd) && sensitiveRe.MatchString(cmd) {
			return block(r, "命令包含外部地址与敏感文件，疑似数据外发。")
		}
	case "Write", "Edit", "MultiEdit", "NotebookEdit":
		if r := enabled(rules, "customer-data"); r != nil && sensitiveRe.MatchString(filePath) {
			base := strings.ToLower(filepath.Base(filePath))
			// 允许写入 .env.example 这类模板
			if !strings.HasSuffix(base, ".example") && !strings.HasSuffix(base, ".sample") {
				return block(r, "目标文件看起来是密钥/凭证文件（"+filepath.Base(filePath)+"）。团队策略禁止 Agent 写入这类文件。")
			}
		}
	}
	return Decision{}
}

type Violation struct {
	Model string
	Calls int
	Cost  float64
}

// AuditModels 按模型白名单审计事件（用于事后检查，不能预阻断）。
func AuditModels(events []model.Event, rules []Rule) []Violation {
	r := enabled(rules, "model-allowlist")
	if r == nil || strings.TrimSpace(r.Value) == "" {
		return nil
	}
	allow := map[string]bool{}
	for _, m := range strings.Split(r.Value, ",") {
		allow[strings.ToLower(strings.TrimSpace(m))] = true
	}
	m := map[string]*Violation{}
	for _, e := range events {
		name := strings.ToLower(e.Model)
		if allow[name] {
			continue
		}
		v, ok := m[name]
		if !ok {
			v = &Violation{Model: e.Model}
			m[name] = v
		}
		v.Calls++
		v.Cost += e.CostUSD
	}
	out := make([]Violation, 0, len(m))
	for _, v := range m {
		out = append(out, *v)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Cost > out[j].Cost })
	return out
}

// 规则摘要，供 policy list / doctor 展示。
func Summary(rules []Rule) []string {
	out := make([]string, 0, len(rules))
	for _, r := range rules {
		state := "关"
		if r.Enabled {
			state = "开"
		}
		out = append(out, fmt.Sprintf("[%s] %s · %s · %s", state, r.Name, r.Action, r.ID))
	}
	return out
}