package process

import (
	"context"
	"os"
	"os/exec"
	"time"

	"github.com/mattn/go-isatty"
)

const DefaultGracePeriod = 5 * time.Second

// ExecOptions controls how a child process tree is managed.
type ExecOptions struct {
	GracePeriod time.Duration
	IsolatePgid bool
	HideWindow  bool
}

func (o ExecOptions) grace() time.Duration {
	if o.GracePeriod <= 0 {
		return DefaultGracePeriod
	}
	return o.GracePeriod
}

// IsTerminalFile reports whether v is an *os.File connected to a terminal.
func IsTerminalFile(v any) bool {
	f, ok := v.(*os.File)
	if !ok || f == nil {
		return false
	}
	fd := f.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

// StartManaged launches cmd with platform process-tree ownership so the full
// process tree can be terminated cleanly.
func StartManaged(cmd *exec.Cmd, opts ExecOptions) (*Handle, error) {
	return startManaged(cmd, opts)
}

// ExecManaged runs cmd and guarantees the child process tree is cleaned up if
// ctx is cancelled or the command exits.
func ExecManaged(ctx context.Context, cmd *exec.Cmd, opts ExecOptions) error {
	if ctx == nil {
		ctx = context.Background()
	}
	handle, err := StartManaged(cmd, opts)
	if err != nil {
		return err
	}
	defer handle.Close()

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = handle.Terminate(opts.grace())
		case <-done:
		}
	}()

	err = handle.Wait()
	close(done)
	if err != nil {
		var exitErr *exec.ExitError
		if AsExitError(err, &exitErr) {
			return ExitCodeError{Code: exitErr.ExitCode(), Err: err}
		}
		return err
	}
	return nil
}
