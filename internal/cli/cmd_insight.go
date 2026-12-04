package cli

import (
	"encoding/csv"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/export"
	"github.com/meter-dev/meter/internal/identity"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/optimize"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/provider"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/store"
	"github.com/meter-dev/meter/internal/util"
)

func cmdOptimize(args []string) int {
	fs := flag.NewFlagSet("optimize", flag.ContinueOnError)
	apply := fs.Bool("apply", false, "真正写入配置文件（带备份与 journal）")
	dryRun := fs.Bool("dry-run", false, "只打印将要改的文件")
	autoRevert := fs.Bool("auto-revert", false, "自动撤销 no-effect 的修复")
	yes := fs.Bool("yes", false, "跳过确认（CLAUDE.md 类改动仍需 --only 或交互确认）")
	only := fs.String("only", "", "只处理某条 finding id")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	format := fs.String("format", "", "json 或留空")
	period := fs.String("period", "30d", "扫描周期")
	var f filterSpec
	addFilterFlags(fs, &f)
	addIdentityFlag(fs, &f)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	now := time.Now()
	from, to, label := analytics.RangeFor(*period, now)
	ev := FilterEvents(events, from, to)
	ev = f.apply(ev)
	home := home()
	setup := optimize.ScanSetup(home)
	// 把本期出现的项目目录里的本地配置也纳入扫描。
	seenDir := map[string]bool{}
	for _, e := range ev {
		if e.CWD == "" || seenDir[e.CWD] {
			continue
		}
		seenDir[e.CWD] = true
		if fileExists(e.CWD) {
			setup.Merge(optimize.ScanProjectSetup(home, e.CWD))
		}
	}
	rep := optimize.Build(ev, setup, optimize.LoadSkillUsage(home), *period, to.Sub(from), now)
	journal := optimize.NewJournal(config.Dir())
	rep.Applied = optimize.CheckApplied(journal, events, now)

	if *only != "" {
		filtered := rep.Findings[:0]
		for _, f := range rep.Findings {
			if strings.Contains(f.ID, *only) {
				filtered = append(filtered, f)
			}
		}
		rep.Findings = filtered
		rep.Health = optimize.HealthFromFindings(rep.Findings)
	}

	if *autoRevert {
		return autoRevertNoEffect(journal, rep)
	}
	if *jsonOut || strings.EqualFold(*format, "json") {
		printJSON(optimizeJSON(rep))
		return 0
	}
	printOptimizeReport(rep, label, loadTeamRecs())

	if *apply || *dryRun {
		return applyFindings(cfg, journal, rep, events, now, *dryRun, *yes, loadTeamRecs())
	}
	fmt.Println("\n加 --apply 真正写入（会备份并可 meter act undo 回滚），--dry-run 只看将改哪些文件。")
	return 0
}

// optimizeJSON 把报告展开成 codeburn 兼容的 JSON 形状。
func optimizeJSON(rep optimize.Report) map[string]any {
	return map[string]any{
		"generated":    rep.Generated,
		"period":       rep.Period,
		"health":       rep.Health,
		"summary":      rep.Summarize(),
		"scanned":      rep.Scanned,
		"findings":     rep.Findings,
		"appliedFixes": rep.Applied,
	}
}

func printOptimizeReport(rep optimize.Report, label string, teamRecs []teamRecommendation) {
	// 团队推荐按 findingId 索引：本地同一条发现会被标注全队多少人命中，
	// 这是「一个人省 $20 不够看，三十个人省 $600」在客户端的呈现。
	teamByID := map[string]teamRecommendation{}
	for _, r := range teamRecs {
		teamByID[r.FindingID] = r
	}
	sum := rep.Summarize()
	fmt.Printf("Optimize · %s · 配置健康 %s（%d 分）\n", label, rep.Health.Grade, rep.Health.Score)
	fmt.Printf("扫描 %d 个 MCP · %d skills · %d agents · %d commands · %d 个 CLAUDE.md · %d 条会话\n",
		rep.Scanned.MCP, rep.Scanned.Skills, rep.Scanned.Agents, rep.Scanned.Commands, rep.Scanned.ClaudeMD, rep.Scanned.Sessions)
	if len(teamRecs) > 0 {
		fmt.Printf("团队推荐 %d 条（meter team pull 同步）· 命中人数最多的优先处理\n", len(teamRecs))
	}
	if sum.Findings == 0 {
		fmt.Println("\n没有发现可优化项。配置干净，或者数据还不够。")
		return
	}
	fmt.Printf("节省潜力 %s/月 · %d measured · %d estimated\n\n",
		util.Money(sum.PotentialSaveUSD), sum.Fix, sum.Findings-sum.Fix)

	for _, class := range []optimize.Class{optimize.ClassFix, optimize.ClassNudge, optimize.ClassKeep} {
		items := []optimize.Finding{}
		for _, f := range rep.Findings {
			if f.Class == class {
				items = append(items, f)
			}
		}
		if len(items) == 0 {
			continue
		}
		fmt.Println(classHeader(class, len(items)))
		rows := [][]string{}
		for _, f := range items {
			team := ""
			if r, ok := teamByID[f.ID]; ok && r.Prevalence > 0 {
				team = fmt.Sprintf("%d 人", r.Prevalence)
			}
			rows = append(rows, []string{
				impactLabel(f.Impact), f.Title, util.Money(f.SaveUSD), basisLabel(f.Basis), team,
			})
		}
		render.Table(os.Stdout, []render.Column{
			{Name: "影响"}, {Name: "发现"}, {Name: "节省/月", Align: 1}, {Name: "口径"}, {Name: "团队"},
		}, rows)
		for _, f := range items {
			fmt.Printf("  · %s\n    %s\n", f.Title, f.Desc)
			if r, ok := teamByID[f.ID]; ok && r.Prevalence > 0 {
				fmt.Printf("    团队推荐：全队 %d 人命中，合计可省 %s/月（管理员已在控制台标记）\n", r.Prevalence, util.Money(r.SaveUSD))
			}
			for _, ev := range f.Evidence {
				fmt.Printf("    证据：%s\n", ev)
			}
			if f.Plan != nil {
				fmt.Printf("    将改：%s\n", f.Plan.Summary)
			}
		}
		fmt.Println()
	}

	if len(rep.Applied) > 0 {
		fmt.Println("已应用的修复")
		rows := [][]string{}
		for _, a := range rep.Applied {
			rows = append(rows, []string{verdictMark(a.Verdict), a.FindingID, a.AppliedAt.Format("01/02"), a.Detail})
		}
		render.Table(os.Stdout, []render.Column{
			{Name: "判定"}, {Name: "建议"}, {Name: "应用时间"}, {Name: "实测"},
		}, rows)
		fmt.Println()
	}
}

func classHeader(c optimize.Class, n int) string {
	switch c {
	case optimize.ClassFix:
		return fmt.Sprintf("可自动修复（%d 条）· meter optimize --apply", n)
	case optimize.ClassNudge:
		return fmt.Sprintf("习惯建议（%d 条）· 没有文件可改，改的是下一次会话", n)
	default:
		return fmt.Sprintf("仅供参考（%d 条）· 这笔钱可能花得值", n)
	}
}

func impactLabel(i optimize.Impact) string {
	switch i {
	case optimize.ImpactHigh:
		return "高"
	case optimize.ImpactMedium:
		return "中"
	default:
		return "低"
	}
}

func basisLabel(b optimize.Basis) string {
	if b == optimize.BasisMeasured {
		return "实测"
	}
	return "估算"
}

func verdictMark(v string) string {
	switch v {
	case "worked":
		return "✓ 生效"
	case "partial":
		return "~ 部分"
	case "no-effect":
		return "✗ 无效"
	default:
		return "… 观测中"
	}
}

func applyFindings(cfg *config.Config, journal *optimize.Journal, rep optimize.Report, events []model.Event, now time.Time, dryRun, yes bool, teamRecs []teamRecommendation) int {
	teamByID := map[string]teamRecommendation{}
	for _, r := range teamRecs {
		teamByID[r.FindingID] = r
	}
	applied, skipped := 0, 0
	for _, f := range rep.Findings {
		if f.Class != optimize.ClassFix || f.Plan == nil {
			continue
		}
		if dryRun {
			note := ""
			if r, ok := teamByID[f.ID]; ok && r.Prevalence > 0 {
				note = fmt.Sprintf("（团队推荐 %d 人）", r.Prevalence)
			}
			fmt.Printf("[dry-run] %s%s\n", f.Title, note)
			for _, e := range f.Plan.Edits {
				fmt.Printf("    %s  %s\n", e.Kind, e.Path)
			}
			applied++
			continue
		}
		// CLAUDE.md 类改动落在当前目录，不能靠 --yes 批量放行（团队推荐也一样）。
		if !yes && strings.Contains(f.Plan.Summary, "CLAUDE.md") {
			fmt.Printf("跳过 %s：CLAUDE.md 类改动请用 --only %s 明确指定\n", f.ID, f.ID)
			skipped++
			continue
		}
		res := journal.Apply(f, events, now)
		if res.Err != nil {
			fmt.Fprintf(os.Stderr, "应用 %s 失败：%v\n", f.ID, res.Err)
			continue
		}
		note := ""
		if r, ok := teamByID[f.ID]; ok && r.Prevalence > 0 {
			note = fmt.Sprintf("（团队推荐 %d 人）", r.Prevalence)
		}
		fmt.Printf("✓ %s%s → %s\n", f.Title, note, res.Entry.ID)
		applied++
	}
	if dryRun {
		fmt.Printf("\n[dry-run] 共 %d 条可执行，未写入任何文件。\n", applied)
		return 0
	}
	if applied > 0 {
		fmt.Printf("\n已写入 %d 条。meter act list 查看，meter act undo --last 回滚。\n", applied)
	}
	if skipped > 0 {
		fmt.Printf("跳过 %d 条需要明确指定的改动。\n", skipped)
	}
	if applied == 0 && skipped == 0 {
		fmt.Println("\n没有可自动执行的修复项。")
	}
	return 0
}

func autoRevertNoEffect(journal *optimize.Journal, rep optimize.Report) int {
	n := 0
	for _, a := range rep.Applied {
		if a.Verdict != "no-effect" {
			continue
		}
		if strings.Contains(a.FindingID, "claude-md") || strings.Contains(a.FindingID, "read-edit-ratio") {
			fmt.Printf("保留 %s：CLAUDE.md 类改动不自动撤销，可运行 meter act undo %s\n", a.FindingID, a.ActionID)
			continue
		}
		if _, err := journal.Undo(a.ActionID, false); err != nil {
			fmt.Fprintf(os.Stderr, "撤销 %s 失败：%v\n", a.ActionID, err)
			continue
		}
		fmt.Printf("已撤销无效果的修复 %s（%s）\n", a.FindingID, a.ActionID)
		n++
	}
	if n == 0 {
		fmt.Println("没有需要自动撤销的修复。")
	}
	return 0
}

func saveResolved(findings []analytics.Finding) error {
	p := filepath.Join(config.Dir(), "resolved.json")
	m := map[string]time.Time{}
	if data, err := os.ReadFile(p); err == nil {
		_ = json.Unmarshal(data, &m)
	}
	now := time.Now()
	for _, f := range findings {
		m[f.ID] = now
	}
	data, _ := json.MarshalIndent(m, "", "  ")
	return os.WriteFile(p, data, 0o600)
}

// stringList 是可重复的字符串参数（--project a --project b）。
type stringList []string

func (s *stringList) String() string { return strings.Join(*s, ",") }
func (s *stringList) Set(v string) error {
	if v = strings.TrimSpace(v); v != "" {
		*s = append(*s, v)
	}
	return nil
}

// cmdExport 生成 meter.export.v3：一个 JSON 文件，或一个 CSV 文件夹。
// 结构与 codeburn export v3 对齐（固定 camelCase、币种只声明一次、records 不取整）。
func cmdExport(args []string) int {
	fs := flag.NewFlagSet("export", flag.ContinueOnError)
	var format, out, fromS, toS, provider, route, billing string
	var projects, excludes stringList
	fs.StringVar(&format, "format", "csv", "csv|json")
	fs.StringVar(&format, "f", "csv", "csv|json")
	fs.StringVar(&out, "out", "", "输出路径（默认当前目录）")
	fs.StringVar(&out, "o", "", "输出路径（默认当前目录）")
	fs.StringVar(&fromS, "from", "", "开始日期 2006-01-02（含当天）")
	fs.StringVar(&toS, "to", "", "结束日期 2006-01-02（含当天）")
	fs.StringVar(&provider, "provider", "", "只看一个工具，如 claude / codex")
	fs.StringVar(&route, "route", "", "direct|bedrock|openrouter|vertex")
	fs.StringVar(&billing, "billing", "", "metered|subscription")
	fs.Var(&projects, "project", "只导出匹配的项目（可重复）")
	fs.Var(&excludes, "exclude", "排除匹配的项目（可重复）")
	if err := fs.Parse(args); err != nil {
		return 2
	}

	opts := export.Options{
		Provider: strings.TrimSpace(provider),
		Route:    strings.TrimSpace(route),
		Billing:  strings.TrimSpace(billing),
		Projects: projects,
		Exclude:  excludes,
		Now:      time.Now(),
	}
	if fromS != "" {
		d, err := time.ParseInLocation("2006-01-02", fromS, time.Local)
		if err != nil {
			fmt.Fprintln(os.Stderr, "--from 需要 2006-01-02 格式的日期")
			return 2
		}
		opts.From = d
	}
	if toS != "" {
		d, err := time.ParseInLocation("2006-01-02", toS, time.Local)
		if err != nil {
			fmt.Fprintln(os.Stderr, "--to 需要 2006-01-02 格式的日期")
			return 2
		}
		opts.To = d.Add(24*time.Hour - time.Second)
	}

	_, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	// 只有观察到 2 个及以上身份时，导出才带 identity 列（与 codeburn 一致）。
	if log := identity.Load(config.Dir()); multiIdentity(log) {
		opts.Identity = func(hash string) string { return identity.Label(log, hash) }
	}
	rep := export.Build(events, opts)
	for _, note := range rep.Validate() {
		fmt.Fprintln(os.Stderr, "提示："+note)
	}

	if format == "json" {
		return writeJSONExport(rep, out, opts.Now)
	}
	if format != "csv" {
		fmt.Fprintln(os.Stderr, "--format 只支持 csv 或 json")
		return 2
	}
	return writeCSVExport(rep, out, opts.Now)
}

// writeJSONExport 写一个 JSON 文件；已存在且不是 Meter 导出的文件时拒绝覆盖。
func writeJSONExport(rep export.Report, out string, now time.Time) int {
	path := jsonExportPath(out, now)
	if err := checkJSONTarget(path); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 4
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil && filepath.Dir(path) != "." {
		fmt.Fprintln(os.Stderr, err)
		return 4
	}
	f, err := os.Create(path)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 4
	}
	enc := json.NewEncoder(f)
	enc.SetIndent("", "  ")
	encErr := enc.Encode(rep)
	closeErr := f.Close()
	if encErr != nil || closeErr != nil {
		fmt.Fprintln(os.Stderr, ifEmpty(errText(encErr, closeErr), "写入失败"))
		return 4
	}
	fmt.Printf("已导出 %s · %d 个周期 · %d 条记录 → %s\n",
		rep.Schema, len(rep.Periods), len(rep.Records), path)
	return 0
}

// jsonExportPath 按 codeburn 的命名规则决定 JSON 文件落点。
func jsonExportPath(out string, now time.Time) string {
	stamp := now.Format("2006-01-02")
	if strings.TrimSpace(out) == "" {
		return "meter-" + stamp + ".json"
	}
	p := expand(out)
	if hasTrailingSep(p) {
		return filepath.Join(p, "meter-export-"+stamp+".json")
	}
	if info, err := os.Stat(p); err == nil && info.IsDir() {
		return filepath.Join(p, "meter-export-"+stamp+".json")
	}
	if filepath.Ext(p) == "" {
		return p + ".json"
	}
	return p
}

// checkJSONTarget 只允许覆盖「看起来是 Meter 导出」的文件。
func checkJSONTarget(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()
	buf := make([]byte, 4096)
	n, _ := io.ReadFull(f, buf)
	head := string(buf[:n])
	if strings.Contains(head, `"schema"`) && strings.Contains(head, "meter.export.v") {
		return nil
	}
	return fmt.Errorf("目标已存在且不是 Meter 导出的文件，拒绝覆盖：%s", path)
}

// writeCSVExport 写一个 CSV 文件夹；没有用量时不写文件。
func writeCSVExport(rep export.Report, out string, now time.Time) int {
	if len(rep.Records) == 0 {
		fmt.Println("No usage data found.")
		return 0
	}
	dir := csvExportDir(out, now)
	if err := export.WriteCSVFolder(rep, dir); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 4
	}
	fmt.Printf("已导出 %s · %d 个周期 · %d 条记录 → %s/\n", rep.Schema, len(rep.Periods), len(rep.Records), dir)
	return 0
}

// csvExportDir 按 codeburn 的规则决定 CSV 文件夹：
// 已有且非 Meter 创建的文件夹，写进它里面的 meter-export-YYYY-MM-DD。
func csvExportDir(out string, now time.Time) string {
	stamp := now.Format("2006-01-02")
	if strings.TrimSpace(out) == "" {
		return "meter-" + stamp
	}
	p := expand(out)
	if hasTrailingSep(p) {
		return strings.TrimRight(p, `/\`)
	}
	if info, err := os.Stat(p); err == nil && info.IsDir() {
		if hasExportMarker(p) {
			return p
		}
		return filepath.Join(p, "meter-export-"+stamp)
	}
	if strings.EqualFold(filepath.Ext(p), ".csv") {
		return strings.TrimSuffix(p, filepath.Ext(p))
	}
	return p
}

func hasTrailingSep(p string) bool {
	return strings.HasSuffix(p, "/") || strings.HasSuffix(p, `\`)
}

func hasExportMarker(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, export.MarkerName))
	return err == nil
}

func isEmptyDir(dir string) bool {
	entries, err := os.ReadDir(dir)
	return err == nil && len(entries) == 0
}

func errText(errs ...error) string {
	for _, err := range errs {
		if err != nil {
			return err.Error()
		}
	}
	return ""
}

func cmdAudit(args []string) int {
	fs := flag.NewFlagSet("audit", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "输出 JSON")
	provider := fs.String("provider", "", "只看某个工具")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if *provider != "" {
		events = filterTool(events, *provider)
	}
	type stat struct {
		Event  int             `json:"events"`
		Priced int             `json:"priced"`
		Cost   float64         `json:"costUsd"`
		Files  map[string]bool `json:"-"`
	}
	byTool := map[string]*stat{}
	byModel := map[string]*stat{}
	get := func(m map[string]*stat, k string) *stat {
		s, ok := m[k]
		if !ok {
			s = &stat{Files: map[string]bool{}}
			m[k] = s
		}
		return s
	}
	for _, e := range events {
		s := get(byTool, e.Tool)
		s.Event++
		s.Cost += e.CostUSD
		s.Files[e.SourceFile] = true
		if e.Priced {
			s.Priced++
		}
		ms := get(byModel, e.Model)
		ms.Event++
		ms.Cost += e.CostUSD
		ms.Files[e.SourceFile] = true
		if e.Priced {
			ms.Priced++
		}
	}
	if *jsonOut {
		printJSON(map[string]any{
			"events":  len(events),
			"byTool":  byTool,
			"byModel": byModel,
		})
		return 0
	}
	fmt.Printf("数据来源审计 · %d 条事件\n\n", len(events))
	fmt.Println("按工具")
	rows := [][]string{}
	for k, s := range byTool {
		rows = append(rows, []string{k, fmt.Sprint(s.Event), fmt.Sprint(len(s.Files)), fmt.Sprintf("%d/%d", s.Priced, s.Event), util.Money(s.Cost)})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
	render.Table(os.Stdout, []render.Column{{Name: "工具"}, {Name: "事件", Align: 1}, {Name: "文件", Align: 1}, {Name: "有价格", Align: 1}, {Name: "成本", Align: 1}}, rows)

	fmt.Println("\n按模型")
	rows = [][]string{}
	for k, s := range byModel {
		rows = append(rows, []string{trunc(k, 28), fmt.Sprint(s.Event), fmt.Sprintf("%d/%d", s.Priced, s.Event), util.Money(s.Cost)})
	}
	sort.Slice(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
	render.Table(os.Stdout, []render.Column{{Name: "模型"}, {Name: "事件", Align: 1}, {Name: "有价格", Align: 1}, {Name: "成本", Align: 1}}, rows)
	fmt.Println("\n说明：有价格 = 命中内置/自定义价格表；unpriced 的调用成本记为 $0。")
	return 0
}

// providerHealth 是一个数据源的自检结果，口径对齐 codeburn doctor。
type providerHealth struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	Roots    []string `json:"roots"`
	Found    []string `json:"found"`
	Sessions int      `json:"sessions"`
	Files    int      `json:"files"`
	Errors   []string `json:"errors,omitempty"`
	Verdict  string   `json:"verdict"` // OK (n sessions) | NOTHING FOUND | ERRORS (n parse failures)
}

func probeProvider(p provider.Provider, home string) providerHealth {
	h := providerHealth{ID: p.ID(), Name: p.Name(), Roots: p.Root(home)}
	// 联网数据源（Vercel AI Gateway）没有本地目录：探活只看凭证，不发请求。
	if n, ok := p.(interface{ Network() bool }); ok && n.Network() {
		if provider.GatewayCredential() == "" {
			h.Verdict = "NOTHING FOUND（未配置 AI_GATEWAY_API_KEY / VERCEL_OIDC_TOKEN）"
		} else {
			h.Found = []string{"vercel-ai-gateway:report"}
			h.Verdict = "OK（云报表，凭证已配置）"
		}
		return h
	}
	for _, r := range h.Roots {
		if info, err := os.Stat(r); err == nil && info.IsDir() {
			h.Found = append(h.Found, r)
		}
	}
	if len(h.Found) == 0 {
		h.Verdict = "NOTHING FOUND（未发现数据目录）"
		return h
	}
	ctx := provider.Context{Home: home, Cfg: &config.Config{}, Changed: false}
	res, err := p.Scan(ctx)
	if err != nil {
		h.Errors = append(h.Errors, err.Error())
		h.Verdict = fmt.Sprintf("ERRORS（%d 个解析失败）", len(h.Errors))
		return h
	}
	h.Files = len(res.Files)
	h.Errors = append(h.Errors, res.Notes...)
	sessions := map[string]bool{}
	for _, e := range res.Events {
		if e.SessionID != "" {
			sessions[e.SessionID] = true
		}
	}
	h.Sessions = len(sessions)
	if len(h.Errors) > 0 {
		h.Verdict = fmt.Sprintf("ERRORS（%d 个解析失败）", len(h.Errors))
	} else if len(res.Events) == 0 {
		h.Verdict = "NOTHING FOUND（目录存在但没有可解析的会话）"
	} else {
		h.Verdict = fmt.Sprintf("OK（%d 条会话）", h.Sessions)
	}
	return h
}

func cmdDoctor(args []string) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "输出 JSON")
	only := fs.String("provider", "", "只看某个工具")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, "配置读取失败:", err)
		return 1
	}
	st := store.New(config.Dir())
	ev, _ := st.All()

	// 逐 provider 探活 + 解析健康。
	health := []providerHealth{}
	for _, p := range provider.All() {
		if *only != "" && !strings.EqualFold(p.ID(), *only) {
			continue
		}
		health = append(health, probeProvider(p, home()))
	}

	if *jsonOut {
		printJSON(map[string]any{
			"version": Version, "os": runtime.GOOS, "arch": runtime.GOARCH, "go": runtime.Version(),
			"configDir": config.Dir(), "events": len(ev),
			"device": cfg.DeviceName, "deviceId": cfg.DeviceID,
			"team": cfg.Team, "linked": cfg.Linked(),
			"providers": health,
		})
		return 0
	}

	fmt.Printf("Meter %s · %s/%s · Go %s\n\n", Version, runtime.GOOS, runtime.GOARCH, runtime.Version())
	fmt.Printf("配置目录   %s\n", config.Dir())
	if info, err := os.Stat(config.Dir()); err == nil {
		fmt.Printf("           %s · 可写 %v\n", humanSize(dirSize(config.Dir())), info.Mode().Perm() != 0)
	}
	fmt.Printf("事件数     %d\n", len(ev))
	fmt.Printf("设备       %s (%s)\n", cfg.DeviceName, cfg.DeviceID)
	fmt.Printf("团队       %s\n", ifEmpty(cfg.Team, "未绑定"))

	fmt.Println("\n数据源")
	missing := 0
	for _, h := range health {
		if len(h.Found) == 0 {
			missing++
			if *only != "" {
				fmt.Printf("  ○ %-16s %s\n", h.Name, h.Verdict)
			}
			continue
		}
		fmt.Printf("  ● %-16s %s\n", h.Name, h.Found[0])
		fmt.Printf("    %s · %d 文件\n", h.Verdict, h.Files)
		for _, e := range h.Errors {
			fmt.Printf("    ✗ %s\n", e)
		}
	}
	if missing > 0 && *only == "" {
		fmt.Printf("  ○ 其他 %d 个工具未发现数据目录（meter providers 查看全部）\n", missing)
	}

	fmt.Println("\n连接")
	if cfg.Linked() {
		client := &http.Client{Timeout: 4 * time.Second}
		resp, err := client.Get(strings.TrimRight(cfg.ServerURL, "/") + "/healthz")
		if err != nil {
			fmt.Printf("  ✗ 服务端不可达：%v\n", err)
		} else {
			resp.Body.Close()
			fmt.Printf("  ✓ %s (%d)\n", cfg.ServerURL, resp.StatusCode)
		}
	} else {
		fmt.Println("  ○ 本地模式，未绑定团队")
	}

	fmt.Println("\n权限")
	fmt.Printf("  只读采集 %s\n", boolMark(true))
	fmt.Printf("  不读取内容 %s\n", boolMark(true))
	fmt.Printf("  本地聚合 %s\n", boolMark(true))
	fmt.Printf("  guard %s\n", ifEmpty(guardStatusText(), "未安装"))
	return 0
}

func cmdProviders(args []string) int {
	fs := flag.NewFlagSet("providers", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "输出 JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	type item struct {
		ID    string   `json:"id"`
		Name  string   `json:"name"`
		Roots []string `json:"roots"`
		Found bool     `json:"found"`
	}
	list := []item{}
	for _, p := range provider.All() {
		roots := p.Root(home())
		found := false
		if n, ok := p.(interface{ Network() bool }); ok && n.Network() {
			// 云报表数据源没有本地目录：按凭证是否配置判断可用。
			found = provider.GatewayCredential() != ""
			roots = []string{"vercel-ai-gateway:report（需 AI_GATEWAY_API_KEY 或 VERCEL_OIDC_TOKEN）"}
		}
		for _, r := range roots {
			if info, err := os.Stat(r); err == nil && info.IsDir() {
				found = true
			}
		}
		list = append(list, item{ID: p.ID(), Name: p.Name(), Roots: roots, Found: found})
	}
	if *jsonOut {
		printJSON(list)
		return 0
	}
	sort.Slice(list, func(i, j int) bool { return list[i].ID < list[j].ID })
	rows := [][]string{}
	for _, x := range list {
		mark := "○"
		if x.Found {
			mark = "●"
		}
		rows = append(rows, []string{mark, x.ID, x.Name, strings.Join(x.Roots, " | ")})
	}
	fmt.Printf("支持 %d 个工具 · ● 表示本机存在数据目录\n\n", len(list))
	render.Table(os.Stdout, []render.Column{{Name: ""}, {Name: "ID"}, {Name: "名称"}, {Name: "路径"}}, rows)
	return 0
}

func cmdConfig(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) == 0 || args[0] == "list" {
		printJSON(map[string]any{
			"deviceId": cfg.DeviceID, "deviceName": cfg.DeviceName,
			"serverUrl": cfg.ServerURL, "token": maskToken(cfg.Token), "team": cfg.Team,
			"retentionDays": cfg.RetentionDays, "guardWarnUsd": cfg.GuardWarn, "guardStopUsd": cfg.GuardStop,
			"syncIntervalMinutes": cfg.SyncIntervalMinutes, "enabledTools": cfg.EnabledTools,
			"budgets": len(cfg.Budgets), "currency": cfg.Currency,
		})
		return 0
	}
	switch args[0] {
	case "get":
		if len(args) < 2 {
			return 2
		}
		v := configValue(cfg, args[1])
		fmt.Println(v)
		return 0
	case "set":
		if len(args) < 3 {
			fmt.Fprintln(os.Stderr, "用法: meter config set <key> <value>")
			return 2
		}
		if err := setConfigValue(cfg, args[1], strings.Join(args[2:], " ")); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 2
		}
		if err := cfg.Save(); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Printf("已设置 %s = %s\n", args[1], configValue(cfg, args[1]))
		return 0
	default:
		fmt.Fprintln(os.Stderr, "用法: meter config list|get <key>|set <key> <value>")
		return 2
	}
}

func configValue(c *config.Config, key string) string {
	switch key {
	case "deviceName":
		return c.DeviceName
	case "server", "serverUrl":
		return c.ServerURL
	case "token":
		return maskToken(c.Token)
	case "team":
		return c.Team
	case "currency":
		return c.Currency
	case "retentionDays":
		return fmt.Sprint(c.RetentionDays)
	case "guardWarn":
		return fmt.Sprint(c.GuardWarn)
	case "guardStop":
		return fmt.Sprint(c.GuardStop)
	case "syncInterval":
		return fmt.Sprint(c.SyncIntervalMinutes)
	case "copilotOrg":
		return c.CopilotOrg
	case "policyEnforce":
		return fmt.Sprint(c.PolicyEnforce)
	default:
		return ""
	}
}

func setConfigValue(c *config.Config, key, val string) error {
	switch key {
	case "deviceName":
		c.DeviceName = val
	case "server", "serverUrl":
		c.ServerURL = strings.TrimRight(val, "/")
	case "token":
		c.Token = val
	case "team":
		c.Team = val
	case "currency":
		c.Currency = val
	case "retentionDays":
		fmt.Sscanf(val, "%d", &c.RetentionDays)
	case "guardWarn":
		fmt.Sscanf(val, "%f", &c.GuardWarn)
	case "guardStop":
		fmt.Sscanf(val, "%f", &c.GuardStop)
	case "syncInterval":
		fmt.Sscanf(val, "%d", &c.SyncIntervalMinutes)
	case "copilotOrg":
		c.CopilotOrg = val
	case "policyEnforce":
		c.PolicyEnforce = strings.EqualFold(val, "true") || val == "1" || strings.EqualFold(val, "on")
	default:
		return fmt.Errorf("未知配置项: %s", key)
	}
	return nil
}

func cmdDemo(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	days := 30
	fs := flag.NewFlagSet("demo", flag.ContinueOnError)
	fs.IntVar(&days, "days", 30, "生成天数")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	st := store.New(config.Dir())
	rng := rand.New(rand.NewSource(42))
	projects := []string{"Atlas 支付重构", "Atlas 支付重构", "Atlas 支付重构", "Helios 数据平台", "Helios 数据平台", "Nova 移动端", "内部工具 / 脚本", "数据实验室"}
	models := []string{"claude-sonnet-4-5", "claude-sonnet-4-5", "claude-sonnet-4-5", "claude-sonnet-4-5", "gpt-5.1", "gpt-5.1", "claude-opus-4-5", "gemini-3-pro", "composer-1.5"}
	toolOf := map[string]string{
		"claude-sonnet-4-5": "claude", "claude-opus-4-5": "claude",
		"gpt-5.1": "codex", "gemini-3-pro": "gemini", "composer-1.5": "cursor",
	}
	providerOf := map[string]string{
		"claude-sonnet-4-5": "anthropic", "claude-opus-4-5": "anthropic",
		"gpt-5.1": "openai", "gemini-3-pro": "google", "composer-1.5": "cursor",
	}
	now := time.Now()
	events := []model.Event{}
	for d := days - 1; d >= 0; d-- {
		day := now.AddDate(0, 0, -d)
		sessions := 5 + rng.Intn(4)
		for s := 0; s < sessions; s++ {
			proj := projects[rng.Intn(len(projects))]
			sess := fmt.Sprintf("demo-%s-%02d", day.Format("20060102"), s)
			n := 12 + rng.Intn(13)
			startHour := 9 + rng.Intn(10)
			for i := 0; i < n; i++ {
				name := models[rng.Intn(len(models))]
				in := int64(4000 + rng.Intn(46000))
				out := int64(500 + rng.Intn(4500))
				cache := int64(300000 + rng.Intn(2700000))
				cost, priced := pricing.Cost(name, in, out, cache, 0)
				ts := time.Date(day.Year(), day.Month(), day.Day(), startHour, rng.Intn(60), rng.Intn(60), 0, time.Local)
				tools, files, bash := demoActivity(rng, proj, i)
				events = append(events, model.Event{
					ID:         fmt.Sprintf("demo:%s:%d", sess, i),
					Time:       ts,
					Tool:       toolOf[name],
					Provider:   providerOf[name],
					Model:      name,
					Project:    proj,
					CWD:        demoCWD(proj),
					SessionID:  sess,
					Input:      in,
					Output:     out,
					CacheRead:  cache,
					CostUSD:    cost,
					Priced:     priced,
					Category:   model.ClassifyTurn(tools, bash, ""),
					Tools:      tools,
					Files:      files,
					Bash:       bash,
					GitBranch:  demoBranch(rng, i),
					SourceFile: "demo",
					CostBasis:  basisOf(priced),
				})
			}
		}
	}
	n, err := st.Append(events)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(cfg.Budgets) == 0 {
		cfg.Budgets = append(cfg.Budgets,
			config.Budget{Name: "全团队", Scope: "global", Period: "month", Limit: 8000, Warn: 80, Block: true},
			config.Budget{Name: "Atlas 支付重构", Scope: "project", Target: "Atlas 支付重构", Period: "month", Limit: 2600, Warn: 75, Block: true},
		)
		_ = cfg.Save()
	}
	fmt.Printf("已生成演示数据：%d 条事件 · %d 天\n", n, days)
	fmt.Println("运行 `meter` 或 `meter today` 查看。")
	return 0
}

func basisOf(priced bool) string {
	if priced {
		return "calculated"
	}
	return "unpriced"
}

func cmdPrice(args []string) int {
	cfg, _ := config.Load()
	if len(args) == 0 || args[0] == "list" {
		list := pricing.List()
		rows := [][]string{}
		for _, p := range list {
			rows = append(rows, []string{p.Model, fmt.Sprintf("$%.2f", p.Price.Input), fmt.Sprintf("$%.2f", p.Price.Output), fmt.Sprintf("$%.2f", p.Price.CacheRead)})
		}
		render.Table(os.Stdout, []render.Column{{Name: "模型"}, {Name: "输入/1M", Align: 1}, {Name: "输出/1M", Align: 1}, {Name: "缓存读/1M", Align: 1}}, rows)
		return 0
	}
	switch args[0] {
	case "set":
		fs := flag.NewFlagSet("price set", flag.ContinueOnError)
		in := fs.Float64("input", 0, "输入价 / 百万 token")
		out := fs.Float64("output", 0, "输出价 / 百万 token")
		cr := fs.Float64("cache-read", 0, "缓存读价")
		cw := fs.Float64("cache-write", 0, "缓存写价")
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "用法: meter price set <model> --input 3 --output 15")
			return 2
		}
		modelName := args[1]
		if err := fs.Parse(args[2:]); err != nil {
			return 2
		}
		if *in == 0 && *out == 0 {
			fmt.Fprintln(os.Stderr, "至少提供 --input 或 --output")
			return 2
		}
		if err := pricing.Override(modelName, pricing.Price{Input: *in, Output: *out, CacheRead: *cr, CacheWrite: *cw}); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Printf("已设置 %s 的价格\n", modelName)
		return 0
	case "update":
		fmt.Println("正在从 LiteLLM 拉取价格表…")
		client := &http.Client{Timeout: 30 * time.Second}
		req, _ := http.NewRequest("GET", "https://raw.githubusercontent.com/BerriAI/litellm/main/model_prices_and_context_window.json", nil)
		req.Header.Set("User-Agent", "meter-cli")
		resp, err := client.Do(req)
		if err != nil {
			fmt.Fprintln(os.Stderr, "拉取失败:", err)
			return 3
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
		parsed, err := pricing.ParseLiteLLM(data)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		keep := map[string]pricing.Price{}
		for k, v := range parsed {
			if strings.Contains(k, "claude") || strings.Contains(k, "gpt-") || strings.Contains(k, "gemini") ||
				strings.Contains(k, "deepseek") || strings.Contains(k, "kimi") || strings.Contains(k, "qwen") {
				keep[k] = v
			}
		}
		if err := pricing.SetAll(keep); err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		fmt.Printf("已更新 %d 个模型价格（写入 %s/prices.json）\n", len(keep), config.Dir())
		_ = cfg
		return 0
	default:
		fmt.Fprintln(os.Stderr, "用法: meter price list|set|update")
		return 2
	}
}

// cmdPriceOverride 设置精确价目（USD / 1M token），对应 codeburn price-override。
func cmdPriceOverride(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) == 0 || args[0] == "--list" || args[0] == "list" {
		return listPriceOverrides()
	}
	if args[0] == "--remove" || args[0] == "remove" {
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "用法: meter price-override --remove <model>")
			return 2
		}
		return removePriceOverride(args[1])
	}
	fs := flag.NewFlagSet("price-override", flag.ContinueOnError)
	in := fs.Float64("input", 0, "输入价 / 百万 token（USD）")
	out := fs.Float64("output", 0, "输出价 / 百万 token（USD）")
	cr := fs.Float64("cache-read", 0, "缓存读价 / 百万 token（USD）")
	cw := fs.Float64("cache-write", 0, "缓存写价 / 百万 token（USD）")
	if len(args) < 1 {
		fmt.Fprintln(os.Stderr, "用法: meter price-override <model> --input 0.27 --output 1.10")
		return 2
	}
	model := args[0]
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}
	if *in == 0 && *out == 0 && *cr == 0 && *cw == 0 {
		fmt.Fprintln(os.Stderr, "至少提供一个价格（--input / --output / --cache-read / --cache-write）")
		return 2
	}
	p := pricing.Price{Input: *in, Output: *out, CacheRead: *cr, CacheWrite: *cw}
	if err := pricing.Override(model, p); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	_ = cfg
	fmt.Printf("已设置 %s 的精确价目：in $%.4f / out $%.4f / cache-r $%.4f / cache-w $%.4f（每百万 token）\n",
		model, p.Input, p.Output, p.CacheRead, p.CacheWrite)
	return 0
}

func listPriceOverrides() int {
	list := pricing.List()
	rows := [][]string{}
	for _, e := range list {
		if e.Source != "overlay" {
			continue
		}
		rows = append(rows, []string{e.Model, fmt.Sprintf("$%.4f", e.Price.Input), fmt.Sprintf("$%.4f", e.Price.Output),
			fmt.Sprintf("$%.4f", e.Price.CacheRead), fmt.Sprintf("$%.4f", e.Price.CacheWrite)})
	}
	if len(rows) == 0 {
		fmt.Println("没有用户价目覆盖。用法: meter price-override <model> --input 0.27 --output 1.10")
		return 0
	}
	render.Table(os.Stdout, []render.Column{{Name: "模型"}, {Name: "输入/1M", Align: 1}, {Name: "输出/1M", Align: 1}, {Name: "缓存读/1M", Align: 1}, {Name: "缓存写/1M", Align: 1}}, rows)
	return 0
}

func removePriceOverride(model string) int {
	if err := pricing.RemoveOverride(model); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("已移除 %s 的价目覆盖\n", model)
	return 0
}

// cmdModelFlatRate 标记订阅制 SKU（$0 是正确的成本），对应 codeburn model-flat-rate。
func cmdModelFlatRate(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) == 0 || args[0] == "--list" || args[0] == "list" {
		return listFlatRate(cfg)
	}
	remove := args[0] == "--remove" || args[0] == "remove"
	start := 0
	if remove {
		start = 1
	}
	if len(args) <= start {
		fmt.Fprintln(os.Stderr, "用法: meter model-flat-rate <sku>  |  --remove <sku>  |  --list")
		return 2
	}
	sku := strings.TrimSpace(args[start])
	if sku == "" {
		return 2
	}
	if remove {
		cfg.FlatRateRemoved = appendUnique(cfg.FlatRateRemoved, sku)
		cfg.FlatRateModels = removeStr(cfg.FlatRateModels, sku)
	} else {
		cfg.FlatRateModels = appendUnique(cfg.FlatRateModels, sku)
		cfg.FlatRateRemoved = removeStr(cfg.FlatRateRemoved, sku)
	}
	if err := cfg.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	pricing.SetFlatRate(cfg.FlatRateModels, cfg.FlatRateRemoved)
	if remove {
		fmt.Printf("已把 %s 移出订阅 SKU 集合\n", sku)
	} else {
		fmt.Printf("已把 %s 标记为订阅制（$0 视为正确，不再提示缺价）\n", sku)
	}
	return 0
}

func listFlatRate(cfg *config.Config) int {
	rows := [][]string{}
	for _, m := range cfg.FlatRateModels {
		rows = append(rows, []string{m, "用户声明"})
	}
	for _, m := range cfg.FlatRateRemoved {
		rows = append(rows, []string{m, "已排除（内置）"})
	}
	if len(rows) == 0 {
		fmt.Println("没有自定义订阅 SKU。内置族：auto / auto-genius / grok-composer-* / warp-auto-*。")
		return 0
	}
	render.Table(os.Stdout, []render.Column{{Name: "SKU"}, {Name: "状态"}}, rows)
	return 0
}

// cmdModelSavings 把本地模型映射到付费基线，对应 codeburn model-savings。
func cmdModelSavings(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if cfg.LocalModelSavings == nil {
		cfg.LocalModelSavings = map[string]string{}
	}
	if len(args) == 0 || args[0] == "--list" || args[0] == "list" {
		if len(cfg.LocalModelSavings) == 0 {
			fmt.Println("没有本地模型节省映射。用法: meter model-savings \"llama3.1:8b\" gpt-4o")
			return 0
		}
		rows := [][]string{}
		for k, v := range cfg.LocalModelSavings {
			rows = append(rows, []string{k, v})
		}
		sort.Slice(rows, func(i, j int) bool { return rows[i][0] < rows[j][0] })
		render.Table(os.Stdout, []render.Column{{Name: "本地模型"}, {Name: "付费基线"}}, rows)
		return 0
	}
	if args[0] == "--remove" || args[0] == "remove" {
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "用法: meter model-savings --remove <local>")
			return 2
		}
		delete(cfg.LocalModelSavings, args[1])
	} else {
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "用法: meter model-savings <local> <baseline>")
			return 2
		}
		cfg.LocalModelSavings[args[0]] = args[1]
	}
	if err := cfg.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	pricing.SetLocalSavings(cfg.LocalModelSavings)
	fmt.Println("已更新本地模型节省映射")
	return 0
}

// cmdProxyPath 标记走订阅代理的项目，对应 codeburn proxy-path。
func cmdProxyPath(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) == 0 || args[0] == "--list" || args[0] == "list" {
		if len(cfg.ProxyPaths) == 0 {
			fmt.Println("没有订阅代理路径。用法: meter proxy-path ~/work/copilot-repo")
			return 0
		}
		rows := [][]string{}
		for _, p := range cfg.ProxyPaths {
			rows = append(rows, []string{p})
		}
		render.Table(os.Stdout, []render.Column{{Name: "路径"}}, rows)
		return 0
	}
	if args[0] == "--remove" || args[0] == "remove" {
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "用法: meter proxy-path --remove <path>")
			return 2
		}
		cfg.ProxyPaths = removeStr(cfg.ProxyPaths, args[1])
	} else {
		cfg.ProxyPaths = appendUnique(cfg.ProxyPaths, args[0])
	}
	if err := cfg.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	pricing.SetProxyPaths(cfg.ProxyPaths)
	fmt.Println("已更新订阅代理路径")
	return 0
}

// cmdGatewayTotals 控制网关花费是否计入总额。Meter 没有网关数据源，
// 但保留同一开关，团队后续接入网关时口径一致。
func cmdGatewayTotals(args []string) int {
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	if len(args) == 0 {
		mode := cfg.GatewayTotals
		if mode == "" {
			mode = "exclude"
		}
		fmt.Printf("gateway-totals = %s\n", mode)
		fmt.Printf("凭证       %s\n", gatewayCredState())
		fmt.Println("\n说明：网关云端日报按「天 × 模型」聚合，没有请求 id；指向网关的本地工具")
		fmt.Println("      已记录同一批请求，所以默认 exclude（只单独展示，不计入总额）。")
		return 0
	}
	switch args[0] {
	case "include", "exclude":
		cfg.GatewayTotals = args[0]
	default:
		fmt.Fprintln(os.Stderr, "用法: meter gateway-totals include|exclude")
		return 2
	}
	if err := cfg.Save(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("已设置 gateway-totals = %s\n", cfg.GatewayTotals)
	return 0
}

// gatewayCredState 只报告是否配了网关凭证，绝不打印凭证本身。
func gatewayCredState() string {
	if k := provider.GatewayCredential(); k != "" {
		return "已配置 " + k
	}
	return "未配置（设置 AI_GATEWAY_API_KEY 或 VERCEL_OIDC_TOKEN 才会拉取网关报表）"
}

func appendUnique(list []string, v string) []string {
	for _, x := range list {
		if strings.EqualFold(x, v) {
			return list
		}
	}
	return append(list, v)
}

func removeStr(list []string, v string) []string {
	out := list[:0]
	for _, x := range list {
		if !strings.EqualFold(x, v) {
			out = append(out, x)
		}
	}
	return out
}

func cmdImport(args []string) int {
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, "用法: meter import cursor <file> | meter import copilot --org X --token Y")
		return 2
	}
	cfg, err := config.Load()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	st := store.New(config.Dir())
	switch args[0] {
	case "cursor":
		if len(args) < 2 {
			fmt.Fprintln(os.Stderr, "用法: meter import cursor <export.json|.csv>")
			return 2
		}
		file := expand(args[1])
		var events []model.Event
		if strings.HasSuffix(strings.ToLower(file), ".csv") {
			events, err = importCSV(cfg, file, "cursor", "cursor")
		} else {
			events = provider.ImportFile(cfg, "cursor", "cursor", file)
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		n, _ := st.Append(events)
		fmt.Printf("已导入 Cursor 用量 %d 条（新增 %d）\n", len(events), n)
		return 0
	case "copilot":
		fs := flag.NewFlagSet("import copilot", flag.ContinueOnError)
		org := fs.String("org", "", "GitHub 组织（默认读取配置 copilotOrg）")
		token := fs.String("token", "", "GitHub Token（默认 GITHUB_TOKEN / gh auth token）")
		if err := fs.Parse(args[1:]); err != nil {
			return 2
		}
		if *org == "" {
			*org = cfg.CopilotOrg
		}
		if *token == "" {
			*token = githubToken()
		}
		if *org == "" || *token == "" {
			fmt.Fprintln(os.Stderr, "需要组织与 Token。先运行：meter config set copilotOrg <org>；或设置 GITHUB_TOKEN；或安装 gh 并登录。")
			return 2
		}
		events, err := fetchCopilot(cfg, *org, *token)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 3
		}
		n, _ := st.Append(events)
		fmt.Printf("已导入 Copilot 用量 %d 天（新增 %d）· 组织 %s\n", len(events), n, *org)
		return 0
	default:
		fmt.Fprintln(os.Stderr, "支持: cursor, copilot")
		return 2
	}
}

func importCSV(cfg *config.Config, file, tool, providerName string) ([]model.Event, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	r := csv.NewReader(f)
	records, err := r.ReadAll()
	if err != nil {
		return nil, err
	}
	if len(records) < 2 {
		return nil, fmt.Errorf("CSV 为空")
	}
	head := map[string]int{}
	for i, h := range records[0] {
		head[strings.ToLower(strings.TrimSpace(h))] = i
	}
	get := func(row []string, keys ...string) string {
		for _, k := range keys {
			if i, ok := head[k]; ok && i < len(row) {
				return strings.TrimSpace(row[i])
			}
		}
		return ""
	}
	out := []model.Event{}
	for i, row := range records[1:] {
		in := parseInt(get(row, "inputtokens", "input_tokens", "input"))
		output := parseInt(get(row, "outputtokens", "output_tokens", "output"))
		cache := parseInt(get(row, "cachereadtokens", "cache_read_tokens", "cached"))
		modelName := get(row, "model")
		if modelName == "" {
			modelName = "unknown"
		}
		ts := model.ParseTime(get(row, "timestamp", "time", "date"))
		if ts.IsZero() {
			ts = time.Now()
		}
		cost, priced := pricing.Cost(modelName, in, output, cache, 0)
		if v := get(row, "costusd", "cost"); v != "" {
			fmt.Sscanf(v, "%f", &cost)
			priced = true
		}
		out = append(out, model.Event{
			ID:        fmt.Sprintf("%s:csv:%s:%d", tool, file, i),
			Time:      ts,
			Tool:      tool,
			Provider:  providerName,
			Model:     modelName,
			Project:   util.ProjectFromPath(get(row, "project"), cfg.ProjectMap),
			SessionID: get(row, "sessionid", "session_id"),
			Input:     in, Output: output, CacheRead: cache,
			CostUSD: cost, Priced: priced, Category: model.Classify(tool, cache > 0),
			SourceFile: file, CostBasis: basisOf(priced),
		})
	}
	return out, nil
}

func parseInt(s string) int64 {
	var v int64
	fmt.Sscanf(strings.ReplaceAll(s, ",", ""), "%d", &v)
	return v
}

type copilotDay struct {
	Day                string `json:"day"`
	TotalSuggestions   int64  `json:"total_suggestions_count"`
	TotalAcceptances   int64  `json:"total_acceptances_count"`
	TotalLinesAccepted int64  `json:"total_lines_accepted"`
	TotalActiveUsers   int64  `json:"total_active_users"`
}

func githubToken() string {
	for _, k := range []string{"GITHUB_TOKEN", "GH_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	if path, err := exec.LookPath("gh"); err == nil {
		if out, err := exec.Command(path, "auth", "token").Output(); err == nil {
			if v := strings.TrimSpace(string(out)); v != "" {
				return v
			}
		}
	}
	return ""
}

func fetchCopilot(cfg *config.Config, org, token string) ([]model.Event, error) {
	client := &http.Client{Timeout: 30 * time.Second}
	days := []copilotDay{}
	for page := 1; page <= 20; page++ {
		url := fmt.Sprintf("https://api.github.com/orgs/%s/copilot/usage?per_page=100&page=%d", org, page)
		req, _ := http.NewRequest("GET", url, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/vnd.github+json")
		req.Header.Set("User-Agent", "meter-cli")
		resp, err := client.Do(req)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != 200 {
			body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
			resp.Body.Close()
			return nil, fmt.Errorf("GitHub API %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
		}
		var batch []copilotDay
		err = json.NewDecoder(resp.Body).Decode(&batch)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		days = append(days, batch...)
		if len(batch) < 100 {
			break
		}
	}
	if len(days) == 0 {
		return nil, fmt.Errorf("GitHub 返回空数据；确认组织已启用 Copilot 指标权限")
	}

	out := []model.Event{}
	for _, d := range days {
		if d.TotalLinesAccepted == 0 && d.TotalAcceptances == 0 {
			continue
		}
		// Copilot 只给接受行数，按每行约 12 token 估算，成本标为 estimated。
		tokens := d.TotalLinesAccepted * 12
		cost, _ := pricing.Cost("gpt-5.1", tokens/2, tokens/2, 0, 0)
		ts := model.ParseTime(d.Day)
		if ts.IsZero() {
			ts = time.Now()
		}
		project := ifEmpty(cfg.Team, "GitHub Copilot")
		out = append(out, model.Event{
			ID:         "copilot:" + org + ":" + d.Day,
			Time:       ts,
			Tool:       "copilot",
			Provider:   "openai",
			Model:      "gpt-5.1",
			Project:    project,
			SessionID:  "copilot-" + org + "-" + d.Day,
			Input:      tokens / 2,
			Output:     tokens / 2,
			CostUSD:    cost,
			Priced:     true,
			Category:   "补全",
			SourceFile: "github-api",
			CostBasis:  "estimated",
		})
	}
	return out, nil
}

func dirSize(dir string) int64 {
	var total int64
	_ = filepath.WalkDir(dir, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		if info, err := d.Info(); err == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}

func humanSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MB", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1f KB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%d B", n)
	}
}

func ifEmpty(s, fallback string) string {
	if strings.TrimSpace(s) == "" {
		return fallback
	}
	return s
}

func guardStatusText() string {
	p := filepath.Join(home(), ".claude", "settings.json")
	data, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	if strings.Contains(string(data), "meter guard") {
		return "已安装"
	}
	return ""
}

// demoActivity 给演示事件补上工具/文件/命令，让 stats、by-branch、cohort 有东西可算。
// 每 4 轮出现一次编辑，编辑之间夹一次命令，复现「改→跑→再改」的重试形态。
func demoActivity(rng *rand.Rand, project string, i int) (tools, files, bash []string) {
	switch i % 4 {
	case 0:
		tools = []string{"Read", "Grep"}
	case 1:
		tools = []string{"Edit"}
		files = []string{demoFile(project, i/4)}
	case 2:
		tools = []string{"Bash"}
		bash = []string{"go test ./..."}
	case 3:
		tools = []string{"Edit"}
		files = []string{demoFile(project, i/4)}
	}
	if rng.Intn(5) == 0 {
		tools = append(tools, "Read")
	}
	return tools, files, bash
}

func demoFile(project string, n int) string {
	base := strings.ReplaceAll(project, " ", "_")
	if idx := strings.Index(base, "/"); idx > 0 {
		base = base[:idx]
	}
	return base + "/internal/mod" + fmt.Sprint(n%7) + ".go"
}

func demoCWD(project string) string {
	return "E:/work/" + strings.ReplaceAll(project, " ", "-")
}

func demoBranch(rng *rand.Rand, i int) string {
	branches := []string{"main", "feat/checkout", "fix/parser", "feat/auth"}
	return branches[(i/9+rng.Intn(2))%len(branches)]
}
