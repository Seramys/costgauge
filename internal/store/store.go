package store

import (
	"bufio"
	"bytes"
	"io"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

type Store struct {
	dir string
	mu  sync.Mutex
	// seen 是已落库事件的 key 集合。第一次 Append 时整表加载一次，之后增量维护；
	// 文件大小被外部改写时失效重载。没有它，每批 ingest 都要重读全表，总量越大越慢。
	seen     map[string]bool
	seenSize int64
}

type Cursor struct {
	Size int64 `json:"size"`
	Mod  int64 `json:"mod"`
}

type State struct {
	Files    map[string]Cursor `json:"files"`
	LastScan time.Time         `json:"lastScan"`
}

func New(dir string) *Store {
	_ = os.MkdirAll(dir, 0o755)
	return &Store{dir: dir}
}

func (s *Store) EventsPath() string { return filepath.Join(s.dir, "events.jsonl") }
func (s *Store) StatePath() string  { return filepath.Join(s.dir, "state.json") }
func (s *Store) ExportDir() string  { return filepath.Join(s.dir, "exports") }

// All 读取全部事件，坏行跳过。
func (s *Store) All() ([]model.Event, error) {
	f, err := os.Open(s.EventsPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	out := make([]model.Event, 0, 1024)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var e model.Event
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			continue
		}
		out = append(out, e)
	}
	return out, sc.Err()
}

func (s *Store) Range(from, to time.Time) ([]model.Event, error) {
	all, err := s.All()
	if err != nil {
		return nil, err
	}
	out := make([]model.Event, 0, len(all))
	for _, e := range all {
		if (from.IsZero() || !e.Time.Before(from)) && (to.IsZero() || !e.Time.After(to)) {
			out = append(out, e)
		}
	}
	return out, nil
}

// Append 写入事件并去重。返回实际新增数量。
func (s *Store) Append(events []model.Event) (int, error) {
	if len(events) == 0 {
		return 0, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()

	if err := s.loadSeen(); err != nil {
		return 0, err
	}
	fresh := map[string]bool{}
	for _, e := range events {
		k := e.Key()
		if s.seen[k] || fresh[k] {
			continue
		}
		fresh[k] = true
	}

	added := 0
	lines := make([]string, 0, len(events))
	addedKeys := make([]string, 0, len(events))
	for _, e := range events {
		k := e.Key()
		if !fresh[k] {
			continue
		}
		// 批内去重：同一批次里的重复事件只写第一条（写完即消费标记）。
		delete(fresh, k)
		e.ID = k
		b, err := json.Marshal(e)
		if err != nil {
			continue
		}
		lines = append(lines, string(b))
		addedKeys = append(addedKeys, k)
		added++
	}
	if added == 0 {
		return 0, nil
	}

	f, err := os.OpenFile(s.EventsPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	for _, l := range lines {
		if _, err := w.WriteString(l + "\n"); err != nil {
			return 0, err
		}
	}
	if err := w.Flush(); err != nil {
		return 0, err
	}
	_ = f.Sync()
	if info, err := f.Stat(); err == nil {
		s.seenSize = info.Size()
	}
	for _, k := range addedKeys {
		s.seen[k] = true
	}
	return added, nil
}

// loadSeen 确保 seen 集合可用且不过期。
func (s *Store) loadSeen() error {
	info, err := os.Stat(s.EventsPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			s.seen = map[string]bool{}
			s.seenSize = 0
			return nil
		}
		return err
	}
	if s.seen != nil && info.Size() == s.seenSize {
		return nil
	}
	all, err := s.All()
	if err != nil {
		return err
	}
	seen := make(map[string]bool, len(all)+len(all)/4+64)
	for _, e := range all {
		seen[e.Key()] = true
	}
	s.seen = seen
	s.seenSize = info.Size()
	return nil
}

func (s *Store) LoadState() State {
	st := State{Files: map[string]Cursor{}}
	data, err := os.ReadFile(s.StatePath())
	if err != nil {
		return st
	}
	_ = json.Unmarshal(data, &st)
	if st.Files == nil {
		st.Files = map[string]Cursor{}
	}
	return st
}

func (s *Store) SaveState(st State) error {
	st.LastScan = time.Now()
	data, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	tmp := s.StatePath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.StatePath())
}

func (s *Store) Close() error { return nil }

func (s *Store) Clear() error {
	err1 := os.Remove(s.EventsPath())
	err2 := os.Remove(s.StatePath())
	if err1 != nil && !errors.Is(err1, os.ErrNotExist) {
		return err1
	}
	if err2 != nil && !errors.Is(err2, os.ErrNotExist) {
		return err2
	}
	return nil
}

// Prune 删除超过保留期的事件，返回删除数量。
func (s *Store) Prune(days int) (int, error) {
	if days <= 0 {
		return 0, nil
	}
	all, err := s.All()
	if err != nil {
		return 0, err
	}
	cut := time.Now().AddDate(0, 0, -days)
	keep := make([]model.Event, 0, len(all))
	for _, e := range all {
		if e.Time.After(cut) {
			keep = append(keep, e)
		}
	}
	removed := len(all) - len(keep)
	if removed == 0 {
		return 0, nil
	}
	tmp := s.EventsPath() + ".tmp"
	f, err := os.Create(tmp)
	if err != nil {
		return 0, err
	}
	w := bufio.NewWriter(f)
	for _, e := range keep {
		b, _ := json.Marshal(e)
		_, _ = w.WriteString(string(b) + "\n")
	}
	_ = w.Flush()
	_ = f.Close()
	return removed, os.Rename(tmp, s.EventsPath())
}

// ChangedFiles 返回自上次扫描后新增或修改过的文件。
func ChangedFiles(st State, files []string) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil {
			continue
		}
		c, ok := st.Files[f]
		if !ok || c.Size != info.Size() || c.Mod != info.ModTime().Unix() {
			out = append(out, f)
		}
	}
	sort.Strings(out)
	return out
}

func MarkScanned(st *State, files []string) {
	for _, f := range files {
		info, err := os.Stat(f)
		if err != nil {
			continue
		}
		st.Files[f] = Cursor{Size: info.Size(), Mod: info.ModTime().Unix()}
	}
}

// Tail 读取文件偏移 offset 之后追加的事件，返回事件与新的偏移（最后一行行尾）。
// 增量同步靠它：只看「上次同步之后新追加的行」，与事件自身的时间无关——
// 迟到的旧事件（补扫、云报表回填）只要在尾巴上就会被带上。
// 文件被重写（prune）后 offset 会大于文件大小，此时返回 0 让调用方全量重传。
func (s *Store) Tail(offset int64) ([]model.Event, int64, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f, err := os.Open(s.EventsPath())
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, 0, nil
		}
		return nil, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, 0, err
	}
	if offset < 0 || offset > info.Size() {
		return nil, 0, nil
	}
	if offset > 0 {
		if _, err := f.Seek(offset, io.SeekStart); err != nil {
			return nil, 0, err
		}
	}
	out := []model.Event{}
	pos := offset
	br := bufio.NewReader(f)
	for {
		line, err := br.ReadBytes('\n')
		if err != nil {
			if err != io.EOF {
				return nil, 0, err
			}
			// 半截行：下次再读。
			break
		}
		pos += int64(len(line))
		if len(bytes.TrimSpace(line)) == 0 {
			continue
		}
		var e model.Event
		if json.Unmarshal(line, &e) == nil {
			out = append(out, e)
		}
	}
	return out, pos, nil
}

// Update 按 ID 原地更新事件（归因回填、按新价目表重算）。整文件流式改写后原子替换，
// 没有任何一行会丢。实现 store.Updater。
func (s *Store) Update(events []model.Event) error {
	if len(events) == 0 {
		return nil
	}
	changed := make(map[string]model.Event, len(events))
	for _, e := range events {
		changed[e.Key()] = e
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	src := s.EventsPath()
	f, err := os.Open(src)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	tmp := src + ".rewrite"
	out, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		f.Close()
		return err
	}
	w := bufio.NewWriterSize(out, 1<<20)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var e model.Event
		if json.Unmarshal(line, &e) == nil {
			if n, ok := changed[e.Key()]; ok {
				b, err := json.Marshal(n)
				if err == nil {
					line = b
				}
			}
		}
		if _, err := w.Write(line); err != nil {
			f.Close()
			out.Close()
			_ = os.Remove(tmp)
			return err
		}
		if err := w.WriteByte('\n'); err != nil {
			f.Close()
			out.Close()
			_ = os.Remove(tmp)
			return err
		}
	}
	err = sc.Err()
	f.Close()
	if err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := w.Flush(); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		_ = os.Remove(tmp)
		return err
	}
	out.Close()
	if err := os.Rename(tmp, src); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	// 文件被整体替换，去重集合按新文件重建。
	s.seen = nil
	s.seenSize = 0
	return nil
}
