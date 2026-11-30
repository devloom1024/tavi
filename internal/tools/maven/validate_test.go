package maven_test

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"tavi/internal/tools/maven"
)

func TestResolvedConfig_ReturnsHelpfulErrorForMissingJava(t *testing.T) {
	err := maven.Validate(maven.Config{JavaCmd: filepath.Clean(`D:/missing/java.exe`)})
	if err == nil {
		t.Fatal("expected error for missing java")
	}
	if got := err.Error(); got == "" || !strings.Contains(got, "java") {
		t.Fatalf("expected helpful java error, got %q", got)
	}
}

func TestResolvedConfig_AcceptsMissingOptionalPaths(t *testing.T) {
	tempDir := t.TempDir()
	javaPath := filepath.Join(tempDir, "bin", javaBinaryName())
	mavenHome := filepath.Join(tempDir, "maven")
	bootDir := filepath.Join(mavenHome, "boot")
	binDir := filepath.Join(mavenHome, "bin")
	mustMkdirAll(t, filepath.Dir(javaPath))
	mustMkdirAll(t, bootDir)
	mustMkdirAll(t, binDir)
	mustWriteFile(t, javaPath, "")
	mustWriteFile(t, filepath.Join(bootDir, "plexus-classworlds-2.0.jar"), "")
	mustWriteFile(t, filepath.Join(binDir, "m2.conf"), "")

	err := maven.Validate(maven.Config{
		JavaCmd:   javaPath,
		MavenHome: mavenHome,
	})
	if err != nil {
		t.Fatalf("expected no error, got %v", err)
	}
}

func mustMkdirAll(t *testing.T, path string) {
	t.Helper()
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", path, err)
	}
}

func mustWriteFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

func javaBinaryName() string {
	if runtime.GOOS == "windows" {
		return "java.exe"
	}
	return "java"
}
