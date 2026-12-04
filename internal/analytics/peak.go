package analytics

import (
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

// PeakSplit 是一行模型的峰/谷成本拆分。两者之和恒等于该行的存储成本
// （这是消费报告，不是重新定价）。
type PeakSplit struct {
	PeakUSD    float64 `json:"peakUsd"`
	OffPeakUSD float64 `json:"offPeakUsd"`
}

// PeakVendor 判断模型属于哪个按峰谷计费的厂商：deepseek / glm / ""。
func PeakVendor(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if strings.HasPrefix(m, "deepseek") || strings.Contains(m, "/deepseek") {
		return "deepseek"
	}
	if strings.Contains(m, "glm") || strings.Contains(m, "z-ai/") || strings.Contains(m, "zhipu/") {
		return "glm"
	}
	return ""
}

// PeakApplies 判断这次调用是否参与峰谷拆分。
// 只有一方路由才带厂商折扣：DeepSeek 走 dsh（deepseek-harness），
// GLM 走 zcode；同一模型经网关到达时不拆分，provider 实记成本也不拆分。
func PeakApplies(e model.Event) bool {
	if e.CostBasis == "recorded" {
		return false
	}
	switch PeakVendor(e.Model) {
	case "deepseek":
		return e.Tool == "deepseek-harness" || e.Route == "dsh"
	case "glm":
		return e.Tool == "zcode" || e.Route == "zcode"
	}
	return false
}

// InPeak 判断一次调用是否落在厂商的高峰时段。
// DeepSeek：周一至周五 01:00–04:00 与 06:00–10:00 UTC，剔除中国法定节假日。
// GLM/Z.ai：周一至周五 14:00–18:00 新加坡时间（UTC+8）。
func InPeak(e model.Event) bool {
	switch PeakVendor(e.Model) {
	case "deepseek":
		t := e.Time.UTC()
		if !weekday(t) {
			return false
		}
		if isChineseHoliday(t) {
			return false
		}
		h := t.Hour()
		return (h >= 1 && h < 4) || (h >= 6 && h < 10)
	case "glm":
		t := e.Time.UTC().Add(8 * time.Hour) // SGT
		if !weekday(t) {
			return false
		}
		h := t.Hour()
		return h >= 14 && h < 18
	}
	return false
}

func weekday(t time.Time) bool {
	wd := t.Weekday()
	return wd != time.Saturday && wd != time.Sunday
}

// PeakSplits 按模型汇总峰/谷成本。只有参与拆分的模型才会出现在结果里。
func PeakSplits(ev []model.Event) map[string]PeakSplit {
	out := map[string]PeakSplit{}
	for _, e := range ev {
		if !PeakApplies(e) {
			continue
		}
		s := out[e.Model]
		if InPeak(e) {
			s.PeakUSD += e.CostUSD
		} else {
			s.OffPeakUSD += e.CostUSD
		}
		out[e.Model] = s
	}
	return out
}

// isChineseHoliday 覆盖 2025–2026 的中国法定节假日（含调休放假日）。
// 节假日不计入 DeepSeek 高峰，所以这段时间一律算谷时。
var chineseHolidays = map[string]bool{}

func init() {
	for _, r := range [][2]string{
		{"2025-01-01", "2025-01-01"},
		{"2025-01-28", "2025-02-04"},
		{"2025-04-04", "2025-04-06"},
		{"2025-05-01", "2025-05-05"},
		{"2025-05-31", "2025-06-02"},
		{"2025-10-01", "2025-10-08"},
		{"2026-01-01", "2026-01-03"},
		{"2026-02-15", "2026-02-22"},
		{"2026-04-04", "2026-04-06"},
		{"2026-05-01", "2026-05-05"},
		{"2026-06-19", "2026-06-21"},
		{"2026-09-25", "2026-09-27"},
		{"2026-10-01", "2026-10-07"},
	} {
		start, err1 := time.Parse("2006-01-02", r[0])
		end, err2 := time.Parse("2006-01-02", r[1])
		if err1 != nil || err2 != nil {
			continue
		}
		for d := start; !d.After(end); d = d.AddDate(0, 0, 1) {
			chineseHolidays[d.Format("2006-01-02")] = true
		}
	}
}

func isChineseHoliday(t time.Time) bool {
	return chineseHolidays[t.Format("2006-01-02")]
}
