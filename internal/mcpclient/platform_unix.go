//go:build !windows

package mcpclient

import (
	"context"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

func envKey(k string) string             { return k }
func stateRemovalPending(err error) bool { return os.IsPermission(err) }
func protectDir(path string) error {
	s, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !s.IsDir() || s.Mode()&os.ModeSymlink != 0 {
		return errors.New("runtime path must be a directory")
	}
	if st, ok := s.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return errors.New("runtime directory is not owned by current user")
	}
	return os.Chmod(path, 0700)
}
func endpoint(dir, key string) string               { return dir + "/" + key[:24] + ".sock" }
func listenLocal(path string) (net.Listener, error) { return net.Listen("unix", path) }
func dialLocal(ctx context.Context, path string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", path)
}
func removeEndpoint(path string) { os.Remove(path) }
func lockFile(f *os.File) (bool, error) {
	e := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
	if errors.Is(e, syscall.EWOULDBLOCK) {
		return false, nil
	}
	return e == nil, e
}
func unlockFile(f *os.File)       { syscall.Flock(int(f.Fd()), syscall.LOCK_UN) }
func configureWorker(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Setsid: true} }
func commandFor(r Resolved) (*exec.Cmd, error) {
	command := r.Server.Command
	if !strings.ContainsAny(command, "/\\") {
		search := os.Getenv("PATH")
		for _, entry := range r.Environment {
			if strings.HasPrefix(entry, "PATH=") {
				search = entry[5:]
			}
		}
		found := ""
		for _, dir := range filepath.SplitList(search) {
			if !filepath.IsAbs(dir) {
				dir = filepath.Join(r.Server.Cwd, dir)
			}
			candidate := filepath.Join(dir, command)
			if st, e := os.Stat(candidate); e == nil && !st.IsDir() && st.Mode()&0111 != 0 {
				found = candidate
				break
			}
		}
		if found == "" {
			return nil, failure("SERVER_START_FAILED", "configured command was not found in the server PATH", 3)
		}
		command = found
	}
	return exec.Command(command, r.Server.Args...), nil
}
func startOwned(c *exec.Cmd) (func(), error) {
	c.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if e := c.Start(); e != nil {
		return nil, e
	}
	var once sync.Once
	return func() { once.Do(func() { _ = syscall.Kill(-c.Process.Pid, syscall.SIGKILL) }) }, nil
}

func processAlive(pid int) bool {
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		return false
	}
	if runtime.GOOS == "linux" {
		data, e := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/status")
		if e == nil {
			for _, line := range strings.Split(string(data), "\n") {
				if strings.HasPrefix(line, "State:") && strings.Contains(line, "Z") {
					return false
				}
			}
		}
	}
	return true
}
func interruptWorker(c *exec.Cmd) { c.Process.Signal(syscall.SIGTERM) }

func runtimeBase() string {
	if runtime.GOOS == "darwin" {
		return "/tmp"
	}
	return os.TempDir()
}

func defaultRuntimeBase() string {
	dir := os.Getenv("XDG_RUNTIME_DIR")
	if filepath.IsAbs(dir) {
		if info, err := os.Stat(dir); err == nil && info.IsDir() && info.Mode().Perm() == 0o700 {
			if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) == os.Getuid() {
				return dir
			}
		}
	}
	return runtimeBase()
}
