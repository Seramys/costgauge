package main

// 桌面端设置（关闭行为等）与托盘辅助。

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sync"

	wailsruntime "github.com/wailsapp/wails/v2/pkg/runtime"

	"github.com/meter-dev/meter/internal/config"
)

var (
	currentApp *App
	trayMu     sync.Mutex
	trayBG     = true // 关闭时是否后台运行（隐藏到托盘）；默认 true
)

func desktopSettingsPath() string { return filepath.Join(config.Dir(), "desktop-settings.json") }

func loadDesktopSettings() {
	b, err := os.ReadFile(desktopSettingsPath())
	if err != nil {
		return
	}
	var s struct {
		Background *bool `json:"background"`
	}
	if json.Unmarshal(b, &s) == nil && s.Background != nil {
		trayBG = *s.Background
	}
}

func saveDesktopSettings() {
	b, _ := json.Marshal(map[string]bool{"background": trayBG})
	_ = os.MkdirAll(config.Dir(), 0o755)
	_ = os.WriteFile(desktopSettingsPath(), b, 0o644)
}

func backgroundRunning() bool { trayMu.Lock(); defer trayMu.Unlock(); return trayBG }

// desktopRole 读取本地覆盖的角色（由服务端下发后写入；空表示按 linked 推断）。
func desktopRole() string {
	b, err := os.ReadFile(desktopSettingsPath())
	if err != nil {
		return ""
	}
	var s struct {
		Role string `json:"role"`
	}
	if json.Unmarshal(b, &s) == nil {
		return s.Role
	}
	return ""
}

// writeIconTemp 把内嵌的 ico 写到临时文件，供 LoadImage 使用。
func writeIconTemp() string {
	p := filepath.Join(os.TempDir(), "costgauge-tray.ico")
	if len(appIconICO) > 0 {
		_ = os.WriteFile(p, appIconICO, 0o644)
	}
	return p
}

// hideMainWindow 隐藏主窗口到托盘。
func hideMainWindow() { winShow(0) } // SW_HIDE

// quitApp 真正退出。
func quitApp() {
	if currentApp != nil && currentApp.ctx != nil {
		wailsruntime.Quit(currentApp.ctx)
	}
}

// DesktopSettings 供前端读取。
func (a *App) DesktopSettings() map[string]any {
	return map[string]any{"background": backgroundRunning()}
}

// SetBackgroundRunning 供前端设置"关闭时后台运行"。
func (a *App) SetBackgroundRunning(v bool) {
	trayMu.Lock()
	trayBG = v
	trayMu.Unlock()
	saveDesktopSettings()
}
