// Package guard 实现会话级护栏：软上限提醒、硬上限阻断、循环检测、
// 重试检测、checkpoint 提示、单会话放行与状态栏成本。
//
// 与团队策略引擎（internal/policy）互补：策略管「哪些动作允许」，
// 这里管「这条会话还能花多少、是不是在原地打转」。
package guard

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/model"
)

// State 是一条会话的护栏状态。只存指纹与计数，不存命令正文。
type State struct {
	SessionID string    `json:"sessionId"`
	StartedAt time.Time `json:"startedAt"`
	UpdatedAt time.Time `json:"updatedAt"`
	// CostUSD 是本会话已花金额（由事件聚合回填，不在此累加）。
	CostUSD float64 `json:"costUsd"`
	// SoftWarnedAt 记录软上限提醒时间，保证一条会话只提醒一次。
	SoftWarnedAt time.Time `json:"softWarnedAt,omitempty"`
	// LastTool / LastInputHash 用于循环检测。
	LastTool      string `json:"lastTool,omitempty"`
	LastInputHash string `json:"lastInputHash,omitempty"`
	Streak        int    `json:"streak"`
	// RetryKey / RetryCount 用于同命令反复失败的重试检测。
	RetryKey   string `json:"retryKey,omitempty"`
	RetryCount int    `json:"retryCount,omitempty"`
	// AllowUntil 是 guard allow 的放行截止时间。
	AllowUntil time.Time `json:"allowUntil,omitempty"`
	// Checkpointed 标记已经提示过 checkpoint。
	Checkpointed bool `json:"checkpointed,omitempty"`
}

// Decision 是护栏给出的结论。
type Decision struct {
	Block  bool
	Reason string
	// Warn 是给用户看的提示（不阻断）。
	Warn string
	// Statusline 是状态栏文本。
	Statusline string
}

// Config 是护栏的阈值，从 config.Guard 取，零值回落到顶层 GuardWarn/GuardStop。
func thresholds(cfg *config.Config) config.GuardConfig {
	g := cfg.Guard
	if g.SoftCapUSD <= 0 {
		g.SoftCapUSD = cfg.GuardWarn
	}
	if g.HardCapUSD <= 0 {
		g.HardCapUSD = cfg.GuardStop
	}
	if g.CheckpointUSD <= 0 {
		g.CheckpointUSD = 3
	}
	if g.LoopWarn <= 0 {
		g.LoopWarn = 4
	}
	if g.LoopStop <= 0 {
		g.LoopStop = 8
	}
	if g.RetryWarn <= 0 {
		g.RetryWarn = 3
	}
	if g.RetryStop <= 0 {
		g.RetryStop = 5
	}
	return g
}

// dir 是护栏状态目录。
func dir() string { return filepath.Join(config.Dir(), "guard") }

func statePath(sessionID string) string {
	name := sessionID
	if name == "" {
		name = "default"
	}
	sum := sha1.Sum([]byte(name))
	return filepath.Join(dir(), "session-"+hex.EncodeToString(sum[:8])+".json")
}

// Load 读取会话状态；不存在时返回空状态。
func Load(sessionID string) State {
	var s State
	data, err := os.ReadFile(statePath(sessionID))
	if err != nil {
		return State{SessionID: sessionID, StartedAt: time.Now()}
	}
	if json.Unmarshal(data, &s) != nil {
		return State{SessionID: sessionID, StartedAt: time.Now()}
	}
	s.SessionID = sessionID
	return s
}

// Save 原子写入会话状态。
func Save(s State) error {
	if err := os.MkdirAll(dir(), 0o700); err != nil {
		return err
	}
	s.UpdatedAt = time.Now()
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	p := statePath(s.SessionID)
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// Prune 清理 3 天没更新的会话状态。
func Prune() {
	entries, err := os.ReadDir(dir())
	if err != nil {
		return
	}
	cutoff := time.Now().AddDate(0, 0, -3)
	for _, e := range entries {
		if e.IsDir() || !strings.HasPrefix(e.Name(), "session-") {
			continue
		}
		info, err := e.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		_ = os.Remove(filepath.Join(dir(), e.Name()))
	}
}

// SessionCost 汇总某条会话已经花掉的钱。
func SessionCost(events []model.Event, sessionID string) float64 {
	if sessionID == "" {
		return 0
	}
	total := 0.0
	for _, e := range events {
		if e.SessionID == sessionID {
			total += e.CostUSD
		}
	}
	return total
}

// Check 在 PreToolUse 时执行一次护栏判定，并更新会话状态。
func Check(cfg *config.Config, events []model.Event, sessionID, toolName string, toolInput map[string]any, now time.Time) (Decision, State) {
	th := thresholds(cfg)
	st := Load(sessionID)
	cost := SessionCost(events, sessionID)
	st.CostUSD = cost
	var d Decision

	// guard allow：对本会话解除全部三种停止（硬上限、循环、重试），
	// 软上限提醒同样不再触发。这是「我有意在轮询 CI」时的逃生门。
	allowed := !st.AllowUntil.IsZero() && now.Before(st.AllowUntil)

	// 1) 硬上限：停会话。
	hard := th.HardCapUSD
	if allowed {
		hard = 0
	}
	if hard > 0 && cost >= hard {
		st.LastTool, st.Streak = toolName, 0
		_ = Save(st)
		d.Block = true
		d.Reason = fmt.Sprintf("Meter Guard：本条会话已花 $%.2f，达到硬上限 $%.2f。运行 `meter guard allow` 可放行本条会话，或 /clear 开新会话。", cost, hard)
		return d, st
	}

	// 2) 循环检测：同工具 + 同入参连续 N 次。
	fp := fingerprint(toolName, toolInput)
	if st.LastTool == toolName && st.LastInputHash == fp {
		st.Streak++
	} else {
		st.Streak = 1
	}
	st.LastTool, st.LastInputHash = toolName, fp

	if !allowed && th.LoopStop > 0 && st.Streak >= th.LoopStop {
		_ = Save(st)
		d.Block = true
		d.Reason = fmt.Sprintf("Meter Guard：%s 用相同入参连续调用 %d 次，判定为循环。换一种做法，或说明为什么需要重复。", toolName, st.Streak)
		return d, st
	}

	// 3) 重试检测：同一条 bash 命令反复出现（工具报错后重试的典型形态）。
	if toolName == "Bash" {
		cmd, _ := toolInput["command"].(string)
		key := fingerprint("bash", map[string]any{"command": cmd})
		if st.RetryKey == key {
			st.RetryCount++
		} else {
			st.RetryKey, st.RetryCount = key, 1
		}
		if !allowed && th.RetryStop > 0 && st.RetryCount >= th.RetryStop {
			_ = Save(st)
			d.Block = true
			d.Reason = fmt.Sprintf("Meter Guard：同一条命令已执行 %d 次。先读报错原因再重试，别反复撞同一堵墙。", st.RetryCount)
			return d, st
		}
		if th.RetryWarn > 0 && st.RetryCount == th.RetryWarn {
			d.Warn = fmt.Sprintf("同一条命令第 %d 次执行，确认上次失败原因已排除。", st.RetryCount)
		}
	}

	// 4) 软上限：一条会话只提醒一次。
	if th.SoftCapUSD > 0 && cost >= th.SoftCapUSD && st.SoftWarnedAt.IsZero() && !allowed {
		st.SoftWarnedAt = now
		d.Warn = fmt.Sprintf("本条会话已花 $%.2f，超过软上限 $%.2f。", cost, th.SoftCapUSD)
	}

	if th.Statusline {
		d.Statusline = fmt.Sprintf("$%.2f/%s", cost, moneyShort(th.HardCapUSD))
	}
	_ = Save(st)
	return d, st
}

// Checkpoint 在会话结束时判断是否值得提示「重开」。
func Checkpoint(cfg *config.Config, events []model.Event, sessionID string, now time.Time) string {
	th := thresholds(cfg)
	if th.CheckpointUSD <= 0 {
		return ""
	}
	st := Load(sessionID)
	if st.Checkpointed {
		return ""
	}
	var cost float64
	var edits, commits int
	last := time.Time{}
	for _, e := range events {
		if e.SessionID != sessionID {
			continue
		}
		cost += e.CostUSD
		if e.Time.After(last) {
			last = e.Time
		}
		for _, t := range e.Tools {
			switch t {
			case "Edit", "Write", "MultiEdit", "NotebookEdit", "apply_patch":
				edits++
			}
		}
		for _, b := range e.Bash {
			if strings.Contains(b, "git commit") || strings.Contains(b, "git push") || strings.Contains(b, "gh pr") {
				commits++
			}
		}
	}
	if cost < th.CheckpointUSD {
		return ""
	}
	// 只有「花了钱但没落地」才提示重开；有编辑或提交说明这钱花得值。
	if edits > 0 || commits > 0 {
		return ""
	}
	st.Checkpointed = true
	_ = Save(st)
	msg := fmt.Sprintf("本条会话花了 $%.2f 但没有编辑或提交。若目标已完成，建议 /clear 开新会话，避免继续为旧上下文付费。", cost)
	_ = last
	return msg
}

// Allow 放行当前会话一段时间。
func Allow(sessionID string, d time.Duration, now time.Time) error {
	st := Load(sessionID)
	st.AllowUntil = now.Add(d)
	return Save(st)
}

// Statusline 生成状态栏文本：会话成本 / 今日成本 / 额度。
func Statusline(events []model.Event, sessionID string, now time.Time) string {
	dayStart := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	var today float64
	for _, e := range events {
		if !e.Time.Before(dayStart) {
			today += e.CostUSD
		}
	}
	session := SessionCost(events, sessionID)
	return fmt.Sprintf("meter $%.2f 会话 · $%.2f 今日", session, today)
}

// fingerprint 对工具入参取稳定指纹。不落盘原文，只存 hash。
func fingerprint(toolName string, input map[string]any) string {
	keys := make([]string, 0, len(input))
	for k := range input {
		keys = append(keys, k)
	}
	// 排序保证同一入参得到同一指纹。
	for i := 0; i < len(keys); i++ {
		for j := i + 1; j < len(keys); j++ {
			if keys[j] < keys[i] {
				keys[i], keys[j] = keys[j], keys[i]
			}
		}
	}
	var sb strings.Builder
	sb.WriteString(toolName)
	for _, k := range keys {
		sb.WriteString("|")
		sb.WriteString(k)
		sb.WriteString("=")
		switch v := input[k].(type) {
		case string:
			sb.WriteString(v)
		default:
			b, _ := json.Marshal(v)
			sb.Write(b)
		}
	}
	sum := sha1.Sum([]byte(sb.String()))
	return hex.EncodeToString(sum[:12])
}

func moneyShort(v float64) string {
	if v <= 0 {
		return "—"
	}
	if v == float64(int64(v)) {
		return fmt.Sprintf("$%.0f", v)
	}
	return fmt.Sprintf("$%.1f", v)
}
