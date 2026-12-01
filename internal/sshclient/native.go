package sshclient

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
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
	Dialer          net.Dialer
	Timeout         time.Duration
	AgentSocket     string
	TaviAgentSocket string
}

type Shell interface {
	io.ReadWriteCloser
	Resize(cols, rows uint32) error
	Wait() error
	Stderr() io.Reader
}
type InteractiveConnection interface {
	OpenShell(context.Context, uint32, uint32) (Shell, error)
}
type ForwardingConnection interface {
	StartForward(context.Context, Forwarding) (io.Closer, error)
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
	auth, cleanup, err := nativeAuth(p, credential, c.AgentSocket, c.TaviAgentSocket)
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
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "agent") && (strings.Contains(lower, "denied") || strings.Contains(lower, "refused") || strings.Contains(lower, "failed")) {
			return nil, sshError(CodeCredentialDenied, "SSH agent denied the signature", 3, err)
		}
		if strings.Contains(lower, "unable to authenticate") {
			return nil, sshError(CodeAuthFailed, "SSH authentication failed", 3, err)
		}
		return nil, sshError(CodeConnectFailed, "SSH handshake failed", 3, err)
	}
	client := ssh.NewClient(cc, chans, reqs)
	lost := make(chan struct{})
	go func() {
		_ = client.Wait()
		close(lost)
	}()
	return &nativeConnection{client: client, lost: lost, connector: c, profile: p, credential: credential}, nil
}
func (c NativeConnector) timeout() time.Duration {
	if c.Timeout > 0 {
		return c.Timeout
	}
	return 30 * time.Second
}

func nativeAuth(p Profile, credential Credential, socket, taviSocket string) ([]ssh.AuthMethod, func(), error) {
	var methods []ssh.AuthMethod
	var closers []func()
	if p.Auth == "agent" || p.Auth == "" {
		sockets := []string{socket}
		if sockets[0] == "" {
			sockets[0] = os.Getenv("SSH_AUTH_SOCK")
		}
		if taviSocket == "" {
			taviSocket = os.Getenv("TAVI_SSH_AGENT_SOCK")
		}
		if taviSocket != "" && taviSocket != sockets[0] {
			sockets = append(sockets, taviSocket)
		}
		for _, agentSocket := range sockets {
			if agentSocket == "" {
				continue
			}
			conn, err := net.Dial("unix", agentSocket)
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

type nativeConnection struct {
	mu         sync.Mutex
	client     *ssh.Client
	lost       chan struct{}
	connector  NativeConnector
	profile    Profile
	credential Credential
}

func (c *nativeConnection) Reconnect(ctx context.Context) error {
	next, err := c.connector.Connect(ctx, c.profile, c.credential)
	if err != nil {
		return err
	}
	connected, ok := next.(*nativeConnection)
	if !ok {
		return sshError(CodeConnectFailed, "SSH reconnect returned an invalid connection", 3, nil)
	}
	c.mu.Lock()
	old := c.client
	c.client = connected.client
	c.lost = connected.lost
	c.mu.Unlock()
	if old != nil {
		_ = old.Close()
	}
	return nil
}

func (c *nativeConnection) Exec(ctx context.Context, command string) (ExecResult, error) {
	c.mu.Lock()
	client := c.client
	c.mu.Unlock()
	session, err := client.NewSession()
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
	if c == nil {
		return nil
	}
	c.mu.Lock()
	client := c.client
	c.mu.Unlock()
	if client == nil {
		return nil
	}
	return client.Close()
}

type nativeShell struct {
	session *ssh.Session
	stdin   io.WriteCloser
	stdout  io.Reader
	stderr  io.Reader
}

func (c *nativeConnection) OpenShell(ctx context.Context, cols, rows uint32) (Shell, error) {
	_ = ctx
	c.mu.Lock()
	client := c.client
	c.mu.Unlock()
	session, err := client.NewSession()
	if err != nil {
		return nil, sshError(CodeConnectFailed, "cannot open SSH shell", 3, err)
	}
	if cols == 0 {
		cols = 80
	}
	if rows == 0 {
		rows = 24
	}
	if err = session.RequestPty("xterm", int(rows), int(cols), ssh.TerminalModes{}); err != nil {
		_ = session.Close()
		return nil, sshError(CodeConnectFailed, "cannot allocate remote PTY", 3, err)
	}
	stdin, err := session.StdinPipe()
	if err != nil {
		_ = session.Close()
		return nil, sshError(CodeConnectFailed, "cannot open PTY input", 3, err)
	}
	stdout, err := session.StdoutPipe()
	if err != nil {
		_ = session.Close()
		return nil, sshError(CodeConnectFailed, "cannot open PTY output", 3, err)
	}
	stderr, err := session.StderrPipe()
	if err != nil {
		_ = session.Close()
		return nil, sshError(CodeConnectFailed, "cannot open PTY error stream", 3, err)
	}
	if err = session.Shell(); err != nil {
		_ = session.Close()
		return nil, sshError(CodeConnectFailed, "cannot start remote shell", 3, err)
	}
	return &nativeShell{session: session, stdin: stdin, stdout: stdout, stderr: stderr}, nil
}
func (s *nativeShell) Read(p []byte) (int, error)  { return s.stdout.Read(p) }
func (s *nativeShell) Write(p []byte) (int, error) { return s.stdin.Write(p) }
func (s *nativeShell) Close() error                { _ = s.stdin.Close(); return s.session.Close() }
func (s *nativeShell) Resize(cols, rows uint32) error {
	return s.session.WindowChange(int(rows), int(cols))
}
func (s *nativeShell) Wait() error       { return s.session.Wait() }
func (s *nativeShell) Stderr() io.Reader { return s.stderr }

type nativeForward struct {
	listener net.Listener
	done     chan struct{}
	failed   chan struct{}
	once     sync.Once
	failOnce sync.Once
}

func (c *nativeConnection) StartForward(ctx context.Context, f Forwarding) (io.Closer, error) {
	if f.Kind != "local" && f.Kind != "remote" && f.Kind != "dynamic" {
		return nil, sshError(CodeConfigInvalid, "unsupported forwarding kind", 2, nil)
	}
	var listener net.Listener
	var err error
	if f.Kind == "remote" {
		c.mu.Lock()
		client := c.client
		lost := c.lost
		c.mu.Unlock()
		listener, err = client.Listen("tcp", f.Listen)
		if err != nil {
			return nil, sshError(CodeConnectFailed, "cannot listen for SSH forwarding", 3, err)
		}
		forward := &nativeForward{listener: listener, done: make(chan struct{}), failed: make(chan struct{})}
		go func() {
			select {
			case <-lost:
				forward.fail()
			case <-forward.done:
			}
		}()
		return c.serveForward(ctx, f, forward), nil
	} else {
		listener, err = net.Listen("tcp", f.Listen)
	}
	if err != nil {
		return nil, sshError(CodeConnectFailed, "cannot listen for SSH forwarding", 3, err)
	}
	forward := &nativeForward{listener: listener, done: make(chan struct{}), failed: make(chan struct{})}
	return c.serveForward(ctx, f, forward), nil
}

func (c *nativeConnection) serveForward(ctx context.Context, f Forwarding, forward *nativeForward) io.Closer {
	go func() {
		for {
			local, err := forward.listener.Accept()
			if err != nil {
				forward.fail()
				return
			}
			go func() {
				defer local.Close()
				var targetErr error
				target := f.Target
				if f.Kind == "dynamic" {
					target, targetErr = readSOCKS5Target(local)
					if targetErr != nil {
						return
					}
				}
				var remote net.Conn
				if f.Kind == "remote" {
					// The SSH server accepted this connection on the remote
					// listener. The destination is a service reachable from the
					// local machine running Tavi.
					remote, targetErr = net.Dial("tcp", target)
				} else {
					c.mu.Lock()
					client := c.client
					c.mu.Unlock()
					remote, targetErr = client.Dial("tcp", target)
				}
				if targetErr != nil {
					return
				}
				defer remote.Close()
				if f.Kind == "dynamic" {
					if _, targetErr = local.Write([]byte{5, 0, 0, 1, 0, 0, 0, 0, 0, 0}); targetErr != nil {
						return
					}
				}
				go io.Copy(remote, local)
				_, _ = io.Copy(local, remote)
			}()
		}
	}()
	go func() {
		select {
		case <-ctx.Done():
			_ = forward.Close()
		case <-forward.done:
		}
	}()
	return forward
}

func readSOCKS5Target(conn net.Conn) (string, error) {
	var header [2]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil || header[0] != 5 {
		return "", fmt.Errorf("invalid SOCKS5 greeting")
	}
	methods := make([]byte, int(header[1]))
	if _, err := io.ReadFull(conn, methods); err != nil {
		return "", err
	}
	if _, err := conn.Write([]byte{5, 0}); err != nil {
		return "", err
	}
	var request [4]byte
	if _, err := io.ReadFull(conn, request[:]); err != nil || request[0] != 5 || request[1] != 1 {
		return "", fmt.Errorf("unsupported SOCKS5 request")
	}
	var host string
	switch request[3] {
	case 1:
		var raw [4]byte
		if _, err := io.ReadFull(conn, raw[:]); err != nil {
			return "", err
		}
		host = net.IP(raw[:]).String()
	case 3:
		var length [1]byte
		if _, err := io.ReadFull(conn, length[:]); err != nil {
			return "", err
		}
		raw := make([]byte, int(length[0]))
		if _, err := io.ReadFull(conn, raw); err != nil {
			return "", err
		}
		host = string(raw)
	case 4:
		var raw [16]byte
		if _, err := io.ReadFull(conn, raw[:]); err != nil {
			return "", err
		}
		host = net.IP(raw[:]).String()
	default:
		return "", fmt.Errorf("unsupported SOCKS5 address")
	}
	var port [2]byte
	if _, err := io.ReadFull(conn, port[:]); err != nil {
		return "", err
	}
	return net.JoinHostPort(host, fmt.Sprint(binary.BigEndian.Uint16(port[:]))), nil
}
func (f *nativeForward) Close() error {
	f.once.Do(func() { close(f.done) })
	return f.listener.Close()
}

func (f *nativeForward) Done() <-chan struct{} { return f.failed }

func (f *nativeForward) fail() {
	select {
	case <-f.done:
		return
	default:
	}
	f.failOnce.Do(func() { close(f.failed) })
	_ = f.listener.Close()
}
