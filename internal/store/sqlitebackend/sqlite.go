package sqlitebackend

import (
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"github.com/meter-dev/meter/internal/model"
	"github.com/meter-dev/meter/internal/store"
)

// SQLite 是单机部署的嵌入式事件库：有主键去重和时间/团队/成员索引，
// 不需要外部服务，也不像 JSONL 那样每次去重都要重读全表。
type SQLite struct {
	db *sql.DB
}

func NewSQLite(path string) (*SQLite, error) {
	dsn := "file:" + filepath.ToSlash(path) + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// modernc/sqlite 的写是串行的；单连接避免并发写触发 SQLITE_BUSY。
	db.SetMaxOpenConns(1)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	s := &SQLite{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

func (s *SQLite) migrate() error {
	_, err := s.db.Exec(`
create table if not exists meter_events (
  id text primary key,
  time integer not null,
  device_id text not null default '',
  team_id text not null default '',
  member_id text not null default '',
  cost_usd real not null default 0,
  doc text not null
);
create index if not exists meter_events_time_idx on meter_events (time);
create index if not exists meter_events_team_time_idx on meter_events (team_id, time);
create index if not exists meter_events_team_member_time_idx on meter_events (team_id, member_id, time);
create index if not exists meter_events_device_idx on meter_events (device_id);
create table if not exists meter_state (
  id integer primary key check (id = 1),
  doc text not null
);`)
	return err
}

func (s *SQLite) Append(events []model.Event) (int, error) {
	if len(events) == 0 {
		return 0, nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return 0, err
	}
	stmt, err := tx.Prepare(`insert or ignore into meter_events (id, time, device_id, team_id, member_id, cost_usd, doc)
		values (?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		_ = tx.Rollback()
		return 0, err
	}
	defer stmt.Close()
	n := 0
	for _, e := range events {
		raw, err := json.Marshal(e)
		if err != nil {
			continue
		}
		res, err := stmt.Exec(e.Key(), e.Time.UnixMilli(), e.DeviceID, e.TeamID, e.MemberID, e.CostUSD, string(raw))
		if err != nil {
			_ = tx.Rollback()
			return 0, err
		}
		if rows, _ := res.RowsAffected(); rows > 0 {
			n++
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return n, nil
}

func (s *SQLite) All() ([]model.Event, error) {
	return s.query(`select doc from meter_events order by time, rowid`)
}

func (s *SQLite) Range(from, to time.Time) ([]model.Event, error) {
	q := `select doc from meter_events where 1 = 1`
	var args []any
	if !from.IsZero() {
		q += ` and time >= ?`
		args = append(args, from.UnixMilli())
	}
	if !to.IsZero() {
		q += ` and time <= ?`
		args = append(args, to.UnixMilli())
	}
	return s.query(q+" order by time, rowid", args...)
}

func (s *SQLite) query(q string, args ...any) ([]model.Event, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Event{}
	for rows.Next() {
		var raw string
		var e model.Event
		if err := rows.Scan(&raw); err != nil {
			return nil, err
		}
		if json.Unmarshal([]byte(raw), &e) == nil {
			out = append(out, e)
		}
	}
	return out, rows.Err()
}

// Update 按 ID 原地更新事件，单个事务。
func (s *SQLite) Update(events []model.Event) error {
	if len(events) == 0 {
		return nil
	}
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`update meter_events set time=?, device_id=?, team_id=?, member_id=?, cost_usd=?, doc=? where id=?`)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	defer stmt.Close()
	for _, e := range events {
		raw, err := json.Marshal(e)
		if err != nil {
			_ = tx.Rollback()
			return err
		}
		if _, err := stmt.Exec(e.Time.UnixMilli(), e.DeviceID, e.TeamID, e.MemberID, e.CostUSD, string(raw), e.Key()); err != nil {
			_ = tx.Rollback()
			return err
		}
	}
	return tx.Commit()
}

func (s *SQLite) Clear() error {
	_, err := s.db.Exec(`delete from meter_events`)
	return err
}

func (s *SQLite) Prune(days int) (int, error) {
	if days <= 0 {
		return 0, nil
	}
	cut := time.Now().AddDate(0, 0, -days).UnixMilli()
	res, err := s.db.Exec(`delete from meter_events where time < ?`, cut)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (s *SQLite) LoadState() store.State {
	st := store.State{Files: map[string]store.Cursor{}}
	var raw string
	if err := s.db.QueryRow(`select doc from meter_state where id = 1`).Scan(&raw); err != nil {
		return st
	}
	_ = json.Unmarshal([]byte(raw), &st)
	if st.Files == nil {
		st.Files = map[string]store.Cursor{}
	}
	return st
}

func (s *SQLite) SaveState(st store.State) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`insert or replace into meter_state (id, doc) values (1, ?)`, string(data))
	return err
}

func (s *SQLite) Close() error { return s.db.Close() }

func init() {
	store.RegisterEngine("sqlite:", func(dir, dsn string) (store.Backend, store.DocStore, error) {
		path := strings.TrimSpace(strings.TrimPrefix(dsn, "sqlite:"))
		if path == "" {
			path = "meter.db"
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(dir, path)
		}
		s, err := NewSQLite(path)
		if err != nil {
			return nil, nil, err
		}
		if _, err := s.db.Exec(store.DocsDDL); err != nil {
			s.Close()
			return nil, nil, err
		}
		return s, store.NewSQLDocs(s.db, false), nil
	})
}
