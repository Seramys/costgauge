package cli

import (
	"flag"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/analytics"
	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/identity"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/provider"
	"github.com/meter-dev/meter/internal/render"
	"github.com/meter-dev/meter/internal/util"
)

// recordIdentity 在扫描后把「当前登录的 Claude 账号」追加进身份日志。
// 只在账号或组织变化时追加，日志里只存 sha256 前 12 位，不写原始 id。
func recordIdentity() {
	hash, label, configDir := provider.ClaudeAccount(home())
	if hash == "" {
		return
	}
	identity.Record(config.Dir(), configDir, hash, label, time.Now())
}

// identityLabelFor 把用户输入的标签反查成 hash；输入本身是 hash 时原样返回。
func identityLabelFor(want string) string {
	log := identity.Load(config.Dir())
	for _, o := range log.Observations {
		if strings.EqualFold(o.Label, want) {
			return o.Hash
		}
		if strings.EqualFold(identity.Label(log, o.Hash), want) {
			return o.Hash
		}
	}
	return ""
}

// identityHash 把 --identity 的取值（标签或 hash）解析成 hash。
func identityHash(want string) string {
	want = strings.TrimSpace(want)
	if want == "" {
		return ""
	}
	if h := identityLabelFor(want); h != "" {
		return h
	}
	return want
}

// cmdIdentity 列出账号身份；`identity label` 本地重命名。
func cmdIdentity(args []string) int {
	if len(args) > 0 {
		switch args[0] {
		case "label", "rename":
			return cmdIdentityLabel(args[1:])
		case "list":
			args = args[1:]
		}
	}
	fs := flag.NewFlagSet("identity", flag.ContinueOnError)
	period := fs.String("period", "life", "统计周期")
	jsonOut := fs.Bool("json", false, "输出 JSON")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_, events, err := LoadDataset()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	from, to, label := analytics.RangeFor(*period, time.Now())
	ev := FilterEvents(events, from, to)
	log := identity.Load(config.Dir())
	rows := identity.List(log, ev)
	if *jsonOut {
		printJSON(map[string]any{"period": label, "identities": rows})
		return 0
	}
	if len(rows) == 0 {
		fmt.Println("还没有身份记录。扫描一次 Claude 会话后自动记录（meter scan）。")
		return 0
	}
	fmt.Printf("账号身份 · %s · %d 个 · 合计 %s\n\n", label, len(rows), util.Money(totalIdentityCost(rows)))
	data := [][]string{}
	for _, r := range rows {
		data = append(data, []string{
			r.Label, r.Hash, fmt.Sprint(r.Observations),
			fmt.Sprint(r.Sessions), util.Money(r.CostUSD),
			firstSeen(r), lastSeen(r),
		})
	}
	render.Table(os.Stdout, []render.Column{
		{Name: "身份"}, {Name: "指纹"}, {Name: "观察", Align: 1},
		{Name: "会话", Align: 1}, {Name: "成本", Align: 1}, {Name: "首次"}, {Name: "最近"},
	}, data)
	fmt.Println("\n用 meter identity label <指纹> <名称> 本地重命名；报告里可加 --identity 筛选。")
	return 0
}

func totalIdentityCost(rows []identity.Row) float64 {
	t := 0.0
	for _, r := range rows {
		t += r.CostUSD
	}
	return t
}

func firstSeen(r identity.Row) string {
	if r.FirstSeen.IsZero() {
		return "—"
	}
	return r.FirstSeen.Format("01/02 15:04")
}

func lastSeen(r identity.Row) string {
	if r.LastSeen.IsZero() {
		return "—"
	}
	return r.LastSeen.Format("01/02 15:04")
}

func cmdIdentityLabel(args []string) int {
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "用法: meter identity label <指纹> <名称>")
		return 2
	}
	hash := identityHash(args[0])
	name := strings.TrimSpace(args[1])
	if name == "" {
		fmt.Fprintln(os.Stderr, "名称不能为空")
		return 2
	}
	_, ok := identity.SetLabel(config.Dir(), hash, name)
	if !ok {
		fmt.Fprintf(os.Stderr, "没有找到身份 %q\n", args[0])
		return 1
	}
	fmt.Printf("已把 %s 重命名为 %q\n", hash, name)
	return 0
}

// multiIdentity 判断日志里是否已经观察到两个及以上账号身份。
// codeburn 的口径：只有一个身份时任何视图都不显示身份列。
func multiIdentity(log identity.Log) bool {
	seen := map[string]bool{}
	for _, o := range log.Observations {
		if o.Hash != "" {
			seen[o.Hash] = true
		}
	}
	return len(seen) >= 2
}

// identityRowsFor 供 overview 之类命令展示多账号拆分。
// 是否展示只看「日志里是否观察到 2 个及以上身份」——codeburn 的口径是
// 无论周期与筛选如何，只要见过两个身份，报告 JSON 就带 identities。
func identityRowsFor(ev []model.Event) []identity.Row {
	log := identity.Load(config.Dir())
	if !multiIdentity(log) {
		return nil
	}
	rows := identity.List(log, ev)
	sort.Slice(rows, func(i, j int) bool { return rows[i].CostUSD > rows[j].CostUSD })
	return rows
}
