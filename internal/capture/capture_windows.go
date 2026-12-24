//go:build windows

package capture

import (
	"errors"
	"fmt"
	"runtime"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32                       = windows.NewLazySystemDLL("user32.dll")
	procSetWindowDisplayAffinity = user32.NewProc("SetWindowDisplayAffinity")
	procGetWindowDisplayAffinity = user32.NewProc("GetWindowDisplayAffinity")
	affinityMu                   sync.Mutex
)

const (
	wdaNone               = 0x00
	wdaMonitor            = 0x01 // window shows as black in captures
	wdaExcludeFromCapture = 0x11 // window is left out of captures (Windows 10 2004+)
)

// EnumWindows calls back synchronously. Reuse a single callback because
// syscall.NewCallback allocates a permanent callback slot.
var collectWindow = syscall.NewCallback(func(hwnd windows.HWND, list *[]windows.HWND) uintptr {
	*list = append(*list, hwnd)
	return 1
})

func enumerateWindows() ([]windows.HWND, error) {
	var list []windows.HWND
	// Windows passes the same address back on every callback, even if
	// a callback grows the Go stack. Only Go accesses the slice itself.
	var pin runtime.Pinner
	pin.Pin(&list)
	defer pin.Unpin()
	err := windows.EnumWindows(collectWindow, unsafe.Pointer(&list))
	return list, err
}

func setAffinity(hwnd windows.HWND, mode uint32) error {
	if r, _, err := procSetWindowDisplayAffinity.Call(uintptr(hwnd), uintptr(mode)); r == 0 {
		return err
	}
	return nil
}

func getAffinity(hwnd windows.HWND) (uint32, error) {
	var mode uint32
	if r, _, err := procGetWindowDisplayAffinity.Call(uintptr(hwnd), uintptr(unsafe.Pointer(&mode))); r == 0 {
		return 0, err
	}
	return mode, nil
}

func windowClass(h windows.HWND) (string, error) {
	var class [64]uint16
	n, err := windows.GetClassName(h, &class[0], int32(len(class)))
	if err != nil {
		return "", err
	}
	return windows.UTF16ToString(class[:n]), nil
}

type windowAPI struct {
	enumerate func() ([]windows.HWND, error)
	owner     func(windows.HWND, *uint32) (uint32, error)
	class     func(windows.HWND) (string, error)
	set       func(windows.HWND, uint32) error
	get       func(windows.HWND) (uint32, error)
}

func (api windowAPI) apply(on bool, pid uint32) error {
	hwnds, enumErr := api.enumerate()
	found := false
	var mainErr error
	for _, h := range hwnds {
		var owner uint32
		if tid, err := api.owner(h, &owner); err != nil || tid == 0 || owner != pid {
			continue // Foreign or already destroyed.
		}
		class, classErr := api.class(h)
		// Match Wails' default top-level class, as in winfocus.Install.
		main := classErr == nil && class == "wailsWindow"
		mode := uint32(wdaNone)
		if on {
			mode = wdaExcludeFromCapture
		}
		err := api.set(h, mode)
		if on && err != nil {
			err = api.set(h, wdaMonitor)
		}
		if !main {
			continue // Keep protecting helper windows on a best-effort basis.
		}
		found = true
		if err != nil {
			mainErr = fmt.Errorf("SetWindowDisplayAffinity on main window: %w", err)
			continue
		}
		actual, err := api.get(h)
		if err != nil {
			mainErr = fmt.Errorf("GetWindowDisplayAffinity on main window: %w", err)
		} else if (on && actual != wdaExcludeFromCapture && actual != wdaMonitor) || (!on && actual != wdaNone) {
			mainErr = errors.New("main window display affinity did not match the requested protection")
		}
	}
	if enumErr != nil {
		return fmt.Errorf("EnumWindows: %w", enumErr)
	}
	if !found {
		return errors.New("main application window not found")
	}
	return mainErr
}

func setProtected(on bool) error {
	affinityMu.Lock()
	defer affinityMu.Unlock()
	api := windowAPI{
		enumerate: enumerateWindows, owner: windows.GetWindowThreadProcessId,
		class: windowClass, set: setAffinity, get: getAffinity,
	}
	return api.apply(on, windows.GetCurrentProcessId())
}
