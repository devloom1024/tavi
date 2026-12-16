package runproc

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"slices"
	"sync"
	"syscall"
	"time"

	"tavi/internal/javarun"
	"tavi/internal/process"
)

type ipcRequest struct {
	Token     string `json:"token"`
	Method    string `json:"method"`
	TimeoutMS int64  `json:"timeout_ms,omitempty"`
}

type ipcResponse struct {
	OK       bool      `json:"ok"`
	Instance *Instance `json:"instance,omitempty"`
	Error    string    `json:"error,omitempty"`
}

type workerRuntime struct {
	bootstrap workerBootstrap
	store     store
	mode      Mode
	fgIO      ForegroundIO
	logs      *RotatingWriter
	listener  net.Listener
	ipcWG     sync.WaitGroup

	mu           sync.Mutex
	state        diskState
	notify       chan struct{}
	stopReason   bool
	buildCancel  context.CancelFunc
	activeHandle *process.Handle
	runErr       error
}

// RunWorker executes the hidden `tavi __run_worker` supervisor process.
func RunWorker(ctx context.Context, stdin io.Reader) error {
	raw, err := io.ReadAll(stdin)
	if err != nil {
		return fmt.Errorf("read worker bootstrap: %w", err)
	}
	var boot workerBootstrap
	if err := json.Unmarshal(raw, &boot); err != nil {
		return fmt.Errorf("decode worker bootstrap: %w", err)
	}
	if boot.ID == "" || boot.StateDir == "" || boot.Endpoint == "" {
		return errors.New("incomplete worker bootstrap payload")
	}

	st := store{stateDir: boot.StateDir}
	logPath := st.logPath(boot.ID)
	logWriter, err := NewRotatingWriter(logPath, DefaultMaxLogBytes)
	if err != nil {
		return fmt.Errorf("open log writer: %w", err)
	}
	defer logWriter.Close()

	failEarly := func(cause error) error {
		_, _ = fmt.Fprintf(logWriter, "[tavi] supervisor startup error: %v\n", cause)
		now := time.Now().UTC()
		code := 1
		failed := diskState{
			Instance: Instance{
				ID:          boot.ID,
				ShortID:     shortIDOf(boot.ID),
				Name:        boot.Spec.Name,
				Kind:        boot.Spec.Kind,
				Mode:        ModeBackground,
				Target:      boot.Spec.Target,
				ProjectRoot: boot.Spec.ProjectRoot,
				WorkDir:     boot.Spec.WorkDir(),
				CommandLine: boot.Spec.CommandLine,
				Status:      StatusFailed,
				WorkerPID:   os.Getpid(),
				ExitCode:    &code,
				Error:       cause.Error(),
				LogPath:     logPath,
				CreatedAt:   now,
				FinishedAt:  &now,
				UpdatedAt:   now,
			},
			Endpoint: boot.Endpoint,
			Token:    boot.Token,
		}
		if existing, loadErr := st.loadState(boot.ID); loadErr == nil && !existing.CreatedAt.IsZero() {
			failed.CreatedAt = existing.CreatedAt
		}
		_ = st.saveState(failed)
		return cause
	}

	if err := process.ProtectDir(boot.RuntimeDir); err != nil {
		return failEarly(fmt.Errorf("prepare runtime dir: %w", err))
	}

	ln, err := process.ListenLocal(boot.Endpoint)
	if err != nil {
		return failEarly(fmt.Errorf("listen ipc: %w", err))
	}
	defer func() {
		_ = ln.Close()
		process.RemoveEndpoint(boot.Endpoint)
	}()

	now := time.Now().UTC()
	initial := diskState{
		Instance: Instance{
			ID:          boot.ID,
			ShortID:     shortIDOf(boot.ID),
			Name:        boot.Spec.Name,
			Kind:        boot.Spec.Kind,
			Mode:        ModeBackground,
			Target:      boot.Spec.Target,
			ProjectRoot: boot.Spec.ProjectRoot,
			WorkDir:     boot.Spec.WorkDir(),
			CommandLine: boot.Spec.CommandLine,
			Status:      StatusStarting,
			WorkerPID:   os.Getpid(),
			LogPath:     logPath,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		Endpoint: boot.Endpoint,
		Token:    boot.Token,
	}
	if existing, loadErr := st.loadState(boot.ID); loadErr == nil && !existing.CreatedAt.IsZero() {
		initial.CreatedAt = existing.CreatedAt
	}
	if err := st.saveState(initial); err != nil {
		return fmt.Errorf("persist initial state: %w", err)
	}

	w := &workerRuntime{
		bootstrap: boot,
		store:     st,
		mode:      ModeBackground,
		logs:      logWriter,
		listener:  ln,
		state:     initial,
		notify:    make(chan struct{}),
	}

	sigCtx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stopSignals()

	go func() {
		<-sigCtx.Done()
		w.requestStop(false, process.DefaultGracePeriod)
	}()

	w.startIPC()

	w.runLifecycle()
	// Close the log file before the IPC drain sleep so Windows callers (e.g. prune right after stop)
	// do not encounter sharing violations on output.log.
	_ = logWriter.Close()

	// Brief drain window so any in-flight IPC stop/wait response flushes cleanly before closing listener.
	time.Sleep(150 * time.Millisecond)
	w.stopIPC(150 * time.Millisecond)
	return nil
}

func (w *workerRuntime) updateState(fn func(*diskState)) Instance {
	w.mu.Lock()
	fn(&w.state)
	w.state.UpdatedAt = time.Now().UTC()
	snapshot := w.state
	if w.store.stateDir != "" && snapshot.ID != "" {
		_ = w.store.saveState(snapshot)
	}
	close(w.notify)
	w.notify = make(chan struct{})
	w.mu.Unlock()
	return snapshot.Instance
}

func (w *workerRuntime) currentSnapshot() (Instance, <-chan struct{}) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.state.Instance, w.notify
}

func (w *workerRuntime) runLifecycle() {
	spec := w.bootstrap.Spec
	switch spec.Kind {
	case KindCmd:
		w.runCmd(spec.Cmd)
	case KindJava:
		w.runJava(spec.Java)
	default:
		w.finishWithError(fmt.Errorf("unsupported launch kind %q", spec.Kind))
	}
}

func (w *workerRuntime) runCmd(spec *CmdLaunchSpec) {
	if spec == nil {
		w.finishWithError(errors.New("missing command launch specification"))
		return
	}
	cmd, _, err := process.ForegroundCommand(context.Background(), spec.WorkDir, spec.Executable, spec.Args)
	if err != nil {
		w.finishWithError(err)
		return
	}
	if len(spec.Env) > 0 {
		cmd.Env = cmd.Environ()
		for _, key := range slices.Sorted(maps.Keys(spec.Env)) {
			cmd.Env = append(cmd.Env, key+"="+spec.Env[key])
		}
	}
	w.runManagedChild(cmd)
}

func (w *workerRuntime) runJava(spec *JavaLaunchSpec) {
	if spec == nil {
		w.finishWithError(errors.New("missing Java launch specification"))
		return
	}

	launchSpec := javarun.LaunchSpec{
		JavaCmd:     spec.JavaCmd,
		JavaHome:    spec.JavaHome,
		JavaVersion: spec.JavaVersion,
		WorkDir:     spec.WorkDir,
		JVMArgs:     append([]string(nil), spec.JVMArgs...),
		Entry:       spec.Entry,
		ProgramArgs: append([]string(nil), spec.ProgramArgs...),
		Shorten:     spec.Shorten,
	}

	if spec.Mode == "maven" {
		if spec.MavenBuild == nil {
			w.finishWithError(errors.New("missing Maven build specification"))
			return
		}
		buildCtx, cancel := context.WithCancel(context.Background())
		w.mu.Lock()
		if w.stopReason {
			w.mu.Unlock()
			cancel()
			w.finishStopped(nil)
			return
		}
		w.buildCancel = cancel
		w.mu.Unlock()

		w.updateState(func(st *diskState) {
			st.Status = StatusBuilding
		})

		buildCmd := exec.CommandContext(buildCtx, spec.MavenBuild.Executable, spec.MavenBuild.Args...)
		buildCmd.Dir = spec.MavenBuild.Dir
		if len(spec.MavenBuild.Env) > 0 {
			buildCmd.Env = append([]string(nil), spec.MavenBuild.Env...)
		}

		var buildOut io.Writer = w.logs
		if w.mode == ModeForeground {
			buildOut = w.fgIO.Stderr
		}
		classpath, err := javarun.MavenClasspathContext(buildCtx, buildCmd, spec.MavenModule, buildOut)

		w.mu.Lock()
		w.buildCancel = nil
		stopped := w.stopReason
		w.mu.Unlock()
		cancel()

		if stopped {
			if err != nil {
				w.runErr = err
			} else {
				w.runErr = context.Canceled
			}
			w.finishStopped(exitCodePtr(err))
			return
		}
		if err != nil {
			w.finishWithError(err)
			return
		}
		launchSpec.Classpath = classpath
	}

	prepared, err := javarun.PrepareLaunch(context.Background(), launchSpec)
	if err != nil {
		w.finishWithError(err)
		return
	}
	defer prepared.Cleanup()

	cmd := exec.Command(spec.JavaCmd, prepared.Args...)
	cmd.Dir = spec.WorkDir
	w.runManagedChild(cmd)
}

func (w *workerRuntime) runManagedChild(cmd *exec.Cmd) {
	execOpts := process.ExecOptions{
		IsolatePgid: true,
		HideWindow:  true,
	}
	if w.mode == ModeForeground {
		cmd.Stdin = w.fgIO.Stdin
		cmd.Stdout = w.fgIO.Stdout
		cmd.Stderr = w.fgIO.Stderr
		execOpts = process.ExecOptions{}
	} else {
		cmd.Stdin = nil
		cmd.Stdout = w.logs
		cmd.Stderr = w.logs
	}

	w.mu.Lock()
	if w.stopReason {
		w.mu.Unlock()
		w.runErr = context.Canceled
		w.finishStopped(nil)
		return
	}
	w.mu.Unlock()

	handle, err := process.StartManaged(cmd, execOpts)
	if err != nil {
		w.finishWithError(err)
		return
	}
	defer handle.Close()

	w.mu.Lock()
	w.activeHandle = handle
	alreadyStopping := w.stopReason
	w.mu.Unlock()

	started := time.Now().UTC()
	w.updateState(func(st *diskState) {
		if !alreadyStopping {
			st.Status = StatusRunning
		}
		st.ChildPID = handle.PID()
		st.StartedAt = &started
	})

	if alreadyStopping {
		_ = handle.Terminate(process.DefaultGracePeriod)
	}

	waitErr := handle.Wait()

	w.mu.Lock()
	w.activeHandle = nil
	stopped := w.stopReason
	w.mu.Unlock()

	code := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if process.AsExitError(waitErr, &exitErr) {
			code = exitErr.ExitCode()
			w.runErr = process.ExitCodeError{Code: code, Err: waitErr}
		} else {
			code = 1
			w.runErr = waitErr
		}
	}

	if stopped {
		w.finishStopped(&code)
		return
	}

	if w.logs != nil {
		_ = w.logs.Close()
	}
	finished := time.Now().UTC()
	w.updateState(func(st *diskState) {
		st.ExitCode = &code
		st.FinishedAt = &finished
		if waitErr == nil {
			st.Status = StatusExited
		} else {
			st.Status = StatusFailed
			st.Error = waitErr.Error()
		}
	})
}

func (w *workerRuntime) finishWithError(err error) {
	w.runErr = err
	if w.logs != nil {
		_, _ = fmt.Fprintf(w.logs, "[tavi] error: %v\n", err)
		_ = w.logs.Close()
	}
	code := 1
	var coded interface{ ExitCode() int }
	if errors.As(err, &coded) {
		code = coded.ExitCode()
	}
	finished := time.Now().UTC()
	w.updateState(func(st *diskState) {
		st.Status = StatusFailed
		st.ExitCode = &code
		st.Error = err.Error()
		st.FinishedAt = &finished
	})
}

func (w *workerRuntime) finishStopped(code *int) {
	if w.logs != nil {
		_ = w.logs.Close()
	}
	finished := time.Now().UTC()
	w.updateState(func(st *diskState) {
		st.Status = StatusStopped
		if code != nil {
			st.ExitCode = code
		}
		st.FinishedAt = &finished
	})
}

func (w *workerRuntime) requestStop(force bool, grace time.Duration) {
	w.mu.Lock()
	w.stopReason = true
	cancel := w.buildCancel
	handle := w.activeHandle
	active := w.state.Status.Active()
	w.mu.Unlock()

	if !active {
		return
	}
	w.updateState(func(st *diskState) {
		if st.Status.Active() {
			st.Status = StatusStopping
		}
	})
	if cancel != nil {
		cancel()
	}
	if handle != nil {
		go func() {
			if force {
				_ = handle.Kill()
			} else {
				_ = handle.Terminate(grace)
			}
		}()
	}
}

func (w *workerRuntime) waitFor(timeout time.Duration, pred func(Instance) bool) Instance {
	var timer <-chan time.Time
	if timeout > 0 {
		t := time.NewTimer(timeout)
		defer t.Stop()
		timer = t.C
	}
	for {
		inst, ch := w.currentSnapshot()
		if pred(inst) {
			return inst
		}
		select {
		case <-ch:
		case <-timer:
			inst, _ := w.currentSnapshot()
			return inst
		}
	}
}

func (w *workerRuntime) startIPC() {
	if w.listener == nil {
		return
	}
	w.ipcWG.Add(1)
	go func() {
		defer w.ipcWG.Done()
		w.serveIPC()
	}()
}

func (w *workerRuntime) stopIPC(drain time.Duration) {
	if w.listener == nil {
		return
	}
	_ = w.listener.Close()
	done := make(chan struct{})
	go func() {
		w.ipcWG.Wait()
		close(done)
	}()
	if drain <= 0 {
		<-done
		return
	}
	select {
	case <-done:
	case <-time.After(drain):
	}
}

func (w *workerRuntime) serveIPC() {
	for {
		conn, err := w.listener.Accept()
		if err != nil {
			return
		}
		w.ipcWG.Add(1)
		go func(c net.Conn) {
			defer w.ipcWG.Done()
			w.handleConn(c)
		}(conn)
	}
}

func (w *workerRuntime) handleConn(conn net.Conn) {
	defer conn.Close()
	_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	scanner := bufio.NewScanner(conn)
	scanner.Buffer(make([]byte, 0, 4096), 64*1024)
	if !scanner.Scan() {
		return
	}
	_ = conn.SetReadDeadline(time.Time{})

	var req ipcRequest
	if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
		writeIPCResponse(conn, ipcResponse{OK: false, Error: "invalid request"})
		return
	}
	if req.Token != w.bootstrap.Token {
		writeIPCResponse(conn, ipcResponse{OK: false, Error: "unauthorized"})
		return
	}

	switch req.Method {
	case "status":
		inst, _ := w.currentSnapshot()
		writeIPCResponse(conn, ipcResponse{OK: true, Instance: &inst})

	case "wait_running":
		timeout := time.Duration(req.TimeoutMS) * time.Millisecond
		if timeout <= 0 {
			timeout = 30 * time.Second
		}
		inst := w.waitFor(timeout, func(i Instance) bool {
			return i.Status == StatusRunning || !i.Status.Active()
		})
		writeIPCResponse(conn, ipcResponse{OK: true, Instance: &inst})

	case "stop":
		grace := time.Duration(req.TimeoutMS) * time.Millisecond
		if grace <= 0 {
			grace = process.DefaultGracePeriod
		}
		w.requestStop(false, grace)
		inst := w.waitFor(grace+3*time.Second, func(i Instance) bool {
			return !i.Status.Active()
		})
		writeIPCResponse(conn, ipcResponse{OK: true, Instance: &inst})

	case "kill":
		w.requestStop(true, 0)
		inst := w.waitFor(5*time.Second, func(i Instance) bool {
			return !i.Status.Active()
		})
		writeIPCResponse(conn, ipcResponse{OK: true, Instance: &inst})

	default:
		writeIPCResponse(conn, ipcResponse{OK: false, Error: "unknown method"})
	}
}

func writeIPCResponse(conn net.Conn, resp ipcResponse) {
	data, err := json.Marshal(resp)
	if err != nil {
		return
	}
	data = append(data, '\n')
	_ = conn.SetWriteDeadline(time.Now().Add(2 * time.Second))
	_, _ = conn.Write(data)
}

func exitCodePtr(err error) *int {
	if err == nil {
		return nil
	}
	var coded interface{ ExitCode() int }
	if errors.As(err, &coded) {
		c := coded.ExitCode()
		return &c
	}
	var exitErr *exec.ExitError
	if process.AsExitError(err, &exitErr) {
		c := exitErr.ExitCode()
		return &c
	}
	return nil
}
