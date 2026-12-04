package export

import (
	"encoding/csv"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/meter-dev/meter/internal/currency"
)

// MarkerName 是导出文件夹的标记文件。有它的文件夹可被清空重写。
const MarkerName = ".meter-export"

// WriteCSVFolder 把导出写成文件夹（每张表一个文件）。
// 安全规则与 codeburn 一致：目标若已存在且不是本工具创建的（无标记文件），拒绝写入。
func WriteCSVFolder(rep Report, dir string) error {
	if info, err := os.Stat(dir); err == nil {
		if !info.IsDir() {
			return fmt.Errorf("目标已存在且不是文件夹：%s", dir)
		}
		entries, _ := os.ReadDir(dir)
		hasMarker := false
		for _, e := range entries {
			if e.Name() == MarkerName {
				hasMarker = true
				break
			}
		}
		if !hasMarker && len(entries) > 0 {
			return fmt.Errorf("目标文件夹不是 Meter 创建的（缺少 %s 标记），拒绝覆盖：%s", MarkerName, dir)
		}
		// 有标记：清空后重写。
		for _, e := range entries {
			if e.Name() == MarkerName {
				continue
			}
			_ = os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	} else if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, MarkerName), nil, 0o644); err != nil {
		return err
	}

	code := rep.Currency.Code
	money := func(name string) string { return fmt.Sprintf("%s (%s)", name, code) }

	if err := writeTable(dir, "summary.csv",
		[]string{"Period", money("Cost"), money("Saved"), "API Calls", "Sessions", "Projects"},
		func(w *csv.Writer) {
			for _, s := range rep.Summary {
				_ = w.Write([]string{s.Period, num(s.Cost), num(s.Saved), itoa(s.APICalls), itoa(s.Sessions), itoa(s.Projects)})
			}
		}); err != nil {
		return err
	}

	if err := writeTable(dir, "daily.csv",
		[]string{"Period", "Date", money("Cost"), money("Saved"), "API Calls", "Sessions", "Input Tokens", "Output Tokens", "Cache Read Tokens", "Cache Write Tokens"},
		func(w *csv.Writer) {
			for _, p := range rep.Periods {
				for _, d := range p.Daily {
					_ = w.Write([]string{p.Label, d.Date, num(d.Cost), num(d.Saved), itoa(d.APICalls), itoa(d.Sessions),
						i64(d.InputTokens), i64(d.OutputTokens), i64(d.CacheReadTokens), i64(d.CacheWriteTokens)})
				}
			}
		}); err != nil {
		return err
	}

	if err := writeTable(dir, "activity.csv",
		[]string{"Period", "Activity", money("Cost"), "Share (%)", "Turns"},
		func(w *csv.Writer) {
			for _, p := range rep.Periods {
				for _, a := range p.Activity {
					_ = w.Write([]string{p.Label, a.Activity, num(a.Cost), num(a.Share), itoa(a.Turns)})
				}
			}
		}); err != nil {
		return err
	}

	if err := writeTable(dir, "models.csv",
		[]string{"Period", "Model", money("Cost"), money("Saved"), "Share (%)", "API Calls", "Edit Turns", "One-Shot Rate (%)", "Retries per Edit", money("Cost per Edit"), "Input Tokens", "Output Tokens", "Cache Read Tokens", "Cache Write Tokens"},
		func(w *csv.Writer) {
			for _, p := range rep.Periods {
				for _, m := range p.Models {
					_ = w.Write([]string{p.Label, m.Model, num(m.Cost), num(m.Saved), num(m.Share), itoa(m.APICalls), itoa(m.EditTurns),
						optF(m.OneShotRate), optF(m.RetriesPerEdit), optF(m.CostPerEdit),
						i64(m.InputTokens), i64(m.OutputTokens), i64(m.CacheReadTokens), i64(m.CacheWriteTokens)})
				}
			}
		}); err != nil {
		return err
	}

	if err := writeTable(dir, "projects.csv",
		[]string{"Project", money("Cost"), money("Saved"), money("Avg per Session"), "Share (%)", "API Calls", "Sessions"},
		func(w *csv.Writer) {
			for _, p := range rep.Projects {
				_ = w.Write([]string{safeText(p.Project), num(p.Cost), num(p.Saved), optF(p.AvgPerSession), num(p.Share), itoa(p.APICalls), itoa(p.Sessions)})
			}
		}); err != nil {
		return err
	}

	if err := writeTable(dir, "sessions.csv",
		[]string{"Project", "Session ID", "Started At", money("Cost"), money("Saved"), "API Calls", "Turns", "subagentType", "model", "retained"},
		func(w *csv.Writer) {
			for _, s := range rep.Sessions {
				_ = w.Write([]string{safeText(s.Project), s.SessionID, s.StartedAt, num(s.Cost), num(s.Saved),
					itoa(s.APICalls), itoa(s.Turns), s.SubagentType, s.Model, boolStr(s.Retained)})
			}
		}); err != nil {
		return err
	}

	// listCost 与 identity 只在确有数据时成列，与 codeburn 一致。
	hasList, hasIdentity := false, false
	for _, r := range rep.Records {
		if r.ListCost > 0 {
			hasList = true
		}
		if r.Identity != "" {
			hasIdentity = true
		}
	}
	recordHeader := []string{"project", "sessionId", "timestamp", "category", "provider", "subagentType", "model",
		"inputTokens", "outputTokens", "reasoningTokens", "cacheWriteTokens", "cacheReadTokens",
		"cost", "savings", "costBasis", "supplementary", "estimated", "unpriced", "retained"}
	if hasList {
		recordHeader = append(recordHeader, "listCost")
	}
	if hasIdentity {
		recordHeader = append(recordHeader, "identity")
	}
	if err := writeTable(dir, "records.csv", recordHeader,
		func(w *csv.Writer) {
			for _, r := range rep.Records {
				row := []string{safeText(r.Project), r.SessionID, r.Timestamp, r.Category, r.Provider, r.SubagentType, r.Model,
					i64(r.InputTokens), i64(r.OutputTokens), i64(r.ReasoningTokens), i64(r.CacheWriteTokens), i64(r.CacheReadTokens),
					num(r.Cost), num(r.Savings), r.CostBasis, boolStr(r.Supplementary), boolStr(r.Estimated), boolStr(r.Unpriced), boolStr(r.Retained)}
				if hasList {
					row = append(row, num(r.ListCost))
				}
				if hasIdentity {
					row = append(row, safeText(r.Identity))
				}
				_ = w.Write(row)
			}
		}); err != nil {
		return err
	}

	if err := writeTable(dir, "tools.csv",
		[]string{"Tool", "Calls", "Share (%)"},
		func(w *csv.Writer) {
			for _, t := range rep.Tools {
				_ = w.Write([]string{safeText(t.Tool), itoa(t.Calls), num(t.Share)})
			}
		}); err != nil {
		return err
	}

	if err := writeTable(dir, "mcp.csv",
		[]string{"Server", "Calls", "Share (%)"},
		func(w *csv.Writer) {
			for _, m := range rep.MCP {
				_ = w.Write([]string{safeText(m.Server), itoa(m.Calls), num(m.Share)})
			}
		}); err != nil {
		return err
	}

	if err := writeTable(dir, "shell-commands.csv",
		[]string{"Command", "Calls", "Share (%)"},
		func(w *csv.Writer) {
			for _, s := range rep.ShellCommands {
				_ = w.Write([]string{safeText(s.Command), itoa(s.Calls), num(s.Share)})
			}
		}); err != nil {
		return err
	}

	return writeReadme(rep, dir)
}

func writeTable(dir, name string, header []string, fill func(*csv.Writer)) error {
	f, err := os.Create(filepath.Join(dir, name))
	if err != nil {
		return err
	}
	defer f.Close()
	w := csv.NewWriter(f)
	_ = w.Write(header)
	fill(w)
	w.Flush()
	return w.Error()
}

func writeReadme(rep Report, dir string) error {
	var b strings.Builder
	b.WriteString("Meter export\n\n")
	b.WriteString("Currency: " + rep.Currency.Code + " (1 USD = " + strconv.FormatFloat(rep.Currency.Rate, 'f', 6, 64) + " " + rep.Currency.Code + ")\n")
	b.WriteString("Generated: " + rep.Generated + "\n\n")
	b.WriteString("Files\n")
	b.WriteString("  summary.csv          totals for every period\n")
	b.WriteString("  daily.csv            one row per local day, all periods\n")
	b.WriteString("  activity.csv         spend by kind of work, all periods\n")
	b.WriteString("  models.csv           spend by model, all periods\n")
	b.WriteString("  projects.csv         the 30-day (or custom-range) period\n")
	b.WriteString("  sessions.csv         the 30-day (or custom-range) period\n")
	b.WriteString("  records.csv          the raw ledger, one row per API call\n")
	b.WriteString("  tools.csv            tool calls\n")
	b.WriteString("  mcp.csv              MCP server calls\n")
	b.WriteString("  shell-commands.csv   shell commands run by the agent\n\n")
	b.WriteString("Periods: ")
	labels := []string{}
	for _, p := range rep.Periods {
		labels = append(labels, p.Label)
	}
	b.WriteString(strings.Join(labels, ", "))
	b.WriteString("\n\nCost basis: recorded | calculated | estimated | included | unpriced.\n")
	b.WriteString("Privacy: counts, costs, timestamps, model/project/session names and tool names only —\n")
	b.WriteString("no prompts, replies, code or file contents.\n")
	return os.WriteFile(filepath.Join(dir, "README.txt"), []byte(b.String()), 0o644)
}

// safeText 防止表格软件把文本当公式执行。
func safeText(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

// num 输出最多 8 位小数、不用指数。
func num(v float64) string {
	return strconv.FormatFloat(v, 'f', -1, 64)
}

func itoa(v int) string { return strconv.Itoa(v) }
func i64(v int64) string { return strconv.FormatInt(v, 10) }

func optF(v *float64) string {
	if v == nil {
		return ""
	}
	return num(currency.RoundAt(*v, 2))
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
