package quota

import (
	"database/sql"
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"

	_ "modernc.org/sqlite"
)

func base64Decode(s string) ([]byte, error) { return base64.StdEncoding.DecodeString(s) }

func sqliteDSN(path string) string {
	p := filepath.ToSlash(path)
	if runtime.GOOS == "windows" && len(p) > 1 && p[1] == ':' {
		p = "/" + p
	}
	return "file:" + p + "?mode=ro"
}

// cursorAccessToken 只读地取 Cursor state.vscdb 里的 cursorAuth/accessToken。
// 读不到返回空字符串；数据库被占用返回 error（调用方据此区分「未登录」）。
func cursorAccessToken(dbPath string) (string, error) {
	if _, err := os.Stat(dbPath); err != nil {
		return "", nil
	}
	db, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		return "", err
	}
	defer db.Close()
	var value any
	if err := db.QueryRow(`SELECT CAST(value AS BLOB) FROM ItemTable WHERE key = ? LIMIT 1`, "cursorAuth/accessToken").Scan(&value); err != nil {
		if err == sql.ErrNoRows {
			return "", nil
		}
		return "", err
	}
	switch v := value.(type) {
	case string:
		return trimSpace(v), nil
	case []byte:
		return trimSpace(string(v)), nil
	}
	return "", nil
}

func trimSpace(s string) string {
	start, end := 0, len(s)
	for start < end && (s[start] == ' ' || s[start] == '\n' || s[start] == '\r' || s[start] == '\t' || s[start] == 0) {
		start++
	}
	for end > start && (s[end-1] == ' ' || s[end-1] == '\n' || s[end-1] == '\r' || s[end-1] == '\t' || s[end-1] == 0) {
		end--
	}
	return s[start:end]
}
