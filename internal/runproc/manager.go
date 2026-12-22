package runproc

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"tavi/internal/process"
)

const (
	DefaultWaitTimeout      = 30 * time.Second
	DefaultHandshakeTimeout = 5 * time.Second
)

// Manager coordinates background managed instances from CLI commands.
type Manager struct {
	StateDir   string
	RuntimeDir string
	Binary     string
}

// NewManager creates a Manager using default state/runtime directories and current executable.
func NewManager(home string) *Manager {
	binary, _ := os.Executable()
	return &Manager{
		StateDir:   DefaultStateDir(home),
		RuntimeDir: DefaultRuntimeDir(),
		Binary:     binary,
	}
}

func (m *Manager) store() store {
	return store{stateDir: m.StateDir}
}

// StartOptions customizes background process launch behavior.
type StartOptions struct {
	Replace     bool
	Wait        bool
	WaitTimeout time.Duration
}

// Start spawns a new managed instance under the supervisor worker.
func (m *Manager) Start(ctx context.Context, spec LaunchSpec, opts StartOptions) (Instance, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	name, err := ValidateName(spec.Name)
	if err != nil {
		return Instance{}, &CodedError{Code: ErrCodeStartFailed, Message: err.Error(), Exit: 2, Cause: err}
	}
	spec.Name = name
	spec.ProjectRoot = normalizePath(spec.ProjectRoot)
	if spec.Cmd != nil {
		spec.Cmd.WorkDir = normalizePath(spec.Cmd.WorkDir)
	}
	if spec.Java != nil {
		spec.Java.WorkDir = normalizePath(spec.Java.WorkDir)
	}

	st := m.store()
	lockCtx, cancelLock := context.WithTimeout(ctx, 15*time.Second)
	defer cancelLock()
	unlock, err := process.AcquireFileLock(lockCtx, st.lockPath(spec.ProjectRoot, spec.Name))
	if err != nil {
		return Instance{}, &CodedError{Code: ErrCodeStartFailed, Message: fmt.Sprintf("acquire start lock: %v", err), Exit: 1, Cause: err}
	}
	defer unlock()

	// Check for active instance with the same name in the same project.
	existing, err := m.findActiveByName(spec.ProjectRoot, spec.Name)
	if err != nil {
		return Instance{}, err
	}
	if existing != nil {
		if !opts.Replace {
			return Instance{}, &CodedError{
				Code:       ErrCodeAlreadyRunning,
				Message:    fmt.Sprintf("instance %q (%s) is already running in this project; use --replace or `tavi run restart %s`", existing.Name, existing.ShortID, existing.Name),
				Exit:       2,
				Candidates: []Instance{*existing},
			}
		}
		if _, err := m.Stop(ctx, *existing, process.DefaultGracePeriod); err != nil {
			return Instance{}, fmt.Errorf("stop existing instance %q before replace: %w", existing.Name, err)
		}
	}

	if err := process.ProtectDir(m.RuntimeDir); err != nil {
		return Instance{}, &CodedError{Code: ErrCodeStartFailed, Message: fmt.Sprintf("prepare runtime directory: %v", err), Exit: 1, Cause: err}
	}

	id := randomHex(8)     // 16 hex chars
	token := randomHex(16) // 32 hex chars
	shortID := shortIDOf(id)
	endpoint := process.LocalEndpoint(m.RuntimeDir, "tavi-run", shortID)
	now := time.Now().UTC()

	if err := st.saveSpec(id, spec); err != nil {
		return Instance{}, &CodedError{Code: ErrCodeStartFailed, Message: fmt.Sprintf("save launch spec: %v", err), Exit: 1, Cause: err}
	}
	initial := diskState{
		Instance: Instance{
			ID:          id,
			ShortID:     shortID,
			Name:        spec.Name,
			Kind:        spec.Kind,
			Mode:        ModeBackground,
			Target:      spec.Target,
			ProjectRoot: spec.ProjectRoot,
			WorkDir:     spec.WorkDir(),
			CommandLine: spec.CommandLine,
			Status:      StatusStarting,
			LogPath:     st.logPath(id),
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		Endpoint: endpoint,
		Token:    token,
	}
	if err := st.saveState(initial); err != nil {
		return Instance{}, &CodedError{Code: ErrCodeStartFailed, Message: fmt.Sprintf("save initial state: %v", err), Exit: 1, Cause: err}
	}

	boot := workerBootstrap{
		ID:         id,
		Token:      token,
		StateDir:   m.StateDir,
		RuntimeDir: m.RuntimeDir,
		Endpoint:   endpoint,
		Spec:       spec,
	}
	bootBytes, err := json.Marshal(boot)
	if err != nil {
		return Instance{}, err
	}

	binary := m.Binary
	if binary == "" {
		binary, err = os.Executable()
		if err != nil {
			return Instance{}, err
		}
	}

	workerCmd := exec.Command(binary, "__run_worker")
	stdinPipe, err := workerCmd.StdinPipe()
	if err != nil {
		_ = st.removeInstance(id)
		return Instance{}, &CodedError{Code: ErrCodeStartFailed, Message: fmt.Sprintf("open worker stdin pipe: %v", err), Exit: 1, Cause: err}
	}
	workerCmd.Stdout = nil
	workerCmd.Stderr = nil
	process.ConfigureDetached(workerCmd)

	if err := workerCmd.Start(); err != nil {
		_ = stdinPipe.Close()
		_ = st.removeInstance(id)
		return Instance{}, &CodedError{Code: ErrCodeStartFailed, Message: fmt.Sprintf("spawn supervisor worker: %v", err), Exit: 1, Cause: err}
	}
	_, writeErr := stdinPipe.Write(bootBytes)
	_ = stdinPipe.Close()
	if writeErr != nil {
		_ = workerCmd.Process.Kill()
		_ = workerCmd.Process.Release()
		_ = st.removeInstance(id)
		return Instance{}, &CodedError{Code: ErrCodeStartFailed, Message: fmt.Sprintf("send bootstrap to worker: %v", writeErr), Exit: 1, Cause: writeErr}
	}
	workerPID := workerCmd.Process.Pid
	_ = workerCmd.Process.Release()

	// Wait for the worker to initialize its IPC socket or reach a terminal state.
	inst, err := m.waitForWorkerReady(ctx, id, endpoint, token, workerPID)
	if err != nil {
		return inst, err
	}

	if opts.Wait {
		timeout := opts.WaitTimeout
		if timeout <= 0 {
			timeout = DefaultWaitTimeout
		}
		return m.waitUntilRunning(ctx, id, endpoint, token, timeout)
	}
	return inst, nil
}

func (m *Manager) waitForWorkerReady(ctx context.Context, id, endpoint, token string, workerPID int) (Instance, error) {
	st := m.store()
	deadline := time.Now().Add(DefaultHandshakeTimeout)
	for {
		resp, err := callIPC(ctx, endpoint, ipcRequest{Token: token, Method: "status"}, 500*time.Millisecond)
		if err == nil && resp.OK && resp.Instance != nil {
			return *resp.Instance, nil
		}
		if loaded, loadErr := st.loadState(id); loadErr == nil {
			if !loaded.Status.Active() {
				if loaded.Status == StatusFailed {
					return loaded.Instance, startFailedWithLogs(loaded.Instance)
				}
				return loaded.Instance, nil
			}
			if loaded.WorkerPID > 0 && loaded.Status != StatusStarting {
				return loaded.Instance, nil
			}
		}
		if !process.IsAlive(workerPID) && time.Now().After(deadline.Add(-3*time.Second)) {
			if loaded, loadErr := st.loadState(id); loadErr == nil {
				if loaded.Status == StatusFailed {
					return loaded.Instance, startFailedWithLogs(loaded.Instance)
				}
				return loaded.Instance, nil
			}
			return Instance{}, &CodedError{
				Code:    ErrCodeStartFailed,
				Message: "supervisor worker exited before reporting status",
				Exit:    1,
			}
		}
		if time.Now().After(deadline) {
			if loaded, loadErr := st.loadState(id); loadErr == nil {
				return loaded.Instance, nil
			}
			return Instance{}, &CodedError{
				Code:    ErrCodeStartFailed,
				Message: "timed out waiting for supervisor worker to initialize",
				Exit:    1,
			}
		}
		select {
		case <-ctx.Done():
			return Instance{}, ctx.Err()
		case <-time.After(30 * time.Millisecond):
		}
	}
}

func (m *Manager) waitUntilRunning(ctx context.Context, id, endpoint, token string, timeout time.Duration) (Instance, error) {
	st := m.store()
	resp, err := callIPC(ctx, endpoint, ipcRequest{
		Token:     token,
		Method:    "wait_running",
		TimeoutMS: timeout.Milliseconds(),
	}, timeout+2*time.Second)

	var inst Instance
	if err == nil && resp.OK && resp.Instance != nil {
		inst = *resp.Instance
	} else if loaded, loadErr := st.loadState(id); loadErr == nil {
		inst = loaded.Instance
	} else if err != nil {
		return Instance{}, &CodedError{Code: ErrCodeStartFailed, Message: err.Error(), Exit: 1, Cause: err}
	}

	switch inst.Status {
	case StatusRunning, StatusExited:
		return inst, nil
	case StatusFailed:
		return inst, startFailedWithLogs(inst)
	case StatusStopped:
		return inst, &CodedError{
			Code:    ErrCodeStartFailed,
			Message: fmt.Sprintf("instance %q (%s) was stopped before becoming running", inst.Name, inst.ShortID),
			Exit:    1,
		}
	default:
		return inst, &CodedError{
			Code:    ErrCodeWaitTimeout,
			Message: fmt.Sprintf("timed out after %s waiting for instance %q (%s) to start (current status: %s)", timeout, inst.Name, inst.ShortID, inst.Status),
			Exit:    1,
		}
	}
}

func startFailedWithLogs(inst Instance) error {
	msg := fmt.Sprintf("instance %q (%s) failed to start", inst.Name, inst.ShortID)
	if inst.Error != "" {
		msg += ": " + inst.Error
	}
	if lines, err := ReadTail(inst.LogPath, 20); err == nil && len(lines) > 0 {
		msg += "\n--- recent logs ---\n" + strings.Join(lines, "\n")
	}
	return &CodedError{
		Code:    ErrCodeStartFailed,
		Message: msg,
		Exit:    1,
	}
}

// RunForeground executes a launch specification directly attached to the caller's terminal
// while registering an in-process supervisor IPC endpoint so other terminals can observe
// (`tavi run ps`) and terminate (`tavi run stop` / `tavi run kill`) it.
// Foreground state is ephemeral and cleaned up automatically when execution finishes.
func (m *Manager) RunForeground(ctx context.Context, spec LaunchSpec, ioStreams ForegroundIO) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if name, err := ValidateName(spec.Name); err == nil {
		spec.Name = name
	} else {
		spec.Name = DeriveName(spec.Target, spec.Name)
	}
	spec.ProjectRoot = normalizePath(spec.ProjectRoot)

	id := randomHex(8)
	token := randomHex(16)
	shortID := shortIDOf(id)
	now := time.Now().UTC()

	st := m.store()
	var endpoint string
	var ln net.Listener
	tracked := false

	if m.StateDir != "" && m.RuntimeDir != "" {
		if err := process.ProtectDir(m.RuntimeDir); err == nil {
			ep := process.LocalEndpoint(m.RuntimeDir, "tavi-run", shortID)
			if listener, listenErr := process.ListenLocal(ep); listenErr == nil {
				initial := diskState{
					Instance: Instance{
						ID:          id,
						ShortID:     shortID,
						Name:        spec.Name,
						Kind:        spec.Kind,
						Mode:        ModeForeground,
						Target:      spec.Target,
						ProjectRoot: spec.ProjectRoot,
						WorkDir:     spec.WorkDir(),
						CommandLine: spec.CommandLine,
						Status:      StatusStarting,
						WorkerPID:   os.Getpid(),
						CreatedAt:   now,
						UpdatedAt:   now,
					},
					Endpoint: ep,
					Token:    token,
				}
				if saveErr := st.saveState(initial); saveErr == nil {
					endpoint = ep
					ln = listener
					tracked = true
				} else {
					_ = listener.Close()
					process.RemoveEndpoint(ep)
				}
			}
		}
	}

	w := &workerRuntime{
		bootstrap: workerBootstrap{
			ID:         id,
			Token:      token,
			StateDir:   m.StateDir,
			RuntimeDir: m.RuntimeDir,
			Endpoint:   endpoint,
			Spec:       spec,
		},
		mode:     ModeForeground,
		fgIO:     ioStreams,
		listener: ln,
		state: diskState{
			Instance: Instance{
				ID:          id,
				ShortID:     shortID,
				Name:        spec.Name,
				Kind:        spec.Kind,
				Mode:        ModeForeground,
				Target:      spec.Target,
				ProjectRoot: spec.ProjectRoot,
				WorkDir:     spec.WorkDir(),
				CommandLine: spec.CommandLine,
				Status:      StatusStarting,
				WorkerPID:   os.Getpid(),
				CreatedAt:   now,
				UpdatedAt:   now,
			},
			Endpoint: endpoint,
			Token:    token,
		},
		notify: make(chan struct{}),
	}
	if tracked {
		w.store = st
		w.startIPC()
	}

	stopDone := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			w.requestStop(false, process.DefaultGracePeriod)
		case <-stopDone:
		}
	}()

	w.runLifecycle()
	close(stopDone)

	if tracked {
		w.stopIPC(250 * time.Millisecond)
		process.RemoveEndpoint(endpoint)
		_ = st.removeInstance(id)
	}
	return w.runErr
}

func (m *Manager) findActiveByName(projectRoot, name string) (*Instance, error) {
	states, err := m.store().listStates()
	if err != nil {
		return nil, err
	}
	for _, st := range states {
		if st.IsForeground() {
			continue
		}
		if st.Status.Active() && sameProject(st.ProjectRoot, projectRoot) && st.Name == name {
			inst := st.Instance
			return &inst, nil
		}
	}
	return nil, nil
}

// List returns managed instances filtered by project scope and status ("running", "exited", "all").
func (m *Manager) List(projectRoot string, allProjects bool, statusFilter string) ([]Instance, error) {
	states, err := m.store().listStates()
	if err != nil {
		return nil, err
	}
	filter := strings.ToLower(strings.TrimSpace(statusFilter))
	if filter == "" {
		filter = "all"
	}
	out := make([]Instance, 0, len(states))
	for _, st := range states {
		if !allProjects && projectRoot != "" && !sameProject(st.ProjectRoot, projectRoot) {
			continue
		}
		switch filter {
		case "all":
		case "running", "active":
			if !st.Status.Active() {
				continue
			}
		case "exited", "stopped", "inactive":
			if st.Status.Active() {
				continue
			}
		default:
			if string(st.Status) != filter {
				continue
			}
		}
		out = append(out, st.Instance)
	}
	return out, nil
}

// Get loads the latest reconciled state of a single instance by ID.
func (m *Manager) Get(id string) (Instance, error) {
	st, err := m.store().loadState(id)
	if err != nil {
		if os.IsNotExist(err) {
			return Instance{}, &CodedError{Code: ErrCodeNotFound, Message: fmt.Sprintf("instance %q not found", id), Exit: 1, Cause: err}
		}
		return Instance{}, err
	}
	return st.Instance, nil
}

// Resolve matches exact IDs and short IDs globally. Names and other ID prefixes
// stay project-scoped unless allProjects is set.
func (m *Manager) Resolve(query, projectRoot string, allProjects bool) (Instance, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return Instance{}, &CodedError{Code: ErrCodeNotFound, Message: "instance identifier is required", Exit: 2}
	}
	instances, err := m.List("", true, "all")
	if err != nil {
		return Instance{}, err
	}

	// 1. Exact ID or ShortID match.
	var exactID []Instance
	for _, inst := range instances {
		if inst.ID == q || inst.ShortID == q {
			exactID = append(exactID, inst)
		}
	}
	if len(exactID) == 1 {
		return exactID[0], nil
	}
	if len(exactID) > 1 {
		return Instance{}, ambiguousError(q, exactID)
	}

	// 2. Prefer an exact name, with active instances ahead of historical ones.
	// Keep matches outside the scope only for diagnostics.
	var exactName, activeName, prefixMatches, outside []Instance
	for _, inst := range instances {
		if inst.Name != q && !strings.HasPrefix(inst.ID, q) {
			continue
		}
		if !allProjects && projectRoot != "" && !sameProject(inst.ProjectRoot, projectRoot) {
			outside = append(outside, inst)
			continue
		}
		if inst.Name == q {
			exactName = append(exactName, inst)
			if inst.Status.Active() {
				activeName = append(activeName, inst)
			}
		} else {
			prefixMatches = append(prefixMatches, inst)
		}
	}
	if len(activeName) == 1 {
		return activeName[0], nil
	}
	if len(activeName) > 1 {
		return Instance{}, ambiguousError(q, activeName)
	}
	if len(exactName) == 1 {
		return exactName[0], nil
	}
	if len(exactName) > 1 {
		// Multiple historical non-active records share this name: pick the most recent one
		// only if caller is not ambiguous across projects; otherwise report ambiguity.
		if !allProjects {
			return exactName[0], nil
		}
		return Instance{}, ambiguousError(q, exactName)
	}

	// 3. Unique ID prefix match.
	if len(prefixMatches) == 1 {
		return prefixMatches[0], nil
	}
	if len(prefixMatches) > 1 {
		return Instance{}, ambiguousError(q, prefixMatches)
	}

	message := fmt.Sprintf("instance %q not found", q)
	if len(outside) > 0 {
		message = fmt.Sprintf("instance %q not found in this project but matched in other projects", q)
	}
	return Instance{}, &CodedError{Code: ErrCodeNotFound, Message: message, Exit: 1, Candidates: outside}
}

func ambiguousError(query string, candidates []Instance) error {
	parts := make([]string, 0, len(candidates))
	for _, c := range candidates {
		parts = append(parts, fmt.Sprintf("%s (%s, %s, %q)", c.ID, c.Name, c.Status, c.ProjectRoot))
	}
	return &CodedError{
		Code:       ErrCodeAmbiguous,
		Message:    fmt.Sprintf("instance %q matches multiple instances: %s", query, strings.Join(parts, ", ")),
		Exit:       2,
		Candidates: candidates,
	}
}

// Stop gracefully stops a managed instance via its supervisor worker IPC.
func (m *Manager) Stop(ctx context.Context, inst Instance, timeout time.Duration) (Instance, error) {
	if timeout <= 0 {
		timeout = process.DefaultGracePeriod
	}
	return m.stopOrKill(ctx, inst, false, timeout)
}

// Kill forcefully terminates a managed instance's process tree via its supervisor worker IPC.
func (m *Manager) Kill(ctx context.Context, inst Instance) (Instance, error) {
	return m.stopOrKill(ctx, inst, true, 0)
}

func (m *Manager) stopOrKill(ctx context.Context, inst Instance, force bool, timeout time.Duration) (Instance, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	st, err := m.store().loadState(inst.ID)
	if err != nil {
		if os.IsNotExist(err) && inst.IsForeground() {
			return markForegroundStopped(inst), nil
		}
		return inst, err
	}
	if !st.Status.Active() {
		return st.Instance, nil
	}

	method := "stop"
	rpcTimeout := timeout + 4*time.Second
	if force {
		method = "kill"
		rpcTimeout = 6 * time.Second
	}

	resp, rpcErr := callIPC(ctx, st.Endpoint, ipcRequest{
		Token:     st.Token,
		Method:    method,
		TimeoutMS: timeout.Milliseconds(),
	}, rpcTimeout)
	if rpcErr == nil && resp.OK && resp.Instance != nil && !resp.Instance.Status.Active() {
		return *resp.Instance, nil
	}

	// Poll briefly for state transition in case IPC closed as the worker exited.
	deadline := time.Now().Add(timeout + 2*time.Second)
	for time.Now().Before(deadline) {
		latest, loadErr := m.store().loadState(inst.ID)
		if loadErr != nil && os.IsNotExist(loadErr) && st.IsForeground() {
			return markForegroundStopped(st.Instance), nil
		}
		if loadErr == nil && !latest.Status.Active() {
			return latest.Instance, nil
		}
		select {
		case <-ctx.Done():
			return st.Instance, ctx.Err()
		case <-time.After(50 * time.Millisecond):
		}
	}

	// Fallback: force-kill child/worker if still alive and reconcile.
	if st.ChildPID > 0 && process.IsAlive(st.ChildPID) {
		if p, findErr := os.FindProcess(st.ChildPID); findErr == nil {
			_ = p.Kill()
		}
	}
	if st.WorkerPID > 0 && process.IsAlive(st.WorkerPID) {
		if p, findErr := os.FindProcess(st.WorkerPID); findErr == nil {
			_ = p.Kill()
		}
		time.Sleep(100 * time.Millisecond)
	}
	latest, loadErr := m.store().loadState(inst.ID)
	if loadErr != nil {
		if os.IsNotExist(loadErr) && st.IsForeground() {
			return markForegroundStopped(st.Instance), nil
		}
		return st.Instance, loadErr
	}
	return latest.Instance, nil
}

func markForegroundStopped(inst Instance) Instance {
	now := time.Now().UTC()
	inst.Status = StatusStopped
	if inst.FinishedAt == nil {
		inst.FinishedAt = &now
	}
	inst.UpdatedAt = now
	return inst
}

// Restart stops an instance (if active) and starts a new instance from its persisted spec.json.
func (m *Manager) Restart(ctx context.Context, inst Instance, opts StartOptions) (Instance, error) {
	if inst.IsForeground() {
		return Instance{}, &CodedError{
			Code:    ErrCodeStartFailed,
			Message: fmt.Sprintf("cannot restart foreground instance %q (%s); start with --detach to manage restarts", inst.Name, inst.ShortID),
			Exit:    2,
		}
	}
	spec, err := m.store().loadSpec(inst.ID)
	if err != nil {
		return Instance{}, &CodedError{
			Code:    ErrCodeStartFailed,
			Message: fmt.Sprintf("cannot restart instance %q (%s): launch spec unavailable: %v", inst.Name, inst.ShortID, err),
			Exit:    1,
			Cause:   err,
		}
	}
	if inst.Status.Active() {
		if _, err := m.Stop(ctx, inst, process.DefaultGracePeriod); err != nil {
			return Instance{}, err
		}
	}
	opts.Replace = true
	return m.Start(ctx, spec, opts)
}

// Prune removes non-active instance records and logs in the target scope.
func (m *Manager) Prune(projectRoot string, allProjects bool) ([]Instance, error) {
	states, err := m.store().listStates()
	if err != nil {
		return nil, err
	}
	var removed []Instance
	for _, st := range states {
		if st.Status.Active() {
			continue
		}
		if !allProjects && projectRoot != "" && !sameProject(st.ProjectRoot, projectRoot) {
			continue
		}
		if err := m.store().removeInstance(st.ID); err != nil {
			return removed, err
		}
		if st.Endpoint != "" {
			process.RemoveEndpoint(st.Endpoint)
		}
		removed = append(removed, st.Instance)
	}
	return removed, nil
}

func callIPC(ctx context.Context, endpoint string, req ipcRequest, timeout time.Duration) (ipcResponse, error) {
	var resp ipcResponse
	if endpoint == "" {
		return resp, errors.New("missing IPC endpoint")
	}
	callCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	conn, err := process.DialLocal(callCtx, endpoint)
	if err != nil {
		return resp, err
	}
	defer conn.Close()

	if deadline, ok := callCtx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return resp, err
	}
	payload = append(payload, '\n')
	if _, err := conn.Write(payload); err != nil {
		return resp, err
	}
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 4096), 256*1024)
	if !scanner.Scan() {
		if err := scanner.Err(); err != nil {
			return resp, err
		}
		return resp, io.EOF
	}
	if err := json.Unmarshal(scanner.Bytes(), &resp); err != nil {
		return resp, err
	}
	if !resp.OK && resp.Error != "" {
		return resp, errors.New(resp.Error)
	}
	return resp, nil
}

func randomHex(nBytes int) string {
	b := make([]byte, nBytes)
	if _, err := rand.Read(b); err != nil {
		// Fallback to timestamp entropy if crypto/rand ever fails.
		now := time.Now().UnixNano()
		for i := range b {
			b[i] = byte(now >> uint((i%8)*8))
		}
	}
	return hex.EncodeToString(b)
}
