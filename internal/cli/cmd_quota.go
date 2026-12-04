package cli

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/quota"
	"github.com/meter-dev/meter/internal/render"
)

func cmdQuota(args []string) int {
	fs := flag.NewFlagSet("quota", flag.ContinueOnError)
	jsonOut := fs.Bool("json", false, "输出 JSON")
	only := fs.String("provider", "", "只看某个 provider")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	rows := quota.ReadAll()
	if *only != "" {
		filtered := rows[:0]
		for _, r := range rows {
			if strings.EqualFold(r.ID, *only) {
				filtered = append(filtered, r)
			}
		}
		rows = filtered
	}
	// 手工覆盖：~/.meter/quota.json 仍是最高优先级，用于接口拿不到的 provider。
	if extra, ok := loadQuotaFile(); ok {
		for i := range rows {
			if q, found := extra[rows[i].ID]; found {
				rows[i].Windows = []quota.Window{{Label: "配置额度", Percent: pctOf(q.Used, q.Limit), ResetsAt: q.ResetAt}}
				rows[i].Primary = &rows[i].Windows[0]
				rows[i].Connection = quota.ConnConnected
				rows[i].Available = true
				rows[i].Notes = append(rows[i].Notes, "来自 ~/.meter/quota.json")
			}
		}
	}

	if *jsonOut {
		printQuotaJSON(rows)
		return 0
	}
	fmt.Println("Quota · 各 provider 的实时额度窗口")
	fmt.Println()
	table := [][]string{}
	for _, r := range rows {
		mark := connectionMark(r.Connection)
		plan := ifEmpty(r.PlanLabel, "—")
		windows := "—"
		if len(r.Windows) > 0 {
			parts := []string{}
			for _, w := range r.Windows {
				part := fmt.Sprintf("%s %.0f%%", w.Label, w.Percent)
				if w.Source == quota.SourceDerived {
					part += "（推算）"
				}
				if mark := paceMark(w.Pace); mark != "" {
					part += " · " + mark
				}
				parts = append(parts, part)
			}
			windows = strings.Join(parts, " · ")
		}
		note := strings.Join(r.Notes, "；")
		if r.Error != "" {
			if note != "" {
				note += "；"
			}
			note += r.Error
		}
		table = append(table, []string{r.Name, mark, plan, windows, note})
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "Provider"}, {Name: "状态"}, {Name: "计划"}, {Name: "窗口"}, {Name: "说明"},
	}, table)
	fmt.Println("\n未登录的 provider 显示为 disconnected，不会报错。")
	fmt.Println("读不到窗口时，可在 ~/.meter/quota.json 写 {\"claude\":{\"used\":42,\"limit\":100,\"resetAt\":\"2026-11-21T09:00:00+08:00\"}} 手工覆盖。")
	return 0
}

// paceMark 是窗口旁的节奏提示：按当前速度比应有的进度快/慢多少，
// 以及（长窗口才有的）预计用完时刻。差异不到 1 个百分点就不说。
func paceMark(p *quota.Pace) string {
	if p == nil {
		return ""
	}
	parts := []string{}
	if math.Abs(p.DeltaFraction) >= 0.01 {
		if p.DeltaFraction > 0 {
			parts = append(parts, fmt.Sprintf("超前 %.0f%%", p.DeltaFraction*100))
		} else {
			parts = append(parts, fmt.Sprintf("落后 %.0f%%", -p.DeltaFraction*100))
		}
	}
	if !p.ExhaustsAt.IsZero() {
		parts = append(parts, "预计 "+p.ExhaustsAt.Local().Format("01-02 15:04")+" 用完")
	}
	return strings.Join(parts, "，")
}

func connectionMark(c string) string {
	switch c {
	case quota.ConnConnected:
		return "✓"
	case quota.ConnDisconnected:
		return "○"
	case quota.ConnAccessDenied:
		return "⊘"
	case quota.ConnTerminalFailure:
		return "✗"
	case quota.ConnTransientFailure:
		return "!"
	}
	return "?"
}

func pctOf(used, limit float64) float64 {
	if limit <= 0 {
		return 0
	}
	p := used / limit * 100
	if p < 0 {
		return 0
	}
	if p > 100 {
		return 100
	}
	return p
}

// paceJSON 是窗口节奏推算的 JSON 形态，字段名与 codeburn 的 QuotaPace 一致。
type paceJSON struct {
	ExpectedFraction float64 `json:"expectedFraction"`
	DeltaFraction    float64 `json:"deltaFraction"`
	ProjectedAtReset float64 `json:"projectedAtReset"`
	ExhaustsAt       string  `json:"exhaustsAt,omitempty"`
}

// printQuotaJSON 输出与 codeburn 对齐的结构，便于状态栏 / tray 轮询。
func printQuotaJSON(rows []quota.Provider) {
	type win struct {
		Label         string    `json:"label"`
		Kind          string    `json:"kind,omitempty"`
		Source        string    `json:"source,omitempty"`
		UsedPct       float64   `json:"usedPct"`
		ResetsAt      string    `json:"resetsAt,omitempty"`
		WindowSeconds int64     `json:"windowSeconds,omitempty"`
		Pace          *paceJSON `json:"pace,omitempty"`
	}
	type prov struct {
		ID           string   `json:"id"`
		Name         string   `json:"name"`
		Available    bool     `json:"available"`
		Connection   string   `json:"connection"`
		Plan         string   `json:"plan,omitempty"`
		Windows      []win    `json:"windows"`
		Notes        []string `json:"notes,omitempty"`
		Error        string   `json:"error,omitempty"`
		LoginExpired bool     `json:"loginExpired,omitempty"`
	}
	out := make([]prov, 0, len(rows))
	for _, r := range rows {
		p := prov{
			ID: r.ID, Name: r.Name, Available: r.Available, Connection: r.Connection,
			Plan: r.PlanLabel, Notes: r.Notes, Error: r.Error, LoginExpired: r.LoginExpired,
			Windows: []win{},
		}
		for _, w := range r.Windows {
			item := win{
				Label: w.Label, Kind: w.Kind, Source: w.Source,
				UsedPct: w.Percent, WindowSeconds: w.WindowSeconds,
			}
			if !w.ResetsAt.IsZero() {
				item.ResetsAt = w.ResetsAt.UTC().Format(time.RFC3339)
			}
			if w.Pace != nil {
				item.Pace = &paceJSON{
					ExpectedFraction: w.Pace.ExpectedFraction,
					DeltaFraction:    w.Pace.DeltaFraction,
					ProjectedAtReset: w.Pace.ProjectedAtReset,
				}
				if !w.Pace.ExhaustsAt.IsZero() {
					item.Pace.ExhaustsAt = w.Pace.ExhaustsAt.UTC().Format(time.RFC3339)
				}
			}
			p.Windows = append(p.Windows, item)
		}
		out = append(out, p)
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(map[string]any{"providers": out})
}

type quotaEntry struct {
	Used    float64   `json:"used"`
	Limit   float64   `json:"limit"`
	ResetAt time.Time `json:"resetAt"`
}

func loadQuotaFile() (map[string]quotaEntry, bool) {
	p := filepath.Join(config.Dir(), "quota.json")
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	var m map[string]quotaEntry
	if json.Unmarshal(data, &m) != nil {
		return nil, false
	}
	return m, true
}
