package provider

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

// VercelGateway 读取 Vercel AI Gateway 的云报表（不是本地日志）。
//
// 报表是「每天 × 每个模型」的聚合行：没有请求 id、没有时间戳、没有归因。
// 指向网关的本地工具（Claude Code 的 ANTHROPIC_BASE_URL、Codex、Cursor…）
// 自己也会记录同一批请求，所以网关行默认**不计入总额**，只作为单独一行展示，
// 用 `meter gateway-totals include|exclude` 切换。这和 codeburn 的口径一致。
type VercelGateway struct{}

const vercelReportURL = "https://ai-gateway.vercel.sh/v1/report"
func (v *VercelGateway) ID() string   { return "vercel-gateway" }
func (v *VercelGateway) Name() string { return "Vercel AI Gateway" }

// Root 返回 nil：它不是本地目录数据源，doctor 的目录探测会把它当作
// 「无需目录」，而不会因为读不到目录报错。
func (v *VercelGateway) Root(home string) []string { return nil }

// Network 标记需要联网的数据源；doctor 等只读探活不会触发它。
func (v *VercelGateway) Network() bool { return true }

// GatewayCredEnv 是网关报表可用的凭证环境变量名，按优先级排列。
var GatewayCredEnv = []string{"AI_GATEWAY_API_KEY", "VERCEL_OIDC_TOKEN"}

// GatewayCredential 返回当前生效的凭证环境变量名（没有则为空），
// 只暴露变量名、从不暴露凭证本身。
func GatewayCredential() string {
	for _, k := range GatewayCredEnv {
		if strings.TrimSpace(os.Getenv(k)) != "" {
			return k
		}
	}
	return ""
}

// gatewayKey 取网关报表的凭证值。
func gatewayKey() string {
	if k := GatewayCredential(); k != "" {
		return strings.TrimSpace(os.Getenv(k))
	}
	return ""
}

type vercelReportRow struct {
	Day            string  `json:"day"`
	Model          string  `json:"model"`
	TotalCost      float64 `json:"total_cost"`
	InputTokens    int64   `json:"input_tokens"`
	OutputTokens   int64   `json:"output_tokens"`
	CachedInput    int64   `json:"cached_input_tokens"`
	CacheCreation  int64   `json:"cache_creation_input_tokens"`
	ReasoningToken int64   `json:"reasoning_tokens"`
	RequestCount   int     `json:"request_count"`
}

func (v *VercelGateway) Scan(ctx Context) (Result, error) {
	res := Result{Tool: v.ID()}
	if !ctx.Network {
		// 只读探活（doctor / providers）不联网；凭证缺失时也静默跳过。
		return res, nil
	}
	key := gatewayKey()
	if key == "" {
		return res, nil
	}
	start, end := ctx.Range[0], ctx.Range[1]
	if start.IsZero() || end.IsZero() {
		end = time.Now()
		start = end.AddDate(0, 0, -30)
	}
	rows, err := fetchVercelReport(key, start, end)
	if err != nil {
		// 凭证无效 / 无 Custom Reporting 权限属于「没有报表」，不是数据错误；
		// 只在 Notes 里说明，避免把一个可选数据源变成红色错误。
		res.Notes = append(res.Notes, err.Error())
		return res, nil
	}
	res.Events = vercelRowsToEvents(v.ID(), rows)
	if len(res.Events) > 0 {
		res.Files = []string{"vercel-ai-gateway:report"}
		res.Notes = append(res.Notes, "Vercel AI Gateway：云端日报聚合，默认不计入总额（gateway-totals include 可计入）")
	}
	return res, nil
}

// vercelRowsToEvents 把报表行转成事件：一行 = 一天 × 一个模型。
// 每行标记 AggregateOnly，默认不计入总额。
func vercelRowsToEvents(tool string, rows []vercelReportRow) []model.Event {
	out := []model.Event{}
	seen := map[string]bool{}
	for _, r := range rows {
		if r.Day == "" || (r.TotalCost == 0 && r.InputTokens == 0 && r.OutputTokens == 0) {
			continue
		}
		day, err := time.Parse("2006-01-02", r.Day)
		if err != nil {
			continue
		}
		key := tool + ":" + r.Day + ":" + r.Model
		if seen[key] {
			continue
		}
		seen[key] = true
		// 报表按 UTC 日聚合；取正午避免时区边界把一天拆到两天。
		at := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, time.UTC)
		out = append(out, model.Event{
			ID:            key,
			Time:          at,
			Tool:          tool,
			Provider:      "vercel",
			Model:         r.Model,
			Project:       "Vercel AI Gateway",
			SessionID:     r.Day + ":" + r.Model,
			Input:         r.InputTokens,
			Output:        r.OutputTokens,
			CacheRead:     r.CachedInput,
			CacheWrite:    r.CacheCreation,
			Reasoning:     r.ReasoningToken,
			Requests:      r.RequestCount,
			CostUSD:       r.TotalCost,
			Priced:        true,
			CostBasis:     "recorded", // 网关自己报的金额
			Category:      "网关",
			Route:         "vercel-gateway",
			AggregateOnly: true,
		})
	}
	return out
}

// fetchVercelReport 调 /v1/report。返回的错误已经是给人看的一句话。
func fetchVercelReport(key string, start, end time.Time) ([]vercelReportRow, error) {
	u := fmt.Sprintf("%s?start_date=%s&end_date=%s&date_part=day&group_by=model",
		vercelReportURL, start.UTC().Format("2006-01-02"), end.UTC().Format("2006-01-02"))
	req, err := http.NewRequest("GET", u, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Vercel AI Gateway 报表不可达：%v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 200))
		return nil, fmt.Errorf("Vercel AI Gateway 报表 HTTP %d（需要 Pro/Enterprise 的 Custom Reporting）：%s",
			resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var body struct {
		Results []vercelReportRow `json:"results"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		return nil, fmt.Errorf("Vercel AI Gateway 报表解析失败：%v", err)
	}
	return body.Results, nil
}
