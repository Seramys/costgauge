package compare

import (
	"sort"

	"github.com/meter-dev/meter/internal/model"
)

// Observation 是一条「编辑轮」观测：一轮里改了文件，且这一轮的行为调用只属于一个模型。
type Observation struct {
	Time      string  `json:"time"`
	Project   string  `json:"project"`
	SessionID string  `json:"sessionId"`
	Category  string  `json:"category"`
	Model     string  `json:"model"`
	CostUSD   float64 `json:"costUsd"`
	Input     int64   `json:"inputTokens"`
	Output    int64   `json:"outputTokens"`
	// ContextProxy 是 input + cacheRead，只是代理量，不是实测上下文窗口。
	ContextProxy int64 `json:"contextProxyTokens"`
	Retries      int   `json:"retries"`
	// CostKnown 为 false 表示该模型没有可用价格（$0 不等于免费）。
	CostKnown bool `json:"costKnown"`
}

// Cohort 是一个模型的观测集合与统计。
type Cohort struct {
	Model        string        `json:"model"`
	Observations []Observation `json:"observations"`
	// Sessions 是观测来自的不同会话数。
	Sessions int `json:"sessions"`
	// CostKnown 是有价格的观测数；分位只在这个子集上算。
	CostKnown int `json:"costKnown"`
	// CostUnknown 是「$0 但没有免费声明」的观测数。
	CostUnknown int `json:"costUnknown"`

	MedianCost float64 `json:"medianCostUsd"`
	P90Cost    float64 `json:"p90CostUsd"`
	MeanCost   float64 `json:"meanCostUsd"`
	// OneShotRate 是没触发重试的观测占比（%）。0 次观测到重试不代表代码正确。
	OneShotRate float64 `json:"oneShotRate"`
	RetryRate   float64 `json:"retryRate"`
	// RetriesPerEdit 是每条编辑轮的平均重试次数。
	RetriesPerEdit float64 `json:"retriesPerEdit"`

	MedianOutput       float64 `json:"medianOutputTokens"`
	P90Output          float64 `json:"p90OutputTokens"`
	MedianInput        float64 `json:"medianInputTokens"`
	P90Input           float64 `json:"p90InputTokens"`
	MedianContextProxy float64 `json:"medianContextProxyTokens"`
	P90ContextProxy    float64 `json:"p90ContextProxyTokens"`

	Histogram []Bucket `json:"costHistogram,omitempty"`
}

// Bucket 是成本直方图的一格；最后一格无上界，离群值不会被丢掉。
type Bucket struct {
	From  float64 `json:"from"`
	To    float64 `json:"to,omitempty"`
	Count int     `json:"count"`
}

// Excluded 是被排除的编辑轮。
type Excluded struct {
	// MixedTurns 是行为调用跨多个模型的编辑轮（两边都不计入）。
	MixedTurns int     `json:"mixedTurns"`
	MixedCost  float64 `json:"mixedCostUsd"`
	// NoModelTurns 是没有行为模型调用的编辑轮。
	NoModelTurns int `json:"noModelTurns"`
}

// CohortReport 是两个模型的队列对比。
type CohortReport struct {
	ModelA   string   `json:"modelA"`
	ModelB   string   `json:"modelB"`
	A        Cohort   `json:"a"`
	B        Cohort   `json:"b"`
	Excluded Excluded `json:"excluded"`
	Facets   Facets   `json:"facets"`
	Notes    []string `json:"notes,omitempty"`
}

// Facets 是可选的筛选面。
type Facets struct {
	Models     []string `json:"models"`
	Projects   []string `json:"projects"`
	Categories []string `json:"categories"`
}

// CohortOptions 是队列对比的筛选条件。
type CohortOptions struct {
	ModelA     string
	ModelB     string
	Project    string
	Category   string
	// Band 限定 token 区间（按 BandMetric 指定的量）。
	BandMetric string // output | input | context
	BandMin    float64
	BandMax    float64
	// HasBand 表示启用了 volume band；区间外与缺数据的观测被排除并计数。
	HasBand bool
}

// EditTurn 是一轮编辑。
type EditTurn struct {
	Time      string
	Project   string
	SessionID string
	Category  string
	Cost      float64
	Input     int64
	Output    int64
	CacheRead int64
	Retries   int
	Models    []string // 行为调用涉及的模型（去重）
	CostKnown bool
}

// EditTurns 把事件按「会话 + 编辑轮」切开，返回所有编辑轮。
// 判定方式：同一会话里，出现 Edit/Write 等写工具的那一轮算编辑轮；
// 一轮的边界是「出现用户消息/新的助手回合」。事件没有逐轮 ID，
// 所以这里用「同一会话内、同一时间戳批次」近似一轮。
func EditTurns(events []model.Event) []EditTurn {
	// 按会话分组，保持时间顺序。
	bySession := map[string][]model.Event{}
	order := []string{}
	for _, e := range events {
		if e.SessionID == "" {
			continue
		}
		if _, ok := bySession[e.SessionID]; !ok {
			order = append(order, e.SessionID)
		}
		bySession[e.SessionID] = append(bySession[e.SessionID], e)
	}

	out := []EditTurn{}
	for _, sid := range order {
		list := bySession[sid]
		sort.SliceStable(list, func(i, j int) bool { return list[i].Time.Before(list[j].Time) })

		// 一轮 = 连续事件里，直到出现「带编辑工具」为止的一组。
		// 重试判定：同一会话里，改完文件后又跑了命令、接着再改同一个文件，
		// 说明上一轮没改对——这正是 codeburn 的 one-shot 口径。
		var cur *EditTurn
		lastEditFile := ""
		bashSince := false
		flush := func() {
			if cur != nil && len(cur.Models) > 0 {
				out = append(out, *cur)
			}
			cur = nil
		}
		lastTurn := -1
		for _, e := range list {
			// 有逐轮序号时以序号为准（更可靠）；没有时退回「连续事件为一轮」。
			if e.Turn > 0 && lastTurn > 0 && e.Turn != lastTurn {
				flush()
			}
			if e.Turn > 0 {
				lastTurn = e.Turn
			}
			if cur == nil {
				cur = &EditTurn{SessionID: sid, Project: e.Project, Time: e.Time.Format("2006-01-02T15:04:05Z07:00"), Category: e.Category}
			}
			cur.Cost += e.CostUSD
			cur.Input += e.Input
			cur.Output += e.Output
			cur.CacheRead += e.CacheRead
			if e.Model != "" && !containsStr(cur.Models, e.Model) {
				cur.Models = append(cur.Models, e.Model)
			}
			if e.Category != "" {
				cur.Category = e.Category
			}
			if len(e.Bash) > 0 {
				bashSince = true
			}
			if isEdit(e) {
				if f := firstFile(e); f != "" {
					if lastEditFile == f && bashSince {
						cur.Retries++
					}
					lastEditFile = f
					bashSince = false
				}
				flush()
			}
		}
		flush()
	}
	return out
}

func firstFile(e model.Event) string {
	if len(e.Files) > 0 {
		return e.Files[0]
	}
	return ""
}

func isEdit(e model.Event) bool {
	for _, t := range e.Tools {
		switch t {
		case "Edit", "Write", "MultiEdit", "NotebookEdit", "apply_patch", "str_replace", "str_replace_editor":
			return true
		}
	}
	return false
}

// BuildCohorts 计算两个模型的队列统计。
func BuildCohorts(events []model.Event, opts CohortOptions) CohortReport {
	rep := CohortReport{ModelA: opts.ModelA, ModelB: opts.ModelB}
	rep.Facets = facets(events)

	turns := EditTurns(filterForCohort(events, opts))
	obsA := []Observation{}
	obsB := []Observation{}
	excluded := Excluded{}
	bandExcluded := 0

	for _, t := range turns {
		if len(t.Models) == 0 {
			excluded.NoModelTurns++
			continue
		}
		if len(t.Models) > 1 {
			excluded.MixedTurns++
			excluded.MixedCost += t.Cost
			continue
		}
		model := t.Models[0]
		if model != opts.ModelA && model != opts.ModelB {
			continue
		}
		obs := Observation{
			Time: t.Time, Project: t.Project, SessionID: t.SessionID,
			Category: t.Category, Model: model, CostUSD: t.Cost,
			Input: t.Input, Output: t.Output,
			ContextProxy: t.Input + t.CacheRead,
			Retries:      t.Retries,
			CostKnown:    t.Cost > 0,
		}
		if opts.HasBand && !inBand(obs, opts) {
			bandExcluded++
			continue
		}
		if model == opts.ModelA {
			obsA = append(obsA, obs)
		} else {
			obsB = append(obsB, obs)
		}
	}

	rep.A = summarizeCohort(opts.ModelA, obsA)
	rep.B = summarizeCohort(opts.ModelB, obsB)
	rep.Excluded = excluded
	if bandExcluded > 0 {
		rep.Notes = append(rep.Notes, itoa(bandExcluded)+" 条观测落在 token 区间外（或缺 token 数据），已排除并计数。")
	}
	if excluded.MixedTurns > 0 {
		rep.Notes = append(rep.Notes,
			itoa(excluded.MixedTurns)+" 轮编辑跨多个模型，两边都不计入（合计 "+moneyText(excluded.MixedCost)+"）。")
	}
	if excluded.NoModelTurns > 0 {
		rep.Notes = append(rep.Notes, itoa(excluded.NoModelTurns)+" 轮编辑没有行为模型调用，已排除。")
	}
	rep.Notes = append(rep.Notes,
		"分位用线性插值（位置 (N−1)·p）：[1,2,4,8] 的中位数是 3，P90 是 6.8。不剔除离群值，不自动判优劣。")
	return rep
}

func filterForCohort(events []model.Event, opts CohortOptions) []model.Event {
	out := make([]model.Event, 0, len(events))
	for _, e := range events {
		if opts.Project != "" && !matchAny(e.Project, []string{opts.Project}) {
			continue
		}
		if opts.Category != "" && !equalFold(e.Category, opts.Category) {
			continue
		}
		out = append(out, e)
	}
	return out
}

func inBand(o Observation, opts CohortOptions) bool {
	var v float64
	switch opts.BandMetric {
	case "output":
		v = float64(o.Output)
	case "input":
		v = float64(o.Input)
	default:
		v = float64(o.ContextProxy)
	}
	if v <= 0 {
		return false // 缺数据不等于「量小」
	}
	if opts.BandMin > 0 && v < opts.BandMin {
		return false
	}
	if opts.BandMax > 0 && v > opts.BandMax {
		return false
	}
	return true
}

func summarizeCohort(modelName string, obs []Observation) Cohort {
	c := Cohort{Model: modelName, Observations: obs}
	sessions := map[string]bool{}
	costs := []float64{}
	outputs := []float64{}
	inputs := []float64{}
	ctxs := []float64{}
	oneShot := 0
	totalRetries := 0
	for _, o := range obs {
		sessions[o.SessionID] = true
		if o.CostKnown {
			costs = append(costs, o.CostUSD)
		} else {
			c.CostUnknown++
		}
		if o.Retries == 0 {
			oneShot++
		}
		totalRetries += o.Retries
		outputs = append(outputs, float64(o.Output))
		inputs = append(inputs, float64(o.Input))
		ctxs = append(ctxs, float64(o.ContextProxy))
	}
	c.Sessions = len(sessions)
	c.CostKnown = len(costs)
	if len(obs) > 0 {
		c.OneShotRate = float64(oneShot) / float64(len(obs)) * 100
		c.RetryRate = 100 - c.OneShotRate
		c.RetriesPerEdit = float64(totalRetries) / float64(len(obs))
	}
	if len(costs) > 0 {
		c.MedianCost = percentile(costs, 0.5)
		c.P90Cost = percentile(costs, 0.9)
		sum := 0.0
		for _, v := range costs {
			sum += v
		}
		c.MeanCost = sum / float64(len(costs))
		c.Histogram = histogram(costs)
	}
	if len(outputs) > 0 {
		c.MedianOutput = percentile(outputs, 0.5)
		c.P90Output = percentile(outputs, 0.9)
		c.MedianInput = percentile(inputs, 0.5)
		c.P90Input = percentile(inputs, 0.9)
		c.MedianContextProxy = percentile(ctxs, 0.5)
		c.P90ContextProxy = percentile(ctxs, 0.9)
	}
	return c
}

// percentile 用线性插值在位置 (N−1)·p 取分位。空集返回 0。
func percentile(values []float64, p float64) float64 {
	if len(values) == 0 {
		return 0
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	if len(sorted) == 1 {
		return sorted[0]
	}
	pos := float64(len(sorted)-1) * p
	lo := int(pos)
	if lo >= len(sorted)-1 {
		return sorted[len(sorted)-1]
	}
	frac := pos - float64(lo)
	return sorted[lo] + (sorted[lo+1]-sorted[lo])*frac
}

// histogram 生成成本直方图：最多 8 格，最后一格无上界。
func histogram(costs []float64) []Bucket {
	if len(costs) == 0 {
		return nil
	}
	max := costs[0]
	for _, v := range costs {
		if v > max {
			max = v
		}
	}
	if max <= 0 {
		return []Bucket{{From: 0, Count: len(costs)}}
	}
	const buckets = 7
	width := max / float64(buckets)
	out := make([]Bucket, 0, buckets)
	for i := 0; i < buckets; i++ {
		out = append(out, Bucket{From: width * float64(i), To: width * float64(i+1)})
	}
	for _, v := range costs {
		idx := int(v / width)
		if idx >= buckets {
			idx = buckets - 1
		}
		out[idx].Count++
	}
	out[len(out)-1].To = 0 // 最后一格无上界
	return out
}

func facets(events []model.Event) Facets {
	models := map[string]bool{}
	projects := map[string]bool{}
	cats := map[string]bool{}
	for _, e := range events {
		if e.Model != "" {
			models[e.Model] = true
		}
		if e.Project != "" {
			projects[e.Project] = true
		}
		if e.Category != "" {
			cats[e.Category] = true
		}
	}
	return Facets{Models: sortedSet(models), Projects: sortedSet(projects), Categories: sortedSet(cats)}
}

func sortedSet(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func containsStr(list []string, v string) bool {
	for _, x := range list {
		if x == v {
			return true
		}
	}
	return false
}

func moneyText(v float64) string {
	// 只用于 note 里的粗略金额，避免依赖 util（保持包内无循环依赖）。
	neg := ""
	if v < 0 {
		neg = "-"
		v = -v
	}
	cents := int64(v*100 + 0.5)
	return neg + "$" + itoa(int(cents/100)) + "." + pad2(int(cents%100))
}

func pad2(n int) string {
	if n < 10 {
		return "0" + itoa(n)
	}
	return itoa(n)
}
