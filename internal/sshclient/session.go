package sshclient

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

type SessionStatus string

const (
	StatusStarting   SessionStatus = "starting"
	StatusConnecting SessionStatus = "connecting"
	StatusReady      SessionStatus = "ready"
	StatusAttached   SessionStatus = "attached"
	StatusDetached   SessionStatus = "detached"
	StatusDraining   SessionStatus = "draining"
	StatusLost       SessionStatus = "lost"
	StatusStopped    SessionStatus = "stopped"
)

type State struct {
	ID          string        `json:"id"`
	Name        string        `json:"name,omitempty"`
	Profile     string        `json:"profile"`
	PID         int           `json:"pid,omitempty"`
	Status      SessionStatus `json:"status"`
	StartedAt   time.Time     `json:"startedAt"`
	LastUsedAt  time.Time     `json:"lastUsedAt"`
	ExpiresAt   *time.Time    `json:"expiresAt,omitempty"`
	ActiveExecs int           `json:"activeExecs"`
	Health      string        `json:"health,omitempty"`
	Forwardings []Forwarding  `json:"forwardings,omitempty"`
	Attached    bool          `json:"attached"`
	LastError   string        `json:"lastError,omitempty"`
}

type StartOptions struct {
	Name      string
	Reuse     bool
	NoForward bool
}

// ShortID returns a compact display prefix for a session ID.
func ShortID(id string) string {
	if len(id) > 8 {
		return id[:8]
	}
	return id
}

func validateSessionName(name string) error {
	if name == "" {
		return nil
	}
	if strings.TrimSpace(name) != name {
		return sshError(CodeConfigInvalid, "session name cannot have leading or trailing whitespace", 2, nil)
	}
	if strings.ContainsAny(name, " \t\r\n/\\\x00") {
		return sshError(CodeConfigInvalid, "session name cannot contain spaces, slashes, or control characters", 2, nil)
	}
	return nil
}

func ambiguousSessionError(ref string, candidates []State) *Error {
	sorted := append([]State(nil), candidates...)
	sort.Slice(sorted, func(i, j int) bool {
		if !sorted[i].StartedAt.Equal(sorted[j].StartedAt) {
			return sorted[i].StartedAt.Before(sorted[j].StartedAt)
		}
		return sorted[i].ID < sorted[j].ID
	})
	parts := make([]string, 0, len(sorted))
	for _, c := range sorted {
		desc := ShortID(c.ID)
		meta := []string{c.Profile}
		if c.Name != "" {
			meta = append(meta, c.Name)
		}
		meta = append(meta, string(c.Status))
		parts = append(parts, fmt.Sprintf("%s (%s)", desc, strings.Join(meta, ", ")))
	}
	msg := fmt.Sprintf("multiple active sessions match %q: %s; specify a longer session ID or alias", ref, strings.Join(parts, ", "))
	if ref == "" {
		msg = fmt.Sprintf("multiple active sessions available: %s; specify a session ID or alias", strings.Join(parts, ", "))
	}
	return &Error{Code: CodeSessionAmbiguous, Message: msg, Exit: 2, Candidates: sorted}
}

type ExecResult struct {
	Stdout   []byte `json:"stdout"`
	Stderr   []byte `json:"stderr"`
	ExitCode int    `json:"exitCode"`
}
type Connection interface {
	Exec(context.Context, string) (ExecResult, error)
	Close() error
}
type Connector interface {
	Connect(context.Context, Profile, Credential) (Connection, error)
}

// Session is the private worker-owned lifecycle state. Conn is deliberately not
// serialised; credentials and live clients never enter the runtime metadata.
type Session struct {
	mu sync.Mutex
	State
	profile   Profile
	conn      Connection
	idleTimer *time.Timer
	runtime   string
	token     string
	active    map[string]context.CancelFunc
	onExpire  func()
}

type Manager struct {
	mu           sync.Mutex
	profiles     *Config
	connector    Connector
	broker       *CredentialBroker
	runtime      string
	sessions     map[string]*Session
	clock        func() time.Time
	DrainTimeout time.Duration
}

func NewManager(cfg *Config, connector Connector, broker *CredentialBroker, runtime string) *Manager {
	return &Manager{profiles: cfg, connector: connector, broker: broker, runtime: runtime, sessions: map[string]*Session{}, clock: time.Now, DrainTimeout: 30 * time.Second}
}
func (m *Manager) now() time.Time {
	if m.clock != nil {
		return m.clock()
	}
	return time.Now()
}
func (m *Manager) SetClock(clock func() time.Time) { m.mu.Lock(); m.clock = clock; m.mu.Unlock() }
func randomID() string {
	var b [18]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return hex.EncodeToString(b[:])
}

func (m *Manager) Start(ctx context.Context, name string) (State, error) {
	return m.StartWithOptions(ctx, name, StartOptions{})
}

func (m *Manager) StartWithOptions(ctx context.Context, profileRef string, opts StartOptions) (State, error) {
	name, p, err := m.profiles.ResolveProfile(profileRef)
	if err != nil {
		return State{}, err
	}
	if err := validateSessionName(opts.Name); err != nil {
		return State{}, err
	}
	if opts.NoForward {
		p.Forwardings = nil
	}
	m.mu.Lock()
	if opts.Name != "" {
		for _, s := range m.sessions {
			s.mu.Lock()
			conflict := s.Name == opts.Name && s.Status != StatusStopped && s.Status != StatusLost
			s.mu.Unlock()
			if conflict {
				m.mu.Unlock()
				return State{}, sshError(CodeSessionConflict, fmt.Sprintf("session name %q is already in use", opts.Name), 2, nil)
			}
		}
	}
	if opts.Reuse {
		for _, s := range m.sessions {
			s.mu.Lock()
			same := s.Profile == name && s.Status != StatusStopped && s.Status != StatusLost
			snapshot := s.State
			s.mu.Unlock()
			if same {
				m.mu.Unlock()
				return snapshot, nil
			}
		}
	}
	s := &Session{State: State{ID: randomID(), Name: opts.Name, Profile: name, Status: StatusStarting, StartedAt: m.now(), LastUsedAt: m.now(), Forwardings: append([]Forwarding(nil), p.Forwardings...)}, profile: p, runtime: m.runtime, token: randomID(), active: map[string]context.CancelFunc{}}
	s.onExpire = func() { m.expire(s.ID) }
	m.sessions[s.ID] = s
	m.mu.Unlock()
	if err := m.persist(s); err != nil {
		m.remove(s.ID)
		return State{}, err
	}
	s.mu.Lock()
	s.Status = StatusConnecting
	s.mu.Unlock()
	_ = m.persist(s)
	var credential Credential
	if p.Auth != "agent" {
		if m.broker == nil {
			if p.Auth == "password" || p.Auth == "key" {
				m.fail(s, sshError(CodeCredentialRequired, "credential broker is unavailable", 3, ErrCredentialMissing))
				return State{}, s.errState()
			}
		} else {
			credential, err = m.broker.UseFor(name, p.CredentialTTL)
			if err != nil && p.Auth != "" {
				m.fail(s, err)
				return State{}, err
			}
		}
	}
	if m.connector == nil {
		m.fail(s, sshError(CodeConnectFailed, "SSH connector is unavailable", 3, nil))
		return State{}, s.errState()
	}
	conn, err := m.connector.Connect(ctx, p, credential)
	if err != nil {
		err = classify(err)
		if e, ok := err.(*Error); ok && e.Code == CodeConnectFailed {
			m.fail(s, err)
		} else {
			m.fail(s, err)
		}
		return State{}, err
	}
	s.mu.Lock()
	s.conn = conn
	s.Status = StatusReady
	s.LastUsedAt = m.now()
	s.scheduleExpiryLocked()
	state := s.State
	s.mu.Unlock()
	_ = m.persist(s)
	return state, nil
}

func (m *Manager) Connect(ctx context.Context, name string) (State, error) {
	return m.ConnectWithOptions(ctx, name, StartOptions{})
}

func (m *Manager) ConnectWithOptions(ctx context.Context, name string, opts StartOptions) (State, error) {
	state, err := m.StartWithOptions(ctx, name, opts)
	if err != nil {
		return State{}, err
	}
	return m.Attach(state.ID)
}
func (m *Manager) Attach(id string) (State, error) {
	s, err := m.session(id)
	if err != nil {
		return State{}, err
	}
	s.mu.Lock()
	if s.Attached {
		s.mu.Unlock()
		return State{}, sshError(CodeSessionAttached, "session is already attached", 3, nil)
	}
	if s.Status == StatusLost || s.Status == StatusStopped {
		s.mu.Unlock()
		return State{}, sshError(CodeSessionLost, "session is not available", 3, nil)
	}
	s.Attached = true
	s.Status = StatusAttached
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	state := s.State
	s.mu.Unlock()
	_ = m.persist(s)
	return state, nil
}
func (m *Manager) Detach(id string) (State, error) {
	s, err := m.session(id)
	if err != nil {
		return State{}, err
	}
	s.mu.Lock()
	if !s.Attached {
		state := s.State
		s.mu.Unlock()
		return state, nil
	}
	s.Attached = false
	s.Status = StatusDetached
	s.LastUsedAt = m.now()
	s.scheduleExpiryLocked()
	state := s.State
	s.mu.Unlock()
	_ = m.persist(s)
	return state, nil
}

func (m *Manager) Exec(ctx context.Context, id, command string) (ExecResult, error) {
	s, err := m.session(id)
	if err != nil {
		return ExecResult{}, err
	}
	s.mu.Lock()
	if s.conn == nil || s.Status == StatusLost || s.Status == StatusStopped || s.Status == StatusDraining {
		s.mu.Unlock()
		return ExecResult{}, sshError(CodeWorkerUnavailable, "session worker is unavailable", 3, nil)
	}
	s.ActiveExecs++
	key := randomID()
	execCtx, cancel := context.WithCancel(ctx)
	s.active[key] = cancel
	conn := s.conn
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.active, key)
		s.ActiveExecs--
		s.LastUsedAt = m.now()
		if s.Status == StatusDetached {
			s.scheduleExpiryLocked()
		}
		s.mu.Unlock()
	}()
	result, err := conn.Exec(execCtx, command)
	if err != nil {
		if execCtx.Err() != nil {
			return ExecResult{}, classify(execCtx.Err())
		}
		var typed *Error
		if errors.As(err, &typed) {
			return ExecResult{}, typed
		}
		return ExecResult{}, sshError(CodeExecUnknown, "SSH command outcome is unknown", 3, err)
	}
	return result, nil
}
func (m *Manager) Stop(ctx context.Context, id string) error { return m.end(ctx, id, false) }
func (m *Manager) Kill(ctx context.Context, id string) error { return m.end(ctx, id, true) }
func (m *Manager) Restart(ctx context.Context, id string, force bool) (State, error) {
	s, err := m.session(id)
	if err != nil {
		return State{}, err
	}
	s.mu.Lock()
	previous := s.Status
	s.Status = StatusDraining
	if force {
		for _, cancel := range s.active {
			cancel()
		}
	}
	s.mu.Unlock()
	if !force {
		if err := waitSessionIdle(ctx, s, m.DrainTimeout); err != nil {
			s.mu.Lock()
			if s.Status == StatusDraining {
				s.Status = previous
			}
			s.mu.Unlock()
			return State{}, err
		}
	}
	if err := m.end(ctx, s.ID, force); err != nil {
		return State{}, err
	}
	return m.StartWithOptions(ctx, s.Profile, StartOptions{Name: s.Name})
}

func (m *Manager) end(ctx context.Context, id string, force bool) error {
	s, err := m.session(id)
	if err != nil {
		return err
	}
	s.mu.Lock()
	if s.Status == StatusStopped {
		s.mu.Unlock()
		return nil
	}
	previous := s.Status
	s.Status = StatusDraining
	if force {
		for _, cancel := range s.active {
			cancel()
		}
	}
	conn := s.conn
	s.mu.Unlock()
	if !force {
		if err := waitSessionIdle(ctx, s, m.DrainTimeout); err != nil {
			s.mu.Lock()
			if s.Status == StatusDraining {
				s.Status = previous
			}
			s.mu.Unlock()
			return err
		}
	}
	if conn != nil {
		if err := conn.Close(); err != nil && !force {
			return sshError(CodeWorkerUnavailable, "worker cleanup failed", 3, err)
		}
	}
	s.mu.Lock()
	s.Status = StatusStopped
	s.Attached = false
	s.conn = nil
	s.ExpiresAt = nil
	state := s.State
	s.mu.Unlock()
	_ = m.removePersist(state)
	return nil
}

func waitSessionIdle(ctx context.Context, s *Session, timeout time.Duration) error {
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		s.mu.Lock()
		active := s.ActiveExecs
		s.mu.Unlock()
		if active == 0 {
			return nil
		}
		select {
		case <-ctx.Done():
			if ctx.Err() == context.DeadlineExceeded {
				return sshError(CodeTimeout, "drain timed out", 124, ctx.Err())
			}
			return sshError(CodeCancelled, "drain cancelled", 130, ctx.Err())
		case <-timer.C:
			return sshError(CodeSessionBusy, "active work did not finish before drain timeout", 3, nil)
		case <-tick.C:
		}
	}
}

func (m *Manager) Sweep(now time.Time) []string {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	var removed []string
	for _, s := range list {
		s.mu.Lock()
		expired := !s.Attached && s.ActiveExecs == 0 && len(s.Forwardings) == 0 && (s.Status == StatusDetached || s.Status == StatusReady) && s.ExpiresAt != nil && !now.Before(*s.ExpiresAt)
		id := s.ID
		s.mu.Unlock()
		if expired {
			_ = m.end(context.Background(), id, true)
			removed = append(removed, id)
		}
	}
	return removed
}
func (m *Manager) List() []State {
	m.mu.Lock()
	list := make([]*Session, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s)
	}
	m.mu.Unlock()
	out := make([]State, 0, len(list))
	for _, s := range list {
		s.mu.Lock()
		if s.Status == StatusStopped {
			s.mu.Unlock()
			continue
		}
		x := s.State
		x.LastError = ""
		out = append(out, x)
		s.mu.Unlock()
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Profile < out[j].Profile })
	return out
}
func (m *Manager) session(ref string) (*Session, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.sessions[ref]; ok {
		return s, nil
	}
	var byName []*Session
	var byPrefix []*Session
	for _, s := range m.sessions {
		s.mu.Lock()
		active := s.Status != StatusStopped
		name := s.Name
		id := s.ID
		s.mu.Unlock()
		if !active {
			continue
		}
		if name != "" && name == ref {
			byName = append(byName, s)
		}
		if ref != "" && strings.HasPrefix(id, ref) {
			byPrefix = append(byPrefix, s)
		}
	}
	if len(byName) == 1 {
		return byName[0], nil
	}
	if len(byName) > 1 {
		states := make([]State, 0, len(byName))
		for _, s := range byName {
			s.mu.Lock()
			states = append(states, s.State)
			s.mu.Unlock()
		}
		return nil, ambiguousSessionError(ref, states)
	}
	if len(byPrefix) == 1 {
		return byPrefix[0], nil
	}
	if len(byPrefix) > 1 {
		states := make([]State, 0, len(byPrefix))
		for _, s := range byPrefix {
			s.mu.Lock()
			states = append(states, s.State)
			s.mu.Unlock()
		}
		return nil, ambiguousSessionError(ref, states)
	}
	return nil, sshError(CodeWorkerUnavailable, "session worker is unavailable", 3, nil)
}
func (m *Manager) remove(id string) { m.mu.Lock(); delete(m.sessions, id); m.mu.Unlock() }
func (s *Session) scheduleExpiryLocked() {
	if s.idleTimer != nil {
		s.idleTimer.Stop()
		s.idleTimer = nil
	}
	if s.profile.IdleTimeout == 0 || s.ActiveExecs > 0 || s.Attached || len(s.Forwardings) > 0 {
		s.ExpiresAt = nil
		return
	}
	d := s.profile.IdleTimeout
	if d == 0 {
		d = DefaultIdle
	}
	expires := s.LastUsedAt.Add(d)
	s.ExpiresAt = &expires
	if s.onExpire != nil {
		s.idleTimer = time.AfterFunc(d, s.onExpire)
	}
}
func (m *Manager) expire(id string) {
	s, err := m.session(id)
	if err != nil {
		return
	}
	s.mu.Lock()
	expired := !s.Attached && s.ActiveExecs == 0 && len(s.Forwardings) == 0 && (s.Status == StatusReady || s.Status == StatusDetached) && s.ExpiresAt != nil && !m.now().Before(*s.ExpiresAt)
	if expired {
		s.Status = StatusDraining
	}
	s.mu.Unlock()
	if expired {
		_ = m.end(context.Background(), id, true)
	}
}
func (s *Session) errState() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.LastError != "" {
		return sshError(CodeConnectFailed, s.LastError, 3, nil)
	}
	return sshError(CodeConnectFailed, "SSH session failed", 3, nil)
}
func (m *Manager) fail(s *Session, err error) {
	s.mu.Lock()
	if e, ok := err.(*Error); ok {
		s.LastError = string(e.Code) + ": " + e.Message
	} else {
		s.LastError = err.Error()
	}
	s.Status = StatusLost
	s.mu.Unlock()
	_ = m.removePersist(s.State)
}

func (m *Manager) statePath(id string) string {
	if m.runtime == "" {
		return ""
	}
	return filepath.Join(m.runtime, id+".json")
}
func (m *Manager) persist(s *Session) error {
	path := m.statePath(s.ID)
	if path == "" {
		return nil
	}
	if err := os.MkdirAll(m.runtime, 0700); err != nil {
		return err
	}
	if err := os.Chmod(m.runtime, 0700); err != nil {
		return err
	}
	s.mu.Lock()
	state := s.State
	s.mu.Unlock()
	data, err := json.Marshal(state)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(m.runtime, ".ssh-state-")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0600); err == nil {
		_, err = tmp.Write(data)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(name, path)
}
func (m *Manager) removePersist(state State) error {
	path := m.statePath(state.ID)
	if path == "" {
		return nil
	}
	return os.Remove(path)
}

type MemoryConnection struct {
	ExecFunc  func(context.Context, string) (ExecResult, error)
	CloseFunc func() error
	mu        sync.Mutex
	Closed    bool
}

func (c *MemoryConnection) Exec(ctx context.Context, command string) (ExecResult, error) {
	c.mu.Lock()
	closed := c.Closed
	f := c.ExecFunc
	c.mu.Unlock()
	if closed {
		return ExecResult{}, sshError(CodeSessionLost, "connection is closed", 3, nil)
	}
	if f == nil {
		return ExecResult{}, nil
	}
	return f(ctx, command)
}
func (c *MemoryConnection) Close() error {
	c.mu.Lock()
	c.Closed = true
	f := c.CloseFunc
	c.mu.Unlock()
	if f != nil {
		return f()
	}
	return nil
}

var _ io.Closer = (*MemoryConnection)(nil)
