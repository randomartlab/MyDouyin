package app

import (
	"unsafe"

	"github.com/egoist/mygo"
	"golang.org/x/sys/windows"
)

var (
	pipUser32          = windows.NewLazySystemDLL("user32.dll")
	procGetCursorPos   = pipUser32.NewProc("GetCursorPos")
	procReleaseCapture = pipUser32.NewProc("ReleaseCapture")
	procSendMessageW   = pipUser32.NewProc("SendMessageW")
)

func startPipSystemDrag(w *mygo.Window) bool {
	if w == nil {
		return false
	}
	hwnd := w.NativeHandle()
	if hwnd == 0 {
		return false
	}

	const (
		wmNCLButtonDown = 0x00A1
		htCaption       = 2
	)
	var pt struct{ X, Y int32 }
	var lParam uintptr
	if ok, _, _ := procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt))); ok != 0 {
		lParam = uintptr(uint16(pt.X)) | uintptr(uint16(pt.Y))<<16
	}
	procReleaseCapture.Call()
	procSendMessageW.Call(hwnd, wmNCLButtonDown, htCaption, lParam)
	return true
}
