package optimize

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

// JournalEntry 是一次 apply 的完整事务记录。
type JournalEntry struct {
	ID        string      `json:"id"`
	FindingID string      `json:"findingId"`
	Title     string      `json:"title"`
	At        time.Time   `json:"at"`
	Status    string      `json:"status"` // applied | undone
	Edits     []EditRecord `json:"edits"`
	// EstTokens 是应用时的 token 节省估算（30 天），用于事后复核。
	EstTokens int64   `json:"estTokens"`
	EstUSD    float64 `json:"estUsd"`
	// Baseline 是应用前 7 天该指标的日均值，复核时与之后对比。
	Baseline float64 `json:"baseline"`
	// Metric 是复核用的指标名。
	Metric string `json:"metric"`
}

// EditRecord 记录单处改动的前后状态。
type EditRecord struct {
	Kind      EditKind `json:"kind"`
	Path      string   `json:"path"`
	Backup    string   `json:"backup,omitempty"`
	HashAfter string   `json:"hashAfter,omitempty"`
	MovedTo   string   `json:"movedTo,omitempty"`
	// MovedBackup 是 move-mcp-server 目标文件的原内容备份；为空表示目标
	// 原本不存在（回滚时删除 MovedTo）。
	MovedBackup string `json:"movedBackup,omitempty"`
}

// Journal 管理 ~/.meter/optimize/journal.jsonl。
type Journal struct {
	dir string
}

func NewJournal(dir string) *Journal { return &Journal{dir: dir} }

func (j *Journal) journalPath() string { return filepath.Join(j.dir, "optimize", "journal.jsonl") }
func (j *Journal) backupRoot() string  { return filepath.Join(j.dir, "optimize", "backups") }

func (j *Journal) List() []JournalEntry {
	f, err := os.Open(j.journalPath())
	if err != nil {
		return nil
	}
	defer f.Close()
	out := []JournalEntry{}
	dec := json.NewDecoder(f)
	for {
		var e JournalEntry
		if err := dec.Decode(&e); err != nil {
			break
		}
		out = append(out, e)
	}
	return out
}

func (j *Journal) writeAll(list []JournalEntry) error {
	p := j.journalPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return err
	}
	enc := json.NewEncoder(f)
	for _, e := range list {
		if err := enc.Encode(e); err != nil {
			_ = f.Close()
			return err
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

func (j *Journal) append(entry JournalEntry) error {
	p := j.journalPath()
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(p, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	return json.NewEncoder(f).Encode(entry)
}

// ApplyResult 是 apply 一条 fix 的结果。
type ApplyResult struct {
	Entry JournalEntry
	Err   error
}

// Apply 执行一条 finding 的 plan。任何一处改动失败都会回滚本次已写入的文件。
func (j *Journal) Apply(f Finding, events []model.Event, now time.Time) ApplyResult {
	if f.Plan == nil || len(f.Plan.Edits) == 0 {
		return ApplyResult{Err: fmt.Errorf("%s 没有可执行计划", f.ID)}
	}
	id := fmt.Sprintf("act_%d_%s", now.UnixNano(), sanitizeID(f.ID))
	backupDir := filepath.Join(j.backupRoot(), id)
	entry := JournalEntry{
		ID: id, FindingID: f.ID, Title: f.Title, At: now, Status: "applied",
		EstTokens: f.SaveTokens, EstUSD: f.SaveUSD,
		Metric:   metricFor(f.ID),
		Baseline: BaselineMetric(f.ID, events, now),
	}
	applied := []EditRecord{}
	rollback := func() {
		for i := len(applied) - 1; i >= 0; i-- {
			_ = j.revertEdit(applied[i])
		}
	}
	for i, e := range f.Plan.Edits {
		rec, err := j.applyEdit(e, backupDir, i)
		if err != nil {
			rollback()
			return ApplyResult{Err: fmt.Errorf("%s: %w", filepath.Base(e.Path), err)}
		}
		applied = append(applied, rec)
	}
	entry.Edits = applied
	if err := j.append(entry); err != nil {
		rollback()
		return ApplyResult{Err: err}
	}
	return ApplyResult{Entry: entry}
}

func (j *Journal) applyEdit(e Edit, backupDir string, idx int) (EditRecord, error) {
	rec := EditRecord{Kind: e.Kind, Path: e.Path}
	switch e.Kind {
	case EditArchiveFile:
		if _, err := os.Stat(e.Path); err != nil {
			return rec, err
		}
		if err := os.MkdirAll(e.MoveTo, 0o755); err != nil {
			return rec, err
		}
		dest := filepath.Join(e.MoveTo, filepath.Base(e.Path))
		if fileExists(dest) {
			dest = fmt.Sprintf("%s.%d", dest, time.Now().Unix())
		}
		if err := os.Rename(e.Path, dest); err != nil {
			return rec, err
		}
		rec.MovedTo = dest
		return rec, nil

	case EditAppendBlock:
		orig, err := os.ReadFile(e.Path)
		if err != nil {
			return rec, err
		}
		if e.Marker != "" && strings.Contains(string(orig), e.Marker) {
			return rec, nil // 幂等
		}
		backup, err := j.backup(backupDir, idx, e.Path, orig)
		if err != nil {
			return rec, err
		}
		rec.Backup = backup
		next := string(orig)
		if next != "" && !strings.HasSuffix(next, "\n") {
			next += "\n"
		}
		next += e.Block
		if err := os.WriteFile(e.Path, []byte(next), 0o644); err != nil {
			return rec, err
		}
		rec.HashAfter = hashBytes([]byte(next))
		return rec, nil

	case EditSetSetting:
		orig, err := os.ReadFile(e.Path)
		if err != nil {
			return rec, err
		}
		var doc map[string]any
		if err := json.Unmarshal(orig, &doc); err != nil {
			return rec, fmt.Errorf("配置不是合法 JSON")
		}
		backup, err := j.backup(backupDir, idx, e.Path, orig)
		if err != nil {
			return rec, err
		}
		rec.Backup = backup
		setDotted(doc, e.Key, e.Value)
		next, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return rec, err
		}
		next = append(next, '\n')
		if err := os.WriteFile(e.Path, next, 0o600); err != nil {
			return rec, err
		}
		rec.HashAfter = hashBytes(next)
		return rec, nil

	case EditMoveMCPServer:
		return j.applyMoveMCPServer(e, backupDir, idx)

	case EditRemoveMCPServer:
		orig, err := os.ReadFile(e.Path)
		if err != nil {
			return rec, err
		}
		var doc map[string]any
		if err := json.Unmarshal(orig, &doc); err != nil {
			return rec, fmt.Errorf("配置不是合法 JSON")
		}
		servers, ok := doc["mcpServers"].(map[string]any)
		if !ok {
			return rec, fmt.Errorf("没有 mcpServers 段")
		}
		if _, exists := servers[e.Key]; !exists {
			return rec, nil
		}
		backup, err := j.backup(backupDir, idx, e.Path, orig)
		if err != nil {
			return rec, err
		}
		rec.Backup = backup
		delete(servers, e.Key)
		next, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return rec, err
		}
		next = append(next, '\n')
		if err := os.WriteFile(e.Path, next, 0o600); err != nil {
			return rec, err
		}
		rec.HashAfter = hashBytes(next)
		return rec, nil
	}
	return rec, fmt.Errorf("未知改动类型 %s", e.Kind)
}

// applyMoveMCPServer 把 e.Path 里 mcpServers[e.Key] 的原始条目搬进
// e.MoveTo（项目级 .mcp.json）。目标文件不存在时新建。两边都记备份，
// 回滚时先恢复目标、再恢复来源。
func (j *Journal) applyMoveMCPServer(e Edit, backupDir string, idx int) (EditRecord, error) {
	rec := EditRecord{Kind: e.Kind, Path: e.Path}
	srcData, err := os.ReadFile(e.Path)
	if err != nil {
		return rec, err
	}
	var src map[string]any
	if json.Unmarshal(srcData, &src) != nil {
		return rec, fmt.Errorf("源配置不是合法 JSON")
	}
	servers, ok := src["mcpServers"].(map[string]any)
	if !ok {
		return rec, fmt.Errorf("源配置没有 mcpServers 段")
	}
	entry, exists := servers[e.Key]
	if !exists {
		return rec, fmt.Errorf("源配置里没有 server %s", e.Key)
	}

	dstData, dstErr := os.ReadFile(e.MoveTo)
	dstOrig := dstData
	if dstErr != nil && !os.IsNotExist(dstErr) {
		return rec, dstErr
	}
	dst := map[string]any{}
	if len(dstData) > 0 {
		if json.Unmarshal(dstData, &dst) != nil {
			return rec, fmt.Errorf("目标文件不是合法 JSON")
		}
	}
	dstServers, ok := dst["mcpServers"].(map[string]any)
	if !ok {
		dstServers = map[string]any{}
		dst["mcpServers"] = dstServers
	}
	if _, clash := dstServers[e.Key]; clash {
		return rec, fmt.Errorf("目标文件里已经有 server %s", e.Key)
	}

	// 先写目标，成功后再删来源：中途失败时来源还在，不会两头落空。
	dstServers[e.Key] = entry
	nextDst, err := json.MarshalIndent(dst, "", "  ")
	if err != nil {
		return rec, err
	}
	nextDst = append(nextDst, byte(0x0a))
	if err := os.MkdirAll(filepath.Dir(e.MoveTo), 0o755); err != nil {
		return rec, err
	}
	if err := os.WriteFile(e.MoveTo, nextDst, 0o600); err != nil {
		return rec, err
	}

	delete(servers, e.Key)
	nextSrc, err := json.MarshalIndent(src, "", "  ")
	if err != nil {
		_ = os.Remove(e.MoveTo)
		return rec, err
	}
	nextSrc = append(nextSrc, byte(0x0a))
	if err := os.WriteFile(e.Path, nextSrc, 0o600); err != nil {
		return rec, err
	}

	// 两边的原始内容都进同一个备份目录：idx 是来源，idx+1000 是目标。
	backup, err := j.backup(backupDir, idx, e.Path, srcData)
	if err != nil {
		return rec, err
	}
	rec.Backup = backup
	rec.HashAfter = hashBytes(nextSrc)
	if dstErr == nil {
		dstBackup, err := j.backup(backupDir, idx+1000, e.MoveTo, dstOrig)
		if err != nil {
			return rec, err
		}
		rec.MovedBackup = dstBackup
	} else {
		rec.MovedTo = e.MoveTo // 目标原本不存在，回滚时删除
	}
	return rec, nil
}

func (j *Journal) backup(backupDir string, idx int, path string, content []byte) (string, error) {
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return "", err
	}
	dest := filepath.Join(backupDir, fmt.Sprintf("%d-%s", idx, filepath.Base(path)))
	if err := os.WriteFile(dest, content, 0o600); err != nil {
		return "", err
	}
	return dest, nil
}

func (j *Journal) revertEdit(rec EditRecord) error {
	switch rec.Kind {
	case EditMoveMCPServer:
		// 先恢复目标，再恢复来源：两步都成功才算回滚完成。
		if rec.MovedBackup != "" {
			data, err := os.ReadFile(rec.MovedBackup)
			if err != nil {
				return err
			}
			if err := os.WriteFile(rec.MovedTo, data, 0o600); err != nil {
				return err
			}
		} else if rec.MovedTo != "" {
			if err := os.Remove(rec.MovedTo); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		if rec.Backup == "" {
			return nil
		}
		data, err := os.ReadFile(rec.Backup)
		if err != nil {
			return err
		}
		return os.WriteFile(rec.Path, data, 0o600)

	case EditArchiveFile:
		if rec.MovedTo == "" {
			return nil
		}
		if err := os.MkdirAll(filepath.Dir(rec.Path), 0o755); err != nil {
			return err
		}
		return os.Rename(rec.MovedTo, rec.Path)
	default:
		if rec.Backup == "" {
			return nil
		}
		data, err := os.ReadFile(rec.Backup)
		if err != nil {
			return err
		}
		mode := os.FileMode(0o644)
		if strings.HasSuffix(rec.Path, "settings.json") || strings.HasSuffix(rec.Path, ".claude.json") || strings.HasSuffix(rec.Path, ".mcp.json") {
			mode = 0o600
		}
		return os.WriteFile(rec.Path, data, mode)
	}
}

// DriftError 表示文件在 apply 之后又被改过，撤销会覆盖用户的新改动。
type DriftError struct {
	Path string
}

func (e DriftError) Error() string {
	return e.Path + " 在应用之后又被修改过（--force 可强制覆盖）"
}

// Undo 撤销一条 journal 记录。force=false 时做漂移校验。
func (j *Journal) Undo(id string, force bool) (JournalEntry, error) {
	list := j.List()
	idx := -1
	for i := range list {
		if list[i].ID == id && list[i].Status == "applied" {
			idx = i
			break
		}
	}
	if idx < 0 {
		return JournalEntry{}, fmt.Errorf("找不到可撤销的动作 %s", id)
	}
	entry := list[idx]
	if !force {
		for _, rec := range entry.Edits {
			if rec.HashAfter == "" {
				continue
			}
			data, err := os.ReadFile(rec.Path)
			if err != nil {
				continue
			}
			if hashBytes(data) != rec.HashAfter {
				return entry, DriftError{Path: rec.Path}
			}
		}
	}
	for i := len(entry.Edits) - 1; i >= 0; i-- {
		if err := j.revertEdit(entry.Edits[i]); err != nil {
			return entry, err
		}
	}
	list[idx].Status = "undone"
	if err := j.writeAll(list); err != nil {
		return entry, err
	}
	return list[idx], nil
}

// ---------------- 复核 ----------------

// metricFor 把 finding ID 映射到复核指标。
func metricFor(findingID string) string {
	switch {
	case strings.HasPrefix(findingID, "unused-mcp"), strings.HasPrefix(findingID, "mcp-"):
		return "mcp_tokens"
	case strings.HasPrefix(findingID, "unused-skills"):
		return "skill_tokens"
	case strings.HasPrefix(findingID, "unused-agents"):
		return "agent_tokens"
	case strings.HasPrefix(findingID, "unused-commands"):
		return "command_tokens"
	case findingID == "bash-output-cap":
		return "bash_tokens"
	case findingID == "read-edit-ratio", findingID == "build-folder-reads":
		return "input_tokens"
	case findingID == "idle-compaction-blocked":
		return "input_tokens"
	default:
		return "input_tokens"
	}
}

// BaselineMetric 计算应用前 7 天的日均指标值（token/天）。
func BaselineMetric(findingID string, events []model.Event, now time.Time) float64 {
	from := now.AddDate(0, 0, -7)
	sum := metricSum(findingID, events, from, now)
	days := now.Sub(from).Hours() / 24
	if days <= 0 {
		return 0
	}
	return sum / days
}

// MeasureAfter 计算应用之后窗口内的日均指标值。
func MeasureAfter(findingID string, events []model.Event, appliedAt, now time.Time) (float64, float64) {
	days := now.Sub(appliedAt).Hours() / 24
	if days <= 0 {
		return 0, 0
	}
	sum := metricSum(findingID, events, appliedAt, now)
	return sum / days, days
}

func metricSum(findingID string, events []model.Event, from, to time.Time) float64 {
	total := 0.0
	for _, e := range events {
		if e.Time.Before(from) || e.Time.After(to) {
			continue
		}
		switch metricFor(findingID) {
		case "mcp_tokens":
			for _, t := range e.Tools {
				if strings.HasPrefix(t, "mcp__") {
					total += 900
				}
			}
		case "skill_tokens":
			total += 150
		case "agent_tokens":
			total += 150
		case "command_tokens":
			total += 150
		case "bash_tokens":
			for _, b := range e.Bash {
				if looksNoisy(b) {
					total += 700
				}
			}
		default:
			total += float64(e.Input + e.CacheRead + e.CacheWrite)
		}
	}
	return total
}

// CheckApplied 复核所有仍在生效的修复。
func CheckApplied(j *Journal, events []model.Event, now time.Time) []AppliedCheck {
	out := []AppliedCheck{}
	latest := map[string]JournalEntry{}
	for _, e := range j.List() {
		latest[e.FindingID] = e
	}
	ids := make([]string, 0, len(latest))
	for k := range latest {
		ids = append(ids, k)
	}
	sort.Strings(ids)
	for _, fid := range ids {
		e := latest[fid]
		if e.Status != "applied" {
			continue
		}
		check := AppliedCheck{ActionID: e.ID, FindingID: e.FindingID, AppliedAt: e.At, EstUSD: e.EstUSD}
		after, days := MeasureAfter(e.FindingID, events, e.At, now)
		switch {
		case days < 3:
			check.Verdict = "measuring"
			check.Detail = fmt.Sprintf("已应用 %.0f 天，满 3 天后复核", days)
		case e.Baseline <= 0:
			check.Verdict = "measuring"
			check.Detail = "应用前没有基线数据"
		default:
			// 估算值按窗口折算，与实测口径可比。
			est := e.Baseline * 0.3
			delta := e.Baseline - after
			switch {
			case delta <= 0:
				check.Verdict = "no-effect"
				check.Detail = fmt.Sprintf("est %s -> measured %s，未见下降", humanTokens(int64(e.Baseline)), humanTokens(int64(after)))
			case delta >= est*0.7:
				check.Verdict = "worked"
				check.Detail = fmt.Sprintf("est %s -> measured %s", humanTokens(int64(e.Baseline)), humanTokens(int64(after)))
			default:
				check.Verdict = "partial"
				check.Detail = fmt.Sprintf("est %s -> measured %s（低于估算 %.0f%%）", humanTokens(int64(e.Baseline)), humanTokens(int64(after)), (1-delta/est)*100)
			}
		}
		out = append(out, check)
	}
	return out
}

// ---------------- 小工具 ----------------

func hashBytes(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func sanitizeID(s string) string {
	out := make([]rune, 0, len(s))
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			out = append(out, r)
		default:
			out = append(out, '_')
		}
	}
	return string(out)
}

// setDotted 设置 a.b.c 形式的键；value 为 nil 时删除该键。
func setDotted(doc map[string]any, key string, value any) {
	parts := strings.Split(key, ".")
	cur := doc
	for i, p := range parts {
		if i == len(parts)-1 {
			if value == nil {
				delete(cur, p)
			} else {
				cur[p] = value
			}
			return
		}
		next, ok := cur[p].(map[string]any)
		if !ok {
			if value == nil {
				return
			}
			next = map[string]any{}
			cur[p] = next
		}
		cur = next
	}
}
