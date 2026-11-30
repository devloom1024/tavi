package sshclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

type RuntimeManager struct {
	Config       *Config
	Broker       *CredentialBroker
	Runtime      string
	Binary       string
	StartTimeout time.Duration
	DrainTimeout time.Duration
	Clock        func() time.Time
}
type workerDiskState struct {
	State
	Endpoint    string `json:"endpoint"`
	TokenDigest string `json:"tokenDigest"`
}
type workerBootstrap struct {
	Profile    Profile    `json:"profile"`
	Name       string     `json:"name"`
	Credential Credential `json:"credential,omitempty"`
	ID         string     `json:"id"`
	Token      string     `json:"token"`
	Runtime    string     `json:"runtime"`
	Endpoint   string     `json:"endpoint"`
}
type slotOwner struct {
	PID       int       `json:"pid"`
	Token     string    `json:"token"`
	CreatedAt time.Time `json:"createdAt"`
}

func NewRuntimeManager(cfg *Config, broker *CredentialBroker, runtime, binary string) *RuntimeManager {
	if runtime == "" {
		runtime = filepath.Join(os.TempDir(), "tavi-ssh")
	}
	if binary == "" {
		binary, _ = os.Executable()
	}
	return &RuntimeManager{Config: cfg, Broker: broker, Runtime: runtime, Binary: binary, StartTimeout: 30 * time.Second, DrainTimeout: 30 * time.Second, Clock: time.Now}
}
func (m *RuntimeManager) now() time.Time {
	if m.Clock != nil {
		return m.Clock()
	}
	return time.Now()
}
func (m *RuntimeManager) SetClock(clock func() time.Time) { m.Clock = clock }
func (m *RuntimeManager) ensureRuntime() error {
	if err := os.MkdirAll(m.Runtime, 0700); err != nil {
		return err
	}
	return os.Chmod(m.Runtime, 0700)
}
func (m *RuntimeManager) statePath(id string) string { return filepath.Join(m.Runtime, id+".json") }
func (m *RuntimeManager) tokenPath(id string) string { return filepath.Join(m.Runtime, id+".token") }
func (m *RuntimeManager) endpoint(id string) string {
	if runtime.GOOS == "windows" {
		return `\\.\pipe\tavi-ssh-` + id
	}
	return filepath.Join(m.Runtime, id+".sock")
}
func (m *RuntimeManager) profileLock(ctx context.Context, name string) (func(), error) {
	if err := m.ensureRuntime(); err != nil {
		return nil, err
	}
	sum := sha256.Sum256([]byte(name))
	dir := filepath.Join(m.Runtime, "slot-"+hex.EncodeToString(sum[:8])+".lock")
	deadline := m.now().Add(30 * time.Second)
	for {
		err := os.Mkdir(dir, 0700)
		if err == nil {
			owner := slotOwner{PID: os.Getpid(), Token: randomID(), CreatedAt: m.now()}
			data, _ := json.Marshal(owner)
			if e := os.WriteFile(filepath.Join(dir, "owner.json"), data, 0600); e != nil {
				_ = os.Remove(dir)
				return nil, e
			}
			return func() { _ = os.RemoveAll(dir) }, nil
		}
		if !os.IsExist(err) {
			return nil, err
		}
		if data, e := os.ReadFile(filepath.Join(dir, "owner.json")); e == nil {
			var owner slotOwner
			if json.Unmarshal(data, &owner) == nil && !processAliveRuntime(owner.PID) {
				_ = os.RemoveAll(dir)
				continue
			}
		} else if info, e := os.Stat(dir); e == nil && m.now().Sub(info.ModTime()) > 5*time.Minute {
			_ = os.RemoveAll(dir)
			continue
		}
		if m.now().After(deadline) {
			return nil, sshError(CodeSessionBusy, "profile slot is busy", 3, err)
		}
		timer := time.NewTimer(20 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, ctx.Err()
		case <-timer.C:
		}
	}
}
func (m *RuntimeManager) getCredential(ctx context.Context, name string, p Profile) (Credential, error) {
	if p.Auth == "agent" {
		return Credential{}, nil
	}
	if m.Broker == nil {
		if p.Auth == "password" || p.Auth == "key" {
			return Credential{}, sshError(CodeCredentialRequired, "credential is required", 3, ErrCredentialMissing)
		}
		return Credential{}, nil
	}
	c, err := m.Broker.UseFor(name, p.CredentialTTL)
	if err != nil && p.Auth == "" {
		var e *Error
		if errors.As(err, &e) && e.Code == CodeCredentialRequired {
			return Credential{}, nil
		}
	}
	return c, err
}

func (m *RuntimeManager) Start(ctx context.Context, name string) (State, error) {
	p, err := m.Config.Profile(name)
	if err != nil {
		return State{}, err
	}
	unlock, err := m.profileLock(ctx, name)
	if err != nil {
		return State{}, err
	}
	defer unlock()
	if old, ok := m.find(name); ok {
		if live, e := m.ping(ctx, old); e == nil {
			return live, nil
		} else if processAliveRuntime(old.PID) {
			return State{}, sshError(CodeWorkerUnavailable, "worker is alive but not responding", 3, e)
		} else {
			m.cleanup(old)
		}
	}
	cred, err := m.getCredential(ctx, name, p)
	if err != nil {
		return State{}, err
	}
	id, token := randomID(), randomID()
	endpoint := m.endpoint(id)
	if err := m.ensureRuntime(); err != nil {
		return State{}, err
	}
	cmd := exec.Command(m.Binary, "__ssh_worker")
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return State{}, err
	}
	cmd.Stdout = io.Discard
	cmd.Stderr = io.Discard
	if err = cmd.Start(); err != nil {
		return State{}, sshError(CodeWorkerUnavailable, "cannot start SSH worker", 3, err)
	}
	// Always reap the child. Checking only the PID is insufficient on Unix,
	// where a stopped child can remain as a zombie until Wait is called.
	waitDone := make(chan struct{})
	go func() {
		_, _ = cmd.Process.Wait()
		close(waitDone)
	}()
	state := workerDiskState{State: State{ID: id, Profile: name, PID: cmd.Process.Pid, Status: StatusStarting, StartedAt: m.now(), LastUsedAt: m.now()}, Endpoint: endpoint}
	if err = m.writeState(state, token); err != nil {
		_ = cmd.Process.Kill()
		<-waitDone
		return State{}, err
	}
	encErr := make(chan error, 1)
	go func() {
		encErr <- json.NewEncoder(stdin).Encode(workerBootstrap{Profile: p, Name: name, Credential: cred, ID: id, Token: token, Runtime: m.Runtime, Endpoint: endpoint})
		_ = stdin.Close()
	}()
	if err := <-encErr; err != nil {
		_ = cmd.Process.Kill()
		<-waitDone
		m.cleanup(state)
		return State{}, err
	}
	deadline := m.now().Add(m.StartTimeout)
	for m.now().Before(deadline) {
		if live, e := m.ping(ctx, state); e == nil {
			return live, nil
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			_ = cmd.Process.Kill()
			<-waitDone
			m.cleanup(state)
			return State{}, ctx.Err()
		case <-timer.C:
		}
	}
	_ = cmd.Process.Kill()
	<-waitDone
	m.cleanup(state)
	return State{}, sshError(CodeWorkerUnavailable, "SSH worker did not become ready", 3, nil)
}
func (m *RuntimeManager) Connect(ctx context.Context, name string) (State, error) {
	s, err := m.Start(ctx, name)
	if err != nil {
		return State{}, err
	}
	return m.Attach(ctx, s.ID)
}
func (m *RuntimeManager) List(ctx context.Context) ([]State, error) {
	if err := m.ensureRuntime(); err != nil {
		return nil, err
	}
	paths, _ := filepath.Glob(filepath.Join(m.Runtime, "*.json"))
	out := []State{}
	var final error
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			final = sshError(CodeWorkerUnavailable, "cannot read worker metadata", 3, err)
			continue
		}
		var s workerDiskState
		if json.Unmarshal(b, &s) != nil || s.ID == "" || s.Endpoint == "" {
			final = sshError(CodeWorkerUnavailable, "corrupt worker metadata", 3, nil)
			continue
		}
		if live, e := m.ping(ctx, s); e == nil {
			out = append(out, live)
		} else if processAliveRuntime(s.PID) {
			s.Health = "unavailable"
			out = append(out, s.State)
			final = e
		} else if m.ownsState(s) {
			m.cleanup(s)
		}
	}
	for _, name := range m.Config.Names() {
		found := false
		for _, s := range out {
			if s.Profile == name {
				found = true
				break
			}
		}
		if !found {
			out = append(out, State{Profile: name, Status: StatusStopped})
		}
	}
	return out, final
}
func (m *RuntimeManager) Attach(ctx context.Context, id string) (State, error) {
	return m.control(ctx, id, "attach", "")
}
func (m *RuntimeManager) AttachState(ctx context.Context, id string) (State, error) {
	s, err := m.lookup(id)
	if err != nil {
		return State{}, err
	}
	return m.ping(ctx, s)
}
func (m *RuntimeManager) Resize(ctx context.Context, id string, cols, rows uint32) error {
	args, _ := json.Marshal(struct{ Cols, Rows uint32 }{cols, rows})
	_, err := m.call(ctx, id, IPCRequest{Method: "resize", Args: args})
	return err
}

// AttachStream upgrades the authenticated attach request into a raw,
// bidirectional PTY stream after the framed response. The worker keeps the
// remote shell when the local stream closes, so a later attach can reuse it.
func (m *RuntimeManager) AttachStream(ctx context.Context, id string, local io.ReadWriteCloser, cols, rows uint32) error {
	s, err := m.lookup(id)
	if err != nil {
		return err
	}
	token, err := os.ReadFile(m.tokenPath(s.ID))
	if err != nil {
		return sshError(CodeWorkerUnavailable, "worker token is unavailable", 3, err)
	}
	conn, err := dialEndpoint(ctx, s.Endpoint)
	if err != nil {
		return sshError(CodeWorkerUnavailable, "cannot connect to SSH worker", 3, err)
	}
	defer conn.Close()
	defer local.Close()
	req := IPCRequest{Version: 1, ID: randomID(), Token: string(token), Method: "attach"}
	req.Args, _ = json.Marshal(struct{ Cols, Rows uint32 }{cols, rows})
	if err = WriteFrame(conn, req); err != nil {
		return err
	}
	var response IPCResponse
	if err = ReadFrame(conn, &response); err != nil {
		return err
	}
	if response.ID != req.ID {
		return sshError(CodeWorkerUnavailable, "invalid attach response", 3, nil)
	}
	if response.Error != nil {
		return response.Error
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close(); _ = local.Close() })
	defer stop()
	errCh := make(chan error, 2)
	go func() { _, e := io.Copy(local, conn); errCh <- e }()
	go func() { _, e := io.Copy(conn, local); errCh <- e }()
	select {
	case err = <-errCh:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (m *RuntimeManager) Detach(ctx context.Context, id string) (State, error) {
	return m.control(ctx, id, "detach", "")
}
func (m *RuntimeManager) Exec(ctx context.Context, id, command string) (ExecResult, error) {
	return m.execCommand(ctx, id, command)
}

// ExecArgs preserves command-line argument boundaries while producing the
// single command string required by the SSH exec channel.
func (m *RuntimeManager) ExecArgs(ctx context.Context, id string, args []string) (ExecResult, error) {
	if len(args) == 0 {
		return ExecResult{}, sshError(CodeConfigInvalid, "command is required", 2, nil)
	}
	quoted := make([]string, len(args))
	for i, arg := range args {
		quoted[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
	}
	return m.execCommand(ctx, id, strings.Join(quoted, " "))
}

func (m *RuntimeManager) execCommand(ctx context.Context, id, command string) (ExecResult, error) {
	state, err := m.lookup(id)
	if err != nil {
		if found, ok := m.find(id); ok {
			state = found
		} else {
			return ExecResult{}, err
		}
	}
	raw, err := m.callWithToken(ctx, state, IPCRequest{Method: "exec", Command: command, Timeout: time.Until(deadlineOr(ctx, time.Now().Add(120*time.Second))).Nanoseconds()})
	if err != nil {
		return ExecResult{}, err
	}
	var out ExecResult
	if err = json.Unmarshal(raw, &out); err != nil {
		return ExecResult{}, sshError(CodeWorkerUnavailable, "invalid exec response", 3, err)
	}
	return out, nil
}
func (m *RuntimeManager) Stop(ctx context.Context, id string) error {
	return m.end(ctx, id, "stop", false)
}
func (m *RuntimeManager) Kill(ctx context.Context, id string) error {
	return m.end(ctx, id, "kill", true)
}
func (m *RuntimeManager) Restart(ctx context.Context, id string, force bool) (State, error) {
	s, err := m.lookup(id)
	if err != nil {
		return State{}, err
	}
	if !force {
		if _, err := m.control(ctx, id, "drain", ""); err != nil {
			return State{}, err
		}
	} else {
		_ = m.end(ctx, id, "kill", true)
	}
	if !force {
		if err := m.end(ctx, id, "stop", false); err != nil {
			return State{}, err
		}
	}
	return m.Start(ctx, s.Profile)
}
func (m *RuntimeManager) end(ctx context.Context, id, method string, force bool) error {
	s, err := m.lookup(id)
	if err != nil {
		return err
	}
	_, err = m.call(ctx, id, IPCRequest{Method: method})
	if err != nil && force {
		_ = killRuntime(s.PID)
	}
	if err != nil && !force {
		return err
	}
	deadline := m.now().Add(m.DrainTimeout)
	for processAliveRuntime(s.PID) && m.now().Before(deadline) {
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	if processAliveRuntime(s.PID) {
		return sshError(CodeWorkerUnavailable, "worker cleanup was not confirmed", 3, nil)
	}
	m.cleanup(s)
	return nil
}
func (m *RuntimeManager) control(ctx context.Context, id, method, arg string) (State, error) {
	raw, err := m.call(ctx, id, IPCRequest{Method: method, Args: json.RawMessage(arg)})
	if err != nil {
		return State{}, err
	}
	var s State
	if err = json.Unmarshal(raw, &s); err != nil {
		return State{}, sshError(CodeWorkerUnavailable, "invalid worker response", 3, err)
	}
	return s, nil
}
func (m *RuntimeManager) lookup(id string) (workerDiskState, error) {
	if id == "" {
		return workerDiskState{}, sshError(CodeWorkerUnavailable, "invalid session id", 3, nil)
	}
	if strings.ContainsAny(id, "/\\") {
		if state, ok := m.find(id); ok {
			return state, nil
		}
		return workerDiskState{}, sshError(CodeWorkerUnavailable, "worker is unavailable", 3, nil)
	}
	b, err := os.ReadFile(m.statePath(id))
	if err != nil {
		if state, ok := m.find(id); ok {
			return state, nil
		}
		return workerDiskState{}, sshError(CodeWorkerUnavailable, "worker is unavailable", 3, err)
	}
	var s workerDiskState
	if json.Unmarshal(b, &s) != nil {
		return workerDiskState{}, sshError(CodeWorkerUnavailable, "corrupt worker metadata", 3, nil)
	}
	return s, nil
}
func (m *RuntimeManager) find(profile string) (workerDiskState, bool) {
	paths, _ := filepath.Glob(filepath.Join(m.Runtime, "*.json"))
	for _, path := range paths {
		b, _ := os.ReadFile(path)
		var s workerDiskState
		if json.Unmarshal(b, &s) == nil && s.Profile == profile && s.Status != StatusStopped {
			return s, true
		}
	}
	return workerDiskState{}, false
}
func (m *RuntimeManager) ping(ctx context.Context, s workerDiskState) (State, error) {
	raw, err := m.callWithToken(ctx, s, IPCRequest{Method: "ping"})
	if err != nil {
		return State{}, err
	}
	var out State
	if err = json.Unmarshal(raw, &out); err != nil {
		return State{}, err
	}
	return out, nil
}
func (m *RuntimeManager) call(ctx context.Context, id string, req IPCRequest) (json.RawMessage, error) {
	s, err := m.lookup(id)
	if err != nil {
		return nil, err
	}
	return m.callWithToken(ctx, s, req)
}
func (m *RuntimeManager) callWithToken(ctx context.Context, s workerDiskState, req IPCRequest) (json.RawMessage, error) {
	token, err := os.ReadFile(m.tokenPath(s.ID))
	if err != nil {
		return nil, sshError(CodeWorkerUnavailable, "worker token is unavailable", 3, err)
	}
	req.Version = 1
	req.ID = randomID()
	req.Token = string(token)
	conn, err := dialEndpoint(ctx, s.Endpoint)
	if err != nil {
		return nil, sshError(CodeWorkerUnavailable, "cannot connect to SSH worker", 3, err)
	}
	defer conn.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stopClose()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if err = WriteFrame(conn, req); err != nil {
		return nil, err
	}
	var response IPCResponse
	if err = ReadFrame(conn, &response); err != nil {
		return nil, err
	}
	if response.ID != req.ID || response.Version != 1 {
		return nil, sshError(CodeWorkerUnavailable, "invalid worker response", 3, nil)
	}
	if response.Error != nil {
		return nil, response.Error
	}
	return response.Data, nil
}
func (m *RuntimeManager) writeState(s workerDiskState, token string) error {
	digest := sha256.Sum256([]byte(token))
	s.TokenDigest = hex.EncodeToString(digest[:])
	data, _ := json.Marshal(s)
	tmp, err := os.CreateTemp(m.Runtime, ".ssh-state-")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	_ = tmp.Chmod(0600)
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Close()
	} else {
		_ = tmp.Close()
	}
	if err != nil {
		return err
	}
	if err = os.Rename(name, m.statePath(s.ID)); err != nil {
		return err
	}
	return os.WriteFile(m.tokenPath(s.ID), []byte(token), 0600)
}
func (m *RuntimeManager) ownsState(s workerDiskState) bool {
	token, err := os.ReadFile(m.tokenPath(s.ID))
	if err != nil {
		return false
	}
	sum := sha256.Sum256(token)
	return s.TokenDigest == hex.EncodeToString(sum[:])
}
func (m *RuntimeManager) cleanup(s workerDiskState) {
	if !m.ownsState(s) {
		return
	}
	_ = os.Remove(m.statePath(s.ID))
	_ = os.Remove(m.tokenPath(s.ID))
	_ = os.Remove(s.Endpoint)
}
func deadlineOr(ctx context.Context, fallback time.Time) time.Time {
	if d, ok := ctx.Deadline(); ok {
		return d
	}
	return fallback
}
func killRuntime(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	return p.Kill()
}

type workerRuntime struct {
	State      workerDiskState
	Token      string
	Conn       Connection
	Runtime    string
	LastUsed   time.Time
	Active     int
	Attached   bool
	Draining   bool
	Mu         sync.Mutex
	Listener   net.Listener
	Idle       time.Duration
	ShellMu    sync.Mutex
	Shell      Shell
	AttachConn net.Conn
	Forwarders []io.Closer
	Clock      func() time.Time
}

func (w *workerRuntime) now() time.Time {
	if w.Clock != nil {
		return w.Clock()
	}
	return time.Now()
}

func RunWorker(ctx context.Context, r io.Reader) error {
	var boot workerBootstrap
	if err := json.NewDecoder(io.LimitReader(r, MaxIPCFrame)).Decode(&boot); err != nil {
		return sshError(CodeWorkerUnavailable, "invalid worker bootstrap", 3, err)
	}
	conn, err := (NativeConnector{}).Connect(ctx, boot.Profile, boot.Credential)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = os.Remove(boot.Endpoint)
	listener, err := listenEndpoint(boot.Endpoint)
	if err != nil {
		return sshError(CodeWorkerUnavailable, "cannot create worker endpoint", 3, err)
	}
	defer listener.Close()
	_ = os.Chmod(boot.Endpoint, 0600)
	now := time.Now()
	runtime := &workerRuntime{State: workerDiskState{State: State{ID: boot.ID, Profile: boot.Name, PID: os.Getpid(), Status: StatusReady, StartedAt: now, LastUsedAt: now, Forwardings: append([]Forwarding(nil), boot.Profile.Forwardings...)}, Endpoint: boot.Endpoint}, Token: boot.Token, Conn: conn, Runtime: boot.Runtime, LastUsed: now, Listener: listener, Idle: boot.Profile.IdleTimeout, Clock: time.Now}
	digest := sha256.Sum256([]byte(boot.Token))
	runtime.State.TokenDigest = hex.EncodeToString(digest[:])
	if fc, ok := conn.(ForwardingConnection); ok {
		for _, f := range boot.Profile.Forwardings {
			handle, e := startForwardWithRetry(ctx, fc, boot.Profile, f)
			if e != nil {
				_ = conn.Close()
				return e
			}
			runtime.Forwarders = append(runtime.Forwarders, handle)
		}
	}
	runtime.expireAt()
	if err := runtime.save(); err != nil {
		return err
	}
	done := make(chan struct{})
	defer close(done)
	defer func() {
		for _, f := range runtime.Forwarders {
			_ = f.Close()
		}
		_ = os.Remove(filepath.Join(boot.Runtime, boot.ID+".json"))
		_ = os.Remove(filepath.Join(boot.Runtime, boot.ID+".token"))
		_ = os.Remove(boot.Endpoint)
	}()
	go func() { <-ctx.Done(); _ = listener.Close() }()
	go runtime.reaper(ctx, boot.Profile.IdleTimeout, done)
	for {
		client, err := listener.Accept()
		if err != nil {
			break
		}
		go runtime.handle(ctx, client)
	}
	return nil
}
func profileName(p Profile) string            { return p.User + "@" + p.Host }
func (b workerBootstrap) ProfileName() string { return profileName(b.Profile) }
func (w *workerRuntime) save() error {
	data, _ := json.Marshal(w.State)
	tmp, err := os.CreateTemp(w.Runtime, ".ssh-state-")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	_ = tmp.Chmod(0600)
	if _, err = tmp.Write(data); err == nil {
		err = tmp.Close()
	} else {
		_ = tmp.Close()
	}
	return os.Rename(name, filepath.Join(w.Runtime, w.State.ID+".json"))
}
func (w *workerRuntime) handle(ctx context.Context, c net.Conn) {
	defer c.Close()
	var req IPCRequest
	if ReadFrame(c, &req) != nil || req.Version != 1 || req.Token != w.Token {
		return
	}
	if req.Method == "attach" {
		w.handleAttach(ctx, c, req)
		return
	}
	res := IPCResponse{Version: 1, ID: req.ID}
	w.Mu.Lock()
	defer w.Mu.Unlock()
	switch req.Method {
	case "ping":
		res.Data, _ = json.Marshal(w.State.State)
	case "attach":
		res.Error = sshError(CodeSessionAttached, "session attach is handled by the stream path", 3, nil)
	case "detach":
		attached := w.AttachConn
		w.Attached = false
		w.State.Attached = false
		w.State.Status = StatusDetached
		w.LastUsed = w.now()
		w.State.LastUsedAt = w.LastUsed
		w.expireAt()
		_ = w.save()
		if attached != nil {
			_ = attached.Close()
		}
		res.Data, _ = json.Marshal(w.State.State)
	case "resize":
		var size struct{ Cols, Rows uint32 }
		if json.Unmarshal(req.Args, &size) != nil {
			res.Error = sshError(CodeWorkerUnavailable, "invalid resize arguments", 2, nil)
			break
		}
		w.ShellMu.Lock()
		if w.Shell == nil {
			res.Error = sshError(CodeWorkerUnavailable, "interactive shell is unavailable", 3, nil)
		} else if err := w.Shell.Resize(size.Cols, size.Rows); err != nil {
			res.Error = sshError(CodeWorkerUnavailable, "remote PTY resize failed", 3, err)
		}
		w.ShellMu.Unlock()
		if res.Error == nil {
			res.Data, _ = json.Marshal(w.State.State)
		}
	case "exec":
		if w.Draining {
			res.Error = sshError(CodeSessionBusy, "worker is draining", 3, nil)
			break
		}
		w.Active++
		w.State.ActiveExecs = w.Active
		_ = w.save()
		w.Mu.Unlock()
		execCtx := ctx
		cancel := func() {}
		if req.Timeout > 0 {
			execCtx, cancel = context.WithTimeout(ctx, time.Duration(req.Timeout))
		}
		out, err := w.Conn.Exec(execCtx, req.Command)
		w.Mu.Lock()
		w.Active--
		w.State.ActiveExecs = w.Active
		w.LastUsed = time.Now()
		w.State.LastUsedAt = w.LastUsed
		w.expireAt()
		_ = w.save()
		if err != nil {
			if errors.Is(execCtx.Err(), context.DeadlineExceeded) {
				res.Error = sshError(CodeTimeout, "SSH command timed out", 124, execCtx.Err())
			} else if errors.Is(execCtx.Err(), context.Canceled) {
				res.Error = sshError(CodeCancelled, "SSH command was cancelled", 130, execCtx.Err())
			} else if e, ok := err.(*Error); ok {
				res.Error = e
			} else {
				res.Error = sshError(CodeExecUnknown, "SSH command outcome is unknown", 3, err)
			}
		} else {
			res.Data, _ = json.Marshal(out)
		}
		cancel()
	case "drain":
		w.Draining = true
		w.State.Status = StatusDraining
		_ = w.save()
		w.Mu.Unlock()
		err := w.waitIdle(ctx)
		w.Mu.Lock()
		if err != nil {
			res.Error = errorValue(err)
		} else {
			res.Data, _ = json.Marshal(w.State.State)
		}
	case "stop":
		w.Draining = true
		w.State.Status = StatusDraining
		_ = w.save()
		w.Mu.Unlock()
		err := w.waitIdle(ctx)
		w.Mu.Lock()
		if err != nil {
			res.Error = errorValue(err)
			break
		}
		res.Data = []byte(`{}`)
		go func() {
			w.ShellMu.Lock()
			if w.Shell != nil {
				_ = w.Shell.Close()
			}
			w.ShellMu.Unlock()
			for _, f := range w.Forwarders {
				_ = f.Close()
			}
			_ = w.Conn.Close()
			_ = w.Listener.Close()
		}()
	case "kill":
		w.Draining = true
		w.State.Status = StatusDraining
		_ = w.save()
		res.Data = []byte(`{}`)
		go func() {
			w.ShellMu.Lock()
			if w.Shell != nil {
				_ = w.Shell.Close()
			}
			w.ShellMu.Unlock()
			for _, f := range w.Forwarders {
				_ = f.Close()
			}
			_ = w.Conn.Close()
			_ = w.Listener.Close()
		}()
	default:
		res.Error = sshError(CodeWorkerUnavailable, "unknown worker method", 3, nil)
	}
	_ = WriteFrame(c, res)
}

func (w *workerRuntime) waitIdle(ctx context.Context) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		w.Mu.Lock()
		active := w.Active
		w.Mu.Unlock()
		if active == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			return sshError(CodeSessionBusy, "active work did not finish before stop", 3, ctx.Err())
		case <-ticker.C:
		}
	}
}

func (w *workerRuntime) handleAttach(ctx context.Context, c net.Conn, req IPCRequest) {
	var shell Shell
	var size struct{ Cols, Rows uint32 }
	if len(req.Args) > 0 && json.Unmarshal(req.Args, &size) != nil {
		_ = WriteFrame(c, IPCResponse{Version: 1, ID: req.ID, Error: sshError(CodeWorkerUnavailable, "invalid attach arguments", 2, nil)})
		return
	}
	if size.Cols == 0 {
		size.Cols = 80
	}
	if size.Rows == 0 {
		size.Rows = 24
	}
	w.Mu.Lock()
	if w.State.Status == StatusLost {
		w.Mu.Unlock()
		_ = WriteFrame(c, IPCResponse{Version: 1, ID: req.ID, Error: sshError(CodeSessionLost, "session is lost", 3, nil)})
		return
	}
	if w.Draining || w.State.Status == StatusDraining {
		w.Mu.Unlock()
		_ = WriteFrame(c, IPCResponse{Version: 1, ID: req.ID, Error: sshError(CodeSessionBusy, "worker is draining", 3, nil)})
		return
	}
	if w.Attached {
		res := IPCResponse{Version: 1, ID: req.ID, Error: sshError(CodeSessionAttached, "session is already attached", 3, nil)}
		_ = WriteFrame(c, res)
		w.Mu.Unlock()
		return
	}
	w.ShellMu.Lock()
	if w.Shell == nil {
		if ic, ok := w.Conn.(InteractiveConnection); ok {
			var err error
			w.Shell, err = ic.OpenShell(ctx, size.Cols, size.Rows)
			if err != nil {
				w.ShellMu.Unlock()
				w.Mu.Unlock()
				_ = WriteFrame(c, IPCResponse{Version: 1, ID: req.ID, Error: errorValue(classify(err))})
				return
			}
		} else {
			w.ShellMu.Unlock()
			w.Mu.Unlock()
			_ = WriteFrame(c, IPCResponse{Version: 1, ID: req.ID, Error: sshError(CodeWorkerUnavailable, "interactive shell is unavailable", 3, nil)})
			return
		}
	}
	shell = w.Shell
	w.ShellMu.Unlock()
	w.Attached = true
	w.AttachConn = c
	w.State.Attached = true
	w.State.Status = StatusAttached
	w.State.ExpiresAt = nil
	_ = w.save()
	w.Mu.Unlock()
	// The response is the only framed control message. The remainder of this
	// connection is an unframed bidirectional PTY byte stream.
	_ = WriteFrame(c, IPCResponse{Version: 1, ID: req.ID, Data: json.RawMessage(`{"attached":true}`)})
	localDone := make(chan error, 1)
	remoteDone := make(chan error, 1)
	go func() { _, e := io.Copy(shell, c); localDone <- e }()
	go func() { _, e := io.Copy(c, shell); remoteDone <- e }()
	if stderr := shell.Stderr(); stderr != nil {
		go func() { _, e := io.Copy(c, stderr); remoteDone <- e }()
	}
	waitDone := make(chan error, 1)
	go func() { waitDone <- shell.Wait() }()
	remoteLost := false
	select {
	case <-localDone:
		// Local EOF is a detach. Keep the remote PTY and allow a later attach.
	case <-ctx.Done():
		// Cancellation is local detach as well. The worker owns the remote shell.
	case <-remoteDone:
		remoteLost = true
	case waitErr := <-waitDone:
		remoteLost = true
		if waitErr == nil {
			w.Mu.Lock()
			w.State.LastError = string(CodeSessionLost)
			w.Mu.Unlock()
		}
	}
	w.Mu.Lock()
	w.Attached = false
	w.AttachConn = nil
	w.State.Attached = false
	if remoteLost {
		w.State.Status = StatusLost
		w.ShellMu.Lock()
		if w.Shell == shell {
			w.Shell = nil
		}
		w.ShellMu.Unlock()
		_ = shell.Close()
	} else {
		w.State.Status = StatusDetached
	}
	w.LastUsed = w.now()
	w.State.LastUsedAt = w.LastUsed
	w.expireAt()
	_ = w.save()
	w.Mu.Unlock()
}

func errorValue(err error) *Error {
	var out *Error
	if errors.As(err, &out) {
		return out
	}
	return sshError(CodeWorkerUnavailable, err.Error(), 3, err)
}
func (w *workerRuntime) expireAt() {
	if w.State.Attached || w.Active > 0 || len(w.State.Forwardings) > 0 || w.State.Status == StatusDraining {
		w.State.ExpiresAt = nil
		return
	}
	if d := w.idle(); d > 0 {
		t := w.LastUsed.Add(d)
		w.State.ExpiresAt = &t
	}
}
func (w *workerRuntime) idle() time.Duration { return w.Idle }
func startForwardWithRetry(ctx context.Context, fc ForwardingConnection, profile Profile, f Forwarding) (io.Closer, error) {
	limit := 0
	if profile.AutoReconnect {
		limit = profile.ReconnectLimit
	}
	if limit < 0 {
		limit = 0
	}
	var err error
	for attempt := 0; attempt <= limit; attempt++ {
		var handle io.Closer
		handle, err = fc.StartForward(ctx, f)
		if err == nil {
			if signal, ok := handle.(interface{ Done() <-chan struct{} }); ok && profile.AutoReconnect && limit > 0 {
				failed := signal.Done()
				wrapper := &reconnectingForward{current: handle, failed: failed, connector: fc, profile: profile, forwarding: f, ctx: ctx}
				go func() {
					select {
					case <-failed:
						wrapper.reconnect()
					case <-ctx.Done():
					}
				}()
				return wrapper, nil
			}
			return handle, nil
		}
		if attempt < limit {
			backoff := profile.ReconnectBackoff
			if backoff <= 0 {
				backoff = 2 * time.Second
			}
			timer := time.NewTimer(backoff)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return nil, sshError(CodeConnectFailed, "forwarding exhausted reconnect attempts", 3, err)
}

type reconnectingForward struct {
	mu         sync.Mutex
	current    io.Closer
	failed     <-chan struct{}
	connector  ForwardingConnection
	profile    Profile
	forwarding Forwarding
	ctx        context.Context
	closed     bool
}

func (f *reconnectingForward) Close() error {
	f.mu.Lock()
	if f.closed {
		f.mu.Unlock()
		return nil
	}
	f.closed = true
	current := f.current
	f.mu.Unlock()
	return current.Close()
}

func (f *reconnectingForward) Done() <-chan struct{} { return f.failed }

func (f *reconnectingForward) reconnect() {
	limit := f.profile.ReconnectLimit
	backoff := f.profile.ReconnectBackoff
	if backoff <= 0 {
		backoff = 2 * time.Second
	}
	for attempt := 0; attempt < limit; attempt++ {
		timer := time.NewTimer(backoff)
		select {
		case <-f.ctx.Done():
			timer.Stop()
			return
		case <-timer.C:
		}
		f.mu.Lock()
		if f.closed {
			f.mu.Unlock()
			return
		}
		current := f.current
		f.mu.Unlock()
		_ = current.Close()
		next, err := f.connector.StartForward(f.ctx, f.forwarding)
		if err == nil {
			f.mu.Lock()
			f.current = next
			if updated, ok := next.(interface{ Done() <-chan struct{} }); ok {
				f.failed = updated.Done()
				failed := f.failed
				f.mu.Unlock()
				go func() {
					select {
					case <-failed:
						f.reconnect()
					case <-f.ctx.Done():
					}
				}()
				return
			}
			f.mu.Unlock()
			return
		}
	}
}
func (w *workerRuntime) reaper(ctx context.Context, idle time.Duration, done <-chan struct{}) {
	if idle == 0 {
		return
	}
	if idle < 0 {
		idle = DefaultIdle
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-done:
			return
		case <-ticker.C:
			w.Mu.Lock()
			expired := !w.Attached && w.Active == 0 && len(w.State.Forwardings) == 0 && w.State.ExpiresAt != nil && !w.now().Before(*w.State.ExpiresAt)
			w.Mu.Unlock()
			if expired {
				w.Mu.Lock()
				w.State.Status = StatusDraining
				w.State.ExpiresAt = nil
				_ = w.save()
				w.Mu.Unlock()
				for _, f := range w.Forwarders {
					_ = f.Close()
				}
				_ = w.Conn.Close()
				_ = w.Listener.Close()
				return
			}
		}
	}
}
