package sshclient

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

var errHostKeyRejected = errors.New("host key rejected")

// NativeConnector is the production connector. It uses x/crypto/ssh for TCP,
// host-key verification, authentication, channels and command execution. Tests
// can inject Connector instead of opening a real network connection.
type NativeConnector struct {
	Dialer      net.Dialer
	Timeout     time.Duration
	AgentSocket string
}

func (c NativeConnector) Connect(ctx context.Context, p Profile, credential Credential) (Connection, error) {
	if p.Port == 0 {
		p.Port = DefaultPort
	}
	hosts := p.KnownHosts
	if hosts == "" {
		home, _ := os.UserHomeDir()
		hosts = filepath.Join(home, ".ssh", "known_hosts")
	}
	callback, err := knownhosts.New(hosts)
	if err != nil {
		return nil, sshError(CodeHostKeyRejected, "cannot load known_hosts", 3, err)
	}
	auth, cleanup, err := nativeAuth(p, credential, c.AgentSocket)
	if err != nil {
		return nil, err
	}
	defer cleanup()
	config := &ssh.ClientConfig{User: p.User, Auth: auth, HostKeyCallback: func(host string, remote net.Addr, key ssh.PublicKey) error {
		if err := callback(host, remote, key); err != nil {
			return fmt.Errorf("%w: %v", errHostKeyRejected, err)
		}
		return nil
	}, Timeout: c.timeout()}
	address := HostPort(p)
	conn, err := c.Dialer.DialContext(ctx, "tcp", address)
	if err != nil {
		return nil, sshError(CodeConnectFailed, "cannot reach SSH host", 3, err)
	}
	cc, chans, reqs, err := ssh.NewClientConn(conn, address, config)
	if err != nil {
		_ = conn.Close()
		if errors.Is(err, errHostKeyRejected) || strings.Contains(strings.ToLower(err.Error()), "host key") {
			return nil, sshError(CodeHostKeyRejected, "SSH host key was rejected", 3, err)
		}
		if strings.Contains(strings.ToLower(err.Error()), "unable to authenticate") {
			return nil, sshError(CodeAuthFailed, "SSH authentication failed", 3, err)
		}
		return nil, sshError(CodeConnectFailed, "SSH handshake failed", 3, err)
	}
	return &nativeConnection{client: ssh.NewClient(cc, chans, reqs)}, nil
}
func (c NativeConnector) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 30 * time.Second
}

func nativeAuth(p Profile, credential Credential, socket string) ([]ssh.AuthMethod, func(), error) {
	var methods []ssh.AuthMethod
	var closers []func()
	if p.Auth == "agent" || p.Auth == "" {
		if socket == "" {
			socket = os.Getenv("SSH_AUTH_SOCK")
		}
		if socket != "" {
			conn, err := net.Dial("unix", socket)
			if err == nil {
				client := agent.NewClient(conn)
				methods = append(methods, ssh.PublicKeysCallback(client.Signers))
				closers = append(closers, func() { _ = conn.Close() })
			}
		}
	}
	if p.IdentityFile != "" {
		data, err := os.ReadFile(p.IdentityFile)
		if err != nil {
			return nil, func() {}, sshError(CodeCredentialDenied, "cannot read identity file", 3, err)
		}
		var signer ssh.Signer
		if credential.Secret != "" {
			signer, err = ssh.ParsePrivateKeyWithPassphrase(data, []byte(credential.Secret))
		} else {
			signer, err = ssh.ParsePrivateKey(data)
		}
		if err != nil {
			return nil, func() {}, sshError(CodeCredentialDenied, "cannot unlock identity file", 3, err)
		}
		methods = append(methods, ssh.PublicKeys(signer))
	}
	if p.Auth == "password" || ((p.Auth == "" || p.Auth == "password") && credential.Secret != "") {
		methods = append(methods, ssh.Password(credential.Secret))
	}
	if len(methods) == 0 {
		return nil, func() {}, sshError(CodeCredentialRequired, "SSH authentication credential is required", 3, ErrCredentialMissing)
	}
	return methods, func() {
		for _, close := range closers {
			close()
		}
	}, nil
}

type nativeConnection struct{ client *ssh.Client }

func (c *nativeConnection) Exec(ctx context.Context, command string) (ExecResult, error) {
	session, err := c.client.NewSession()
	if err != nil {
		return ExecResult{}, sshError(CodeConnectFailed, "cannot open SSH exec channel", 3, err)
	}
	defer session.Close()
	var stdout, stderr bytes.Buffer
	session.Stdout = &stdout
	session.Stderr = &stderr
	done := make(chan error, 1)
	go func() { done <- session.Run(command) }()
	select {
	case err = <-done:
	case <-ctx.Done():
		_ = session.Close()
		<-done
		return ExecResult{}, sshError(CodeExecUnknown, "SSH command outcome is unknown", 3, ctx.Err())
	}
	result := ExecResult{Stdout: stdout.Bytes(), Stderr: stderr.Bytes(), ExitCode: 0}
	if err != nil {
		var exit *ssh.ExitError
		if errors.As(err, &exit) {
			result.ExitCode = exit.ExitStatus()
			return result, nil
		}
		return result, sshError(CodeExecUnknown, "SSH command outcome is unknown", 3, err)
	}
	return result, nil
}
func (c *nativeConnection) Close() error {
	if c == nil || c.client == nil {
		return nil
	}
	return c.client.Close()
}
