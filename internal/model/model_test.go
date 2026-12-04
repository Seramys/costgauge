package model

import (
	"testing"
	"time"
)

func at(h int) time.Time { return time.Date(2026, 3, 2, h, 0, 0, 0, time.UTC) }

// 会话的身份取「首条带身份的消息」，而不是最后一条：/login 切换后
// 后半段属于新账号，但会话视图仍归到开始时那个账号。
func TestAggregateUsesFirstMessageIdentity(t *testing.T) {
	ev := []Event{
		{SessionID: "s1", Time: at(10), Tool: "claude", Identity: "aaaa11112222", CostUSD: 1},
		{SessionID: "s1", Time: at(11), Tool: "claude", Identity: "bbbb33334444", CostUSD: 2},
		{SessionID: "s1", Time: at(9), Tool: "claude", Identity: "aaaa11112222", CostUSD: 3},
	}
	sessions := Aggregate(ev)
	if len(sessions) != 1 {
		t.Fatalf("sessions = %d", len(sessions))
	}
	if got := sessions[0].Identity; got != "aaaa11112222" {
		t.Fatalf("会话身份应取首条消息的账号，得到 %q", got)
	}
}

func TestAggregateIgnoresEmptyIdentity(t *testing.T) {
	ev := []Event{
		{SessionID: "s1", Time: at(10), Tool: "codex", CostUSD: 1},
		{SessionID: "s1", Time: at(11), Tool: "claude", Identity: "aaaa11112222", CostUSD: 1},
	}
	sessions := Aggregate(ev)
	if got := sessions[0].Identity; got != "aaaa11112222" {
		t.Fatalf("空身份不应覆盖已归因的身份，得到 %q", got)
	}
}
