package application

import (
	"bytes"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

func TestRunnerPreservesArgumentsAndExecutionError(t *testing.T) {
	wantErr := errors.New("process failed")
	args := []string{"-Dmessage=a b", "--", "mvn", "mvnw"}
	var received []string
	command := &exec.Cmd{Path: "java", Args: []string{"java"}}
	runner := Runner{
		Tools: map[string]Tool{"mvn": {Prepare: func(args []string) (*exec.Cmd, error) {
			received = args
			return command, nil
		}}},
		Execute: func(got *exec.Cmd) error {
			if got != command {
				t.Fatal("prepared command was replaced")
			}
			return wantErr
		},
	}
	if err := runner.Run(Request{Tool: "mvn", Args: args}); !errors.Is(err, wantErr) {
		t.Fatalf("expected execution error, got %v", err)
	}
	if !reflect.DeepEqual(received, args) {
		t.Fatalf("args changed: %#v", received)
	}
}

func TestRunnerDryRunPreparesWithoutExecuting(t *testing.T) {
	var output bytes.Buffer
	runner := Runner{
		Output: &output,
		Tools: map[string]Tool{"mvn": {Prepare: func([]string) (*exec.Cmd, error) {
			return &exec.Cmd{Path: "java", Args: []string{"java", "Launcher", "test"}}, nil
		}}},
		Execute: func(*exec.Cmd) error { t.Fatal("dry-run executed a process"); return nil },
	}
	if err := runner.Run(Request{Tool: "mvn", DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "java Launcher test") {
		t.Fatalf("unexpected preview: %s", output.String())
	}
}

func TestRunnerDoesNotExecuteAfterPreparationFailure(t *testing.T) {
	wantErr := errors.New("invalid tool configuration")
	runner := Runner{
		Tools:   map[string]Tool{"mvn": {Prepare: func([]string) (*exec.Cmd, error) { return nil, wantErr }}},
		Execute: func(*exec.Cmd) error { t.Fatal("executed after failure"); return nil },
	}
	if err := runner.Run(Request{Tool: "mvn"}); !errors.Is(err, wantErr) {
		t.Fatalf("unexpected error: %v", err)
	}
	if err := runner.Run(Request{Tool: "java"}); err == nil {
		t.Fatal("unregistered tool was accepted")
	}
}
