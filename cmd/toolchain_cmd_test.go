package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"tavi/internal/config"
	"tavi/internal/tools/maven"
)

func toolchainTestDeps(t *testing.T) (string, string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_DIRS", t.TempDir())
	original := deps
	t.Cleanup(func() { deps = original })
	home := t.TempDir()
	project := filepath.Join(home, "project")
	if err := os.Mkdir(project, 0700); err != nil {
		t.Fatal(err)
	}
	deps.getwd = func() (string, error) { return project, nil }
	deps.userHomeDir = func() string { return home }
	deps.lookupEnv = func() map[string]string { return map[string]string{} }
	deps.detectJDKVersion = func(string) string { return "" }
	return project, home
}

func writeTestConfig(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestToolchainInfoUsesSharedConfigWithoutMavenSettings(t *testing.T) {
	project, home := toolchainTestDeps(t)
	writeTestConfig(t, config.UserPath(home, config.ToolchainFile), "[defaults]\njdk='17'\nmaven='3.9'\n[jdks]\n'17'='/jdk17'\n'21'='/jdk21'\n[mavens]\n'3.9'='/maven39'")
	writeTestConfig(t, config.Path(project, config.ToolchainFile), "jdk='21'")
	writeTestConfig(t, config.ProjectPath(project), "invalid = [")
	writeTestConfig(t, config.GlobalPath(home), "also = [")
	cmd := NewRootCmd()
	var out bytes.Buffer
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"toolchain", "info"})
	if err := cmd.Execute(); err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"Toolchain resolution", filepath.Clean("/jdk21"), "[project]", filepath.Clean("/maven39"), "[global]", config.ToolchainFile} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("missing %q: %s", want, &out)
		}
	}
	if strings.Contains(out.String(), "\nSettings") {
		t.Fatal("toolchain info leaked Maven-specific settings")
	}
	if _, _, err := resolveCommandConfig(); err == nil {
		t.Fatal("Maven ignored invalid execution settings")
	}
	cmd = NewRootCmd()
	out.Reset()
	cmd.SetOut(&out)
	cmd.SetArgs([]string{"toolchain", "list"})
	if err := cmd.Execute(); err != nil || !strings.Contains(out.String(), "21") {
		t.Fatal(out.String(), err)
	}
}

func TestToolchainInfoDetectsJDKAndReportsUserSource(t *testing.T) {
	project, home := toolchainTestDeps(t)
	writeTestConfig(t, config.UserPath(home, config.ToolchainFile), "[jdks]\n'21'='/jdk21'")
	deps.detectJDKVersion = func(string) string { return "21" }
	var out bytes.Buffer
	c := NewRootCmd()
	c.SetOut(&out)
	c.SetArgs([]string{"toolchain", "info"})
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "[detected]") || !strings.Contains(out.String(), config.UserPath(home, config.ToolchainFile)) {
		t.Fatal(out.String())
	}
	if _, err := os.Stat(config.Path(project, config.ToolchainFile)); !os.IsNotExist(err) {
		t.Fatal("inspection wrote configuration")
	}
}

func TestToolchainInitWritesOnlySharedSelection(t *testing.T) {
	project, home := toolchainTestDeps(t)
	for _, global := range []bool{false, true} {
		c := NewRootCmd()
		c.SetIn(strings.NewReader("21\n3.9\n"))
		var out bytes.Buffer
		c.SetOut(&out)
		args := []string{"toolchain", "init"}
		path := config.Path(project, config.ToolchainFile)
		mavenPath := config.ProjectPath(project)
		if global {
			args = append(args, "--global")
			path = config.UserPath(home, config.ToolchainFile)
			mavenPath = config.GlobalPath(home)
			c.SetIn(strings.NewReader("21\n/jdk21\n3.9\n/maven39\n"))
		}
		c.SetArgs(args)
		if err := c.Execute(); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(string(data), "21") || !strings.Contains(string(data), "3.9") || strings.Contains(string(data), "settings") || strings.Contains(string(data), "maven_home") {
			t.Fatal(string(data))
		}
		if _, err = os.Stat(mavenPath); !os.IsNotExist(err) {
			t.Fatal("init wrote Maven settings")
		}
		if !strings.Contains(out.String(), path) {
			t.Fatal("init did not print path", &out)
		}
	}
	g, _, err := sharedLoader().LoadGlobal(home)
	if err != nil || g.Defaults.Maven != "3.9" || g.Mavens["3.9"] != "/maven39" {
		t.Fatal(g, err)
	}
}

func TestToolchainInitProtectsExistingSelectionBeforePrompt(t *testing.T) {
	for _, name := range []string{"project", "user"} {
		t.Run(name, func(t *testing.T) {
			project, home := toolchainTestDeps(t)
			args := []string{"toolchain", "init"}
			path, content := config.Path(project, config.ToolchainFile), "jdk='17'"
			if name == "user" {
				path = config.UserPath(home, config.ToolchainFile)
				content = "[defaults]\njdk='17'"
				args = append(args, "--global")
			}
			writeTestConfig(t, path, content)
			deps.promptInit = func(*cobra.Command, bool) (promptAnswers, error) {
				t.Fatal("prompted before overwrite check")
				return promptAnswers{}, nil
			}
			c := NewRootCmd()
			c.SetArgs(args)
			if err := c.Execute(); err == nil || !strings.Contains(err.Error(), "already exists") {
				t.Fatal(err)
			}
			data, _ := os.ReadFile(path)
			if string(data) != content {
				t.Fatal("existing file changed")
			}
		})
	}
}

func TestToolchainInitAllowsSeparateMavenSettings(t *testing.T) {
	project, _ := toolchainTestDeps(t)
	path := config.ProjectPath(project)
	writeTestConfig(t, path, "settings='./settings.xml'")
	c := NewRootCmd()
	c.SetIn(strings.NewReader("17\n3.9\n"))
	c.SetOut(&bytes.Buffer{})
	c.SetArgs([]string{"toolchain", "init"})
	if err := c.Execute(); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "settings='./settings.xml'" {
		t.Fatal("Maven settings changed")
	}
}

func TestMavenComposesSharedSelectionAndExecutionSettings(t *testing.T) {
	project, home := toolchainTestDeps(t)
	deps.resolve = maven.Resolve
	writeTestConfig(t, config.UserPath(home, config.ToolchainFile), "[defaults]\njdk='21'\nmaven='3.9'\n[jdks]\n'21'='/jdk21'\n[mavens]\n'3.9'='/maven39'")
	writeTestConfig(t, config.Path(project, config.ToolchainFile), "jdk='21'")
	writeTestConfig(t, config.ProjectPath(project), "jdk='invalid'\nmaven='invalid'\nsettings='./settings.xml'\nlocal_repo='./repo'")
	_, got, err := resolveCommandConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got.JavaCmd == "" || got.MavenHome != filepath.Clean("/maven39") || got.Settings != filepath.Join(project, "settings.xml") || got.LocalRepo != filepath.Join(project, "repo") {
		t.Fatal(got)
	}
	writeTestConfig(t, config.Path(project, config.ToolchainFile), "")
	_, got, err = resolveCommandConfig()
	if err != nil || got.JavaCmdSource != "global" {
		t.Fatal(got, err)
	}
}

func TestToolchainGlobalInitRequiresVersionAndHomePairs(t *testing.T) {
	_, home := toolchainTestDeps(t)
	c := NewRootCmd()
	c.SetOut(&bytes.Buffer{})
	c.SetIn(strings.NewReader("21\n\n\n\n"))
	c.SetArgs([]string{"toolchain", "init", "--global"})
	if err := c.Execute(); err == nil {
		t.Fatal("created an unregistered default")
	}
	if _, err := os.Stat(config.UserPath(home, config.ToolchainFile)); !os.IsNotExist(err) {
		t.Fatal("wrote invalid configuration")
	}
}
