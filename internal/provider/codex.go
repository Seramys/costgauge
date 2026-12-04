package provider

import (
	"bufio"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/store"
	"github.com/meter-dev/meter/internal/util"
)

type Codex struct{}

func (c *Codex) ID() string   { return "codex" }
func (c *Codex) Name() string { return "Codex CLI" }
func (c *Codex) Root(home string) []string {
	return []string{
		filepath.Join(home, ".codex", "sessions"),
		filepath.Join(home, ".codex", "archived_sessions"),
	}
}

type codexLine struct {
	Timestamp string          `json:"timestamp"`
	Type      string          `json:"type"`
	Payload   json.RawMessage `json:"payload"`
	Usage     *codexUsage     `json:"usage"`
}

type codexUsage struct {
	Input     int64 `json:"input_tokens"`
	Cached    int64 `json:"cached_input_tokens"`
	Output    int64 `json:"output_tokens"`
	Reasoning int64 `json:"reasoning_output_tokens"`
}

type codexMeta struct {
	ID    string `json:"id"`
	Cwd   string `json:"cwd"`
	Model string `json:"model"`
}

type codexTokenCount struct {
	Type string `json:"type"`
	Info struct {
		Total codexUsage `json:"total_token_usage"`
		Last  codexUsage `json:"last_token_usage"`
	} `json:"info"`
	Model string `json:"model"`
}

func (c *Codex) Scan(ctx Context) (Result, error) {
	res := Result{Tool: c.ID()}
	all := walkFiles(c.Root(ctx.Home), func(p string) bool {
		return strings.HasSuffix(p, ".jsonl")
	})
	if len(all) == 0 {
		res.Notes = append(res.Notes, "未找到 ~/.codex/sessions 下的会话文件")
		return res, nil
	}
	files := all
	if ctx.Changed && ctx.State != nil {
		files = store.ChangedFiles(*ctx.State, all)
	}
	for _, f := range files {
		res.Events = append(res.Events, parseCodexFile(ctx, f)...)
	}
	if ctx.State != nil {
		store.MarkScanned(ctx.State, files)
	}
	res.Files = files
	return res, nil
}

func parseCodexFile(ctx Context, path string) []model.Event {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()

	info, _ := f.Stat()
	fallbackTime := info.ModTime()
	session := strings.TrimSuffix(filepath.Base(path), ".jsonl")
	cwd := ""
	modelName := "gpt-5.1"
	var lastTotal codexUsage
	out := []model.Event{}

	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var l codexLine
		if err := json.Unmarshal([]byte(line), &l); err != nil {
			continue
		}
		if l.Type == "session_meta" {
			var m codexMeta
			if json.Unmarshal(l.Payload, &m) == nil {
				if m.ID != "" {
					session = m.ID
				}
				if m.Cwd != "" {
					cwd = m.Cwd
				}
				if m.Model != "" {
					modelName = m.Model
				}
			}
			continue
		}

		var delta codexUsage
		var modelHint string
		switch l.Type {
		case "event_msg":
			var tc codexTokenCount
			if json.Unmarshal(l.Payload, &tc) == nil && tc.Type == "token_count" {
				if tc.Model != "" {
					modelHint = tc.Model
				}
				if tc.Info.Last.Input+tc.Info.Last.Output+tc.Info.Last.Cached > 0 {
					delta = tc.Info.Last
					if tc.Info.Total.Input+tc.Info.Total.Output > 0 {
						lastTotal = tc.Info.Total
					}
				} else {
					delta = diffUsage(tc.Info.Total, lastTotal)
					lastTotal = tc.Info.Total
				}
			}
		case "turn.completed":
			if l.Usage != nil {
				delta = *l.Usage
			}
		}

		if delta.Input+delta.Output+delta.Cached == 0 {
			continue
		}
		if modelHint != "" {
			modelName = modelHint
		}
		ts := model.ParseTime(l.Timestamp)
		if ts.IsZero() {
			ts = fallbackTime
		}
		billableInput := delta.Input - delta.Cached
		if billableInput < 0 {
			billableInput = 0
		}
		// Codex 的 reasoning token 已包含在 Output 里，不重复计价，只记录数量。
		cost, priced := pricing.CostEx(modelName, billableInput, delta.Output+delta.Reasoning, delta.Cached, 0,
			pricing.Opts{Tool: "codex", Discount: true})
		out = append(out, model.Event{
			ID:         "codex:" + session + ":" + ts.Format("20060102150405.000") + ":" + util.Tokens(delta.Input),
			Time:       ts,
			Tool:       "codex",
			Provider:   "openai",
			Model:      modelName,
			Project:    util.ProjectFromPath(cwd, ctx.Cfg.ProjectMap),
			CWD:        cwd,
			SessionID:  session,
			Input:      billableInput,
			Output:     delta.Output + delta.Reasoning,
			CacheRead:  delta.Cached,
			Reasoning:  delta.Reasoning,
			CostUSD:    cost,
			ListCostUSD: cost,
			Priced:     priced,
			Category:   model.Classify("codex", delta.Cached > 0),
			SourceFile: path,
			CostBasis:  basis(priced),
			Billing:    "per-usage",
		})
	}
	return out
}

func diffUsage(cur, prev codexUsage) codexUsage {
	d := codexUsage{
		Input:     cur.Input - prev.Input,
		Cached:    cur.Cached - prev.Cached,
		Output:    cur.Output - prev.Output,
		Reasoning: cur.Reasoning - prev.Reasoning,
	}
	if d.Input < 0 || d.Cached < 0 || d.Output < 0 {
		return codexUsage{}
	}
	return d
}

func basis(priced bool) string {
	if priced {
		return "calculated"
	}
	return "unpriced"
}
