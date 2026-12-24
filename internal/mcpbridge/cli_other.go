//go:build !windows

package mcpbridge

import (
	"os/exec"
	"runtime"
)

func desktopCLI() string {
	if runtime.GOOS == "darwin" {
		return "/Applications/Codex.app/Contents/Resources"
	}
	return ""
}

func hideConsole(*exec.Cmd) {}
