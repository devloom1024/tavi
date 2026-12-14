package javarun

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tavi/internal/config"
)

func TestLoadMavenProjectFromRepositoryConfig(t *testing.T) {
	root := t.TempDir()
	backend := filepath.Join(root, "backend")
	path := config.Path(root, ConfigFile)
	for _, dir := range []string{backend, filepath.Dir(path)} {
		if err := os.MkdirAll(dir, 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(backend, "pom.xml"), []byte("<project/>"), 0600); err != nil {
		t.Fatal(err)
	}
	settings := `[defaults]
java = "backend"
[java]
type = "maven"
[java.targets.backend]
project_dir = "backend"
main = "example.Main"
workdir = "."
`
	write := func(settings string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(settings), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(settings)
	project, err := LoadProject(root, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	target, ok := project.ConfiguredTarget(project.Default)
	if project.Root != root || project.Kind != Maven || !ok || target.ProjectDir != "backend" || target.Module != "." || target.WorkDir != "." {
		t.Fatalf("project=%+v target=%+v", project, target)
	}
	write(strings.Replace(settings, `project_dir = "backend"`, `project_dir = "missing"`, 1))
	if _, err := LoadProject(root, t.TempDir()); err == nil || !strings.Contains(err.Error(), "requires pom.xml") {
		t.Fatalf("expected missing POM error, got %v", err)
	}
}

func TestTargetShortenValidation(t *testing.T) {
	for _, mode := range []ShortenMode{"", ShortenAuto, ShortenNone, ShortenArgfile, ShortenManifest} {
		target := Target{Name: "api", Module: ".", Main: "example.Main", Shorten: mode}
		if err := target.validate(Maven); err != nil {
			t.Fatalf("Maven target should accept shorten=%q: %v", mode, err)
		}
	}
	if err := (Target{Name: "api", Module: ".", Main: "example.Main", Shorten: "unknown"}).validate(Maven); err == nil {
		t.Fatal("expected error for unknown shorten mode")
	}
	if err := (Target{Name: "hello", File: "Hello.java", Shorten: ShortenManifest}).validate(Source); err == nil {
		t.Fatal("expected error for manifest shorten mode on source target")
	}
	if err := (Target{Name: "hello", File: "Hello.java", Shorten: ShortenArgfile}).validate(Source); err != nil {
		t.Fatalf("Source target should accept argfile: %v", err)
	}
}
