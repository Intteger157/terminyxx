package mcpbridge

import (
	"os/exec"
	"path/filepath"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func hideConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
}

// An Explorer launch does not inherit the desktop app's private PATH.
// Resolve its registered package for this user, independent of version.
func desktopCLI() string {
	dll := windows.NewLazySystemDLL("kernel32.dll")
	packages := dll.NewProc("GetPackagesByPackageFamily")
	path := dll.NewProc("GetPackagePathByFullName")
	if packages.Find() != nil || path.Find() != nil {
		return ""
	}
	family, _ := windows.UTF16PtrFromString("OpenAI.Codex_2p2nqsd0c76g0")
	var names [16]*uint16
	var buffer [4096]uint16
	count, size := uint32(len(names)), uint32(len(buffer))
	rc, _, _ := packages.Call(uintptr(unsafe.Pointer(family)), uintptr(unsafe.Pointer(&count)),
		uintptr(unsafe.Pointer(&names[0])), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&buffer[0])))
	if rc != 0 {
		return ""
	}
	var root [32768]uint16
	for _, name := range names[:count] {
		size = uint32(len(root))
		rc, _, _ = path.Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&root[0])))
		if rc == 0 {
			dir := filepath.Join(windows.UTF16ToString(root[:size]), "app", "resources")
			if _, err := exec.LookPath(filepath.Join(dir, "codex.exe")); err == nil {
				return dir
			}
		}
	}
	return ""
}
