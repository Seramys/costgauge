// Package identity 按账号身份拆分 Claude 用量。
//
// Claude 转录里不记录是哪个账号写的，能拿到的只有「当前登录快照」。
// 所以每次扫描都把快照追加到 identity-log.v1.json（只在账号或组织变化时追加一行），
// 再把每条调用归给「它之前最后一次观察到的身份」。日志只存 sha256 前 12 位 hex，
// 不写原始 id、邮箱或 token。
package identity

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

const Schema = "meter.identity-log.v1"

// Unattributed 是首次观察之前那些会话的身份。
const Unattributed = "unattributed"

// Observation 是一次「扫描时看到的登录账号」。
type Observation struct {
	Hash      string    `json:"hash"`
	Label     string    `json:"label"`
	ConfigDir string    `json:"configDir,omitempty"`
	At        time.Time `json:"at"`
}

// Log 是磁盘上的身份观察日志。
type Log struct {
	Schema       string        `json:"schema"`
	Observations []Observation `json:"observations"`
}

func Path(dir string) string { return filepath.Join(dir, "identity-log.v1.json") }

// Hash 按 codeburn 的口径生成身份指纹：sha256(accountId + "\x00" + orgId) 的前 12 位 hex。
func Hash(accountID, orgID string) string {
	if accountID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte(accountID + "\x00" + orgID))
	return hex.EncodeToString(sum[:6])
}

// Load 读取日志；文件不存在或损坏时返回空日志。
func Load(dir string) Log {
	log := Log{Schema: Schema}
	data, err := os.ReadFile(Path(dir))
	if err != nil {
		return log
	}
	_ = json.Unmarshal(data, &log)
	if log.Schema == "" {
		log.Schema = Schema
	}
	return log
}

// Record 在当前账号或组织与「该配置目录上一次观察」不同时追加一行。
// 返回日志与是否新增。
func Record(dir, configDir, hash, label string, now time.Time) (Log, bool) {
	log := Load(dir)
	if hash == "" {
		return log, false
	}
	for i := len(log.Observations) - 1; i >= 0; i-- {
		o := log.Observations[i]
		if o.ConfigDir != configDir {
			continue
		}
		if o.Hash == hash {
			return log, false
		}
		break
	}
	log.Observations = append(log.Observations, Observation{
		Hash: hash, Label: label, ConfigDir: configDir, At: now,
	})
	_ = save(dir, log)
	return log, true
}

func save(dir string, log Log) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(log, "", "  ")
	if err != nil {
		return err
	}
	tmp := Path(dir) + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, Path(dir))
}

// SetLabel 本地重命名一个身份，写回日志里该 hash 的所有观察行。
func SetLabel(dir, hash, label string) (Log, bool) {
	log := Load(dir)
	found := false
	for i := range log.Observations {
		if log.Observations[i].Hash == hash {
			log.Observations[i].Label = label
			found = true
		}
	}
	if !found {
		return log, false
	}
	_ = save(dir, log)
	return log, true
}

// Label 返回身份的展示名：日志里的标签优先，同名冲突时追加 4 位 hex。
// 重命名保存在日志里，所以这里不用再读配置。
func Label(log Log, hash string) string {
	if hash == Unattributed || hash == "" {
		return Unattributed
	}
	base := ""
	for _, o := range log.Observations {
		if o.Hash == hash && o.Label != "" {
			base = o.Label
			break
		}
	}
	if base == "" {
		base = "account " + short(hash)
	}
	clash := false
	for _, o := range log.Observations {
		if o.Hash == hash || o.Label == "" {
			continue
		}
		if o.Label == base {
			clash = true
			break
		}
	}
	if clash {
		return base + " " + short(hash)
	}
	return base
}

func short(hash string) string {
	if len(hash) > 4 {
		return hash[:4]
	}
	return hash
}

// Apply 给事件打上按调用归因的身份。
// 规则：该调用时间点之前最后一次观察到的身份；没有观察则 unattributed。
// 只处理 Claude（其他工具不提供账号快照），其余事件保持原样。
func Apply(ev []model.Event, log Log) {
	if len(log.Observations) == 0 {
		return
	}
	obs := make([]Observation, len(log.Observations))
	copy(obs, log.Observations)
	sort.SliceStable(obs, func(i, j int) bool { return obs[i].At.Before(obs[j].At) })
	for i := range ev {
		e := &ev[i]
		if e.Tool != "claude" {
			continue
		}
		found := ""
		for _, o := range obs {
			if o.At.After(e.Time) {
				break
			}
			found = o.Hash
		}
		if found == "" {
			found = Unattributed
		}
		e.Identity = found
	}
}

// SessionIdentities 返回每条会话的身份（按首条消息时的观察）。
func SessionIdentities(ev []model.Event, log Log) map[string]string {
	first := map[string]model.Event{}
	for _, e := range ev {
		if e.SessionID == "" {
			continue
		}
		if cur, ok := first[e.SessionID]; !ok || e.Time.Before(cur.Time) {
			first[e.SessionID] = e
		}
	}
	out := map[string]string{}
	for id, e := range first {
		out[id] = e.Identity
	}
	return out
}

// Row 是 identity list 的一行：观察数、会话数、成本。
type Row struct {
	Hash         string    `json:"hash"`
	Label        string    `json:"label"`
	Observations int       `json:"observations"`
	FirstSeen    time.Time `json:"firstSeen"`
	LastSeen     time.Time `json:"lastSeen"`
	Sessions     int       `json:"sessions"`
	CostUSD      float64   `json:"costUsd"`
}

// List 汇总身份：观察记录 + 事件里的会话与成本。
func List(log Log, ev []model.Event) []Row {
	rows := map[string]*Row{}
	get := func(hash string) *Row {
		r, ok := rows[hash]
		if !ok {
			r = &Row{Hash: hash, Label: Label(log, hash)}
			rows[hash] = r
		}
		return r
	}
	for _, o := range log.Observations {
		r := get(o.Hash)
		r.Observations++
		if r.FirstSeen.IsZero() || o.At.Before(r.FirstSeen) {
			r.FirstSeen = o.At
		}
		if o.At.After(r.LastSeen) {
			r.LastSeen = o.At
		}
	}
	sessions := map[string]map[string]bool{}
	for _, e := range ev {
		hash := e.Identity
		if hash == "" {
			hash = Unattributed
		}
		r := get(hash)
		r.CostUSD += e.CostUSD
		if e.SessionID != "" {
			if sessions[hash] == nil {
				sessions[hash] = map[string]bool{}
			}
			sessions[hash][e.SessionID] = true
		}
	}
	out := make([]Row, 0, len(rows))
	for hash, r := range rows {
		r.Sessions = len(sessions[hash])
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CostUSD != out[j].CostUSD {
			return out[i].CostUSD > out[j].CostUSD
		}
		return out[i].Hash < out[j].Hash
	})
	return out
}
