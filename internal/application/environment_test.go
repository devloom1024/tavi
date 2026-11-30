package application

import (
	"os"
	"path/filepath"
	"testing"

	"tavi/internal/config"
)

func TestEnvironmentUsesModulePathsAndLegacyUserConfig(t *testing.T) {
	root, home := t.TempDir(), t.TempDir()
	module := filepath.Join(root, "module")
	cwd := filepath.Join(module, "src")
	for _, dir := range []string{filepath.Join(root, ".git"), cwd} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		config.ProjectPath(root):      "jdk = '17'",
		config.ProjectPath(module):    "jdk = '21'\nsettings = './maven/settings.xml'\nlocal_repo = './repository'",
		config.LegacyProjectPath(cwd): "jdk = '8'",
		config.LegacyGlobalPath(home): "[defaults]\njdk = '11'",
	}
	for path, content := range files {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	env := Environment{
		Getwd: func() (string, error) { return cwd, nil }, HomeDir: func() string { return home },
		LoadGlobal: config.LoadGlobal, LoadProject: config.LoadProject,
		LookupEnv: func() map[string]string { return nil },
	}
	got, err := env.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got.ProjectPath != config.ProjectPath(module) || got.Project.JDK != "21" ||
		got.Project.Settings != filepath.Join(module, "maven", "settings.xml") ||
		got.Project.LocalRepo != filepath.Join(module, "repository") || got.Dir != cwd ||
		got.GlobalPath != config.LegacyGlobalPath(home) || got.Global.Defaults.JDK != "11" {
		t.Fatalf("unexpected configuration: %#v", got)
	}
}

func TestEnvironmentUsesOnlyNewPathsAndPreservesJDKDetection(t *testing.T) {
	for _, test := range []struct {
		name, project, override, want string
		detect                        bool
	}{
		{"detected", "", "", "21", true},
		{"project", "17", "", "17", false},
		{"environment", "", "11", "", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			homeDir := t.TempDir()
			projectDir := filepath.Join(homeDir, "project")
			if err := os.Mkdir(projectDir, 0700); err != nil {
				t.Fatal(err)
			}
			detected := false
			environment := Environment{
				Getwd:   func() (string, error) { return projectDir, nil },
				HomeDir: func() string { return homeDir },
				LoadGlobal: func(path string) (config.GlobalConfig, error) {
					if path != filepath.Join(homeDir, ".tavi", "configs", "config.mvn.toml") {
						t.Fatalf("unexpected global path: %s", path)
					}
					return config.GlobalConfig{Defaults: config.DefaultsConfig{JDK: "8"}}, nil
				},
				LoadProject: func(path string) (config.ProjectConfig, error) {
					if path != filepath.Join(projectDir, ".tavi", "configs", "config.mvn.toml") {
						t.Fatalf("unexpected project path: %s", path)
					}
					return config.ProjectConfig{JDK: test.project}, nil
				},
				LookupEnv: func() map[string]string { return map[string]string{"TAVI_JDK": test.override} },
				DetectJDK: func(string) string { detected = true; return "21" },
			}
			ctx, err := environment.Load()
			if err != nil {
				t.Fatal(err)
			}
			if detected != test.detect || ctx.Project.JDK != test.want {
				t.Fatalf("changed selection behavior: %#v, detected=%v", ctx.Project, detected)
			}
		})
	}
}
