package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"tavi/internal/config"
	"tavi/internal/configview"
)

func TestConfigRegistersModuleOnce(t *testing.T) {
	for _, args := range [][]string{{"example"}, {"config", "example"}, {"config"}} {
		root := &cobra.Command{Use: "tavi"}
		registerModules(root, commandModule{
			command: &cobra.Command{
				Use: "example",
				Run: func(c *cobra.Command, _ []string) { c.Println("run example") },
			},
			config: newConfigQuery("example", "Show example configuration", func(detail bool) (configview.Report, error) {
				var report configview.Report
				if detail {
					report.Add("example detail", "value", "")
				} else {
					report.Add("example summary", "value", "")
				}
				return report, nil
			}),
		})
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetArgs(args)
		err := root.Execute()
		want := map[string]string{"example": "run example", "config example": "example detail", "config": "example summary"}
		if err != nil || !strings.Contains(out.String(), want[strings.Join(args, " ")]) {
			t.Fatalf("%v: %s, %v", args, &out, err)
		}
	}
}

func TestConfigMavenReportsSourcesWithoutLaunching(t *testing.T) {
	projectDir, userDir := toolchainTestDeps(t)
	moduleDir := filepath.Join(projectDir, "module")
	cwd := filepath.Join(moduleDir, "src")
	if err := os.MkdirAll(filepath.Join(projectDir, ".git"), 0700); err != nil {
		t.Fatal(err)
	}
	deps.getwd = func() (string, error) { return cwd, nil }
	deps.detectJDKVersion = nil
	deps.lookupEnv = func() map[string]string {
		return map[string]string{"TAVI_LOCAL_REPO": "repo", "M2_HOME": filepath.Join(userDir, "maven")}
	}
	deps.executeCommand = func(*exec.Cmd) error {
		t.Fatal("configuration query launched a command")
		return nil
	}
	jdkConfig := filepath.Join(cwd, ".java-version")
	writeTestConfig(t, jdkConfig, "21")
	userToolchain := config.UserPath(userDir, config.ToolchainFile)
	writeTestConfig(t, userToolchain, "[jdks]\n'21'='/missing-jdk'")
	mavenFile := config.ProjectPath(moduleDir)
	writeTestConfig(t, mavenFile, "settings = './settings.xml'")
	writeTestConfig(t, filepath.Join(cwd, ".mvn", "jvm.config"), "-Dpassword=hidden-value\n\n-Xmx1g\n")
	t.Setenv("TAVI_LANG", "en")
	var out, diag bytes.Buffer
	err := Execute(context.Background(), []string{"config", "mvn"}, nil, &out, &diag)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		jdkConfig, userToolchain, "jdks.21", "M2_HOME",
		mavenFile, filepath.Join(moduleDir, "settings.xml"),
		"TAVI_LOCAL_REPO", filepath.Join(cwd, "repo"), "JVM argument count  2",
	} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q from %s", want, &out)
		}
	}
	if strings.Contains(out.String()+diag.String(), "hidden-value") || !strings.Contains(diag.String(), "java executable not found") {
		t.Fatalf("stdout=%s, stderr=%s", &out, &diag)
	}
	out.Reset()
	err = Execute(context.Background(), []string{"--dry-run", "config", "mvn"}, nil, &out, &diag)
	if err == nil || out.Len() != 0 {
		t.Fatalf("Maven query accepted execution flag: %s, %v", &out, err)
	}
}

func TestConfigOverviewContinuesAfterMalformedConfig(t *testing.T) {
	projectDir, userDir := toolchainTestDeps(t)
	t.Chdir(projectDir)
	t.Setenv("USERPROFILE", userDir)
	t.Setenv("HOME", userDir)
	t.Setenv("TAVI_MCP_CONFIG", "")
	t.Setenv("TAVI_LANG", "en")
	writeTestConfig(t, config.ProjectPath(projectDir), "invalid = [")
	writeTestConfig(t, config.UserPath(userDir, config.ToolchainFile), "")
	var out, diag bytes.Buffer
	err := Execute(context.Background(), []string{"config"}, nil, &out, &diag)
	if err == nil || !strings.Contains(diag.String(), strconv.Quote(config.ProjectPath(projectDir))) {
		t.Fatalf("expected file diagnostic: %s, %v", &diag, err)
	}
	for _, name := range []string{"mvn", "mcp", "open", "toolchain"} {
		if !strings.Contains("\n"+out.String(), "\n"+name+"\n") {
			t.Errorf("%s section missing from %s", name, &out)
		}
	}
}

func TestConfigMCPUsesExplicitConfigWithoutExposingSecrets(t *testing.T) {
	projectDir, userDir := toolchainTestDeps(t)
	t.Chdir(projectDir)
	t.Setenv("USERPROFILE", userDir)
	t.Setenv("HOME", userDir)
	t.Setenv("TAVI_LANG", "en")
	t.Setenv("TAVI_MCP_CONFIG", "missing.json")
	t.Setenv("TEST_CONFIG_SECRET", "resolved-secret")
	writeTestConfig(t, filepath.Join(projectDir, "local.json"), `{"mcpServers":{"server":{"url":"https://example.test/mcp?token=inline-secret","headers":{"Authorization":"Bearer ${TEST_CONFIG_SECRET}"},"idleTimeout":"42s"}}}`)
	var out, diag bytes.Buffer
	err := Execute(context.Background(), []string{"config", "mcp", "server", "-c", "local.json"}, nil, &out, &diag)
	if err != nil || !strings.Contains(out.String(), "(HTTP)") || !strings.Contains(out.String(), "42s") || !strings.Contains(out.String(), "(--config)") {
		t.Fatalf("stdout=%s, stderr=%s, err=%v", &out, &diag, err)
	}
	for _, secret := range []string{"inline-secret", "resolved-secret", "Authorization", "example.test"} {
		if strings.Contains(out.String()+diag.String(), secret) {
			t.Errorf("configuration output contains %q", secret)
		}
	}
}

func TestMCPDiscoveryWithoutConfig(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)
	t.Setenv("HOME", dir)
	t.Setenv("USERPROFILE", dir)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(dir, "user"))
	t.Setenv("XDG_CONFIG_DIRS", filepath.Join(dir, "system"))
	t.Setenv("TAVI_MCP_CONFIG", "")
	t.Setenv("TAVI_MCP_RUNTIME_DIR", filepath.Join(dir, "runtime"))
	t.Setenv("TAVI_LOG_ENABLED", "false")
	var out, diag bytes.Buffer
	if err := Execute(context.Background(), []string{"mcp", "--json"}, nil, &out, &diag); err != nil {
		t.Fatalf("MCP discovery: %v (%s)", err, &diag)
	}
	var got struct {
		Servers []json.RawMessage `json:"servers"`
		Errors  []json.RawMessage `json:"errors"`
	}
	if err := json.Unmarshal(out.Bytes(), &got); err != nil || got.Servers == nil || got.Errors == nil || len(got.Servers)+len(got.Errors) != 0 {
		t.Fatalf("expected empty discovery, got %s (%v)", &out, err)
	}
	path := config.UserPath(dir, config.MCPFile)
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("discovery should leave the config absent, stat error = %v", err)
	}
	t.Setenv("TAVI_MCP_CONFIG", path)
	err := Execute(context.Background(), []string{"mcp", "--json"}, nil, &out, &diag)
	if err == nil || !strings.Contains(err.Error(), "CONFIG_NOT_FOUND") {
		t.Fatalf("missing explicitly configured file: %v", err)
	}
}
