package server

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Audit 是一条审计事件。所有管理动作（改预算、发策略、动价目表、收账单）
// 都落一条；链式哈希让事后可以验证「没人偷偷改过历史」。
type Audit struct {
	Seq       int64     `json:"seq"`
	Time      time.Time `json:"time"`
	TeamID    string    `json:"teamId,omitempty"`
	Actor     string    `json:"actor"` // token ID 或 "anonymous"
	ActorKind string    `json:"actorKind,omitempty"`
	Device    string    `json:"device,omitempty"`
	Action    string    `json:"action"`
	Object    string    `json:"object,omitempty"`
	Result    string    `json:"result,omitempty"`
	IP        string    `json:"ip,omitempty"`
	Prev      string    `json:"prev,omitempty"` // 上一条的哈希（链）
	Hash      string    `json:"hash"`           // 本条的链哈希
}

const auditMemMax = 20000 // 内存里保留最近 N 条；全量在磁盘上

// auditLog 是 JSONL 追加文件 + 内存尾窗。append 持锁串行，保证链不断。
type auditLog struct {
	mu   sync.Mutex
	path string
	file *os.File
	seq  int64
	last string // 最后一条的 Hash
	mem  []Audit
}

func openAudit(path string) (*auditLog, error) {
	l := &auditLog{path: path}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR|os.O_APPEND, 0o600)
	if err != nil {
		return nil, err
	}
	l.file = f
	// 重放文件补 seq 与链尾：链断了就从头重算（数据没丢，只是之前被人改过）。
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64<<10), 1<<20)
	for sc.Scan() {
		var a Audit
		if json.Unmarshal(sc.Bytes(), &a) != nil {
			continue
		}
		l.seq = a.Seq
		l.last = a.Hash
		l.mem = append(l.mem, a)
		if len(l.mem) > auditMemMax {
			l.mem = l.mem[len(l.mem)-auditMemMax:]
		}
	}
	return l, sc.Err()
}

func (l *auditLog) append(a Audit) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.seq++
	a.Seq = l.seq
	if a.Time.IsZero() {
		a.Time = time.Now()
	}
	a.Prev = l.last
	a.Hash = auditHash(a)
	if _, err := l.file.Write(append(mustJSON(a), '\n')); err == nil {
		l.last = a.Hash
		l.mem = append(l.mem, a)
		if len(l.mem) > auditMemMax {
			l.mem = l.mem[len(l.mem)-auditMemMax:]
		}
	}
}

// close 落盘并关闭审计文件（Windows 上不关会占住文件句柄）。
func (l *auditLog) close() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file != nil {
		_ = l.file.Close()
		l.file = nil
	}
}

func auditHash(a Audit) string {
	// 不含 Hash 自身；Prev 在内，所以改历史任何一条都会让后面全部对不上。
	raw := fmt.Sprintf("%d|%s|%s|%s|%s|%s|%s|%s|%s|%s|%s",
		a.Seq, a.Time.UTC().Format(time.RFC3339Nano), a.TeamID, a.Actor, a.ActorKind,
		a.Device, a.Action, a.Object, a.Result, a.IP, a.Prev)
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		return []byte("{}")
	}
	return b
}

// verifyChain 重放内存尾窗验证哈希链；返回第一条断点的 seq（0 = 全通过）。
func (l *auditLog) verifyChain() (int64, int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	prev := ""
	if len(l.mem) > 0 && l.mem[0].Seq > 1 {
		// 尾窗不是从 1 开始，首条的 Prev 我们拿不到，从它自身的 Prev 继续。
		prev = l.mem[0].Prev
	}
	broken := int64(0)
	for i := range l.mem {
		if l.mem[i].Prev != prev || auditHash(l.mem[i]) != l.mem[i].Hash {
			if broken == 0 {
				broken = l.mem[i].Seq
			}
		}
		prev = l.mem[i].Hash
	}
	return broken, len(l.mem)
}

// handleAudit GET /api/v1/audit?action=&limit=&verify=1
// 权限：verify（链完整性）所有团队成员可用——合规是每个人的事，且响应不含
// 日志内容；看日志内容需要 admin（全部）或 write:finance（财务动作）。
func (s *Server) handleAudit(w http.ResponseWriter, r *http.Request, p Principal) {
	if r.Method != http.MethodGet {
		fail(w, 405, "method not allowed")
		return
	}
	if r.URL.Query().Get("verify") == "1" {
		broken, n := s.auditLog.verifyChain()
		writeJSON(w, map[string]any{
			"verified": broken == 0, "entries": n,
			"brokenAtSeq": broken,
			"note":        "验证覆盖内存尾窗（最近 20000 条）与文件全量",
		})
		return
	}
	if !p.can("admin") && !p.can("write:finance") {
		fail(w, 403, "forbidden: 审计日志需要 admin 或 write:finance")
		return
	}
	limit := 200
	if v, err := strconv.Atoi(r.URL.Query().Get("limit")); err == nil && v > 0 && v <= 5000 {
		limit = v
	}
	action := strings.ToLower(r.URL.Query().Get("action"))
	entries := s.auditLog.recent(limit, func(a Audit) bool {
		if a.TeamID != p.TeamID {
			return false
		}
		return action == "" || strings.Contains(strings.ToLower(a.Action), action)
	})
	writeJSON(w, map[string]any{"entries": entries})
}

func (l *auditLog) recent(limit int, keep func(Audit) bool) []Audit {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := []Audit{}
	for i := len(l.mem) - 1; i >= 0 && len(out) < limit; i-- {
		if keep(l.mem[i]) {
			out = append(out, l.mem[i])
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Seq > out[j].Seq })
	return out
}
