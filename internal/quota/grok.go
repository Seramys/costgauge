package quota

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Grok Build 的额度：用 Grok CLI 自己的 OAuth 登录读它的账单接口。
const (
	grokBillingEndpoint  = "https://cli-chat-proxy.grok.com/v1/billing?format=credits"
	grokSettingsEndpoint = "https://cli-chat-proxy.grok.com/v1/settings"
)

func grokAuthPath() string {
	home := homeDir()
	root := strings.TrimSpace(os.Getenv("GROK_HOME"))
	switch {
	case root == "":
		root = filepath.Join(home, ".grok")
	case root == "~":
		root = home
	case strings.HasPrefix(root, "~/"):
		root = filepath.Join(home, root[2:])
	}
	return filepath.Join(root, "auth.json")
}

type grokCredential struct {
	accessToken string
	authMode    string
	expiresAt   time.Time
}

// grokCredentialRank：当前 OIDC 登录优先，其次是旧的 sign-in，最后其它；
// 同档按 scope 排序，选谁不依赖键的先后。
func grokCredentialRank(scope string) int {
	switch {
	case strings.HasPrefix(scope, "https://auth.x.ai::"):
		return 0
	case strings.Contains(scope, "/sign-in"):
		return 1
	}
	return 2
}

// grokDecodeCredential 返回 malformed=true 表示文件根本读不懂（要重新登录）。
func grokDecodeCredential(raw []byte) (cred grokCredential, malformed bool, found bool) {
	var entries map[string]any
	if json.Unmarshal(raw, &entries) != nil || entries == nil {
		return grokCredential{}, true, false
	}
	type cand struct {
		scope string
		entry map[string]any
	}
	list := []cand{}
	for scope, v := range entries {
		entry, _ := v.(map[string]any)
		key, _ := entry["key"].(string)
		if strings.TrimSpace(key) == "" {
			continue
		}
		list = append(list, cand{scope: scope, entry: entry})
	}
	if len(list) == 0 {
		return grokCredential{}, false, false
	}
	sort.SliceStable(list, func(i, j int) bool {
		ri, rj := grokCredentialRank(list[i].scope), grokCredentialRank(list[j].scope)
		if ri != rj {
			return ri < rj
		}
		return list[i].scope < list[j].scope
	})
	chosen := list[0]
	key, _ := chosen.entry["key"].(string)
	mode, _ := chosen.entry["auth_mode"].(string)
	var exp time.Time
	if s, _ := chosen.entry["expires_at"].(string); strings.TrimSpace(s) != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			exp = t
		}
	}
	return grokCredential{accessToken: strings.TrimSpace(key), authMode: mode, expiresAt: exp}, false, true
}

// grokWindowLabel：Grok 只有一个积分池，窗口按它能跑多久命名，而不是由接口给标签。
func grokWindowLabel(resetsAt time.Time, now time.Time) string {
	if resetsAt.IsZero() {
		return "Credits"
	}
	days := int(resetsAt.Sub(now).Hours() / 24)
	if days >= 4 && days <= 12 {
		return "Weekly"
	}
	if days >= 20 && days <= 45 {
		return "Monthly"
	}
	return "Credits"
}

// grokPlanLabel："supergrok_heavy" 与 "SuperGrok Heavy" 是同一个计划。
func grokPlanLabel(v any) string {
	raw, _ := v.(string)
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	letters := strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return -1
	}, raw)
	switch letters {
	case "supergrokheavy", "heavy":
		return "SuperGrok Heavy"
	case "supergrok":
		return "SuperGrok"
	}
	return raw
}

func grokHeaders(token string) http.Header {
	h := http.Header{}
	h.Set("Authorization", "Bearer "+token)
	h.Set("x-xai-token-auth", "xai-grok-cli")
	h.Set("Accept", "application/json")
	return h
}

func readGrok(ctx context.Context) Provider {
	p := empty("grok", "Grok", ConnDisconnected)
	raw, err := readFileLimited(grokAuthPath(), 128<<10)
	if err != nil {
		p.Notes = append(p.Notes, "未找到 ~/.grok/auth.json")
		return p
	}
	cred, malformed, found := grokDecodeCredential(raw)
	if malformed {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "读不懂 Grok Build 的本地登录，运行 `grok login` 后刷新")
		return p
	}
	if !found {
		p.Notes = append(p.Notes, "Grok 未登录")
		return p
	}
	now := time.Now()
	if !cred.expiresAt.IsZero() && !cred.expiresAt.After(now) {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "Grok Build 登录已过期，运行 `grok login` 后刷新")
		return p
	}

	req, _ := http.NewRequest("GET", grokBillingEndpoint, nil)
	req.Header = grokHeaders(cred.accessToken)
	var body map[string]any
	status, err := getJSON(ctx, req, &body)
	if err != nil {
		switch {
		case status == 401 || status == 403:
			p.Connection = ConnTerminalFailure
			p.Notes = append(p.Notes, "Grok 拒绝了当前登录，运行 `grok login` 后刷新")
		case status == 429:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "Grok 限流，稍后重试")
		case status >= 500:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "Grok 额度暂时不可用")
		default:
			p.Connection = ConnTransientFailure
			p.Error = err.Error()
		}
		return p
	}
	window, tier, ok := grokBilling(body, now)
	if !ok {
		p.Connection = ConnTransientFailure
		p.Notes = append(p.Notes, "Grok 返回了无法识别的额度响应")
		return p
	}

	// 计划名是加分项：拿不到只丢标签，不影响读数。
	plan := grokSettingsPlan(ctx, cred.accessToken)
	out := connected("grok", "Grok", []Window{window})
	out.PlanLabel = grokPlanLabel(plan)
	if out.PlanLabel == "" {
		out.PlanLabel = grokPlanLabel(tier)
	}
	return out
}

// grokBilling 解析账单体，返回窗口与 subscriptionTier。
func grokBilling(body map[string]any, now time.Time) (Window, string, bool) {
	config, _ := body["config"].(map[string]any)
	if config == nil {
		return Window{}, "", false
	}
	percent, ok := num(config["creditUsagePercent"])
	if !ok {
		used, ok1 := num(grokNested(config["onDemandUsed"]))
		cap, ok2 := num(grokNested(config["onDemandCap"]))
		if !ok1 || !ok2 || used < 0 || cap <= 0 {
			return Window{}, "", false
		}
		percent = used / cap * 100
	}
	var reset time.Time
	if period, ok := config["currentPeriod"].(map[string]any); ok {
		reset = grokTime(period["end"])
	}
	if reset.IsZero() {
		reset = grokTime(config["billingPeriodEnd"])
	}
	label := grokWindowLabel(reset, now)
	w := Window{Kind: KindForLabel(label), Label: label, Percent: pct(percent), ResetsAt: reset}
	tier, _ := config["subscriptionTier"].(string)
	if tier == "" {
		tier, _ = body["subscriptionTier"].(string)
	}
	return w, tier, true
}

// grokNested 取 {"val": N} 形式的数值。
func grokNested(v any) any {
	if m, ok := v.(map[string]any); ok {
		return m["val"]
	}
	return v
}

func grokTime(v any) time.Time {
	if s, _ := v.(string); strings.TrimSpace(s) != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func grokSettingsPlan(ctx context.Context, token string) string {
	req, _ := http.NewRequest("GET", grokSettingsEndpoint, nil)
	req.Header = grokHeaders(token)
	var body map[string]any
	if status, err := getJSON(ctx, req, &body); err != nil || status != 200 {
		return ""
	}
	s, _ := body["subscription_tier_display"].(string)
	return s
}
