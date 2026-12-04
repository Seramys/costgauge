// Package currency 负责展示币种：USD 记账，展示时按汇率换算。
//
// 所有成本在存储和计算里永远是 USD；只有「显示边界」才换算，
// 避免零小数币种（JPY/KRW）逐行四舍五入后聚合出错。
// 汇率来自 Frankfurter（ECB 参考价），缓存 24 小时，离线时用上次缓存；
// 没有缓存就退回 USD——绝不把外币符号配在未换算的金额上。
package currency

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// State 是当前展示币种。
type State struct {
	Code   string  `json:"code"`
	Rate   float64 `json:"rate"`   // 1 USD = Rate Code
	Symbol string  `json:"symbol"` // 展示符号
	Digits int     `json:"digits"` // 小数位
	AsOf   string  `json:"asOf,omitempty"`
	Note   string  `json:"note,omitempty"`
}

// USD 是零值状态。
var USD = State{Code: "USD", Rate: 1, Symbol: "$", Digits: 2}

var active = USD

// 防御性上下界：超出区间说明解析出错或被篡改，拒绝参与乘法。
const (
	minRate = 0.0001
	maxRate = 1_000_000
	ttl     = 24 * time.Hour
)

// symbols 是常用币种的符号覆盖；其余用代码本身。
var symbols = map[string]string{
	"USD": "$", "CNY": "¥", "EUR": "€", "GBP": "£", "JPY": "¥", "KRW": "₩",
	"INR": "₹", "RUB": "₽", "BRL": "R$", "TRY": "₺", "ILS": "₪", "VND": "₫",
	"THB": "฿", "PHP": "₱", "NGN": "₦", "UAH": "₴", "PLN": "zł", "CZK": "Kč",
	"SEK": "kr", "NOK": "kr", "DKK": "kr", "HUF": "Ft", "RON": "lei", "CHF": "CHF",
	"AUD": "A$", "CAD": "C$", "NZD": "NZ$", "HKD": "HK$", "SGD": "S$", "TWD": "NT$",
	"MXN": "MX$", "ARS": "AR$", "CLP": "CL$", "COP": "CO$", "ZAR": "R", "AED": "د.إ",
	"SAR": "﷼", "EGP": "E£", "PKR": "₨", "BDT": "৳", "IDR": "Rp", "MYR": "RM",
}

// zeroDigit 是官方最小货币单位就是 1 的币种。
var zeroDigit = map[string]bool{
	"JPY": true, "KRW": true, "CLP": true, "VND": true, "ISK": true, "UGX": true,
	"XAF": true, "XOF": true, "XPF": true, "PYG": true, "RWF": true, "VUV": true,
	"KMF": true, "DJF": true, "GNF": true, "BIF": true, "MGA": true,
}

// threeDigit 是三位小数的币种。
var threeDigit = map[string]bool{
	"BHD": true, "KWD": true, "JOD": true, "OMR": true, "TND": true, "LYD": true, "IQD": true,
}

// codes 是 ISO 4217 里常用的 160 余种，用于校验与补全。
var codes = []string{
	"AED", "AFN", "ALL", "AMD", "ANG", "AOA", "ARS", "AUD", "AWG", "AZN",
	"BAM", "BBD", "BDT", "BGN", "BHD", "BIF", "BMD", "BND", "BOB", "BRL",
	"BSD", "BTN", "BWP", "BYN", "BZD", "CAD", "CDF", "CHF", "CLP", "CNY",
	"COP", "CRC", "CUP", "CVE", "CZK", "DJF", "DKK", "DOP", "DZD", "EGP",
	"ERN", "ETB", "EUR", "FJD", "FKP", "GBP", "GEL", "GHS", "GIP", "GMD",
	"GNF", "GTQ", "GYD", "HKD", "HNL", "HTG", "HUF", "IDR", "ILS", "INR",
	"IQD", "IRR", "ISK", "JMD", "JOD", "JPY", "KES", "KGS", "KHR", "KMF",
	"KPW", "KRW", "KWD", "KYD", "KZT", "LAK", "LBP", "LKR", "LRD", "LSL",
	"LYD", "MAD", "MDL", "MGA", "MKD", "MMK", "MNT", "MOP", "MRU", "MUR",
	"MVR", "MWK", "MXN", "MYR", "MZN", "NAD", "NGN", "NIO", "NOK", "NPR",
	"NZD", "OMR", "PAB", "PEN", "PGK", "PHP", "PKR", "PLN", "PYG", "QAR",
	"RON", "RSD", "RUB", "RWF", "SAR", "SBD", "SCR", "SDG", "SEK", "SGD",
	"SHP", "SLE", "SOS", "SRD", "SSP", "STN", "SVC", "SYP", "SZL", "THB",
	"TJS", "TMT", "TND", "TOP", "TRY", "TTD", "TWD", "TZS", "UAH", "UGX",
	"USD", "UYU", "UZS", "VES", "VND", "VUV", "WST", "XAF", "XCD", "XOF",
	"XPF", "YER", "ZAR", "ZMW", "ZWL",
}

// Codes 返回支持的币种代码。
func Codes() []string { return append([]string(nil), codes...) }

// Valid 判断代码是否在支持列表里。
func Valid(code string) bool {
	up := strings.ToUpper(strings.TrimSpace(code))
	for _, c := range codes {
		if c == up {
			return true
		}
	}
	return false
}

// Symbol 返回币种符号。
func Symbol(code string) string {
	if s, ok := symbols[code]; ok {
		return s
	}
	return code
}

// Digits 返回展示小数位。
func Digits(code string) int {
	switch {
	case zeroDigit[code]:
		return 0
	case threeDigit[code]:
		return 3
	default:
		return 2
	}
}

// Current 返回当前展示币种。
func Current() State { return active }

// Convert 把 USD 金额换算成当前币种（不取整）。
func Convert(usd float64) float64 { return usd * active.Rate }

// Round 按当前币种的官方小数位取整，只在导出边界用。
func Round(usd float64) float64 {
	return RoundAt(Convert(usd), active.Digits)
}

// RoundAt 按指定小数位取整。
func RoundAt(v float64, digits int) float64 {
	p := 1.0
	for i := 0; i < digits; i++ {
		p *= 10
	}
	return math.Round(v*p) / p
}

// Format 把 USD 金额按当前币种格式化。四舍五入只在显示边界做一次。
func Format(usd float64) string {
	if usd < 0 {
		return "-" + Format(-usd)
	}
	v := usd * active.Rate
	digits := active.Digits
	var body string
	switch digits {
	case 0:
		body = fmt.Sprintf("%.0f", v)
	case 3:
		body = fmt.Sprintf("%.3f", v)
	default:
		if v >= 1000 {
			body = fmt.Sprintf("%.0f", v)
		} else if v >= 100 {
			body = fmt.Sprintf("%.1f", v)
		} else {
			body = fmt.Sprintf("%.2f", v)
		}
	}
	return active.Symbol + addComma(body)
}

// Money 是 Format 的别名，语义更明确。
func Money(usd float64) string { return Format(usd) }

func addComma(s string) string {
	parts := strings.SplitN(s, ".", 2)
	intPart := parts[0]
	for i := len(intPart) - 3; i > 0; i -= 3 {
		intPart = intPart[:i] + "," + intPart[i:]
	}
	out := intPart
	if len(parts) > 1 {
		out += "." + parts[1]
	}
	return out
}

// dir 是汇率缓存目录。
func dir() string {
	if v := os.Getenv("METER_HOME"); v != "" {
		return v
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "."
	}
	return filepath.Join(home, ".meter")
}

func cachePath() string { return filepath.Join(dir(), "currency.json") }

// Cached 读取指定目录下缓存的汇率（不限时效）。服务端做账单换算时用，
// 避免读全局的展示币种状态。
func Cached(dir, code string) (State, bool) { return cachedIn(dir, code, 0) }

func cached(code string, maxAge time.Duration) (State, bool) {
	return cachedIn(dir(), code, maxAge)
}

func cachedIn(dir, code string, maxAge time.Duration) (State, bool) {
	data, err := os.ReadFile(filepath.Join(dir, "currency.json"))
	if err != nil {
		return State{}, false
	}
	var st State
	if json.Unmarshal(data, &st) != nil || st.Code != code || !validRate(st.Rate) {
		return State{}, false
	}
	if maxAge > 0 {
		asOf, err := time.Parse(time.RFC3339, st.AsOf)
		if err != nil || time.Since(asOf) > maxAge {
			return State{}, false
		}
	}
	_ = dir
	st.Symbol = Symbol(code)
	st.Digits = Digits(code)
	return st, true
}

func save(st State) error {
	if err := os.MkdirAll(dir(), 0o700); err != nil {
		return err
	}
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	p := cachePath()
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func validRate(r float64) bool { return r >= minRate && r <= maxRate }

// fetch 拉取汇率。网络失败返回错误，调用方回落到缓存或 USD。
func fetch(code string) (float64, error) {
	client := &http.Client{Timeout: 10 * time.Second}
	url := "https://api.frankfurter.dev/v1/latest?base=USD&symbols=" + code
	resp, err := client.Get(url)
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return 0, fmt.Errorf("汇率接口返回 HTTP %d", resp.StatusCode)
	}
	var payload struct {
		Rates map[string]float64 `json:"rates"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return 0, err
	}
	rate, ok := payload.Rates[code]
	if !ok || !validRate(rate) {
		return 0, fmt.Errorf("汇率接口没有返回 %s 的有效汇率", code)
	}
	return rate, nil
}

// Init 按配置初始化展示币种。只读缓存，不联网——启动路径不能等网络。
// 返回的 State.Note 说明是否因为缺缓存而退回 USD。
func Init(code string) State {
	up := strings.ToUpper(strings.TrimSpace(code))
	if up == "" || up == "USD" {
		active = USD
		return active
	}
	if !Valid(up) {
		active = USD
		active.Note = "未知币种 " + up + "，按 USD 显示"
		return active
	}
	st, ok := cached(up, 0)
	if !ok {
		active = USD
		active.Note = "没有 " + up + " 的汇率缓存，按 USD 显示；运行 `meter currency " + up + "` 联网更新"
		return active
	}
	active = st
	return active
}

// Set 切换到某个币种并刷新汇率（联网，失败用旧缓存）。
func Set(code string) (State, error) {
	up := strings.ToUpper(strings.TrimSpace(code))
	if up == "" || up == "USD" {
		active = USD
		return active, nil
	}
	if !Valid(up) {
		return active, fmt.Errorf("未知币种 %q（共支持 %d 种，见 meter currency --list）", code, len(codes))
	}
	if st, ok := cached(up, ttl); ok {
		active = st
		return active, nil
	}
	rate, err := fetch(up)
	if err != nil {
		// 网络失败：能用旧缓存就继续用，否则如实退回 USD。
		if st, ok := cached(up, 0); ok {
			active = st
			active.Note = "汇率更新失败，沿用 " + st.AsOf + " 的缓存"
			return active, nil
		}
		active = USD
		return active, fmt.Errorf("无法获取 %s 汇率（%v），按 USD 显示", up, err)
	}
	st := State{Code: up, Rate: rate, Symbol: Symbol(up), Digits: Digits(up), AsOf: time.Now().UTC().Format(time.RFC3339)}
	if err := save(st); err != nil {
		st.Note = "汇率已生效，但缓存写入失败：" + err.Error()
	}
	active = st
	return active, nil
}

// SetRate 直接指定汇率（离线/企业内定汇率时用）。
func SetRate(code string, rate float64) (State, error) {
	up := strings.ToUpper(strings.TrimSpace(code))
	if up == "" {
		up = "USD"
	}
	if !Valid(up) {
		return active, fmt.Errorf("未知币种 %q", code)
	}
	if !validRate(rate) {
		return active, fmt.Errorf("汇率 %v 超出合理区间 [%v, %v]", rate, minRate, maxRate)
	}
	st := State{Code: up, Rate: rate, Symbol: Symbol(up), Digits: Digits(up), AsOf: time.Now().UTC().Format(time.RFC3339), Note: "手动汇率"}
	if up != "USD" {
		if err := save(st); err != nil {
			st.Note += "；缓存写入失败：" + err.Error()
		}
	}
	active = st
	return active, nil
}
