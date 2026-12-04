package quota

import (
	"math"
	"strings"
	"time"
)

// Pace 是「按当前速度走，这个窗口会怎样」的推算，口径与 codeburn 的
// computePace 一致。它只是推算，不是测量值：窗口缺少输入、刚开始、
// 已经用满、或重置时间明显不对时，宁可不给，也不编一个数。
type Pace struct {
	// ExpectedFraction 是窗口已过去的时间占比，0–1。
	ExpectedFraction float64 `json:"expectedFraction"`
	// DeltaFraction = 已用 − 应到；正数表示超前消耗。
	DeltaFraction float64 `json:"deltaFraction"`
	// ProjectedAtReset 是按当前速度线性外推到重置点的用量占比。
	ProjectedAtReset float64 `json:"projectedAtReset"`
	// ExhaustsAt 是按当前速度用完的时刻。短窗口不给：5 小时窗口里一次
	// 突发会读成「40 分钟后耗尽」，随后又自己恢复，这种 ETA 不成立。
	ExhaustsAt time.Time `json:"exhaustsAt,omitempty"`
}

// PaceMinElapsedFraction 是开始推算前窗口至少要过去的时间占比。
// 一周的窗口才过了几分钟就外推，得到的是噪声不是信号。
const PaceMinElapsedFraction = 0.03

// PaceETAMaxWindowSeconds 是给「何时耗尽」ETA 的最长窗口：超过 6 小时的
// 窗口才值得报一个耗尽时刻，短窗口只报超前/落后。
const PaceETAMaxWindowSeconds = 6 * 3600

// KindForLabel 把各 provider 的窗口标签归到统一的窗口类型，用于合并。
func KindForLabel(label string) string {
	l := strings.ToLower(label)
	switch {
	case strings.HasPrefix(l, "5-hour") || strings.HasPrefix(l, "five"):
		return KindFiveHour
	case strings.HasPrefix(l, "weekly") || strings.HasPrefix(l, "week"):
		return KindWeekly
	case strings.HasPrefix(l, "monthly") || strings.HasPrefix(l, "month"):
		return KindMonthly
	case strings.HasPrefix(l, "credits"):
		return KindCredits
	}
	return "custom:" + label
}

// windowSecondsForKind 是各窗口类型的名义长度，provider 没给长度时用它。
func windowSecondsForKind(kind string) int64 {
	switch kind {
	case KindFiveHour:
		return 5 * 3600
	case KindWeekly:
		return 7 * 24 * 3600
	case KindMonthly:
		return 30 * 24 * 3600
	}
	return 0
}

// ComputePace 按窗口长度与重置时间线性推算，并带上所有让推算保持诚实的
// 守卫：缺输入、过去得太少、已经用满、重置时间在过去或远于一个窗口长度，
// 都返回 nil。它不修改窗口。
func ComputePace(w Window, now time.Time) *Pace {
	if w.ResetsAt.IsZero() {
		return nil
	}
	windowSeconds := w.WindowSeconds
	if windowSeconds <= 0 {
		kind := w.Kind
		if kind == "" {
			kind = KindForLabel(w.Label)
		}
		windowSeconds = windowSecondsForKind(kind)
	}
	if windowSeconds <= 0 {
		return nil
	}
	remaining := w.ResetsAt.Sub(now).Seconds()
	if remaining <= 0 || remaining > float64(windowSeconds) {
		return nil
	}
	elapsed := float64(windowSeconds) - remaining
	expected := elapsed / float64(windowSeconds)
	if expected < PaceMinElapsedFraction {
		return nil
	}
	used := w.Percent / 100
	if math.IsNaN(used) || math.IsInf(used, 0) {
		return nil
	}
	used = math.Min(math.Max(used, 0), 1)
	if used >= 1 {
		return nil
	}
	pace := &Pace{
		ExpectedFraction: expected,
		DeltaFraction:    used - expected,
		ProjectedAtReset: used / expected,
	}
	if pace.ProjectedAtReset > 1 && windowSeconds > PaceETAMaxWindowSeconds {
		perSecond := used / elapsed
		if perSecond > 0 {
			secondsLeft := (1 - used) / perSecond
			pace.ExhaustsAt = now.Add(time.Duration(secondsLeft * float64(time.Second)))
		}
	}
	return pace
}

// WithPace 返回附加了推算的窗口副本；推算不成立时 Pace 保持 nil。
func WithPace(w Window, now time.Time) Window {
	w.Pace = ComputePace(w, now)
	return w
}

// MergeWindows 合并同一 provider 的实时读数与推算读数：同一个窗口类型
// 实时值优先，推算值只补实时没有的窗口；顺序是实时在前、推算在后。
// 每行都保留自己的来源标记。
func MergeWindows(live, derived []Window) []Window {
	seen := make(map[string]bool, len(live))
	out := make([]Window, 0, len(live)+len(derived))
	for _, w := range live {
		k := windowKey(w)
		if seen[k] {
			continue
		}
		seen[k] = true
		if w.Source == "" {
			w.Source = SourceLive
		}
		out = append(out, w)
	}
	for _, w := range derived {
		k := windowKey(w)
		if seen[k] {
			continue
		}
		seen[k] = true
		if w.Source == "" {
			w.Source = SourceDerived
		}
		out = append(out, w)
	}
	return out
}

func windowKey(w Window) string {
	if w.Kind != "" {
		return w.Kind
	}
	return KindForLabel(w.Label)
}

// attachPace 给一组窗口补上 Kind / Source / Pace，供 reader 收尾时统一调用。
func attachPace(windows []Window, now time.Time) []Window {
	out := make([]Window, 0, len(windows))
	for _, w := range windows {
		if w.Kind == "" {
			w.Kind = KindForLabel(w.Label)
		}
		if w.Source == "" {
			w.Source = SourceLive
		}
		out = append(out, WithPace(w, now))
	}
	return out
}
