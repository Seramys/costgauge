package cli

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/identity"
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/provider"
	"github.com/meter-dev/meter/internal/reprice"
	"github.com/meter-dev/meter/internal/store"
	"github.com/meter-dev/meter/internal/util"
)

const Version = "0.1.0"

func home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return h
}

// ScanAll 扫描所有工具。full=false 时只读自上次扫描后变化的文件。
func ScanAll(full bool) (int, []provider.Result, error) {
	cfg, err := config.Load()
	if err != nil {
		return 0, nil, err
	}
	st := store.New(config.Dir())
	state := st.LoadState()
	ctx := provider.Context{
		Home:    home(),
		Cfg:     cfg,
		State:   &state,
		Changed: !full,
		Network: true,
		Range:   [2]time.Time{time.Now().AddDate(0, 0, -30), time.Now()},
	}
	results := []provider.Result{}
	total := 0
	for _, p := range provider.All() {
		res, err := p.Scan(ctx)
		if err != nil {
			results = append(results, provider.Result{Tool: p.ID(), Notes: []string{err.Error()}})
			continue
		}
		n, _ := st.Append(res.Events)

		total += n
		results = append(results, res)
	}
	_ = st.SaveState(state)
	_, _ = st.Prune(cfg.RetentionDays)
	recordIdentity()
	return total, results, nil
}

type dataset struct {
	Cfg    *config.Config
	Events []model.Event
}

func LoadDataset() (*config.Config, []model.Event, error) {
	cfg, err := config.Load()
	if err != nil {
		return nil, nil, err
	}
	st := store.New(config.Dir())
	ev, err := st.All()
	if err != nil {
		return nil, nil, err
	}
	if len(ev) == 0 {
		_, _, _ = ScanAll(true)
		ev, _ = st.All()
	}
	Reprice(ev)
	identity.Apply(ev, identity.Load(config.Dir()))
	ev = applyGatewayMode(cfg, ev)
	return cfg, ev, nil
}

// applyGatewayMode 执行 gateway-totals 设置：默认 exclude 时丢掉网关聚合行，
// 因为指向网关的本地工具已经记录了同一批请求（计入就是双份）。
// include 时保留，网关花费用自己一行（项目「Vercel AI Gateway」）展示。
func applyGatewayMode(cfg *config.Config, ev []model.Event) []model.Event {
	if cfg != nil && strings.EqualFold(cfg.GatewayTotals, "include") {
		return ev
	}
	kept := ev[:0]
	for _, e := range ev {
		if e.AggregateOnly {
			continue
		}
		kept = append(kept, e)
	}
	return kept
}

// gatewayExcludedNote 在默认 exclude 且确有网关数据时，给出「存在但未计入」的一行，
// 避免总额看起来对、却把网关花费悄悄藏起来。
func gatewayExcludedNote(cfg *config.Config) string {
	if cfg == nil || strings.EqualFold(cfg.GatewayTotals, "include") {
		return ""
	}
	st := store.New(config.Dir())
	ev, err := st.All()
	if err != nil {
		return ""
	}
	var cost float64
	calls := 0
	n := 0
	for _, e := range ev {
		if !e.AggregateOnly {
			continue
		}
		cost += e.CostUSD
		calls += e.CallCount()
		n++
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("网关另计 %s · %d 次调用（未计入上方总额；meter gateway-totals include 可计入）", util.Money(cost), calls)
}

// Reprice 用当前价格表、别名与折扣重算历史事件，使配置变更立即生效。
// 逻辑在 internal/reprice，与 meterd 服务端计价共用同一份实现。
func Reprice(ev []model.Event) {
	reprice.Apply(ev)
}

func prompt(q string) string {
	fmt.Print(q)
	r := bufio.NewReader(os.Stdin)
	s, _ := r.ReadString('\n')
	return strings.TrimSpace(s)
}

func ensureDir(p string) error {
	if p == "" {
		return nil
	}
	return os.MkdirAll(p, 0o755)
}

func expand(p string) string {
	if strings.HasPrefix(p, "~") {
		return filepath.Join(home(), strings.TrimPrefix(p, "~"))
	}
	return p
}

func boolMark(b bool) string {
	if b {
		return "✓"
	}
	return "✗"
}

func splitCSV(s string) []string {
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func maskToken(t string) string {
	if len(t) <= 10 {
		return "****"
	}
	return t[:6] + "..." + t[len(t)-4:]
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}
