package quota

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const clinePassUsageEndpoint = "https://api.cline.bot/api/v1/users/me/plan/usage-limits"

// ---------- ClinePass ----------

// clinePassAPIKey 先看环境变量，再看 Cline CLI 自己留下的登录。
func clinePassCredential() (token string, oauth bool, expiresAt time.Time, ok bool) {
	for _, name := range []string{"CLINEPASS_API_KEY", "CLINE_API_KEY"} {
		if v := strings.TrimSpace(os.Getenv(name)); v != "" {
			return v, false, time.Time{}, true
		}
	}
	raw, err := readFileLimited(clineProvidersPath(), 1<<20)
	if err != nil {
		return "", false, time.Time{}, false
	}
	var root struct {
		Providers struct {
			Cline struct {
				Settings map[string]any `json:"settings"`
			} `json:"cline"`
		} `json:"providers"`
	}
	if json.Unmarshal(raw, &root) != nil || root.Providers.Cline.Settings == nil {
		return "", false, time.Time{}, false
	}
	settings := root.Providers.Cline.Settings
	auth, _ := settings["auth"].(map[string]any)
	if access, _ := auth["accessToken"].(string); strings.TrimSpace(access) != "" {
		access = strings.TrimSpace(access)
		if !strings.HasPrefix(access, "workos:") {
			access = "workos:" + access
		}
		var exp time.Time
		if secs, ok := num(auth["expiresAt"]); ok && secs > 0 {
			// 可能是毫秒也可能是秒；毫秒值远大于 1e12。
			if secs >= 1e12 {
				secs /= 1000
			}
			exp = time.Unix(int64(secs), 0)
		}
		return access, true, exp, true
	}
	for _, key := range []any{settings["apiKey"], auth["apiKey"]} {
		if s, _ := key.(string); strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s), false, time.Time{}, true
		}
	}
	return "", false, time.Time{}, false
}

// clineProvidersPath 复刻 Cline 自己的查找顺序：设置文件覆盖 → 数据目录 → Cline 目录。
func clineProvidersPath() string {
	resolve := func(name string) string {
		v := strings.TrimSpace(os.Getenv(name))
		if v == "" {
			return ""
		}
		if v == "~" {
			return homeDir()
		}
		if strings.HasPrefix(v, "~/") {
			return filepath.Join(homeDir(), v[2:])
		}
		return v
	}
	if file := resolve("CLINE_PROVIDER_SETTINGS_PATH"); file != "" {
		return file
	}
	dataDir := resolve("CLINE_DATA_DIR")
	if dataDir == "" {
		base := resolve("CLINE_DIR")
		if base == "" {
			base = filepath.Join(homeDir(), ".cline")
		}
		dataDir = filepath.Join(base, "data")
	}
	return filepath.Join(dataDir, "settings", "providers.json")
}

func readClinePass(ctx context.Context) Provider {
	p := empty("clinepass", "ClinePass", ConnDisconnected)
	token, oauth, expiresAt, ok := clinePassCredential()
	if !ok {
		p.Notes = append(p.Notes, "未找到 CLINEPASS_API_KEY / CLINE_API_KEY 或 ~/.cline 的登录")
		return p
	}
	// OAuth 过期是暂时的：cline 一跑就会刷新这个文件，下一次读自己会好。
	if oauth && !expiresAt.IsZero() && !expiresAt.After(time.Now()) {
		p.Connection = ConnTransientFailure
		p.Notes = append(p.Notes, "Cline 登录已过期，在 Cline 里发一条消息或运行 `cline auth cline` 后刷新")
		return p
	}

	req, _ := http.NewRequest("GET", clinePassUsageEndpoint, nil)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)
	var body map[string]any
	status, err := getJSON(ctx, req, &body)
	if err != nil {
		switch {
		case status == 401 || status == 403:
			if oauth {
				p.Connection = ConnTransientFailure
				p.Notes = append(p.Notes, "Cline 登录已过期，重新登录后刷新")
			} else {
				p.Connection = ConnTerminalFailure
				p.Notes = append(p.Notes, "ClinePass 拒绝了这个 API key")
			}
		case status == 429:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "ClinePass 限流，稍后重试")
		case status >= 500:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "ClinePass 暂时不可用")
		default:
			p.Connection = ConnTransientFailure
			p.Error = err.Error()
		}
		return p
	}
	out, ok := clinePassUsage(body)
	if !ok {
		p.Connection = ConnTransientFailure
		p.Notes = append(p.Notes, "ClinePass 的额度响应格式不对")
		return p
	}
	return out
}

// clinePassUsage 解析公开契约：success=true，data.limits[] 带 type / percentUsed。
// 字段在但值不对算坏响应；只有未知的窗口类型才跳过，新窗口不会把读数弄坏。
func clinePassUsage(body map[string]any) (Provider, bool) {
	if success, _ := body["success"].(bool); !success {
		return Provider{}, false
	}
	data, _ := body["data"].(map[string]any)
	if data == nil {
		return Provider{}, false
	}
	limits, ok := data["limits"].([]any)
	if !ok {
		return Provider{}, false
	}
	labels := map[string]string{"five_hour": "5-hour", "weekly": "Weekly", "monthly": "Monthly"}
	byType := map[string]Window{}
	for _, raw := range limits {
		limit, ok := raw.(map[string]any)
		if !ok {
			return Provider{}, false
		}
		typ, _ := limit["type"].(string)
		label, known := labels[typ]
		if !known {
			continue
		}
		percent, ok := num(limit["percentUsed"])
		if !ok {
			return Provider{}, false
		}
		w := Window{Kind: KindForLabel(label), Label: label, Percent: pct(percent)}
		if v, present := limit["resetsAt"]; present && v != nil {
			s, _ := v.(string)
			t, err := time.Parse(time.RFC3339Nano, s)
			if err != nil {
				return Provider{}, false
			}
			w.ResetsAt = t
		}
		byType[typ] = w
	}
	windows := []Window{}
	for _, typ := range []string{"five_hour", "weekly", "monthly"} {
		if w, ok := byType[typ]; ok {
			windows = append(windows, w)
		}
	}
	if len(windows) == 0 {
		return Provider{}, false
	}
	out := connected("clinepass", "ClinePass", windows)
	primary := windows[0]
	for _, typ := range []string{"weekly", "five_hour", "monthly"} {
		if w, ok := byType[typ]; ok {
			primary = w
			break
		}
	}
	out.Primary = &primary
	return out, true
}
