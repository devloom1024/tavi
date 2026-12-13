package application

import (
	"os"
	"path/filepath"
	"testing"

	"tavi/internal/config"
)

func TestEnvironmentUsesModuleAndUserPaths(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CONFIG_DIRS", "")
	root, home := t.TempDir(), t.TempDir()
	module := filepath.Join(root, "module")
	cwd := filepath.Join(module, "src")
	for _, dir := range []string{filepath.Join(root, ".git"), cwd} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	files := map[string]string{
		config.Path(root, config.ToolchainFile):     "jdk = '17'",
		config.Path(module, config.ToolchainFile):   "jdk = '21'",
		config.UserPath(home, config.ToolchainFile): "[defaults]\njdk = '11'",
		config.ProjectPath(module):                  "settings = './maven/settings.xml'\nlocal_repo = './repository'",
		config.GlobalPath(home):                     "[defaults]\nsettings = 'global.xml'",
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
		got.GlobalPath != config.GlobalPath(home) || got.Global.Defaults.JDK != "11" {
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
			t.Setenv("XDG_CONFIG_HOME", "")
			t.Setenv("XDG_CONFIG_DIRS", "")
			homeDir := t.TempDir()
			projectDir := filepath.Join(homeDir, "project")
			if err := os.Mkdir(projectDir, 0700); err != nil {
				t.Fatal(err)
			}
			if test.project != "" {
				path := config.Path(projectDir, config.ToolchainFile)
				if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("jdk = '"+test.project+"'"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			detected := false
			environment := Environment{
				Getwd:   func() (string, error) { return projectDir, nil },
				HomeDir: func() string { return homeDir },
				LoadGlobal: func(path string) (config.GlobalConfig, error) {
					if path != config.GlobalPath(homeDir) {
						t.Fatalf("unexpected global path: %s", path)
					}
					return config.GlobalConfig{Defaults: config.DefaultsConfig{JDK: "8"}}, nil
				},
				LoadProject: func(path string) (config.ProjectConfig, error) {
					if path != filepath.Join(projectDir, ".tavi", "configs", "config.mvn.toml") {
						t.Fatalf("unexpected project path: %s", path)
					}
					return config.ProjectConfig{}, nil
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
