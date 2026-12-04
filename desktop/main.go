package main

import (
	"context"
	"embed"
	"net/http"
	"os"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	winopts "github.com/wailsapp/wails/v2/pkg/options/windows"
)

//go:embed all:frontend/dist
var assets embed.FS

//go:embed build/appicon.ico
var appIconICO []byte

// noCacheMiddleware 禁掉 WebView2 对嵌入式资产的启发式缓存：生产模式的
// index.html 没有 Cache-Control/ETag，升级后 WebView2 仍可能供给旧页面
// 旧脚本，导致新版本界面（如应用内窗口控制按钮）不出现。
func noCacheMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
		next.ServeHTTP(w, r)
	})
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "--serve" {
		runServe()
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "--backend" {
		runBackend()
		return
	}

	app := NewApp()
	err := wails.Run(&options.App{
		Title:            "CostGauge · AI 成本治理",
		Width:            1440,
		Height:           900,
		MinWidth:         1100,
		MinHeight:        680,
		Frameless:        true, // 无边框窗口：顶部系统标题栏移除，由应用内标题栏（.top）承担拖拽与窗口控制
		BackgroundColour: &options.RGBA{R: 255, G: 255, B: 255, A: 1},
		Windows:          &winopts.Options{WindowClassName: meterWindowClass}, // 自设类名供 ShowWindowAsync 精确找窗口（winafx.go）
		AssetServer:      &assetserver.Options{Assets: assets, Middleware: assetserver.ChainMiddleware(noCacheMiddleware)},
		OnStartup:        app.startup,
		OnBeforeClose: func(ctx context.Context) (prevent bool) {
			if backgroundRunning() { // 关闭时后台运行：隐藏到托盘而非退出
				hideMainWindow()
				return true
			}
			return false
		},
		Bind:             []interface{}{app},
	})
	if err != nil {
		println("Error:", err.Error())
	}
}