package config

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type Budget struct {
	Name   string  `json:"name"`
	Scope  string  `json:"scope"`  // global | project | member | tool
	Target string  `json:"target"` // 具体项目 / 成员 / 工具
	Period string  `json:"period"` // day | month
	Limit  float64 `json:"limit"`
	Warn   float64 `json:"warn"`
	Block  bool    `json:"block"`
}

// Plan 是订阅计划：我买了什么、每月多少钱、覆盖哪个 provider。
// 报表并列「API 等价成本」与「订阅已覆盖」，超出额度即为超额。
type Plan struct {
	Provider   string  `json:"provider"`             // claude | codex | cursor | copilot | antigravity | grok | all
	Name       string  `json:"name,omitempty"`       // claude-max / cursor-pro / 自定义
	MonthlyUSD float64 `json:"monthlyUsd"`           // 月费（订阅成本），Copilot 为 积分×$0.01
	Credits    float64 `json:"credits,omitempty"`    // 额度（积分/次数），0 表示不限
	CreditUnit string  `json:"creditUnit,omitempty"` // credits | requests
	ResetDay   int     `json:"resetDay,omitempty"`   // 计费周期起始日（1–28），默认 1
	SetAt      string  `json:"setAt,omitempty"`      // 设置时间
	Note       string  `json:"note,omitempty"`
}

type Config struct {
	Version             int               `json:"version"`
	DeviceID            string            `json:"deviceId"`
	DeviceName          string            `json:"deviceName"`
	ServerURL           string            `json:"serverUrl,omitempty"`
	Token               string            `json:"token,omitempty"`
	Team                string            `json:"team,omitempty"`
	// TeamID 是服务端团队 id；策略校验（防跨团队重放）与 guard pack 都用它。
	TeamID        string `json:"teamId,omitempty"`
	// PolicyVersion 是本地已接受的最新策略版本；只升不降，喂旧版本直接拒绝。
	PolicyVersion int    `json:"policyVersion,omitempty"`
	User                string            `json:"user,omitempty"`
	Email               string            `json:"email,omitempty"`
	Currency            string            `json:"currency"`
	RetentionDays       int               `json:"retentionDays"`
	GuardWarn           float64           `json:"guardWarnUsd"`
	GuardStop           float64           `json:"guardStopUsd"`
	SyncIntervalMinutes int               `json:"syncIntervalMinutes"`
	LastSync            time.Time         `json:"lastSync,omitempty"`
	EnabledTools        []string          `json:"enabledTools"`
	Budgets             []Budget          `json:"budgets,omitempty"`
	ProjectMap          map[string]string `json:"projectMap,omitempty"`
	CopilotOrg          string            `json:"copilotOrg,omitempty"`
	PolicyEnforce       bool              `json:"policyEnforce"`
	Aliases             map[string]string  `json:"aliases,omitempty"`
	Discounts           map[string]float64 `json:"discounts,omitempty"`
	Telemetry           bool              `json:"telemetry"`

	// Plans 是订阅计划（按 provider 追踪），用于「订阅覆盖 vs API 等价成本」与超额。
	Plans []Plan `json:"plans,omitempty"`
	// LocalModelSavings 是本地模型 → 付费基线模型，用于算「本地推理省了多少」。
	LocalModelSavings map[string]string `json:"localModelSavings,omitempty"`
	// FlatRateModels 是用户声明的订阅制 SKU（$0 是正确的成本）。
	FlatRateModels []string `json:"flatRateModels,omitempty"`
	// FlatRateRemoved 是显式排除的内置订阅 SKU。
	FlatRateRemoved []string `json:"flatRateModelsRemoved,omitempty"`
	// ProxyPaths 是走订阅代理的项目路径（API 等价成本标为订阅已覆盖）。
	ProxyPaths []string `json:"proxyPaths,omitempty"`
	// GatewayTotals 是网关花费是否计入总额：include | exclude（默认 exclude）。
	GatewayTotals string `json:"gatewayTotals,omitempty"`
	// Guard 是会话级护栏配置（soft/hard cap、checkpoint、loop、retry）。
	Guard GuardConfig `json:"guard,omitempty"`
}

// GuardConfig 是会话级护栏。软上限提醒一次，硬上限停会话。
type GuardConfig struct {
	SoftCapUSD       float64 `json:"softCapUsd"`       // 0 表示用 GuardWarn
	HardCapUSD       float64 `json:"hardCapUsd"`       // 0 表示用 GuardStop
	CheckpointUSD    float64 `json:"checkpointUsd"`    // 会话结束过线且无产出 → 建议重开
	LoopWarn         int     `json:"loopWarn"`         // 同工具同入参连续次数告警
	LoopStop         int     `json:"loopStop"`         // 连续次数硬停
	RetryWarn        int     `json:"retryWarn"`        // 同命令失败次数告警
	RetryStop        int     `json:"retryStop"`        // 失败次数硬停
	Statusline       bool    `json:"statusline"`       // 状态栏显示会话成本
	AllowSessionCost float64 `json:"allowSessionCost"` // guard allow 单会话放行上限
}

func Dir() string {
	if v := os.Getenv("METER_HOME"); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".meter")
}

func Path() string { return filepath.Join(Dir(), "config.json") }

func Default() *Config {
	host, _ := os.Hostname()
	if host == "" {
		host = "device"
	}
	return &Config{
		Version:             1,
		DeviceID:            newID(),
		DeviceName:          host,
		Currency:            "USD",
		RetentionDays:       400,
		GuardWarn:           5,
		GuardStop:           15,
		Guard: GuardConfig{
			SoftCapUSD:    5,
			HardCapUSD:    15,
			CheckpointUSD: 3,
			LoopWarn:      4,
			LoopStop:      8,
			RetryWarn:     3,
			RetryStop:     5,
		},
		SyncIntervalMinutes: 5,
		EnabledTools:        []string{"claude", "codex", "cursor", "copilot", "gemini", "opencode"},
		PolicyEnforce:       true,
		Telemetry:           false,
	}
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "dev_" + hex.EncodeToString(b)
}

func Load() (*Config, error) {
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return nil, err
	}
	data, err := os.ReadFile(Path())
	if err != nil {
		c := Default()
		if e := c.Save(); e != nil {
			return nil, e
		}
		return c, nil
	}
	c := Default()
	if err := json.Unmarshal(data, c); err != nil {
		return nil, err
	}
	c.applyEnv()
	if c.DeviceID == "" {
		c.DeviceID = newID()
	}
	if c.Currency == "" {
		c.Currency = "USD"
	}
	return c, nil
}

func (c *Config) applyEnv() {
	if v := os.Getenv("METER_SERVER"); v != "" {
		c.ServerURL = v
	}
	if v := os.Getenv("METER_TOKEN"); v != "" {
		c.Token = v
	}
	if v := os.Getenv("METER_TEAM"); v != "" {
		c.Team = v
	}
}

// Save 原子写入，避免半截文件。
func (c *Config) Save() error {
	if err := os.MkdirAll(Dir(), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := Path() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, Path())
}

func (c *Config) Linked() bool { return c.ServerURL != "" && c.Token != "" }

func (c *Config) BudgetFor(project string) *Budget {
	var global, proj *Budget
	for i := range c.Budgets {
		b := &c.Budgets[i]
		switch b.Scope {
		case "global":
			global = b
		case "project":
			if strings.EqualFold(b.Target, project) {
				proj = b
			}
		}
	}
	if proj != nil {
		return proj
	}
	return global
}
