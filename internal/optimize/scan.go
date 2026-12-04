package optimize

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// MCPServer 是配置里声明的一个 MCP server。
type MCPServer struct {
	Name   string `json:"name"`
	Scope  string `json:"scope"`  // global | project
	File   string `json:"file"`   // 声明它的文件
	Prefix string `json:"prefix"` // 工具名前缀（claude mcp 会加 mcp__<name>__）
	// AlwaysLoad 是 server 条目上的 "alwaysLoad": true —— 它让这个 server 的
	// 工具 schema 无视延迟加载、常驻每条会话的前缀。
	AlwaysLoad bool `json:"alwaysLoad,omitempty"`
}

// SkillFile 是一个 skill / agent / command 定义文件。
type SkillFile struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // skill | agent | command
	Path string `json:"path"`
	Dir  string `json:"dir"`
	// Unit 是归档时要移动的最小单位：skill 是整个目录，agent/command 是单个文件。
	Unit string `json:"unit"`
	// ArchiveRoot 是该类别归档目录（<claude>/.archived/<kind>s）。
	ArchiveRoot string `json:"archiveRoot"`
}

// Setup 是本机 Claude Code 配置的只读快照。
type Setup struct {
	Home        string            `json:"home"`
	ConfigFile  string            `json:"configFile"`
	Settings    []string          `json:"settingsFiles"`
	ClaudeMDs   []string          `json:"claudeMdFiles"`
	MCP         []MCPServer       `json:"mcpServers"`
	Skills      []SkillFile       `json:"skills"`
	Agents      []SkillFile       `json:"agents"`
	Commands    []SkillFile       `json:"commands"`
	SettingsMap map[string]any    `json:"-"`
	// ClaudeMDSize 是生效的 CLAUDE.md 总行数（含 @import）。
	ClaudeMDSize map[string]int `json:"claudeMdLines"`
	// Env 是 settings 里 env 段的并集，用于检测 ENABLE_TOOL_SEARCH 之类的覆盖。
	Env map[string]string `json:"env,omitempty"`
	// EnvFile 记录每个 env 键最终来自哪个文件：fix 要改的正是这个文件，
	// 而不是随便一个 settings.json。
	EnvFile map[string]string `json:"-"`
	// Notes 记录扫描过程中的异常，不影响结论。
	Notes []string `json:"notes,omitempty"`
}

// ScanSetup 读取 ~/.claude 相关配置。纯读，不创建任何文件。
func ScanSetup(home string) Setup {
	s := Setup{Home: home, SettingsMap: map[string]any{}, ClaudeMDSize: map[string]int{}, Env: map[string]string{}, EnvFile: map[string]string{}}
	if home == "" {
		return s
	}
	s.ConfigFile = filepath.Join(home, ".claude.json")

	// 全局 MCP：~/.claude.json 的 mcpServers
	if servers, ok := readMCPServers(s.ConfigFile, "global"); ok {
		s.MCP = append(s.MCP, servers...)
	}

	// 用户级 settings
	userSettings := filepath.Join(home, ".claude", "settings.json")
	s.Settings = append(s.Settings, userSettings)
	s.Settings = append(s.Settings, filepath.Join(home, ".claude", "settings.local.json"))
	mergeSettings(&s, userSettings)

	// 用户级 CLAUDE.md
	for _, p := range []string{
		filepath.Join(home, ".claude", "CLAUDE.md"),
		filepath.Join(home, "CLAUDE.md"),
	} {
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			s.ClaudeMDs = append(s.ClaudeMDs, p)
			s.ClaudeMDSize[p] = countLinesAndImports(p, 0)
		}
	}

	// skills / agents / commands
	s.Skills = scanKindDir(filepath.Join(home, ".claude", "skills"), "skill")
	s.Agents = scanKindDir(filepath.Join(home, ".claude", "agents"), "agent")
	s.Commands = scanKindDir(filepath.Join(home, ".claude", "commands"), "command")
	return s
}

// ScanProjectSetup 读取某个项目目录的本地配置（.mcp.json / settings / CLAUDE.md）。
func ScanProjectSetup(home, dir string) Setup {
	s := Setup{Home: home, SettingsMap: map[string]any{}, ClaudeMDSize: map[string]int{}, Env: map[string]string{}, EnvFile: map[string]string{}}
	if dir == "" {
		return s
	}
	mcpFile := filepath.Join(dir, ".mcp.json")
	if servers, ok := readMCPServers(mcpFile, "project"); ok {
		s.MCP = append(s.MCP, servers...)
	}
	for _, name := range []string{"settings.json", "settings.local.json"} {
		p := filepath.Join(dir, ".claude", name)
		if fileExists(p) {
			s.Settings = append(s.Settings, p)
			mergeSettings(&s, p)
		}
	}
	claudeMD := filepath.Join(dir, "CLAUDE.md")
	if fileExists(claudeMD) {
		s.ClaudeMDs = append(s.ClaudeMDs, claudeMD)
		s.ClaudeMDSize[claudeMD] = countLinesAndImports(claudeMD, 0)
	}
	s.Skills = scanKindDir(filepath.Join(dir, ".claude", "skills"), "skill")
	s.Agents = scanKindDir(filepath.Join(dir, ".claude", "agents"), "agent")
	s.Commands = scanKindDir(filepath.Join(dir, ".claude", "commands"), "command")
	return s
}

// Merge 把项目配置并进本机快照，用于 optimize 只看一个项目时。
func (s *Setup) Merge(other Setup) {
	s.MCP = append(s.MCP, other.MCP...)
	s.Settings = append(s.Settings, other.Settings...)
	s.ClaudeMDs = append(s.ClaudeMDs, other.ClaudeMDs...)
	for k, v := range other.ClaudeMDSize {
		s.ClaudeMDSize[k] = v
	}
	for k, v := range other.Env {
		s.Env[k] = v
	}
	for k, v := range other.EnvFile {
		if _, ok := s.EnvFile[k]; !ok {
			s.EnvFile[k] = v
		}
	}
	s.Skills = append(s.Skills, other.Skills...)
	s.Agents = append(s.Agents, other.Agents...)
	s.Commands = append(s.Commands, other.Commands...)
}

func readMCPServers(path, scope string) ([]MCPServer, bool) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, false
	}
	var doc struct {
		MCPServers map[string]json.RawMessage `json:"mcpServers"`
	}
	if json.Unmarshal(data, &doc) != nil {
		return nil, false
	}
	out := []MCPServer{}
	names := make([]string, 0, len(doc.MCPServers))
	for name := range doc.MCPServers {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		var entry struct {
			AlwaysLoad bool `json:"alwaysLoad"`
		}
		// 条目形状不合法（不是对象）时按「没开 alwaysLoad」处理，
		// 不因此丢掉这个 server。
		_ = json.Unmarshal(doc.MCPServers[name], &entry)
		out = append(out, MCPServer{
			Name: name, Scope: scope, File: path,
			Prefix: "mcp__" + name + "__", AlwaysLoad: entry.AlwaysLoad,
		})
	}
	return out, true
}

func mergeSettings(s *Setup, path string) {
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var m map[string]any
	if json.Unmarshal(data, &m) != nil {
		s.Notes = append(s.Notes, "无法解析 "+path)
		return
	}
	for k, v := range m {
		s.SettingsMap[k] = v
	}
	if env, ok := m["env"].(map[string]any); ok {
		for k, v := range env {
			if str, ok := v.(string); ok {
				// 后读到的文件覆盖先读到的（项目覆盖全局、
				// settings.local.json 覆盖 settings.json），EnvFile 跟着走。
				s.Env[k] = str
				s.EnvFile[k] = path
			}
		}
	}
}

// scanKindDir 列出 skills/agents/commands 目录下的定义文件。
// skills 是 <name>/SKILL.md（归档整个目录），agents 和 commands 是单文件 .md。
func scanKindDir(dir, kind string) []SkillFile {
	out := []SkillFile{}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return out
	}
	archiveRoot := filepath.Join(filepath.Dir(dir), ".archived", filepath.Base(dir))
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		p := filepath.Join(dir, name)
		if e.IsDir() {
			if kind == "skill" && fileExists(filepath.Join(p, "SKILL.md")) {
				out = append(out, SkillFile{
					Name: name, Kind: kind, Path: filepath.Join(p, "SKILL.md"),
					Dir: p, Unit: p, ArchiveRoot: archiveRoot,
				})
				continue
			}
			// 插件式 skill：目录里可能还有子 skill。
			for _, sub := range scanKindDir(p, kind) {
				out = append(out, sub)
			}
			continue
		}
		if kind == "skill" {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(name), ".md") {
			continue
		}
		out = append(out, SkillFile{
			Name: strings.TrimSuffix(name, filepath.Ext(name)),
			Kind: kind, Path: p, Dir: dir, Unit: p, ArchiveRoot: archiveRoot,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// countLinesAndImports 统计 CLAUDE.md 的行数，并跟进 @path 形式的 import。
// 深度上限 4，防止循环引用。
func countLinesAndImports(path string, depth int) int {
	if depth > 4 {
		return 0
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return 0
	}
	lines := strings.Split(string(data), "\n")
	total := 0
	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		total++
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "@") && !strings.Contains(trimmed, " ") {
			ref := strings.TrimPrefix(trimmed, "@")
			if !filepath.IsAbs(ref) {
				ref = filepath.Join(filepath.Dir(path), ref)
			}
			total += countLinesAndImports(ref, depth+1)
		}
	}
	return total
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && !info.IsDir()
}
