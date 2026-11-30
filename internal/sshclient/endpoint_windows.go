//go:build windows

package sshclient

import (
	"context"
	"github.com/Microsoft/go-winio"
	"net"
)

func listenEndpoint(path string) (net.Listener, error) {
	return winio.ListenPipe(path, &winio.PipeConfig{})
}
func dialEndpoint(ctx context.Context, path string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, path)
}
