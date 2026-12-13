//go:build !windows

package sshclient

import "path/filepath"

func brokerEndpoint(runtimeDir string) string {
	return filepath.Join(runtimeDir, "broker.sock")
}
