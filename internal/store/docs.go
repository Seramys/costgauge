package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// DocStore 是元数据的文档存储：设备绑定、策略版本、预算、告警、账单、关账快照
// 都以「kind + key → JSON 文档」的形式落在这里。JSON 目录、SQLite、Postgres
// 各有一份实现，业务代码不感知。
//
// 与事件存储分开，是因为元数据的生命周期不同：事件按保留期滚动删除，
// 关账快照和账单要永久保留，并且要能整篇读出做哈希核对。
type DocStore interface {
	Put(kind, key string, doc any) error
	Get(kind, key string, out any) (bool, error)
	// Docs 返回一个 kind 下的全部文档，按 key 排序。
	Docs(kind string) ([]json.RawMessage, error)
	Delete(kind, key string) error
	Close() error
}

// LoadDocs 把一个 kind 下的全部文档解码成切片。
func LoadDocs[T any](ds DocStore, kind string) ([]T, error) {
	raw, err := ds.Docs(kind)
	if err != nil {
		return nil, err
	}
	out := make([]T, 0, len(raw))
	for _, r := range raw {
		var v T
		if err := json.Unmarshal(r, &v); err != nil {
			continue
		}
		out = append(out, v)
	}
	return out, nil
}

// ---------------- 文件实现 ----------------

type fileDocs struct {
	dir string
}

// NewFileDocs 在 dir/docs 下按 kind 分目录存文档。
func NewFileDocs(dir string) DocStore {
	return &fileDocs{dir: filepath.Join(dir, "docs")}
}

// safeKey 只保留文件系统安全的字符，其余按字节转成 %XX，保证不同的 key 不会撞文件。
func safeKey(key string) string {
	var b strings.Builder
	for i := 0; i < len(key); i++ {
		c := key[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_' {
			b.WriteByte(c)
			continue
		}
		fmt.Fprintf(&b, "%%%02X", c)
	}
	return b.String()
}

func (f *fileDocs) path(kind, key string) string {
	return filepath.Join(f.dir, safeKey(kind), safeKey(key)+".json")
}

func (f *fileDocs) Put(kind, key string, doc any) error {
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	p := f.path(kind, key)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (f *fileDocs) Get(kind, key string, out any) (bool, error) {
	data, err := os.ReadFile(f.path(kind, key))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, err
	}
	return true, json.Unmarshal(data, out)
}

func (f *fileDocs) Docs(kind string) ([]json.RawMessage, error) {
	dir := filepath.Join(f.dir, safeKey(kind))
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []json.RawMessage{}, nil
		}
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		names = append(names, e.Name())
	}
	sort.Strings(names)
	out := make([]json.RawMessage, 0, len(names))
	for _, n := range names {
		data, err := os.ReadFile(filepath.Join(dir, n))
		if err != nil {
			continue
		}
		if json.Valid(data) {
			out = append(out, json.RawMessage(data))
		}
	}
	return out, nil
}

func (f *fileDocs) Delete(kind, key string) error {
	err := os.Remove(f.path(kind, key))
	if err != nil && errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}

func (f *fileDocs) Close() error { return nil }

var _ DocStore = (*fileDocs)(nil)

// NewSQLDocs 在已有的 SQL 连接上建文档表并返回文档存储。
// upsertDO 为 true 走 Postgres 的 on conflict do update，false 走 SQLite 的 insert or replace。
func NewSQLDocs(db *sql.DB, upsertDO bool) DocStore {
	return &sqlDocs{db: db, upsertDO: upsertDO}
}
