package sshclient

import (
	"bufio"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"net"
	"os"
	"strings"
)

// KnownHosts validates the local trust file before a connector is allowed to
// perform a handshake. The actual x/crypto/ssh callback belongs in the
// connector implementation; this guard prevents silent insecure fallback.
type KnownHosts struct{ Path string }

func (k KnownHosts) Validate() error {
	if k.Path == "" {
		return sshError(CodeHostKeyRejected, "known_hosts path is required", 3, nil)
	}
	info, err := os.Stat(k.Path)
	if err != nil || !info.Mode().IsRegular() {
		return sshError(CodeHostKeyRejected, "known_hosts is missing or unreadable", 3, err)
	}
	f, err := os.Open(k.Path)
	if err != nil {
		return sshError(CodeHostKeyRejected, "known_hosts is unreadable", 3, err)
	}
	defer f.Close()
	return nil
}
func (k KnownHosts) Match(host string, key []byte) bool {
	f, err := os.Open(k.Path)
	if err != nil {
		return false
	}
	defer f.Close()
	sum := sha256.Sum256(key)
	want := base64.StdEncoding.EncodeToString(sum[:])
	scan := bufio.NewScanner(f)
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) >= 3 && (fields[0] == host || fields[0] == net.JoinHostPort(host, "22")) {
			return fields[2] == want
		}
	}
	return false
}
func HostPort(p Profile) string {
	host := p.Host
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("%s:%d", host, p.Port)
}
