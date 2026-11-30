package sshclient

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
	"golang.org/x/crypto/ssh/knownhosts"
)

type fakeKeychain struct {
	mu      sync.Mutex
	values  map[string]string
	errors  map[string]error
	reads   map[string]int
	deleted []string
}

func (k *fakeKeychain) Get(profile string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	if k.reads == nil {
		k.reads = map[string]int{}
	}
	k.reads[profile]++
	if err := k.errors[profile]; err != nil {
		return "", err
	}
	value := k.values[profile]
	if value == "" {
		return "", ErrCredentialMissing
	}
	return value, nil
}

func (k *fakeKeychain) Delete(profile string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.deleted = append(k.deleted, profile)
	delete(k.values, profile)
	return nil
}

func (k *fakeKeychain) readCount(profile string) int {
	k.mu.Lock()
	defer k.mu.Unlock()
	return k.reads[profile]
}

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func newFakeClock() *fakeClock { return &fakeClock{now: time.Unix(1000, 0)} }
func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fakeConnection struct {
	mu          sync.Mutex
	exec        func(context.Context, string) (ExecResult, error)
	closed      bool
	closeCount  int
	shell       *fakeShell
	forwardings []*fakeForward
}

func (c *fakeConnection) Exec(ctx context.Context, command string) (ExecResult, error) {
	c.mu.Lock()
	fn := c.exec
	closed := c.closed
	c.mu.Unlock()
	if closed {
		return ExecResult{}, sshError(CodeSessionLost, "fake connection closed", 3, nil)
	}
	if fn != nil {
		return fn(ctx, command)
	}
	return ExecResult{Stdout: []byte(command)}, nil
}

func (c *fakeConnection) Close() error {
	c.mu.Lock()
	c.closed = true
	c.closeCount++
	shell := c.shell
	c.mu.Unlock()
	if shell != nil {
		_ = shell.Close()
	}
	return nil
}

func (c *fakeConnection) OpenShell(context.Context, uint32, uint32) (Shell, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.shell == nil {
		c.shell = newFakeShell()
	}
	return c.shell, nil
}

func (c *fakeConnection) StartForward(context.Context, Forwarding) (io.Closer, error) {
	f := &fakeForward{failed: make(chan struct{})}
	c.mu.Lock()
	c.forwardings = append(c.forwardings, f)
	c.mu.Unlock()
	return f, nil
}

type fakeConnector struct {
	mu          sync.Mutex
	connections []*fakeConnection
	next        func(Profile, Credential) (Connection, error)
}

func (c *fakeConnector) Connect(_ context.Context, p Profile, credential Credential) (Connection, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.next != nil {
		conn, err := c.next(p, credential)
		if err != nil {
			return nil, err
		}
		if fake, ok := conn.(*fakeConnection); ok {
			c.connections = append(c.connections, fake)
		}
		return conn, nil
	}
	conn := &fakeConnection{}
	c.connections = append(c.connections, conn)
	return conn, nil
}

type fakeForward struct {
	once   sync.Once
	closed atomic.Bool
	failed chan struct{}
}

func (f *fakeForward) Close() error {
	f.once.Do(func() { f.closed.Store(true); close(f.failed) })
	return nil
}
func (f *fakeForward) Done() <-chan struct{} { return f.failed }

type fakeShell struct {
	stdoutR *io.PipeReader
	stdoutW *io.PipeWriter
	stderrR *io.PipeReader
	stderrW *io.PipeWriter
	wait    chan error
	close   sync.Once
	waits   atomic.Int32
	mu      sync.Mutex
	input   bytes.Buffer
	cols    uint32
	rows    uint32
}

func newFakeShell() *fakeShell {
	outR, outW := io.Pipe()
	errR, errW := io.Pipe()
	return &fakeShell{stdoutR: outR, stdoutW: outW, stderrR: errR, stderrW: errW, wait: make(chan error, 1)}
}
func (s *fakeShell) Read(p []byte) (int, error) { return s.stdoutR.Read(p) }
func (s *fakeShell) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.input.Write(p)
}
func (s *fakeShell) Resize(cols, rows uint32) error {
	s.mu.Lock()
	s.cols, s.rows = cols, rows
	s.mu.Unlock()
	return nil
}
func (s *fakeShell) Wait() error {
	s.waits.Add(1)
	return <-s.wait
}
func (s *fakeShell) Stderr() io.Reader { return s.stderrR }
func (s *fakeShell) Close() error {
	s.close.Do(func() {
		_ = s.stdoutR.Close()
		_ = s.stdoutW.Close()
		_ = s.stderrR.Close()
		_ = s.stderrW.Close()
		select {
		case s.wait <- errors.New("shell closed"):
		default:
		}
	})
	return nil
}

type sshFixture struct {
	t           *testing.T
	listener    net.Listener
	hostKey     ssh.Signer
	userKey     ssh.Signer
	userPrivate crypto.Signer
	password    string
	publicKey   bool
	commands    atomic.Int32
	resizes     chan [2]uint32
	stop        chan struct{}
	done        chan struct{}
}

func TestSSHWorkerHelper(t *testing.T) {
	if os.Getenv("TAVI_SSH_WORKER_HELPER") != "1" {
		return
	}
	if err := RunWorker(context.Background(), os.Stdin); err != nil {
		t.Fatal(err)
	}
}

func newSSHFixture(t *testing.T, password string, publicKey bool) *sshFixture {
	t.Helper()
	_, hostPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	hostKey, err := ssh.NewSignerFromKey(hostPrivate)
	if err != nil {
		t.Fatal(err)
	}
	_, userPrivate, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	userKey, err := ssh.NewSignerFromKey(userPrivate)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	f := &sshFixture{t: t, listener: listener, hostKey: hostKey, userKey: userKey, userPrivate: userPrivate, password: password, publicKey: publicKey, resizes: make(chan [2]uint32, 4), stop: make(chan struct{}), done: make(chan struct{})}
	t.Cleanup(f.Close)
	go f.serve()
	return f
}

func (f *sshFixture) Profile(auth string) Profile {
	return Profile{Host: "127.0.0.1", Port: f.listener.Addr().(*net.TCPAddr).Port, User: "tester", Auth: auth}
}

func (f *sshFixture) KnownHosts(t *testing.T, signer ssh.Signer) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "known_hosts")
	line := knownhosts.Line([]string{f.listener.Addr().String()}, signer.PublicKey()) + "\n"
	if err := os.WriteFile(path, []byte(line), 0600); err != nil {
		t.Fatal(err)
	}
	return path
}

func (f *sshFixture) Close() {
	select {
	case <-f.stop:
		return
	default:
		close(f.stop)
		_ = f.listener.Close()
	}
	select {
	case <-f.done:
	case <-time.After(time.Second):
	}
}

func (f *sshFixture) serve() {
	defer close(f.done)
	for {
		conn, err := f.listener.Accept()
		if err != nil {
			return
		}
		go f.handle(conn)
	}
}

func (f *sshFixture) handle(conn net.Conn) {
	config := &ssh.ServerConfig{}
	if f.password != "" {
		config.PasswordCallback = func(meta ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
			if meta.User() == "tester" && string(pass) == f.password {
				return nil, nil
			}
			return nil, errors.New("bad password")
		}
	}
	if f.publicKey {
		config.PublicKeyCallback = func(meta ssh.ConnMetadata, key ssh.PublicKey) (*ssh.Permissions, error) {
			if meta.User() == "tester" && bytes.Equal(key.Marshal(), f.userKey.PublicKey().Marshal()) {
				return nil, nil
			}
			return nil, errors.New("bad public key")
		}
	}
	config.AddHostKey(f.hostKey)
	server, chans, reqs, err := ssh.NewServerConn(conn, config)
	if err != nil {
		return
	}
	defer server.Close()
	go ssh.DiscardRequests(reqs)
	for newChannel := range chans {
		if newChannel.ChannelType() != "session" {
			_ = newChannel.Reject(ssh.UnknownChannelType, "session only")
			continue
		}
		channel, requests, err := newChannel.Accept()
		if err != nil {
			continue
		}
		go f.handleChannel(channel, requests)
	}
}

func (f *sshFixture) handleChannel(channel ssh.Channel, requests <-chan *ssh.Request) {
	defer channel.Close()
	for req := range requests {
		switch req.Type {
		case "pty-req":
			_ = req.Reply(true, nil)
		case "window-change":
			var size struct{ Rows, Cols, Width, Height uint32 }
			if ssh.Unmarshal(req.Payload, &size) == nil {
				f.resizes <- [2]uint32{size.Cols, size.Rows}
			}
			_ = req.Reply(true, nil)
		case "shell":
			_ = req.Reply(true, nil)
			_, _ = channel.Write([]byte("ready\n"))
			go f.echoShell(channel)
		case "exec":
			var payload struct{ Command string }
			_ = ssh.Unmarshal(req.Payload, &payload)
			_ = req.Reply(true, nil)
			f.commands.Add(1)
			if strings.Contains(payload.Command, "exit7") {
				_, _ = channel.Write([]byte("stdout\n"))
				_, _ = channel.Stderr().Write([]byte("stderr\n"))
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{7}))
			} else {
				_, _ = channel.Write([]byte(payload.Command))
				_, _ = channel.SendRequest("exit-status", false, ssh.Marshal(struct{ Status uint32 }{0}))
			}
			return
		}
	}
}

func (f *sshFixture) echoShell(channel ssh.Channel) {
	buf := make([]byte, 256)
	for {
		n, err := channel.Read(buf)
		if err != nil {
			return
		}
		if _, err = channel.Write(buf[:n]); err != nil {
			return
		}
	}
}

func startAgent(t *testing.T, signer crypto.Signer) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "tavi-agent-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := filepath.Join(dir, "agent.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	keyring := agent.NewKeyring()
	if err = keyring.Add(agent.AddedKey{PrivateKey: signer}); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop); _ = listener.Close() })
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				select {
				case <-stop:
					return
				default:
				}
				continue
			}
			go func() { _ = agent.ServeAgent(keyring, conn); _ = conn.Close() }()
		}
	}()
	return path
}

func writeWorkerState(t *testing.T, dir, id, endpoint, token string, state State) workerDiskState {
	t.Helper()
	s := workerDiskState{State: state, Endpoint: endpoint}
	if err := (&RuntimeManager{Runtime: dir}).writeState(s, token); err != nil {
		t.Fatal(err)
	}
	return s
}

func respondToRequest(t *testing.T, endpoint, token string, response IPCResponse) {
	t.Helper()
	conn, err := dialEndpoint(context.Background(), endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var request IPCRequest
	if err = ReadFrame(conn, &request); err != nil {
		t.Fatal(err)
	}
	if request.Token != token {
		t.Fatalf("wrong token %q", request.Token)
	}
	if err = WriteFrame(conn, response); err != nil {
		t.Fatal(err)
	}
}

func encodeU32(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}

func assertCode(err error, want Code) error {
	var typed *Error
	if !errors.As(err, &typed) {
		return fmt.Errorf("error %T is not ssh error: %v", err, err)
	}
	if typed.Code != want {
		return fmt.Errorf("error code %s, want %s", typed.Code, want)
	}
	return nil
}
