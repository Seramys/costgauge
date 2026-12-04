package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Command Code 的账单接口。API 不接受没有 User-Agent 的请求。
const commandCodeAPI = "https://api.commandcode.ai/alpha/billing"

// Command Code 的接口不给月上限，所以月费按公开订阅价查表。
var commandCodePlanMonthly = map[string]float64{
	"individual-go": 10, "individual-go-v1": 10, "individual-goat": 70,
	"individual-pro": 30, "individual-pro-v1": 80, "individual-provider": 15,
	"individual-max": 150, "individual-ultra": 300, "teams-pro": 40,
}

func commandCodeAuthPath() string {
	root := strings.TrimSpace(os.Getenv("COMMANDCODE_DIR"))
	if root == "" {
		root = filepath.Join(homeDir(), ".commandcode")
	}
	return filepath.Join(root, "auth.json")
}

func commandCodeAPIKey() string {
	raw, err := readFileLimited(commandCodeAuthPath(), 64<<10)
	if err != nil {
		return ""
	}
	var auth map[string]any
	if json.Unmarshal(raw, &auth) != nil {
		return ""
	}
	key, _ := auth["apiKey"].(string)
	return strings.TrimSpace(key)
}

func readCommandCode(ctx context.Context) Provider {
	p := empty("commandcode", "Command Code", ConnDisconnected)
	key := commandCodeAPIKey()
	if key == "" {
		p.Notes = append(p.Notes, "未找到 ~/.commandcode/auth.json 里的 apiKey")
		return p
	}
	get := func(path string) (map[string]any, int, error) {
		req, _ := http.NewRequest("GET", commandCodeAPI+"/"+path, nil)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+key)
		var body map[string]any
		status, err := getJSON(ctx, req, &body)
		return body, status, err
	}
	credits, status, err := get("credits")
	if err != nil {
		switch {
		case status == 401 || status == 403:
			p.Connection = ConnTerminalFailure
			p.Notes = append(p.Notes, "Command Code 会话已过期，请重新用 CLI 登录")
		case status == 429:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "Command Code 限流，稍后重试")
		case status >= 500:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "Command Code 暂时不可用")
		default:
			p.Connection = ConnTransientFailure
			p.Error = err.Error()
		}
		return p
	}
	// 订阅信息是加分项：拿不到只丢计划名与月窗口。
	var subscription map[string]any
	if body, st, err := get("subscriptions"); err == nil && st == 200 {
		subscription, _ = body["data"].(map[string]any)
	}
	out, ok := commandCodeCredits(credits, subscription)
	if !ok {
		p.Connection = ConnTransientFailure
		p.Notes = append(p.Notes, "Command Code 的额度响应格式不对")
		return p
	}
	return out
}

func commandCodeCredits(body, subscription map[string]any) (Provider, bool) {
	limits, _ := body["windowLimits"].(map[string]any)
	fiveHour := commandCodeWindow("5-hour", limits["fiveHour"])
	weekly := commandCodeWindow("Weekly", limits["weekly"])
	if fiveHour == nil && weekly == nil {
		return Provider{}, false
	}
	windows := []Window{}
	if fiveHour != nil {
		windows = append(windows, *fiveHour)
	}
	if weekly != nil {
		windows = append(windows, *weekly)
	}
	if w := commandCodeMonthlyWindow(body["credits"], subscription); w != nil {
		windows = append(windows, *w)
	}
	out := connected("commandcode", "Command Code", windows)
	if weekly != nil {
		primary := *weekly
		out.Primary = &primary
	}
	if subscription != nil {
		out.PlanLabel = commandCodePlanLabel(subscription["planId"])
	}
	if note := commandCodeCreditsNote(body["credits"]); note != "" {
		out.Notes = append(out.Notes, note)
	}
	return out, true
}

func commandCodeWindow(label string, raw any) *Window {
	row, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	used, ok1 := num(row["used"])
	cap, ok2 := num(row["cap"])
	if !ok1 || !ok2 || cap <= 0 {
		return nil
	}
	w := Window{Kind: KindForLabel(label), Label: label, Percent: pct(used / cap * 100)}
	if reset, ok := num(row["resetAt"]); ok && reset > 0 {
		w.ResetsAt = time.UnixMilli(int64(reset))
	}
	return &w
}

// commandCodeMonthlyWindow 是「计划月费已用掉多少」：已购与赠送积分不算计划内。
func commandCodeMonthlyWindow(rawCredits any, subscription map[string]any) *Window {
	if subscription == nil {
		return nil
	}
	status, _ := subscription["status"].(string)
	planID, _ := subscription["planId"].(string)
	if status != "active" || planID == "" {
		return nil
	}
	plan, ok := commandCodePlanMonthly[planID]
	if !ok {
		return nil
	}
	block, _ := rawCredits.(map[string]any)
	left, ok := num(block["monthlyCredits"])
	if !ok {
		return nil
	}
	pool := plan
	if left > pool {
		pool = left
	}
	if pool <= 0 {
		return nil
	}
	w := Window{Kind: KindMonthly, Label: "Monthly", Percent: pct((pool - left) / pool * 100)}
	if s, ok := subscription["currentPeriodEnd"].(string); ok {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			w.ResetsAt = t
		}
	}
	return &w
}

// commandCodePlanLabel 把 "individual-go-v1" 变成 "Go"，未知形状原样返回。
func commandCodePlanLabel(v any) string {
	planID, _ := v.(string)
	planID = strings.TrimSpace(planID)
	if planID == "" {
		return ""
	}
	core := strings.TrimPrefix(planID, "individual-")
	if i := strings.LastIndex(core, "-v"); i > 0 {
		suffix := core[i+2:]
		if isDigits(suffix) {
			core = core[:i]
		}
	}
	return strings.ToUpper(core[:1]) + core[1:]
}

func commandCodeCreditsNote(raw any) string {
	credits, ok := raw.(map[string]any)
	if !ok {
		return ""
	}
	type part struct {
		name  string
		value float64
		ok    bool
	}
	parts := []part{}
	for _, item := range []struct{ key, name string }{
		{"monthlyCredits", "monthly"}, {"purchasedCredits", "purchased"}, {"freeCredits", "free"},
	} {
		v, ok := num(credits[item.key])
		parts = append(parts, part{name: item.name, value: v, ok: ok})
	}
	seen := false
	shown := []string{}
	for _, p := range parts {
		if !p.ok {
			continue
		}
		seen = true
		if p.value > 0 {
			shown = append(shown, fmt.Sprintf("$%.2f %s", p.value, p.name))
		}
	}
	if !seen {
		return ""
	}
	if len(shown) == 0 {
		return "剩余额度 $0.00"
	}
	return "剩余额度 " + strings.Join(shown, "，")
}
