//go:build windows

package mcpclient

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"github.com/Microsoft/go-winio"
	"golang.org/x/sys/windows"
)

func envKey(k string) string { return strings.ToUpper(k) }
func stateRemovalPending(err error) bool {
	return os.IsPermission(err) || errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_DELETE_PENDING)
}
func userSID() (string, error) {
	u, e := windows.GetCurrentProcessToken().GetTokenUser()
	if e != nil {
		return "", e
	}
	return u.User.Sid.String(), nil
}
func protectDir(path string) error {
	s, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !s.IsDir() || s.Mode()&os.ModeSymlink != 0 {
		return errors.New("runtime path must be a directory")
	}
	sid, e := userSID()
	if e != nil {
		return e
	}
	sd, e := windows.SecurityDescriptorFromString("D:P(A;OICI;FA;;;" + sid + ")")
	if e != nil {
		return e
	}
	acl, _, e := sd.DACL()
	if e != nil {
		return e
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}
func endpoint(dir, key string) string {
	sid, _ := userSID()
	return `\\.\pipe\tavi-mcp-` + digest([]string{dir, sid, key})[:40]
}
func listenLocal(path string) (net.Listener, error) {
	sid, e := userSID()
	if e != nil {
		return nil, e
	}
	return winio.ListenPipe(path, &winio.PipeConfig{SecurityDescriptor: "D:P(A;;GA;;;" + sid + ")", InputBufferSize: 65536, OutputBufferSize: 65536})
}
func dialLocal(ctx context.Context, path string) (net.Conn, error) {
	return winio.DialPipeContext(ctx, path)
}
func removeEndpoint(string) {}
func lockFile(f *os.File) (bool, error) {
	e := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK|windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{})
	if errors.Is(e, windows.ERROR_LOCK_VIOLATION) {
		return false, nil
	}
	return e == nil, e
}
func unlockFile(f *os.File) {
	windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, &windows.Overlapped{})
}
func configureWorker(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NEW_PROCESS_GROUP | windows.DETACHED_PROCESS}
}
func commandFor(r Resolved) (*exec.Cmd, error) {
	command := r.Server.Command
	// LookPath uses this process environment; resolve against the configured PATH.
	if !strings.ContainsAny(command, `/\`) {
		pathValue := os.Getenv("PATH")
		for _, v := range r.Environment {
			if strings.HasPrefix(v, "PATH=") {
				pathValue = v[5:]
			}
		}
		found := ""
		for _, dir := range filepath.SplitList(pathValue) {
			for _, suffix := range []string{"", ".exe", ".com", ".cmd", ".bat"} {
				if !filepath.IsAbs(dir) {
					dir = filepath.Join(r.Server.Cwd, dir)
				}
				candidate := filepath.Join(dir, command+suffix)
				if st, e := os.Stat(candidate); e == nil && !st.IsDir() {
					found = candidate
					break
				}
			}
			if found != "" {
				break
			}
		}
		if found != "" {
			command = found
		}
	}
	ext := strings.ToLower(filepath.Ext(command))
	if ext != ".cmd" && ext != ".bat" {
		return exec.Command(command, r.Server.Args...), nil
	}
	// cmd.exe cannot safely pass these without expanding or interpreting them.
	// Fail closed instead of silently corrupting arguments or executing shell syntax.
	quoted := make([]string, 0, len(r.Server.Args)+1)
	for _, arg := range append([]string{command}, r.Server.Args...) {
		if strings.ContainsAny(arg, "\"%\r\n") {
			return nil, failure("UNSAFE_BATCH_ARGUMENT", "batch launch cannot preserve quote, percent or newline; configure node/python executable directly", 2)
		}
		quoted = append(quoted, `"`+arg+`"`)
	}
	shell := os.Getenv("COMSPEC")
	if shell == "" {
		shell = filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	}
	c := exec.Command(shell)
	c.SysProcAttr = &syscall.SysProcAttr{CmdLine: syscall.EscapeArg(shell) + ` /d /v:off /s /c "` + strings.Join(quoted, " ") + `"`}
	return c, nil
}
func startOwned(c *exec.Cmd) (func(), error) {
	job, e := windows.CreateJobObject(nil, nil)
	if e != nil {
		return nil, e
	}
	limits := windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION{}
	limits.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	if _, e = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), uint32(unsafe.Sizeof(limits))); e != nil {
		windows.CloseHandle(job)
		return nil, e
	}
	if c.SysProcAttr == nil {
		c.SysProcAttr = &syscall.SysProcAttr{}
	}
	c.SysProcAttr.HideWindow = true
	c.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
	if e = c.Start(); e != nil {
		windows.CloseHandle(job)
		return nil, e
	}
	var once sync.Once
	cleanup := func() { once.Do(func() { windows.CloseHandle(job) }) }
	fail := func(err error) (func(), error) { c.Process.Kill(); cleanup(); c.Wait(); return nil, err }
	h, e := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(c.Process.Pid))
	if e != nil {
		return fail(e)
	}
	e = windows.AssignProcessToJobObject(job, h)
	windows.CloseHandle(h)
	if e != nil {
		return fail(e)
	}
	snap, e := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if e != nil {
		return fail(e)
	}
	defer windows.CloseHandle(snap)
	entry := windows.ThreadEntry32{Size: uint32(unsafe.Sizeof(windows.ThreadEntry32{}))}
	for e = windows.Thread32First(snap, &entry); e == nil; e = windows.Thread32Next(snap, &entry) {
		if entry.OwnerProcessID == uint32(c.Process.Pid) {
			thread, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, entry.ThreadID)
			if err != nil {
				return fail(err)
			}
			_, err = windows.ResumeThread(thread)
			windows.CloseHandle(thread)
			if err != nil {
				return fail(err)
			}
			return cleanup, nil
		}
	}
	return fail(fmt.Errorf("cannot resume owned server process"))
}

func processAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	h, e := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	if e != nil {
		return false
	}
	defer windows.CloseHandle(h)
	var code uint32
	return windows.GetExitCodeProcess(h, &code) == nil && code == 259
}

func interruptWorker(c *exec.Cmd) { c.Process.Kill() }

func runtimeBase() string { return os.TempDir() }

func defaultRuntimeBase() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if filepath.IsAbs(dir) {
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			return dir
		}
	}
	return runtimeBase()
}
