package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Selector always has a project boundary unless AllProjects is explicit.
// ID identifies one worker lifetime; Key identifies its connection configuration.
type Selector struct {
	Project, Name, ID, ConfigPath string
	AllProjects                   bool
}

type OperationResult struct {
	State  State  `json:"state"`
	Result string `json:"result"`
	Error  *Error `json:"error,omitempty"`
}

func operationError(err error) *Error {
	var typed *Error
	if errors.As(err, &typed) {
		return typed
	}
	return failure("WORKER_MANAGEMENT", "worker operation failed", 3)
}

func selectorPath(path string) string {
	if path == "" {
		return ""
	}
	resolved, err := filepath.EvalSymlinks(path)
	if err == nil {
		return resolved
	}
	if os.IsNotExist(err) {
		// A deleted config can still identify an existing worker.
		parent, err := filepath.EvalSymlinks(filepath.Dir(path))
		if err == nil {
			return filepath.Join(parent, filepath.Base(path))
		}
	}
	return path
}

func (p Provider) selected(q Selector) ([]State, error) {
	if !q.AllProjects && q.Project == "" {
		return nil, failure("INVALID_SELECTOR", "project is required unless all-projects is explicit", 2)
	}
	q.Project = selectorPath(q.Project)
	q.ConfigPath = selectorPath(q.ConfigPath)
	out := []State{}
	paths, e := filepath.Glob(filepath.Join(p.Runtime, "*.json"))
	if e != nil {
		return out, e
	}
	var final error
	for _, path := range paths {
		s, err := readState(p.Runtime, strings.TrimSuffix(filepath.Base(path), ".json"))
		if err != nil {
			if !os.IsNotExist(err) {
				final = failure("WORKER_STATE", "invalid worker metadata in runtime directory; valid entries are still processed", 3)
			}
			continue
		}
		if (q.Name != "" && q.Name != s.Name) || (q.ID != "" && q.ID != s.ID) {
			continue
		}
		if !q.AllProjects && s.Project != q.Project && selectorPath(s.Project) != q.Project {
			continue
		}
		if q.ConfigPath != "" && s.ConfigPath != q.ConfigPath && selectorPath(s.ConfigPath) != q.ConfigPath {
			continue
		}
		out = append(out, s)
	}
	return out, final
}

func inspectWorker(ctx context.Context, s State) (State, error) {
	check, done := context.WithTimeout(ctx, 3*time.Second)
	defer done()
	raw, err := rpc(check, s, "ping", "", nil)
	if err == nil {
		var live State
		if json.Unmarshal(raw, &live) != nil {
			err = failure("WORKER_STATE", "invalid worker health response", 3)
		} else {
			s.Active, s.Retiring, s.Draining = live.Active, live.Retiring, live.Draining
			s.LastActivity, s.ExpiresAt = live.LastActivity, live.ExpiresAt
			s.Health = "responsive"
			if s.Retiring {
				s.Health = "retiring"
			} else if s.Draining {
				s.Health = "draining"
			}
		}
	}
	if err != nil {
		s.Health = "unavailable"
	}
	s.UptimeSeconds = int64(time.Since(s.Started).Seconds())
	s.Token = ""
	return s, err
}

// Inspect probes only IPC responsiveness. It never invokes a business tool.
func (p Provider) Inspect(ctx context.Context, q Selector) ([]State, error) {
	states, final := p.selected(q)
	out := []State{}
	for _, s := range states {
		live, err := inspectWorker(ctx, s)
		if err != nil && !processAlive(s.PID) {
			// Cleanup under the same lock as creation, and never remove a replacement.
			unlock, e := withLock(ctx, p.slotLock(s.Slot))
			if e != nil {
				final = e
				continue
			}
			e = p.cleanDead(s)
			unlock()
			if e != nil {
				final = e
			}
			continue
		}
		if err != nil {
			final = err
		}
		out = append(out, live)
	}
	return out, final
}

func (p Provider) cleanDead(s State) error {
	current, err := readState(p.Runtime, s.Key)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return failure("WORKER_STATE", "cannot inspect worker metadata", 3)
	}
	if current.Token != s.Token || processAlive(s.PID) {
		return nil
	}
	if err = os.Remove(statePath(p.Runtime, s.Key)); err != nil {
		return failure("WORKER_CLEANUP", "cannot remove stale worker metadata", 3)
	}
	removeEndpoint(s.Endpoint)
	return nil
}

// waitStopped confirms the original instance's cleanup, not simply an RPC ack.
func (p Provider) waitStopped(ctx context.Context, s State) error {
	tick := time.NewTicker(25 * time.Millisecond)
	defer tick.Stop()
	for {
		current, err := readState(p.Runtime, s.Key)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			// Windows may report access denied while a file is being deleted.
			// Wait for absence; never interpret an unreadable file as success.
			if !stateRemovalPending(err) {
				return failure("WORKER_STATE", "cannot confirm worker shutdown", 3)
			}
		} else {
			if current.Token != s.Token {
				return failure("WORKER_REPLACED", "worker changed while waiting for shutdown", 3)
			}
			if !processAlive(s.PID) {
				return p.cleanDead(s)
			}
		}
		select {
		case <-ctx.Done():
			return ContextError(ctx, false)
		case <-tick.C:
		}
	}
}

func (p Provider) stopWorker(ctx context.Context, s State, method string) (string, error) {
	current, err := readState(p.Runtime, s.Key)
	if os.IsNotExist(err) {
		return "already_stopped", nil
	}
	if err != nil {
		return "failed", failure("WORKER_STATE", "cannot inspect worker metadata", 3)
	}
	if current.Token != s.Token {
		return "already_stopped", nil
	}
	if !processAlive(s.PID) {
		if err = p.cleanDead(s); err != nil {
			return "failed", err
		}
		return "already_stopped", nil
	}
	rpcCtx := ctx
	if method == "stop" {
		var cancel context.CancelFunc
		rpcCtx, cancel = context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
	}
	var args json.RawMessage
	if method == "drain" {
		timeout := p.DrainTimeout
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		args, _ = json.Marshal(struct {
			Timeout time.Duration `json:"timeout"`
		}{timeout})
	}
	_, err = rpc(rpcCtx, s, method, "", args)
	if err != nil {
		// A lost acknowledgement is not success unless cleanup can be confirmed.
		if _, e := os.Stat(statePath(p.Runtime, s.Key)); os.IsNotExist(e) {
			return "stopped", nil
		}
		return "failed", err
	}
	if err = p.waitStopped(ctx, s); err != nil {
		return "failed", err
	}
	return "stopped", nil
}

func (p Provider) Stop(ctx context.Context, q Selector) ([]OperationResult, error) {
	states, final := p.selected(q)
	out := []OperationResult{}
	for _, s := range states {
		unlock, err := withLock(ctx, p.slotLock(s.Slot))
		result := "failed"
		if err == nil {
			result, err = p.stopWorker(ctx, s, "stop")
			unlock()
		}
		s.Token = ""
		if err == nil {
			s.Health, s.Active, s.Retiring, s.Draining, s.ExpiresAt = "stopped", 0, false, false, nil
		}
		item := OperationResult{State: s, Result: result}
		if err != nil {
			item.Error = operationError(err)
			final = err
		}
		out = append(out, item)
	}
	return out, final
}

func (p Provider) Start(ctx context.Context, r Resolved) (OperationResult, error) {
	return p.manageConnection(ctx, r, false, false)
}

func (p Provider) Restart(ctx context.Context, r Resolved, cancelActive bool) (OperationResult, error) {
	return p.manageConnection(ctx, r, true, cancelActive)
}

func (p Provider) manageConnection(ctx context.Context, r Resolved, restart, cancelActive bool) (OperationResult, error) {
	out := OperationResult{Result: "failed", State: State{Name: r.Name, Project: r.Project, ConfigPath: r.ConfigPath, Cwd: r.Server.Cwd}}
	fail := func(err error) (OperationResult, error) { out.Error = operationError(err); return out, err }
	if p.Direct {
		return fail(failure("INVALID_COMMAND", "start/restart require background workers; remove --no-daemon", 2))
	}
	lockCtx, lockDone := context.WithTimeout(ctx, p.StartTimeout)
	unlock, err := withLock(lockCtx, p.slotLock(r.Slot()))
	lockDone()
	if err != nil {
		return fail(err)
	}
	defer unlock()
	result := "started"
	if restart {
		states, err := p.selected(Selector{Project: r.Project, Name: r.Name, ConfigPath: r.ConfigPath})
		if err != nil {
			return fail(err)
		}
		for _, s := range states {
			if s.Slot != r.Slot() {
				continue
			}
			out.State = s
			out.State.Token = ""
			method := "drain"
			if cancelActive {
				method = "stop"
			}
			if _, err = p.stopWorker(ctx, s, method); err != nil {
				if operationError(err).Code == "WORKER_BUSY" {
					if live, e := inspectWorker(ctx, s); e == nil {
						out.State = live
					}
				}
				return fail(err)
			}
		}
		result = "restarted"
	} else if s, err := readState(p.Runtime, r.Key(p.Binary)); err == nil {
		out.State = s
		out.State.Token = ""
		result = "already_running"
	}
	startCtx, cancel := context.WithTimeout(ctx, p.StartTimeout)
	defer cancel()
	c, err := p.acquireLocked(startCtx, r)
	if err != nil {
		return fail(err)
	}
	defer c.Close()
	remote := c.(*remote)
	if result == "already_running" && remote.state.ID != out.State.ID {
		result = "started"
	}
	s, err := inspectWorker(startCtx, remote.state)
	out.State = s
	if err != nil {
		return fail(err)
	}
	out.Result = result
	return out, nil
}
