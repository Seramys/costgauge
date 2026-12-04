package main

// 系统托盘常驻（Windows）：Shell_NotifyIcon + 自绘无边框弹窗菜单（非系统原生菜单）。
// 关闭按钮是否隐藏到托盘由 backgroundMode 决定（设置里可切换）。

import (
	"runtime"
	"syscall"
	"unsafe"
)

const (
	wmApp         = 0x8000
	wmTrayMsg     = wmApp + 1
	nimAdd        = 0
	nimModify     = 1
	nimDelete     = 2
	nifMessage    = 0x1
	nifIcon       = 0x2
	nifTip        = 0x4
	wmLButtonUp   = 0x0202
	wmRButtonUp   = 0x0205
	wmLButtonDbl  = 0x0203
	wmPaint       = 0x000F
	wmMouseMove   = 0x0200
	wmLButtonDown = 0x0201
	wmKillFocus   = 0x0008
	wmDestroy     = 0x0002
	wmClose       = 0x0010
	swShow        = 5
	swRestore     = 9
	hwndMessage   = ^uintptr(2) // -3, HWND_MESSAGE
	tpmLeftAlign  = 0x0000
)

type notifyIconData struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uTimeoutVersion  uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         [16]byte
	hBalloonIcon     uintptr
}

var (
	procRegisterClassExW  = user32DLL.NewProc("RegisterClassExW")
	procCreateWindowExW   = user32DLL.NewProc("CreateWindowExW")
	procDefWindowProcW    = user32DLL.NewProc("DefWindowProcW")
	procShellNotifyIconW  = syscall.NewLazyDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	procGetCursorPos      = user32DLL.NewProc("GetCursorPos")
	procSetForegroundWind = user32DLL.NewProc("SetForegroundWindow")
	procDestroyWindow     = user32DLL.NewProc("DestroyWindow")
	procGetMessageW       = user32DLL.NewProc("GetMessageW")
	procTranslateMessage  = user32DLL.NewProc("TranslateMessage")
	procDispatchMessageW  = user32DLL.NewProc("DispatchMessageW")
	procPostQuitMessage   = user32DLL.NewProc("PostQuitMessage")
	procShowWindow        = user32DLL.NewProc("ShowWindow")
	procSetWindowPos      = user32DLL.NewProc("SetWindowPos")
	procGetDC             = user32DLL.NewProc("GetDC")
	procReleaseDC         = user32DLL.NewProc("ReleaseDC")
	procBeginPaint        = user32DLL.NewProc("BeginPaint")
	procEndPaint          = user32DLL.NewProc("EndPaint")
	procInvalidateRect    = user32DLL.NewProc("InvalidateRect")
	procCreateRoundRectRg = syscall.NewLazyDLL("gdi32.dll").NewProc("CreateRoundRectRgn")
	procSetWindowRgn      = user32DLL.NewProc("SetWindowRgn")
	procCreateSolidBrush  = syscall.NewLazyDLL("gdi32.dll").NewProc("CreateSolidBrush")
	procFillRgn           = syscall.NewLazyDLL("gdi32.dll").NewProc("FillRgn")
	procFillRect          = syscall.NewLazyDLL("gdi32.dll").NewProc("FillRect")
	procGetClientRect     = user32DLL.NewProc("GetClientRect")
	procGetSystemMetrics  = user32DLL.NewProc("GetSystemMetrics")
	procSetTextColor      = syscall.NewLazyDLL("gdi32.dll").NewProc("SetTextColor")
	procSetBkMode         = syscall.NewLazyDLL("gdi32.dll").NewProc("SetBkMode")
	procCreateFontW       = syscall.NewLazyDLL("gdi32.dll").NewProc("CreateFontW")
	procSelectObject      = syscall.NewLazyDLL("gdi32.dll").NewProc("SelectObject")
	procTextOutW          = syscall.NewLazyDLL("gdi32.dll").NewProc("TextOutW")
	procDeleteObject      = syscall.NewLazyDLL("gdi32.dll").NewProc("DeleteObject")
	procUpdateWindow      = user32DLL.NewProc("UpdateWindow")
)

type trayMenuItem struct {
	label string
	act   func()
}

type trayState struct {
	app      *App
	hwndTray uintptr
	hwndMenu uintptr
	items    []trayMenuItem
	hover    int
	icon     uintptr
}

var gTray *trayState

type point struct{ X, Y int32 }
type rect struct{ L, T, R, B int32 }
type msgT struct {
	hwnd    uintptr
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      point
}
type wndClassEx struct {
	size       uint32
	style      uint32
	wndProc    uintptr
	clsExtra   int32
	wndExtra   int32
	instance   syscall.Handle
	icon       syscall.Handle
	cursor     syscall.Handle
	background syscall.Handle
	menuName   *uint16
	className  *uint16
	iconSm     syscall.Handle
}
type paintStruct struct {
	hdc         uintptr
	fErase      int32
	rcPaint     rect
	fRestore    int32
	fIncUpdate  int32
	rgbReserved [32]byte
}

const menuW = 210
const menuRowH = 36
const menuPad = 8

func startTray(a *App) {
	gTray = &trayState{app: a, hover: -1}
	gTray.items = []trayMenuItem{
		{"打开主界面", func() { winShow(swRestore); if h := winHWND(); h != 0 { procSetForegroundWind.Call(h) } }},
		{"隐藏到托盘", func() { hideMainWindow() }},
		{"退出 CostGauge", func() { quitApp() }},
	}
	go func() {
		defer func() { _ = recover() }() // 托盘异常不影响主程序
		runtime.LockOSThread()
		trayLoop()
	}()
}

func utf16Ptr(s string) *uint16 { p, _ := syscall.UTF16PtrFromString(s); return p }

func trayLoop() {
	hInst, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	clsTray := utf16Ptr("cgTrayWnd")
	clsMenu := utf16Ptr("cgTrayMenu")

	wc := wndClassEx{size: uint32(unsafe.Sizeof(wndClassEx{})), instance: syscall.Handle(hInst), className: clsTray}
	wc.wndProc = syscall.NewCallback(trayWndProc)
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	// hidden message window
	h, _, _ := procCreateWindowExW.Call(0, uintptr(unsafe.Pointer(clsTray)), 0, 0, 0, 0, 0, 0, hwndMessage, 0, hInst, 0)
	gTray.hwndTray = h

	// menu window class
	wc2 := wndClassEx{size: uint32(unsafe.Sizeof(wndClassEx{})), instance: syscall.Handle(hInst), className: clsMenu}
	wc2.wndProc = syscall.NewCallback(menuWndProc)
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc2)))

	// load owl icon
	icoPath := writeIconTemp()
	p, _ := syscall.UTF16PtrFromString(icoPath)
	sm, _, _ := procGetSystemMetrics.Call(49) // SM_CXSMICON
	if sm == 0 {
		sm = 16
	}
	hicon, _, _ := procLoadImageW.Call(0, uintptr(unsafe.Pointer(p)), imageIcon, sm, sm, lrLoadFromFile)
	gTray.icon = hicon

	nid := notifyIconData{
		hWnd:             h,
		uID:              1,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: wmTrayMsg,
		hIcon:            hicon,
	}
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	copy(nid.szTip[:], syscall.StringToUTF16("CostGauge · AI 成本治理"))
	procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))

	var msg msgT
	for {
		r, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(r) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmTrayMsg:
		switch uint32(lParam) {
		case wmRButtonUp, wmLButtonUp:
			showTrayMenu()
		case wmLButtonDbl:
			winShow(swRestore)
			if h := winHWND(); h != 0 {
				procSetForegroundWind.Call(h)
			}
		}
		return 0
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func menuHeight() int { return menuPad*2 + len(gTray.items)*menuRowH }

func showTrayMenu() {
	if gTray.hwndMenu == 0 {
		hInst, _, _ := syscall.NewLazyDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
		h, _, _ := procCreateWindowExW.Call(
			0x00000008, // WS_EX_TOPMOST
			uintptr(unsafe.Pointer(utf16Ptr("cgTrayMenu"))), 0,
			0x80000000, // WS_POPUP
			0, 0, uintptr(menuW), uintptr(menuHeight()),
			0, 0, hInst, 0,
		)
		gTray.hwndMenu = h
	}
	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	x := int(pt.X) - menuW + 4
	y := int(pt.Y) - menuHeight() - 4
	if x < 0 {
		x = 0
	}
	if y < 0 {
		y = 0
	}
	gTray.hover = -1
	procSetWindowPos.Call(gTray.hwndMenu, ^uintptr(0), uintptr(x), uintptr(y), uintptr(menuW), uintptr(menuHeight()), 0x0040)
	procShowWindow.Call(gTray.hwndMenu, swShow)
	procSetForegroundWind.Call(gTray.hwndMenu)
	procUpdateWindow.Call(gTray.hwndMenu)
}

func menuWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	switch msg {
	case wmPaint:
		paintMenu(hwnd)
		return 0
	case wmMouseMove:
		idx := hitItem(int32(int16(lParam & 0xffff)), int32(int16((lParam >> 16) & 0xffff)))
		if idx != gTray.hover {
			gTray.hover = idx
			procInvalidateRect.Call(hwnd, 0, 0)
		}
		return 0
	case wmLButtonUp:
		idx := hitItem(int32(int16(lParam&0xffff)), int32(int16((lParam>>16)&0xffff)))
		procShowWindow.Call(hwnd, 0)
		if idx >= 0 && idx < len(gTray.items) {
			gTray.items[idx].act()
		}
		return 0
	case wmKillFocus, wmClose:
		procShowWindow.Call(hwnd, 0)
		return 0
	case 0x0014: // WM_ERASEBKGND: 防白闪，返回已处理
		return 1
	}
	r, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return r
}

func hitItem(x, y int32) int {
	if y < int32(menuPad) {
		return -1
	}
	idx := int((y - int32(menuPad)) / menuRowH)
	if idx >= 0 && idx < len(gTray.items) {
		return idx
	}
	return -1
}

func paintMenu(hwnd uintptr) {
	var ps paintStruct
	hdc, _, _ := procBeginPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))
	defer procEndPaint.Call(hwnd, uintptr(unsafe.Pointer(&ps)))

	// 圆角形状（SetWindowRgn 会接管该 region，故单独建）
	shapeRgn, _, _ := procCreateRoundRectRg.Call(0, 0, uintptr(menuW), uintptr(menuHeight()), 16, 16)
	procSetWindowRgn.Call(hwnd, shapeRgn, 1)

	// 深色底（被窗口圆角区域裁切）
	var rc rect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&rc)))
	brDark, _, _ := procCreateSolidBrush.Call(rgb(24, 24, 30))
	procFillRect.Call(hdc, uintptr(unsafe.Pointer(&rc)), brDark)
	procDeleteObject.Call(brDark)

	font, _, _ := procCreateFontW.Call(
		uintptr(0xFFFFFFF1), 0, 0, 0, 500, 0, 0, 0, 0x86, 0, 0, 0, 0,
		uintptr(unsafe.Pointer(utf16Ptr("Microsoft YaHei UI"))),
	)
	old, _, _ := procSelectObject.Call(hdc, font)
	procSetBkMode.Call(hdc, 1) // TRANSPARENT

	for i, it := range gTray.items {
		y := int32(menuPad + i*menuRowH)
		if i == gTray.hover {
			brHover, _, _ := procCreateSolidBrush.Call(rgb(54, 54, 64))
			var hr rect
			hr.L, hr.T, hr.R, hr.B = 6, y+2, int32(menuW-6), y+int32(menuRowH)-2
			procFillRect.Call(hdc, uintptr(unsafe.Pointer(&hr)), brHover)
			procDeleteObject.Call(brHover)
		}
		if i == len(gTray.items)-1 {
			procSetTextColor.Call(hdc, rgb(255, 122, 112)) // 退出=红
		} else {
			procSetTextColor.Call(hdc, rgb(235, 235, 240))
		}
		label := utf16Ptr(it.label)
		procTextOutW.Call(hdc, 18, uintptr(y+10), uintptr(unsafe.Pointer(label)), uintptr(len([]rune(it.label))))
	}
	procSelectObject.Call(hdc, old)
	procDeleteObject.Call(font)
}

func rgb(r, g, b uintptr) uintptr { return r | g<<8 | b<<16 }
