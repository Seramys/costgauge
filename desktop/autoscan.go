package main

// 后台增量扫描：桌面端启动后每 45 秒跑一次 cli.ScanAll(false)。
// ScanAll(false) 走游标增量，只处理新增的会话事件，开销很小；
// 扫描后 events.jsonl 的 mtime/size 变化会让 load/snap 缓存自然失效，
// 下一次 Snapshot 即反映最新数据 —— 无需用户点刷新，也无需 CLI。

import (
	"sync/atomic"
	"time"

	"github.com/meter-dev/meter/internal/cli"
)

var autoScanBusy int32

func startAutoScan() {
	go func() {
		t := time.NewTicker(45 * time.Second)
		defer t.Stop()
		for range t.C {
			if !atomic.CompareAndSwapInt32(&autoScanBusy, 0, 1) {
				continue // 上一轮还没结束，跳过
			}
			func() {
				defer atomic.StoreInt32(&autoScanBusy, 0)
				_, _, _ = cli.ScanAll(false)
			}()
		}
	}()
}