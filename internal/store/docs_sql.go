package store

import (
	"database/sql"
	"encoding/json"
	"time"
)

// sqlDocs 是 Postgres / SQLite 共用的文档存储实现。
type sqlDocs struct {
	db       *sql.DB
	upsertDO bool // Postgres 用 on conflict do update；SQLite 用 insert or replace
}

// DocsDDL 是 Postgres / SQLite 共用的文档表建表语句。
const DocsDDL = `create table if not exists meter_docs (
  kind text not null,
  key text not null,
  doc text not null,
  updated_at bigint not null,
  primary key (kind, key)
)`

func (d *sqlDocs) Put(kind, key string, doc any) error {
	data, err := json.Marshal(doc)
	if err != nil {
		return err
	}
	if d.upsertDO {
		_, err = d.db.Exec(`insert into meter_docs (kind, key, doc, updated_at) values ($1,$2,$3,$4)
			on conflict (kind, key) do update set doc = excluded.doc, updated_at = excluded.updated_at`,
			kind, key, string(data), time.Now().UnixMilli())
		return err
	}
	_, err = d.db.Exec(`insert or replace into meter_docs (kind, key, doc, updated_at) values (?,?,?,?)`,
		kind, key, string(data), time.Now().UnixMilli())
	return err
}

func (d *sqlDocs) Get(kind, key string, out any) (bool, error) {
	q := `select doc from meter_docs where kind = $1 and key = $2`
	if !d.upsertDO {
		q = `select doc from meter_docs where kind = ? and key = ?`
	}
	var raw []byte
	err := d.db.QueryRow(q, kind, key).Scan(&raw)
	if err != nil {
		if err == sql.ErrNoRows {
			return false, nil
		}
		return false, err
	}
	return true, json.Unmarshal(raw, out)
}

func (d *sqlDocs) Docs(kind string) ([]json.RawMessage, error) {
	q := `select doc from meter_docs where kind = $1 order by key`
	if !d.upsertDO {
		q = `select doc from meter_docs where kind = ? order by key`
	}
	rows, err := d.db.Query(q, kind)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []json.RawMessage{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		out = append(out, json.RawMessage(raw))
	}
	return out, rows.Err()
}

func (d *sqlDocs) Delete(kind, key string) error {
	q := `delete from meter_docs where kind = $1 and key = $2`
	if !d.upsertDO {
		q = `delete from meter_docs where kind = ? and key = ?`
	}
	_, err := d.db.Exec(q, kind, key)
	return err
}

func (d *sqlDocs) Close() error { return nil }

var _ DocStore = (*sqlDocs)(nil)
