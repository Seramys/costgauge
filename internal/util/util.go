package util

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/currency"
)

// ProjectFromPath 先看配置覆盖，再读 git remote，最后退回目录名。
func ProjectFromPath(dir string, overrides map[string]string) string {
	if dir == "" {
		return "未知项目"
	}
	clean := filepath.Clean(dir)
	if v, ok := overrides[clean]; ok && v != "" {
		return v
	}
	if v, ok := overrides[filepath.Base(clean)]; ok && v != "" {
		return v
	}
	if p := gitProject(clean); p != "" {
		return p
	}
	base := filepath.Base(clean)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return "未知项目"
	}
	return base
}

func gitProject(dir string) string {
	cur := dir
	for i := 0; i < 6; i++ {
		cfg := filepath.Join(cur, ".git", "config")
		if data, err := os.ReadFile(cfg); err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				line = strings.TrimSpace(line)
				if strings.HasPrefix(line, "url =") {
					u := strings.TrimSpace(strings.TrimPrefix(line, "url ="))
					if p := repoFromURL(u); p != "" {
						return p
					}
				}
			}
			return filepath.Base(cur)
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			break
		}
		cur = parent
	}
	return ""
}

func repoFromURL(u string) string {
	u = strings.TrimSuffix(u, "/")
	u = strings.TrimSuffix(u, ".git")
	if i := strings.LastIndexAny(u, "/:"); i >= 0 && i+1 < len(u) {
		return u[i+1:]
	}
	return ""
}

// Money 按当前展示币种格式化 USD 金额。换算与取整都在 currency 包里，
// 存储与计算永远是 USD。
func Money(v float64) string { return currency.Format(v) }

// addComma 给整数部分加千分位；Go 的 fmt 不支持 %, 分组。
func addComma(s string) string {
	parts := strings.SplitN(s, ".", 2)
	intPart := parts[0]
	neg := ""
	if strings.HasPrefix(intPart, "-") {
		neg = "-"
		intPart = intPart[1:]
	}
	for i := len(intPart) - 3; i > 0; i -= 3 {
		intPart = intPart[:i] + "," + intPart[i:]
	}
	out := neg + intPart
	if len(parts) > 1 {
		out += "." + parts[1]
	}
	return out
}

func Tokens(v int64) string {
	switch {
	case v >= 1_000_000_000:
		return fmt.Sprintf("%.1fB", float64(v)/1e9)
	case v >= 1_000_000:
		return fmt.Sprintf("%.1fM", float64(v)/1e6)
	case v >= 1_000:
		return fmt.Sprintf("%.1fK", float64(v)/1e3)
	default:
		return fmt.Sprintf("%d", v)
	}
}

func Duration(d time.Duration) string {
	if d < time.Minute {
		return "<1m"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	return fmt.Sprintf("%.1fh", d.Hours())
}

func ShortTime(t time.Time) string {
	if t.IsZero() {
		return "—"
	}
	if t.Year() == time.Now().Year() {
		return t.Format("01/02 15:04")
	}
	return t.Format("2006/01/02")
}

func Percent(a, b float64) float64 {
	if b == 0 {
		return 0
	}
	return a / b * 100
}
