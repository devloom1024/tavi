package cmd

import (
	"bytes"
	"strings"
	"testing"
)

func TestRootHelp_IncludesTaviCommands(t *testing.T) {
	cmd := NewRootCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stdout)
	cmd.SetArgs([]string{"help"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	output := stdout.String()
	if !strings.Contains(output, "toolchain") {
		t.Fatalf("expected toolchain in help, got %q", output)
	}
	if !strings.Contains(output, "open") || !strings.Contains(output, "mcp") {
		t.Fatalf("expected open and mcp in help, got %q", output)
	}
	if !strings.Contains(output, "tavi mvn") {
		t.Fatalf("expected tavi mvn in help, got %q", output)
	}
}
