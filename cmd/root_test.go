package cmd

import (
	"bytes"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestRootCommandPreservesAllToolArguments(t *testing.T) {
	args := []string{"--help", "-v", "-Dmessage=a b", "--dry-run", "--", "mvn", "mvnw", ":info"}
	cmd := NewRootCmd()
	cmd.SetArgs(append([]string{"mvn"}, args...))
	got, err := executeForTest(cmd)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, args) {
		t.Fatalf("tool args changed: %#v", got)
	}
}

func TestRootCommandRejectsUnsupportedSyntaxBeforeLoadingConfig(t *testing.T) {
	original := deps
	defer func() { deps = original }()
	deps = baseTestDeps()
	deps.getwd = func() (string, error) { t.Fatal("invalid syntax loaded config"); return "", nil }
	deps.promptInit = func(*cobra.Command, bool) (promptAnswers, error) {
		t.Fatal("invalid syntax prompted for config")
		return promptAnswers{}, nil
	}
	for _, args := range [][]string{
		{"clean", "install"}, {"jmvn", "clean"}, {"mvnw", "clean"}, {":info"},
		{"--dry-run"}, {"--dry-run", "init"}, {"--dry-run", "init", "--global"},
		{"init", "--unknown"}, {"info", "--unknown"}, {"version", "extra"}, {"java", "-version"},
		{"init"}, {"info"}, {"list"}, {"toolchain", "init", "--unknown"}, {"toolchain", "info", "extra"},
		{"--dry-run", "toolchain", "info"}, {"--dry-run", "mcp", "info"}, {"--dry-run", "open", "idea"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			cmd := NewRootCmd()
			cmd.SetArgs(args)
			if err := cmd.Execute(); err == nil {
				t.Fatalf("accepted unsupported syntax: %#v", args)
			}
		})
	}
}

func TestRootCommandShowsHelpWithoutConfig(t *testing.T) {
	original := deps
	defer func() { deps = original }()
	deps = baseTestDeps()
	deps.getwd = func() (string, error) { t.Fatal("help loaded configuration"); return "", nil }
	for _, args := range [][]string{{}, {"help"}, {"--help"}, {"-h"}} {
		cmd := NewRootCmd()
		var output bytes.Buffer
		cmd.SetOut(&output)
		cmd.SetArgs(args)
		if err := cmd.Execute(); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(output.String(), "tavi mvn") {
			t.Fatalf("missing usage: %s", output.String())
		}
	}
}

func TestRootCommand_PassesMavenArgs(t *testing.T) {
	cmd := NewRootCmd()
	cmd.SetArgs([]string{"mvn", "clean", "install"})

	mvnArgs, err := executeForTest(cmd)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if len(mvnArgs) != 2 || mvnArgs[0] != "clean" || mvnArgs[1] != "install" {
		t.Fatalf("expected Maven args [clean install], got %#v", mvnArgs)
	}
}

func TestRootCommand_PassesMavenArgsWithFlags(t *testing.T) {
	cmd := NewRootCmd()
	cmd.SetArgs([]string{"mvn", "-pl", "module", "-DskipTests"})

	mvnArgs, err := executeForTest(cmd)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if len(mvnArgs) != 3 || mvnArgs[0] != "-pl" || mvnArgs[1] != "module" || mvnArgs[2] != "-DskipTests" {
		t.Fatalf("expected Maven args [-pl module -DskipTests], got %#v", mvnArgs)
	}
}

func TestRootCommand_DryRunPassesMavenArgs(t *testing.T) {
	cmd := NewRootCmd()
	cmd.SetArgs([]string{"--dry-run", "mvn", "clean", "install"})

	mvnArgs, err := executeForTest(cmd)
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	if len(mvnArgs) != 2 || mvnArgs[0] != "clean" || mvnArgs[1] != "install" {
		t.Fatalf("expected Maven args [clean install], got %#v", mvnArgs)
	}
}

func TestRootCommand_RequiresExplicitTool(t *testing.T) {
	cmd := NewRootCmd()
	cmd.SetArgs([]string{"clean", "install"})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("expected unknown tool error, got %v", err)
	}
}

func TestRootCommand_RejectsColonCommands(t *testing.T) {
	cmd := NewRootCmd()
	cmd.SetArgs([]string{":info"})

	err := cmd.Execute()
	if err == nil || !strings.Contains(err.Error(), "unknown command") {
		t.Fatalf("expected colon command rejection, got %v", err)
	}
}
