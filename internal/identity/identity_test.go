package identity

import (
	"testing"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

func TestHashIsStableAndShort(t *testing.T) {
	a := Hash("acct-1", "org-1")
	if len(a) != 12 {
		t.Fatalf("hash 应为 12 位 hex，得到 %d 位", len(a))
	}
	if a != Hash("acct-1", "org-1") {
		t.Fatal("同输入应得到同 hash")
	}
	if a == Hash("acct-1", "org-2") {
		t.Fatal("换组织应换 hash")
	}
	if Hash("", "org") != "" {
		t.Fatal("空账号应返回空 hash")
	}
}

func TestRecordAppendsOnlyOnChange(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()

	log, added := Record(dir, "/cfg", "aaaa11112222", "Acme", now)
	if !added || len(log.Observations) != 1 {
		t.Fatal("首次观察应追加一行")
	}
	_, added = Record(dir, "/cfg", "aaaa11112222", "Acme", now.Add(time.Hour))
	if added {
		t.Fatal("同账号重复扫描不应追加")
	}
	_, added = Record(dir, "/cfg", "bbbb33334444", "Acme", now.Add(2*time.Hour))
	if !added {
		t.Fatal("换账号应追加一行")
	}
	log = Load(dir)
	if len(log.Observations) != 2 {
		t.Fatalf("应有 2 行观察，得到 %d", len(log.Observations))
	}
	if log.Observations[1].Hash != "bbbb33334444" {
		t.Fatal("新观察应记录新 hash")
	}
}

func TestApplyAttributesPerCall(t *testing.T) {
	base := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	log := Log{Schema: Schema, Observations: []Observation{
		{Hash: "aaaa11112222", Label: "Acme", ConfigDir: "/cfg", At: base},
		{Hash: "bbbb33334444", Label: "Acme", ConfigDir: "/cfg", At: base.Add(time.Hour)},
	}}
	ev := []model.Event{
		{Tool: "claude", Time: base.Add(-time.Minute)},         // 首次观察之前
		{Tool: "claude", Time: base.Add(10 * time.Minute)},     // 第一段
		{Tool: "claude", Time: base.Add(90 * time.Minute)},     // 第二段
		{Tool: "codex", Time: base.Add(90 * time.Minute)},      // 非 claude 不动
	}
	Apply(ev, log)
	if ev[0].Identity != Unattributed {
		t.Errorf("观察前应为 unattributed，得到 %q", ev[0].Identity)
	}
	if ev[1].Identity != "aaaa11112222" {
		t.Errorf("第一段应为第一个身份，得到 %q", ev[1].Identity)
	}
	if ev[2].Identity != "bbbb33334444" {
		t.Errorf("切换后应为第二个身份，得到 %q", ev[2].Identity)
	}
	if ev[3].Identity != "" {
		t.Errorf("非 claude 事件不应被改写，得到 %q", ev[3].Identity)
	}
}

func TestLabelClashGetsSuffix(t *testing.T) {
	log := Log{Schema: Schema, Observations: []Observation{
		{Hash: "aaaa11112222", Label: "Acme", ConfigDir: "/a"},
		{Hash: "bbbb33334444", Label: "Acme", ConfigDir: "/b"},
	}}
	la := Label(log, "aaaa11112222")
	lb := Label(log, "bbbb33334444")
	if la == lb {
		t.Fatalf("同名标签应带不同后缀，两者都是 %q", la)
	}
	if la != "Acme aaaa" || lb != "Acme bbbb" {
		t.Fatalf("后缀应为 hash 前 4 位，得到 %q / %q", la, lb)
	}
}

func TestSetLabelRenames(t *testing.T) {
	dir := t.TempDir()
	_, _ = Record(dir, "/cfg", "aaaa11112222", "Acme", time.Now())
	if _, ok := SetLabel(dir, "aaaa11112222", "Work"); !ok {
		t.Fatal("重命名应成功")
	}
	log := Load(dir)
	if got := Label(log, "aaaa11112222"); got != "Work" {
		t.Fatalf("重命名后标签应为 Work，得到 %q", got)
	}
	if _, ok := SetLabel(dir, "ffff00000000", "Nope"); ok {
		t.Fatal("未知 hash 不应成功")
	}
}

func TestUnattributedLabel(t *testing.T) {
	log := Log{Schema: Schema}
	if got := Label(log, Unattributed); got != Unattributed {
		t.Fatalf("未归因的标签应为 %q，得到 %q", Unattributed, got)
	}
}
