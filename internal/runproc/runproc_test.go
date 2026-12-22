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
	"slices"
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

// TestManagedServerHelper runs in a child process so readiness does not depend
// on shell startup time or output buffering on the runner.
func TestManagedServerHelper(t *testing.T) {
	if os.Getenv("TAVI_TEST_MANAGED_SERVER") != "1" {
		return
	}
	fmt.Println("server-ready")
	time.Sleep(30 * time.Second)
}

func waitForServerLog(t *testing.T, mgr *Manager, inst Instance) {
	t.Helper()
	// Running means the child has started, not that it has written its first line.
	deadline := time.Now().Add(10 * time.Second)
	for {
		lines, err := ReadTail(inst.LogPath, 20)
		if err != nil {
			t.Fatalf("read %s: %v", inst.LogPath, err)
		}
		if slices.Contains(lines, "server-ready") {
			return
		}
		if time.Now().After(deadline) {
			latest, getErr := mgr.Get(inst.ID)
			t.Fatalf("missing server-ready for %s: status=%s error=%q getErr=%v tail=%q",
				inst.ID, latest.Status, latest.Error, getErr, lines)
		}
		time.Sleep(50 * time.Millisecond)
	}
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

	testBinary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	spec := LaunchSpec{
		Kind:        KindCmd,
		Name:        "dev-server",
		ProjectRoot: projectDir,
		Cmd: &CmdLaunchSpec{
			Executable: testBinary,
			Args:       []string{"-test.run=^TestManagedServerHelper$"},
			Env:        map[string]string{"TAVI_TEST_MANAGED_SERVER": "1"},
			WorkDir:    projectDir,
		},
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

	waitForServerLog(t, mgr, inst)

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

	waitForServerLog(t, mgr, restarted)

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

func TestReconcileRemovesDeadForegroundInstance(t *testing.T) {
	stateDir := t.TempDir()
	st := store{stateDir: stateDir}
	now := time.Now().UTC().Add(-time.Minute)
	sock := filepath.Join(t.TempDir(), "stale-fg.sock")
	if err := os.WriteFile(sock, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}

	dead := diskState{
		Instance: Instance{
			ID:          "feedface12345678",
			ShortID:     "feedface",
			Name:        "stale-fg",
			Kind:        KindCmd,
			Mode:        ModeForeground,
			ProjectRoot: "/tmp/demo",
			WorkDir:     "/tmp/demo",
			Status:      StatusRunning,
			WorkerPID:   99999999,
			CreatedAt:   now,
			UpdatedAt:   now,
		},
		Endpoint: sock,
	}
	if err := st.saveState(dead); err != nil {
		t.Fatal(err)
	}

	if _, err := st.loadState("feedface12345678"); !os.IsNotExist(err) {
		t.Fatalf("expected stale foreground instance to be removed, got err=%v", err)
	}
	if _, err := os.Stat(st.instanceDir("feedface12345678")); !os.IsNotExist(err) {
		t.Fatalf("expected instance directory removed, got err=%v", err)
	}
	if runtime.GOOS != "windows" {
		if _, err := os.Stat(sock); !os.IsNotExist(err) {
			t.Fatalf("expected stale socket removed, got err=%v", err)
		}
	}
}

func TestRunForegroundAutoCleansAndPreservesExitCode(t *testing.T) {
	mgr := &Manager{
		StateDir:   t.TempDir(),
		RuntimeDir: shortTestRuntimeDir(t),
	}
	projectDir := t.TempDir()

	makeSpec := func(scriptWin, scriptUnix string) LaunchSpec {
		if runtime.GOOS == "windows" {
			return LaunchSpec{
				Kind:        KindCmd,
				Name:        "short-cmd",
				ProjectRoot: projectDir,
				Cmd: &CmdLaunchSpec{
					Executable: "cmd",
					Args:       []string{"/c", scriptWin},
					WorkDir:    projectDir,
				},
			}
		}
		return LaunchSpec{
			Kind:        KindCmd,
			Name:        "short-cmd",
			ProjectRoot: projectDir,
			Cmd: &CmdLaunchSpec{
				Executable: "sh",
				Args:       []string{"-c", scriptUnix},
				WorkDir:    projectDir,
			},
		}
	}

	var stdout, stderr bytes.Buffer
	err := mgr.RunForeground(context.Background(), makeSpec("echo fg-ok", "echo fg-ok"), ForegroundIO{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
	})
	if err != nil {
		t.Fatalf("RunForeground ok failed: %v", err)
	}
	if !strings.Contains(stdout.String(), "fg-ok") {
		t.Fatalf("expected stdout 'fg-ok', got %q", stdout.String())
	}
	if list, err := mgr.List(projectDir, false, "all"); err != nil || len(list) != 0 {
		t.Fatalf("expected foreground state auto-cleaned after normal exit, got err=%v list=%+v", err, list)
	}

	err = mgr.RunForeground(context.Background(), makeSpec("exit /b 5", "exit 5"), ForegroundIO{
		Stdin:  strings.NewReader(""),
		Stdout: &stdout,
		Stderr: &stderr,
	})
	var coded interface{ ExitCode() int }
	if !errors.As(err, &coded) || coded.ExitCode() != 5 {
		t.Fatalf("expected exit code 5, got %v", err)
	}
	if list, err := mgr.List(projectDir, false, "all"); err != nil || len(list) != 0 {
		t.Fatalf("expected foreground state auto-cleaned after failed exit, got err=%v list=%+v", err, list)
	}
}

func TestRunForegroundVisibleConcurrentAndKillable(t *testing.T) {
	bin := buildTestTaviBinary(t)
	mgr := &Manager{
		StateDir:   t.TempDir(),
		RuntimeDir: shortTestRuntimeDir(t),
		Binary:     bin,
	}
	projectDir := t.TempDir()

	makeSleepSpec := func(name string) LaunchSpec {
		if runtime.GOOS == "windows" {
			return LaunchSpec{
				Kind:        KindCmd,
				Name:        name,
				ProjectRoot: projectDir,
				Cmd: &CmdLaunchSpec{
					Executable: "powershell",
					Args:       []string{"-NoProfile", "-Command", "Write-Output 'fg-ready'; Start-Sleep -Seconds 30"},
					WorkDir:    projectDir,
				},
			}
		}
		return LaunchSpec{
			Kind:        KindCmd,
			Name:        name,
			ProjectRoot: projectDir,
			Cmd: &CmdLaunchSpec{
				Executable: "sh",
				Args:       []string{"-c", "echo fg-ready; sleep 30"},
				WorkDir:    projectDir,
			},
		}
	}

	// Launch two concurrent foreground instances with the SAME name in the same project.
	ctx1, cancel1 := context.WithCancel(context.Background())
	defer cancel1()
	done1 := make(chan error, 1)
	var out1 bytes.Buffer
	go func() {
		done1 <- mgr.RunForeground(ctx1, makeSleepSpec("dev-server"), ForegroundIO{
			Stdin:  strings.NewReader(""),
			Stdout: &out1,
			Stderr: &out1,
		})
	}()

	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel2()
	done2 := make(chan error, 1)
	var out2 bytes.Buffer
	go func() {
		done2 <- mgr.RunForeground(ctx2, makeSleepSpec("dev-server"), ForegroundIO{
			Stdin:  strings.NewReader(""),
			Stdout: &out2,
			Stderr: &out2,
		})
	}()

	var listed []Instance
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		list, err := mgr.List(projectDir, false, "running")
		if err == nil && len(list) == 2 && list[0].Status == StatusRunning && list[1].Status == StatusRunning {
			listed = list
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	if len(listed) != 2 {
		t.Fatalf("expected 2 concurrent running foreground instances, got %+v", listed)
	}
	for _, inst := range listed {
		if inst.Mode != ModeForeground || !inst.IsForeground() || inst.LogPath != "" || inst.ChildPID <= 0 {
			t.Fatalf("unexpected foreground instance metadata: %+v", inst)
		}
	}

	// Restarting a foreground instance must be rejected.
	if _, err := mgr.Restart(context.Background(), listed[0], StartOptions{}); err == nil {
		t.Fatal("expected Restart to reject foreground instance")
	}

	// Background start with the same name must NOT conflict with foreground instances.
	bgInst, err := mgr.Start(context.Background(), makeSleepSpec("dev-server"), StartOptions{Wait: true, WaitTimeout: 10 * time.Second})
	if err != nil {
		t.Fatalf("background Start should not conflict with foreground instance: %v", err)
	}
	t.Cleanup(func() {
		_, _ = mgr.Kill(context.Background(), bgInst)
	})
	if bgInst.EffectiveMode() != ModeBackground {
		t.Fatalf("expected background mode, got %+v", bgInst)
	}

	// Kill first foreground instance by ID; stop second gracefully.
	killed, err := mgr.Kill(context.Background(), listed[0])
	if err != nil {
		t.Fatalf("Kill foreground instance failed: %v", err)
	}
	if killed.Status != StatusStopped {
		t.Fatalf("expected status stopped after kill, got %+v", killed)
	}
	stopped, err := mgr.Stop(context.Background(), listed[1], 3*time.Second)
	if err != nil {
		t.Fatalf("Stop foreground instance failed: %v", err)
	}
	if stopped.Status != StatusStopped {
		t.Fatalf("expected status stopped after stop, got %+v", stopped)
	}

	for i, ch := range []chan error{done1, done2} {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatalf("foreground runner %d did not exit after stop/kill", i+1)
		}
	}

	if process.IsAlive(listed[0].ChildPID) || process.IsAlive(listed[1].ChildPID) {
		t.Fatalf("expected foreground child PIDs dead: %d, %d", listed[0].ChildPID, listed[1].ChildPID)
	}

	// Foreground records must be auto-cleaned, leaving only the background instance.
	remaining, err := mgr.List(projectDir, false, "all")
	if err != nil || len(remaining) != 1 || remaining[0].ID != bgInst.ID {
		t.Fatalf("expected only background instance remaining, got err=%v list=%+v", err, remaining)
	}
}

func TestResolveCrossProjectScope(t *testing.T) {
	mgr := &Manager{StateDir: t.TempDir()}
	local, remote := t.TempDir(), t.TempDir()
	const localID = "abcd123400000001"
	const remoteID = "abcd123400000002"
	const apiID = "beef567800000003"
	for _, inst := range []Instance{
		{ID: localID, Name: "web", ProjectRoot: local, Status: StatusExited},
		{ID: remoteID, Name: "web", ProjectRoot: remote, Status: StatusRunning, WorkerPID: os.Getpid()},
		{ID: apiID, Name: "api", ProjectRoot: remote, Status: StatusBuilding, WorkerPID: os.Getpid()},
	} {
		if err := mgr.store().saveState(diskState{Instance: inst}); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		query  string
		global bool
		want   string
	}{
		{remoteID, false, remoteID},
		{"beef5678", false, apiID},
		{"web", false, localID},
		{"abcd", false, localID},
		{"api", true, apiID},
		{"beef", true, apiID},
	} {
		got, err := mgr.Resolve(tc.query, local, tc.global)
		if err != nil || got.ID != tc.want {
			t.Errorf("Resolve(%q, global=%t) = %q, %v, want %q", tc.query, tc.global, got.ID, err, tc.want)
		}
	}

	for _, q := range []string{"api", "beef", "beef56780"} {
		_, err := mgr.Resolve(q, local, false)
		var coded *CodedError
		if !errors.As(err, &coded) || coded.Code != ErrCodeNotFound || coded.ExitCode() != 1 ||
			len(coded.Candidates) != 1 || coded.Candidates[0].ID != apiID {
			t.Errorf("expected an out-of-project match for %q, got %v", q, err)
		}
	}

	// A local short ID must not silently win a collision with another project.
	_, err := mgr.Resolve("abcd1234", local, false)
	var coded *CodedError
	if !errors.As(err, &coded) || coded.Code != ErrCodeAmbiguous || coded.ExitCode() != 2 ||
		!strings.Contains(err.Error(), localID) || !strings.Contains(err.Error(), remoteID) {
		t.Fatalf("expected both full IDs in ambiguity error, got %v", err)
	}
}
