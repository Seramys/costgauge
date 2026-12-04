package optimize

import (
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// 本文件移植 codeburn 的「复跑」口径：同一条建议在两次扫描之间是否在变好。
//
// codeburn 的语义（src/optimize.ts computeTrend / sessionTrend）：
//   - 最近 48 小时是「本期」，周期起点到 48 小时前是「基线」；
//   - 基线为空 → active（没有可比对象，不能说在变好）；
//   - 本期为 0 且有近期活动 → resolved（问题已经消失，整条建议不再报）；
//   - 本期密度 < 基线密度 × 0.5 → improving；
//   - 其余 → active。
//
// Meter 的 Finding.Trend 只保留 active / improving 两个值（与 codeburn 的
// Trend 联合类型一致）；resolved 不是一种展示状态，而是「不产生这条 finding」。

const (
	recentWindowHours      = 48
	defaultTrendPeriodDays = 30
	improvingThreshold     = 0.5
)

const (
	// TrendActive 表示问题仍在发生（含「没有基线可比」的新问题）。
	TrendActive = "active"
	// TrendImproving 表示最近 48 小时的发生密度已降到基线的一半以下。
	TrendImproving = "improving"
)

// computeTrend 是 codeburn computeTrend 的逐行移植。
func computeTrend(recentCount int, recentWindow time.Duration, baselineCount int, baselineWindow time.Duration, hasRecentActivity bool) string {
	if baselineCount == 0 {
		return TrendActive
	}
	if recentCount == 0 && hasRecentActivity {
		return "resolved"
	}
	if !hasRecentActivity {
		return TrendActive
	}
	baselineMs := float64(baselineWindow) / float64(time.Millisecond)
	if baselineMs < 1 {
		baselineMs = 1
	}
	recentMs := float64(recentWindow) / float64(time.Millisecond)
	if recentMs < 1 {
		recentMs = 1
	}
	baselineRate := float64(baselineCount) / baselineMs
	recentRate := float64(recentCount) / recentMs
	if recentRate < baselineRate*improvingThreshold {
		return TrendImproving
	}
	return TrendActive
}

// sessionTrend 用「本期 / 总数」反推基线数，再交给 computeTrend。
// periodStart 是扫描周期起点；hasRecentActivity 表示周期内最近 48 小时
// 是否还有调用（没有调用就无法证明问题消失）。
func sessionTrend(recentCount, totalCount int, periodStart, now time.Time, hasRecentActivity bool) string {
	baselineCount := totalCount - recentCount
	if periodStart.IsZero() {
		periodStart = now.AddDate(0, 0, -defaultTrendPeriodDays)
	}
	recentStart := now.Add(-recentWindowHours * time.Hour)
	baselineWindow := recentStart.Sub(periodStart)
	if baselineWindow < time.Millisecond {
		baselineWindow = time.Millisecond
	}
	return computeTrend(recentCount, recentWindowHours*time.Hour, baselineCount, baselineWindow, hasRecentActivity)
}

// isRecent 判断一条调用是否落在最近 48 小时窗口内。
// 时间缺失（零值）不算近期——和 codeburn 的 `NaN >= cutoff` 一致。
func isRecent(t, now time.Time) bool {
	if t.IsZero() {
		return false
	}
	return !t.Before(now.Add(-recentWindowHours * time.Hour))
}

// ---------------- 读取型 shell 命令 ----------------

// readOnlyBash 与 codeburn src/bash-utils.ts 的 READ_ONLY_BASH 一致：
// 只查看状态、不会改工作区的命令。
var readOnlyBash = map[string]bool{
	"rg": true, "grep": true, "egrep": true, "fgrep": true, "ag": true,
	"cat": true, "head": true, "tail": true, "less": true, "more": true,
	"ls": true, "find": true, "fd": true, "tree": true,
	"wc": true, "stat": true, "file": true, "du": true, "df": true,
	"which": true, "type": true, "pwd": true, "printenv": true, "env": true,
	"readlink": true, "realpath": true, "basename": true, "dirname": true,
	"jq": true, "diff": true,
}

// gitReadSubcommands 只含只读子命令；任何可能写入的子命令（branch/tag/
// stash/remote）都不在其中，避免把改动误读成读取。
var gitReadSubcommands = map[string]bool{
	"log": true, "diff": true, "status": true, "show": true, "blame": true,
	"grep": true, "shortlog": true, "describe": true, "rev-parse": true,
	"ls-files": true,
}

// commandPrefixes 是可以在真正命令前出现的包装命令（codeburn COMMAND_PREFIXES）。
var commandPrefixes = map[string]bool{
	"sudo": true, "doas": true, "npx": true, "bunx": true,
	"time": true, "nice": true, "nohup": true, "stdbuf": true, "rtk": true,
}

var (
	ansiPattern   = regexp.MustCompile("\x1b\\[[0-9;]*[A-Za-z]")
	quotedPattern = regexp.MustCompile(`"(?:\\.|[^"\\])*"|'(?:\\.|[^'\\])*'`)
	assignPattern = regexp.MustCompile(`^\w+=`)
)

// isReadShapedBashCommand 判断整条命令行（按 && ; | 切段）是否每一段都是
// 只读检查命令。只要有一段会写，整条就不算读取（`cat x && sed -i ...`）。
func isReadShapedBashCommand(raw string) bool {
	if strings.TrimSpace(raw) == "" {
		return false
	}
	stripped := ansiPattern.ReplaceAllString(raw, "")
	// 引号内的 && / ; / | 是数据，不是分隔符。
	masked := quotedPattern.ReplaceAllString(stripped, "''")
	sawCommand := false
	for _, segment := range regexp.MustCompile(`&&|;|\|`).Split(masked, -1) {
		trimmed := strings.TrimSpace(segment)
		if trimmed == "" {
			continue
		}
		tokens := strings.Fields(trimmed)
		i := 0
		for i < len(tokens) && (assignPattern.MatchString(tokens[i]) || commandPrefixes[commandBase(tokens[i])]) {
			i++
		}
		if i >= len(tokens) {
			continue
		}
		base := commandBase(tokens[i])
		if base == "" {
			continue
		}
		sawCommand = true
		if base == "git" {
			if i+1 >= len(tokens) || !gitReadSubcommands[tokens[i+1]] {
				return false
			}
			continue
		}
		if !readOnlyBash[base] {
			return false
		}
	}
	return sawCommand
}

// commandBase 取命令的 basename，兼容 Windows 的 .exe 后缀与反斜杠。
func commandBase(token string) string {
	t := strings.ReplaceAll(token, `\`, "/")
	base := filepath.Base(t)
	base = strings.TrimSuffix(strings.ToLower(base), ".exe")
	return base
}

// ---------------- 垃圾目录 ----------------

// junkDirs 与 codeburn JUNK_DIRS 一致。注意 codeburn 的正则里点号未转义
// （".git" 会匹配 "/xgit/"），这里按原文照搬，保持判定结果一致。
var junkDirs = []string{
	"node_modules", ".git", "dist", "build", "__pycache__", ".next",
	".nuxt", ".output", "coverage", ".cache", ".tsbuildinfo",
	".venv", "venv", ".svn", ".hg",
}

var junkPattern = regexp.MustCompile(`/(node_modules|.git|dist|build|__pycache__|.next|.nuxt|.output|coverage|.cache|.tsbuildinfo|.venv|venv|.svn|.hg)/`)

// isJunkPath 判断一个文件路径是否落在生成目录/依赖目录里。
func isJunkPath(p string) bool {
	norm := strings.ReplaceAll(p, `\`, "/")
	if !strings.HasPrefix(norm, "/") && !strings.Contains(norm, ":/") {
		norm = "/" + norm
	}
	return junkPattern.MatchString(norm)
}

// junkDirOf 返回路径命中的第一个垃圾目录名（与 codeburn 的 dirCounts 一致）。
func junkDirOf(p string) string {
	norm := strings.ReplaceAll(p, `\`, "/")
	if !strings.HasPrefix(norm, "/") && !strings.Contains(norm, ":/") {
		norm = "/" + norm
	}
	for _, d := range junkDirs {
		if strings.Contains(norm, "/"+d+"/") {
			return d
		}
	}
	return ""
}

// ---------------- 读取工具集合 ----------------

// isReadToolName 与 codeburn isReadTool 一致：只有真正的文件读取工具。
func isReadToolName(name string) bool {
	switch name {
	case "Read", "FileReadTool":
		return true
	}
	return false
}

// isRatioReadTool 是读:写比例检测用的读取集合（含检索工具）。
func isRatioReadTool(name string) bool {
	switch name {
	case "Read", "Grep", "Glob", "FileReadTool", "GrepTool", "GlobTool":
		return true
	}
	return false
}

// isRatioEditTool 是读:写比例检测用的编辑集合。故意不含 Write：
// 新建文件之前本来就没有东西可读，把 Write 算成「盲改」会冤枉写报告的
// 子代理（codeburn #941 的同一处修正）。
func isRatioEditTool(name string) bool {
	switch name {
	case "Edit", "FileEditTool", "NotebookEdit":
		return true
	}
	return false
}
