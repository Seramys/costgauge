package provider

import (
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/pricing"
	"github.com/meter-dev/meter/internal/store"
)

func sqliteDSN(path string) string {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && len(p) > 1 && p[1] == ':' {
		p = "/" + p
	}
	return "file:" + p + "?mode=ro"
}

// copilotOTelPaths 返回 VS Code / Cursor / VSCodium 的 Copilot OTel 数据库候选路径。
func copilotOTelPaths(home string) []string {
	if v := os.Getenv("METER_COPILOT_OTEL_DB"); v != "" {
		return []string{v}
	}
	out := []string{}
	if runtime.GOOS == "windows" {
		if v := os.Getenv("APPDATA"); v != "" {
			for _, editor := range []string{"Code", "Cursor", "VSCodium"} {
				out = append(out, filepath.Join(v, editor, "User", "globalStorage", "github.copilot-chat", "agent-traces.db"))
			}
		}
		return out
	}
	if runtime.GOOS == "darwin" {
		for _, editor := range []string{"Code", "Cursor", "VSCodium"} {
			out = append(out, filepath.Join(home, "Library", "Application Support", editor, "User", "globalStorage", "github.copilot-chat", "agent-traces.db"))
		}
		return out
	}
	if v := os.Getenv("XDG_CONFIG_HOME"); v != "" {
		for _, editor := range []string{"Code", "Cursor", "VSCodium"} {
			out = append(out, filepath.Join(v, editor, "User", "globalStorage", "github.copilot-chat", "agent-traces.db"))
		}
		return out
	}
	for _, editor := range []string{"Code", "Cursor", "VSCodium"} {
		out = append(out, filepath.Join(home, ".config", editor, "User", "globalStorage", "github.copilot-chat", "agent-traces.db"))
	}
	return out
}

// parseCopilotOTel 读取 VS Code Copilot 的 OTel SQLite 存储。
// 只读 span attributes 中的 token / 模型 / 会话 id，不读取 prompt 内容。
func parseCopilotOTel(ctx Context, path string) []model.Event {
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil
	}
	defer db.Close()

	if !tableExists(db, "span_attributes") {
		return nil
	}

	attrs := map[string]map[string]string{}
	rows, err := db.Query(`select span_id, key, value from span_attributes`)
	if err != nil {
		return nil
	}
	for rows.Next() {
		var spanID, key string
		var val any
		if rows.Scan(&spanID, &key, &val) != nil {
			continue
		}
		if spanID == "" || key == "" {
			continue
		}
		if attrs[spanID] == nil {
			attrs[spanID] = map[string]string{}
		}
		attrs[spanID][key] = stringify(val)
	}
	rows.Close()

	times := map[string]int64{}
	if tableExists(db, "spans") {
		cols := tableColumns(db, "spans")
		idCol := pickCol(cols, "span_id", "id")
		timeCol := pickCol(cols, "start_time", "start_time_unix_nano", "start_time_unix_milli", "timestamp", "time")
		if idCol != "" && timeCol != "" {
			q := fmt.Sprintf("select %s, %s from spans", idCol, timeCol)
			if srows, err := db.Query(q); err == nil {
				for srows.Next() {
					var id string
					var ts any
					if srows.Scan(&id, &ts) == nil {
						times[id] = toInt64(ts)
					}
				}
				srows.Close()
			}
		}
	}

	out := []model.Event{}
	for spanID, a := range attrs {
		in := attrInt(a, "gen_ai.usage.input_tokens", "gen_ai.usage.prompt_tokens", "llm.usage.input_tokens")
		output := attrInt(a, "gen_ai.usage.output_tokens", "gen_ai.usage.completion_tokens", "llm.usage.output_tokens")
		cacheRead := attrInt(a, "gen_ai.usage.cache_read.input_tokens", "gen_ai.usage.cached_tokens")
		cacheWrite := attrInt(a, "gen_ai.usage.cache_creation.input_tokens")
		if in+output+cacheRead+cacheWrite == 0 {
			continue
		}
		name := attrStr(a, "gen_ai.response.model", "gen_ai.request.model", "llm.model")
		if name == "" {
			name = "gpt-5.1"
		}
		ts := fromEpoch(times[spanID])
		session := attrStr(a, "gen_ai.conversation.id", "copilot_chat.parent_chat_session_id")
		if session == "" {
			session = spanID
		}
		cost, priced := pricing.Cost(name, in, output, cacheRead, cacheWrite)
		out = append(out, model.Event{
			ID:         "copilot:otel:" + spanID,
			Time:       ts,
			Tool:       "copilot",
			Provider:   "openai",
			Model:      name,
			Project:    "GitHub Copilot",
			SessionID:  session,
			Input:      in,
			Output:     output,
			CacheRead:  cacheRead,
			CacheWrite: cacheWrite,
			CostUSD:    cost,
			Priced:     priced,
			Category:   model.Classify("copilot", cacheRead > 0),
			SourceFile: path,
			CostBasis:  "calculated",
		})
	}
	if len(out) > 0 && ctx.State != nil {
		store.MarkScanned(ctx.State, []string{path})
	}
	return out
}

func tableExists(db *sql.DB, name string) bool {
	var n int
	_ = db.QueryRow(`select count(*) from sqlite_master where type='table' and name=?`, name).Scan(&n)
	return n > 0
}

func tableColumns(db *sql.DB, table string) []string {
	rows, err := db.Query("pragma table_info(" + table + ")")
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var cid int
		var name, typ string
		var notnull int
		var dflt any
		var pk int
		if rows.Scan(&cid, &name, &typ, &notnull, &dflt, &pk) == nil {
			out = append(out, name)
		}
	}
	return out
}

func pickCol(cols []string, names ...string) string {
	for _, n := range names {
		for _, c := range cols {
			if strings.EqualFold(c, n) {
				return c
			}
		}
	}
	return ""
}

func attrStr(a map[string]string, keys ...string) string {
	for _, k := range keys {
		if v, ok := a[k]; ok && v != "" {
			return v
		}
	}
	return ""
}

func attrInt(a map[string]string, keys ...string) int64 {
	for _, k := range keys {
		if v, ok := a[k]; ok {
			if n, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
				return n
			}
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				return int64(f)
			}
		}
	}
	return 0
}

func stringify(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []byte:
		return string(x)
	case nil:
		return ""
	default:
		return fmt.Sprint(x)
	}
}

func toInt64(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case float64:
		return int64(x)
	case []byte:
		n, _ := strconv.ParseInt(string(x), 10, 64)
		return n
	case string:
		n, _ := strconv.ParseInt(x, 10, 64)
		return n
	}
	return 0
}
