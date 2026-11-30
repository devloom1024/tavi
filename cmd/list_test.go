package cmd

import (
	"bytes"
	"strings"
	"testing"

	"tavi/internal/config"
)

func TestListCommand_PrintsRegisteredToolchains(t *testing.T) {
	_, home := toolchainTestDeps(t)
	writeTestConfig(t, config.UserPath(home, config.ToolchainFile), "[jdks]\n'17'='D:/jdks/jdk-17'\n[mavens]\n'3.9'='D:/mavens/apache-maven-3.9.6'")

	cmd := NewRootCmd()
	var stdout bytes.Buffer
	cmd.SetOut(&stdout)
	cmd.SetErr(&stdout)
	cmd.SetArgs([]string{"toolchain", "list"})

	if err := cmd.Execute(); err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
	output := stdout.String()
	if !strings.Contains(output, "Registered JDKs") {
		t.Fatalf("expected JDK header, got %q", output)
	}
	if !strings.Contains(output, "17") || !strings.Contains(output, `D:/jdks/jdk-17`) {
		t.Fatalf("expected JDK entry, got %q", output)
	}
	if !strings.Contains(output, "Registered Maven installations") {
		t.Fatalf("expected Maven header, got %q", output)
	}
	if !strings.Contains(output, "3.9") || !strings.Contains(output, `D:/mavens/apache-maven-3.9.6`) {
		t.Fatalf("expected Maven entry, got %q", output)
	}
}
