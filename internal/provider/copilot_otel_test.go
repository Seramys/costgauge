package provider

import (
	"database/sql"
	"path/filepath"
	"testing"

	_ "modernc.org/sqlite"
)

func TestParseCopilotOTel(t *testing.T) {
	p := filepath.Join(t.TempDir(), "agent-traces.db")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(p))
	if err != nil {
		t.Fatal(err)
	}
	stmts := []string{
		`create table spans(span_id TEXT, start_time INTEGER)`,
		`create table span_attributes(span_id TEXT, key TEXT, value TEXT)`,
		`insert into spans values('span-1', 1763550000000)`,
		`insert into span_attributes values('span-1','gen_ai.usage.input_tokens','1000')`,
		`insert into span_attributes values('span-1','gen_ai.usage.output_tokens','200')`,
		`insert into span_attributes values('span-1','gen_ai.usage.cache_read.input_tokens','3000')`,
		`insert into span_attributes values('span-1','gen_ai.response.model','claude-sonnet-4-5')`,
		`insert into span_attributes values('span-1','gen_ai.conversation.id','conv-1')`,
	}
	for _, q := range stmts {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	db.Close()

	ev := parseCopilotOTel(Context{}, p)
	if len(ev) != 1 {
		t.Fatalf("want 1 event, got %d", len(ev))
	}
	e := ev[0]
	if e.Input != 1000 || e.Output != 200 || e.CacheRead != 3000 {
		t.Fatalf("bad tokens: %+v", e)
	}
	if e.SessionID != "conv-1" {
		t.Fatalf("bad session: %s", e.SessionID)
	}
	if !e.Priced || e.CostUSD <= 0 {
		t.Fatalf("not priced: %+v", e)
	}
	if e.CostBasis != "calculated" {
		t.Fatalf("bad basis: %s", e.CostBasis)
	}
}