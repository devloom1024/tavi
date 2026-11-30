package mcpclient

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"tavi/internal/config"
)

func TestStandardConfigPrefersProjectScopeAndUsesModuleCwd(t *testing.T) {
	t.Setenv("TAVI_MCP_CONFIG", "")
	root, home := t.TempDir(), t.TempDir()
	module := filepath.Join(root, "module")
	cwd := filepath.Join(module, "src")
	if err := os.MkdirAll(filepath.Join(root, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	homePath := config.UserPath(home, config.MCPFile)
	put(t, homePath, `{"mcpServers":{"user":{"command":"node"}}}`)
	cfg, err := LoadConfig("", cwd, home)
	if err != nil || len(cfg.Names()) != 1 || cfg.Names()[0] != "user" {
		t.Fatalf("expected user configuration without a project file: %#v, %v", cfg, err)
	}
	modulePath := filepath.Join(module, ".tavi", "configs", "config.mcp.json")
	put(t, modulePath, `{"mcpServers":{"module":{"command":"./server","cwd":"./tools"}}}`)
	cfg, err = LoadConfig("", cwd, home)
	if err != nil || len(cfg.Names()) != 1 || cfg.Names()[0] != "module" {
		t.Fatalf("expected only the new module config: %#v, %v", cfg, err)
	}
	resolved, err := cfg.Resolve("module")
	if err != nil {
		t.Fatal(err)
	}
	moduleDir, err := filepath.EvalSymlinks(module)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(moduleDir, "tools"); resolved.Server.Cwd != want {
		t.Fatalf("cwd = %q, want %q", resolved.Server.Cwd, want)
	}
	put(t, modulePath, "broken")
	if _, err := LoadConfig("", cwd, home); err == nil || !strings.Contains(err.Error(), "config.mcp.json") {
		t.Fatalf("expected a diagnostic naming the invalid file, got %v", err)
	}
}

func put(t *testing.T, path, content string) {
	t.Helper()
	if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(path, []byte(content), 0600); e != nil {
		t.Fatal(e)
	}
}
func TestProjectSelectionAndNoMerge(t *testing.T) {
	t.Setenv("TAVI_MCP_CONFIG", "")
	root := t.TempDir()
	root, _ = filepath.EvalSymlinks(root)
	home := t.TempDir()
	child := filepath.Join(root, "src", "app")
	os.MkdirAll(child, 0700)
	os.Mkdir(filepath.Join(root, ".git"), 0700)
	put(t, config.UserPath(home, config.MCPFile), `{"mcpServers":{"global":{"command":"global"}}}`)
	put(t, config.Path(root, config.MCPFile), `{"mcpServers":{"local":{"command":"node","cwd":"."}}}`)
	cfg, e := LoadConfig("", child, home)
	if e != nil {
		t.Fatal(e)
	}
	if len(cfg.Names()) != 1 || cfg.Names()[0] != "local" {
		t.Fatal(cfg.Names())
	}
	r, e := cfg.Resolve("local")
	if e != nil {
		t.Fatal(e)
	}
	if r.Server.Cwd != root {
		t.Fatalf("cwd=%s", r.Server.Cwd)
	}
	put(t, config.Path(root, config.MCPFile), `broken`)
	if _, e = LoadConfig("", child, home); e == nil {
		t.Fatal("invalid project fell back")
	}
}
func TestExplicitAndEnvironmentSelection(t *testing.T) {
	dir := t.TempDir()
	home := t.TempDir()
	a := filepath.Join(dir, "a.json")
	b := filepath.Join(dir, "b.json")
	put(t, a, `{"mcpServers":{"a":{"command":"node"}}}`)
	put(t, b, `{"mcpServers":{"b":{"url":"https://example.com/mcp"}}}`)
	t.Setenv("TAVI_MCP_CONFIG", a)
	cfg, e := LoadConfig(b, dir, home)
	if e != nil || cfg.Names()[0] != "b" {
		t.Fatal(cfg, e)
	}
	if _, e = LoadConfig("missing", dir, home); e == nil {
		t.Fatal("explicit missing path ignored")
	}
}
func TestSelectedServerValidationAndFiltering(t *testing.T) {
	t.Setenv("TAVI_MCP_CONFIG", "")
	t.Setenv("MCP_TEST_TOKEN", "value")
	dir := t.TempDir()
	put(t, config.Path(dir, config.MCPFile), `{"mcpServers":{"good":{"url":"https://example.com/mcp","headers":{"Authorization":"Bearer ${MCP_TEST_TOKEN}"},"allowedTools":["read_*"],"disabledTools":["read_secret"]},"bad":{"command":"${MCP_TEST_MISSING}"}}}`)
	os.Unsetenv("MCP_TEST_MISSING")
	cfg, e := LoadConfig("", dir, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	r, e := cfg.Resolve("good")
	if e != nil {
		t.Fatal(e)
	}
	if r.Server.Headers["Authorization"] != "Bearer value" || !r.Allows("read_file") || r.Allows("Read_file") || r.Allows("read_secret") || r.Allows("delete_file") {
		t.Fatal(r)
	}
	if _, e = cfg.Resolve("bad"); e == nil {
		t.Fatal("missing variable accepted")
	}
}
func TestParseArgumentsPreservesNumbers(t *testing.T) {
	for _, input := range []string{`null`, `[]`, `{"x":1}garbage`} {
		if _, e := ParseArguments(strings.NewReader(input)); e == nil {
			t.Fatal(input)
		}
	}
	s := `{"n":9007199254740993,"s":"中文"}`
	r, e := ParseArguments(strings.NewReader(s))
	if e != nil || string(r) != s {
		t.Fatal(string(r), e)
	}
}

func TestProjectBoundaryAndUserFallback(t *testing.T) {
	t.Setenv("TAVI_MCP_CONFIG", "")
	outer := t.TempDir()
	root := filepath.Join(outer, "repo")
	child := filepath.Join(root, "sub")
	home := t.TempDir()
	os.MkdirAll(child, 0700)
	os.Mkdir(filepath.Join(root, ".git"), 0700)
	put(t, config.Path(outer, config.MCPFile), `{"mcpServers":{"outside":{"command":"outside"}}}`)
	put(t, config.UserPath(home, config.MCPFile), `{"mcpServers":{"user":{"command":"user"}}}`)
	c, e := LoadConfig("", child, home)
	if e != nil || c.Names()[0] != "user" {
		t.Fatal(c, e)
	}
	// Outside Git, the nearest .tavi/configs directory marks the project boundary.
	standalone := filepath.Join(outer, "plain")
	if err := os.MkdirAll(filepath.Dir(config.Path(standalone, config.MCPFile)), 0o700); err != nil {
		t.Fatal(err)
	}
	c, e = LoadConfig("", standalone, home)
	if e != nil || c.Names()[0] != "user" {
		t.Fatal(c, e)
	}
}
func TestResolvedIdentityIncludesProjectCwdAndEnvironment(t *testing.T) {
	a := Resolved{Name: "same", Project: "A", ConfigPath: "shared", Server: ServerConfig{Cwd: "cwd", Headers: map[string]string{"Authorization": "one"}}}
	b := a
	b.Project = "B"
	if a.Key("") == b.Key("") {
		t.Fatal("shared across projects")
	}
	b = a
	b.Environment = []string{"TOKEN=two"}
	if a.Key("") == b.Key("") {
		t.Fatal("environment not fingerprinted")
	}
	b = a
	b.Server.Headers = map[string]string{"Authorization": "two"}
	if a.Key("") == b.Key("") {
		t.Fatal("HTTP credential not fingerprinted")
	}
}
