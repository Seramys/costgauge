package guard

import (
	"testing"
	"time"

	"github.com/meter-dev/meter/internal/config"
	"github.com/meter-dev/meter/internal/model"
)

func testCfg() *config.Config {
	return &config.Config{
		Guard: config.GuardConfig{
			SoftCapUSD: 1, HardCapUSD: 5, CheckpointUSD: 2,
			LoopWarn: 2, LoopStop: 3, RetryWarn: 2, RetryStop: 3,
		},
	}
}

func setHome(t *testing.T) {
	t.Helper()
	t.Setenv("METER_HOME", t.TempDir())
}

func TestHardCapBlocks(t *testing.T) {
	setHome(t)
	cfg := testCfg()
	events := []model.Event{{SessionID: "s1", CostUSD: 6, Time: time.Now()}}
	d, _ := Check(cfg, events, "s1", "Bash", map[string]any{"command": "ls"}, time.Now())
	if !d.Block {
		t.Fatalf("expected block at hard cap, got %+v", d)
	}
}

func TestSoftCapWarnsOnce(t *testing.T) {
	setHome(t)
	cfg := testCfg()
	events := []model.Event{{SessionID: "s2", CostUSD: 1.5, Time: time.Now()}}
	d, _ := Check(cfg, events, "s2", "Read", map[string]any{"file_path": "a"}, time.Now())
	if d.Block || d.Warn == "" {
		t.Fatalf("expected warn, got %+v", d)
	}
	d2, _ := Check(cfg, events, "s2", "Read", map[string]any{"file_path": "b"}, time.Now())
	if d2.Warn != "" {
		t.Fatalf("soft cap should warn only once, got %q", d2.Warn)
	}
}

func TestLoopDetection(t *testing.T) {
	setHome(t)
	cfg := testCfg()
	input := map[string]any{"file_path": "same.go"}
	var d Decision
	for i := 0; i < 3; i++ {
		d, _ = Check(cfg, nil, "s3", "Read", input, time.Now())
	}
	if !d.Block {
		t.Fatalf("expected loop block, got %+v", d)
	}
}

func TestLoopResetsOnDifferentInput(t *testing.T) {
	setHome(t)
	cfg := testCfg()
	for i := 0; i < 2; i++ {
		Check(cfg, nil, "s4", "Read", map[string]any{"file_path": "a.go"}, time.Now())
	}
	d, _ := Check(cfg, nil, "s4", "Read", map[string]any{"file_path": "b.go"}, time.Now())
	if d.Block {
		t.Fatal("different input should reset streak")
	}
}

func TestRetryDetection(t *testing.T) {
	setHome(t)
	cfg := testCfg()
	input := map[string]any{"command": "npm test"}
	var d Decision
	for i := 0; i < 3; i++ {
		d, _ = Check(cfg, nil, "s5", "Bash", input, time.Now())
	}
	if !d.Block {
		t.Fatalf("expected retry block, got %+v", d)
	}
}

func TestAllowLiftsAllStops(t *testing.T) {
	setHome(t)
	cfg := testCfg()
	if err := Allow("s6", time.Hour, time.Now()); err != nil {
		t.Fatal(err)
	}
	d, _ := Check(cfg, []model.Event{{SessionID: "s6", CostUSD: 2}}, "s6", "Read", map[string]any{"file_path": "x"}, time.Now())
	if d.Block || d.Warn != "" {
		t.Fatalf("allowed session should not warn, got %+v", d)
	}
	// 放行期间硬上限与循环停止都解除。
	d, _ = Check(cfg, []model.Event{{SessionID: "s6", CostUSD: 9}}, "s6", "Read", map[string]any{"file_path": "y"}, time.Now())
	if d.Block {
		t.Fatal("hard cap should be lifted by guard allow")
	}
	input := map[string]any{"file_path": "loop.go"}
	for i := 0; i < 5; i++ {
		d, _ = Check(cfg, nil, "s6", "Read", input, time.Now())
	}
	if d.Block {
		t.Fatal("loop stop should be lifted by guard allow")
	}
	// 放行过期后重新生效。
	if err := Allow("s6", -time.Minute, time.Now()); err != nil {
		t.Fatal(err)
	}
	d, _ = Check(cfg, []model.Event{{SessionID: "s6", CostUSD: 9}}, "s6", "Read", map[string]any{"file_path": "z"}, time.Now())
	if !d.Block {
		t.Fatal("hard cap must apply after allow expires")
	}
}

func TestCheckpointOnlyWhenNoDelivery(t *testing.T) {
	setHome(t)
	cfg := testCfg()
	now := time.Now()
	// 有编辑：不提示。
	events := []model.Event{{SessionID: "s7", CostUSD: 3, Time: now, Tools: []string{"Edit"}}}
	if msg := Checkpoint(cfg, events, "s7", now); msg != "" {
		t.Fatalf("unexpected checkpoint: %s", msg)
	}
	// 无编辑：提示且只提示一次。
	events = []model.Event{{SessionID: "s8", CostUSD: 3, Time: now, Tools: []string{"Read"}}}
	if msg := Checkpoint(cfg, events, "s8", now); msg == "" {
		t.Fatal("expected checkpoint message")
	}
	if msg := Checkpoint(cfg, events, "s8", now); msg != "" {
		t.Fatal("checkpoint should fire once")
	}
}

func TestStatusline(t *testing.T) {
	now := time.Now()
	events := []model.Event{
		{SessionID: "s9", CostUSD: 1.25, Time: now},
		{SessionID: "other", CostUSD: 2, Time: now},
	}
	got := Statusline(events, "s9", now)
	if got != "meter $1.25 会话 · $3.25 今日" {
		t.Fatalf("got %q", got)
	}
}
