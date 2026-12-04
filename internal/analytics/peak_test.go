package analytics

import (
	"testing"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

func ts(y int, mo time.Month, d, h int) time.Time {
	return time.Date(y, mo, d, h, 0, 0, 0, time.UTC)
}

func TestPeakVendor(t *testing.T) {
	cases := map[string]string{
		"deepseek-v3.2":        "deepseek",
		"deepseek/deepseek-chat": "deepseek",
		"glm-4.6":              "glm",
		"z-ai/glm-4.6":         "glm",
		"claude-sonnet-4-5":    "",
		"gpt-5.1":              "",
	}
	for m, want := range cases {
		if got := PeakVendor(m); got != want {
			t.Errorf("PeakVendor(%q)=%q want %q", m, got, want)
		}
	}
}

func TestPeakAppliesOnlyFirstPartyRoutes(t *testing.T) {
	ds := model.Event{Model: "deepseek-v3.2", Tool: "deepseek-harness"}
	if !PeakApplies(ds) {
		t.Fatal("dsh 路由应参与拆分")
	}
	ds.Tool = "orcarouter"
	if PeakApplies(ds) {
		t.Fatal("网关路由不参与拆分")
	}
	ds.Tool = "deepseek-harness"
	ds.CostBasis = "recorded"
	if PeakApplies(ds) {
		t.Fatal("provider 实记成本不参与拆分")
	}

	z := model.Event{Model: "glm-4.6", Tool: "zcode"}
	if !PeakApplies(z) {
		t.Fatal("zcode 路由应参与拆分")
	}
	z.Tool = "cursor"
	if PeakApplies(z) {
		t.Fatal("非 zcode 路由不参与拆分")
	}
}

func TestDeepSeekPeakHours(t *testing.T) {
	// 2026-03-02 是周一。
	monday := func(h int) model.Event {
		return model.Event{Model: "deepseek-v3.2", Tool: "deepseek-harness", Time: ts(2026, 3, 2, h)}
	}
	for _, h := range []int{1, 2, 3, 6, 7, 8, 9} {
		if !InPeak(monday(h)) {
			t.Errorf("周一 %02d:00 UTC 应为高峰", h)
		}
	}
	for _, h := range []int{0, 4, 5, 10, 12, 23} {
		if InPeak(monday(h)) {
			t.Errorf("周一 %02d:00 UTC 应为谷时", h)
		}
	}
	// 周末全谷。
	sat := model.Event{Model: "deepseek-v3.2", Tool: "deepseek-harness", Time: ts(2026, 3, 7, 2)}
	if InPeak(sat) {
		t.Fatal("周六不应为高峰")
	}
}

func TestDeepSeekHolidayIsOffPeak(t *testing.T) {
	// 2026-10-01 是国庆，且是周四；高峰时段也应算谷时。
	holiday := model.Event{Model: "deepseek-v3.2", Tool: "deepseek-harness", Time: ts(2026, 10, 1, 2)}
	if InPeak(holiday) {
		t.Fatal("法定节假日应算谷时")
	}
}

func TestGLMPeakIsSingaporeTime(t *testing.T) {
	// 2026-03-02 周一 06:00 UTC = 14:00 SGT → 高峰开始。
	start := model.Event{Model: "glm-4.6", Tool: "zcode", Time: ts(2026, 3, 2, 6)}
	if !InPeak(start) {
		t.Fatal("14:00 SGT 应为高峰")
	}
	// 09:59 UTC = 17:59 SGT 仍是高峰；10:00 UTC = 18:00 SGT 已结束。
	last := model.Event{Model: "glm-4.6", Tool: "zcode", Time: ts(2026, 3, 2, 9)}
	if !InPeak(last) {
		t.Fatal("17:00 SGT 应为高峰")
	}
	end := model.Event{Model: "glm-4.6", Tool: "zcode", Time: ts(2026, 3, 2, 10)}
	if InPeak(end) {
		t.Fatal("18:00 SGT 应已结束高峰")
	}
	// 05:00 UTC = 13:00 SGT 尚未开始。
	early := model.Event{Model: "glm-4.6", Tool: "zcode", Time: ts(2026, 3, 2, 5)}
	if InPeak(early) {
		t.Fatal("13:00 SGT 尚未进入高峰")
	}
}

func TestPeakSplitsSumToCost(t *testing.T) {
	ev := []model.Event{
		{Model: "deepseek-v3.2", Tool: "deepseek-harness", Time: ts(2026, 3, 2, 2), CostUSD: 1.0},
		{Model: "deepseek-v3.2", Tool: "deepseek-harness", Time: ts(2026, 3, 2, 12), CostUSD: 2.0},
		{Model: "claude-sonnet-4-5", Tool: "claude", Time: ts(2026, 3, 2, 2), CostUSD: 5.0},
	}
	splits := PeakSplits(ev)
	s, ok := splits["deepseek-v3.2"]
	if !ok {
		t.Fatal("deepseek 行应有拆分")
	}
	if s.PeakUSD != 1.0 || s.OffPeakUSD != 2.0 {
		t.Fatalf("拆分错误：peak=%v off=%v", s.PeakUSD, s.OffPeakUSD)
	}
	if _, ok := splits["claude-sonnet-4-5"]; ok {
		t.Fatal("非峰谷模型不应出现在拆分里")
	}
}
