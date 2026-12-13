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
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CONFIG_DIRS", "")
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
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CONFIG_DIRS", "")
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
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CONFIG_DIRS", "")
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
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("XDG_CONFIG_DIRS", "")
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

func TestHTTPIdentityFingerprintsOnlyTransportEnvAndExpandedConfig(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.mcp.json")
	put(t, path, `{"mcpServers":{"remote":{"url":"https://example.com/mcp","headers":{"Authorization":"Bearer ${MCP_HTTP_TEST_TOKEN}"}}}}`)
	t.Setenv("MCP_HTTP_TEST_TOKEN", "token-1")
	t.Setenv("HTTPS_PROXY", "")
	t.Setenv("SSL_CERT_FILE", "")
	t.Setenv("ANTIGRAVITY_SOURCE_METADATA", "turn-1")
	t.Setenv("UNRELATED_SESSION_VAR", "session-1")

	cfg, err := LoadConfig(path, dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base, err := cfg.Resolve("remote")
	if err != nil {
		t.Fatal(err)
	}

	// Changing unrelated and per-invocation env vars must preserve worker and catalog keys.
	t.Setenv("ANTIGRAVITY_SOURCE_METADATA", "turn-2")
	t.Setenv("UNRELATED_SESSION_VAR", "session-2")
	same, err := cfg.Resolve("remote")
	if err != nil {
		t.Fatal(err)
	}
	if base.Key("bin") != same.Key("bin") {
		t.Fatal("unrelated env invalidated HTTP worker key")
	}
	if catalogPath(base, "bin") != catalogPath(same, "bin") {
		t.Fatal("unrelated env invalidated HTTP catalog path")
	}

	// Changing proxy or TLS cert env vars must invalidate the HTTP worker key.
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:8080")
	proxied, err := cfg.Resolve("remote")
	if err != nil {
		t.Fatal(err)
	}
	if base.Key("bin") == proxied.Key("bin") {
		t.Fatal("HTTPS_PROXY not fingerprinted for HTTP server")
	}
	t.Setenv("HTTPS_PROXY", "")

	t.Setenv("SSL_CERT_FILE", "/tmp/custom-ca.pem")
	customCA, err := cfg.Resolve("remote")
	if err != nil {
		t.Fatal(err)
	}
	if base.Key("bin") == customCA.Key("bin") {
		t.Fatal("SSL_CERT_FILE not fingerprinted for HTTP server")
	}
	t.Setenv("SSL_CERT_FILE", "")

	// Changing an env var referenced by expanded headers must still invalidate the key.
	t.Setenv("MCP_HTTP_TEST_TOKEN", "token-2")
	reauthed, err := cfg.Resolve("remote")
	if err != nil {
		t.Fatal(err)
	}
	if base.Key("bin") == reauthed.Key("bin") {
		t.Fatal("expanded HTTP header token not fingerprinted")
	}
}

func TestStdioIdentityIgnoresVolatileSessionEnvButKeepsRuntimeEnv(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.mcp.json")
	put(t, path, `{"mcpServers":{"local":{"command":"node"}}}`)
	t.Setenv("APP_RUNTIME_FLAG", "v1")
	t.Setenv("SHLVL", "1")
	t.Setenv("OLDPWD", "/tmp/a")
	t.Setenv("TERM_SESSION_ID", "term-a")
	t.Setenv("ANTIGRAVITY_SOURCE_METADATA", "meta-a")
	t.Setenv("TAVI_REQUEST_ID", "req-a")
	t.Setenv("KETTU_MCP_SESSION", "kettu-a")

	cfg, err := LoadConfig(path, dir, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	base, err := cfg.Resolve("local")
	if err != nil {
		t.Fatal(err)
	}

	t.Setenv("SHLVL", "3")
	t.Setenv("OLDPWD", "/tmp/b")
	t.Setenv("TERM_SESSION_ID", "term-b")
	t.Setenv("ANTIGRAVITY_SOURCE_METADATA", "meta-b")
	t.Setenv("TAVI_REQUEST_ID", "req-b")
	t.Setenv("KETTU_MCP_SESSION", "kettu-b")
	same, err := cfg.Resolve("local")
	if err != nil {
		t.Fatal(err)
	}
	if base.Key("bin") != same.Key("bin") {
		t.Fatal("volatile shell/agent env invalidated stdio worker key")
	}
	if catalogPath(base, "bin") != catalogPath(same, "bin") {
		t.Fatal("volatile shell/agent env invalidated stdio catalog path")
	}

	// Non-volatile inherited runtime env must still invalidate stdio worker identity.
	t.Setenv("APP_RUNTIME_FLAG", "v2")
	changed, err := cfg.Resolve("local")
	if err != nil {
		t.Fatal(err)
	}
	if base.Key("bin") == changed.Key("bin") {
		t.Fatal("runtime env change did not invalidate stdio worker key")
	}

	// Explicit server.env override must still invalidate even for a volatile key.
	explicit := base
	explicit.Server.Env = map[string]string{"SHLVL": "9"}
	if base.Key("bin") == explicit.Key("bin") {
		t.Fatal("explicit server env override not fingerprinted")
	}
}
