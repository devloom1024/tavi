package runproc

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"tavi/internal/process"
)

func buildTestTaviBinary(t *testing.T) string {
	t.Helper()
	name := "tavi-test"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("go", "build", "-o", bin, "../..")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("build tavi binary failed: %v\n%s", err, string(out))
	}
	return bin
}

func TestDeriveNameAndValidateName(t *testing.T) {
	if got := DeriveName("api", "java"); got != "api" {
		t.Fatalf("got %q, want api", got)
	}
	if got := DeriveName("", "com.example.ApiApplication"); got != "ApiApplication" {
		t.Fatalf("got %q, want ApiApplication", got)
	}
	if got := DeriveName("", "/tmp/demo/Hello.java"); got != "Hello" {
		t.Fatalf("got %q, want Hello", got)
	}
	if got := DeriveName("", "pnpm.cmd"); got != "pnpm" {
		t.Fatalf("got %q, want pnpm", got)
	}
	if _, err := ValidateName("good_name-1.0"); err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if _, err := ValidateName("bad name!"); err == nil {
		t.Fatal("expected error for invalid characters")
	}
}

func TestRotatingWriterAndReadTailAcrossBackup(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "output.log")
	w, err := NewRotatingWriter(logPath, 64)
	if err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 12; i++ {
		if _, err := fmt.Fprintf(w, "line-%02d-payload\n", i); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	if _, err := os.Stat(logPath + ".1"); err != nil {
		t.Fatalf("expected rotated backup file %s.1: %v", logPath, err)
	}

	tail5, err := ReadTail(logPath, 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(tail5) != 5 {
		t.Fatalf("expected 5 lines, got %d: %v", len(tail5), tail5)
	}
	if tail5[0] != "line-08-payload" || tail5[4] != "line-12-payload" {
		t.Fatalf("unexpected tail5: %v", tail5)
	}

	all, err := ReadTail(logPath, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(all) < 5 || all[len(all)-1] != "line-12-payload" {
		t.Fatalf("unexpected all lines: %v", all)
	}
}

func TestFollowLogsHandlesRotationAndExit(t *testing.T) {
	logPath := filepath.Join(t.TempDir(), "output.log")
	w, err := NewRotatingWriter(logPath, 48)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	_, _ = fmt.Fprintln(w, "boot-01")
	var active atomic.Bool
	active.Store(true)

	var out bytes.Buffer
	done := make(chan error, 1)
	go func() {
		done <- FollowLogs(context.Background(), logPath, 10, active.Load, &out)
	}()

	time.Sleep(150 * time.Millisecond)
	for i := 2; i <= 8; i++ {
		_, _ = fmt.Fprintf(w, "stream-line-%02d\n", i)
		time.Sleep(20 * time.Millisecond)
	}
	active.Store(false)

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("FollowLogs returned error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("FollowLogs did not exit after active became false")
	}

	got := out.String()
	for _, want := range []string{"boot-01", "stream-line-02", "stream-line-08"} {
		if !strings.Contains(got, want) {
			t.Fatalf("missing %q in followed output:\n%s", want, got)
		}
	}
}

func TestReconcileMarksDeadWorkerFailed(t *testing.T) {
	stateDir := t.TempDir()
	st := store{stateDir: stateDir}
	now := time.Now().UTC().Add(-time.Minute)
	sock := filepath.Join(t.TempDir(), "stale.sock")
	if err := os.WriteFile(sock, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	dead := diskState{
		Instance: Instance{
			ID:          "deadbeef12345678",
			ShortID:     "deadbeef",
			Name:        "stale-api",
			Kind:        KindCmd,
			ProjectRoot: "/tmp/demo",
			WorkDir:     "/tmp/demo",
			Status:      StatusRunning,
			WorkerPID:   99999999,
			LogPath:     st.logPath("deadbeef12345678"),
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		Endpoint: sock,
	}
	if err := st.saveState(dead); err != nil {
		t.Fatal(err)
	}

	loaded, err := st.loadState("deadbeef12345678")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Status != StatusFailed {
		t.Fatalf("expected reconciled status failed, got %s", loaded.Status)
	}
	if !strings.Contains(loaded.Error, "supervisor exited unexpectedly") {
		t.Fatalf("unexpected error message: %q", loaded.Error)
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(sock); !os.IsNotExist(err) {
			t.Fatalf("expected stale socket removed, got err=%v", err)
		}
	}
}

func TestResolveInstancePrecedenceAndAmbiguity(t *testing.T) {
	stateDir := t.TempDir()
	mgr := &Manager{StateDir: stateDir, RuntimeDir: t.TempDir()}
	st := store{stateDir: stateDir}
	proj := t.TempDir()
	now := time.Now().UTC()

	for _, rec := range []diskState{
		{Instance: Instance{ID: "aaaa111100000001", ShortID: "aaaa1111", Name: "api", Kind: KindCmd, ProjectRoot: proj, WorkDir: proj, Status: StatusExited, CreatedAt: now.Add(-time.Minute), UpdatedAt: now}},
		{Instance: Instance{ID: "aaaa222200000002", ShortID: "aaaa2222", Name: "web", Kind: KindCmd, ProjectRoot: proj, WorkDir: proj, Status: StatusExited, CreatedAt: now, UpdatedAt: now}},
	} {
		if err := st.saveState(rec); err != nil {
			t.Fatal(err)
		}
	}

	// Exact name.
	got, err := mgr.Resolve("api", proj, false)
	if err != nil || got.ShortID != "aaaa1111" {
		t.Fatalf("resolve by name: %v, %+v", err, got)
	}
	// Exact short ID.
	got, err = mgr.Resolve("aaaa2222", proj, false)
	if err != nil || got.Name != "web" {
		t.Fatalf("resolve by short id: %v, %+v", err, got)
	}
	// Ambiguous prefix.
	_, err = mgr.Resolve("aaaa", proj, false)
	var coded *CodedError
	if !errors.As(err, &coded) || coded.Code != ErrCodeAmbiguous || coded.ExitCode() != 2 || len(coded.Candidates) != 2 {
		t.Fatalf("expected INSTANCE_AMBIGUOUS exit 2, got %v", err)
	}
	// Not found.
	_, err = mgr.Resolve("missing", proj, false)
	if !errors.As(err, &coded) || coded.Code != ErrCodeNotFound || coded.ExitCode() != 1 {
		t.Fatalf("expected INSTANCE_NOT_FOUND exit 1, got %v", err)
	}
}

func shortTestRuntimeDir(t *testing.T) string {
	t.Helper()
	base := ""
	if runtime.GOOS == "darwin" {
		base = "/tmp"
	}
	dir, err := os.MkdirTemp(base, "tr-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestManagerEndToEndLifecycle(t *testing.T) {
	bin := buildTestTaviBinary(t)
	stateDir := t.TempDir()
	runtimeDir := shortTestRuntimeDir(t)
	projectDir := t.TempDir()
	otherProject := t.TempDir()

	mgr := &Manager{
		StateDir:   stateDir,
		RuntimeDir: runtimeDir,
		Binary:     bin,
	}

	var spec LaunchSpec
	if runtime.GOOS == "windows" {
		spec = LaunchSpec{
			Kind:        KindCmd,
			Name:        "dev-server",
			ProjectRoot: projectDir,
			Cmd: &CmdLaunchSpec{
				Executable: "powershell",
				Args:       []string{"-NoProfile", "-Command", "Write-Output 'server-ready'; Start-Sleep -Seconds 30"},
				WorkDir:    projectDir,
			},
		}
	} else {
		spec = LaunchSpec{
			Kind:        KindCmd,
			Name:        "dev-server",
			ProjectRoot: projectDir,
			Cmd: &CmdLaunchSpec{
				Executable: "sh",
				Args:       []string{"-c", "echo server-ready; sleep 30"},
				WorkDir:    projectDir,
			},
		}
	}

	ctx := context.Background()
	inst, err := mgr.Start(ctx, spec, StartOptions{Wait: true, WaitTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	t.Cleanup(func() {
		_, _ = mgr.Kill(context.Background(), inst)
	})

	if inst.Status != StatusRunning || inst.ChildPID <= 0 || inst.WorkerPID <= 0 {
		t.Fatalf("expected running instance with PIDs, got %+v", inst)
	}

	// Project scoping: visible in projectDir, hidden in otherProject, visible with --all.
	list, err := mgr.List(projectDir, false, "running")
	if err != nil || len(list) != 1 || list[0].ID != inst.ID {
		t.Fatalf("List in project: %v, %+v", err, list)
	}
	otherList, err := mgr.List(otherProject, false, "running")
	if err != nil || len(otherList) != 0 {
		t.Fatalf("List in other project should be empty: %v, %+v", err, otherList)
	}
	allList, err := mgr.List(otherProject, true, "running")
	if err != nil || len(allList) != 1 {
		t.Fatalf("List --all should include instance: %v, %+v", err, allList)
	}

	// Duplicate name in same project must fail without --replace.
	_, err = mgr.Start(ctx, spec, StartOptions{})
	var coded *CodedError
	if !errors.As(err, &coded) || coded.Code != ErrCodeAlreadyRunning || coded.ExitCode() != 2 {
		t.Fatalf("expected INSTANCE_ALREADY_RUNNING exit 2, got %v", err)
	}

	// Verify log output.
	deadline := time.Now().Add(3 * time.Second)
	foundLog := false
	for time.Now().Before(deadline) {
		lines, _ := ReadTail(inst.LogPath, 20)
		if strings.Contains(strings.Join(lines, "\n"), "server-ready") {
			foundLog = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !foundLog {
		t.Fatal("expected 'server-ready' in instance log")
	}

	// Restart replaces the process with a fresh PID and stops the old one.
	oldPID := inst.ChildPID
	restarted, err := mgr.Restart(ctx, inst, StartOptions{Wait: true, WaitTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("Restart failed: %v", err)
	}
	t.Cleanup(func() {
		_, _ = mgr.Kill(context.Background(), restarted)
	})
	if restarted.ID == inst.ID || restarted.ChildPID == oldPID || restarted.Status != StatusRunning {
		t.Fatalf("expected new running instance after restart, old=%+v new=%+v", inst, restarted)
	}
	if process.IsAlive(oldPID) {
		t.Fatalf("expected old child PID %d to be stopped after restart", oldPID)
	}

	// Stop gracefully terminates the restarted instance.
	stopped, err := mgr.Stop(ctx, restarted, 3*time.Second)
	if err != nil {
		t.Fatalf("Stop failed: %v", err)
	}
	if stopped.Status != StatusStopped {
		t.Fatalf("expected status stopped, got %+v", stopped)
	}
	if process.IsAlive(restarted.ChildPID) {
		t.Fatalf("expected child PID %d dead after stop", restarted.ChildPID)
	}

	// Prune removes exited/stopped instances.
	pruned, err := mgr.Prune(projectDir, false)
	if err != nil {
		t.Fatalf("Prune failed: %v", err)
	}
	if len(pruned) != 2 {
		t.Fatalf("expected 2 pruned instances, got %d", len(pruned))
	}
	remaining, err := mgr.List(projectDir, false, "all")
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected 0 remaining instances after prune, got %v, %+v", err, remaining)
	}
}
