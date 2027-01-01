//go:build windows

package main

import (
	"github.com/wailsapp/wails/v3/pkg/application"
	"golang.org/x/sys/windows"
)

// The Win32 calls that move the window without activating it. The toolkit's
// own UnMinimise (SW_RESTORE and a focus on the web view) and SetAlwaysOnTop
// (SetWindowPos without SWP_NOACTIVATE) would activate it.
var (
	user32           = windows.NewLazySystemDLL("user32.dll")
	procSetWindowPos = user32.NewProc("SetWindowPos")
	procShowWindow   = user32.NewProc("ShowWindow")
)

const (
	swpNoSize       = 0x0001
	swpNoMove       = 0x0002
	swpNoActivate   = 0x0010
	swpShowWindow   = 0x0040
	swpNoOwnerOrder = 0x0200
	// SW_SHOWNOACTIVATE: shown in its most recent size and place (a minimised
	// window is restored), not activated
	swShowNoActivate = 4
)

// HWND_TOPMOST (-1) and HWND_NOTOPMOST (-2) as handles.
var hwndTopmost, hwndNoTopmost = ^uintptr(0), ^uintptr(1)

// topFlags are SetWindowPos's flags: never activated, size and place kept,
// shown when it goes on top.
func topFlags(on bool) uintptr {
	f := uintptr(swpNoSize | swpNoMove | swpNoActivate | swpNoOwnerOrder)
	if on {
		f |= swpShowWindow
	}
	return f
}

// handle is the window's HWND (a handle, not a Go pointer).
func handle(w *application.WebviewWindow) uintptr { return uintptr(w.NativeWindow()) }

func quietRestore(w *application.WebviewWindow) {
	h := handle(w)
	if h == 0 || procShowWindow.Find() != nil {
		return
	}
	application.InvokeSync(func() { _, _, _ = procShowWindow.Call(h, swShowNoActivate) })
}

func quietTop(w *application.WebviewWindow, on bool) {
	h := handle(w)
	if h == 0 || procSetWindowPos.Find() != nil {
		return
	}
	after := hwndNoTopmost
	if on {
		after = hwndTopmost
	}
	application.InvokeSync(func() { _, _, _ = procSetWindowPos.Call(h, after, 0, 0, 0, 0, topFlags(on)) })
}

func isForeground(w *application.WebviewWindow) bool {
	h := handle(w)
	return h != 0 && uintptr(windows.GetForegroundWindow()) == h
}
