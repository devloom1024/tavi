//go:build windows

package process

import (
	"fmt"
	"os/exec"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Handle tracks a running managed child process backed by a Windows Job Object.
type Handle struct {
	cmd *exec.Cmd
	pid int

	mu       sync.Mutex
	job      windows.Handle
	waitOnce sync.Once
	waitCh   chan struct{}
	waitErr  error
}

func startManaged(cmd *exec.Cmd, opts ExecOptions) (*Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return nil, err
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&limits)),
		uint32(unsafe.Sizeof(limits)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}

	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	if opts.HideWindow {
		cmd.SysProcAttr.HideWindow = true
	}
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED

	h := &Handle{
		cmd:    cmd,
		job:    job,
		waitCh: make(chan struct{}),
	}

	if cmd.Cancel != nil {
		cmd.Cancel = func() error {
			return h.Kill()
		}
	}

	if err = cmd.Start(); err != nil {
		h.Close()
		return nil, err
	}
	h.pid = cmd.Process.Pid

	fail := func(cause error) (*Handle, error) {
		_ = cmd.Process.Kill()
		h.Close()
		_ = cmd.Wait()
		return nil, cause
	}

	procHandle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(h.pid))
	if err != nil {
		return fail(err)
	}
	err = windows.AssignProcessToJobObject(job, procHandle)
	_ = windows.CloseHandle(procHandle)
	if err != nil {
		return fail(err)
	}

	if err = resumePrimaryThread(uint32(h.pid)); err != nil {
		return fail(err)
	}

	go h.reap()
	return h, nil
}

func resumePrimaryThread(pid uint32) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)

	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for err = windows.Thread32First(snap, &entry); err == nil; err = windows.Thread32Next(snap, &entry) {
		if entry.OwnerProcessID == pid {
			thread, openErr := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
			if openErr != nil {
				return openErr
			}
			_, resumeErr := windows.ResumeThread(thread)
			_ = windows.CloseHandle(thread)
			return resumeErr
		}
	}
	return fmt.Errorf("cannot resume managed process %d", pid)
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

// Terminate stops the managed process tree on Windows via the owning Job Object.
func (h *Handle) Terminate(grace time.Duration) error {
	if h == nil {
		return nil
	}
	select {
	case <-h.waitCh:
		return h.Kill()
	default:
	}
	return h.Kill()
}

// Kill immediately terminates every process assigned to the Job Object.
func (h *Handle) Kill() error {
	if h == nil {
		return nil
	}
	h.mu.Lock()
	job := h.job
	h.job = 0
	h.mu.Unlock()
	if job == 0 {
		return nil
	}
	err := windows.TerminateJobObject(job, 1)
	_ = windows.CloseHandle(job)
	return err
}

// Close closes the Job Object handle if it has not already been closed.
func (h *Handle) Close() {
	if h == nil {
		return
	}
	h.mu.Lock()
	job := h.job
	h.job = 0
	h.mu.Unlock()
	if job != 0 {
		_ = windows.CloseHandle(job)
	}
}

// ConfigureDetached configures cmd to run detached without inheriting or showing a console window.
func ConfigureDetached(cmd *exec.Cmd) {
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS
}

// IsAlive reports whether a process with the given PID is still active.
func IsAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if err != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	return windows.GetExitCodeProcess(h, &code) == nil && code == 259
}
