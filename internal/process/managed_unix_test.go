//go:build !windows

package process

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestHandleKillNonIsolatedCleansUpDescendants(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "grandchild.pid")
	script := `sleep 60 &
echo $! > "` + pidFile + `"
wait
`
	cmd := exec.Command("sh", "-c", script)
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	h := &Handle{
		cmd:      cmd,
		pid:      cmd.Process.Pid,
		isolated: false,
		waitCh:   make(chan struct{}),
	}
	go h.reap()
	t.Cleanup(func() {
		_ = h.Kill()
	})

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
		t.Fatal("grandchild process did not write pid file in time")
	}
	if !IsAlive(grandchildPID) {
		t.Fatalf("expected grandchild %d to be alive before kill", grandchildPID)
	}

	if err := h.Kill(); err != nil {
		t.Fatalf("Kill failed: %v", err)
	}
	_ = h.Wait()

	reapDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(reapDeadline) {
		if !IsAlive(grandchildPID) {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatalf("grandchild process %d survived non-isolated Kill", grandchildPID)
}
