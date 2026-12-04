package main

// 本机（精简版 Win11）的 kernel32.dll 缺少窗口站/桌面 API 导出
// （GetThreadDesktop / GetUserObjectInformationW 等，PE 导出表已验证），
// 导致 user32 的 ShowWindow 在非窗口所属线程（WebView2 回调线程）上
// 被静默拒绝——窗口创建了但永远不可见（style 的 WS_VISIBLE 位不变）。
// ShowWindowAsync 把显示/最小化/最大化请求投递到窗口所属线程执行，
// 不做跨线程桌面校验，因此不受影响；在正常 Windows 上行为一致
// （任务管理器即用此 API 控制窗口）。

import (
	"os"
	"path/filepath"
	"syscall"
	"time"
	"unsafe"
)

const meterWindowClass = "meterDesktopWindow"

var (
	user32DLL              = syscall.NewLazyDLL("user32.dll")
	procFindWindowW        = user32DLL.NewProc("FindWindowW")
	procShowWindowAsync    = user32DLL.NewProc("ShowWindowAsync")
	procIsZoomed           = user32DLL.NewProc("IsZoomed")
	procGetWindowThreadPID = user32DLL.NewProc("GetWindowThreadProcessId")
	procLoadImageW         = user32DLL.NewProc("LoadImageW")
	procSendMessageW       = user32DLL.NewProc("SendMessageW")
)

const (
	imageIcon      = 1
	iconSmall      = 0
	iconBig        = 1
	wmSetIcon      = 0x0080
	lrLoadFromFile = 0x0010
)

// applyWindowIcon 给窗口设置大/小图标（任务栏与 Alt-Tab 用大图标）。
// 通过运行时 WM_SETICON 实现，不依赖 exe 资源 ID，从而把任务栏图标换成产品 logo。
func applyWindowIcon(hwnd uintptr) {
	if hwnd == 0 || len(appIconICO) == 0 {
		return
	}
	icoPath := filepath.Join(os.TempDir(), "costgauge-appicon.ico")
	if err := os.WriteFile(icoPath, appIconICO, 0o644); err != nil {
		return
	}
	p, _ := syscall.UTF16PtrFromString(icoPath)
	// 大图标（任务栏/Alt-Tab）
	if hBig, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(p)), imageIcon, 0, 0, lrLoadFromFile); hBig != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, iconBig, hBig)
	}
	// 小图标
	if hSmall, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(p)), imageIcon, 16, 16, lrLoadFromFile); hSmall != 0 {
		procSendMessageW.Call(hwnd, wmSetIcon, iconSmall, hSmall)
	}
}

// winHWND 按自设类名找到本进程的主窗口句柄；轮询至多 10 秒。
func winHWND() uintptr {
	cls, _ := syscall.UTF16PtrFromString(meterWindowClass)
	for i := 0; i < 100; i++ {
		h, _, _ := procFindWindowW.Call(uintptr(unsafe.Pointer(cls)), 0)
		if h != 0 {
			var pid uint32
			procGetWindowThreadPID.Call(h, uintptr(unsafe.Pointer(&pid)))
			if pid == uint32(os.Getpid()) {
				return h
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	return 0
}

// showMainWindowWhenReady 在窗口就绪后显示主窗口（异步投递到所属线程）。
// wails 内置的显示路径在导航完成回调线程上直接调 ShowWindow，本机上无效；
// 这里用 ShowWindowAsync 兜底，两处幂等。
func showMainWindowWhenReady() {
	go func() {
		if h := winHWND(); h != 0 {
			procShowWindowAsync.Call(h, 5) // SW_SHOW
			applyWindowIcon(h)
			// 任务栏图标有时在显示后才确定，稍后补设一次确保生效
			time.Sleep(1200 * time.Millisecond)
			applyWindowIcon(h)
		}
	}()
}

// winShow 异步改变窗口显示状态。cmd: 3=SW_MAXIMIZE 6=SW_MINIMIZE 9=SW_RESTORE。
func winShow(cmd uintptr) {
	if h := winHWND(); h != 0 {
		procShowWindowAsync.Call(h, cmd)
	}
}
