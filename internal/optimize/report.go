package optimize

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

// Build 执行一次完整扫描并生成报告（纯读，不写任何文件）。
//
// window 是周期长度，PeriodStart 由 now−window 推出；复跑趋势用它划基线。
func Build(events []model.Event, setup Setup, skillUsage map[string]int, period string, window time.Duration, now time.Time) Report {
	periodStart := time.Time{}
	if window > 0 {
		periodStart = now.Add(-window)
	}
	dirs := map[string]bool{}
	for _, e := range events {
		if e.CWD != "" {
			dirs[e.CWD] = true
		}
	}
	projectDirs := make([]string, 0, len(dirs))
	for d := range dirs {
		projectDirs = append(projectDirs, d)
	}
	sort.Strings(projectDirs)

	findings := Detectors(Input{
		Events:      events,
		Setup:       setup,
		ProjectDirs: projectDirs,
		SkillUsage:  skillUsage,
		Now:         now,
		PeriodStart: periodStart,
		Window:      window,
	})
	return Report{
		Generated: now,
		Period:    period,
		Health:    HealthFromFindings(findings),
		Findings:  findings,
		Scanned: ScanInfo{
			MCP:      len(setup.MCP),
			Skills:   len(setup.Skills),
			Agents:   len(setup.Agents),
			Commands: len(setup.Commands),
			ClaudeMD: len(setup.ClaudeMDs),
			Settings: len(setup.Settings),
			Sessions: countSessions(events),
			Notes:    setup.Notes,
		},
	}
}

// ScanInfo 是本次扫描覆盖到的配置规模。
type ScanInfo struct {
	MCP      int      `json:"mcpServers"`
	Skills   int      `json:"skills"`
	Agents   int      `json:"agents"`
	Commands int      `json:"commands"`
	ClaudeMD int      `json:"claudeMdFiles"`
	Settings int      `json:"settingsFiles"`
	Sessions int      `json:"sessions"`
	Notes    []string `json:"notes,omitempty"`
}

func countSessions(events []model.Event) int {
	seen := map[string]bool{}
	for _, e := range events {
		seen[e.SessionID] = true
	}
	return len(seen)
}

// LoadSkillUsage 读取 ~/.claude.json 里的 skillUsage 计数。
func LoadSkillUsage(home string) map[string]int {
	out := map[string]int{}
	data, err := os.ReadFile(filepath.Join(home, ".claude.json"))
	if err != nil {
		return out
	}
	var doc struct {
		SkillUsage map[string]any `json:"skillUsage"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return out
	}
	for name, v := range doc.SkillUsage {
		switch n := v.(type) {
		case float64:
			out[name] = int(n)
		case map[string]any:
			if c, ok := n["count"].(float64); ok {
				out[name] = int(c)
			}
		}
	}
	return out
}
