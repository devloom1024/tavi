package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"tavi/internal/config"
	"tavi/internal/javarun"
	"tavi/internal/runproc"
)

func buildCmdTestBinary(t *testing.T) string {
	t.Helper()
	name := "tavi-cmd-test"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	bin := filepath.Join(t.TempDir(), name)
	build := exec.Command("go", "build", "-o", bin, "..")
	out, err := build.CombinedOutput()
	if err != nil {
		t.Fatalf("build tavi binary failed: %v\n%s", err, string(out))
	}
	return bin
}

func TestRunDetachFlagValidation(t *testing.T) {
	original := deps
	t.Cleanup(func() { deps = original })
	deps = baseTestDeps()
	deps.getwd = func() (string, error) { return t.TempDir(), nil }

	for _, args := range [][]string{
		{"run", "cmd", "--name", "demo", "--", "echo", "hi"},
		{"run", "cmd", "--wait", "--", "echo", "hi"},
		{"run", "cmd", "-d", "--dry-run", "--", "echo", "hi"},
		{"run", "cmd", "-d", "--list"},
		{"run", "java", "--replace"},
		{"run", "java", "-d", "--wait=bad"},
		{"run", "stop"},
		{"run", "stop", "--all", "api"},
		{"run", "logs", "api", "-f", "--json"},
	} {
		var out bytes.Buffer
		err := Execute(context.Background(), args, strings.NewReader(""), &out, &out)
		if err == nil {
			t.Fatalf("expected validation error for %v", args)
		}
	}
}

func TestRunHelpSubcommandsHaveNoSideEffects(t *testing.T) {
	original := deps
	t.Cleanup(func() { deps = original })
	deps = baseTestDeps()
	deps.getwd = func() (string, error) { t.Fatal("help read working directory"); return "", nil }

	for _, args := range [][]string{
		{"run", "--help"},
		{"run", "java", "--help"},
		{"run", "cmd", "--help"},
		{"run", "ps", "--help"},
		{"run", "logs", "--help"},
		{"run", "stop", "--help"},
		{"run", "kill", "--help"},
		{"run", "restart", "--help"},
		{"run", "prune", "--help"},
	} {
		var out bytes.Buffer
		if err := Execute(context.Background(), args, strings.NewReader(""), &out, &out); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		if !strings.Contains(out.String(), "tavi run") {
			t.Fatalf("%v: missing command usage prefix:\n%s", args, out.String())
		}
	}
}

func TestRunManagedCLIFlow(t *testing.T) {
	bin := buildCmdTestBinary(t)
	stateDir := t.TempDir()
	base := ""
	if runtime.GOOS == "darwin" {
		base = "/tmp"
	}
	runtimeDir, err := os.MkdirTemp(base, "trc-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDir) })
	root := t.TempDir()

	filename := "devserver"
	script := "#!/bin/sh\necho \"hello-managed $1\"\nsleep 30\n"
	if runtime.GOOS == "windows" {
		filename += ".cmd"
		script = "@echo off\r\necho hello-managed %~1\r\npowershell -NoProfile -Command \"Start-Sleep -Seconds 30\"\r\n"
	}
	if err := os.MkdirAll(filepath.Dir(config.Path(root, javarun.ConfigFile)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filename), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	settings := `[cmd.targets.dev]
command = "./` + filename + `"
args = ["from-config"]
`
	if err := os.WriteFile(config.Path(root, javarun.ConfigFile), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}

	origDeps := deps
	origFactory := newRunManager
	t.Cleanup(func() {
		deps = origDeps
		newRunManager = origFactory
	})
	deps.getwd = func() (string, error) { return root, nil }
	newRunManager = func(string) *runproc.Manager {
		return &runproc.Manager{
			StateDir:   stateDir,
			RuntimeDir: runtimeDir,
			Binary:     bin,
		}
	}

	execCLI := func(args ...string) (string, error) {
		var out, errBuf bytes.Buffer
		err := Execute(context.Background(), args, strings.NewReader(""), &out, &errBuf)
		return out.String(), err
	}

	// Start in background with --wait and --json.
	startOut, err := execCLI("run", "cmd", "--target", "dev", "-d", "--wait=10s", "--json")
	if err != nil {
		t.Fatalf("start failed: %v, out=%s", err, startOut)
	}
	var started runproc.Instance
	if err := json.Unmarshal([]byte(startOut), &started); err != nil {
		t.Fatalf("decode start json: %v, raw=%s", err, startOut)
	}
	t.Cleanup(func() {
		_, _ = execCLI("run", "kill", "--all", "--global")
	})
	if started.Name != "dev" || started.Status != runproc.StatusRunning {
		t.Fatalf("unexpected started instance: %+v", started)
	}

	// ps --json lists the running instance.
	psOut, err := execCLI("run", "ps", "--json")
	if err != nil {
		t.Fatalf("ps failed: %v", err)
	}
	var listed []runproc.Instance
	if err := json.Unmarshal([]byte(psOut), &listed); err != nil || len(listed) != 1 || listed[0].ID != started.ID {
		t.Fatalf("unexpected ps output: %v, raw=%s", err, psOut)
	}

	// Wait briefly for log flush and check logs command.
	deadline := time.Now().Add(3 * time.Second)
	var logsOut string
	for time.Now().Before(deadline) {
		logsOut, err = execCLI("run", "logs", "dev", "--tail", "20")
		if err == nil && strings.Contains(logsOut, "hello-managed from-config") {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !strings.Contains(logsOut, "hello-managed from-config") {
		t.Fatalf("expected log line, got err=%v out=%q", err, logsOut)
	}

	// The short ID printed at startup also works from a different project.
	other := t.TempDir()
	deps.getwd = func() (string, error) { return other, nil }
	if out, err := execCLI("run", "logs", started.ShortID); err != nil || !strings.Contains(out, "hello-managed from-config") {
		t.Fatalf("cross-project logs failed: %v, out=%q", err, out)
	}
	deps.getwd = func() (string, error) { return root, nil }

	// Stop via name.
	stopOut, err := execCLI("run", "stop", "dev", "--json")
	if err != nil {
		t.Fatalf("stop failed: %v, out=%s", err, stopOut)
	}
	var stopped runproc.Instance
	if err := json.Unmarshal([]byte(stopOut), &stopped); err != nil || stopped.Status != runproc.StatusStopped {
		t.Fatalf("unexpected stop result: %v, raw=%s", err, stopOut)
	}

	// Prune removes stopped record.
	pruneOut, err := execCLI("run", "prune", "--json")
	if err != nil {
		t.Fatalf("prune failed: %v", err)
	}
	var pruned []runproc.Instance
	if err := json.Unmarshal([]byte(pruneOut), &pruned); err != nil || len(pruned) != 1 {
		t.Fatalf("unexpected prune result: %v, raw=%s", err, pruneOut)
	}
}

func TestRunForegroundCLIVisibleAndKillable(t *testing.T) {
	stateDir := t.TempDir()
	base := ""
	if runtime.GOOS == "darwin" {
		base = "/tmp"
	}
	runtimeDir, err := os.MkdirTemp(base, "trf-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDir) })
	root := t.TempDir()

	filename := "fgserver"
	script := "#!/bin/sh\necho \"hello-fg\"\nsleep 30\n"
	if runtime.GOOS == "windows" {
		filename += ".cmd"
		script = "@echo off\r\necho hello-fg\r\npowershell -NoProfile -Command \"Start-Sleep -Seconds 30\"\r\n"
	}
	if err := os.MkdirAll(filepath.Dir(config.Path(root, javarun.ConfigFile)), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, filename), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	settings := `[cmd.targets.fgdev]
command = "./` + filename + `"
`
	if err := os.WriteFile(config.Path(root, javarun.ConfigFile), []byte(settings), 0o600); err != nil {
		t.Fatal(err)
	}

	origDeps := deps
	origFactory := newRunManager
	t.Cleanup(func() {
		deps = origDeps
		newRunManager = origFactory
	})
	deps.getwd = func() (string, error) { return root, nil }
	newRunManager = func(string) *runproc.Manager {
		return &runproc.Manager{
			StateDir:   stateDir,
			RuntimeDir: runtimeDir,
		}
	}

	execCLI := func(args ...string) (string, error) {
		var out, errBuf bytes.Buffer
		err := Execute(context.Background(), args, strings.NewReader(""), &out, &errBuf)
		return out.String(), err
	}

	fgCtx, fgCancel := context.WithCancel(context.Background())
	defer fgCancel()
	var fgOut, fgErr bytes.Buffer
	fgDone := make(chan error, 1)
	go func() {
		fgDone <- Execute(fgCtx, []string{"run", "cmd", "--target", "fgdev"}, strings.NewReader(""), &fgOut, &fgErr)
	}()

	// Wait until `tavi run ps --json` sees the running foreground instance.
	var fgInst runproc.Instance
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		psOut, err := execCLI("run", "ps", "--json")
		if err == nil {
			var listed []runproc.Instance
			if json.Unmarshal([]byte(psOut), &listed) == nil && len(listed) == 1 && listed[0].Status == runproc.StatusRunning {
				fgInst = listed[0]
				break
			}
		}
		time.Sleep(40 * time.Millisecond)
	}
	if fgInst.ID == "" {
		t.Fatal("foreground process did not appear in `tavi run ps`")
	}
	if fgInst.Name != "fgdev" || fgInst.Mode != runproc.ModeForeground {
		t.Fatalf("unexpected foreground instance: %+v", fgInst)
	}

	// Table output shows Mode column with fg.
	t.Setenv("TAVI_LANG", "en")
	tableOut, err := execCLI("run", "ps")
	if err != nil {
		t.Fatalf("ps table failed: %v", err)
	}
	if !strings.Contains(tableOut, "Mode") || !strings.Contains(tableOut, "fg") || !strings.Contains(tableOut, fgInst.ShortID) {
		t.Fatalf("unexpected ps table output:\n%s", tableOut)
	}

	// logs and restart return clear localized errors for foreground instances.
	for _, lang := range []struct {
		code        string
		logsWant    string
		restartWant string
	}{
		{"en", "running in the foreground", "cannot restart foreground instance"},
		{"zh-CN", "正在前台运行", "无法重启前台实例"},
	} {
		t.Setenv("TAVI_LANG", lang.code)
		if _, err := execCLI("run", "logs", fgInst.ShortID); err == nil || !strings.Contains(err.Error(), lang.logsWant) {
			t.Fatalf("logs (%s): got %v, want %q", lang.code, err, lang.logsWant)
		}
		if _, err := execCLI("run", "restart", fgInst.ShortID); err == nil || !strings.Contains(err.Error(), lang.restartWant) {
			t.Fatalf("restart (%s): got %v, want %q", lang.code, err, lang.restartWant)
		}
	}

	// Kill the foreground instance from another CLI invocation.
	killOut, err := execCLI("run", "kill", fgInst.ShortID, "--json")
	if err != nil {
		t.Fatalf("kill foreground failed: %v, out=%s", err, killOut)
	}
	var killed runproc.Instance
	if err := json.Unmarshal([]byte(killOut), &killed); err != nil || killed.Status != runproc.StatusStopped {
		t.Fatalf("unexpected kill result: %v, raw=%s", err, killOut)
	}

	select {
	case <-fgDone:
	case <-time.After(5 * time.Second):
		t.Fatal("foreground CLI did not exit after `tavi run kill`")
	}

	// Foreground record is automatically cleaned up after exit.
	psAfter, err := execCLI("run", "ps", "--json")
	if err != nil {
		t.Fatalf("ps after kill failed: %v", err)
	}
	var remaining []runproc.Instance
	if err := json.Unmarshal([]byte(psAfter), &remaining); err != nil || len(remaining) != 0 {
		t.Fatalf("expected 0 remaining instances after foreground kill, got %v, raw=%s", err, psAfter)
	}
}

func writeRunTestState(t *testing.T, stateDir string, inst runproc.Instance) {
	t.Helper()
	dir := filepath.Join(stateDir, "instances", inst.ID)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	data, err := json.Marshal(inst)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "state.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestRunCrossProjectLogsAndHints(t *testing.T) {
	stateDir, root, other := t.TempDir(), t.TempDir(), t.TempDir()
	original := deps
	t.Cleanup(func() { deps = original })
	deps = baseTestDeps()
	deps.getwd = func() (string, error) { return root, nil }
	t.Setenv(runproc.EnvStateDir, stateDir)
	execCLI := func(args ...string) (string, error) {
		var out bytes.Buffer
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		err := Execute(ctx, append([]string{"run"}, args...), strings.NewReader(""), &out, &out)
		return out.String(), err
	}

	java := runproc.Instance{ID: "1234abcd00000001", Name: "api", Kind: runproc.KindJava, ProjectRoot: other, Status: runproc.StatusExited}
	web := runproc.Instance{ID: "abcd123400000002", Name: "web", Kind: runproc.KindCmd, ProjectRoot: other, Status: runproc.StatusStopped}
	for _, inst := range []runproc.Instance{java, web} {
		inst.LogPath = filepath.Join(other, inst.Name+".log")
		if err := os.WriteFile(inst.LogPath, []byte(inst.Name+" output\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		writeRunTestState(t, stateDir, inst)
		for _, args := range [][]string{{"logs", inst.ID[:8], "-f"}, {"logs", inst.ID}, {"logs", inst.Name, "--all"}} {
			out, err := execCLI(args...)
			if err != nil || out != inst.Name+" output\n" {
				t.Errorf("%v: %v, output %q", args, err, out)
			}
		}
	}
	if out, err := execCLI("ps", "--status", "all", "--json"); err != nil || strings.TrimSpace(out) != "[]" {
		t.Errorf("ps leaked another project's instances: %q, %v", out, err)
	}

	for _, tc := range []struct{ command, flag string }{
		{"logs", "--all"}, {"restart", "--all"}, {"stop", "--global"}, {"kill", "--global"},
	} {
		_, err := execCLI(tc.command, "api")
		var coded *runproc.CodedError
		if !errors.As(err, &coded) || coded.Code != runproc.ErrCodeNotFound || coded.ExitCode() != 1 ||
			!strings.Contains(err.Error(), "tavi run "+tc.command+" "+java.ID) || !strings.Contains(err.Error(), tc.flag) {
			t.Errorf("%s: expected cross-project hint, got %v", tc.command, err)
		}
	}
	t.Setenv("TAVI_LANG", "zh-CN")
	_, err := execCLI("logs", "api")
	if err == nil || !strings.Contains(err.Error(), "当前项目中找不到实例") || !strings.Contains(err.Error(), filepath.Base(other)) {
		t.Errorf("missing project hint: %v", err)
	}
	_, err = execCLI("logs", "missing")
	if err == nil || err.Error() != `INSTANCE_NOT_FOUND: 找不到实例 "missing"` {
		t.Errorf("unexpected missing instance diagnostic: %v", err)
	}
	java.ID, java.ProjectRoot = "fedcba9800000003", t.TempDir()
	writeRunTestState(t, stateDir, java)
	_, err = execCLI("logs", "api")
	if err == nil || !strings.Contains(err.Error(), "2 个匹配项") || !strings.Contains(err.Error(), "tavi run ps --all --status all") {
		t.Errorf("expected multiple project hint, got %v", err)
	}
}
