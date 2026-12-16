//go:build !windows

package process

import (
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

// Handle tracks a running managed child process on Unix platforms.
type Handle struct {
	cmd      *exec.Cmd
	pid      int
	isolated bool

	waitOnce sync.Once
	waitCh   chan struct{}
	waitErr  error
}

func startManaged(cmd *exec.Cmd, opts ExecOptions) (*Handle, error) {
	isolated := opts.IsolatePgid || !IsTerminalFile(cmd.Stdin)
	if isolated {
		if cmd.SysProcAttr == nil {
			cmd.SysProcAttr = &syscall.SysProcAttr{}
		}
		cmd.SysProcAttr.Setpgid = true
	}

	h := &Handle{
		cmd:      cmd,
		isolated: isolated,
		waitCh:   make(chan struct{}),
	}

	// Override Go's default CommandContext cancel (which SIGKILLs only the direct child)
	// so context cancellation delivers graceful SIGTERM to the process group first.
	// Only set Cancel when cmd was constructed with exec.CommandContext (Cancel != nil).
	grace := opts.grace()
	if cmd.Cancel != nil {
		cmd.Cancel = func() error {
			if cmd.Process == nil {
				return nil
			}
			return signalUnixTree(cmd.Process.Pid, isolated, syscall.SIGTERM)
		}
		if cmd.WaitDelay == 0 {
			cmd.WaitDelay = grace + 2*time.Second
		}
	}

	if err := cmd.Start(); err != nil {
		return nil, err
	}
	h.pid = cmd.Process.Pid
	go h.reap()
	return h, nil
}

func (h *Handle) reap() {
	h.waitOnce.Do(func() {
		h.waitErr = h.cmd.Wait()
		close(h.waitCh)
	})
}

// PID returns the direct child process ID.
func (h *Handle) PID() int {
	if h == nil {
		return 0
	}
	return h.pid
}

// Wait blocks until the direct child process exits and returns its wait error.
func (h *Handle) Wait() error {
	<-h.waitCh
	return h.waitErr
}

// Terminate sends SIGTERM to the managed process (or process group), waits up
// to grace for exit, and falls back to SIGKILL if still running.
func (h *Handle) Terminate(grace time.Duration) error {
	if h == nil || h.pid <= 0 {
		return nil
	}
	if grace <= 0 {
		grace = DefaultGracePeriod
	}
	select {
	case <-h.waitCh:
		if h.isolated {
			_ = signalUnixTree(h.pid, true, syscall.SIGKILL)
		}
		return nil
	default:
	}

	var descendants []int
	if !h.isolated {
		descendants = unixDescendants(h.pid)
	}
	_ = signalUnixTargets(h.pid, h.isolated, descendants, syscall.SIGTERM)
	timer := time.NewTimer(grace)
	defer timer.Stop()

	select {
	case <-h.waitCh:
		if h.isolated {
			// Ensure any remaining background descendants in the group are also stopped.
			_ = signalUnixTree(h.pid, true, syscall.SIGTERM)
		}
		return nil
	case <-timer.C:
		err := h.Kill()
		if !h.isolated {
			signalPIDs(descendants, syscall.SIGKILL)
		}
		return err
	}
}

// Kill immediately sends SIGKILL to the managed process (or process group).
func (h *Handle) Kill() error {
	if h == nil || h.pid <= 0 {
		return nil
	}
	var descendants []int
	if !h.isolated {
		descendants = unixDescendants(h.pid)
	}
	return signalUnixTargets(h.pid, h.isolated, descendants, syscall.SIGKILL)
}

// Close releases platform resources held by the handle.
func (h *Handle) Close() {}

func signalUnixTree(pid int, isolated bool, sig syscall.Signal) error {
	var descendants []int
	if !isolated {
		descendants = unixDescendants(pid)
	}
	return signalUnixTargets(pid, isolated, descendants, sig)
}

func signalUnixTargets(pid int, isolated bool, descendants []int, sig syscall.Signal) error {
	if pid <= 0 {
		return nil
	}
	target := pid
	if isolated {
		target = -pid
	}
	err := syscall.Kill(target, sig)
	if errors.Is(err, syscall.ESRCH) {
		err = nil
	}
	if !isolated {
		signalPIDs(descendants, sig)
	}
	return err
}

func signalPIDs(pids []int, sig syscall.Signal) {
	self := os.Getpid()
	for i := len(pids) - 1; i >= 0; i-- {
		pid := pids[i]
		if pid <= 0 || pid == self {
			continue
		}
		_ = syscall.Kill(pid, sig)
	}
}

func unixDescendants(rootPID int) []int {
	if rootPID <= 0 {
		return nil
	}
	out, err := exec.Command("ps", "-eo", "pid=,ppid=").Output()
	if err != nil {
		return nil
	}
	children := make(map[int][]int)
	for _, line := range strings.Split(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		pid, err1 := strconv.Atoi(fields[0])
		ppid, err2 := strconv.Atoi(fields[1])
		if err1 != nil || err2 != nil || pid <= 0 {
			continue
		}
		children[ppid] = append(children[ppid], pid)
	}
	var result []int
	seen := map[int]bool{rootPID: true}
	queue := []int{rootPID}
	for len(queue) > 0 {
		curr := queue[0]
		queue = queue[1:]
		for _, child := range children[curr] {
			if seen[child] {
				continue
			}
			seen[child] = true
			result = append(result, child)
			queue = append(queue, child)
		}
	}
	return result
}

// ConfigureDetached configures cmd to run in a detached session without a controlling terminal.
func ConfigureDetached(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.Setsid = true
}

// IsAlive reports whether a process with the given PID is currently alive and not a zombie.
func IsAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	if err := syscall.Kill(pid, 0); err != nil {
		return false
	}
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
		if err == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(line, "State:") && strings.Contains(line, "Z") {
					return false
				}
			}
		}
	}
	return true
}
