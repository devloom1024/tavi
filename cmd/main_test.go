package cmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

func TestMain(m *testing.M) {
	// A production subprocess invocation must never restart the test suite.
	for _, arg := range os.Args[1:] {
		switch arg {
		case "__ssh_broker", "__ssh_worker", "__mcp_worker", "__java_classpath":
			fmt.Fprintln(os.Stderr, "use a dedicated subprocess fixture for", arg)
			os.Exit(2)
		}
	}
	startSSHCredentialBroker = func(context.Context, string, string) error { return nil }
	// Host locale must not change existing assertions. Locale-specific tests
	// override TAVI_LANG per test and each command captures its own translator.
	os.Setenv("TAVI_LANG", "en")
	os.Exit(m.Run())
}

func TestWorkerInvocationDoesNotRestartTests(t *testing.T) {
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	// The filter also prevents recursion if the guard is removed.
	child := exec.CommandContext(ctx, binary, "-test.run=^$", "__ssh_broker")
	output, err := child.CombinedOutput()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 2 || !strings.Contains(string(output), "dedicated subprocess fixture") {
		t.Fatalf("worker invocation should exit before running tests: %v, %s", err, output)
	}
}
