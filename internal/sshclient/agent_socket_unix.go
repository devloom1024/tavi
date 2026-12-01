//go:build !windows

package sshclient

import "net"

func dialAgentSocket(socket string) (net.Conn, error) {
	return net.Dial("unix", socket)
}
