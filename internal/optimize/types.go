// Package optimize 实现个人成本治理的闭环：扫描会话与配置 → 检测浪费 →
// 三分类（fix / nudge / keep）→ A–F 健康分 → 可执行计划 → 落盘与回滚。
//
// 设计原则与 codeburn 对齐：
//   - 扫描阶段绝不写文件，只有 Apply 才写；
//   - 每条建议标注 basis（measured / estimated），不能把模型估算说成实测；
//   - fix 只有在能构造出确定性的文件改动时才算 fix，否则降级为 nudge。
package optimize

import "time"

// Class 是建议的处置类别。
type Class string

const (
	// ClassFix 表示 Meter 可以直接替你改掉（optimize --apply）。
	ClassFix Class = "fix"
	// ClassNudge 表示这是习惯问题，没有文件可改，只能提示怎么用下一次会话。
	ClassNudge Class = "nudge"
	// ClassKeep 表示仅供参考，这笔钱可能花得值。
	ClassKeep Class = "keep"
)

// Impact 是影响档位，决定健康分扣分。
type Impact string

const (
	ImpactHigh   Impact = "high"
	ImpactMedium Impact = "medium"
	ImpactLow    Impact = "low"
)

// Basis 是节省额的来源口径。
type Basis string

const (
	// BasisMeasured 是 provider 自己计数的 token，可直接核对。
	BasisMeasured Basis = "measured"
	// BasisEstimated 来自模型/启发式（按行数、schema 大小、平均读尺寸推算）。
	BasisEstimated Basis = "estimated"
)

// EditKind 是可执行改动的类型。
type EditKind string

const (
	EditRemoveMCPServer EditKind = "remove-mcp-server"
	EditArchiveFile     EditKind = "archive-file"
	EditAppendBlock     EditKind = "append-block"
	EditSetSetting      EditKind = "set-setting"
	// EditMoveMCPServer 把一个 server 条目从一个配置文件搬到另一个
	// （全局 → 项目的 .mcp.json），两边都可回滚。
	EditMoveMCPServer EditKind = "move-mcp-server"
)

// Edit 是一处确定性的文件改动。Apply 前会记录原文件内容用于回滚。
type Edit struct {
	Kind EditKind `json:"kind"`
	// Path 是要改的文件。
	Path string `json:"path"`
	// Key 用于 remove-mcp-server（server 名）和 set-setting（点分路径）。
	Key string `json:"key,omitempty"`
	// Value 用于 set-setting。
	Value any `json:"value,omitempty"`
	// Block 用于 append-block：带 marker 的文本块，重复 apply 不会重复追加。
	Block string `json:"block,omitempty"`
	// Marker 是幂等标记（如 "meter:optimize:read-edit-ratio"）。
	Marker string `json:"marker,omitempty"`
	// MoveTo 用于 archive-file 的目标目录。
	MoveTo string `json:"moveTo,omitempty"`
	// Note 给人看的说明。
	Note string `json:"note,omitempty"`
}

// Plan 是一条 fix 的完整改动清单。空 Plan 表示不可自动执行。
type Plan struct {
	Summary string `json:"summary"`
	Edits   []Edit `json:"edits"`
}

// Finding 是一条优化发现。
type Finding struct {
	ID      string `json:"id"`
	Class   Class  `json:"class"`
	Impact  Impact `json:"impact"`
	Basis   Basis  `json:"basis"`
	Title   string `json:"title"`
	Desc    string `json:"desc"`
	SaveUSD float64 `json:"saveUsd"`
	// SaveTokens 是 30 天窗口内的 token 节省估算。
	SaveTokens int64 `json:"saveTokens"`
	// Trend 是复跑结论：active（仍在发生）或 improving（最近 48 小时密度
	// 已降到基线一半以下）。resolved 不落在这里——问题消失时整条 finding
	// 不产生。与 codeburn 的 trend 字段同义。
	Trend   string   `json:"trend,omitempty"`
	Command string   `json:"command,omitempty"`
	Evidence   []string `json:"evidence,omitempty"`
	Plan       *Plan    `json:"plan,omitempty"`
}

// Health 是 A–F 配置健康分。
type Health struct {
	Score   int    `json:"score"`
	Grade   string `json:"grade"`
	Penalty int    `json:"penalty"`
}

// HealthFromFindings 按 codeburn 规则算分：100 起扣，high 15 / medium 7 / low 3，
// 总扣分上限 80。
//
// 与 codeburn computeHealth 完全一致：每条 finding 各扣一次，不按检测器族去重。
// 早期版本按族去重，会让「10 条会话各自上下文过重」和「1 条」同分，
// 和 codeburn 的健康分不可比。
func HealthFromFindings(findings []Finding) Health {
	penalty := 0
	for _, f := range findings {
		switch f.Impact {
		case ImpactHigh:
			penalty += 15
		case ImpactMedium:
			penalty += 7
		case ImpactLow:
			penalty += 3
		}
	}
	if penalty > 80 {
		penalty = 80
	}
	score := 100 - penalty
	if score < 0 {
		score = 0
	}
	return Health{Score: score, Grade: GradeFor(score), Penalty: penalty}
}

// GradeFor 把分数映射到 A–F。
func GradeFor(score int) string {
	switch {
	case score >= 90:
		return "A"
	case score >= 75:
		return "B"
	case score >= 55:
		return "C"
	case score >= 30:
		return "D"
	default:
		return "F"
	}
}

// Report 是一次 optimize 扫描的结果。
type Report struct {
	Generated time.Time `json:"generated"`
	Period    string    `json:"period"`
	Health    Health    `json:"health"`
	Findings  []Finding `json:"findings"`
	Scanned   ScanInfo  `json:"scanned"`
	// Applied 是仍在生效的已应用修复的复核结果（apply 后每次扫描回填）。
	Applied []AppliedCheck `json:"appliedFixes,omitempty"`
}

// Summary 汇总 fix/nudge/keep 与 measured/estimated 的节省。
type Summary struct {
	Findings         int     `json:"findings"`
	Fix              int     `json:"fix"`
	Nudge            int     `json:"nudge"`
	Keep             int     `json:"keep"`
	PotentialSaveUSD float64 `json:"potentialSavingsCostUsd"`
	MeasuredSaveUSD  float64 `json:"measuredSavingsUSD"`
	EstimatedSaveUSD float64 `json:"estimatedSavingsUSD"`
}

// Summarize 统计报告。
func (r Report) Summarize() Summary {
	s := Summary{Findings: len(r.Findings)}
	for _, f := range r.Findings {
		switch f.Class {
		case ClassFix:
			s.Fix++
		case ClassNudge:
			s.Nudge++
		case ClassKeep:
			s.Keep++
		}
		s.PotentialSaveUSD += f.SaveUSD
		if f.Basis == BasisMeasured {
			s.MeasuredSaveUSD += f.SaveUSD
		} else {
			s.EstimatedSaveUSD += f.SaveUSD
		}
	}
	return s
}

// AppliedCheck 是一条已应用修复的复核结论。
type AppliedCheck struct {
	ActionID  string `json:"actionId"`
	FindingID string `json:"findingId"`
	AppliedAt time.Time `json:"appliedAt"`
	EstUSD    float64 `json:"estUsd"`
	// Verdict: worked | partial | no-effect | measuring
	Verdict string `json:"verdict"`
	Detail  string `json:"detail,omitempty"`
}
