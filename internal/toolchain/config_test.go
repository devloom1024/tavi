package toolchain

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tavi/internal/config"
)

func writeConfig(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestLoaderFallbackIsIndependentPerScope(t *testing.T) {
	for _, scope := range []string{"legacy", "new global", "new project", "both"} {
		t.Run(scope, func(t *testing.T) {
			project, home := t.TempDir(), t.TempDir()
			writeConfig(t, config.GlobalPath(home), "[defaults]\njdk='17'\nmaven_home='/legacy-maven'\n[jdks]\n'17'='/legacy-jdk'")
			writeConfig(t, config.ProjectPath(project), "jdk='17'\nmaven='old'")
			newGlobal := scope == "new global" || scope == "both"
			newProject := scope == "new project" || scope == "both"
			if newGlobal {
				writeConfig(t, config.Path(home, config.ToolchainFile), "[defaults]\njdk='21'\nmaven='3.9'\n[jdks]\n'21'='/jdk21'\n[mavens]\n'3.9'='/maven39'")
			}
			if newProject {
				writeConfig(t, config.Path(project, config.ToolchainFile), "")
			}
			got, err := (Loader{}).Load(project, home, nil)
			if err != nil {
				t.Fatal(err)
			}
			if newGlobal {
				if got.Global.Defaults.MavenHome != "" || got.Global.JDKs["17"] != "" || got.Global.Defaults.Maven != "3.9" {
					t.Fatal("legacy global fields revived", got)
				}
			} else if got.Global.Defaults.MavenHome != "/legacy-maven" {
				t.Fatal(got)
			}
			if newProject {
				if got.Project.JDK != "" || got.Project.Maven != "" {
					t.Fatal("legacy project fields revived", got)
				}
			} else if got.Project.JDK != "17" || got.Project.Maven != "old" {
				t.Fatal(got)
			}
		})
	}
}

func TestLoaderInvalidNewFileNeverFallsBack(t *testing.T) {
	for _, name := range []string{"global syntax", "project syntax", "global unknown field", "project unknown field"} {
		t.Run(name, func(t *testing.T) {
			project, home := t.TempDir(), t.TempDir()
			writeConfig(t, config.GlobalPath(home), "[defaults]\njdk='17'")
			writeConfig(t, config.ProjectPath(project), "jdk='17'")
			dir := project
			if strings.HasPrefix(name, "global") {
				dir = home
			}
			text := "jdk=["
			if strings.Contains(name, "unknown") {
				text = "settings='./settings.xml'"
			}
			path := config.Path(dir, config.ToolchainFile)
			writeConfig(t, path, text)
			if _, err := (Loader{}).Load(project, home, nil); err == nil || !strings.Contains(err.Error(), config.ToolchainFile) {
				t.Fatal("bad shared file ignored", err)
			}
		})
	}
}

func TestLoaderFindsNearestModuleAndStopsAtGitBoundary(t *testing.T) {
	outer, home := t.TempDir(), t.TempDir()
	root := filepath.Join(outer, "repo")
	module := filepath.Join(root, "module")
	cwd := filepath.Join(module, "src")
	for _, path := range []string{cwd, filepath.Join(root, ".git")} {
		if err := os.MkdirAll(path, 0700); err != nil {
			t.Fatal(err)
		}
	}
	writeConfig(t, config.Path(outer, config.ToolchainFile), "jdk='8'")
	writeConfig(t, config.Path(root, config.ToolchainFile), "jdk='17'")
	writeConfig(t, config.Path(module, config.ToolchainFile), "jdk='21'")
	got, err := (Loader{}).Load(cwd, home, nil)
	if err != nil || got.Project.JDK != "21" || got.ProjectPath != config.Path(module, config.ToolchainFile) {
		t.Fatal(got, err)
	}
	os.Remove(config.Path(module, config.ToolchainFile))
	os.Remove(config.Path(root, config.ToolchainFile))
	got, err = (Loader{}).Load(cwd, home, nil)
	if err != nil || got.Project.JDK != "" {
		t.Fatal("escaped Git boundary", got, err)
	}
}

func TestSharedJDKResolutionWithoutMaven(t *testing.T) {
	project, home := t.TempDir(), t.TempDir()
	writeConfig(t, config.Path(home, config.ToolchainFile), "[defaults]\njdk='17'\nmaven='missing'\n[jdks]\n'17'='/jdk17'\n'21'='/jdk21'")
	writeConfig(t, config.Path(project, config.ToolchainFile), "jdk='17'")
	got, err := (Loader{}).Load(project, home, map[string]string{"TAVI_JDK": "21"})
	if err != nil {
		t.Fatal(err)
	}
	java, err := got.Java(map[string]string{"TAVI_JDK": "21"})
	if err != nil || java.Home != filepath.Clean("/jdk21") || java.Source != "env" {
		t.Fatal(java, err)
	}
	if _, err = ResolveMaven(got.Project.Maven, got.Global, nil); err == nil {
		t.Fatal("unregistered Maven accepted")
	}
}

func TestMavenSelectionPrecedenceAndExplicitErrors(t *testing.T) {
	g := Global{Defaults: Defaults{Maven: "default"}, Mavens: map[string]string{"default": "/default", "project": "/project", "env": "/env"}}
	for _, tc := range []struct {
		project      string
		env          map[string]string
		home, source string
	}{
		{"project", map[string]string{"TAVI_MAVEN": "env", "TAVI_MAVEN_HOME": "/direct"}, "/env", "env"},
		{"project", map[string]string{"TAVI_MAVEN_HOME": "/direct"}, "/project", "project"},
		{"", map[string]string{"TAVI_MAVEN_HOME": "/direct"}, "/direct", "env"},
		{"", nil, "/default", "global"},
	} {
		got, err := ResolveMaven(tc.project, g, tc.env)
		if err != nil || got.Home != filepath.Clean(tc.home) || got.Source != tc.source {
			t.Fatal(got, err)
		}
	}
	if _, err := ResolveMaven("missing", g, map[string]string{"MAVEN_HOME": "/fallback"}); err == nil {
		t.Fatal("unknown version fell back to home")
	}
	if got, err := ResolveMaven("", Global{Defaults: Defaults{MavenHome: "/legacy"}}, map[string]string{"MAVEN_HOME": "/fallback"}); err != nil || got.Home != filepath.Clean("/legacy") {
		t.Fatal(got, err)
	}
}
