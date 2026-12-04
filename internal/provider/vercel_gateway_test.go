package provider

import (
	"testing"
)

// 报表一行 = 一天 × 一个模型：转成一条聚合事件，请求数按 request_count 记。
func TestVercelRowsToEvents(t *testing.T) {
	rows := []vercelReportRow{
		{Day: "2026-12-01", Model: "openai/gpt-4o", TotalCost: 12.34, InputTokens: 1000, OutputTokens: 500,
			CachedInput: 200, CacheCreation: 100, ReasoningToken: 30, RequestCount: 3},
		{Day: "2026-12-01", Model: "openai/gpt-4o", TotalCost: 12.34}, // 重复行去重
		{Day: "2026-12-02", Model: "anthropic/claude-sonnet-4-5", TotalCost: 0.5, InputTokens: 10, OutputTokens: 2},
		{Day: "bad-date", Model: "x", TotalCost: 1},
		{Day: "2026-12-03", Model: "zero", TotalCost: 0},
	}
	ev := vercelRowsToEvents("vercel-gateway", rows)
	if len(ev) != 2 {
		t.Fatalf("events = %d, want 2", len(ev))
	}
	first := ev[0]
	if !first.AggregateOnly {
		t.Error("网关行必须标记 AggregateOnly（默认不计入总额）")
	}
	if first.CostBasis != "recorded" {
		t.Errorf("costBasis = %q, want recorded", first.CostBasis)
	}
	if first.CallCount() != 3 {
		t.Errorf("CallCount = %d, want 3", first.CallCount())
	}
	if first.Input != 1000 || first.Output != 500 || first.CacheRead != 200 || first.CacheWrite != 100 {
		t.Errorf("tokens = %+v", first)
	}
	if ev[1].CallCount() != 1 {
		t.Errorf("缺 request_count 时应按 1 次调用计，得到 %d", ev[1].CallCount())
	}
}

// 没有凭证时，联网扫描静默返回空结果，而不是报错。
func TestVercelGatewaySkipsWithoutKey(t *testing.T) {
	t.Setenv("AI_GATEWAY_API_KEY", "")
	t.Setenv("VERCEL_OIDC_TOKEN", "")
	res, err := (&VercelGateway{}).Scan(Context{Network: true})
	if err != nil {
		t.Fatalf("不应报错：%v", err)
	}
	if len(res.Events) != 0 {
		t.Fatalf("无凭证不应产生事件，得到 %d", len(res.Events))
	}
}

// 只读探活（Network=false）不联网，即使配了凭证也不发请求。
func TestVercelGatewayOfflineProbe(t *testing.T) {
	t.Setenv("AI_GATEWAY_API_KEY", "test-key")
	res, err := (&VercelGateway{}).Scan(Context{Network: false})
	if err != nil {
		t.Fatalf("不应报错：%v", err)
	}
	if len(res.Events) != 0 {
		t.Fatalf("离线探活不应产生事件，得到 %d", len(res.Events))
	}
}
