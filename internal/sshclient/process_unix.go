//go:build !windows

package sshclient

import (
	"os"
	"syscall"
)

func processAliveRuntime(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	if err != nil {
		return false
	}
	return p.Signal(syscall.Signal(0)) == nil
}
