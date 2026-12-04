package cli

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/config"
	guardpkg "github.com/meter-dev/meter/internal/guard"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/optimize"
	"github.com/meter-dev/meter/internal/policy"
	"github.com/meter-dev/meter/internal/util"
)

const guardMarker = "meter guard check"

func cmdGuard(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: meter guard install|status|uninstall|check")
		return 2
	}
	switch args[0] {
	case "install":
		return guardInstall()
	case "uninstall":
		return guardUninstall()
	case "status":
		return guardStatus()
	case "check":
		return guardCheck()
	case "allow":
		return guardAllow(args[1:])
	case "checkpoint":
		return guardCheckpoint()
	case "statusline":
		return guardStatusline()
	default:
		fmt.Fprintln(os.Stderr, "用法: meter guard install|status|uninstall|check|allow|checkpoint|statusline")
		return 2
	}
}

// guardAllow 放行当前会话一段时间（默认 1 小时），硬上限仍按配置生效。
func guardAllow(args []string) int {
	fs := flag.NewFlagSet("guard allow", flag.ContinueOnError)
	dur := fs.Duration("for", time.Hour, "放行时长")
	session := fs.String("session", "", "会话 id（默认读环境变量 CLAUDE_SESSION_ID）")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	sid := *session
	if sid == "" {
		sid = os.Getenv("CLAUDE_SESSION_ID")
	}
	if sid == "" {
		sid = "default"
	}
	if err := guardpkg.Allow(sid, *dur, time.Now()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("已放行会话 %s，%s 内不再触发软上限提醒（硬上限仍生效）。\n", sid, dur.String())
	return 0
}

// guardCheckpoint 在会话结束（Stop hook）时给出「建议重开」提示。
func guardCheckpoint() int {
	cfg, _ := config.Load()
	var input struct {
		SessionID string `json:"session_id"`
	}
	data, _ := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	_ = json.Unmarshal(data, &input)
	sid := input.SessionID
	if sid == "" {
		sid = os.Getenv("CLAUDE_SESSION_ID")
	}
	_, events, err := LoadDataset()
	if err != nil {
		return 0
	}
	if msg := guardpkg.Checkpoint(cfg, events, sid, time.Now()); msg != "" {
		fmt.Fprintf(os.Stderr, "[meter] %s\n", msg)
	}
	return 0
}

// guardStatusline 输出一行状态栏文本，供 statusLine hook 使用。
func guardStatusline() int {
	var input struct {
		SessionID string `json:"session_id"`
	}
	data, _ := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	_ = json.Unmarshal(data, &input)
	_, events, err := LoadDataset()
	if err != nil {
		fmt.Println("meter —")
		return 0
	}
	fmt.Println(guardpkg.Statusline(events, input.SessionID, time.Now()))
	return 0
}

func claudeSettingsPath() string {
	return filepath.Join(home(), ".claude", "settings.json")
}

func loadSettings() map[string]any {
	data, err := os.ReadFile(claudeSettingsPath())
	if err != nil {
		return map[string]any{}
	}
	s := map[string]any{}
	if json.Unmarshal(data, &s) != nil {
		return map[string]any{}
	}
	return s
}

func guardInstall() int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	s := loadSettings()
	hooks, _ := s["hooks"].(map[string]any)
	if hooks == nil {
		hooks = map[string]any{}
		s["hooks"] = hooks
	}
	pre, _ := hooks["PreToolUse"].([]any)
	for _, e := range pre {
		if strings.Contains(mustJSON(e), guardMarker) {
			fmt.Println("Guard 已安装，无需重复安装。")
			return 0
		}
	}
	entry := map[string]any{
		"matcher": "Bash|Write|Edit|MultiEdit|NotebookEdit",
		"hooks": []any{map[string]any{
			"type":    "command",
			"command": guardMarker,
		}},
	}
	hooks["PreToolUse"] = append(pre, entry)

	if err := os.MkdirAll(filepath.Dir(claudeSettingsPath()), 0o755); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 4
	}
	// 备份一次，避免覆盖用户已有配置后无法恢复。
	src := claudeSettingsPath()
	if data, err := os.ReadFile(src); err == nil {
		_ = os.WriteFile(src+".meter.bak", data, 0o600)
	}
	if err := writeSettings(s); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("已安装 Guard → %s\n", src)
	fmt.Printf("  警告阈值 %s · 阻断阈值 %s（meter config set guardWarn / guardStop 可改）\n",
		util.Money(cfg.GuardWarn), util.Money(cfg.GuardStop))
	return 0
}

func guardUninstall() int {
	s := loadSettings()
	hooks, _ := s["hooks"].(map[string]any)
	if hooks == nil {
		fmt.Println("没有找到 hooks 配置。")
		return 0
	}
	pre, _ := hooks["PreToolUse"].([]any)
	kept := []any{}
	removed := 0
	for _, e := range pre {
		if strings.Contains(mustJSON(e), guardMarker) {
			removed++
			continue
		}
		kept = append(kept, e)
	}
	hooks["PreToolUse"] = kept
	if err := writeSettings(s); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("已移除 Guard 的 %d 条 hook。\n", removed)
	return 0
}

func guardStatus() int {
	s := loadSettings()
	ok := strings.Contains(mustJSON(s), guardMarker)
	if ok {
		fmt.Println("Guard 已安装")
	} else {
		fmt.Println("Guard 未安装 · 运行 meter guard install")
	}
	return 0
}

func guardCheck() int {
	cfg, _ := config.Load()
	var input struct {
		SessionID string         `json:"session_id"`
		ToolName  string         `json:"tool_name"`
		ToolInput map[string]any `json:"tool_input"`
	}
	data, _ := io.ReadAll(io.LimitReader(os.Stdin, 1<<20))
	_ = json.Unmarshal(data, &input)

	rules := policy.Load(config.Dir())
	dec := policy.Evaluate(rules, input.ToolName, input.ToolInput, cfg)
	if dec.Block {
		recordBlockReceipt("policy", dec.Reason, "")
		printHook(map[string]any{"decision": "block", "reason": "Meter Policy：" + dec.Reason})
		return 1
	}
	if dec.Warn {
		fmt.Fprintf(os.Stderr, "[meter policy] %s\n", dec.Reason)
	}

	_, events, err := LoadDataset()
	if err != nil {
		printHook(map[string]any{"decision": "approve"})
		return 0
	}

	// 会话级护栏：软上限提醒、硬上限阻断、循环/重试检测、状态栏。
	// 放在策略之后、全局日预算之前——会话级问题优先于团队级。
	sid := input.SessionID
	if sid == "" {
		sid = os.Getenv("CLAUDE_SESSION_ID")
	}
	sd, _ := guardpkg.Check(cfg, events, sid, input.ToolName, input.ToolInput, time.Now())
	if sd.Block {
		printHook(map[string]any{"decision": "block", "reason": sd.Reason})
		return 1
	}
	if sd.Warn != "" {
		fmt.Fprintf(os.Stderr, "[meter guard] %s\n", sd.Warn)
	}
	if sd.Statusline != "" {
		fmt.Fprintf(os.Stderr, "[meter] %s\n", sd.Statusline)
	}

	now := time.Now()
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	today := 0.0
	for _, e := range events {
		if !e.Time.Before(dayStart) {
			today += e.CostUSD
		}
	}
	// 团队预算（guard pack）：服务端算好的 spent + 本地未同步增量。
	// 没拉过 / 已过期的 guard pack 返回 nil，回落本地预算，不影响本地使用。
	gp := loadGuardPack()
	if reason, warn, budgetID := checkTeamLimits(gp, cfg, events, now); reason != "" {
		recordBlockReceipt("budget", reason, budgetID)
		printHook(map[string]any{"decision": "block", "reason": reason})
		return 1
	} else if warn != "" {
		fmt.Fprintf(os.Stderr, "[meter] %s\n", warn)
	}
	if cfg.GuardStop > 0 && today >= cfg.GuardStop {
		recordBlockReceipt("budget", fmt.Sprintf("本地日预算 %s 已到阻断线", util.Money(cfg.GuardStop)), "")
		printHook(map[string]any{
			"decision": "block",
			"reason":   fmt.Sprintf("Meter Guard：今日已花 %s，达到阻断线 %s。继续请先调整预算或等待明日。", util.Money(today), util.Money(cfg.GuardStop)),
		})
		return 1
	}
	// 项目级硬上限：从命令里的路径推断不了可靠项目，这里只检查全局预算。
	if st, over := analytics.CheckBudget(cfg, events, "", now); over && st.Budget.Block {
		recordBlockReceipt("budget", st.Budget.Name, st.Budget.Scope+":"+st.Budget.Target)
		printHook(map[string]any{
			"decision": "block",
			"reason":   fmt.Sprintf("Meter Guard：%s 已超预算（%s / %s）。", st.Budget.Name, util.Money(st.Spent), util.Money(st.Budget.Limit)),
		})
		return 1
	}
	if cfg.GuardWarn > 0 && today >= cfg.GuardWarn {
		fmt.Fprintf(os.Stderr, "[meter] 今日已花 %s，超过提醒线 %s。\n", util.Money(today), util.Money(cfg.GuardWarn))
	}
	printHook(map[string]any{"decision": "approve"})
	return 0
}

func printHook(v any) {
	b, _ := json.Marshal(v)
	fmt.Println(string(b))
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func writeSettings(s map[string]any) error {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	tmp := claudeSettingsPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, claudeSettingsPath())
}

// ---------------- MCP ----------------

func cmdMCP(args []string) int {
	sc := bufio.NewScanner(os.Stdin)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	enc := json.NewEncoder(os.Stdout)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &req); err != nil {
			continue
		}
		if len(req.ID) == 0 {
			continue // notification
		}
		var result any
		switch req.Method {
		case "initialize":
			result = map[string]any{
				"protocolVersion": "2025-06-18",
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo":      map[string]any{"name": "meter", "version": Version},
			}
		case "tools/list":
			result = map[string]any{"tools": []any{
				map[string]any{
					"name": "get_usage", "description": "按模型、项目、工具返回 AI 用量与成本",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
						"period": map[string]any{"type": "string", "description": "today|week|month|30d|life"},
					}},
				},
				map[string]any{
					"name": "get_savings", "description": "返回可执行的优化建议与预计节省",
					"inputSchema": map[string]any{"type": "object", "properties": map[string]any{
						"period": map[string]any{"type": "string"},
					}},
				},
			}}
		case "tools/call":
			var p struct {
				Name      string `json:"name"`
				Arguments struct {
					Period string `json:"period"`
				} `json:"arguments"`
			}
			_ = json.Unmarshal(req.Params, &p)
			text := mcpCall(p.Name, p.Arguments.Period)
			result = map[string]any{"content": []any{map[string]any{"type": "text", "text": text}}}
		case "ping":
			result = map[string]any{}
		default:
			_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "error": map[string]any{"code": -32601, "message": "method not found"}})
			continue
		}
		_ = enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
	}
	return 0
}

func mcpCall(name, period string) string {
	if period == "" {
		period = "month"
	}
	_, events, err := LoadDataset()
	if err != nil {
		return "读取本地数据失败: " + err.Error()
	}
	from, to, label := analytics.RangeFor(period, time.Now())
	ev := FilterEvents(events, from, to)
	if name == "get_savings" {
		// 与 meter optimize 用同一套检测器与健康分，避免两个入口给出不同的建议。
		setup := optimize.ScanSetup(home())
		seen := map[string]bool{}
		for _, e := range ev {
			if e.CWD == "" || seen[e.CWD] {
				continue
			}
			seen[e.CWD] = true
			if info, err := os.Stat(e.CWD); err == nil && info.IsDir() {
				setup.Merge(optimize.ScanProjectSetup(home(), e.CWD))
			}
		}
		rep := optimize.Build(ev, setup, optimize.LoadSkillUsage(home()), period, to.Sub(from), time.Now())
		out := map[string]any{
			"period":   label,
			"health":   rep.Health,
			"summary":  rep.Summarize(),
			"scanned":  rep.Scanned,
			"findings": rep.Findings,
		}
		b, _ := json.MarshalIndent(out, "", "  ")
		return string(b)
	}
	sum := analytics.Summarize(ev)
	out := map[string]any{
		"period":   label,
		"summary":  sum,
		"models":   model.GroupBy(ev, func(e model.Event) string { return e.Model }),
		"projects": model.GroupBy(ev, func(e model.Event) string { return e.Project }),
		"tools":    model.GroupBy(ev, func(e model.Event) string { return e.Tool }),
	}
	b, _ := json.MarshalIndent(out, "", "  ")
	return string(b)
}

// ---------------- Web ----------------

func webMux() *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/data", handleWebData)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "ok") })
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, webHTML)
	})
	return mux
}

func cmdWeb(args []string) int {
	fs := flag.NewFlagSet("web", flag.ContinueOnError)
	port := fs.Int("port", 8787, "端口")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	fmt.Printf("Meter Web · http://%s\n", addr)
	if err := http.ListenAndServe(addr, webMux()); err != nil {
		if !strings.Contains(err.Error(), "address already in use") {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Fprintf(os.Stderr, "端口 %d 已被占用，换一个：meter web --port 8788\n", *port)
		return 1
	}
	return 0
}

// cmdApp 启动本地控制台，并用 Edge/Chrome 的应用窗口打开，形成桌面端外壳。
func cmdApp(args []string) int {
	fs := flag.NewFlagSet("app", flag.ContinueOnError)
	port := fs.Int("port", 8787, "端口")
	noOpen := fs.Bool("no-open", false, "不自动打开窗口")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	addr := fmt.Sprintf("127.0.0.1:%d", *port)
	if portFree(addr) {
		go func() {
			if err := http.ListenAndServe(addr, webMux()); err != nil {
				fmt.Fprintln(os.Stderr, "web 启动失败:", err)
			}
		}()
		time.Sleep(350 * time.Millisecond)
	}
	u := "http://" + addr
	if !*noOpen {
		openAppWindow(u)
	}
	fmt.Printf("Meter 桌面窗口 · %s\nCtrl+C 退出\n", u)
	select {}
}

func portFree(addr string) bool {
	c, err := net.DialTimeout("tcp", addr, 300*time.Millisecond)
	if err != nil {
		return true
	}
	c.Close()
	return false
}

func openAppWindow(u string) {
	if runtime.GOOS == "windows" {
		candidates := []string{
			filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
			filepath.Join(os.Getenv("ProgramFiles"), "Google", "Chrome", "Application", "chrome.exe"),
			filepath.Join(os.Getenv("LOCALAPPDATA"), "Google", "Chrome", "Application", "chrome.exe"),
		}
		for _, p := range candidates {
			if !strings.Contains(p, string(os.PathSeparator)) {
				continue
			}
			if _, err := os.Stat(p); err == nil {
				if exec.Command(p, "--app="+u, "--window-size=1280,860").Start() == nil {
					return
				}
			}
		}
		_ = exec.Command("cmd", "/c", "start", "", u).Start()
		return
	}
	if runtime.GOOS == "darwin" {
		_ = exec.Command("open", u).Start()
		return
	}
	if p, err := exec.LookPath("google-chrome"); err == nil {
		_ = exec.Command(p, "--app="+u).Start()
		return
	}
	_ = exec.Command("xdg-open", u).Start()
}

func handleWebData(w http.ResponseWriter, r *http.Request) {
	_, events, err := LoadDataset()
	if err != nil {
		http.Error(w, err.Error(), 500)
		return
	}
	now := time.Now()
	from, to, label := analytics.RangeFor("month", now)
	ev := FilterEvents(events, from, to)
	sessions := model.Aggregate(ev)
	data := map[string]any{
		"label":    label,
		"summary":  analytics.Summarize(ev),
		"daily":    analytics.ByDay(ev, from, to),
		"projects": model.GroupBy(ev, func(e model.Event) string { return e.Project }),
		"models":   model.GroupBy(ev, func(e model.Event) string { return e.Model }),
		"tools":    model.GroupBy(ev, func(e model.Event) string { return e.Tool }),
		"sessions": sessions,
		"forcast":  analytics.ForecastMonth(events, now),
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(data)
}

const webHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Meter · AI 成本</title>
<style>
:root{--ink:#111;--muted:#71717a;--line:#e6e6e6;--accent:#e8590c}
*{box-sizing:border-box;margin:0;padding:0}
body{font:13px/1.45 -apple-system,BlinkMacSystemFont,"Segoe UI","PingFang SC",sans-serif;color:var(--ink);background:#fff}
header{height:48px;display:flex;align-items:center;gap:12px;padding:0 24px;border-bottom:1px solid var(--line);position:sticky;top:0;background:rgba(255,255,255,.9);backdrop-filter:blur(12px)}
header b{font-size:13.5px}header span{font-size:11px;color:var(--muted);border:1px solid var(--line);border-radius:4px;padding:2px 6px}
main{max-width:1100px;margin:0 auto;padding:24px}
.kpis{display:grid;grid-template-columns:repeat(4,1fr);border:1px solid var(--line);border-radius:6px;overflow:hidden;margin-bottom:16px}
.kpi{padding:14px 16px;border-right:1px solid var(--line)}.kpi:last-child{border-right:0}
.kpi .k{font-size:10.5px;color:var(--muted)}.kpi .v{font-size:24px;font-weight:500;letter-spacing:-.03em;margin-top:6px}
.grid{display:grid;grid-template-columns:2fr 1fr;gap:16px}
.card{border:1px solid var(--line);border-radius:6px;overflow:hidden}
.card h3{font-size:12px;padding:11px 14px;border-bottom:1px solid var(--line)}
table{width:100%;border-collapse:collapse;font-size:12px}
th{font-size:9.5px;text-transform:uppercase;letter-spacing:.08em;color:#a1a1aa;font-weight:500;text-align:left;padding:8px 12px;background:#fafafa;border-bottom:1px solid var(--line)}
td{padding:0 12px;height:34px;border-bottom:1px solid #f0f0f0}td.r{text-align:right}
.bar{height:4px;background:#f0f0f0;border-radius:2px;overflow:hidden}.bar i{display:block;height:100%;background:var(--accent)}
.spark{display:flex;align-items:flex-end;gap:3px;height:90px;padding:14px}
.spark i{flex:1;background:#ffd0b5;border-radius:1px}
@media(max-width:760px){.kpis{grid-template-columns:1fr 1fr}.grid{grid-template-columns:1fr}}
</style></head><body>
<header><b>Meter</b><span>local</span><span id="label">本月</span></header>
<main>
<div class="kpis">
<div class="kpi"><div class="k">已支出</div><div class="v" id="cost">—</div></div>
<div class="kpi"><div class="k">调用</div><div class="v" id="calls">—</div></div>
<div class="kpi"><div class="k">会话</div><div class="v" id="sessions">—</div></div>
<div class="kpi"><div class="k">缓存命中</div><div class="v" id="cache">—</div></div>
</div>
<div class="grid">
<div class="card"><h3>每日支出</h3><div class="spark" id="spark"></div></div>
<div class="card"><h3>项目</h3><table id="projects"><tbody></tbody></table></div>
</div>
<div style="height:16px"></div>
<div class="card"><h3>模型</h3><table id="models"><tbody></tbody></table></div>
</main>
<script>
const money=v=>'$'+Number(v||0).toFixed(2);
const pct=v=>Number(v||0).toFixed(1)+'%';
fetch('/api/data').then(r=>r.json()).then(d=>{
  document.getElementById('label').textContent=d.label||'本月';
  document.getElementById('cost').textContent=money(d.summary.costUsd??d.summary.Cost);
  document.getElementById('calls').textContent=(d.summary.calls??d.summary.Calls)||0;
  document.getElementById('sessions').textContent=(d.summary.sessions??d.summary.Sessions)||0;
  document.getElementById('cache').textContent=pct(d.summary.cacheHit??d.summary.CacheHit);
  const days=(d.daily||[]).slice(-24);const max=Math.max(...days.map(x=>x.costUsd??x.Cost),1);
  document.getElementById('spark').innerHTML=days.map(x=>'<i style="height:'+Math.max(2,(x.costUsd??x.Cost)/max*100)+'%"></i>').join('');
  const pr=(d.projects||[]).slice(0,6);const pt=pr.reduce((s,x)=>s+(x.costUsd??x.Cost),0)||1;
  document.querySelector('#projects tbody').innerHTML=pr.map(x=>'<tr><td>'+x.name+'</td><td class="r">'+money(x.costUsd??x.Cost)+'</td><td style="width:70px"><div class="bar"><i style="width:'+((x.costUsd??x.Cost)/pt*100)+'%"></i></div></td></tr>').join('');
  const mr=(d.models||[]).slice(0,6);const mt=mr.reduce((s,x)=>s+(x.costUsd??x.Cost),0)||1;
  document.querySelector('#models tbody').innerHTML=mr.map(x=>'<tr><td>'+x.name+'</td><td class="r">'+money(x.costUsd??x.Cost)+'</td><td class="r">'+pct((x.costUsd??x.Cost)/mt*100)+'</td><td style="width:120px"><div class="bar"><i style="width:'+((x.costUsd??x.Cost)/mt*100)+'%"></i></div></td></tr>').join('');
}).catch(e=>{document.querySelector('main').innerHTML='<p style="color:#c92a2a">读取失败：'+e+'</p>'});
</script></body></html>`
