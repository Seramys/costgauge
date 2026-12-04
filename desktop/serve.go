package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/meter-dev/meter/internal/config"
)

// runServe 起一个本地只读服务，并用系统 Edge 的 --app 模式打开无地址栏窗口。
// 不依赖 WebView2，适用于本机 WebView2 controller 不可用的环境。
func runServe() { runServeMode(true) }

// runBackend 仅启动本地只读服务、不打开任何窗口，供 Electron 外壳拉起。
// 启动后向 stdout 打印 CG_PORT=<port> 供外壳读取。
// backendMode 置真：窗口与托盘由 Electron 外壳负责，后端不再自建（否则会出现两个托盘图标）。
func runBackend() { backendMode = true; runServeMode(false) }

var backendMode bool

func runServeMode(open bool) {
	a := NewApp()
	a.startup(context.Background())

	sub, err := fs.Sub(assets, "frontend/dist")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/api/snapshot", func(w http.ResponseWriter, r *http.Request) {
		period := r.URL.Query().Get("period")
		if period == "" {
			period = "month"
		}
		snap, err := a.Snapshot(period)
		writeJSON(w, snap, err)
	})
	mux.HandleFunc("/api/team", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, a.TeamSnapshot(r.URL.Query().Get("period")), nil)
	})
	mux.HandleFunc("/api/scan", func(w http.ResponseWriter, r *http.Request) {
		res, err := a.Scan()
		writeJSON(w, res, err)
	})
	mux.HandleFunc("/api/config", func(w http.ResponseWriter, r *http.Request) {
		cfg, err := config.Load()
		writeJSON(w, cfg, err)
	})
	mux.HandleFunc("/api/me", func(w http.ResponseWriter, r *http.Request) {
		cfg, _ := config.Load()
		role := desktopRole()
		if role == "" {
			if cfg != nil && cfg.Linked() {
				role = "admin"
			} else {
				role = "member"
			}
		}
		team := ""
		if cfg != nil {
			team = cfg.Team
		}
		writeJSON(w, map[string]any{"role": role, "linked": cfg != nil && cfg.Linked(), "team": team}, nil)
	})
	mux.Handle("/", http.FileServer(http.FS(sub)))

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	go func() { _ = http.Serve(ln, mux) }()

	url := fmt.Sprintf("http://127.0.0.1:%d", port)
	if open {
		if openAppWindow(url) {
			select {}
		}
		fmt.Println("CostGauge 本地服务已启动：", url)
		fmt.Println("请用浏览器打开上面的地址，按 Ctrl+C 退出。")
	} else {
		fmt.Printf("CG_PORT=%d\n", port)
	}
	select {}
}

func writeJSON(w http.ResponseWriter, v any, err error) {
	// 只读聚合接口跑在 127.0.0.1 随机端口上，放行跨域读取，
	// 方便开发时用静态页/预览工具直接验证真实数据。
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		return
	}
	_ = json.NewEncoder(w).Encode(v)
}

func openAppWindow(url string) bool {
	if runtime.GOOS != "windows" {
		return false
	}
	cands := []string{
		filepath.Join(os.Getenv("ProgramFiles(x86)"), "Microsoft", "Edge", "Application", "msedge.exe"),
		filepath.Join(os.Getenv("ProgramFiles"), "Microsoft", "Edge", "Application", "msedge.exe"),
	}
	ud := filepath.Join(os.Getenv("LOCALAPPDATA"), "MeterEdge")
	ensureEdgeTitleBarTheme(ud)
	for _, p := range cands {
		if _, err := os.Stat(p); err != nil {
			continue
		}
		cmd := exec.Command(p, "--app="+url, "--user-data-dir="+ud, "--window-size=1440,900")
		if err := cmd.Start(); err == nil {
			return true
		}
	}
	return false
}

// ensureEdgeTitleBarTheme 在拉起 Edge 之前，把专用 profile 的「蓝色默认主题」
// 实验标记关掉。部分 Edge 版本会给旧 profile 推送蓝色标题栏主题
// （Preferences 里 browser.default_blue_theme_enrolled=true），在白底控制台
// 页面上方形成一条突兀的蓝条。必须在 Edge 未运行该 profile 时写入才有效；
// 若用户已手动开着窗口，本次写入会在 Edge 退出时被回写覆盖——尽力而为。
func ensureEdgeTitleBarTheme(ud string) {
	prefsPath := filepath.Join(ud, "Default", "Preferences")
	var prefs map[string]any
	if b, err := os.ReadFile(prefsPath); err == nil {
		_ = json.Unmarshal(b, &prefs)
	}
	if prefs == nil {
		prefs = map[string]any{}
	}
	br, _ := prefs["browser"].(map[string]any)
	if br == nil {
		br = map[string]any{}
		prefs["browser"] = br
	}
	changed := false
	if v, ok := br["default_blue_theme_enrolled"].(bool); !ok || v {
		br["default_blue_theme_enrolled"] = false
		changed = true
	}
	if v, ok := br["mai_ds_default_theme_type"].(float64); !ok || int(v) != 1 {
		br["mai_ds_default_theme_type"] = 1
		changed = true
	}
	if !changed {
		return
	}
	_ = os.MkdirAll(filepath.Dir(prefsPath), 0o755)
	b, err := json.Marshal(prefs)
	if err != nil {
		return
	}
	_ = os.WriteFile(prefsPath, b, 0o644)
}
