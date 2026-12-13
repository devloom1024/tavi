//go:build !windows

package sshclient

import (
	"context"
	"net"
)

func listenEndpoint(path string) (net.Listener, error) { return net.Listen("unix", path) }
func dialEndpoint(ctx context.Context, path string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}
