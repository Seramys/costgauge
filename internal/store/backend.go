package store

import (
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/meter-dev/meter/internal/model"
)

// Backend 是事件存储的抽象。JSONL、SQLite 与 Postgres 都实现它，业务代码不感知。
type Backend interface {
	Append([]model.Event) (int, error)
	All() ([]model.Event, error)
	Range(from, to time.Time) ([]model.Event, error)
	Clear() error
	Prune(days int) (int, error)
	LoadState() State
	SaveState(State) error
	Close() error
}

// Updater 是支持按 ID 原地改写事件的存储：归因回填、价目表变更后的重算要用。
// 三种后端都实现了它；没实现的存储只能追加。
type Updater interface {
	Update([]model.Event) error
}

// Tailer 是能按文件偏移增量读取的存储（目前只有本地 JSONL）。
// 客户端增量同步靠它；不支持时退回全量。
type Tailer interface {
	Tail(offset int64) ([]model.Event, int64, error)
}

// Open 按 DSN 选择存储：DSN 为空用 JSONL，否则用 Postgres。
func Open(dir, dsn string) (Backend, error) {
	if dsn != "" {
		return NewPostgres(dsn)
	}
	return New(dir), nil
}

// EngineOpener 打开一种存储引擎，返回配对的事件库与文档库。
type EngineOpener func(dir, dsn string) (Backend, DocStore, error)

var (
	engineMu      sync.RWMutex
	engineOpeners = map[string]EngineOpener{}
)

// RegisterEngine 注册一种按 DSN 前缀匹配的存储引擎。SQLite 驱动体积不小，
// 只在 meterd 里注册，CLI 二进制不必背上它。
func RegisterEngine(prefix string, op EngineOpener) {
	engineMu.Lock()
	engineOpeners[prefix] = op
	engineMu.Unlock()
}

// Engine 把事件库与元数据文档库配成一对，二者落在同一种存储上。
type Engine struct {
	Events Backend
	Docs   DocStore
}

func (e *Engine) Close() error {
	if e.Docs != nil {
		_ = e.Docs.Close()
	}
	if e.Events != nil {
		return e.Events.Close()
	}
	return nil
}

// OpenEngine 按 DSN 选择存储：
//   - 留空：JSONL + docs 目录（默认，兼容既有部署）；
//   - "sqlite:<path>"：SQLite（相对路径落在 dir 下，推荐单机使用）；
//   - 其他非空：Postgres DSN。
func OpenEngine(dir, dsn string) (*Engine, error) {
	engineMu.RLock()
	openers := make(map[string]EngineOpener, len(engineOpeners))
	for k, v := range engineOpeners {
		openers[k] = v
	}
	engineMu.RUnlock()
	for prefix, op := range openers {
		if strings.HasPrefix(dsn, prefix) {
			ev, docs, err := op(dir, dsn)
			if err != nil {
				return nil, err
			}
			return &Engine{Events: ev, Docs: docs}, nil
		}
	}
	if strings.HasPrefix(dsn, "sqlite:") {
		return nil, errors.New("sqlite 存储引擎未注册（仅 meterd 支持 --db sqlite）")
	}
	if dsn != "" {
		p, err := NewPostgres(dsn)
		if err != nil {
			return nil, err
		}
		docs := p.Docs()
		if docs == nil {
			docs = NewFileDocs(dir)
		}
		return &Engine{Events: p, Docs: docs}, nil
	}
	return &Engine{Events: New(dir), Docs: NewFileDocs(dir)}, nil
}
