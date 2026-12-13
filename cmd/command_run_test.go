package cmd

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tavi/internal/config"
	"tavi/internal/javarun"
)

func TestRunCommandTarget(t *testing.T) {
	root := t.TempDir()
	workdir := filepath.Join(root, "frontend")
	filename := "fixture"
	script := "#!/bin/sh\nprintf '%s|%s|%s' \"$PWD\" \"$TAVI_RUN_FIXTURE\" \"$2\"\nexit 7\n"
	if runtime.GOOS == "windows" {
		filename += ".cmd"
		script = "@echo off\r\necho %CD%^|%TAVI_RUN_FIXTURE%^|%~2\r\nexit /b 7\r\n"
	}
	for _, dir := range []string{workdir, filepath.Dir(config.Path(root, javarun.ConfigFile))} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(workdir, filename), []byte(script), 0755); err != nil {
		t.Fatal(err)
	}
	settings := `[defaults]
cmd = "dev"
[cmd.targets.dev]
command = "./` + filename + `"
args = ["first"]
workdir = "frontend"
env = { TAVI_RUN_FIXTURE = "configured" }
`
	if err := os.WriteFile(config.Path(root, javarun.ConfigFile), []byte(settings), 0600); err != nil {
		t.Fatal(err)
	}
	original := deps
	t.Cleanup(func() { deps = original })
	deps.getwd = func() (string, error) { return root, nil }
	run := func(args ...string) (string, error) {
		command := NewRootCmd()
		var out bytes.Buffer
		command.SetOut(&out)
		command.SetArgs(append([]string{"run", "cmd"}, args...))
		err := command.Execute()
		return out.String(), err
	}
	if output, err := run("--list"); err != nil || !strings.Contains(output, "configured (default)") {
		t.Fatalf("list: %v, %s", err, output)
	}
	if output, err := run("--dry-run"); err != nil || !strings.Contains(output, workdir) || strings.Contains(output, "TAVI_RUN_FIXTURE") {
		t.Fatalf("preview: %v, %s", err, output)
	}
	output, err := run("--target", "dev", "--", "second argument")
	var exit interface{ ExitCode() int }
	if !errors.As(err, &exit) || exit.ExitCode() != 7 || !strings.Contains(output, workdir+"|configured|second argument") {
		t.Fatalf("execution: %v, %s", err, output)
	}
}
