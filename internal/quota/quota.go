// Package quota 读取各 provider 的真实额度窗口。
//
// 做法与 codeburn 一致：只用工具自己在本机留下的登录态（绝不新建凭证、
// 绝不把 token 写到别处），调用各 provider 自己的 usage 接口，取「5 小时 /
// 周 / 月」窗口的已用百分比与重置时间。
//
// 三条硬约束：
//   - 未登录的 provider 返回 Connection=disconnected，永不报错、永不阻塞；
//   - 单个 provider 超时/失败只影响它自己，命令整体退出码永远是 0；
//   - token 绝不写进日志或输出。
package quota

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
)

// Connection 是连接状态，取值与 codeburn 对齐。
const (
	ConnConnected        = "connected"
	ConnDisconnected     = "disconnected"
	ConnAccessDenied     = "accessDenied"
	ConnTerminalFailure  = "terminalFailure"
	ConnTransientFailure = "transientFailure"
)

// 窗口类型：合并同一额度的实时读数与推算读数时，用它判断是不是同一个窗口。
const (
	KindFiveHour = "five_hour"
	KindWeekly   = "weekly"
	KindMonthly  = "monthly"
	KindCredits  = "credits"
)

// 读数来源。推算值必须能被界面标成推算，猜出来的数字不能当成测量值展示。
const (
	SourceLive    = "live"
	SourceDerived = "derived"
)

// Window 是一个额度窗口。
type Window struct {
	Kind          string    `json:"kind,omitempty"`
	Label         string    `json:"label"`
	Percent       float64   `json:"usedPct"` // 0–100，已用
	ResetsAt      time.Time `json:"resetsAt,omitempty"`
	WindowSeconds int64     `json:"windowSeconds,omitempty"`
	Source        string    `json:"source,omitempty"`
	Pace          *Pace     `json:"pace,omitempty"`
}

// Provider 是一个 provider 的额度快照。
type Provider struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Connection string   `json:"connection"`
	Available  bool     `json:"available"`
	PlanLabel  string   `json:"plan,omitempty"`
	Primary    *Window  `json:"primary,omitempty"`
	Windows    []Window `json:"windows"`
	Notes      []string `json:"notes,omitempty"`
	Error      string   `json:"error,omitempty"`
	// LoginExpired 表示本机登录已过期，只能重新登录，等没用。
	LoginExpired bool `json:"loginExpired,omitempty"`
}

const (
	requestTimeout = 6 * time.Second
	userAgent      = "meter-cli/" + "0.1"
)

var httpClient = &http.Client{Timeout: requestTimeout}

func empty(id, name, conn string) Provider {
	return Provider{ID: id, Name: name, Connection: conn, Windows: []Window{}}
}

func connected(id, name string, windows []Window) Provider {
	p := Provider{ID: id, Name: name, Connection: ConnConnected, Available: true, Windows: windows}
	if len(windows) > 0 {
		primary := windows[0]
		p.Primary = &primary
	}
	return p
}

// ReadAll 并行读取所有 provider，返回按固定顺序排列的结果。
func ReadAll() []Provider {
	readers := []struct {
		id   string
		name string
		fn   func(context.Context) Provider
	}{
		{"claude", "Claude", readClaude},
		{"codex", "Codex", readCodex},
		{"gemini", "Gemini", readGemini},
		{"copilot", "GitHub Copilot", readCopilot},
		{"antigravity", "Antigravity", readAntigravity},
		{"kimi", "Kimi", readKimi},
		{"cursor", "Cursor", readCursor},
		{"zai", "Z.ai", readZai},
		{"zcode", "ZCode", readZcode},
		{"grok", "Grok", readGrok},
		{"grokbot", "Grok Bot", readGrokbot},
		{"clinepass", "ClinePass", readClinePass},
		{"devin", "Devin", readDevin},
		{"commandcode", "Command Code", readCommandCode},
	}
	out := make([]Provider, len(readers))
	var wg sync.WaitGroup
	for i := range readers {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ctx, cancel := context.WithTimeout(context.Background(), requestTimeout)
			defer cancel()
			defer func() {
				// 任何 reader 的 panic 都降级成该 provider 的失败，不影响其它行。
				if r := recover(); r != nil {
					out[i] = empty(readers[i].id, readers[i].name, ConnTransientFailure)
					out[i].Error = "内部错误"
				}
			}()
			out[i] = readers[i].fn(ctx)
		}(i)
	}
	wg.Wait()
	// Grok Bot 是可选桌面 App：App 不在时整行不显示，否则会拿 Cursor 的额度
	// 冒充 Grok Bot 的额度。
	if !grokbotInstalled() {
		kept := make([]Provider, 0, len(out))
		for _, p := range out {
			if p.ID != "grokbot" {
				kept = append(kept, p)
			}
		}
		out = kept
	}
	now := time.Now()
	for i := range out {
		oldPrimary := out[i].Primary
		out[i].Windows = attachPace(out[i].Windows, now)
		// primary 保持 reader 自己的选择（多数是周窗口），只把 Pace 同步过去。
		idx := -1
		if oldPrimary != nil {
			for j := range out[i].Windows {
				if out[i].Windows[j].Label == oldPrimary.Label {
					idx = j
					break
				}
			}
		}
		if idx < 0 && len(out[i].Windows) > 0 {
			idx = 0
		}
		if idx >= 0 {
			primary := out[i].Windows[idx]
			out[i].Primary = &primary
		}
	}
	return out
}

// ---------- 通用 ----------

func homeDir() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// frac 把 0–1 的比例夹到合法范围并换算成百分比。
func pct(v float64) float64 {
	switch {
	case v < 0:
		return 0
	case v > 100:
		return 100
	default:
		return v
	}
}

// fractionToPct 把 0..1 的比例换算成 0..100 百分比。
func fractionToPct(v float64) float64 { return pct(v * 100) }

func getJSON(ctx context.Context, req *http.Request, out any) (int, error) {
	req = req.WithContext(ctx)
	req.Header.Set("User-Agent", userAgent)
	resp, err := httpClient.Do(req)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return resp.StatusCode, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	if out != nil {
		if err := json.Unmarshal(body, out); err != nil {
			return resp.StatusCode, err
		}
	}
	return resp.StatusCode, nil
}

func readFileLimited(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

// ---------- Claude ----------

type claudeCredential struct {
	AccessToken      string
	ExpiresAt        int64 // 毫秒
	SubscriptionType string
	RateLimitTier    string
}

func claudeCredentialPath() string {
	if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" {
		return filepath.Join(v, ".credentials.json")
	}
	return filepath.Join(homeDir(), ".claude", ".credentials.json")
}

func parseClaudeCredential(raw []byte) (claudeCredential, bool) {
	var doc struct {
		OAuth struct {
			AccessToken      string `json:"accessToken"`
			ExpiresAt        int64  `json:"expiresAt"`
			SubscriptionType string `json:"subscriptionType"`
			RateLimitTier    string `json:"rateLimitTier"`
		} `json:"claudeAiOauth"`
	}
	// 文件里可能有换行缩进，直接 Unmarshal 即可。
	if json.Unmarshal(raw, &doc) != nil || doc.OAuth.AccessToken == "" {
		return claudeCredential{}, false
	}
	return claudeCredential{
		AccessToken:      doc.OAuth.AccessToken,
		ExpiresAt:        doc.OAuth.ExpiresAt,
		SubscriptionType: doc.OAuth.SubscriptionType,
		RateLimitTier:    doc.OAuth.RateLimitTier,
	}, true
}

// claudePlanLabel 从 subscriptionType / rateLimitTier 推出可读计划名。
func claudePlanLabel(sub, tier string) string {
	s := strings.ToLower(sub)
	t := strings.ToLower(tier)
	hasMax := strings.Contains(t, "max")
	if s == "team" || (s == "" && strings.Contains(t, "team")) {
		if hasMax {
			return "Team Premium"
		}
		return "Team"
	}
	if s == "enterprise" || (s == "" && strings.Contains(t, "enterprise")) {
		if hasMax {
			return "Enterprise Premium"
		}
		return "Enterprise"
	}
	if strings.Contains(t, "ultra") {
		return "Ultra"
	}
	if m := maxMultiplier(t); m != "" {
		return "Max " + m + "x"
	}
	if s == "max" || hasMax {
		return "Max"
	}
	if s == "pro" || strings.Contains(t, "pro") {
		return "Pro"
	}
	return ""
}

func maxMultiplier(tier string) string {
	// max_20x / max-5x
	i := strings.Index(tier, "max")
	if i < 0 {
		return ""
	}
	rest := strings.TrimLeft(tier[i+3:], "_-")
	j := 0
	for j < len(rest) && rest[j] >= '0' && rest[j] <= '9' {
		j++
	}
	if j == 0 {
		return ""
	}
	return rest[:j]
}

func readClaude(ctx context.Context) Provider {
	p := empty("claude", "Claude", ConnDisconnected)
	raw, err := readFileLimited(claudeCredentialPath(), 64<<10)
	if err != nil {
		p.Notes = append(p.Notes, "未找到 ~/.claude/.credentials.json")
		return p
	}
	cred, ok := parseClaudeCredential(raw)
	if !ok {
		p.Notes = append(p.Notes, "未登录 Claude Code（凭证里没有 claudeAiOauth）")
		return p
	}
	p.PlanLabel = claudePlanLabel(cred.SubscriptionType, cred.RateLimitTier)
	if cred.ExpiresAt > 0 && cred.ExpiresAt <= time.Now().UnixMilli() {
		p.Connection = ConnTerminalFailure
		p.LoginExpired = true
		p.Notes = append(p.Notes, "登录已过期，运行一次 Claude Code 后刷新")
		return p
	}

	req, _ := http.NewRequest("GET", "https://api.anthropic.com/api/oauth/usage", nil)
	req.Header.Set("Authorization", "Bearer "+cred.AccessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("anthropic-beta", "oauth-2025-04-20")
	req.Header.Set("User-Agent", "claude-code/2.1.0")
	var body map[string]any
	status, err := getJSON(ctx, req, &body)
	if err != nil {
		if status == 401 || status == 403 {
			p.Connection = ConnTerminalFailure
			p.LoginExpired = true
			p.Notes = append(p.Notes, "登录已失效，运行一次 Claude Code 后刷新")
			return p
		}
		p.Connection = ConnTransientFailure
		p.Error = err.Error()
		return p
	}

	windows := []Window{}
	add := func(label string, v any) {
		if w, ok := claudeWindow(label, v); ok {
			windows = append(windows, w)
		}
	}
	add("5-hour", body["five_hour"])
	add("Weekly", body["seven_day"])
	add("Weekly · Opus", body["seven_day_opus"])
	add("Weekly · Sonnet", body["seven_day_sonnet"])
	if limits, ok := body["limits"].([]any); ok {
		for _, item := range limits {
			row, ok := item.(map[string]any)
			if !ok || row["kind"] != "weekly_scoped" {
				continue
			}
			scope, _ := row["scope"].(map[string]any)
			model, _ := scope["model"].(map[string]any)
			name, _ := model["display_name"].(string)
			if name == "" {
				continue
			}
			if w, ok := claudeWindow("Weekly · "+name, row); ok {
				windows = append(windows, w)
			}
		}
	}
	if len(windows) == 0 {
		p.Connection = ConnTransientFailure
		p.Error = "响应中没有额度窗口"
		return p
	}
	// primary 优先取周窗口（与 codeburn 一致），否则取第一个。
	primaryIdx := 0
	for i, w := range windows {
		if w.Label == "Weekly" {
			primaryIdx = i
			break
		}
	}
	out := connected("claude", "Claude", windows)
	out.PlanLabel = p.PlanLabel
	out.Windows = append([]Window{windows[primaryIdx]}, append(append([]Window{}, windows[:primaryIdx]...), windows[primaryIdx+1:]...)...)
	return out
}

func claudeWindow(label string, v any) (Window, bool) {
	row, ok := v.(map[string]any)
	if !ok {
		return Window{}, false
	}
	util, ok := num(row["utilization"])
	if !ok {
		return Window{}, false
	}
	w := Window{Label: label, Percent: fractionToPct(util)}
	if s, ok := row["resets_at"].(string); ok {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			w.ResetsAt = t
		}
	}
	return w, true
}

// ---------- Codex ----------

type codexAuth struct {
	AuthMode string `json:"auth_mode"`
	Tokens   struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		AccountID    string `json:"account_id"`
	} `json:"tokens"`
	LastRefresh string `json:"last_refresh"`
}

func codexAuthPath() string { return filepath.Join(homeDir(), ".codex", "auth.json") }

func readCodex(ctx context.Context) Provider {
	p := empty("codex", "Codex", ConnDisconnected)
	raw, err := readFileLimited(codexAuthPath(), 64<<10)
	if err != nil {
		p.Notes = append(p.Notes, "未找到 ~/.codex/auth.json")
		return p
	}
	var auth codexAuth
	if json.Unmarshal(raw, &auth) != nil {
		p.Notes = append(p.Notes, "凭证格式未识别")
		return p
	}
	if auth.Tokens.AccessToken == "" {
		p.Notes = append(p.Notes, "未登录（API key 模式没有额度窗口）")
		return p
	}
	if auth.AuthMode != "" && auth.AuthMode != "chatgpt" {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "当前是 API key 登录，没有订阅额度窗口")
		return p
	}

	resp, status, err := codexUsage(ctx, auth)
	if err == nil && status == 401 {
		// access token 过期：轮换一次再读。轮换会写回 auth.json（与 Codex CLI 自己一致）。
		if rotated, ok := refreshCodex(ctx, auth); ok {
			auth = rotated
			resp, status, err = codexUsage(ctx, auth)
		}
	}
	if err != nil {
		if status == 401 || status == 403 {
			p.Connection = ConnTerminalFailure
			p.Notes = append(p.Notes, "登录已失效，运行一次 Codex CLI 后刷新")
			return p
		}
		p.Connection = ConnTransientFailure
		p.Error = err.Error()
		return p
	}

	windows := []Window{}
	addWindow := func(v any, label string) {
		if w, ok := codexWindow(v, label); ok {
			windows = append(windows, w)
		}
	}
	rl, _ := resp["rate_limit"].(map[string]any)
	addWindow(rl["primary_window"], "")
	addWindow(rl["secondary_window"], "")
	if list, ok := resp["additional_rate_limits"].([]any); ok {
		for _, item := range list {
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			name, _ := row["limit_name"].(string)
			if name == "" {
				continue
			}
			lim, _ := row["rate_limit"].(map[string]any)
			if w, ok := codexWindow(lim["primary_window"], ""); ok && w.Percent > 0 {
				w.Label = name + " · " + w.Label
				windows = append(windows, w)
			}
		}
	}
	if w, ok := codexSpendControl(resp); ok {
		windows = append(windows, w)
	}
	if len(windows) == 0 {
		p.Connection = ConnTransientFailure
		p.Error = "响应中没有额度窗口"
		return p
	}
	out := connected("codex", "Codex", windows)
	out.PlanLabel = codexPlanLabel(resp["plan_type"])
	if bal, ok := num(resp["credits"]); ok && bal > 0 {
		out.Notes = append(out.Notes, fmt.Sprintf("剩余额度 %.0f", bal))
	}
	if resets := codexResetCredits(resp["rate_limit_reset_credits"], time.Now()); resets != "" {
		out.Notes = append(out.Notes, resets)
	}
	return out
}

func codexUsage(ctx context.Context, auth codexAuth) (map[string]any, int, error) {
	req, _ := http.NewRequest("GET", "https://chatgpt.com/backend-api/wham/usage", nil)
	req.Header.Set("Authorization", "Bearer "+auth.Tokens.AccessToken)
	req.Header.Set("Accept", "application/json")
	if auth.Tokens.AccountID != "" {
		req.Header.Set("ChatGPT-Account-Id", auth.Tokens.AccountID)
	}
	var body map[string]any
	status, err := getJSON(ctx, req, &body)
	return body, status, err
}

// refreshCodex 轮换 refresh token 并把新凭证原子写回 auth.json。
// 只在磁盘上的 refresh_token 仍是本次使用的那一个时写回，避免覆盖用户新登录的账号。
func refreshCodex(ctx context.Context, auth codexAuth) (codexAuth, bool) {
	if auth.Tokens.RefreshToken == "" {
		return auth, false
	}
	payload := fmt.Sprintf(`{"client_id":"app_EMoamEEZ73f0CkXaXp7hrann","grant_type":"refresh_token","refresh_token":%q,"scope":"openid profile email"}`,
		auth.Tokens.RefreshToken)
	req, _ := http.NewRequest("POST", "https://auth.openai.com/oauth/token", strings.NewReader(payload))
	req.Header.Set("Content-Type", "application/json")
	var next struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
	}
	if status, err := getJSON(ctx, req, &next); err != nil || status != 200 {
		return auth, false
	}
	if next.AccessToken == "" && next.RefreshToken == "" {
		return auth, false
	}
	// 谱系校验：磁盘上已经不是我们读到的那个 refresh_token，就不写。
	raw, err := readFileLimited(codexAuthPath(), 64<<10)
	if err != nil {
		return auth, false
	}
	var onDisk codexAuth
	if json.Unmarshal(raw, &onDisk) != nil || onDisk.Tokens.RefreshToken != auth.Tokens.RefreshToken {
		return auth, false
	}
	if next.AccessToken != "" {
		onDisk.Tokens.AccessToken = next.AccessToken
	}
	if next.RefreshToken != "" {
		onDisk.Tokens.RefreshToken = next.RefreshToken
	}
	if next.IDToken != "" {
		onDisk.Tokens.IDToken = next.IDToken
	}
	onDisk.LastRefresh = time.Now().UTC().Format(time.RFC3339)
	if data, err := json.MarshalIndent(onDisk, "", "  "); err == nil {
		tmp := codexAuthPath() + ".meter.tmp"
		if os.WriteFile(tmp, append(data, '\n'), 0o600) == nil {
			_ = os.Rename(tmp, codexAuthPath())
		}
	}
	return onDisk, onDisk.Tokens.AccessToken != ""
}

func codexWindow(v any, override string) (Window, bool) {
	row, ok := v.(map[string]any)
	if !ok {
		return Window{}, false
	}
	used, ok := num(row["used_percent"])
	if !ok {
		return Window{}, false
	}
	label := override
	if label == "" {
		secs, _ := num(row["limit_window_seconds"])
		label = windowLabelForSeconds(secs)
	}
	w := Window{Label: label, Percent: pct(used)}
	if reset, ok := num(row["reset_at"]); ok && reset > 0 {
		w.ResetsAt = time.Unix(int64(reset), 0)
	}
	return w, true
}

func windowLabelForSeconds(secs float64) string {
	switch {
	case secs >= 18000 && secs < 19000:
		return "5-hour"
	case secs >= 86400 && secs < 87000:
		return "Daily"
	case secs >= 604800 && secs < 605000:
		return "Weekly"
	case secs >= 3600 && secs < 7200:
		return "Hour"
	case secs > 0 && secs < 3600:
		return "Hourly"
	}
	if secs <= 0 {
		return "Rate limit"
	}
	h := int(secs / 3600)
	if h < 24 {
		return fmt.Sprintf("%d-hour", h)
	}
	return fmt.Sprintf("%d-day", h/24)
}

// codexSpendControl 解析 credit 计费工作区的月度额度。
func codexSpendControl(resp map[string]any) (Window, bool) {
	var row map[string]any
	sc, _ := resp["spend_control"].(map[string]any)
	rl, _ := resp["rate_limit"].(map[string]any)
	for _, cand := range []any{sc["individual_limit"], resp["individual_limit"], rl["individual_limit"]} {
		if m, ok := cand.(map[string]any); ok {
			row = m
			break
		}
	}
	if row == nil {
		return Window{}, false
	}
	limit, ok := num(row["limit"])
	if !ok || limit <= 0 {
		return Window{}, false
	}
	raw, ok := num(row["used_percent"])
	if !ok {
		if remaining, ok2 := num(row["remaining_percent"]); ok2 {
			raw, ok = 100-remaining, true
		} else if used, ok2 := num(row["used"]); ok2 {
			raw, ok = used/limit*100, true
		}
	}
	if !ok {
		return Window{}, false
	}
	used, _ := num(row["used"])
	label := fmt.Sprintf("Monthly · %.0f / %.0f credits", used, limit)
	if reached, _ := row["reached"].(bool); reached {
		label += " · limit reached"
	}
	w := Window{Label: label, Percent: pct(raw)}
	if reset, ok := num(row["reset_at"]); ok && reset > 0 {
		w.ResetsAt = time.Unix(int64(reset), 0)
	}
	return w, true
}

func codexResetCredits(v any, now time.Time) string {
	block, ok := v.(map[string]any)
	if !ok {
		return ""
	}
	count, ok := num(block["available_count"])
	if !ok || count <= 0 {
		return ""
	}
	return fmt.Sprintf("Limit resets · %.0f available", count)
}

func codexPlanLabel(v any) string {
	s, _ := v.(string)
	if s == "" {
		return ""
	}
	known := map[string]string{
		"guest": "Guest", "free": "Free", "go": "Go", "plus": "Plus", "pro": "Pro",
		"prolite": "Pro Lite", "pro_lite": "Pro Lite", "team": "Team", "business": "Business",
		"enterprise": "Enterprise", "education": "Education", "edu": "Edu",
	}
	low := strings.ToLower(s)
	if label, ok := known[low]; ok {
		return label
	}
	return s
}

// ---------- Gemini ----------

func readGemini(ctx context.Context) Provider {
	p := empty("gemini", "Gemini", ConnDisconnected)
	raw, err := readFileLimited(filepath.Join(homeDir(), ".gemini", "oauth_creds.json"), 64<<10)
	if err != nil {
		p.Notes = append(p.Notes, "未找到 ~/.gemini/oauth_creds.json")
		return p
	}
	var cred struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		IDToken      string `json:"id_token"`
		ExpiryDate   int64  `json:"expiry_date"` // 毫秒
	}
	if json.Unmarshal(raw, &cred) != nil || cred.AccessToken == "" {
		p.Notes = append(p.Notes, "凭证格式未识别")
		return p
	}

	assist, status, err := geminiPost(ctx, cred.AccessToken, "loadCodeAssist", map[string]any{
		"metadata": map[string]any{"ideType": "GEMINI_CLI", "pluginType": "GEMINI"},
	})
	if err != nil {
		if status == 401 || status == 403 {
			p.Connection = ConnTerminalFailure
			p.LoginExpired = true
			p.Notes = append(p.Notes, "登录已失效，运行一次 Gemini CLI 后刷新")
			return p
		}
		if status == 429 {
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "被上游限流，稍后重试")
			return p
		}
		p.Connection = ConnTransientFailure
		p.Error = err.Error()
		return p
	}
	// 已下线的个人 tier 会以 JSON 错误体里的 sentinel 返回。
	if e, ok := assist["error"].(map[string]any); ok {
		status, _ := e["status"].(string)
		msg, _ := e["message"].(string)
		if status == "UNSUPPORTED_CLIENT" || strings.Contains(msg, "IneligibleTierError") {
			p.Connection = ConnTerminalFailure
			p.Notes = append(p.Notes, "Google 已停用该账号的 Gemini CLI OAuth，请改用 Antigravity")
			return p
		}
	}

	payload := map[string]any{}
	if proj, ok := assist["cloudaicompanionProject"].(string); ok && proj != "" {
		payload["project"] = proj
	}
	body, status, err := geminiPost(ctx, cred.AccessToken, "retrieveUserQuota", payload)
	if err != nil {
		p.Connection = ConnTransientFailure
		if status == 429 {
			p.Notes = append(p.Notes, "被上游限流，稍后重试")
		} else {
			p.Error = err.Error()
		}
		return p
	}
	buckets, _ := body["buckets"].([]any)
	windows := []Window{}
	for _, b := range buckets {
		row, ok := b.(map[string]any)
		if !ok {
			continue
		}
		modelID, _ := row["modelId"].(string)
		remaining, ok := num(row["remainingFraction"])
		if modelID == "" || !ok {
			continue
		}
		w := Window{Label: modelID, Percent: fractionToPct(1 - remaining)}
		if s, ok := row["resetTime"].(string); ok {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
				w.ResetsAt = t
			}
		}
		windows = append(windows, w)
	}
	if len(windows) == 0 {
		p.Connection = ConnTransientFailure
		p.Error = "响应中没有额度桶"
		return p
	}
	sort.Slice(windows, func(i, j int) bool { return windows[i].Percent > windows[j].Percent })
	out := connected("gemini", "Gemini", windows)
	out.PlanLabel = geminiTierLabel(assist)
	return out
}

func geminiPost(ctx context.Context, token, path string, payload map[string]any) (map[string]any, int, error) {
	data, _ := json.Marshal(payload)
	req, _ := http.NewRequest("POST", "https://cloudcode-pa.googleapis.com/v1internal:"+path, strings.NewReader(string(data)))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	var body map[string]any
	status, err := getJSON(ctx, req, &body)
	return body, status, err
}

func geminiTierLabel(assist map[string]any) string {
	for _, key := range []string{"paidTier", "currentTier"} {
		tier, ok := assist[key].(map[string]any)
		if !ok {
			continue
		}
		name, _ := tier["name"].(string)
		if name == "" {
			name, _ = tier["id"].(string)
		}
		if name == "" {
			continue
		}
		low := strings.ToLower(name)
		switch {
		case low == "standard-tier":
			return "Paid"
		case low == "legacy-tier":
			return "Legacy"
		case strings.Contains(low, "free"):
			return "Free"
		}
		return name
	}
	return ""
}

// ---------- Copilot ----------

func copilotConfigDirs() []string {
	xdg := filepath.Join(homeDir(), ".config", "github-copilot")
	if runtime.GOOS != "windows" {
		return []string{xdg}
	}
	local := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
	if local == "" {
		local = filepath.Join(homeDir(), "AppData", "Local")
	}
	return []string{filepath.Join(local, "github-copilot"), xdg}
}

func readCopilot(ctx context.Context) Provider {
	p := empty("copilot", "GitHub Copilot", ConnDisconnected)
	type cred struct{ token, host string }
	found := []cred{}
	for _, dir := range copilotConfigDirs() {
		for _, name := range []string{"hosts.json", "apps.json"} {
			raw, err := readFileLimited(filepath.Join(dir, name), 64<<10)
			if err != nil {
				continue
			}
			var m map[string]map[string]any
			if json.Unmarshal(raw, &m) != nil {
				continue
			}
			keys := make([]string, 0, len(m))
			for k := range m {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				tok, _ := m[k]["oauth_token"].(string)
				if tok == "" {
					continue
				}
				host := ""
				if name == "hosts.json" {
					host = normalizeHost(k)
				} else {
					host = hostFromAppsKey(k)
				}
				found = append(found, cred{token: tok, host: host})
			}
		}
	}
	if len(found) == 0 {
		p.Notes = append(p.Notes, "未找到 Copilot 插件登录（~/.config/github-copilot/hosts.json）")
		return p
	}
	// dotcom 优先，其次企业租户。
	sort.SliceStable(found, func(i, j int) bool {
		return hostRank(found[i].host) < hostRank(found[j].host)
	})

	var lastStatus int
	for _, c := range found {
		apiHost := copilotAPIHost(c.host)
		if apiHost == "" {
			continue
		}
		req, _ := http.NewRequest("GET", "https://"+apiHost+"/copilot_internal/user", nil)
		req.Header.Set("Authorization", "token "+c.token)
		req.Header.Set("Accept", "application/json")
		req.Header.Set("User-Agent", "GitHubCopilotChat/0.26.7")
		req.Header.Set("Editor-Version", "vscode/1.96.2")
		req.Header.Set("Editor-Plugin-Version", "copilot-chat/0.26.7")
		req.Header.Set("X-Github-Api-Version", "2025-04-01")
		var body map[string]any
		status, err := getJSON(ctx, req, &body)
		lastStatus = status
		if err != nil {
			if status == 401 || status == 403 {
				continue
			}
			if status == 429 {
				p.Connection = ConnTransientFailure
				p.Notes = append(p.Notes, "被 GitHub 限流，稍后重试")
				return p
			}
			continue
		}
		snap, _ := body["quota_snapshots"].(map[string]any)
		if snap == nil {
			snap, _ = body["quotaSnapshots"].(map[string]any)
		}
		windows := []Window{}
		for _, item := range []struct {
			label string
			key   string
		}{{"Premium requests", "premium_interactions"}, {"Chat", "chat"}} {
			row, ok := snap[item.key].(map[string]any)
			if !ok {
				continue
			}
			if ent, ok := num(row["entitlement"]); ok && ent == 0 {
				continue
			}
			if unlim, _ := row["unlimited"].(bool); unlim {
				continue
			}
			rem, ok := num(row["percent_remaining"])
			if !ok {
				continue
			}
			windows = append(windows, Window{Label: item.label, Percent: fractionToPct(1 - rem/100)})
		}
		if len(windows) == 0 {
			continue
		}
		out := connected("copilot", "GitHub Copilot", windows)
		out.PlanLabel = copilotPlanLabel(body["copilot_plan"])
		if apiHost != "api.github.com" {
			out.Notes = append(out.Notes, "来源 "+apiHost)
		}
		return out
	}
	if lastStatus == 401 || lastStatus == 403 {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "Copilot 登录被拒绝，重新登录编辑器插件后刷新")
		return p
	}
	p.Connection = ConnTransientFailure
	p.Notes = append(p.Notes, "Copilot 额度接口未返回可用窗口")
	return p
}

func normalizeHost(raw string) string {
	h := strings.ToLower(strings.TrimSpace(raw))
	if i := strings.Index(h, "://"); i >= 0 {
		h = h[i+3:]
	}
	if i := strings.IndexAny(h, "/"); i >= 0 {
		h = h[:i]
	}
	if i := strings.LastIndex(h, "@"); i >= 0 {
		h = h[i+1:]
	}
	if i := strings.Index(h, ":"); i >= 0 {
		h = h[:i]
	}
	return h
}

func hostFromAppsKey(key string) string {
	k := key
	if i := strings.Index(k, "://"); i >= 0 {
		k = k[i+3:]
	}
	if i := strings.IndexAny(k, ":/"); i >= 0 {
		k = k[:i]
	}
	if strings.Contains(k, ".") {
		return normalizeHost(k)
	}
	return ""
}

func hostRank(host string) int {
	h := normalizeHost(host)
	if h == "" || h == "github.com" {
		return 0
	}
	if strings.HasSuffix(h, ".ghe.com") {
		return 1
	}
	return 2
}

func copilotAPIHost(host string) string {
	h := normalizeHost(host)
	if h == "" || h == "github.com" || h == "api.github.com" {
		return "api.github.com"
	}
	if strings.HasSuffix(h, ".ghe.com") && len(h) > len(".ghe.com") {
		if strings.HasPrefix(h, "api.") {
			return h
		}
		return "api." + h
	}
	return ""
}

func copilotPlanLabel(v any) string {
	s, _ := v.(string)
	if s == "" {
		return ""
	}
	known := map[string]string{
		"free": "Free", "individual": "Individual", "pro": "Pro", "business": "Business",
		"enterprise": "Enterprise", "for_educators": "Educators",
	}
	if label, ok := known[strings.ToLower(s)]; ok {
		return label
	}
	return s
}

// ---------- Cursor ----------

func cursorStateDB() string {
	switch runtime.GOOS {
	case "windows":
		if v := os.Getenv("APPDATA"); v != "" {
			return filepath.Join(v, "Cursor", "User", "globalStorage", "state.vscdb")
		}
		return filepath.Join(homeDir(), "AppData", "Roaming", "Cursor", "User", "globalStorage", "state.vscdb")
	case "darwin":
		return filepath.Join(homeDir(), "Library", "Application Support", "Cursor", "User", "globalStorage", "state.vscdb")
	default:
		if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
			return filepath.Join(v, "Cursor", "User", "globalStorage", "state.vscdb")
		}
		return filepath.Join(homeDir(), ".config", "Cursor", "User", "globalStorage", "state.vscdb")
	}
}

func readCursor(ctx context.Context) Provider {
	p := empty("cursor", "Cursor", ConnDisconnected)
	token, err := cursorAccessToken(cursorStateDB())
	if err != nil {
		p.Connection = ConnTransientFailure
		p.Notes = append(p.Notes, "读取 Cursor 本地会话失败（Cursor 可能正占用数据库）")
		return p
	}
	if token == "" {
		p.Notes = append(p.Notes, "Cursor 未登录")
		return p
	}
	if strings.HasPrefix(token, "cursor-safe-storage:") {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "Cursor 加密了本地会话，Meter 暂无法解开；重新登录 Cursor 后刷新")
		return p
	}
	cookie := cursorSessionCookie(token, time.Now())
	if cookie == "" {
		p.Connection = ConnTerminalFailure
		p.LoginExpired = true
		p.Notes = append(p.Notes, "Cursor 会话已过期，重新登录 Cursor 后刷新")
		return p
	}
	req, _ := http.NewRequest("GET", "https://cursor.com/api/usage-summary", nil)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Cookie", cookie)
	var body map[string]any
	status, err := getJSON(ctx, req, &body)
	if err != nil {
		switch {
		case status == 401 || status == 403:
			p.Connection = ConnTerminalFailure
			p.LoginExpired = true
			p.Notes = append(p.Notes, "Cursor 拒绝了当前会话，重新登录后刷新")
		case status == 429:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "Cursor 限流，稍后重试")
		default:
			p.Connection = ConnTransientFailure
			p.Error = err.Error()
		}
		return p
	}
	windows := cursorWindows(body)
	if len(windows) == 0 {
		p.Connection = ConnTransientFailure
		p.Error = "响应中没有可用额度"
		return p
	}
	out := connected("cursor", "Cursor", windows)
	out.PlanLabel = cursorPlanLabel(body["membershipType"])
	return out
}

func cursorWindows(body map[string]any) []Window {
	individual, _ := body["individualUsage"].(map[string]any)
	plan, _ := individual["plan"].(map[string]any)
	overall, _ := individual["overall"].(map[string]any)
	team, _ := body["teamUsage"].(map[string]any)
	pooled, _ := team["pooled"].(map[string]any)
	onDemand, _ := team["onDemand"].(map[string]any)

	auto := cursorPercent(plan["autoPercentUsed"])
	api := cursorPercent(plan["apiPercentUsed"])
	monthly, has := cursorPercentOK(plan["totalPercentUsed"])
	if !has {
		if auto != nil && api != nil {
			m := *auto
			if *api > m {
				m = *api
			}
			monthly, has = &m, true
		} else if api != nil {
			monthly, has = api, true
		} else if auto != nil {
			monthly, has = auto, true
		}
	}
	if !has {
		monthly, has = cursorRatio(plan["used"], plan["limit"])
	}
	if !has {
		monthly, has = cursorRatio(overall["used"], overall["limit"])
	}
	if !has {
		monthly, has = cursorRatio(pooled["used"], pooled["limit"])
	}
	if !has {
		if unlim, _ := body["isUnlimited"].(bool); unlim {
			zero := 0.0
			monthly, has = &zero, true
		}
	}
	teamOnDemand, teamHas := cursorRatio(onDemand["used"], onDemand["limit"])
	if enabled, ok := onDemand["enabled"].(bool); ok && !enabled {
		teamHas = false
	}
	if !has {
		monthly, has = teamOnDemand, teamHas
	}
	if !has {
		return nil
	}
	var reset time.Time
	if s, ok := body["billingCycleEnd"].(string); ok {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			reset = t
		}
	}
	label := "Monthly"
	if !cursorPercentOK2(plan["totalPercentUsed"]) && auto == nil && api == nil {
		label = "Team on-demand"
	}
	windows := []Window{{Label: label, Percent: pct(*monthly), ResetsAt: reset}}
	if auto != nil {
		windows = append(windows, Window{Label: "Auto", Percent: pct(*auto), ResetsAt: reset})
	}
	if api != nil {
		windows = append(windows, Window{Label: "API", Percent: pct(*api), ResetsAt: reset})
	}
	if v, ok := cursorRatio(individual["onDemand"].(map[string]any)["used"], individual["onDemand"].(map[string]any)["limit"]); ok {
		windows = append(windows, Window{Label: "On-demand", Percent: pct(*v), ResetsAt: reset})
	}
	if v, ok := cursorRatio(pooled["used"], pooled["limit"]); ok {
		windows = append(windows, Window{Label: "Team pool", Percent: pct(*v), ResetsAt: reset})
	}
	if teamHas && cursorPercentOK2(plan["totalPercentUsed"]) {
		windows = append(windows, Window{Label: "Team on-demand", Percent: pct(*teamOnDemand), ResetsAt: reset})
	}
	return windows
}

func cursorPercent(v any) *float64 {
	f, ok := num(v)
	if !ok || f < 0 {
		return nil
	}
	return &f
}

func cursorPercentOK(v any) (*float64, bool) {
	f := cursorPercent(v)
	return f, f != nil
}

func cursorPercentOK2(v any) bool { return cursorPercent(v) != nil }

func cursorRatio(used, limit any) (*float64, bool) {
	u, ok1 := num(used)
	l, ok2 := num(limit)
	if !ok1 || !ok2 || u < 0 || l <= 0 {
		return nil, false
	}
	v := u / l * 100
	if v > 100 {
		v = 100
	}
	return &v, true
}

func cursorPlanLabel(v any) string {
	s, _ := v.(string)
	if s == "" {
		return ""
	}
	known := map[string]string{
		"pro": "Pro", "pro_plus": "Pro Plus", "pro plus": "Pro Plus", "business": "Business",
		"enterprise": "Enterprise", "hobby": "Hobby", "free": "Hobby", "ultra": "Ultra",
	}
	if label, ok := known[strings.ToLower(s)]; ok {
		return label
	}
	return s
}

// cursorSessionCookie 把 access token 组装成 Cursor 网页会话 cookie。
// token 必须是三段 JWT、带 sub、且未过期（留 60 秒余量）。
func cursorSessionCookie(token string, now time.Time) string {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return ""
	}
	payload := decodeBase64URL(parts[1])
	if payload == "" {
		return ""
	}
	var claims struct {
		Sub string  `json:"sub"`
		Exp float64 `json:"exp"`
	}
	if json.Unmarshal([]byte(payload), &claims) != nil || claims.Sub == "" {
		return ""
	}
	segs := strings.Split(claims.Sub, "|")
	userID := ""
	for _, s := range segs {
		if s != "" {
			userID = s
		}
	}
	if userID == "" {
		return ""
	}
	if claims.Exp == 0 || float64(now.Unix())+60 >= claims.Exp {
		return ""
	}
	return "WorkosCursorSessionToken=" + userID + "%3A%3A" + token
}

func decodeBase64URL(s string) string {
	s = strings.ReplaceAll(s, "-", "+")
	s = strings.ReplaceAll(s, "_", "/")
	switch len(s) % 4 {
	case 2:
		s += "=="
	case 3:
		s += "="
	}
	data, err := base64Decode(s)
	if err != nil {
		return ""
	}
	return string(data)
}

// ---------- Kimi ----------

func kimiHome() string {
	if v := os.Getenv("KIMI_CODE_HOME"); v != "" {
		return v
	}
	return filepath.Join(homeDir(), ".kimi-code")
}

func readKimi(ctx context.Context) Provider {
	p := empty("kimi", "Kimi", ConnDisconnected)
	raw, err := readFileLimited(filepath.Join(kimiHome(), "credentials", "kimi-code.json"), 64<<10)
	if err != nil {
		p.Notes = append(p.Notes, "未找到 ~/.kimi-code/credentials/kimi-code.json")
		return p
	}
	var cred struct {
		AccessToken string  `json:"access_token"`
		ExpiresAt   float64 `json:"expires_at"` // 秒
	}
	if json.Unmarshal(raw, &cred) != nil || cred.AccessToken == "" {
		p.Notes = append(p.Notes, "凭证格式未识别")
		return p
	}
	if cred.ExpiresAt == 0 || cred.ExpiresAt <= float64(time.Now().Unix())+60 {
		p.Connection = ConnTerminalFailure
		p.LoginExpired = true
		p.Notes = append(p.Notes, "登录已过期，运行一次 Kimi CLI 后刷新")
		return p
	}
	device := ""
	if d, err := readFileLimited(filepath.Join(kimiHome(), "device_id"), 4<<10); err == nil {
		device = strings.TrimSpace(string(d))
	}

	req, _ := http.NewRequest("GET", "https://api.kimi.com/coding/v1/usages", nil)
	req.Header.Set("Authorization", "Bearer "+cred.AccessToken)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("X-Msh-Platform", "kimi_code_cli")
	if device != "" {
		req.Header.Set("X-Msh-Device-Id", device)
	}
	var body map[string]any
	status, err := getJSON(ctx, req, &body)
	if err != nil {
		if status == 401 || status == 403 {
			p.Connection = ConnTerminalFailure
			p.LoginExpired = true
			p.Notes = append(p.Notes, "登录已失效，运行一次 Kimi CLI 后刷新")
			return p
		}
		p.Connection = ConnTransientFailure
		p.Error = err.Error()
		return p
	}
	windows := []Window{}
	if w, ok := kimiWindow("Weekly", body["usage"]); ok {
		windows = append(windows, w)
	}
	if limits, ok := body["limits"].([]any); ok {
		for _, item := range limits {
			row, ok := item.(map[string]any)
			if !ok {
				continue
			}
			win, _ := row["window"].(map[string]any)
			label := kimiWindowLabel(win["duration"], win["timeUnit"])
			if w, ok := kimiWindow(label, row["detail"]); ok {
				windows = append(windows, w)
			}
		}
	}
	if len(windows) == 0 {
		p.Connection = ConnTransientFailure
		p.Error = "响应中没有额度窗口"
		return p
	}
	out := connected("kimi", "Kimi", windows)
	if user, ok := body["user"].(map[string]any); ok {
		if member, ok := user["membership"].(map[string]any); ok {
			out.PlanLabel = kimiPlanLabel(member["level"])
		}
	}
	if parallel, ok := body["parallel"].(map[string]any); ok {
		if limit, ok := num(parallel["limit"]); ok && limit > 0 {
			out.Notes = append(out.Notes, fmt.Sprintf("并行会话 %.0f", limit))
		}
	}
	return out
}

func kimiWindow(label string, detail any) (Window, bool) {
	row, ok := detail.(map[string]any)
	if !ok {
		return Window{}, false
	}
	limit, ok := num(row["limit"])
	if !ok || limit <= 0 {
		return Window{}, false
	}
	used, hasUsed := num(row["used"])
	if !hasUsed {
		remaining, hasRem := num(row["remaining"])
		if hasRem {
			used = limit - remaining
			if used < 0 {
				used = 0
			}
		} else {
			used = 0
		}
	}
	w := Window{Label: label, Percent: pct(used / limit * 100)}
	for _, key := range []string{"resetTime", "resetAt", "reset_time", "reset_at"} {
		if v, ok := row[key]; ok {
			if t := kimiTime(v); !t.IsZero() {
				w.ResetsAt = t
				break
			}
		}
	}
	return w, true
}

func kimiTime(v any) time.Time {
	switch x := v.(type) {
	case string:
		if x == "" {
			return time.Time{}
		}
		if isDigits(x) {
			var secs float64
			fmt.Sscanf(x, "%f", &secs)
			return time.Unix(int64(secs), 0)
		}
		if t, err := time.Parse(time.RFC3339Nano, x); err == nil {
			return t
		}
	case float64:
		if x > 0 {
			return time.Unix(int64(x), 0)
		}
	}
	return time.Time{}
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	dots := 0
	for _, r := range s {
		if r == '.' {
			dots++
			if dots > 1 {
				return false
			}
			continue
		}
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

func kimiWindowLabel(duration, unit any) string {
	d, ok := num(duration)
	u, ok2 := unit.(string)
	if !ok || !ok2 || u == "" {
		return "Rate limit"
	}
	unitName := strings.ToLower(strings.TrimPrefix(u, "TIME_UNIT_"))
	unitName = strings.TrimSuffix(unitName, "s")
	if unitName == "minute" && d >= 60 && int(d)%60 == 0 {
		d /= 60
		unitName = "hour"
	}
	n := int(d)
	switch unitName {
	case "minute":
		return fmt.Sprintf("%d-min", n)
	case "hour":
		if n == 1 {
			return "Hourly"
		}
		return fmt.Sprintf("%d-hour", n)
	case "day":
		switch n {
		case 1:
			return "Daily"
		case 7:
			return "Weekly"
		}
		return fmt.Sprintf("%d-day", n)
	case "week":
		if n == 1 {
			return "Weekly"
		}
		return fmt.Sprintf("%d-week", n)
	case "month":
		if n == 1 {
			return "Monthly"
		}
		return fmt.Sprintf("%d-month", n)
	}
	return fmt.Sprintf("%d %s", n, unitName)
}

func kimiPlanLabel(v any) string {
	s, _ := v.(string)
	if s == "" {
		return ""
	}
	s = strings.TrimPrefix(strings.TrimPrefix(s, "LEVEL_"), "level_")
	s = strings.ReplaceAll(s, "_", " ")
	words := strings.Fields(strings.ToLower(s))
	for i, w := range words {
		if w != "" {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, " ")
}

// ---------- helpers ----------

func num(v any) (float64, bool) {
	switch x := v.(type) {
	case float64:
		return x, true
	case int:
		return float64(x), true
	case int64:
		return float64(x), true
	case json.Number:
		f, err := x.Float64()
		return f, err == nil
	case string:
		s := strings.TrimSpace(x)
		if s == "" {
			return 0, false
		}
		var f float64
		if _, err := fmt.Sscanf(s, "%f", &f); err != nil {
			return 0, false
		}
		return f, true
	}
	return 0, false
}

// ErrNoCredential 用于区分「没登录」和「读取失败」。
var ErrNoCredential = errors.New("no credential")

func isWindows() bool { return runtime.GOOS == "windows" }
func isDarwin() bool  { return runtime.GOOS == "darwin" }
