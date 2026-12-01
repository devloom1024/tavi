//go:build windows

package sshclient

import (
	"context"
	"net"

	"github.com/Microsoft/go-winio"
)

func dialAgentSocket(socket string) (net.Conn, error) {
	if len(socket) >= 9 && socket[:9] == `\\.\pipe\` {
		return winio.DialPipeContext(context.Background(), socket)
	}
	return net.Dial("tcp", socket)
}
