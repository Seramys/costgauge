package quota

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// Devin 的计划额度只从 Devin CLI 自己留的缓存里读：
// ~/.cache/devin/cli/user_status.<identity digest>.bin，外层是 JSON
// {version, fetched_at_secs, payload}，payload 是 base64 protobuf。
// 不发网络请求、不要 API key；数字有多新，取决于 CLI 上次跑的时间。
//
// 载荷里还有账号邮箱与姓名。只走计划状态消息（字段 13），只读：
//   13.1.2 计划名，13.14 / 13.15 日 / 周额度剩余百分比（-1 = 不限），
//   13.17 / 13.18 日 / 周重置时间（unix 秒）。
const (
	devinMaxCacheBytes   = 16 << 20
	devinMaxResetAhead   = 400 * 86400
	devinMaxClockSkewSec = 300
)

func devinCacheDir() string {
	return filepath.Join(homeDir(), ".cache", "devin", "cli")
}

type devinField struct {
	wire  int
	value int64
	bytes []byte
}

type devinEnvelope struct {
	version      any
	fetchedAtSec int64
	payload      string
}

func readDevin(ctx context.Context) Provider {
	p := empty("devin", "Devin", ConnDisconnected)
	entries, err := os.ReadDir(devinCacheDir())
	if err != nil {
		p.Notes = append(p.Notes, "运行一次 Devin CLI 完成登录")
		return p
	}
	names := []string{}
	for _, e := range entries {
		n := e.Name()
		if e.IsDir() || !strings.HasPrefix(n, "user_status.") || !strings.HasSuffix(n, ".bin") {
			continue
		}
		names = append(names, n)
	}
	if len(names) == 0 {
		p.Notes = append(p.Notes, "运行一次 Devin CLI 完成登录")
		return p
	}
	// 每个登录身份一个文件，抓取时间最新的就是当前账号。
	var newest *devinEnvelope
	for _, name := range names {
		env, ok := readDevinEnvelope(filepath.Join(devinCacheDir(), name))
		if !ok {
			continue
		}
		if newest == nil || env.fetchedAtSec > newest.fetchedAtSec {
			newest = env
		}
	}
	if newest == nil {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "Devin 缓存的计划状态格式不对")
		return p
	}
	if v, ok := num(newest.version); !ok || v != 1 {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "Devin 的额度缓存是新格式，Meter 还读不了")
		return p
	}
	now := time.Now()
	if newest.payload == "" || newest.fetchedAtSec*1000 > now.UnixMilli()+devinMaxClockSkewSec*1000 {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "Devin 缓存的计划状态格式不对")
		return p
	}
	payload, err := base64.StdEncoding.DecodeString(newest.payload)
	if err != nil {
		p.Connection = ConnTerminalFailure
		p.Notes = append(p.Notes, "Devin 缓存的计划状态格式不对")
		return p
	}
	return decodeDevinStatus(payload, newest.fetchedAtSec, now)
}

func readDevinEnvelope(path string) (*devinEnvelope, bool) {
	info, err := os.Stat(path)
	if err != nil || info.Size() > devinMaxCacheBytes {
		return nil, false
	}
	raw, err := readFileLimited(path, devinMaxCacheBytes)
	if err != nil {
		return nil, false
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return nil, false
	}
	fetched, ok := num(doc["fetched_at_secs"])
	if !ok || fetched <= 0 || fetched != float64(int64(fetched)) {
		return nil, false
	}
	payload, _ := doc["payload"].(string)
	return &devinEnvelope{version: doc["version"], fetchedAtSec: int64(fetched), payload: payload}, true
}

// decodeDevinStatus 解析缓存的 UserStatus 载荷。
// 字段在但不符合 schema（百分比越界、重置时间不像是抓取之后的）时整份作废，
// 而不是显示一个可能错的数。
// 剩余百分比缺失但重置时间在：proto3 不写零值，这正是「用满」在线上来的样子。
func decodeDevinStatus(payload []byte, fetchedAtSec int64, now time.Time) Provider {
	malformed := func() Provider {
		p := empty("devin", "Devin", ConnTerminalFailure)
		p.Notes = append(p.Notes, "Devin 缓存的计划状态格式不对")
		return p
	}
	top, ok := devinParseMessage(payload)
	if !ok {
		return malformed()
	}
	statusField, ok := top[13]
	if !ok || statusField.wire != 2 {
		return malformed()
	}
	status, ok := devinParseMessage(statusField.bytes)
	if !ok {
		return malformed()
	}
	plan, planOK := devinPlanName(status)
	if !planOK {
		return malformed()
	}

	windows := []Window{}
	notes := []string{}
	outOfDate := false
	for _, spec := range []struct {
		label   string
		remain  int
		resetAt int
	}{{"Daily", 14, 17}, {"Weekly", 15, 18}} {
		remaining, hasRemaining := status[spec.remain]
		reset, hasReset := status[spec.resetAt]
		if hasRemaining && remaining.wire != 0 {
			return malformed()
		}
		if hasRemaining && remaining.value == -1 {
			notes = append(notes, spec.label+"：不限")
			continue
		}
		if !hasReset {
			if !hasRemaining {
				continue
			}
			return malformed()
		}
		if reset.wire != 0 {
			return malformed()
		}
		left := int64(0)
		if hasRemaining {
			left = remaining.value
		}
		if left < 0 || left > 100 {
			return malformed()
		}
		if reset.value <= fetchedAtSec || reset.value > fetchedAtSec+devinMaxResetAhead {
			return malformed()
		}
		if reset.value*1000 <= now.UnixMilli() {
			outOfDate = true
			continue
		}
		windows = append(windows, Window{
			Kind:     KindForLabel(spec.label),
			Label:    spec.label,
			Percent:  pct(100 - float64(left)),
			ResetsAt: time.Unix(reset.value, 0),
		})
	}
	if len(windows) == 0 && len(notes) == 0 {
		if outOfDate {
			p := empty("devin", "Devin", ConnTransientFailure)
			p.Notes = append(p.Notes, "Devin 缓存的额度早于上次重置，运行一次 Devin CLI 刷新")
			return p
		}
		return malformed()
	}
	out := connected("devin", "Devin", windows)
	out.PlanLabel = plan
	for _, w := range windows {
		if w.Label == "Weekly" {
			primary := w
			out.Primary = &primary
			break
		}
	}
	age := time.Since(time.Unix(fetchedAtSec, 0)).Round(time.Minute)
	if age < time.Minute {
		age = 0
	}
	updated := "刚刚"
	if age > 0 {
		updated = compactAge(age)
	}
	out.Notes = append(out.Notes, "更新于 "+updated+"，Devin CLI 运行时刷新")
	out.Notes = append(out.Notes, notes...)
	return out
}

func compactAge(d time.Duration) string {
	switch {
	case d >= 24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	case d >= time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	default:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	}
}

func devinPlanName(status map[int]devinField) (string, bool) {
	plan, ok := status[1]
	if !ok {
		return "", true
	}
	if plan.wire != 2 {
		return "", false
	}
	info, ok := devinParseMessage(plan.bytes)
	if !ok {
		return "", false
	}
	name, ok := info[2]
	if !ok {
		return "", true
	}
	if name.wire != 2 || !utf8.Valid(name.bytes) {
		return "", false
	}
	text := strings.TrimSpace(string(name.bytes))
	if text == "" || len(text) > 64 {
		return "", true
	}
	return text, true
}

// devinParseMessage 解一层 protobuf，同号字段后出现者胜。
// 截断的 varint、超出末尾的长度、group wire type、字段号 0 都算坏消息。
func devinParseMessage(buf []byte) (map[int]devinField, bool) {
	fields := map[int]devinField{}
	pos := 0
	for pos < len(buf) {
		key, next, ok := devinReadVarint(buf, pos)
		if !ok || key < 8 {
			return nil, false
		}
		pos = next
		field := int(key >> 3)
		wire := int(key & 7)
		switch wire {
		case 0:
			value, next, ok := devinReadVarint(buf, pos)
			if !ok {
				return nil, false
			}
			fields[field] = devinField{wire: wire, value: value}
			pos = next
		case 2:
			length, next, ok := devinReadVarint(buf, pos)
			if !ok || length < 0 || next+int(length) > len(buf) {
				return nil, false
			}
			fields[field] = devinField{wire: wire, bytes: buf[next : next+int(length)]}
			pos = next + int(length)
		case 1, 5:
			if wire == 1 {
				pos += 8
			} else {
				pos += 4
			}
			if pos > len(buf) {
				return nil, false
			}
			fields[field] = devinField{wire: wire}
		default:
			return nil, false
		}
	}
	return fields, true
}

func devinReadVarint(buf []byte, pos int) (int64, int, bool) {
	var result uint64
	for i := 0; i < 10; i++ {
		if pos >= len(buf) {
			return 0, 0, false
		}
		b := buf[pos]
		pos++
		result |= uint64(b&0x7f) << (7 * i)
		if b&0x80 == 0 {
			return int64(result), pos, true
		}
	}
	return 0, 0, false
}
