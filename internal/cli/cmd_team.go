package cli

import (
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/policy"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/store"
	"github.com/meter-dev/meter/internal/util"
)

type ingestPayload struct {
	DeviceID   string        `json:"deviceId"`
	DeviceName string        `json:"deviceName"`
	Team       string        `json:"team"`
	SentAt     time.Time     `json:"sentAt"`
	Events     []model.Event `json:"events"`
}

func cmdLink(args []string) int {
	fs := flag.NewFlagSet("link", flag.ContinueOnError)
	server := fs.String("server", "", "服务端地址，例如 http://localhost:8788")
	token := fs.String("token", "", "工作区 Token（管理员/财务用）")
	code := fs.String("code", "", "入队码（成员用：meter link --code ABCD-1234）")
	team := fs.String("team", "", "团队名")
	user := fs.String("user", "", "你的名字")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// 成员路径：入队码换设备 token。服务端把设备绑到成员、历史事件按
	// 事件时间归到人，不需要管理员手动登记。
	if *code != "" {
		if *server == "" {
			fmt.Fprintln(os.Stderr, "用法: meter link --server http://host:8788 --code ABCD-1234")
			return 2
		}
		var resp struct {
			Token    string `json:"token"`
			TeamID   string `json:"teamId"`
			TeamName string `json:"teamName"`
			MemberID string `json:"memberId"`
			Member   string `json:"memberName"`
			Expires  string `json:"expiresInDays"`
		}
		payload := map[string]any{
			"code": *code, "deviceId": cfg.DeviceID, "deviceName": cfg.DeviceName,
			"version": Version,
		}
		if err := postJSON(strings.TrimRight(*server, "/")+"/api/v1/enroll", "", payload, &resp); err != nil {
			fmt.Fprintln(os.Stderr, "入队失败:", err)
			return 1
		}
		cfg.ServerURL = strings.TrimRight(*server, "/")
		cfg.Token = resp.Token
		cfg.Team = resp.TeamName
		cfg.TeamID = resp.TeamID
		if *user != "" {
			cfg.User = *user
		}
		if err := cfg.Save(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Printf("已入队 %s\n", cfg.ServerURL)
		fmt.Printf("  团队  %s\n  成员  %s\n  设备  %s (%s)\n", resp.TeamName, resp.Member, cfg.DeviceName, cfg.DeviceID)
		fmt.Println("token 已保存（设备绑定，90 天滑动续期）。下一步: meter sync --once")
		return 0
	}
	if *server == "" || *token == "" {
		fmt.Fprintln(os.Stderr, "用法: meter link --server http://host:8788 --token mtr_xxx（管理员）或 --code（成员）")
		return 2
	}
	cfg.ServerURL = strings.TrimRight(*server, "/")
	cfg.Token = *token
	if *team != "" {
		cfg.Team = *team
	}
	if *user != "" {
		cfg.User = *user
	}
	if err := cfg.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// token 路径补团队 id（策略校验要用）。
	var who struct {
		TeamID string `json:"teamId"`
		Team   struct {
			Name string `json:"name"`
		} `json:"team"`
	}
	if err := getJSON(cfg.ServerURL+"/api/v1/whoami", cfg.Token, &who); err == nil {
		if who.TeamID != "" {
			cfg.TeamID = who.TeamID
		}
		if who.Team.Name != "" {
			cfg.Team = who.Team.Name
		}
	}
	if err := cfg.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("已绑定 %s\n", cfg.ServerURL)
	fmt.Printf("  团队  %s\n", ifEmpty(cfg.Team, "未命名"))
	fmt.Printf("  设备  %s (%s)\n", cfg.DeviceName, cfg.DeviceID)
	fmt.Println("下一步: meter sync --once")
	return 0
}

func cmdUnlink(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	cfg.ServerURL = ""
	cfg.Token = ""
	if err := cfg.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println("已断开团队，回到本地模式。历史事件仍在本地。")
	return 0
}

func cmdSync(args []string) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	once := fs.Bool("once", false, "只同步一次")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if !cfg.Linked() {
		fmt.Fprintln(os.Stderr, "尚未绑定团队。先运行 meter link --server ... --token ...")
		return 2
	}
	doSync := func() int {
		st := store.New(config.Dir())
		events, err := st.All()
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		// 网关聚合行默认不上报：服务端团队合计会和本地工具重复计费。
		events = applyGatewayMode(cfg, events)
		// 增量：只发上次同步之后的事件。回看 15 分钟的重叠窗口防边界丢数据，
		// 服务端按事件主键去重，重叠是安全的。
		if !cfg.LastSync.IsZero() {
			cut := cfg.LastSync.Add(-15 * time.Minute)
			kept := events[:0]
			for _, e := range events {
				if e.Time.After(cut) {
					kept = append(kept, e)
				}
			}
			events = kept
		}
		if len(events) == 0 {
			cfg.LastSync = time.Now()
			_ = cfg.Save()
			uploadFindings(cfg)
			flushReceipts(cfg)
			fmt.Println("本地没有新事件。")
			return 0
		}
		sent := 0
		accepted := 0
		duplicates := 0
		rejected := 0
		var drift float64
		var policyVersion int
		for i := 0; i < len(events); i += 500 {
			end := i + 500
			if end > len(events) {
				end = len(events)
			}
			payload := ingestPayload{
				DeviceID: cfg.DeviceID, DeviceName: cfg.DeviceName,
				Team: cfg.Team, SentAt: time.Now(), Events: events[i:end],
			}
			var resp struct {
				Accepted      int     `json:"accepted"`
				Duplicates    int     `json:"duplicates"`
				Rejected      int     `json:"rejected"`
				RejectedWhy   string  `json:"rejectedWhy"`
				DriftUSD      float64 `json:"driftUsd"`
				PolicyVersion int     `json:"policyVersion"`
			}
			if err := postJSON(cfg.ServerURL+"/api/v1/ingest", cfg.Token, payload, &resp); err != nil {
				fmt.Fprintln(os.Stderr, "上报失败:", err)
				return 3
			}
			sent += end - i
			accepted += resp.Accepted
			duplicates += resp.Duplicates
			rejected += resp.Rejected
			if resp.RejectedWhy != "" {
				fmt.Fprintln(os.Stderr, "  拒收原因:", resp.RejectedWhy)
			}
			drift += resp.DriftUSD
			if resp.PolicyVersion > 0 {
				policyVersion = resp.PolicyVersion
			}
		}
		_ = policyVersion
		cfg.LastSync = time.Now()
		_ = cfg.Save()
		fmt.Printf("已上报 %d 条，服务端新增 %d 条（重复 %d · 拒收 %d · 计价差异 $%.2f）→ %s\n",
			sent, accepted, duplicates, rejected, drift, cfg.ServerURL)
		if rejected > 0 {
			fmt.Println("  拒收的事件里可能有明文密钥或非法数值，已按安全策略丢弃。")
		}
		// 上报阻断回执 + 优化摘要 + 刷新 guard pack（团队预算的本地执行依赖它）。
		uploadFindings(cfg)
		flushReceipts(cfg)
		if err := pullGuardPack(cfg); err == nil {
			if gp := loadGuardPack(); gp != nil && (gp.SessionCaps.HardCapUSD > 0 || len(gp.Limits) > 0) {
				fmt.Printf("  guard pack v%d：团队限制 %d 条已生效（meter team pull 也可手动刷新）\n",
					gp.PolicyVersion, len(gp.Limits))
			}
		}
		return 0
	}
	code := doSync()
	if *once || code != 0 {
		return code
	}
	interval := cfg.SyncIntervalMinutes
	if interval <= 0 {
		interval = 5
	}
	fmt.Printf("进入常驻同步，每 %d 分钟一次（Ctrl+C 退出）\n", interval)
	for {
		time.Sleep(time.Duration(interval) * time.Minute)
		_, _, _ = ScanAll(false)
		doSync()
	}
}

func cmdStatus(args []string) int {
	fs := flag.NewFlagSet("status", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "输出 JSON")
	format := fs.String("format", "", "json 或留空")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	st := store.New(config.Dir())
	events, _ := st.All()
	// status 也遵守 gateway-totals：默认 exclude 时网关聚合行不计入今日/本月。
	events = applyGatewayMode(cfg, events)
	now := time.Now()
	todayFrom, _, _ := analytics.RangeFor("today", now)
	monthFrom, _, _ := analytics.RangeFor("month", now)
	ts := analytics.Summarize(FilterEvents(events, todayFrom, now))
	ms := analytics.Summarize(FilterEvents(events, monthFrom, now))
	if *jsonOut || strings.EqualFold(*format, "json") {
		from := time.Now().AddDate(0, 0, -1)
		recent := 0
		for _, e := range events {
			if e.Time.After(from) {
				recent++
			}
		}
		budget := 0.0
		if b := cfg.BudgetFor(""); b != nil {
			budget = b.Limit
		}
		printJSON(map[string]any{
			"today": ts, "month": ms, "budget": budget,
			"device": cfg.DeviceName, "deviceId": cfg.DeviceID,
			"team": cfg.Team, "linked": cfg.Linked(), "server": cfg.ServerURL,
			"events": len(events), "recent24h": recent,
			"configDir": config.Dir(), "lastSync": cfg.LastSync,
			"guard": ifEmpty(guardStatusText(), ""),
		})
		return 0
	}
	fmt.Printf("今日  %s   %d calls   %s tokens\n", util.Money(ts.Cost), ts.Calls, util.Tokens(ts.Input+ts.Output+ts.CacheRead))
	fmt.Printf("本月  %s", util.Money(ms.Cost))
	if b := cfg.BudgetFor(""); b != nil && b.Limit > 0 {
		fmt.Printf(" / %s (%.0f%%)", util.Money(b.Limit), ms.Cost/b.Limit*100)
	}
	fmt.Println()
	fmt.Println()

	from := time.Now().AddDate(0, 0, -1)
	recent := 0
	for _, e := range events {
		if e.Time.After(from) {
			recent++
		}
	}
	fmt.Printf("设备      %s (%s)\n", cfg.DeviceName, cfg.DeviceID)
	fmt.Printf("团队      %s\n", ifEmpty(cfg.Team, "未绑定"))
	fmt.Printf("本机事件  %d 条（24h 内 %d）\n", len(events), recent)
	fmt.Printf("数据目录  %s\n", config.Dir())
	if cfg.Linked() {
		fmt.Printf("服务端    %s\n", cfg.ServerURL)
		fmt.Printf("Token     %s\n", maskToken(cfg.Token))
		fmt.Printf("最后同步  %s\n", ifEmpty(timeOrEmpty(cfg.LastSync), "从未"))
	} else {
		fmt.Println("模式      本地（未接入团队）")
	}
	fmt.Printf("Guard     %s\n", ifEmpty(guardStatusText(), "未安装"))
	return 0
}

func cmdWhoami(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	printJSON(map[string]any{
		"deviceId": cfg.DeviceID, "deviceName": cfg.DeviceName,
		"user": cfg.User, "team": cfg.Team,
		"server": cfg.ServerURL, "linked": cfg.Linked(),
	})
	return 0
}

func cmdDevices(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if !cfg.Linked() {
		fmt.Fprintln(os.Stderr, "未绑定团队")
		return 2
	}
	var resp struct {
		Devices []struct {
			ID       string    `json:"id"`
			Name     string    `json:"name"`
			Team     string    `json:"team"`
			LastSeen time.Time `json:"lastSeen"`
			Events   int       `json:"events"`
			Version  string    `json:"version"`
		} `json:"devices"`
	}
	if err := getJSON(cfg.ServerURL+"/api/v1/devices", cfg.Token, &resp); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	rows := [][]string{}
	for _, d := range resp.Devices {
		mark := "○"
		if d.ID == cfg.DeviceID {
			mark = "●"
		}
		rows = append(rows, []string{mark, d.Name, d.Team, fmt.Sprint(d.Events), d.Version, timeAgo(d.LastSeen)})
	}
	render.Table(os.Stdout, []render.Column{{Name: ""}, {Name: "设备"}, {Name: "团队"}, {Name: "事件", Align: 1}, {Name: "版本"}, {Name: "最后在线"}}, rows)
	return 0
}

func cmdBudget(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) == 0 || args[0] == "list" {
		_, events, _ := LoadDataset()
		stats := analytics.Budgets(cfg, events, time.Now())
		rows := [][]string{}
		for _, s := range stats {
			state := "正常"
			if s.Over {
				state = "超支"
			} else if s.Warn {
				state = "预警"
			}
			rows = append(rows, []string{
				s.Budget.Name, s.Budget.Scope, s.Budget.Target, s.Budget.Period,
				util.Money(s.Budget.Limit), util.Money(s.Spent),
				fmt.Sprintf("%.0f%% %s", s.Percent, render.Bar(s.Percent, 12)), state,
			})
		}
		render.Table(os.Stdout, []render.Column{{Name: "名称"}, {Name: "范围"}, {Name: "对象"}, {Name: "周期"}, {Name: "预算", Align: 1}, {Name: "已用", Align: 1}, {Name: "进度"}, {Name: "状态"}}, rows)
		return 0
	}
	switch args[0] {
	case "add":
		fs := flag.NewFlagSet("budget add", flag.ContinueOnError)
		project := fs.String("project", "", "项目名")
		name := fs.String("name", "", "预算名")
		limit := fs.Float64("limit", 0, "金额")
		warn := fs.Float64("warn", 80, "预警阈值 %")
		day := fs.Bool("day", false, "按日（默认按月）")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *limit <= 0 {
			fmt.Fprintln(os.Stderr, "需要 --limit")
			return 2
		}
		b := config.Budget{Name: *name, Period: "month", Limit: *limit, Warn: *warn, Block: true}
		if b.Name == "" {
			b.Name = ifEmpty(*project, "全团队")
		}
		if *project != "" {
			b.Scope = "project"
			b.Target = *project
		} else {
			b.Scope = "global"
		}
		if *day {
			b.Period = "day"
		}
		cfg.Budgets = append(cfg.Budgets, b)
		if err := cfg.Save(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Printf("已创建预算 %s · %s / %s\n", b.Name, util.Money(b.Limit), b.Period)
		return 0
	case "check":
		fs := flag.NewFlagSet("budget check", flag.ContinueOnError)
		project := fs.String("project", "", "项目名")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		_, events, _ := LoadDataset()
		st, over := analytics.CheckBudget(cfg, events, *project, time.Now())
		if st.Budget.Name == "" {
			fmt.Println("没有匹配的预算，视为通过")
			return 0
		}
		fmt.Printf("%s: %s / %s (%.0f%%)\n", st.Budget.Name, util.Money(st.Spent), util.Money(st.Budget.Limit), st.Percent)
		if over {
			fmt.Println("结果：超预算")
			return 1
		}
		if st.Warn {
			fmt.Println("结果：接近预算")
		} else {
			fmt.Println("结果：正常")
		}
		return 0
	default:
		fmt.Fprintln(os.Stderr, "用法: meter budget list|add|check")
		return 2
	}
}

type policyDoc struct {
	Version   int             `json:"version"`
	UpdatedAt time.Time       `json:"updatedAt"`
	Rules     json.RawMessage `json:"rules"`
}

type policyEnvelope struct {
	Payload   json.RawMessage `json:"payload"`
	Signature string          `json:"signature"`
	PublicKey string          `json:"publicKey"`
}

func policyPath() string    { return filepath.Join(config.Dir(), "policies.json") }
func policyKeyPath() string { return filepath.Join(config.Dir(), "policy_key.txt") }

func cmdPolicy(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) == 0 || args[0] == "list" {
		data, err := os.ReadFile(policyPath())
		if err != nil {
			fmt.Println("尚未拉取策略。运行 meter policy pull")
			return 0
		}
		var doc policyDoc
		_ = json.Unmarshal(data, &doc)
		var pretty any
		_ = json.Unmarshal(doc.PayloadRules(), &pretty)
		printJSON(map[string]any{"version": doc.Version, "updatedAt": doc.UpdatedAt, "rules": pretty})
		return 0
	}
	switch args[0] {
	case "audit":
		return policyAudit()
	case "check":
		return policyCheck(args[1:])
	case "pull":
	default:
		fmt.Fprintln(os.Stderr, "用法: meter policy pull|list|audit|check")
		return 2
	}
	if !cfg.Linked() {
		fmt.Fprintln(os.Stderr, "未绑定团队")
		return 2
	}
	var env policyEnvelope
	if err := getJSON(cfg.ServerURL+"/api/v1/policies", cfg.Token, &env); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 3
	}
	// 1) 签名。
	pub, err := base64.StdEncoding.DecodeString(env.PublicKey)
	if err != nil || len(pub) != ed25519.PublicKeySize {
		fmt.Fprintln(os.Stderr, "策略公钥无效")
		return 3
	}
	sig, err := base64.StdEncoding.DecodeString(env.Signature)
	if err != nil {
		fmt.Fprintln(os.Stderr, "策略签名无效")
		return 3
	}
	if !ed25519.Verify(ed25519.PublicKey(pub), env.Payload, sig) {
		fmt.Fprintln(os.Stderr, "策略验签失败，拒绝写入")
		return 1
	}
	// TOFU：首次信任，之后公钥必须一致。
	if old, err := os.ReadFile(policyKeyPath()); err == nil {
		if strings.TrimSpace(string(old)) != env.PublicKey {
			fmt.Fprintln(os.Stderr, "策略公钥已变化，可能是服务端轮换或中间人。拒绝写入。")
			return 1
		}
	}
	// 2) 团队匹配 3) 版本不回退 4) 未过期。签名之外的三件事：
	//    喂别的团队的策略、回滚攻击（旧版本重放）、过期策略都会在这里被拒。
	var doc policyDocFull
	if err := json.Unmarshal(env.Payload, &doc); err != nil {
		fmt.Fprintln(os.Stderr, "策略文档解析失败:", err)
		return 3
	}
	if cfg.TeamID == "" {
		// 本地没记过团队 id（旧版 link），问一次服务端补上。
		var who struct {
			TeamID string `json:"teamId"`
		}
		if err := getJSON(cfg.ServerURL+"/api/v1/whoami", cfg.Token, &who); err == nil && who.TeamID != "" {
			cfg.TeamID = who.TeamID
			_ = cfg.Save()
		}
	}
	if cfg.TeamID != "" && doc.TeamID != cfg.TeamID {
		fmt.Fprintf(os.Stderr, "策略属于别的团队（%s），拒绝写入\n", doc.TeamID)
		return 1
	}
	if doc.Version < cfg.PolicyVersion {
		fmt.Fprintf(os.Stderr, "策略版本回退（本地 v%d < 收到 v%d），可能是重放攻击，拒绝写入\n", cfg.PolicyVersion, doc.Version)
		return 1
	}
	if !doc.NotBefore.IsZero() && time.Now().Before(doc.NotBefore) {
		fmt.Fprintf(os.Stderr, "策略尚未生效（%s 起生效），拒绝写入；可能是重放或时钟漂移\n", doc.NotBefore.Format("2006-01-02 15:04"))
		return 1
	}
	if !doc.NotAfter.IsZero() && time.Now().After(doc.NotAfter) {
		fmt.Fprintf(os.Stderr, "策略已过期（%s），拒绝写入；客户端回落本地默认策略\n", doc.NotAfter.Format("2006-01-02"))
		return 1
	}
	_ = os.WriteFile(policyKeyPath(), []byte(env.PublicKey), 0o600)
	if err := os.WriteFile(policyPath(), env.Payload, 0o600); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	cfg.PolicyVersion = doc.Version
	if doc.TeamID != "" {
		cfg.TeamID = doc.TeamID
	}
	_ = cfg.Save()
	fmt.Printf("策略已验签并写入: %s（v%d，%s 前有效）\n", policyPath(), doc.Version, doc.NotAfter.Format("2006-01-02"))
	return 0
}

// policyDocFull 是策略 payload 的完整形态（客户端校验用）。
type policyDocFull struct {
	TeamID    string          `json:"teamId"`
	Version   int             `json:"version"`
	NotBefore time.Time       `json:"notBefore"`
	NotAfter  time.Time       `json:"notAfter"`
	Rules     json.RawMessage `json:"rules"`
}

func (d policyDoc) PayloadRules() []byte {
	if len(d.Rules) == 0 {
		return []byte("[]")
	}
	return d.Rules
}

func policyAudit() int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	_ = cfg
	rules := policy.Load(config.Dir())
	_, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	from, to, label := analytics.RangeFor("30d", time.Now())
	ev := FilterEvents(events, from, to)
	v := policy.AuditModels(ev, rules)
	if len(v) == 0 {
		fmt.Printf("模型白名单审计通过 · %s\n", label)
		return 0
	}
	total := 0.0
	rows := [][]string{}
	for _, x := range v {
		total += x.Cost
		rows = append(rows, []string{x.Model, fmt.Sprint(x.Calls), util.Money(x.Cost)})
	}
	fmt.Printf("模型白名单审计 · %s · %d 个模型不在白名单 · 成本 %s\n\n", label, len(v), util.Money(total))
	render.Table(os.Stdout, []render.Column{{Name: "模型"}, {Name: "调用", Align: 1}, {Name: "成本", Align: 1}}, rows)
	fmt.Println("\n白名单来自 ~/.meter/policies.json 的 model-allowlist 规则（meter policy pull 下发）。")
	return 1
}

func policyCheck(args []string) int {
	fs := flag.NewFlagSet("policy check", flag.ContinueOnError)
	tool := fs.String("tool", "Bash", "工具名：Bash|Write|Edit")
	command := fs.String("command", "", "Bash 命令")
	file := fs.String("file", "", "目标文件路径")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, _ := config.Load()
	rules := policy.Load(config.Dir())
	dec := policy.Evaluate(rules, *tool, map[string]any{"command": *command, "file_path": *file}, cfg)
	printJSON(map[string]any{"block": dec.Block, "warn": dec.Warn, "rule": dec.RuleID, "reason": dec.Reason})
	if dec.Block {
		return 1
	}
	return 0
}

func postJSON(url, token string, payload any, out any) error {
	body, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	// 大于 8KB 的请求体压缩上报（事件批量的传输成本主要在这里）。
	if len(body) > 8<<10 {
		var buf bytes.Buffer
		zw := gzip.NewWriter(&buf)
		if _, err := zw.Write(body); err == nil && zw.Close() == nil {
			req, err := http.NewRequest("POST", url, bytes.NewReader(buf.Bytes()))
			if err != nil {
				return err
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Content-Encoding", "gzip")
			req.Header.Set("User-Agent", "meter-cli/"+Version)
			if token != "" {
				req.Header.Set("Authorization", "Bearer "+token)
			}
			return doHTTP(req, out)
		}
	}
	req, err := http.NewRequest("POST", url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("User-Agent", "meter-cli/"+Version)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	return doHTTP(req, out)
}

func doHTTP(req *http.Request, out any) error {
	resp, err := (&http.Client{Timeout: 60 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 401 || resp.StatusCode == 403 {
		return fmt.Errorf("认证失败（%d），检查 token", resp.StatusCode)
	}
	if resp.StatusCode >= 300 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	if out != nil {
		return json.NewDecoder(resp.Body).Decode(out)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	return nil
}

func getJSON(url, token string, out any) error {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", "meter-cli/"+Version)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := (&http.Client{Timeout: 20 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(b)))
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

func timeOrEmpty(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.Format("2006-01-02 15:04")
}

func timeAgo(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
}

// 保证顺序稳定，便于脚本消费。
func sortedNames(m map[string]float64) []string {
	names := make([]string, 0, len(m))
	for k := range m {
		names = append(names, k)
	}
	sort.Strings(names)
	return names
}
