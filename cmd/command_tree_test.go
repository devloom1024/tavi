package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"
)

func TestCommandTreeHelpHasNoSideEffects(t *testing.T) {
	original := deps
	t.Cleanup(func() { deps = original })
	deps = baseTestDeps()
	deps.getwd = func() (string, error) { t.Fatal("help loaded configuration"); return "", nil }
	deps.promptInit = func(*cobra.Command, bool) (promptAnswers, error) {
		t.Fatal("help prompted")
		return promptAnswers{}, nil
	}
	for _, args := range [][]string{
		{"help", "mvn"}, {"help", "mcp"}, {"help", "mcp", "request"}, {"help", "open", "config"},
		{"--help", "mvn"}, {"--help", "mcp"}, {"toolchain", "--help", "init"}, {"mcp", "--help", "info"},
		{"mcp", "--help"}, {"mcp", "request", "--help"}, {"mcp", "help", "request"}, {"mcp-server", "--help"}, {"open", "--help"}, {"open", "config", "--help"},
		{"toolchain", "--help"}, {"toolchain", "init", "--help"}, {"toolchain", "info", "--help"}, {"toolchain", "list", "--help"}, {"update", "--help"}, {"version", "--help"},
	} {
		t.Run(strings.Join(args, " "), func(t *testing.T) {
			c := NewRootCmd()
			var out bytes.Buffer
			c.SetOut(&out)
			c.SetErr(&out)
			c.SetArgs(args)
			if err := c.Execute(); err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(out.String(), "tavi ") {
				t.Fatal("missing command prefix", out.String())
			}
			if strings.Contains(out.String(), "\n  mcp ") || strings.Contains(out.String(), `Use "mcp `) {
				t.Fatal("incomplete help path", out.String())
			}
		})
	}
}

func TestMCPServerHasIndependentCommand(t *testing.T) {
	root := NewRootCmd()
	server, _, err := root.Find([]string{"mcp-server"})
	if err != nil || server.Name() != "mcp-server" || server.PersistentFlags().Lookup("config") == nil {
		t.Fatalf("mcp-server command is not registered: %v", err)
	}
	client, _, err := root.Find([]string{"mcp"})
	if err != nil {
		t.Fatal(err)
	}
	for _, command := range client.Commands() {
		switch command.Name() {
		case "serve", "skills", "call":
			t.Fatalf("mcp still exposes %s", command.Name())
		}
	}
}

func TestMavenLeafPreservesRawArgumentBoundary(t *testing.T) {
	for _, args := range [][]string{
		{"--help"}, {"help"}, {"--", "-Dmessage=a b", "", "help"}, {"--dry-run", "toolchain", "init", "mcp", "open"},
	} {
		c := NewRootCmd()
		c.SetArgs(append([]string{"mvn"}, args...))
		got, err := executeForTest(c)
		if err != nil || !reflect.DeepEqual(got, args) {
			t.Fatalf("%#v -> %#v: %v", args, got, err)
		}
	}
}

func TestMCPDiagnosticsRemainStructuredInSharedTree(t *testing.T) {
	for _, args := range [][]string{
		{"mcp", "--json", "request"}, {"mcp", "--json", "request", "server", "tools/call", "[]"},
		{"mcp", "--json", "request", "--unknown"}, {"mcp", "--json", "unknown"},
		{"mcp", "--json", "--timeout", "invalid", "info"},
	} {
		var out, diag bytes.Buffer
		err := Execute(context.Background(), args, strings.NewReader(""), &out, &diag)
		var coded interface{ ExitCode() int }
		if err == nil || !errors.As(err, &coded) || coded.ExitCode() != 2 || !json.Valid([]byte(err.Error())) {
			t.Fatalf("%v: %v; stdout=%s", args, err, &out)
		}
	}
}
