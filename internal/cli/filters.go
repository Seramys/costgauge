package cli

import (
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/meter-dev/meter/internal/identity"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/projsel"
)

// filterSpec 是 codeburn 风格的通用筛选：--provider / --project / --exclude / --identity。
// 所有报表命令共用同一套语义，避免各命令各写一份、口径不一致。
type filterSpec struct {
	Provider string
	Projects stringList
	Excludes stringList
	Identity string
}

func addFilterFlags(fs *flag.FlagSet, f *filterSpec) {
	fs.StringVar(&f.Provider, "provider", "", "只看某个工具，如 claude / codex / cursor")
	fs.Var(&f.Projects, "project", "项目匹配：子串，或绝对路径/~ 前缀（可重复）")
	fs.Var(&f.Excludes, "exclude", "排除匹配的项目（可重复）")
}

func addIdentityFlag(fs *flag.FlagSet, f *filterSpec) {
	fs.StringVar(&f.Identity, "identity", "", "只看某个账号身份（标签或 hash）")
}

// apply 依次执行 provider → project → exclude → identity。
func (f filterSpec) apply(ev []model.Event) []model.Event {
	if f.Provider != "" {
		ev = filterTool(ev, f.Provider)
	}
	if len(f.Projects) > 0 {
		ev = selectProjects(ev, f.Projects, false)
	}
	if len(f.Excludes) > 0 {
		ev = selectProjects(ev, f.Excludes, true)
	}
	if f.Identity != "" {
		ev = filterIdentity(ev, f.Identity)
	}
	return ev
}

// selectProjects：include 取并集；exclude 取并集的补集。
// 绝对路径在该周期内一个项目都没匹配上时，往 stderr 报一声——否则总数看起来是对的。
func selectProjects(ev []model.Event, specs []string, exclude bool) []model.Event {
	out := make([]model.Event, 0, len(ev))
	for _, e := range ev {
		hit := projsel.MatchAny(e.Project, e.CWD, specs)
		if hit != exclude {
			out = append(out, e)
		}
	}
	if !exclude {
		warnUnmatched(ev, specs)
	}
	return out
}

// warnUnmatched 只对绝对路径报警：普通词匹配不到是常见的，不值得刷屏。
func warnUnmatched(ev []model.Event, specs []string) {
	for _, s := range specs {
		if !projsel.IsAbsolute(projsel.Expand(s)) {
			continue
		}
		n := 0
		for _, e := range ev {
			if projsel.Match(e.Project, e.CWD, s) {
				n++
			}
		}
		if n == 0 {
			fmt.Fprintf(os.Stderr, "提示：%q 在该周期内没有匹配到任何项目\n", s)
		}
	}
}

// filterIdentity 接受身份标签或 hash；标签来自 identity 日志的本地重命名。
// 事件里存的是 hash，所以标签先反查成 hash 再比。
func filterIdentity(ev []model.Event, want string) []model.Event {
	want = strings.TrimSpace(want)
	if want == "" {
		return ev
	}
	hash := identityHash(want)
	out := []model.Event{}
	for _, e := range ev {
		id := e.Identity
		if id == "" {
			id = identity.Unattributed
		}
		if strings.EqualFold(id, hash) {
			out = append(out, e)
		}
	}
	return out
}
