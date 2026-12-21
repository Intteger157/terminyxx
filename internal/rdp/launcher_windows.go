//go:build windows

package rdp

import (
	"fmt"
	"os"
	"os/exec"
	"time"
)

type platformLauncher struct{}

func newPlatformLauncher() Launcher {
	return &platformLauncher{}
}

func (l *platformLauncher) Launch(profile RDPProfile) error {
	filePath, err := writeTempRDP(buildRDPFile(profile, true))
	if err != nil {
		return fmt.Errorf("write rdp file: %w", err)
	}
	// mstsc can use its own saved credentials or prompt through Windows.
	cmd := exec.Command("mstsc.exe", filePath)
	if err := cmd.Start(); err != nil {
		_ = os.Remove(filePath)
		return err
	}
	go func() { _ = cmd.Wait() }()
	// mstsc reads the file at startup; remove it shortly after.
	time.AfterFunc(30*time.Second, func() { _ = os.Remove(filePath) })
	return nil
}
