package provider

import (
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/store"
)

type Context struct {
	Home    string
	Cfg     *config.Config
	State   *store.State
	Changed bool
	// Network 为 true 时允许联网数据源（如 Vercel AI Gateway 云报表）发起请求；
	// doctor/providers 这类只读探活保持 false，避免诊断时打外部接口。
	Network bool
	// Range 是扫描窗口，云报表按天聚合时用它限定起止日期。
	Range [2]time.Time
}

type Result struct {
	Tool   string
	Events []model.Event
	Files  []string
	Notes  []string
}

type Provider interface {
	ID() string
	Name() string
	Root(home string) []string
	Scan(ctx Context) (Result, error)
}

func All() []Provider {
	out := []Provider{
		&Claude{}, &Codex{}, &Gemini{}, &OpenCode{}, &Cursor{}, &Copilot{},
		&VercelGateway{},
	}
	out = append(out, genericProviders()...)
	return out
}

func ByID(id string) Provider {
	for _, p := range All() {
		if p.ID() == id {
			return p
		}
	}
	return nil
}

// ImportFile 解析用户导出的通用用量文件（Cursor / Copilot 等）。
func ImportFile(cfg *config.Config, tool, providerName, path string) []model.Event {
	return parseGenericFile(Context{Cfg: cfg}, tool, providerName, path)
}

func walkFiles(roots []string, match func(string) bool) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, root := range roots {
		info, err := os.Stat(root)
		if err != nil || !info.IsDir() {
			continue
		}
		_ = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			if d.IsDir() {
				return nil
			}
			if match(path) && !seen[path] {
				seen[path] = true
				out = append(out, path)
			}
			return nil
		})
	}
	sort.Strings(out)
	return out
}

func homeJoin(home string, parts ...string) string {
	all := append([]string{home}, parts...)
	return filepath.Join(all...)
}

func finish(ctx Context, res *Result, match func(string) bool) {
	files := walkFiles(res.Files, match)
	if len(files) == 0 {
		return
	}
	changed := files
	if ctx.Changed && ctx.State != nil {
		changed = store.ChangedFiles(*ctx.State, files)
	}
	res.Files = changed
	if ctx.State != nil {
		store.MarkScanned(ctx.State, changed)
	}
}
