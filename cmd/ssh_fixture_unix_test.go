//go:build !windows

package cmd

import (
	"net"
	"path/filepath"
)

func listenTestSSHWorker(dir, name string) (net.Listener, string, error) {
	endpoint := filepath.Join(dir, name+".sock")
	listener, err := net.Listen("unix", endpoint)
	return listener, endpoint, err
}
