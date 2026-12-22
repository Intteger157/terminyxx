//go:build windows

// Package winfocus handles focus returning from WebView2 file dialogs.
package winfocus

import (
	"errors"
	"runtime"
	"syscall"

	"golang.org/x/sys/windows"
)

var (
	user32          = windows.NewLazySystemDLL("user32.dll")
	isWindowEnabled = user32.NewProc("IsWindowEnabled")
	getFocus        = user32.NewProc("GetFocus")
	callWindowProc  = user32.NewProc("CallWindowProcW")
)

const (
	wmSetFocus  = 0x0007
	wmEnable    = 0x000A
	gwlpWndProc = ^uintptr(3) // -4
)

// Install subclasses the single Wails window once, at startup.
func Install() error {
	var target uintptr
	cb := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		var pid uint32
		windows.GetWindowThreadProcessId(windows.HWND(hwnd), &pid)
		if pid == windows.GetCurrentProcessId() {
			var class [64]uint16
			windows.GetClassName(windows.HWND(hwnd), &class[0], int32(len(class)))
			if windows.UTF16ToString(class[:]) == "wailsWindow" {
				target = hwnd
				return 0
			}
		}
		return 1
	})
	err := windows.EnumWindows(cb, nil)
	if target == 0 {
		if err != nil {
			return err
		}
		return errors.New("Wails window not found")
	}
	return subclass(target)
}

func subclass(hwnd uintptr) error {
	// OnStartup runs off the UI thread. Publish the previous procedure
	// before the UI thread can forward its first message.
	ready := make(chan struct{})
	defer close(ready)
	var prev uintptr
	var pending bool // accessed only on the window thread
	proc := syscall.NewCallback(func(h, msg, wp, lp uintptr) uintptr {
		<-ready
		// WebView2's file picker can restore focus before it re-enables
		// the owner. Wails calls MoveFocus on WM_SETFOCUS, which fails on
		// a disabled window and makes go-webview2 exit the process.
		if msg == wmSetFocus {
			enabled, _, _ := isWindowEnabled.Call(h)
			pending = enabled == 0
			if pending {
				return 0
			}
		}
		result, _, _ := callWindowProc.Call(prev, h, msg, wp, lp)
		if msg == wmEnable && wp != 0 && pending {
			pending = false
			// Only hand focus to the webview if the owner still holds it.
			if focused, _, _ := getFocus.Call(); focused == h {
				callWindowProc.Call(prev, h, wmSetFocus, 0, 0)
			}
		}
		return result
	})
	var err error
	prev, err = setWindowProc(hwnd, proc)
	return err
}

func setWindowProc(hwnd, proc uintptr) (uintptr, error) {
	set := user32.NewProc("SetWindowLongPtrW")
	if runtime.GOARCH == "386" {
		set = user32.NewProc("SetWindowLongW")
	}
	prev, _, err := set.Call(hwnd, gwlpWndProc, proc)
	if prev == 0 {
		return 0, err
	}
	return prev, nil
}
