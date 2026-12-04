package provider

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/meter-dev/meter/internal/store"
)

type Copilot struct{}

func (c *Copilot) ID() string   { return "copilot" }
func (c *Copilot) Name() string { return "GitHub Copilot" }
func (c *Copilot) Root(home string) []string {
	return []string{
		filepath.Join(home, ".copilot", "usage"),
		filepath.Join(home, ".copilot", "stats"),
	}
}

func (c *Copilot) Scan(ctx Context) (Result, error) {
	res := Result{Tool: c.ID()}
	for _, p := range copilotOTelPaths(ctx.Home) {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		if events := parseCopilotOTel(ctx, p); len(events) > 0 {
			res.Events = events
			res.Files = []string{p}
			if ctx.State != nil {
				store.MarkScanned(ctx.State, res.Files)
			}
			res.Notes = append(res.Notes, "Copilot OTel：使用真实 input/output/cache token")
			return res, nil
		}
	}
	all := walkFiles(c.Root(ctx.Home), func(p string) bool {
		return strings.HasSuffix(p, ".json")
	})
	if len(all) == 0 {
		res.Notes = append(res.Notes, "未找到 Copilot OTel 数据库（需开启 github.copilot.chat.otel.dbSpanExporter.enabled）；可用 `meter import copilot` 从 GitHub API 拉取")
		return res, nil
	}
	files := all
	if ctx.Changed && ctx.State != nil {
		files = store.ChangedFiles(*ctx.State, all)
	}
	for _, f := range files {
		res.Events = append(res.Events, parseGenericFile(ctx, "copilot", "openai", f)...)
	}
	if ctx.State != nil {
		store.MarkScanned(ctx.State, files)
	}
	res.Files = files
	return res, nil
}
