package process

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestExecManaged_ExitCodePreserved(t *testing.T) {
	var cmd *exec.Cmd
	if runtime.GOOS == "windows" {
		cmd = exec.Command("cmd", "/c", "exit", "9")
	} else {
		cmd = exec.Command("sh", "-c", "exit 9")
	}
	err := ExecManaged(context.Background(), cmd, ExecOptions{})
	if err == nil {
		t.Fatal("expected error")
	}
	var coded interface{ ExitCode() int }
	if !errors.As(err, &coded) || coded.ExitCode() != 9 {
		t.Fatalf("expected exit code 9, got %v", err)
	}
}

func TestExecManaged_CleansUpChildProcessTreeOnCancel(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix process-group descendant check")
	}
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	script := `sleep 60 &
echo $! > "` + pidFile + `"
wait
`
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	done := make(chan error, 1)
	go func() {
		done <- ExecManaged(ctx, cmd, ExecOptions{GracePeriod: 500 * time.Millisecond, IsolatePgid: true})
	}()

	var grandchildPID int
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		data, err := os.ReadFile(pidFile)
		if err == nil {
			if pid, convErr := strconv.Atoi(strings.TrimSpace(string(data))); convErr == nil && pid > 0 {
				grandchildPID = pid
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if grandchildPID == 0 {
		cancel()
		t.Fatal("grandchild process did not write pid file in time")
	}
	if !IsAlive(grandchildPID) {
		cancel()
		t.Fatalf("expected grandchild %d to be alive before cancel", grandchildPID)
	}

	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("ExecManaged did not return after cancel")
	}

	// Wait briefly for OS reaping of the process group.
	reapDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(reapDeadline) {
		if !IsAlive(grandchildPID) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("grandchild process %d survived cancellation", grandchildPID)
}
