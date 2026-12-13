//go:build windows

package sshclient

import (
	"crypto/sha256"
	"encoding/hex"
)

func brokerEndpoint(runtimeDir string) string {
	digest := sha256.Sum256([]byte(runtimeDir))
	return `\\.\pipe\tavi-ssh-broker-` + hex.EncodeToString(digest[:8])
}
