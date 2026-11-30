package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestXDGConfigSearch(t *testing.T) {
	home := t.TempDir()
	firstSystem, secondSystem := t.TempDir(), t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", "relative")
	t.Setenv("XDG_CONFIG_DIRS", strings.Join([]string{"relative", firstSystem, secondSystem}, string(os.PathListSeparator)))

	defaultPath := filepath.Join(home, ".config", "tavi", MavenFile)
	if got := UserPath(home, MavenFile); got != defaultPath {
		t.Fatalf("default user path = %q, want %q", got, defaultPath)
	}
	write := func(path string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	check := func(want string) {
		t.Helper()
		got, err := UserConfig(home, MavenFile)
		if err != nil || got != want {
			t.Fatalf("selected %q, want %q: %v", got, want, err)
		}
	}
	write(Path(home, MavenFile))
	check(defaultPath)
	secondPath := filepath.Join(secondSystem, "tavi", MavenFile)
	write(secondPath)
	check(secondPath)
	firstPath := filepath.Join(firstSystem, "tavi", MavenFile)
	write(firstPath)
	check(firstPath)
	userDir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", userDir)
	userPath := filepath.Join(userDir, "tavi", MavenFile)
	write(userPath)
	check(userPath)
}
