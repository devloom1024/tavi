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

func TestUserStatePathUsesXDGStateHome(t *testing.T) {
	home := t.TempDir()
	state := filepath.Join(home, "state")
	t.Setenv("XDG_STATE_HOME", state)
	if got, want := UserStatePath(home, "logs"), filepath.Join(state, "tavi", "logs"); got != want {
		t.Fatalf("UserStatePath with XDG_STATE_HOME = %q, want %q", got, want)
	}
}

func TestUserStatePathFallsBackForMissingOrRelativeXDGStateHome(t *testing.T) {
	home := t.TempDir()
	want := filepath.Join(home, ".local", "state", "tavi", "logs")
	for _, value := range []string{"", "relative"} {
		t.Run(value, func(t *testing.T) {
			t.Setenv("XDG_STATE_HOME", value)
			if got := UserStatePath(home, "logs"); got != want {
				t.Fatalf("UserStatePath(%q) = %q, want %q", value, got, want)
			}
		})
	}
}
