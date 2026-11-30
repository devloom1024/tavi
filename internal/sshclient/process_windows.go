//go:build windows

package sshclient

import "os"

func processAliveRuntime(pid int) bool {
	if pid <= 0 {
		return false
	}
	p, err := os.FindProcess(pid)
	return err == nil && p != nil
}
