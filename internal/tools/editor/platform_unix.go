//go:build !windows

package editor

import (
	"os"
	"syscall"
)

func registeredInstalls(string) []string           { return nil }
func validateInstallation(name, path string) error { return nil }

func lockSettings(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX)
}
