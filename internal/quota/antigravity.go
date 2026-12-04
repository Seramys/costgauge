package quota

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Antigravity 的额度只从本机读：Antigravity App 自己的语言服务器，
// 或已登录的 `agy` CLI 内嵌服务器。没有 Google OAuth 兜底——本机没有
// 服务器在应答时，就报 disconnected。
//
// 协议未公开、属于实验性；两个端点都是 Connect-RPC JSON：
//   - POST /exa.language_server_pb.LanguageServerService/RetrieveUserQuotaSummary
//   - POST /exa.language_server_pb.LanguageServerService/GetUserStatus
//
// 本机 HTTPS 用自签证书，所以只对 127.0.0.1 回环探测放开 TLS 校验。
const (
	agSummaryPath = "/exa.language_server_pb.LanguageServerService/RetrieveUserQuotaSummary"
	agStatusPath  = "/exa.language_server_pb.LanguageServerService/GetUserStatus"
	agLocalTimout = 3 * time.Second
)

var (
	agLanguageServer = regexp.MustCompile(`language[_-]server(_macos)?(_arm)?`)
	agIDEMarker      = regexp.MustCompile(`(?i)antigravity[-_]ide`)
	agCLIMarker      = regexp.MustCompile(`(?i)antigravity[-_]cli`)
	agAgyBinary      = regexp.MustCompile(`(^|/|\s)agy(\s|$)`)
	// RE2 没有前瞻：用「后面是引号/空白/结尾」替代 `antigravity(?![\w-])`。
	agAppMarker = regexp.MustCompile(`(?i)--app_data_dir[= ]"?antigravity("|\s|$)|/antigravity/`)
	agHubFile        = regexp.MustCompile(`^hub_\d+\.json$`)
	agCSRFToken      = regexp.MustCompile(`^[\w-]+$`)
)

// 本机回环专用客户端：跳过证书校验只对 127.0.0.1 生效。
var agClient = &http.Client{
	Timeout: agLocalTimout,
	Transport: &http.Transport{
		TLSClientConfig: &tls.Config{InsecureSkipVerify: true}, //nolint:gosec // 仅回环
		Proxy:           nil,
	},
}

type agCandidate struct {
	pid     string
	cli     bool
	csrf    string
	extPort int
}

func agDaemonDir() string {
	return filepath.Join(homeDir(), ".gemini", "antigravity", "daemon")
}

// agDaemonHub 读 hub_<port>.json：新版服务器把 CSRF token 写在文件里，
// 并带上自己的 pid；进程退出后文件会留下，所以只认最新的、pid 匹配的那个。
func agDaemonHub(pid string) (csrf string, httpsPort int, ok bool) {
	entries, err := os.ReadDir(agDaemonDir())
	if err != nil {
		return "", 0, false
	}
	var newest time.Time
	for _, e := range entries {
		if e.IsDir() || !agHubFile.MatchString(e.Name()) {
			continue
		}
		file := filepath.Join(agDaemonDir(), e.Name())
		raw, err := readFileLimited(file, 64<<10)
		if err != nil {
			continue
		}
		var hub struct {
			PID       float64 `json:"pid"`
			CSRFToken string  `json:"csrfToken"`
			HTTPSPort float64 `json:"httpsPort"`
		}
		if json.Unmarshal(raw, &hub) != nil {
			continue
		}
		if strconv.Itoa(int(hub.PID)) != pid || !agCSRFToken.MatchString(hub.CSRFToken) {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.ModTime().After(newest) {
			continue
		}
		newest = info.ModTime()
		csrf, httpsPort, ok = hub.CSRFToken, int(hub.HTTPSPort), true
	}
	return csrf, httpsPort, ok
}

func agFlagValue(line, flag string) string {
	re := regexp.MustCompile(regexp.QuoteMeta(flag) + `[= ]([^\s]+)`)
	if m := re.FindStringSubmatch(line); m != nil {
		return m[1]
	}
	return ""
}

// agClassifyProcess 判断一行 `ps`/Win32_Process 输出是不是候选服务器。
func agClassifyProcess(line string) (agCandidate, bool) {
	isServer := agLanguageServer.MatchString(line)
	isCLI := !isServer && (agCLIMarker.MatchString(line) || agAgyBinary.MatchString(line))
	if !isServer && !isCLI {
		return agCandidate{}, false
	}
	trimmed := strings.TrimSpace(line)
	end := 0
	for end < len(trimmed) && trimmed[end] >= '0' && trimmed[end] <= '9' {
		end++
	}
	if end == 0 {
		return agCandidate{}, false
	}
	pid := trimmed[:end]
	// App 的语言服务器如果哪里都找不到 token，就跳过，留给后面有效的服务器；
	// CLI 不需要 CSRF。IDE 版语言服务器的载荷没有周窗口，排除。
	if !isCLI && (!agAppMarker.MatchString(line) || agIDEMarker.MatchString(line)) {
		return agCandidate{}, false
	}
	csrf := agFlagValue(line, "--csrf_token")
	if csrf == "" && !isCLI {
		csrf, _, _ = agDaemonHub(pid)
	}
	if !isCLI && csrf == "" {
		return agCandidate{}, false
	}
	extPort := 0
	if v := agFlagValue(line, "--extension_server_port"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			extPort = n
		}
	}
	return agCandidate{pid: pid, cli: isCLI, csrf: csrf, extPort: extPort}, true
}

const agWindowsProcessScript = "$ErrorActionPreference = 'SilentlyContinue'; " +
	"[Console]::OutputEncoding = [System.Text.Encoding]::UTF8; " +
	"Get-CimInstance Win32_Process | Where-Object { $_.CommandLine -and ($_.CommandLine -like '*antigravity*' -or $_.CommandLine -like '*language_server*' -or $_.CommandLine -like '*agy*') } | ForEach-Object { \"$($_.ProcessId) $($_.CommandLine)\" }"

// agSystem32 固定用 System32 里的可执行文件：Windows 会先搜当前目录，
// 裸名会让调用者旁边放的文件顶替系统工具。
func agSystem32(exe string) string {
	root := strings.TrimSpace(os.Getenv("SystemRoot"))
	if !regexp.MustCompile(`^[a-zA-Z]:[\\/]`).MatchString(root) {
		root = `C:\Windows`
	}
	root = strings.TrimRight(root, `\/`)
	return filepath.Join(root, "System32", exe)
}

// agListProcesses 在每平台上输出每行一个进程：`<pid> <command line>`。
func agListProcesses(ctx context.Context) (string, error) {
	if isWindows() {
		cmd := exec.CommandContext(ctx, agSystem32(`WindowsPowerShell\v1.0\powershell.exe`),
			"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-Command", agWindowsProcessScript)
		out, err := cmd.Output()
		return string(out), err
	}
	out, err := exec.CommandContext(ctx, "ps", "-ax", "-o", "pid=,command=").Output()
	return string(out), err
}

// agListeningPorts 列出某个 pid 正在监听的 TCP 端口。
// Windows 没有 lsof，用 netstat -ano；POSIX 用 lsof。
func agListeningPorts(ctx context.Context, pid string) []int {
	seen := map[int]bool{}
	ports := []int{}
	add := func(n int) {
		if n > 0 && !seen[n] {
			seen[n] = true
			ports = append(ports, n)
		}
	}
	if isWindows() {
		out, err := exec.CommandContext(ctx, agSystem32("netstat.exe"), "-ano", "-p", "TCP").Output()
		if err != nil {
			return nil
		}
		for _, line := range strings.Split(string(out), "\n") {
			parts := strings.Fields(strings.TrimSpace(line))
			// 状态词是本地化的，不匹配；只按 pid 取端口，连不通只是白探一次。
			if len(parts) < 5 || !strings.EqualFold(parts[0], "TCP") || parts[len(parts)-1] != pid {
				continue
			}
			local := parts[1]
			if i := strings.LastIndex(local, ":"); i >= 0 {
				if n, err := strconv.Atoi(local[i+1:]); err == nil {
					add(n)
				}
			}
		}
		return ports
	}
	out, err := exec.CommandContext(ctx, "lsof", "-nP", "-iTCP", "-sTCP:LISTEN", "-a", "-p", pid).Output()
	if err != nil {
		return nil
	}
	for _, m := range regexp.MustCompile(`:(\d+)\s`).FindAllStringSubmatch(string(out), -1) {
		if n, err := strconv.Atoi(m[1]); err == nil {
			add(n)
		}
	}
	return ports
}

// agPost 向本机端口发 Connect-RPC JSON 请求。tls=true 时用 https。
func agPost(ctx context.Context, port int, tlsOn bool, path, csrf string) map[string]any {
	scheme := "http"
	if tlsOn {
		scheme = "https"
	}
	url := scheme + "://127.0.0.1:" + strconv.Itoa(port) + path
	req, err := http.NewRequestWithContext(ctx, "POST", url, strings.NewReader("{}"))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Connect-Protocol-Version", "1")
	if csrf != "" {
		req.Header.Set("X-Codeium-Csrf-Token", csrf)
	}
	client := agClient
	if !tlsOn {
		client = &http.Client{Timeout: agLocalTimout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil
	}
	var body map[string]any
	if json.NewDecoder(resp.Body).Decode(&body) != nil {
		return nil
	}
	return body
}

func agResetTime(v any) time.Time {
	if n, ok := num(v); ok && n > 0 {
		if n > 1e12 {
			return time.UnixMilli(int64(n))
		}
		return time.Unix(int64(n), 0)
	}
	if s, _ := v.(string); strings.TrimSpace(s) != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func agWindow(label string, remainingFraction any, resetTime any) *Window {
	remaining, ok := num(remainingFraction)
	if !ok {
		return nil
	}
	w := Window{Kind: KindForLabel(label), Label: label, Percent: fractionToPct(1 - remaining), ResetsAt: agResetTime(resetTime)}
	return &w
}

// agSummaryWindows 是首选载荷：两组具名的模型桶。
func agSummaryWindows(body map[string]any) []Window {
	var groups any
	if resp, ok := body["response"].(map[string]any); ok {
		if g, ok := resp["groups"].([]any); ok {
			groups = g
		}
	}
	if groups == nil {
		groups, _ = body["groups"].([]any)
	}
	list, _ := groups.([]any)
	windows := []Window{}
	for _, g := range list {
		group, _ := g.(map[string]any)
		groupName, _ := group["displayName"].(string)
		buckets, _ := group["buckets"].([]any)
		for _, b := range buckets {
			bucket, _ := b.(map[string]any)
			name, _ := bucket["displayName"].(string)
			if name == "" {
				name, _ = bucket["bucketId"].(string)
			}
			label := strings.Trim(strings.Join([]string{groupName, name}, " · "), " ·")
			if label == "" {
				continue
			}
			remaining := bucket["remainingFraction"]
			reset := bucket["resetTime"]
			if r, ok := bucket["remaining"].(map[string]any); ok {
				if remaining == nil {
					remaining = r["remainingFraction"]
				}
				if reset == nil {
					reset = r["resetTime"]
				}
			}
			if w := agWindow(label, remaining, reset); w != nil {
				windows = append(windows, *w)
			}
		}
	}
	return windows
}

// agStatusWindows 是旧版载荷：GetUserStatus 下扁平的按模型额度行。
func agStatusWindows(body map[string]any) []Window {
	status, _ := body["userStatus"].(map[string]any)
	cfg, _ := status["cascadeModelConfigData"].(map[string]any)
	configs, _ := cfg["clientModelConfigs"].([]any)
	windows := []Window{}
	for _, c := range configs {
		config, _ := c.(map[string]any)
		name, _ := config["label"].(string)
		if strings.TrimSpace(name) == "" {
			name, _ = config["modelName"].(string)
		}
		if name == "" {
			continue
		}
		quota, _ := config["quotaInfo"].(map[string]any)
		if w := agWindow(name, quota["remainingFraction"], quota["resetTime"]); w != nil {
			windows = append(windows, *w)
		}
	}
	return windows
}

func agPlanFromStatus(body map[string]any) string {
	status, _ := body["userStatus"].(map[string]any)
	tier, _ := status["userTier"].(map[string]any)
	for _, v := range []any{tier["name"], body["planName"], status["planName"], body["account_plan"]} {
		if s, _ := v.(string); strings.TrimSpace(s) != "" {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

// agProbePort 先 TLS 再明文各试一次。
func agProbePort(ctx context.Context, port int, csrf string) ([]Window, string, bool) {
	for _, tlsOn := range []bool{true, false} {
		var summaryWindows []Window
		if body := agPost(ctx, port, tlsOn, agSummaryPath, csrf); body != nil {
			summaryWindows = agSummaryWindows(body)
		}
		// summary 载荷没有 tier，所以无论如何都问一次 GetUserStatus。
		var statusBody map[string]any
		if body := agPost(ctx, port, tlsOn, agStatusPath, csrf); body != nil {
			statusBody = body
		}
		windows := summaryWindows
		if len(windows) == 0 && statusBody != nil {
			windows = agStatusWindows(statusBody)
		}
		if len(windows) > 0 {
			return windows, agPlanFromStatus(statusBody), true
		}
	}
	return nil, "", false
}

// agLikelyPresent 是一个便宜的预检，避免每次 quota 都在 Windows 上拉起 PowerShell。
func agLikelyPresent() bool {
	if !isWindows() {
		return true
	}
	for _, dir := range []string{
		filepath.Join(homeDir(), ".gemini", "antigravity"),
		filepath.Join(os.Getenv("APPDATA"), "Antigravity"),
	} {
		if dir != "" {
			if _, err := os.Stat(dir); err == nil {
				return true
			}
		}
	}
	return false
}

func readAntigravity(ctx context.Context) Provider {
	p := empty("antigravity", "Antigravity", ConnDisconnected)
	p.Notes = append(p.Notes, "打开 Antigravity App 或登录 agy CLI 后刷新")
	if !agLikelyPresent() {
		return p
	}
	stdout, err := agListProcesses(ctx)
	if err != nil && strings.TrimSpace(stdout) == "" {
		return p
	}
	seen := map[string]bool{}
	candidates := []agCandidate{}
	for _, line := range strings.Split(stdout, "\n") {
		c, ok := agClassifyProcess(line)
		if !ok || seen[c.pid] {
			continue
		}
		seen[c.pid] = true
		candidates = append(candidates, c)
	}
	// App 的服务器排在 CLI 前面：额度数据更全比能不能连上更重要。
	sort.SliceStable(candidates, func(i, j int) bool {
		ri, rj := 0, 0
		if candidates[i].cli {
			ri = 1
		}
		if candidates[j].cli {
			rj = 1
		}
		return ri < rj
	})
	if len(candidates) == 0 {
		return p
	}
	for _, c := range candidates {
		ports := agListeningPorts(ctx, c.pid)
		if c.extPort > 0 {
			found := false
			for _, port := range ports {
				if port == c.extPort {
					found = true
					break
				}
			}
			if !found {
				ports = append(ports, c.extPort)
			}
		}
		for _, port := range ports {
			windows, plan, ok := agProbePort(ctx, port, c.csrf)
			if !ok {
				continue
			}
			sort.SliceStable(windows, func(i, j int) bool { return windows[i].Percent > windows[j].Percent })
			out := connected("antigravity", "Antigravity", windows)
			out.PlanLabel = plan
			return out
		}
	}
	return p
}
