package store

import (
	"database/sql"
	"encoding/json"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"

	"github.com/meter-dev/meter/internal/model"
)

type Postgres struct {
	db *sql.DB
}

func NewPostgres(dsn string) (*Postgres, error) {
	db, err := sql.Open("pgx", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	if err := db.Ping(); err != nil {
		db.Close()
		return nil, err
	}
	p := &Postgres{db: db}
	if err := p.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return p, nil
}

// migrate 建表并补齐 v2 列。
//
// v1 只有 18 个热字段列，Identity / AggregateOnly / ListCostUSD / Requests /
// WebSearch / Retained / Route 等在往返中全部丢失——Postgres 模式下网关聚合行
// 会因此被重复计入总额。v2 起每行额外保存完整事件（raw），读的时候以 raw 为准，
// 热字段列只用于索引和就地筛查。add column if not exists 对已有的 v1 表原地升级。
func (p *Postgres) migrate() error {
	_, err := p.db.Exec(`
create table if not exists meter_events (
  id text primary key,
  time timestamptz not null,
  tool text not null default '',
  provider text not null default '',
  model text not null default '',
  project text not null default '',
  cwd text not null default '',
  session_id text not null default '',
  input_tokens bigint not null default 0,
  output_tokens bigint not null default 0,
  cache_read_tokens bigint not null default 0,
  cache_write_tokens bigint not null default 0,
  cost_usd double precision not null default 0,
  priced boolean not null default false,
  category text not null default '',
  source_file text not null default '',
  device_id text not null default '',
  cost_basis text not null default ''
);
alter table meter_events add column if not exists team_id text not null default '';
alter table meter_events add column if not exists member_id text not null default '';
alter table meter_events add column if not exists price_version int not null default 0;
alter table meter_events add column if not exists client_cost_usd double precision not null default 0;
alter table meter_events add column if not exists raw jsonb;
create index if not exists meter_events_time_idx on meter_events (time);
create index if not exists meter_events_project_idx on meter_events (project);
create index if not exists meter_events_team_time_idx on meter_events (team_id, time);
create index if not exists meter_events_team_member_time_idx on meter_events (team_id, member_id, time);
create index if not exists meter_events_device_idx on meter_events (device_id);
create table if not exists meter_state (
  id int primary key check (id = 1),
  doc jsonb not null
);`)
	return err
}

func (p *Postgres) Append(events []model.Event) (int, error) {
	if len(events) == 0 {
		return 0, nil
	}
	tx, err := p.db.Begin()
	if err != nil {
		return 0, err
	}
	stmt := `insert into meter_events
		(id,time,tool,provider,model,project,cwd,session_id,input_tokens,output_tokens,
		 cache_read_tokens,cache_write_tokens,cost_usd,priced,category,source_file,device_id,cost_basis,
		 team_id,member_id,price_version,client_cost_usd,raw)
		values ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20,$21,$22,$23::jsonb)
		on conflict (id) do nothing`
	n := 0
	for _, e := range events {
		id := e.Key()
		raw, err := json.Marshal(e)
		if err != nil {
			continue
		}
		res, err := tx.Exec(stmt,
			id, e.Time, e.Tool, e.Provider, e.Model, e.Project, e.CWD, e.SessionID,
			e.Input, e.Output, e.CacheRead, e.CacheWrite, e.CostUSD, e.Priced,
			e.Category, e.SourceFile, e.DeviceID, e.CostBasis,
			e.TeamID, e.MemberID, e.PriceVersion, e.ClientCostUSD, string(raw))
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

const pgSelect = `select id,time,tool,provider,model,project,cwd,session_id,input_tokens,output_tokens,
		cache_read_tokens,cache_write_tokens,cost_usd,priced,category,source_file,device_id,cost_basis,
		team_id,member_id,price_version,client_cost_usd,raw from meter_events`

func (p *Postgres) All() ([]model.Event, error) {
	return p.query(pgSelect + " order by time")
}

func (p *Postgres) Range(from, to time.Time) ([]model.Event, error) {
	return p.query(pgSelect+` where ($1::timestamptz is null or time >= $1)
		and ($2::timestamptz is null or time <= $2) order by time`, from, to)
}

func (p *Postgres) query(q string, args ...any) ([]model.Event, error) {
	rows, err := p.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []model.Event{}
	for rows.Next() {
		e, err := scanEvent(rows.Scan)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// scanEvent 读一行事件。有 raw（v2 写入）就整篇解码，字段一个不丢；
// 没有 raw 的 v1 旧行退回热字段列。
func scanEvent(scan func(dest ...any) error) (model.Event, error) {
	var e model.Event
	var id string
	var raw []byte
	var teamID, memberID string
	var priceVersion int
	var clientCost float64
	if err := scan(&id, &e.Time, &e.Tool, &e.Provider, &e.Model, &e.Project, &e.CWD, &e.SessionID,
		&e.Input, &e.Output, &e.CacheRead, &e.CacheWrite, &e.CostUSD, &e.Priced,
		&e.Category, &e.SourceFile, &e.DeviceID, &e.CostBasis,
		&teamID, &memberID, &priceVersion, &clientCost, &raw); err != nil {
		return e, err
	}
	if len(raw) > 0 && json.Valid(raw) {
		if err := json.Unmarshal(raw, &e); err == nil && e.ID != "" {
			return e, nil
		}
	}
	e.ID = id
	e.TeamID, e.MemberID, e.PriceVersion, e.ClientCostUSD = teamID, memberID, priceVersion, clientCost
	return e, nil
}

// Update 按 ID 原地更新事件，单个事务，要么全改要么全不改。
func (p *Postgres) Update(events []model.Event) error {
	if len(events) == 0 {
		return nil
	}
	tx, err := p.db.Begin()
	if err != nil {
		return err
	}
	stmt := `update meter_events set
		time=$2,tool=$3,provider=$4,model=$5,project=$6,cwd=$7,session_id=$8,input_tokens=$9,output_tokens=$10,
		cache_read_tokens=$11,cache_write_tokens=$12,cost_usd=$13,priced=$14,category=$15,source_file=$16,device_id=$17,cost_basis=$18,
		team_id=$19,member_id=$20,price_version=$21,client_cost_usd=$22,raw=$23::jsonb
		where id=$1`
	st, err := tx.Prepare(stmt)
	if err != nil {
		_ = tx.Rollback()
		return err
	}
	for _, e := range events {
		raw, err := json.Marshal(e)
		if err != nil {
			_ = st.Close()
			_ = tx.Rollback()
			return err
		}
		if _, err := st.Exec(e.Key(), e.Time, e.Tool, e.Provider, e.Model, e.Project, e.CWD, e.SessionID,
			e.Input, e.Output, e.CacheRead, e.CacheWrite, e.CostUSD, e.Priced,
			e.Category, e.SourceFile, e.DeviceID, e.CostBasis,
			e.TeamID, e.MemberID, e.PriceVersion, e.ClientCostUSD, string(raw)); err != nil {
			_ = st.Close()
			_ = tx.Rollback()
			return err
		}
	}
	_ = st.Close()
	return tx.Commit()
}

func (p *Postgres) Clear() error {
	_, err := p.db.Exec(`delete from meter_events`)
	return err
}

func (p *Postgres) Prune(days int) (int, error) {
	if days <= 0 {
		return 0, nil
	}
	cut := time.Now().AddDate(0, 0, -days)
	res, err := p.db.Exec(`delete from meter_events where time < $1`, cut)
	if err != nil {
		return 0, err
	}
	n, _ := res.RowsAffected()
	return int(n), nil
}

func (p *Postgres) LoadState() State {
	st := State{Files: map[string]Cursor{}}
	var raw []byte
	if err := p.db.QueryRow(`select doc from meter_state where id = 1`).Scan(&raw); err != nil {
		return st
	}
	_ = json.Unmarshal(raw, &st)
	if st.Files == nil {
		st.Files = map[string]Cursor{}
	}
	return st
}

func (p *Postgres) SaveState(st State) error {
	data, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = p.db.Exec(`insert into meter_state (id, doc) values (1, $1)
		on conflict (id) do update set doc = excluded.doc`, data)
	return err
}

func (p *Postgres) Close() error { return p.db.Close() }

// Docs 返回同一连接上的文档存储。
func (p *Postgres) Docs() DocStore {
	if _, err := p.db.Exec(DocsDDL); err == nil {
		return NewSQLDocs(p.db, true)
	}
	return nil
}
