package provider

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/store"
	"github.com/meter-dev/meter/internal/util"
)

type Cursor struct{}

func (c *Cursor) ID() string   { return "cursor" }
func (c *Cursor) Name() string { return "Cursor" }
func (c *Cursor) Root(home string) []string {
	return []string{
		filepath.Join(home, ".cursor", "usage"),
		filepath.Join(home, ".cursor", "stats"),
	}
}

type genericRecord struct {
	Date       string  `json:"date"`
	Timestamp  string  `json:"timestamp"`
	Time       string  `json:"time"`
	Model      string  `json:"model"`
	Project    string  `json:"project"`
	SessionID  string  `json:"sessionId"`
	Input      int64   `json:"inputTokens"`
	Output     int64   `json:"outputTokens"`
	CacheRead  int64   `json:"cacheReadTokens"`
	CacheWrite int64   `json:"cacheWriteTokens"`
	CostUSD    float64 `json:"costUsd"`
}

func (c *Cursor) Scan(ctx Context) (Result, error) {
	res := Result{Tool: c.ID()}
	stateDB := cursorStatePath()
	if stateDB != "" {
		if events := parseCursorStateDB(ctx, stateDB); len(events) > 0 {
			res.Events = events
			res.Files = []string{stateDB}
			if ctx.State != nil {
				store.MarkScanned(ctx.State, res.Files)
			}
			res.Notes = append(res.Notes, "Cursor state.vscdb：按会话 token 统计（token 为 0 的旧会话回退到 ai-tracking 估算）")
			return res, nil
		}
	}

	db := filepath.Join(ctx.Home, ".cursor", "ai-tracking", "ai-code-tracking.db")
	if _, err := os.Stat(db); err == nil {
		events, note := parseCursorDB(ctx, db)
		res.Events = append(res.Events, events...)
		res.Files = []string{db}
		if ctx.State != nil {
			store.MarkScanned(ctx.State, res.Files)
		}
		if note != "" {
			res.Notes = append(res.Notes, note)
		}
		if len(events) > 0 {
			return res, nil
		}
	}

	all := walkFiles(c.Root(ctx.Home), func(p string) bool {
		return strings.HasSuffix(p, ".json")
	})
	if len(all) == 0 {
		res.Notes = append(res.Notes, "未找到 Cursor 本地用量库（~/.cursor/ai-tracking/ai-code-tracking.db）；可用 `meter import cursor <export.json|csv>` 导入更精确的数据")
		return res, nil
	}
	files := all
	if ctx.Changed && ctx.State != nil {
		files = store.ChangedFiles(*ctx.State, all)
	}
	for _, f := range files {
		res.Events = append(res.Events, parseGenericFile(ctx, "cursor", "cursor", f)...)
	}
	if ctx.State != nil {
		store.MarkScanned(ctx.State, files)
	}
	res.Files = files
	res.Notes = append(res.Notes, "Cursor 本地库只有 AI 代码生成量，成本为估算值")
	return res, nil
}

// parseCursorStateDB 读 Cursor 的 state.vscdb：
// composerHeaders → composerData → bubbleId.tokenCount。
// 只读取 token、模型与时间，不读取对话内容。
func parseCursorStateDB(ctx Context, path string) []model.Event {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && len(p) > 1 && p[1] == ':' {
		p = "/" + p
	}
	db, err := sql.Open("sqlite", "file:"+p+"?mode=ro")
	if err != nil {
		return nil
	}
	defer db.Close()

	rows, err := db.Query(`select composerId, coalesce(workspaceId,''), coalesce(createdAt,0)
		from composerHeaders where coalesce(isSubagent,0) = 0
		order by createdAt desc limit 300`)
	if err != nil {
		return nil
	}
	type composer struct {
		id, workspace string
		created       int64
	}
	list := []composer{}
	for rows.Next() {
		var c composer
		if rows.Scan(&c.id, &c.workspace, &c.created) == nil && c.id != "" {
			list = append(list, c)
		}
	}
	rows.Close()

	out := []model.Event{}
	for _, c := range list {
		var val string
		if err := db.QueryRow(`select value from cursorDiskKV where key = ?`, "composerData:"+c.id).Scan(&val); err != nil {
			continue
		}
		var d map[string]any
		if json.Unmarshal([]byte(val), &d) != nil {
			continue
		}
		modelName := mapCursorModel(deepString(d, "modelConfig", "modelName"))
		in, output := tokenPair(deepMap(d, "usageData"))
		if in+output == 0 {
			brows, err := db.Query(`select value from cursorDiskKV where key like ? limit 500`, "bubbleId:"+c.id+":%")
			if err == nil {
				for brows.Next() {
					var bv string
					if brows.Scan(&bv) != nil {
						continue
					}
					var b map[string]any
					if json.Unmarshal([]byte(bv), &b) != nil {
						continue
					}
					bi, bo := tokenPair(deepMap(b, "tokenCount"))
					in += bi
					output += bo
				}
				brows.Close()
			}
		}
		if in+output == 0 {
			continue
		}
		ts := time.Now()
		if c.created > 0 {
			ts = time.UnixMilli(c.created)
		}
		cost, priced := pricing.Cost(modelName, in, output, 0, 0)
		out = append(out, model.Event{
			ID:         "cursor:state:" + c.id,
			Time:       ts,
			Tool:       "cursor",
			Provider:   "cursor",
			Model:      modelName,
			Project:    cursorWorkspaceProject(c.workspace),
			SessionID:  c.id,
			Input:      in,
			Output:     output,
			CostUSD:    cost,
			Priced:     priced,
			Category:   "编码",
			SourceFile: path,
			CostBasis:  "estimated",
		})
	}
	return out
}

func cursorStatePath() string {
	switch runtime.GOOS {
	case "windows":
		if v := os.Getenv("APPDATA"); v != "" {
			p := filepath.Join(v, "Cursor", "User", "globalStorage", "state.vscdb")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	case "darwin":
		if home, err := os.UserHomeDir(); err == nil {
			p := filepath.Join(home, "Library", "Application Support", "Cursor", "User", "globalStorage", "state.vscdb")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	default:
		if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
			p := filepath.Join(v, "Cursor", "User", "globalStorage", "state.vscdb")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
		if home, err := os.UserHomeDir(); err == nil {
			p := filepath.Join(home, ".config", "Cursor", "User", "globalStorage", "state.vscdb")
			if _, err := os.Stat(p); err == nil {
				return p
			}
		}
	}
	return ""
}

func deepMap(m map[string]any, key string) map[string]any {
	if m == nil {
		return nil
	}
	if v, ok := m[key].(map[string]any); ok {
		return v
	}
	return nil
}

func deepString(m map[string]any, path ...string) string {
	cur := m
	for i, k := range path {
		if cur == nil {
			return ""
		}
		if i == len(path)-1 {
			if s, ok := cur[k].(string); ok {
				return s
			}
			return ""
		}
		cur = deepMap(cur, k)
	}
	return ""
}

func tokenPair(m map[string]any) (int64, int64) {
	if m == nil {
		return 0, 0
	}
	return numOf(m["inputTokens"]), numOf(m["outputTokens"])
}

func numOf(v any) int64 {
	switch x := v.(type) {
	case float64:
		return int64(x)
	case int64:
		return x
	case int:
		return int64(x)
	case json.Number:
		n, _ := x.Int64()
		return n
	}
	return 0
}

func cursorWorkspaceProject(workspaceID string) string {
	if workspaceID == "" {
		return "Cursor"
	}
	base := ""
	switch runtime.GOOS {
	case "windows":
		if v := os.Getenv("APPDATA"); v != "" {
			base = filepath.Join(v, "Cursor", "User", "workspaceStorage")
		}
	case "darwin":
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, "Library", "Application Support", "Cursor", "User", "workspaceStorage")
	default:
		home, _ := os.UserHomeDir()
		base = filepath.Join(home, ".config", "Cursor", "User", "workspaceStorage")
	}
	if base == "" {
		return "Cursor"
	}
	data, err := os.ReadFile(filepath.Join(base, workspaceID, "workspace.json"))
	if err != nil {
		return "Cursor"
	}
	var w struct {
		Folder    string `json:"folder"`
		Workspace string `json:"workspace"`
	}
	if json.Unmarshal(data, &w) != nil {
		return "Cursor"
	}
	raw := w.Folder
	if raw == "" {
		raw = w.Workspace
	}
	raw = strings.TrimPrefix(raw, "file://")
	if u, err := url.PathUnescape(raw); err == nil {
		raw = u
	}
	raw = strings.TrimPrefix(raw, "/")
	if raw == "" {
		return "Cursor"
	}
	return util.ProjectFromPath(raw, nil)
}

// parseCursorDB 读取 Cursor 的 ai-code-tracking.db。
// 本地库没有 token 字段，只有 AI 代码片段与提交评分，因此成本按片段数估算。
func parseCursorDB(ctx Context, path string) ([]model.Event, string) {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && len(p) > 1 && p[1] == ':' {
		p = "/" + p
	}
	db, err := sql.Open("sqlite", "file:"+p+"?mode=ro")
	if err != nil {
		return nil, "Cursor 数据库打开失败: " + err.Error()
	}
	defer db.Close()

	rows, err := db.Query(`select conversationId, model, min(cast(timestamp as integer)), count(*), max(fileName)
		from ai_code_hashes
		where conversationId is not null and conversationId <> ''
		group by conversationId, model`)
	if err != nil {
		return nil, "Cursor 表读取失败: " + err.Error()
	}
	defer rows.Close()

	out := []model.Event{}
	for rows.Next() {
		var cid, modelName, fileName sql.NullString
		var ts sql.NullInt64
		var n int64
		if err := rows.Scan(&cid, &modelName, &ts, &n, &fileName); err != nil {
			continue
		}
		if !cid.Valid || n == 0 {
			continue
		}
		name := mapCursorModel(modelName.String)
		in := n * 300
		output := n * 120
		cost, priced := pricing.Cost(name, in, output, 0, 0)
		t := time.Now()
		if ts.Valid && ts.Int64 > 0 {
			t = time.UnixMilli(ts.Int64)
		}
		out = append(out, model.Event{
			ID:         "cursor:conv:" + cid.String + ":" + name,
			Time:       t,
			Tool:       "cursor",
			Provider:   "cursor",
			Model:      name,
			Project:    cursorProject(fileName.String),
			SessionID:  cid.String,
			Input:      in,
			Output:     output,
			CostUSD:    cost,
			Priced:     priced,
			Category:   "编码",
			SourceFile: path,
			CostBasis:  "estimated",
		})
	}

	note := fmt.Sprintf("Cursor 本地库：%d 个会话/模型组合，成本按代码生成量估算", len(out))
	var commits, composerLines, tabLines int64
	_ = db.QueryRow(`select count(*), coalesce(sum(composerLinesAdded),0), coalesce(sum(tabLinesAdded),0) from scored_commits`).
		Scan(&commits, &composerLines, &tabLines)
	if commits > 0 {
		note += fmt.Sprintf("；%d 个提交评分，AI 生成 %d 行（composer %d / tab %d）",
			commits, composerLines+tabLines, composerLines, tabLines)
	}
	return out, note
}

func mapCursorModel(m string) string {
	n := strings.ToLower(strings.TrimSpace(m))
	switch {
	case n == "" || n == "default":
		return "composer-1.5"
	case strings.HasPrefix(n, "composer"):
		return n
	case strings.Contains(n, "opus"):
		return "claude-opus-4-5"
	case strings.Contains(n, "sonnet"):
		return "claude-sonnet-4-5"
	case strings.Contains(n, "gpt-5"):
		return "gpt-5.1"
	case strings.Contains(n, "gemini"):
		return "gemini-3-pro"
	}
	return m
}

func cursorProject(fileName string) string {
	p := strings.ReplaceAll(fileName, "\\", "/")
	parts := strings.Split(strings.Trim(p, "/"), "/")
	for i, seg := range parts {
		if seg == "Users" || seg == "home" {
			j := i + 2
			if j < len(parts) {
				switch parts[j] {
				case "Desktop", "Documents", "Downloads", "Projects", "projects", "code", "Code", "src", "work":
					j++
				}
			}
			if j < len(parts) {
				return parts[j]
			}
		}
	}
	if len(parts) >= 2 {
		return parts[len(parts)-2]
	}
	return "Cursor"
}

// parseGenericFile 读取「日期 + 模型 + tokens + 成本」形态的用量导出。
func parseGenericFile(ctx Context, tool, providerName, path string) []model.Event {
	data, err := os.ReadFile(path)
	if err != nil || len(data) == 0 {
		return nil
	}
	var list []genericRecord
	if err := json.Unmarshal(data, &list); err != nil {
		var one genericRecord
		if json.Unmarshal(data, &one) != nil {
			return nil
		}
		list = []genericRecord{one}
	}
	out := make([]model.Event, 0, len(list))
	info, _ := os.Stat(path)
	for i, r := range list {
		if r.Input+r.Output+r.CacheRead == 0 && r.CostUSD == 0 {
			continue
		}
		ts := model.ParseTime(r.Timestamp)
		if ts.IsZero() {
			ts = model.ParseTime(r.Date)
		}
		if ts.IsZero() {
			ts = model.ParseTime(r.Time)
		}
		if ts.IsZero() {
			ts = info.ModTime()
		}
		name := r.Model
		if name == "" {
			name = "unknown"
		}
		cost, priced := pricing.Cost(name, r.Input, r.Output, r.CacheRead, r.CacheWrite)
		b := basis(priced)
		if r.CostUSD > 0 {
			cost = r.CostUSD
			priced = true
			b = "recorded"
		}
		session := r.SessionID
		if session == "" {
			session = filepath.Base(filepath.Dir(path))
		}
		out = append(out, model.Event{
			ID:         tool + ":" + session + ":" + path + ":" + util.Tokens(int64(i)),
			Time:       ts,
			Tool:       tool,
			Provider:   providerName,
			Model:      name,
			Project:    util.ProjectFromPath(r.Project, ctx.Cfg.ProjectMap),
			SessionID:  session,
			Input:      r.Input,
			Output:     r.Output,
			CacheRead:  r.CacheRead,
			CacheWrite: r.CacheWrite,
			CostUSD:    cost,
			Priced:     priced,
			Category:   model.Classify(tool, r.CacheRead > 0),
			SourceFile: path,
			CostBasis:  b,
		})
	}
	return out
}
