//go:build !windows

package process

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"syscall"
	"time"
)

// DefaultRuntimeDir returns a short, user-scoped directory suitable for Unix domain sockets.
func DefaultRuntimeDir(subdir string) string {
	if dir := os.Getenv("XDG_RUNTIME_DIR"); filepath.IsAbs(dir) {
		if info, err := os.Stat(dir); err == nil && info.IsDir() && info.Mode().Perm() == 0o700 {
			if stat, ok := info.Sys().(*syscall.Stat_t); ok && int(stat.Uid) == os.Getuid() {
				return filepath.Join(dir, subdir)
			}
		}
	}
	base := os.TempDir()
	if runtime.GOOS == "darwin" {
		base = "/tmp"
	}
	return filepath.Join(base, fmt.Sprintf("%s-%d", subdir, os.Getuid()))
}

// ProtectDir ensures path exists as a non-symlink directory owned by the current user with 0700 permissions.
func ProtectDir(path string) error {
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("runtime path must be a directory")
	}
	if st, ok := info.Sys().(*syscall.Stat_t); !ok || int(st.Uid) != os.Getuid() {
		return errors.New("runtime directory is not owned by current user")
	}
	return os.Chmod(path, 0o700)
}

// LocalEndpoint computes the local IPC endpoint path for an instance ID.
func LocalEndpoint(runtimeDir, _ string, shortID string) string {
	return filepath.Join(runtimeDir, shortID+".sock")
}

// ListenLocal starts listening on a local Unix domain socket.
func ListenLocal(endpoint string) (net.Listener, error) {
	_ = os.Remove(endpoint)
	ln, err := net.Listen("unix", endpoint)
	if err != nil {
		return nil, err
	}
	_ = os.Chmod(endpoint, 0o600)
	return ln, nil
}

// DialLocal connects to a local Unix domain socket.
func DialLocal(ctx context.Context, endpoint string) (net.Conn, error) {
	return (&net.Dialer{}).DialContext(ctx, "unix", endpoint)
}

// RemoveEndpoint cleans up the Unix domain socket file.
func RemoveEndpoint(endpoint string) {
	if endpoint != "" {
		_ = os.Remove(endpoint)
	}
}

// AcquireFileLock acquires an exclusive advisory lock on lockPath until ctx expires.
func AcquireFileLock(ctx context.Context, lockPath string) (func(), error) {
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	for {
		err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
		if err == nil {
			_ = f.Truncate(0)
			_, _ = f.Seek(0, 0)
			_, _ = f.WriteString(strconv.Itoa(os.Getpid()) + "\n")
			return func() {
				_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
				_ = f.Close()
			}, nil
		}
		if !errors.Is(err, syscall.EWOULDBLOCK) && !errors.Is(err, syscall.EAGAIN) {
			_ = f.Close()
			return nil, err
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}
