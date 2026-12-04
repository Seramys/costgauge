// Package projsel 实现 codeburn 的项目筛选语义，供所有报表命令与导出共用。
//
//   - 普通词：对项目名或路径做大小写不敏感的子串匹配
//   - 绝对路径：选中该路径本身及其内部的项目，不误伤同名前缀的兄弟目录
//   - 前导 ~：按 home 展开
//
// 绝对 POSIX 路径大小写敏感；Windows 盘符 / UNC 路径折叠大小写。
package projsel

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// IsAbsolute 判断 spec 是否是绝对路径（含 Windows 盘符与 UNC）。
func IsAbsolute(spec string) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return false
	}
	if filepath.IsAbs(spec) || strings.HasPrefix(spec, "/") || strings.HasPrefix(spec, `\\`) {
		return true
	}
	return len(spec) >= 3 && spec[1] == ':' && (spec[2] == '\\' || spec[2] == '/')
}

// Expand 展开前导 ~。
func Expand(spec string) string {
	if !strings.HasPrefix(spec, "~") {
		return spec
	}
	h, err := os.UserHomeDir()
	if err != nil || h == "" {
		return spec
	}
	rest := strings.TrimPrefix(spec, "~")
	rest = strings.TrimPrefix(rest, string(filepath.Separator))
	rest = strings.TrimPrefix(rest, "/")
	if rest == "" {
		return h
	}
	return filepath.Join(h, rest)
}

// Match 判断一个事件（项目名 + cwd）是否被 spec 选中。
func Match(project, cwd, spec string) bool {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return true
	}
	if strings.HasPrefix(spec, "~") {
		spec = Expand(spec)
	}
	if IsAbsolute(spec) {
		want := filepath.Clean(spec)
		base := filepath.Base(want)
		if cwd != "" {
			got := filepath.Clean(cwd)
			if equal(got, want, spec) || hasPrefix(got, want+string(filepath.Separator), spec) {
				return true
			}
		}
		// 项目身份通常来自 git remote 或目录名，用 basename 兜底。
		if project != "" && equal(project, base, spec) {
			return true
		}
		// 项目名本身可能就是完整路径。
		return project != "" && hasPrefix(filepath.Clean(project), want+string(filepath.Separator), spec)
	}
	q := strings.ToLower(spec)
	if strings.Contains(strings.ToLower(project), q) {
		return true
	}
	return cwd != "" && strings.Contains(strings.ToLower(cwd), q)
}

// MatchAny 在多个 spec 中任一命中即为真。
func MatchAny(project, cwd string, specs []string) bool {
	for _, s := range specs {
		if Match(project, cwd, s) {
			return true
		}
	}
	return false
}

func caseFold(spec string) bool {
	return runtime.GOOS == "windows" && !strings.HasPrefix(spec, "/")
}

func equal(a, b, spec string) bool {
	if caseFold(spec) {
		return strings.EqualFold(a, b)
	}
	return a == b
}

func hasPrefix(p, prefix, spec string) bool {
	if caseFold(spec) {
		return strings.HasPrefix(strings.ToLower(p), strings.ToLower(prefix))
	}
	return strings.HasPrefix(p, prefix)
}
