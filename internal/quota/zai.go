package quota

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Z.ai Coding Plan 的额度接口。Z.ai（Pi CLI 登录）与 ZCode（桌面 App 登录）
// 用不同凭证打同一个端点，响应体逐字节相同，所以窗口解析只写一份。
const zaiUsageEndpoint = "https://api.z.ai/api/monitor/usage/quota/limit"

// ---------- 共享解析 ----------

// zaiPlanUsage 解析 Z.ai 的 quota/limit 响应。
// rejected=true 表示响应体里的业务码是 401/403（ZCode 的 JWT 没有 exp，
// 业务码是唯一的过期信号）。ok=false 表示没有可用窗口。
func zaiPlanUsage(providerID, name string, body map[string]any) (Provider, bool, bool) {
	if code, ok := num(body["code"]); ok && (code == 401 || code == 403) {
		return Provider{}, true, false
	}
	if success, ok := body["success"].(bool); ok && !success {
		return Provider{}, false, false
	}
	payload := body
	if data, ok := body["data"].(map[string]any); ok {
		payload = data
	}
	limits, ok := payload["limits"].([]any)
	if !ok {
		return Provider{}, false, false
	}

	var fiveHour, weekly *Window
	for _, raw := range limits {
		limit, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		kind, _ := limit["type"].(string)
		if kind != "CREDIT_LIMIT" && kind != "TOKENS_LIMIT" {
			continue
		}
		label := zaiWindowLabel(limit["unit"], limit["number"])
		if label == "" {
			continue
		}
		percent, ok := num(limit["percentage"])
		if !ok {
			current, cok := num(limit["currentValue"])
			total, tok := num(limit["usage"])
			if !cok || !tok || total <= 0 {
				continue
			}
			percent = current / total * 100
		}
		w := Window{
			Kind:     KindForLabel(label),
			Label:    label,
			Percent:  pct(percent),
			ResetsAt: zaiResetTime(limit["nextResetTime"]),
		}
		if label == "Weekly" {
			weekly = &w
		} else {
			fiveHour = &w
		}
	}

	windows := []Window{}
	if fiveHour != nil {
		windows = append(windows, *fiveHour)
	}
	if weekly != nil {
		windows = append(windows, *weekly)
	}
	if len(windows) == 0 {
		return Provider{}, false, false
	}
	// primary 优先周窗口，与 codeburn 一致；展示顺序仍是 5 小时在前。
	out := connected(providerID, name, windows)
	out.PlanLabel = zaiPlanLabel(payload["level"])
	primary := windows[0]
	if weekly != nil {
		primary = *weekly
	}
	out.Primary = &primary
	return out, false, true
}

// zaiWindowLabel 只给计划真正计量的两个窗口命名。
func zaiWindowLabel(unit, count any) string {
	u, uok := num(unit)
	c, cok := num(count)
	if !uok || !cok {
		return ""
	}
	if u == 3 && c == 5 {
		return "5-hour"
	}
	if u == 6 && c == 1 {
		return "Weekly"
	}
	return ""
}

// zaiResetTime 接受 ISO-8601、epoch 秒、epoch 毫秒三种写法。
func zaiResetTime(v any) time.Time {
	if epoch, ok := num(v); ok {
		secs := epoch
		if epoch >= 1e12 {
			secs = epoch / 1000
		}
		return time.Unix(int64(secs), 0)
	}
	if s, ok := v.(string); ok && s != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

// zaiPlanLabel 把 "coding_pro" 变成 "Coding Pro"。
func zaiPlanLabel(v any) string {
	s, _ := v.(string)
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "_", " ")
	words := strings.Fields(strings.ToLower(s))
	for i, w := range words {
		words[i] = strings.ToUpper(w[:1]) + w[1:]
	}
	return strings.Join(words, " ")
}

// ---------- Z.ai ----------

func zaiCredentialPath() string { return filepath.Join(homeDir(), ".pi", "agent", "auth.json") }

// zaiAPIKey 先看 ZAI_API_KEY，再看 Pi CLI 自己留的登录。
func zaiAPIKey() string {
	if v := strings.TrimSpace(os.Getenv("ZAI_API_KEY")); v != "" {
		return v
	}
	raw, err := readFileLimited(zaiCredentialPath(), 64<<10)
	if err != nil {
		return ""
	}
	var auth map[string]any
	if json.Unmarshal(raw, &auth) != nil {
		return ""
	}
	entry, _ := auth["zai"].(map[string]any)
	key, _ := entry["key"].(string)
	return strings.TrimSpace(key)
}

func readZai(ctx context.Context) Provider {
	p := empty("zai", "Z.ai", ConnDisconnected)
	key := zaiAPIKey()
	if key == "" {
		p.Notes = append(p.Notes, "未找到 ZAI_API_KEY 或 ~/.pi/agent/auth.json 里的 zai.key")
		return p
	}
	req, _ := http.NewRequest("GET", zaiUsageEndpoint, nil)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en")
	// Z.ai 的密钥是裸 Authorization，不是 Bearer。
	req.Header.Set("Authorization", key)
	var body map[string]any
	status, err := getJSON(ctx, req, &body)
	if err != nil {
		switch {
		case status == 401 || status == 403:
			p.Connection = ConnTerminalFailure
			p.Notes = append(p.Notes, "Z.ai 拒绝了这个 API key")
		case status == 429:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "Z.ai 限流，稍后重试")
		case status >= 500:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "Z.ai 暂时不可用")
		default:
			p.Connection = ConnTransientFailure
			p.Error = err.Error()
		}
		return p
	}
	out, rejected, ok := zaiPlanUsage("zai", "Z.ai", body)
	if rejected {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "Z.ai 拒绝了这个 API key")
		return p
	}
	if !ok {
		p.Connection = ConnTransientFailure
		p.Notes = append(p.Notes, "Z.ai 返回了无法识别的额度响应")
		return p
	}
	return out
}

// ---------- ZCode ----------

const zcodeStorageKey = "oauth:zai:access_token"

// zcodeAppData 是 ZCode 桌面 App 的 Electron userData 根目录。
func zcodeAppData() string {
	if v := strings.TrimSpace(os.Getenv("ZCODE_DATA_DIR")); v != "" {
		return v
	}
	home := homeDir()
	switch {
	case isWindows():
		base := strings.TrimSpace(os.Getenv("APPDATA"))
		if base == "" {
			base = filepath.Join(home, "AppData", "Roaming")
		}
		return filepath.Join(base, "ZCode")
	case isDarwin():
		return filepath.Join(home, "Library", "Application Support", "ZCode")
	default:
		base := strings.TrimSpace(os.Getenv("XDG_CONFIG_HOME"))
		if base == "" {
			base = filepath.Join(home, ".config")
		}
		return filepath.Join(base, "ZCode")
	}
}

func zcodeStorageDir() string {
	return filepath.Join(zcodeAppData(), "session", "Partitions", "zcode-coding-plan", "Local Storage", "leveldb")
}

// readZcode 从 ZCode 的 Chromium Local Storage 日志里取 z.ai OAuth token。
// 只读；token 只用一次请求，绝不落盘、绝不进日志。
func readZcode(ctx context.Context) Provider {
	p := empty("zcode", "ZCode", ConnDisconnected)
	token, found, err := zcodeAccessToken(zcodeStorageDir())
	if err != nil {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "ZCode 最新一条登录记录读不出来，请重新登录 ZCode")
		return p
	}
	if !found {
		p.Notes = append(p.Notes, "未找到 ZCode 的 coding-plan 登录")
		return p
	}
	if token == "" {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "登录已失效，打开 ZCode 重新登录后刷新")
		return p
	}

	req, _ := http.NewRequest("GET", zaiUsageEndpoint, nil)
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Accept-Language", "en-US,en")
	req.Header.Set("Authorization", "Bearer "+token)
	var body map[string]any
	status, err := getJSON(ctx, req, &body)
	if err != nil {
		switch {
		case status == 401 || status == 403:
			p.Connection = ConnTerminalFailure
			p.Notes = append(p.Notes, "登录已失效，打开 ZCode 重新登录后刷新")
		case status == 429:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "Z.ai 限流，稍后重试")
		case status >= 500:
			p.Connection = ConnTransientFailure
			p.Notes = append(p.Notes, "Z.ai 暂时不可用")
		default:
			p.Connection = ConnTransientFailure
			p.Error = err.Error()
		}
		return p
	}
	out, rejected, ok := zaiPlanUsage("zcode", "ZCode", body)
	if rejected {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "登录已失效，打开 ZCode 重新登录后刷新")
		return p
	}
	if !ok {
		p.Connection = ConnTransientFailure
		p.Notes = append(p.Notes, "Z.ai 返回了无法识别的额度响应")
		return p
	}
	return out
}

// zcodeAccessToken 扫描 leveldb 的 .log 日志。
// found=false 表示任何日志里都没有这条登录（等同没登录）；
// token 为空字符串表示最新一次写入是删除（App 清掉了登录）；
// error 表示最新那条记录读不出来——此时不退回更旧的 token。
func zcodeAccessToken(dir string) (token string, found bool, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", false, nil
	}
	journals := make([]string, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(e.Name(), ".log") {
			journals = append(journals, e.Name())
		}
	}
	// 日志名是零填充的计数，倒序即最新在前。
	sort.Sort(sort.Reverse(sort.StringSlice(journals)))
	for _, name := range journals {
		data, err := readFileLimited(filepath.Join(dir, name), 16<<20)
		if err != nil {
			continue
		}
		tok, hit, err := zcodeTokenInJournal(data)
		if err != nil {
			return "", false, err
		}
		if hit {
			return tok, true, nil
		}
	}
	return "", false, nil
}

var zcodeOriginPrefix = []byte("_https://zcode.z.ai\x00")

type zcodeHit struct {
	at   int
	name []byte
	flag byte
}

func zcodeTokenInJournal(data []byte) (string, bool, error) {
	hits := []zcodeHit{}
	for _, enc := range []struct {
		name []byte
		flag byte
	}{
		{[]byte(zcodeStorageKey), 0x01},                    // Latin-1
		{utf16leBytes(zcodeStorageKey), 0x00},              // UTF-16LE
	} {
		for at := indexBytes(data, enc.name, 0); at >= 0; at = indexBytes(data, enc.name, at+1) {
			hits = append(hits, zcodeHit{at: at, name: enc.name, flag: enc.flag})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].at > hits[j].at })
	for _, h := range hits {
		tag, ok := zcodeRecordTag(data, h.at, h.name, h.flag)
		if !ok {
			continue
		}
		if tag == 0x00 {
			return "", true, nil
		}
		length, start, ok := leveldbVarint(data, h.at+len(h.name))
		if !ok || length < 1 || start+length > len(data) {
			return "", true, fmt.Errorf("zcode: 登录记录长度不合法")
		}
		flag := data[start]
		if flag != 0x00 && flag != 0x01 {
			return "", true, fmt.Errorf("zcode: 登录记录编码标记不合法")
		}
		if flag == 0x00 && (length-1)%2 != 0 {
			return "", true, fmt.Errorf("zcode: UTF-16 登录记录长度不合法")
		}
		raw := data[start+1 : start+length]
		var value string
		if flag == 0x01 {
			value = string(raw)
		} else {
			value = decodeUTF16LE(raw)
		}
		if value != "" && !isZcodeToken(value) {
			return "", true, fmt.Errorf("zcode: 登录记录不是合法 token")
		}
		return value, true, nil
	}
	return "", false, nil
}

// zcodeRecordTag 判断 at 处的键名是否属于「origin + 键名」的 leveldb 记录，
// 返回该记录的 tag（1 写入 / 0 删除）。
func zcodeRecordTag(data []byte, at int, name []byte, flag byte) (byte, bool) {
	keyStart := at - 1 - len(zcodeOriginPrefix)
	if keyStart < 2 || data[at-1] != flag || !bytesEqual(data[keyStart:at-1], zcodeOriginPrefix) {
		return 0, false
	}
	keyLength := at + len(name) - keyStart
	for n := 1; n <= 3 && keyStart-n >= 1; n++ {
		length, end, ok := leveldbVarint(data, keyStart-n)
		if !ok || end != keyStart || length != keyLength {
			continue
		}
		tag := data[keyStart-n-1]
		if tag == 0x00 || tag == 0x01 {
			return tag, true
		}
	}
	return 0, false
}

// leveldbVarint 读一个最多 5 字节的 varint32，返回值和下一字节偏移。
func leveldbVarint(data []byte, at int) (int, int, bool) {
	value := 0
	for i := 0; i < 5 && at+i < len(data); i++ {
		b := data[at+i]
		value += int(b&0x7f) << (7 * i)
		if b < 0x80 {
			return value, at + i + 1, true
		}
	}
	return 0, 0, false
}

func isZcodeToken(s string) bool {
	if len(s) < 24 {
		return false
	}
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
		case r == '_' || r == '-' || r == '.' || r == '=' || r == '+' || r == '/':
		default:
			return false
		}
	}
	return true
}

func utf16leBytes(s string) []byte {
	out := make([]byte, 0, len(s)*2)
	for _, r := range s {
		if r > 0xFFFF {
			// 键名全是 ASCII，不需要代理对；保守起见按替换字符处理。
			r = 0xFFFD
		}
		out = append(out, byte(r), byte(r>>8))
	}
	return out
}

func decodeUTF16LE(b []byte) string {
	runes := make([]rune, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		runes = append(runes, rune(uint16(b[i])|uint16(b[i+1])<<8))
	}
	return string(runes)
}

func indexBytes(hay, needle []byte, from int) int {
	if from < 0 || from > len(hay) || len(needle) == 0 {
		return -1
	}
	i := strings.Index(string(hay[from:]), string(needle))
	if i < 0 {
		return -1
	}
	return from + i
}

func bytesEqual(a, b []byte) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
