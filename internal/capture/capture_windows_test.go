//go:build windows

package capture

import (
	"errors"
	"runtime"
	"slices"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

func TestEnumerateOwnWindow(t *testing.T) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	class, err := windows.UTF16PtrFromString("STATIC")
	if err != nil {
		t.Fatal(err)
	}
	h, _, err := user32.NewProc("CreateWindowExW").Call(
		0, uintptr(unsafe.Pointer(class)), 0, 0, 0, 0, 0, 0, 0, 0, 0, 0)
	if h == 0 {
		t.Fatal(err)
	}
	defer user32.NewProc("DestroyWindow").Call(h)
	list, err := enumerateWindows()
	if err != nil || !slices.Contains(list, windows.HWND(h)) {
		t.Fatalf("missing test window: %v", err)
	}
	name, err := windowClass(windows.HWND(h))
	if err != nil || !strings.EqualFold(name, "STATIC") {
		t.Fatalf("cannot identify helper class: %v", err)
	}
	if err := SetProtected(true); err == nil {
		t.Fatal("only a helper window exists in this process")
	}
}

func TestMainWindowProtection(t *testing.T) {
	const (
		pid     = 42
		main    = windows.HWND(1)
		helper  = windows.HWND(2)
		foreign = windows.HWND(3)
	)
	refused := errors.New("operation refused")
	for _, tt := range []struct {
		name        string
		off         bool
		failure     string
		readback    uint32
		wantErr     bool
		wantMainSet []uint32
	}{
		{"enabled", false, "", wdaExcludeFromCapture, false, []uint32{wdaExcludeFromCapture}},
		{"disabled", true, "", wdaNone, false, []uint32{wdaNone}},
		{"legacy fallback", false, "exclude", wdaMonitor, false, []uint32{wdaExcludeFromCapture, wdaMonitor}},
		{"legacy readback", false, "", wdaMonitor, false, []uint32{wdaExcludeFromCapture}},
		{"helper failure", false, "helper", wdaExcludeFromCapture, false, []uint32{wdaExcludeFromCapture}},
		{"main failure", false, "set", wdaNone, true, []uint32{wdaExcludeFromCapture, wdaMonitor}},
		{"disable failure", true, "set", wdaNone, true, []uint32{wdaNone}},
		{"read failure", false, "read", wdaExcludeFromCapture, true, []uint32{wdaExcludeFromCapture}},
		{"no protection", false, "", wdaNone, true, []uint32{wdaExcludeFromCapture}},
		{"unknown mode", false, "", 99, true, []uint32{wdaExcludeFromCapture}},
		{"still enabled", true, "", wdaMonitor, true, []uint32{wdaNone}},
		{"enumeration failed", false, "enum", wdaExcludeFromCapture, true, []uint32{wdaExcludeFromCapture}},
		{"owner lookup failed", false, "owner", wdaNone, true, nil},
		{"class lookup failed", false, "class", wdaNone, true, []uint32{wdaExcludeFromCapture}},
		{"main missing", false, "missing", wdaNone, true, nil},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var mainSet []uint32
			var helperSet, verified bool
			api := windowAPI{
				enumerate: func() ([]windows.HWND, error) {
					list := []windows.HWND{foreign, main, helper}
					switch tt.failure {
					case "missing":
						return []windows.HWND{helper, foreign}, nil
					case "enum":
						return list, refused
					}
					return list, nil
				},
				owner: func(h windows.HWND, owner *uint32) (uint32, error) {
					*owner = pid
					if h == foreign {
						*owner = pid + 1
					}
					if h == main && tt.failure == "owner" {
						return 0, refused
					}
					return 1, nil
				},
				class: func(h windows.HWND) (string, error) {
					if h == helper {
						return "helper", nil
					}
					if tt.failure == "class" {
						return "", refused
					}
					return "wailsWindow", nil
				},
				set: func(h windows.HWND, mode uint32) error {
					switch h {
					case main:
						mainSet = append(mainSet, mode)
						if tt.failure == "set" || (tt.failure == "exclude" && mode == wdaExcludeFromCapture) {
							return refused
						}
					case helper:
						helperSet = true
						if tt.failure == "helper" {
							return refused
						}
					default:
						t.Fatal("attempt to change a foreign window")
					}
					return nil
				},
				get: func(h windows.HWND) (uint32, error) {
					if h != main {
						t.Fatal("wrong window verified")
					}
					verified = true
					if tt.failure == "read" {
						return 0, refused
					}
					return tt.readback, nil
				},
			}
			err := api.apply(!tt.off, pid)
			if (err != nil) != tt.wantErr || !helperSet || (!tt.wantErr && !verified) || !slices.Equal(mainSet, tt.wantMainSet) {
				t.Fatalf("main modes %v, helper %t, verified %t, error %v", mainSet, helperSet, verified, err)
			}
		})
	}
}
