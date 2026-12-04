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

type Gemini struct{}

func (g *Gemini) ID() string   { return "gemini" }
func (g *Gemini) Name() string { return "Gemini CLI" }
func (g *Gemini) Root(home string) []string {
	return []string{
		filepath.Join(home, ".gemini", "tmp"),
		filepath.Join(home, ".gemini", "history"),
	}
}

type geminiTokens struct {
	Input    int64 `json:"input"`
	Output   int64 `json:"output"`
	Cached   int64 `json:"cached"`
	Thoughts int64 `json:"thoughts"`
	Tool     int64 `json:"tool"`
}

type geminiMessage struct {
	ID        string       `json:"id"`
	Timestamp string       `json:"timestamp"`
	Type      string       `json:"type"`
	Model     string       `json:"model"`
	Tokens    geminiTokens `json:"tokens"`
}

type geminiFile struct {
	SessionID string          `json:"sessionId"`
	StartTime string          `json:"startTime"`
	Messages  []geminiMessage `json:"messages"`
}

func (g *Gemini) Scan(ctx Context) (Result, error) {
	res := Result{Tool: g.ID()}
	all := walkFiles(g.Root(ctx.Home), func(p string) bool {
		return strings.HasSuffix(p, ".json") || strings.HasSuffix(p, ".jsonl")
	})
	if len(all) == 0 {
		res.Notes = append(res.Notes, "未找到 ~/.gemini/tmp 下的会话文件")
		return res, nil
	}
	files := all
	if ctx.Changed && ctx.State != nil {
		files = store.ChangedFiles(*ctx.State, all)
	}
	for _, f := range files {
		res.Events = append(res.Events, parseGeminiFile(ctx, f)...)
	}
	if ctx.State != nil {
		store.MarkScanned(ctx.State, files)
	}
	res.Files = files
	return res, nil
}

func parseGeminiFile(ctx Context, path string) []model.Event {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var gf geminiFile
	if err := json.Unmarshal(data, &gf); err == nil && len(gf.Messages) > 0 {
		session := gf.SessionID
		if session == "" {
			session = strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
		}
		return geminiEvents(ctx, path, session, gf.StartTime, gf.Messages)
	}

	// 兼容 jsonl：每行一条消息

	var msgs []geminiMessage
	sc := bufio.NewScanner(strings.NewReader(string(data)))
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		var m geminiMessage
		if json.Unmarshal(sc.Bytes(), &m) == nil {
			msgs = append(msgs, m)
		}
	}
	if len(msgs) == 0 {
		return nil
	}
	session := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	return geminiEvents(ctx, path, session, "", msgs)
}

func geminiEvents(ctx Context, path, session, start string, msgs []geminiMessage) []model.Event {
	info, _ := os.Stat(path)
	fallback := info.ModTime()
	out := []model.Event{}
	for i, m := range msgs {
		t := m.Tokens
		if t.Input+t.Output+t.Cached+t.Thoughts == 0 {
			continue
		}
		ts := model.ParseTime(m.Timestamp)
		if ts.IsZero() {
			ts = model.ParseTime(start)
		}
		if ts.IsZero() {
			ts = fallback
		}
		name := m.Model
		if name == "" {
			name = "gemini-2.5-pro"
		}
		billable := t.Input
		if billable < 0 {
			billable = 0
		}
		cost, priced := pricing.CostEx(name, billable, t.Output+t.Thoughts, t.Cached, 0,
			pricing.Opts{Tool: "antigravity", Discount: true})
		id := m.ID
		if id == "" {
			id = session + ":" + util.ShortTime(ts) + ":" + util.Tokens(t.Input)
		}
		proj := util.ProjectFromPath("", ctx.Cfg.ProjectMap)
		out = append(out, model.Event{
			ID:         "gemini:" + session + ":" + id,
			Time:       ts,
			Tool:       "gemini",
			Provider:   "google",
			Model:      name,
			Project:    proj,
			SessionID:  session,
			Input:      billable,
			Output:     t.Output + t.Thoughts,
			CacheRead:  t.Cached,
			Reasoning:  t.Thoughts,
			CostUSD:    cost,
			ListCostUSD: cost,
			Priced:     priced,
			Category:   model.Classify("gemini", t.Cached > 0),
			SourceFile: path,
			CostBasis:  basis(priced),
			Billing:    "per-usage",
		})
		_ = i
	}
	return out
}
