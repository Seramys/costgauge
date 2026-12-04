package provider

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/store"
	"github.com/meter-dev/meter/internal/util"
)

type OpenCode struct{}

func (o *OpenCode) ID() string   { return "opencode" }
func (o *OpenCode) Name() string { return "OpenCode" }
func (o *OpenCode) Root(home string) []string {
	roots := []string{
		filepath.Join(home, ".local", "share", "opencode", "storage", "message"),
	}
	if v := os.Getenv("LOCALAPPDATA"); v != "" {
		roots = append(roots, filepath.Join(v, "opencode", "storage", "message"))
	}
	if v := os.Getenv("APPDATA"); v != "" {
		roots = append(roots, filepath.Join(v, "opencode", "storage", "message"))
	}
	return roots
}

type openCodeMsg struct {
	ID         string `json:"id"`
	SessionID  string `json:"sessionID"`
	Role       string `json:"role"`
	ModelID    string `json:"modelID"`
	ProviderID string `json:"providerID"`
	Time       struct {
		Created   int64 `json:"created"`
		Completed int64 `json:"completed"`
	} `json:"time"`
	Tokens struct {
		Input     int64 `json:"input"`
		Output    int64 `json:"output"`
		Reasoning int64 `json:"reasoning"`
		Cache     struct {
			Read  int64 `json:"read"`
			Write int64 `json:"write"`
		} `json:"cache"`
	} `json:"tokens"`
	Path struct {
		Cwd  string `json:"cwd"`
		Root string `json:"root"`
	} `json:"path"`
}

func (o *OpenCode) Scan(ctx Context) (Result, error) {
	res := Result{Tool: o.ID()}
	all := walkFiles(o.Root(ctx.Home), func(p string) bool {
		return strings.HasSuffix(p, ".json")
	})
	if len(all) == 0 {
		res.Notes = append(res.Notes, "未找到 OpenCode storage/message 目录")
		return res, nil
	}
	files := all
	if ctx.Changed && ctx.State != nil {
		files = store.ChangedFiles(*ctx.State, all)
	}
	for _, f := range files {
		res.Events = append(res.Events, parseOpenCodeFile(ctx, f)...)
	}
	if ctx.State != nil {
		store.MarkScanned(ctx.State, files)
	}
	res.Files = files
	return res, nil
}

func parseOpenCodeFile(ctx Context, path string) []model.Event {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var m openCodeMsg
	if err := json.Unmarshal(data, &m); err != nil {
		return nil
	}
	if m.Role != "" && m.Role != "assistant" {
		return nil
	}
	t := m.Tokens
	if t.Input+t.Output+t.Reasoning+t.Cache.Read+t.Cache.Write == 0 {
		return nil
	}
	ts := time.UnixMilli(m.Time.Created)
	if m.Time.Created == 0 {
		info, _ := os.Stat(path)
		ts = info.ModTime()
	}
	cwd := m.Path.Cwd
	if cwd == "" {
		cwd = m.Path.Root
	}
	name := m.ModelID
	if name == "" {
		name = "unknown"
	}
	billable := t.Input - t.Cache.Read
	if billable < 0 {
		billable = 0
	}
	cost, priced := pricing.Cost(name, billable, t.Output+t.Reasoning, t.Cache.Read, t.Cache.Write)
	session := m.SessionID
	if session == "" {
		session = filepath.Base(filepath.Dir(path))
	}
	id := m.ID
	if id == "" {
		id = strings.TrimSuffix(filepath.Base(path), ".json")
	}
	return []model.Event{{
		ID:         "opencode:" + session + ":" + id,
		Time:       ts,
		Tool:       "opencode",
		Provider:   m.ProviderID,
		Model:      name,
		Project:    util.ProjectFromPath(cwd, ctx.Cfg.ProjectMap),
		CWD:        cwd,
		SessionID:  session,
		Input:      billable,
		Output:     t.Output + t.Reasoning,
		CacheRead:  t.Cache.Read,
		CacheWrite: t.Cache.Write,
		CostUSD:    cost,
		Priced:     priced,
		Category:   model.Classify("opencode", t.Cache.Read > 0),
		SourceFile: path,
		CostBasis:  basis(priced),
	}}
}
