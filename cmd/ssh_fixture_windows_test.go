package cmd

import (
	"net"
	"path/filepath"

	"github.com/Microsoft/go-winio"
)

func listenTestSSHWorker(dir, name string) (net.Listener, string, error) {
	endpoint := `\\.\pipe\` + filepath.Base(dir) + "-" + name
	listener, err := winio.ListenPipe(endpoint, nil)
	return listener, endpoint, err
}
