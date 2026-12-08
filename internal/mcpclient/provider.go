package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"tavi/internal/logging"
)

type Provider struct {
	Runtime        string
	Binary         string
	ConnectTimeout time.Duration
	StartTimeout   time.Duration
	DrainTimeout   time.Duration
	Direct         bool
}
type bootstrap struct {
	Resolved       Resolved      `json:"resolved"`
	State          State         `json:"state"`
	Secret         string        `json:"secret"`
	Runtime        string        `json:"runtime"`
	ConnectTimeout time.Duration `json:"connectTimeout"`
}

func NewProvider() (Provider, error) {
	home, e := os.UserHomeDir()
	if e != nil {
		return Provider{}, e
	}
	dir := os.Getenv("TAVI_MCP_RUNTIME_DIR")
	if dir == "" {
		dir = filepath.Join(defaultRuntimeBase(), "tavi-mcp-"+digest(home)[:12])
	}
	dir, e = filepath.Abs(dir)
	if e != nil {
		return Provider{}, e
	}
	if e = os.MkdirAll(dir, 0700); e != nil {
		return Provider{}, failure("RUNTIME_DIR", "cannot create runtime directory", 2)
	}
	if e = protectDir(dir); e != nil {
		return Provider{}, failure("RUNTIME_DIR", "runtime directory must be private and owned by the current user", 2)
	}
	binary, e := os.Executable()
	if e != nil {
		return Provider{}, e
	}
	return Provider{Runtime: dir, Binary: binary, ConnectTimeout: 30 * time.Second, StartTimeout: 45 * time.Second, DrainTimeout: 30 * time.Second}, nil
}
func (p Provider) Acquire(ctx context.Context, r Resolved) (Connection, error) {
	if p.Direct {
		c, cancel := context.WithTimeout(ctx, p.ConnectTimeout)
		defer cancel()
		return Connect(c, r)
	}
	startCtx, cancel := context.WithTimeout(ctx, p.StartTimeout)
	defer cancel()
	unlock, e := withLock(startCtx, p.slotLock(r.Slot()))
	if e != nil {
		return nil, e
	}
	defer unlock()
	return p.acquireLocked(startCtx, r)
}

func (p Provider) slotLock(slot string) string {
	return filepath.Join(p.Runtime, "slot-"+slot+".lock")
}

// Caller holds the slot lock across connection shutdown and replacement.
func (p Provider) acquireLocked(startCtx context.Context, r Resolved) (Connection, error) {
	key := r.Key(p.Binary)
	if s, e := readState(p.Runtime, key); e == nil {
		check, done := context.WithTimeout(startCtx, time.Second)
		raw, err := rpc(check, s, "ping", "", nil)
		done()
		if err == nil {
			var live State
			if json.Unmarshal(raw, &live) != nil {
				return nil, failure("WORKER_STATE", "invalid worker health response", 3)
			}
			if live.Draining {
				return nil, failure("WORKER_BUSY", "worker is draining; no tool call was sent", 3)
			}
			if !live.Retiring {
				return &remote{state: s}, nil
			}
			ticker := time.NewTicker(25 * time.Millisecond)
			for processAlive(s.PID) {
				select {
				case <-startCtx.Done():
					ticker.Stop()
					return nil, ContextError(startCtx, false)
				case <-ticker.C:
				}
			}
			ticker.Stop()
		}
		if processAlive(s.PID) {
			return nil, failure("WORKER_UNAVAILABLE", "worker is not responding; no tool call was sent", 3)
		}
		os.Remove(statePath(p.Runtime, key))
		removeEndpoint(s.Endpoint)
	} else if !errors.Is(e, os.ErrNotExist) {
		return nil, failure("WORKER_STATE", "invalid worker state; inspect runtime directory", 3)
	}
	p.retireOthers(startCtx, r.Slot(), key)
	transport := "stdio"
	if r.Server.URL != "" {
		transport = "streamable-http"
	}
	state := State{ID: randomID(), Key: key, Slot: r.Slot(), Name: r.Name, Project: r.Project, ConfigPath: r.ConfigPath, Cwd: r.Server.Cwd, Transport: transport, IdleTimeout: r.Idle, Endpoint: endpoint(p.Runtime, key), Token: randomID(), Started: time.Now()}
	command := exec.Command(p.Binary, "__mcp_worker")
	if len(r.Environment) > 0 {
		command.Env = append([]string(nil), r.Environment...)
	}
	if requestID := logging.RequestID(startCtx); requestID != "" {
		if command.Env == nil {
			command.Env = os.Environ()
		}
		command.Env = append(command.Env, "TAVI_REQUEST_ID="+requestID)
	}
	configureWorker(command)
	stdin, e := command.StdinPipe()
	if e != nil {
		return nil, e
	}
	command.Stdout = nil
	command.Stderr = nil
	if e = command.Start(); e != nil {
		stdin.Close()
		return nil, failure("WORKER_START_FAILED", "cannot start MCP worker", 3)
	}
	exited := make(chan error, 1)
	go func() { exited <- command.Wait() }()
	state.PID = command.Process.Pid
	// Only the inherited private pipe carries expanded credentials.
	writeDone := make(chan error, 1)
	go func() {
		writeDone <- json.NewEncoder(stdin).Encode(bootstrap{r, state, state.Token, p.Runtime, p.ConnectTimeout})
		stdin.Close()
	}()
	select {
	case e = <-writeDone:
		if e != nil {
			abortStartup(command, exited)
			return nil, failure("WORKER_START_FAILED", "cannot initialize worker", 3)
		}
	case <-startCtx.Done():
		stdin.Close()
		abortStartup(command, exited)
		return nil, ContextError(startCtx, false)
	}
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for {
		if ready, err := readState(p.Runtime, key); err == nil && ready.Token == state.Token {
			check, done := context.WithTimeout(startCtx, time.Second)
			_, err = rpc(check, ready, "ping", "", nil)
			done()
			if err == nil {
				return &remote{state: ready}, nil
			}
		}
		select {
		case <-exited:
			return nil, failure("WORKER_START_FAILED", "MCP worker could not connect (check server configuration and credentials)", 3)
		case <-startCtx.Done():
			abortStartup(command, exited)
			return nil, ContextError(startCtx, false)
		case <-ticker.C:
		}
	}
}
func (p Provider) retireOthers(ctx context.Context, slot, key string) {
	paths, _ := filepath.Glob(filepath.Join(p.Runtime, "*.json"))
	for _, path := range paths {
		other := strings.TrimSuffix(filepath.Base(path), ".json")
		if other == key {
			continue
		}
		s, e := readState(p.Runtime, other)
		if e == nil && s.Slot == slot {
			c, done := context.WithTimeout(ctx, time.Second)
			rpc(c, s, "retire", "", nil)
			done()
		}
	}
}

type remote struct{ state State }

func (r *remote) List(ctx context.Context) (ToolList, error) {
	raw, e := rpc(ctx, r.state, "list", "", nil)
	var list ToolList
	if e == nil {
		if json.Unmarshal(raw, &list) != nil {
			e = failure("IPC_PROTOCOL_ERROR", "invalid tool list", 3)
		}
	}
	return list, e
}
func (r *remote) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	return rpc(ctx, r.state, "call", name, args)
}
func (r *remote) Close() error { return nil }

func (r *remote) ListSkillPage(ctx context.Context, cursor string) (SkillSummaryPage, error) {
	return skillWorkerResult[SkillSummaryPage](ctx, r.state, "skill-list", cursor)
}

func (r *remote) GetSkillEntry(ctx context.Context, uri string) (SkillEntry, error) {
	return skillWorkerResult[SkillEntry](ctx, r.state, "skill-get", uri)
}

func (r *remote) ReadSkillResource(ctx context.Context, uri string) (SkillFile, error) {
	return skillWorkerResult[SkillFile](ctx, r.state, "skill-resource", uri)
}

func skillWorkerResult[T any](ctx context.Context, state State, method, uri string) (T, error) {
	raw, err := rpc(ctx, state, method, uri, nil)
	var value T
	if err == nil && json.Unmarshal(raw, &value) != nil {
		err = failure("IPC_PROTOCOL_ERROR", "invalid worker skill response", 3)
	}
	return value, err
}

// Before readiness no application request has been sent. Give the worker a chance
// to cancel its connection and clean up its owned server before force termination.
func abortStartup(command *exec.Cmd, exited <-chan error) {
	interruptWorker(command)
	select {
	case <-exited:
		return
	case <-time.After(8 * time.Second):
	}
	command.Process.Kill()
	select {
	case <-exited:
	case <-time.After(time.Second):
	}
}
