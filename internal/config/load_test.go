package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadGlobalReadsMavenSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), MavenFile)
	content := `[defaults]
settings = "/opt/maven/settings.xml"
local_repo = "/opt/maven/repository"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadGlobal(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Defaults.Settings != "/opt/maven/settings.xml" || cfg.Defaults.LocalRepo != "/opt/maven/repository" {
		t.Fatalf("unexpected user settings: %#v", cfg.Defaults)
	}
}

func TestLoadProjectReadsMavenSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), MavenFile)
	content := `settings = "./settings.xml"
local_repo = "./repo"
`
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadProject(path)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Settings != "./settings.xml" || cfg.LocalRepo != "./repo" {
		t.Fatalf("unexpected project settings: %#v", cfg)
	}
}
