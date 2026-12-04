package quota

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Grok Bot 的周额度来自 Cursor 桌面 App 自己调的那个看板接口。
// 凭证就是 Cursor IDE 的 access token——Grok Bot 的额度记在同一个账号上。
const grokbotUsageEndpoint = "https://api2.cursor.sh/aiserver.v1.DashboardService/GetSandUsageStatus"

// grokbotInstalled：Grok Bot 是可选桌面 App。App 不在时，这个 reader 照样能
// 用 Cursor 的会话回答——但那是 Cursor 的额度，不是 Grok Bot 的，所以整行不显示。
func grokbotInstalled() bool {
	home := homeDir()
	paths := []string{filepath.Join(home, ".grokbot")}
	if isDarwin() {
		paths = append(paths, "/Applications/Grok Bot.app", filepath.Join(home, "Applications", "Grok Bot.app"))
	}
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

func readGrokbot(ctx context.Context) Provider {
	p := empty("grokbot", "Grok Bot", ConnDisconnected)
	token, err := cursorAccessToken(cursorStateDB())
	if err != nil {
		p.Connection = ConnTransientFailure
		p.Notes = append(p.Notes, "读取 Cursor 本地会话失败（Cursor 可能正占用数据库）")
		return p
	}
	if token == "" {
		p.Notes = append(p.Notes, "请用 Grok Bot 使用的账号登录 Cursor App")
		return p
	}
	if strings.HasPrefix(token, "cursor-safe-storage:") {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "Cursor 加密了本地会话，Meter 暂无法解开；重新登录 Cursor 后刷新")
		return p
	}

	req, _ := http.NewRequest("POST", grokbotUsageEndpoint, strings.NewReader("{}"))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("connect-protocol-version", "1")
	var body map[string]any
	status, err := getJSON(ctx, req, &body)
	if err != nil {
		switch {
		case status == 401 || status == 403:
			p.Connection = ConnTerminalFailure
			p.Notes = append(p.Notes, "Cursor 拒绝了当前会话，重新登录后刷新")
		case status == 429:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "Cursor 限流，稍后重试")
		case status >= 500:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "Grok Bot 额度暂时不可用")
		default:
			p.Connection = ConnTransientFailure
			p.Error = err.Error()
		}
		return p
	}
	out, reason := grokbotUsage(body)
	switch reason {
	case "pooled":
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "Grok Bot 用量来自企业共享额度，没有按账号的读数")
		return p
	case "noAllowance":
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "这个账号没有包含 Grok Bot 额度")
		return p
	case "parse":
		p.Connection = ConnTransientFailure
		p.Notes = append(p.Notes, "Cursor 返回了无法识别的 Grok Bot 额度响应")
		return p
	}
	out.Notes = append(out.Notes, "来源：Cursor 看板（Cursor App 当前登录的账号）")
	return out
}

// grokbotUsage 复刻 App 自己的拒绝：共享企业额度、或含额度为 0 时，不给读数。
func grokbotUsage(body map[string]any) (Provider, string) {
	if v, _ := body["usesPooledEnterpriseAllowance"].(bool); v {
		return Provider{}, "pooled"
	}
	if v, ok := body["hasNonZeroIncludedLimit"].(bool); ok && !v {
		return Provider{}, "noAllowance"
	}
	percent, ok := num(body["usagePercent"])
	if !ok || percent < 0 {
		return Provider{}, "parse"
	}
	w := Window{Kind: KindWeekly, Label: "Weekly usage", Percent: pct(percent)}
	if s, _ := body["nextResetTimestampUtc"].(string); strings.TrimSpace(s) != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			w.ResetsAt = t
		}
	}
	out := connected("grokbot", "Grok Bot", []Window{w})
	if label, _ := body["grokPlanLabel"].(string); strings.TrimSpace(label) != "" {
		out.PlanLabel = strings.TrimSpace(label)
	}
	return out, ""
}
