//go:build windows

package winfocus

import (
	"runtime"
	"syscall"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestFileDialogFocus(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	// A hidden window stands in for Wails. Its procedure must never see
	// WM_SETFOCUS while disabled, even when the picker sends it directly.
	class, _ := windows.UTF16PtrFromString("STATIC")
	hwnd, _, err := user32.NewProc("CreateWindowExW").Call(
		0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if hwnd == 0 {
		t.Fatal(err)
	}
	defer user32.NewProc("DestroyWindow").Call(hwnd)
	var prev uintptr
	var calls int
	prev, err = setWindowProc(hwnd, syscall.NewCallback(func(h, msg, wp, lp uintptr) uintptr {
		if msg == wmSetFocus {
			calls++
		}
		r, _, _ := callWindowProc.Call(prev, h, msg, wp, lp)
		return r
	}))
	if err != nil {
		t.Fatal(err)
	}
	if err := subclass(hwnd); err != nil {
		t.Fatal(err)
	}

	enable := user32.NewProc("EnableWindow")
	send := user32.NewProc("SendMessageW")
	enable.Call(hwnd, 0)
	send.Call(hwnd, wmSetFocus, 0, 0)
	if calls != 0 {
		t.Fatal("forwarded focus while disabled")
	}
	enable.Call(hwnd, 1)
	if calls != 0 {
		t.Fatal("stole focus when another window held it")
	}
	send.Call(hwnd, wmSetFocus, 0, 0)
	if calls != 1 {
		t.Fatal("ordinary focus was not forwarded")
	}

	// Reproduce the picker's unusual ordering. Set the disabled style
	// directly because EnableWindow(false) would also take focus away.
	user32.NewProc("SetFocus").Call(hwnd)
	const wsDisabled = 0x08000000
	const gwlStyle = ^uintptr(15) // -16
	user32.NewProc("SetWindowLongW").Call(hwnd, gwlStyle, wsDisabled)
	calls = 0
	send.Call(hwnd, wmSetFocus, 0, 0)
	if calls != 0 {
		t.Fatal("forwarded focus before the owner was enabled")
	}
	enable.Call(hwnd, 1)
	if calls != 1 {
		t.Fatal("did not return keyboard focus to the webview")
	}
	send.Call(hwnd, wmEnable, 1, 0)
	if calls != 1 {
		t.Fatal("delivered focus twice")
	}
}
