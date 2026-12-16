package sshclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"tavi/internal/logging"
)

type RuntimeManager struct {
	Config       *Config
	Broker       *CredentialBroker
	Runtime      string
	Binary       string
	StartTimeout time.Duration
	DrainTimeout time.Duration
	IPCTimeout   time.Duration
	Clock        func() time.Time
}
type workerDiskState struct {
	State
	Endpoint    string `json:"endpoint"`
	TokenDigest string `json:"tokenDigest"`
}
type workerBootstrap struct {
	Profile     Profile    `json:"profile"`
	Name        string     `json:"name"`
	SessionName string     `json:"sessionName,omitempty"`
	Credential  Credential `json:"credential,omitempty"`
	ID          string     `json:"id"`
	Token       string     `json:"token"`
	Runtime     string     `json:"runtime"`
	Endpoint    string     `json:"endpoint"`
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
	return &RuntimeManager{Config: cfg, Broker: broker, Runtime: runtime, Binary: binary, StartTimeout: 30 * time.Second, DrainTimeout: 30 * time.Second, IPCTimeout: 10 * time.Second, Clock: time.Now}
}
func (m *RuntimeManager) now() time.Time {
	if m.Clock != nil {
		return m.Clock()
	}
	return time.Now()
}
func (m *RuntimeManager) SetClock(clock func() time.Time) { m.Clock = clock }
func (m *RuntimeManager) ipcTimeout() time.Duration {
	if m.IPCTimeout > 0 {
		return m.IPCTimeout
	}
	return 10 * time.Second
}
func (m *RuntimeManager) callContext(ctx context.Context, timeout time.Duration) (context.Context, context.CancelFunc) {
	if timeout <= 0 {
		timeout = m.ipcTimeout()
	}
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= timeout {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, timeout)
}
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
	return m.StartWithOptions(ctx, name, StartOptions{})
}

func (m *RuntimeManager) StartWithOptions(ctx context.Context, profileRef string, opts StartOptions) (State, error) {
	name, p, err := m.Config.ResolveProfile(profileRef)
	if err != nil {
		return State{}, err
	}
	if err := validateSessionName(opts.Name); err != nil {
		return State{}, err
	}
	if opts.NoForward {
		p.Forwardings = nil
	}
	logger := logging.FromContext(ctx)
	if logger != nil {
		logger = logger.WithComponent("ssh-runtime")
		logger.Event(ctx, "info", "session.starting", "SSH session is starting", "started", map[string]any{"profile": name, "session_name": opts.Name})
	}
	if opts.Reuse {
		unlock, err := m.profileLock(ctx, name)
		if err != nil {
			return State{}, err
		}
		defer unlock()
	}
	if opts.Name != "" {
		unlockName, err := m.profileLock(ctx, "session-name:"+opts.Name)
		if err != nil {
			return State{}, err
		}
		defer unlockName()
		for _, old := range m.scanDiskStates() {
			if old.Name != opts.Name || old.Status == StatusStopped {
				continue
			}
			if _, e := m.ping(ctx, old); e == nil || processAliveRuntime(old.PID) {
				return State{}, sshError(CodeSessionConflict, fmt.Sprintf("session name %q is already in use", opts.Name), 2, nil)
			}
			m.cleanup(old)
		}
	}
	if opts.Reuse {
		var unavailableErr error
		for _, old := range m.findAllByProfile(name) {
			if live, e := m.ping(ctx, old); e == nil {
				if logger != nil {
					logger.Event(ctx, "info", "session.ready", "SSH session is already ready", "success", map[string]any{"profile": name, "session_id": live.ID, "reused": true})
				}
				return live, nil
			} else if processAliveRuntime(old.PID) {
				unavailableErr = sshError(CodeWorkerUnavailable, "worker is alive but not responding", 3, e)
			} else {
				m.cleanup(old)
			}
		}
		if unavailableErr != nil {
			return State{}, unavailableErr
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
	if requestID := logging.RequestID(ctx); requestID != "" {
		cmd.Env = append(os.Environ(), "TAVI_REQUEST_ID="+requestID)
	}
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
	state := workerDiskState{State: State{ID: id, Name: opts.Name, Profile: name, PID: cmd.Process.Pid, Status: StatusStarting, StartedAt: m.now(), LastUsedAt: m.now()}, Endpoint: endpoint}
	if err = m.writeState(state, token); err != nil {
		_ = cmd.Process.Kill()
		<-waitDone
		return State{}, err
	}
	startCtx, cancelStart := m.callContext(ctx, m.StartTimeout)
	defer cancelStart()
	encErr := make(chan error, 1)
	go func() {
		encErr <- json.NewEncoder(stdin).Encode(workerBootstrap{Profile: p, Name: name, SessionName: opts.Name, Credential: cred, ID: id, Token: token, Runtime: m.Runtime, Endpoint: endpoint})
		_ = stdin.Close()
	}()
	select {
	case err := <-encErr:
		if err != nil {
			_ = cmd.Process.Kill()
			<-waitDone
			m.cleanup(state)
			return State{}, err
		}
	case <-startCtx.Done():
		_ = stdin.Close()
		_ = cmd.Process.Kill()
		<-waitDone
		m.cleanup(state)
		return State{}, startCtx.Err()
	}
	deadline := m.now().Add(m.StartTimeout)
	for m.now().Before(deadline) {
		if live, e := m.ping(startCtx, state); e == nil {
			if logger != nil {
				logger.Event(ctx, "info", "session.ready", "SSH session is ready", "success", map[string]any{"profile": name, "session_id": live.ID, "duration_ms": time.Since(state.StartedAt).Milliseconds()})
			}
			return live, nil
		}
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-startCtx.Done():
			timer.Stop()
			_ = cmd.Process.Kill()
			<-waitDone
			m.cleanup(state)
			return State{}, startCtx.Err()
		case <-timer.C:
		}
	}
	_ = cmd.Process.Kill()
	<-waitDone
	m.cleanup(state)
	return State{}, sshError(CodeWorkerUnavailable, "SSH worker did not become ready", 3, nil)
}
func (m *RuntimeManager) Connect(ctx context.Context, name string) (State, error) {
	return m.ConnectWithOptions(ctx, name, StartOptions{})
}

func (m *RuntimeManager) ConnectWithOptions(ctx context.Context, name string, opts StartOptions) (State, error) {
	s, err := m.StartWithOptions(ctx, name, opts)
	if err != nil {
		return State{}, err
	}
	return m.Attach(ctx, s.ID)
}

// ConnectStream is the public stream-oriented lifecycle entry point. Connect
// remains the metadata attach operation for callers that only need a session
// reservation, while this method performs the authenticated bidirectional PTY
// upgrade in one operation.
func (m *RuntimeManager) ConnectStream(ctx context.Context, name string, local io.ReadWriteCloser, cols, rows uint32) (State, error) {
	return m.ConnectStreamWithOptions(ctx, name, StartOptions{}, local, cols, rows)
}

func (m *RuntimeManager) ConnectStreamWithOptions(ctx context.Context, name string, opts StartOptions, local io.ReadWriteCloser, cols, rows uint32) (State, error) {
	s, err := m.StartWithOptions(ctx, name, opts)
	if err != nil {
		return State{}, err
	}
	if err = m.AttachStream(ctx, s.ID, local, cols, rows); err != nil {
		return State{}, err
	}
	finalState, err := m.AttachState(ctx, s.ID)
	if err != nil {
		// A clean remote shell exit stops and cleans up the worker automatically.
		s.Attached = false
		s.Status = StatusStopped
		return s, nil
	}
	return finalState, nil
}

// ConnectWithStream is the explicit stream variant of Connect.
func (m *RuntimeManager) ConnectWithStream(ctx context.Context, name string, local io.ReadWriteCloser, cols, rows uint32) (State, error) {
	return m.ConnectStream(ctx, name, local, cols, rows)
}

// AttachStreamState performs the public attach lifecycle and returns the
// resulting state after the PTY stream closes.
func (m *RuntimeManager) AttachStreamState(ctx context.Context, id string, local io.ReadWriteCloser, cols, rows uint32) (State, error) {
	if err := m.AttachStream(ctx, id, local, cols, rows); err != nil {
		return State{}, err
	}
	return m.AttachState(ctx, id)
}

// AttachWithStream is the explicit stream variant of Attach.
func (m *RuntimeManager) AttachWithStream(ctx context.Context, id string, local io.ReadWriteCloser, cols, rows uint32) (State, error) {
	return m.AttachStreamState(ctx, id, local, cols, rows)
}
func (m *RuntimeManager) ActiveSessions(ctx context.Context, profileFilter string) ([]State, error) {
	if err := m.ensureRuntime(); err != nil {
		return nil, err
	}
	canonicalFilter := ""
	if strings.TrimSpace(profileFilter) != "" {
		if m.Config != nil {
			resolved, err := m.Config.ResolveName(profileFilter)
			if err != nil {
				return nil, err
			}
			canonicalFilter = resolved
		} else {
			canonicalFilter = NormalizeName(profileFilter)
		}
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
			if canonicalFilter == "" || live.Profile == canonicalFilter {
				out = append(out, live)
			}
		} else if processAliveRuntime(s.PID) {
			s.Health = "unavailable"
			if canonicalFilter == "" || s.Profile == canonicalFilter {
				out = append(out, s.State)
			}
			final = e
		} else if m.ownsState(s) {
			m.cleanup(s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].StartedAt.Equal(out[j].StartedAt) {
			return out[i].StartedAt.Before(out[j].StartedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out, final
}

func (m *RuntimeManager) List(ctx context.Context) ([]State, error) {
	out, final := m.ActiveSessions(ctx, "")
	if out == nil {
		return nil, final
	}
	if m.Config != nil {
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
	logger := logging.FromContext(ctx)
	if logger != nil {
		logger = logger.WithComponent("ssh-runtime")
		logger.Event(ctx, "info", "session.attached", "SSH interactive attach is starting", "started", map[string]any{"session_id": id})
	}
	s, err := m.lookup(id)
	if err != nil {
		return err
	}
	token, err := os.ReadFile(m.tokenPath(s.ID))
	if err != nil {
		return sshError(CodeWorkerUnavailable, "worker token is unavailable", 3, err)
	}
	callCtx, cancelCall := m.callContext(ctx, m.ipcTimeout())
	defer cancelCall()
	conn, err := dialEndpoint(callCtx, s.Endpoint)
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
	if logger != nil {
		logger.Event(ctx, "info", "session.attached", "SSH interactive session attached", "success", map[string]any{"session_id": id})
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
	command, err := quoteExecArgs(args)
	if err != nil {
		return ExecResult{}, err
	}
	return m.execCommand(ctx, id, command)
}

func (m *RuntimeManager) ExecProfileArgs(ctx context.Context, profileRef string, args []string) (ExecResult, error) {
	command, err := quoteExecArgs(args)
	if err != nil {
		return ExecResult{}, err
	}
	canonical := NormalizeName(profileRef)
	if m.Config != nil {
		resolved, err := m.Config.ResolveName(profileRef)
		if err != nil {
			return ExecResult{}, err
		}
		canonical = resolved
	}
	state, err := m.pickProfileSession(ctx, canonical)
	if err != nil {
		return ExecResult{}, err
	}
	return m.execOnState(ctx, state, command)
}

func (m *RuntimeManager) ExecSessionArgs(ctx context.Context, sessionRef string, args []string) (ExecResult, error) {
	command, err := quoteExecArgs(args)
	if err != nil {
		return ExecResult{}, err
	}
	state, err := m.lookupSession(sessionRef)
	if err != nil {
		return ExecResult{}, err
	}
	return m.execOnState(ctx, state, command)
}

func quoteExecArgs(args []string) (string, error) {
	if len(args) == 0 {
		return "", sshError(CodeConfigInvalid, "command is required", 2, nil)
	}
	quoted := make([]string, len(args))
	for i, arg := range args {
		if strings.ContainsAny(arg, "\x00\r\n") {
			return "", sshError(CodeConfigInvalid, "command arguments cannot contain NUL, CR, or LF", 2, nil)
		}
		quoted[i] = "'" + strings.ReplaceAll(arg, "'", "'\\''") + "'"
	}
	return strings.Join(quoted, " "), nil
}

func (m *RuntimeManager) execCommand(ctx context.Context, id, command string) (ExecResult, error) {
	state, err := m.lookupSession(id)
	if err != nil {
		var typed *Error
		if errors.As(err, &typed) && typed.Code == CodeSessionAmbiguous {
			return ExecResult{}, err
		}
		canonical := NormalizeName(id)
		if m.Config != nil {
			if resolved, rerr := m.Config.ResolveName(id); rerr == nil {
				canonical = resolved
			}
		}
		picked, perr := m.pickProfileSession(ctx, canonical)
		if perr != nil {
			return ExecResult{}, err
		}
		state = picked
	}
	return m.execOnState(ctx, state, command)
}

func (m *RuntimeManager) execOnState(ctx context.Context, state workerDiskState, command string) (ExecResult, error) {
	logger := logging.FromContext(ctx)
	if logger != nil {
		logger = logger.WithComponent("ssh-runtime")
		logger.Event(ctx, "info", "exec.started", "SSH command started", "started", map[string]any{"session_id": state.ID})
	}
	started := time.Now()
	raw, err := m.callWithToken(ctx, state, IPCRequest{Method: "exec", Command: command, Timeout: time.Until(deadlineOr(ctx, time.Now().Add(120*time.Second))).Nanoseconds()})
	if err != nil {
		if logger != nil {
			logger.Event(ctx, "error", "exec.failed", "SSH command failed", "failed", map[string]any{"session_id": state.ID, "duration_ms": time.Since(started).Milliseconds(), "error": logging.ErrorDetails(err)})
		}
		return ExecResult{}, err
	}
	var out ExecResult
	if err = json.Unmarshal(raw, &out); err != nil {
		if logger != nil {
			logger.Event(ctx, "error", "exec.failed", "SSH command returned an invalid response", "failed", map[string]any{"session_id": state.ID, "duration_ms": time.Since(started).Milliseconds(), "error": logging.ErrorDetails(err)})
		}
		return ExecResult{}, sshError(CodeWorkerUnavailable, "invalid exec response", 3, err)
	}
	if logger != nil {
		logger.Event(ctx, "info", "exec.finished", "SSH command finished", "success", map[string]any{"session_id": state.ID, "duration_ms": time.Since(started).Milliseconds(), "exit_code": out.ExitCode})
	}
	return out, nil
}
func (m *RuntimeManager) Stop(ctx context.Context, id string) error {
	return m.end(ctx, id, "stop", false)
}
func (m *RuntimeManager) Kill(ctx context.Context, id string) error {
	return m.end(ctx, id, "kill", true)
}
func (m *RuntimeManager) StopByProfile(ctx context.Context, profileRef string) ([]State, error) {
	return m.endByProfile(ctx, profileRef, "stop", false)
}
func (m *RuntimeManager) KillByProfile(ctx context.Context, profileRef string) ([]State, error) {
	return m.endByProfile(ctx, profileRef, "kill", true)
}
func (m *RuntimeManager) endByProfile(ctx context.Context, profileRef, method string, force bool) ([]State, error) {
	canonical := NormalizeName(profileRef)
	if m.Config != nil {
		resolved, err := m.Config.ResolveName(profileRef)
		if err != nil {
			return nil, err
		}
		canonical = resolved
	}
	matches := m.findAllByProfile(canonical)
	stopped := make([]State, 0, len(matches))
	var firstErr error
	for _, s := range matches {
		if s.PID > 0 && !processAliveRuntime(s.PID) && m.ownsState(s) {
			m.cleanup(s)
			continue
		}
		if err := m.endState(ctx, s, method, force); err != nil {
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		st := s.State
		st.Status = StatusStopped
		st.Attached = false
		stopped = append(stopped, st)
	}
	return stopped, firstErr
}
func (m *RuntimeManager) Restart(ctx context.Context, id string, force bool) (State, error) {
	s, err := m.lookupSession(id)
	if err != nil {
		return State{}, err
	}
	if !force {
		if _, err := m.control(ctx, s.ID, "drain", ""); err != nil {
			return State{}, err
		}
		if err := m.endState(ctx, s, "stop", false); err != nil {
			return State{}, err
		}
	} else {
		_ = m.endState(ctx, s, "kill", true)
	}
	return m.StartWithOptions(ctx, s.Profile, StartOptions{Name: s.Name})
}
func (m *RuntimeManager) end(ctx context.Context, id, method string, force bool) error {
	s, err := m.lookupSession(id)
	if err != nil {
		return err
	}
	return m.endState(ctx, s, method, force)
}
func (m *RuntimeManager) endState(ctx context.Context, s workerDiskState, method string, force bool) error {
	logger := logging.FromContext(ctx)
	if logger != nil {
		logger = logger.WithComponent("ssh-runtime")
		logger.Event(ctx, "info", "session."+method, "SSH session shutdown is starting", "started", map[string]any{"session_id": s.ID})
	}
	endCtx, cancelEnd := m.callContext(ctx, m.DrainTimeout)
	defer cancelEnd()
	_, err := m.callWithTokenTimeout(endCtx, s, IPCRequest{Method: method}, m.DrainTimeout)
	if err != nil && force && s.PID > 0 {
		_ = killRuntime(s.PID)
	}
	if err != nil && !force {
		return err
	}
	deadline := m.now().Add(m.DrainTimeout)
	for s.PID > 0 && processAliveRuntime(s.PID) && m.now().Before(deadline) {
		timer := time.NewTimer(25 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	if s.PID > 0 && processAliveRuntime(s.PID) {
		return sshError(CodeWorkerUnavailable, "worker cleanup was not confirmed", 3, nil)
	}
	m.cleanup(s)
	if logger != nil {
		logger.Event(ctx, "info", "session."+method, "SSH session shutdown finished", "success", map[string]any{"session_id": s.ID})
	}
	return nil
}
func (m *RuntimeManager) control(ctx context.Context, id, method, arg string) (State, error) {
	logger := logging.FromContext(ctx)
	if method == "ping" {
		logger = nil
	} else if logger != nil {
		logger = logger.WithComponent("ssh-runtime")
		logger.Event(ctx, "info", "session."+method, "SSH session operation started", "started", map[string]any{"session_id": id})
	}
	raw, err := m.call(ctx, id, IPCRequest{Method: method, Args: json.RawMessage(arg)})
	if err != nil {
		if logger != nil {
			logger.Event(ctx, "error", "session."+method, "SSH session operation failed", "failed", map[string]any{"session_id": id, "error": logging.ErrorDetails(err)})
		}
		return State{}, err
	}
	var s State
	if err = json.Unmarshal(raw, &s); err != nil {
		return State{}, sshError(CodeWorkerUnavailable, "invalid worker response", 3, err)
	}
	if logger != nil {
		logger.Event(ctx, "info", "session."+method, "SSH session operation finished", "success", map[string]any{"session_id": id})
	}
	return s, nil
}
func (m *RuntimeManager) scanDiskStates() []workerDiskState {
	paths, _ := filepath.Glob(filepath.Join(m.Runtime, "*.json"))
	out := make([]workerDiskState, 0, len(paths))
	for _, path := range paths {
		b, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var s workerDiskState
		if json.Unmarshal(b, &s) == nil && s.ID != "" && s.Endpoint != "" {
			out = append(out, s)
		}
	}
	return out
}

func (m *RuntimeManager) ResolveSession(ref string) (State, error) {
	s, err := m.lookupSession(ref)
	if err != nil {
		return State{}, err
	}
	return s.State, nil
}

func (m *RuntimeManager) lookup(id string) (workerDiskState, error) {
	return m.lookupSession(id)
}

func (m *RuntimeManager) lookupSession(ref string) (workerDiskState, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return workerDiskState{}, sshError(CodeWorkerUnavailable, "invalid session id", 3, nil)
	}
	if !strings.ContainsAny(ref, "/\\") {
		if b, err := os.ReadFile(m.statePath(ref)); err == nil {
			var s workerDiskState
			if json.Unmarshal(b, &s) != nil || s.ID == "" {
				return workerDiskState{}, sshError(CodeWorkerUnavailable, "corrupt worker metadata", 3, nil)
			}
			return s, nil
		}
	}
	states := m.scanDiskStates()
	var byName []workerDiskState
	var byPrefix []workerDiskState
	for _, s := range states {
		if s.Status == StatusStopped {
			continue
		}
		if s.ID == ref {
			return s, nil
		}
		if s.Name != "" && s.Name == ref {
			byName = append(byName, s)
		}
		if strings.HasPrefix(s.ID, ref) {
			byPrefix = append(byPrefix, s)
		}
	}
	if len(byName) == 1 {
		return byName[0], nil
	}
	if len(byName) > 1 {
		return workerDiskState{}, ambiguousSessionError(ref, diskStatesToStates(byName))
	}
	if len(byPrefix) == 1 {
		return byPrefix[0], nil
	}
	if len(byPrefix) > 1 {
		return workerDiskState{}, ambiguousSessionError(ref, diskStatesToStates(byPrefix))
	}
	return workerDiskState{}, sshError(CodeWorkerUnavailable, "worker is unavailable", 3, nil)
}

func diskStatesToStates(in []workerDiskState) []State {
	out := make([]State, 0, len(in))
	for _, s := range in {
		out = append(out, s.State)
	}
	return out
}

func (m *RuntimeManager) findAllByProfile(profile string) []workerDiskState {
	var out []workerDiskState
	for _, s := range m.scanDiskStates() {
		if s.Profile == profile && s.Status != StatusStopped {
			out = append(out, s)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].LastUsedAt.Equal(out[j].LastUsedAt) {
			return out[i].LastUsedAt.After(out[j].LastUsedAt)
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func (m *RuntimeManager) pickProfileSession(ctx context.Context, profile string) (workerDiskState, error) {
	matches := m.findAllByProfile(profile)
	if len(matches) == 0 {
		return workerDiskState{}, sshError(CodeWorkerUnavailable, "worker is unavailable", 3, nil)
	}
	var fallback *workerDiskState
	for i := range matches {
		candidate := matches[i]
		if candidate.Status == StatusLost || candidate.Status == StatusDraining {
			if fallback == nil {
				c := candidate
				fallback = &c
			}
			continue
		}
		if candidate.PID > 0 {
			if _, err := m.ping(ctx, candidate); err == nil {
				return candidate, nil
			} else if !processAliveRuntime(candidate.PID) && m.ownsState(candidate) {
				m.cleanup(candidate)
				continue
			}
		}
		if fallback == nil {
			c := candidate
			fallback = &c
		}
	}
	if fallback != nil {
		return *fallback, nil
	}
	return workerDiskState{}, sshError(CodeWorkerUnavailable, "worker is unavailable", 3, nil)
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
func (m *RuntimeManager) callWithTimeout(ctx context.Context, id string, req IPCRequest, timeout time.Duration) (json.RawMessage, error) {
	s, err := m.lookup(id)
	if err != nil {
		return nil, err
	}
	return m.callWithTokenTimeout(ctx, s, req, timeout)
}
func (m *RuntimeManager) callWithToken(ctx context.Context, s workerDiskState, req IPCRequest) (json.RawMessage, error) {
	return m.callWithTokenTimeout(ctx, s, req, m.ipcTimeout())
}
func (m *RuntimeManager) callWithTokenTimeout(ctx context.Context, s workerDiskState, req IPCRequest, timeout time.Duration) (json.RawMessage, error) {
	callCtx, cancel := m.callContext(ctx, timeout)
	defer cancel()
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
	stopClose := context.AfterFunc(callCtx, func() { _ = conn.Close() })
	defer stopClose()
	if deadline, ok := callCtx.Deadline(); ok {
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
	State       workerDiskState
	Token       string
	Conn        Connection
	Runtime     string
	LastUsed    time.Time
	Active      int
	Attached    bool
	Draining    bool
	Mu          sync.Mutex
	Listener    net.Listener
	Idle        time.Duration
	ShellMu     sync.Mutex
	Shell       Shell
	AttachConn  net.Conn
	AttachGen   uint64
	ShellWait   bool
	ShellPump   bool
	OutputMu    sync.Mutex
	StreamMu    sync.Mutex
	Output      []byte
	OutputLimit int
	Forwarders  []io.Closer
	Clock       func() time.Time
	persistMu   sync.Mutex
	stopping    atomic.Bool
}

func (w *workerRuntime) now() time.Time {
	if w.Clock != nil {
		return w.Clock()
	}
	return time.Now()
}

func RunWorker(ctx context.Context, r io.Reader) error {
	logger := logging.FromContext(ctx)
	if logger != nil {
		logger = logger.WithComponent("ssh-worker")
		logger.Event(ctx, "info", "worker.started", "SSH worker started", "started", nil)
	}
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
	runtime := &workerRuntime{State: workerDiskState{State: State{ID: boot.ID, Name: boot.SessionName, Profile: boot.Name, PID: os.Getpid(), Status: StatusReady, StartedAt: now, LastUsedAt: now, Forwardings: append([]Forwarding(nil), boot.Profile.Forwardings...)}, Endpoint: boot.Endpoint}, Token: boot.Token, Conn: conn, Runtime: boot.Runtime, LastUsed: now, Listener: listener, Idle: boot.Profile.IdleTimeout, Clock: time.Now}
	digest := sha256.Sum256([]byte(boot.Token))
	runtime.State.TokenDigest = hex.EncodeToString(digest[:])
	if fc, ok := conn.(ForwardingConnection); ok {
		for _, f := range boot.Profile.Forwardings {
			handle, e := startForwardWithRetryWithCallback(ctx, fc, boot.Profile, f, func() { runtime.markForwardLost(f) })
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
	if logger != nil {
		logger.Event(ctx, "info", "worker.ready", "SSH worker is ready", "success", map[string]any{"session_id": boot.ID, "profile": boot.Name})
	}
	done := make(chan struct{})
	defer close(done)
	defer func() {
		if logger != nil {
			logger.Event(ctx, "info", "worker.stopped", "SSH worker stopped", "success", map[string]any{"session_id": boot.ID, "profile": boot.Name})
		}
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
	w.persistMu.Lock()
	defer w.persistMu.Unlock()
	if w.stopping.Load() {
		return nil
	}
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
	if req.Method == "attach" && len(req.Args) > 0 {
		w.handleAttach(ctx, c, req)
		return
	}
	requestCtx := ctx
	cancelRequest := func() {}
	if req.Method != "attach" {
		requestCtx, cancelRequest = requestContext(ctx, c)
	}
	defer cancelRequest()
	res := IPCResponse{Version: 1, ID: req.ID}
	var shutdown func()
	locked := true
	w.Mu.Lock()
	defer func() {
		if locked {
			w.Mu.Unlock()
		}
	}()
	switch req.Method {
	case "ping":
		_ = w.save()
		res.Data, _ = json.Marshal(w.State.State)
	case "attach":
		if w.State.Status == StatusLost {
			res.Error = sshError(CodeSessionLost, "session is lost", 3, nil)
			break
		}
		if w.Draining || w.State.Status == StatusDraining {
			res.Error = sshError(CodeSessionBusy, "worker is draining", 3, nil)
			break
		}
		if w.Attached {
			res.Error = sshError(CodeSessionAttached, "session is already attached", 3, nil)
			break
		}
		w.ShellMu.Lock()
		if w.Shell == nil {
			ic, ok := w.Conn.(InteractiveConnection)
			if !ok {
				w.ShellMu.Unlock()
				res.Error = sshError(CodeWorkerUnavailable, "interactive shell is unavailable", 3, nil)
				break
			}
			var err error
			w.Shell, err = ic.OpenShell(requestCtx, 80, 24)
			if err != nil {
				w.ShellMu.Unlock()
				res.Error = errorValue(classify(err))
				break
			}
			w.startShellWaiter(w.Shell)
			w.startShellOutput(w.Shell)
		}
		w.ShellMu.Unlock()
		w.Attached = true
		w.AttachGen++
		w.State.Attached = true
		w.State.Status = StatusAttached
		w.State.ExpiresAt = nil
		_ = w.save()
		res.Data, _ = json.Marshal(w.State.State)
	case "detach":
		attached := w.AttachConn
		w.AttachConn = nil
		w.AttachGen++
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
		if w.State.Status == StatusLost {
			res.Error = sshError(CodeSessionLost, "session is lost", 3, nil)
			break
		}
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
		if w.State.Status == StatusLost {
			res.Error = sshError(CodeSessionLost, "session is lost", 3, nil)
			break
		}
		if w.Draining || w.State.Status == StatusDraining {
			res.Error = sshError(CodeSessionBusy, "worker is draining", 3, nil)
			break
		}
		w.Active++
		w.State.ActiveExecs = w.Active
		_ = w.save()
		w.Mu.Unlock()
		execCtx, cancel := requestContextWithTimeout(requestCtx, req.Timeout)
		out, err := w.Conn.Exec(execCtx, req.Command)
		w.Mu.Lock()
		w.Active--
		w.State.ActiveExecs = w.Active
		w.LastUsed = w.now()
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
		err := w.waitIdle(requestCtx)
		w.Mu.Lock()
		if err != nil {
			res.Error = errorValue(err)
		} else {
			res.Data, _ = json.Marshal(w.State.State)
		}
	case "stop":
		w.Draining = true
		w.stopping.Store(true)
		w.State.Status = StatusDraining
		_ = w.save()
		w.Mu.Unlock()
		err := w.waitIdle(requestCtx)
		w.Mu.Lock()
		if err != nil {
			res.Error = errorValue(err)
			break
		}
		res.Data = []byte(`{}`)
		forwarders := append([]io.Closer(nil), w.Forwarders...)
		w.Forwarders = nil
		w.State.Forwardings = nil
		conn := w.Conn
		listener := w.Listener
		shutdown = func() {
			w.ShellMu.Lock()
			if w.Shell != nil {
				_ = w.Shell.Close()
			}
			w.ShellMu.Unlock()
			for _, f := range forwarders {
				_ = f.Close()
			}
			if conn != nil {
				_ = conn.Close()
			}
			if listener != nil {
				_ = listener.Close()
			}
		}
	case "kill":
		w.Draining = true
		w.stopping.Store(true)
		w.State.Status = StatusDraining
		_ = w.save()
		res.Data = []byte(`{}`)
		forwarders := append([]io.Closer(nil), w.Forwarders...)
		w.Forwarders = nil
		w.State.Forwardings = nil
		conn := w.Conn
		listener := w.Listener
		shutdown = func() {
			w.ShellMu.Lock()
			if w.Shell != nil {
				_ = w.Shell.Close()
			}
			w.ShellMu.Unlock()
			for _, f := range forwarders {
				_ = f.Close()
			}
			if conn != nil {
				_ = conn.Close()
			}
			if listener != nil {
				_ = listener.Close()
			}
		}
	default:
		res.Error = sshError(CodeWorkerUnavailable, "unknown worker method", 3, nil)
	}
	_ = WriteFrame(c, res)
	w.Mu.Unlock()
	locked = false
	if shutdown != nil {
		_ = c.Close()
		shutdown()
	}
}

func requestContext(parent context.Context, c net.Conn) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	go func() {
		buf := make([]byte, 1)
		for {
			_ = c.SetReadDeadline(time.Now().Add(50 * time.Millisecond))
			if _, err := c.Read(buf); err == nil {
				continue
			} else if errors.Is(err, os.ErrDeadlineExceeded) || errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) {
				if errors.Is(err, net.ErrClosed) || errors.Is(err, io.EOF) {
					cancel()
					return
				}
				continue
			} else {
				cancel()
				return
			}
		}
	}()
	return ctx, cancel
}

func requestContextWithTimeout(parent context.Context, timeoutNanos int64) (context.Context, context.CancelFunc) {
	if timeoutNanos > 0 {
		return context.WithTimeout(parent, time.Duration(timeoutNanos))
	}
	return context.WithCancel(parent)
}

func (w *workerRuntime) startShellWaiter(shell Shell) {
	if w.ShellWait {
		return
	}
	w.ShellWait = true
	go func() {
		err := shell.Wait()
		w.Mu.Lock()
		w.ShellWait = false
		if w.Shell != shell || w.State.Status == StatusDraining || w.State.Status == StatusStopped {
			w.Mu.Unlock()
			return
		}
		w.ShellMu.Lock()
		if w.Shell == shell {
			w.Shell = nil
			w.ShellPump = false
		}
		w.ShellMu.Unlock()
		w.Attached = false
		w.AttachGen++
		attached := w.AttachConn
		w.AttachConn = nil
		w.State.Attached = false
		if err == nil {
			if w.Active == 0 && len(w.Forwarders) == 0 {
				w.Draining = true
				w.stopping.Store(true)
				w.State.Status = StatusStopped
				w.State.ExpiresAt = nil
				conn := w.Conn
				listener := w.Listener
				w.Mu.Unlock()
				if attached != nil {
					_ = attached.Close()
				}
				if conn != nil {
					_ = conn.Close()
				}
				if listener != nil {
					_ = listener.Close()
				}
				return
			}
			w.State.Status = StatusDetached
			w.LastUsed = w.now()
			w.State.LastUsedAt = w.LastUsed
			w.expireAt()
			_ = w.save()
			w.Mu.Unlock()
			if attached != nil {
				_ = attached.Close()
			}
			return
		}
		w.State.Status = StatusLost
		w.State.LastError = string(CodeSessionLost)
		w.State.ExpiresAt = nil
		w.Mu.Unlock()
		if attached != nil {
			_ = attached.Close()
		}
	}()
}

func (w *workerRuntime) startShellOutput(shell Shell) {
	if w.ShellPump {
		return
	}
	w.ShellPump = true
	if w.OutputLimit <= 0 {
		w.OutputLimit = 64 * 1024
	}
	go w.pumpShellOutput(shell, shell)
	if stderr := shell.Stderr(); stderr != nil {
		go w.pumpShellOutput(shell, stderr)
	}
}

func (w *workerRuntime) pumpShellOutput(shell Shell, reader io.Reader) {
	buf := make([]byte, 4096)
	for {
		n, err := reader.Read(buf)
		if n > 0 {
			w.Mu.Lock()
			conn := w.AttachConn
			w.Mu.Unlock()
			if conn == nil {
				w.OutputMu.Lock()
				w.Output = append(w.Output, buf[:n]...)
				if len(w.Output) > w.OutputLimit {
					w.Output = append([]byte(nil), w.Output[len(w.Output)-w.OutputLimit:]...)
				}
				w.OutputMu.Unlock()
			}
			if conn != nil {
				w.StreamMu.Lock()
				_, _ = conn.Write(buf[:n])
				w.StreamMu.Unlock()
			}
		}
		if err != nil {
			return
		}
		w.ShellMu.Lock()
		sameShell := w.Shell == shell
		w.ShellMu.Unlock()
		if !sameShell {
			return
		}
	}
}

func (w *workerRuntime) takeOutput() []byte {
	w.OutputMu.Lock()
	defer w.OutputMu.Unlock()
	data := append([]byte(nil), w.Output...)
	w.Output = nil
	return data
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
	newShell := false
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
			newShell = true
		} else {
			w.ShellMu.Unlock()
			w.Mu.Unlock()
			_ = WriteFrame(c, IPCResponse{Version: 1, ID: req.ID, Error: sshError(CodeWorkerUnavailable, "interactive shell is unavailable", 3, nil)})
			return
		}
	}
	shell = w.Shell
	if newShell {
		w.startShellWaiter(shell)
		w.startShellOutput(shell)
	}
	w.ShellMu.Unlock()
	w.Attached = true
	w.AttachGen++
	generation := w.AttachGen
	w.AttachConn = c
	w.State.Attached = true
	w.State.Status = StatusAttached
	w.State.ExpiresAt = nil
	_ = w.save()
	w.Mu.Unlock()
	// The response is the only framed control message. The remainder of this
	// connection is an unframed bidirectional PTY byte stream.
	_ = WriteFrame(c, IPCResponse{Version: 1, ID: req.ID, Data: json.RawMessage(`{"attached":true}`)})
	w.StreamMu.Lock()
	if buffered := w.takeOutput(); len(buffered) > 0 {
		_, _ = c.Write(buffered)
	}
	w.StreamMu.Unlock()
	localDone := make(chan error, 1)
	go func() { _, e := io.Copy(shell, c); localDone <- e }()
	select {
	case <-localDone:
		// Local EOF is a detach. Keep the remote PTY and allow a later attach.
	case <-ctx.Done():
		// Cancellation is local detach as well. The worker owns the remote shell.
	}
	w.Mu.Lock()
	if generation != w.AttachGen {
		w.Mu.Unlock()
		return
	}
	w.Attached = false
	w.AttachConn = nil
	w.State.Attached = false
	w.State.Status = StatusDetached
	w.LastUsed = w.now()
	w.State.LastUsedAt = w.LastUsed
	w.expireAt()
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
	if w.State.Attached || w.Active > 0 || len(w.Forwarders) > 0 || w.State.Status == StatusDraining || w.State.Status == StatusLost {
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
	return startForwardWithRetryWithCallback(ctx, fc, profile, f, nil)
}

func startForwardWithRetryWithCallback(ctx context.Context, fc ForwardingConnection, profile Profile, f Forwarding, onLost func()) (io.Closer, error) {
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
				wrapper := &reconnectingForward{current: handle, failed: failed, connector: fc, profile: profile, forwarding: f, ctx: ctx, onLost: onLost}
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
	onLost     func()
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
		if reconnect, ok := f.connector.(interface{ Reconnect(context.Context) error }); ok {
			if err := reconnect.Reconnect(f.ctx); err != nil {
				continue
			}
		}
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
	if f.onLost != nil {
		f.onLost()
	}
}

func (w *workerRuntime) markForwardLost(forwarding Forwarding) {
	w.Mu.Lock()
	if w.State.Status == StatusDraining || w.State.Status == StatusStopped {
		w.Mu.Unlock()
		return
	}
	w.State.Status = StatusLost
	w.State.LastError = string(CodeSessionLost)
	w.State.ExpiresAt = nil
	forwarders := append([]io.Closer(nil), w.Forwarders...)
	w.Forwarders = nil
	w.State.Forwardings = nil
	conn := w.Conn
	_ = w.save()
	w.Mu.Unlock()
	for _, f := range forwarders {
		_ = f.Close()
	}
	_ = conn.Close()
	_ = forwarding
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
			if !w.Attached && w.Active == 0 && len(w.Forwarders) == 0 && w.State.ExpiresAt != nil && !w.now().Before(*w.State.ExpiresAt) {
				w.State.Status = StatusDraining
				w.State.ExpiresAt = nil
				_ = w.save()
				w.Draining = true
				forwarders := append([]io.Closer(nil), w.Forwarders...)
				w.Forwarders = nil
				w.State.Forwardings = nil
				conn := w.Conn
				listener := w.Listener
				w.Mu.Unlock()
				for _, f := range forwarders {
					_ = f.Close()
				}
				_ = conn.Close()
				_ = listener.Close()
				return
			}
			w.Mu.Unlock()
		}
	}
}
