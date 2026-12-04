// Package reprice 用当前价目表重算事件成本。
//
// 个人层（CLI / 桌面）与团队层（meterd）共用这一份逻辑：两边算法一致，
// 同一笔调用在个人报表和团队账本里才是同一个数，对账差异才有意义。
package reprice

import (
	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
)

// Apply 原地重算一组事件。工具自己记录的成本（recorded）和订阅已覆盖
// （included）不会被改写；估算源（estimated）保持估算口径——重算只更新
// 金额，不把估算洗成实算。
//
// 另外应用三项声明式配置：
//   - model-savings：本地模型记 $0，节省额按付费基线算；
//   - proxy-path：订阅代理项目按 API 等价成本计，但标为订阅已覆盖；
//   - model-flat-rate：订阅 SKU 记 $0 且不算缺价。
func Apply(ev []model.Event) {
	for i := range ev {
		One(&ev[i])
	}
}

// One 重算一条事件。
func One(e *model.Event) {
	basis := e.CostBasis
	if basis == "recorded" || basis == "included" {
		return
	}
	// 积分口径（credits / aiu）的钱不是 token 乘单价得来的，
	// 拿价目表重算只会把它洗成 0。原样保留。
	if e.CostModel != "" && e.CostModel != "tokens" {
		return
	}
	opts := pricing.Opts{
		Speed:        e.Speed,
		WebSearch:    e.WebSearch,
		CacheWrite1h: e.CacheWrite1h,
		Tool:         e.Tool,
		Discount:     true,
	}
	// model-savings：本地模型 $0，记录基线等价节省额。
	if baseline := pricing.LocalSavingsBaseline(e.Model); baseline != "" {
		e.ListCostUSD = e.CostUSD
		if saved, ok := pricing.LocalSavings(e.Model, e.Input, e.Output, e.CacheRead, e.CacheWrite, opts); ok {
			e.SavingsUSD = saved
		}
		e.CostUSD = 0
		e.Priced = true
		e.CostBasis = "included"
		return
	}
	c, ok := pricing.CostEx(e.Model, e.Input, e.Output, e.CacheRead, e.CacheWrite, opts)
	if ok {
		e.CostUSD = c
		e.Priced = true
		// 口径只从「无/未定价」升级，estimated 保持不变。
		if basis == "" || basis == "unpriced" {
			e.CostBasis = "calculated"
		}
		if e.ListCostUSD == 0 {
			e.ListCostUSD = c
		}
		// proxy-path：订阅代理项目标为订阅已覆盖。
		if pricing.IsProxyPath(e.CWD) {
			e.CostBasis = "included"
		}
	} else if pricing.IsFlatRate(e.Model) {
		// 订阅制 SKU：$0 是正确的成本，不算缺价。
		e.CostUSD = 0
		e.Priced = true
		e.CostBasis = "included"
	} else {
		e.CostUSD = 0
		e.Priced = false
		if basis != "estimated" {
			e.CostBasis = "unpriced"
		}
	}
}
