package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestMCPIntegrationCLI(t *testing.T) {
	t.Setenv("JAVA_HOME", "")
	t.Setenv("MAVEN_HOME", "")
	t.Setenv("M2_HOME", "")
	p := fixtureProvider(t)
	project := t.TempDir()
	os.Mkdir(filepath.Join(project, ".git"), 0700)
	fixtureConfig(t, p, project, "60s")
	cleanupWorkers(t, p, project)
	binary := filepath.Join(t.TempDir(), "tavi")
	if runtime.GOOS == "windows" {
		binary += ".exe"
	}
	build := exec.Command("go", "build", "-o", binary, "../..")
	if out, e := build.CombinedOutput(); e != nil {
		t.Fatalf("build: %s %v", out, e)
	}
	run := func(dir, input string, args ...string) (string, string, int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		c := exec.CommandContext(ctx, binary, args...)
		c.Dir = dir
		if input != "" {
			c.Stdin = strings.NewReader(input)
		}
		var stdout, stderr bytes.Buffer
		c.Stdout = &stdout
		c.Stderr = &stderr
		err := c.Run()
		code := 0
		if err != nil {
			if x, ok := err.(*exec.ExitError); ok {
				code = x.ExitCode()
			} else {
				t.Fatal(err)
			}
		}
		return stdout.String(), stderr.String(), code
	}
	out, err, code := run(project, "", "mcp", "--json", "info", "fixture")
	if code != 0 || !json.Valid([]byte(out)) || !strings.Contains(out, `"instance"`) {
		t.Fatal(out, err, code)
	}
	// UI locale changes reuse the live worker and preserve MCP payloads exactly.
	englishDiscovery := out
	_, englishJSONError, englishJSONCode := run(project, "", "mcp", "--json", "call", "fixture", "echo", "[]")
	englishPayload, _, englishPayloadCode := run(project, "", "mcp", "call", "fixture", "echo", `{"message":"request timed out"}`)
	if englishPayloadCode != 0 {
		t.Fatal("English payload failed")
	}
	t.Setenv("TAVI_LANG", "zh-CN")
	out, err, code = run(project, "", "mcp", "--help")
	if code != 0 || !strings.Contains(out, "可用命令：") || strings.Contains(out, "Global 选项") {
		t.Fatal(out, err, code)
	}
	out, err, code = run(project, "", "mcp", "--json", "info", "fixture")
	if code != 0 || out != englishDiscovery {
		t.Fatal("language changed discovery payload", out, err, code)
	}
	_, chineseJSONError, chineseJSONCode := run(project, "", "mcp", "--json", "call", "fixture", "echo", "[]")
	if englishJSONCode != 2 || chineseJSONCode != 2 || englishJSONError != chineseJSONError {
		t.Fatal("locale changed machine diagnostics", englishJSONError, chineseJSONError)
	}
	out, err, code = run(project, "", "mcp", "call", "fixture", "echo", `{"message":"request timed out"}`)
	if code != 0 || out != englishPayload {
		t.Fatal("tool result was translated", out, err, code)
	}
	out, err, code = run(project, "", "mcp", "--json", "status")
	var localizedStates []State
	if e := json.Unmarshal([]byte(out), &localizedStates); e != nil || code != 0 || len(localizedStates) != 1 {
		t.Fatal(out, err, code, e)
	}
	starts, _ := os.ReadFile(filepath.Join(project, "starts"))
	if len(strings.Fields(string(starts))) != 1 {
		t.Fatal("language change started a new server", string(starts))
	}
	_, err, code = run(project, "", "mcp", "call", "fixture", "echo", "[]")
	if code != 2 || !strings.Contains(err, "工具参数必须为 JSON 对象") {
		t.Fatal(err, code)
	}
	t.Setenv("TAVI_LANG", "en")
	child := filepath.Join(project, "src")
	os.Mkdir(child, 0700)
	out, err, code = run(child, "", "mcp", "info", "fixture", "echo")
	if code != 0 || !json.Valid([]byte(out)) || !strings.Contains(out, "inputSchema") {
		t.Fatal(out, err, code)
	}
	request := `{"n":9007199254740993,"message":"中文 'quoted'"}`
	out, err, code = run(child, request, "mcp", "call", "fixture", "echo")
	if code != 0 || !json.Valid([]byte(out)) || !strings.Contains(out, "9007199254740993") || !strings.Contains(out, "image/png") {
		t.Fatal(out, err, code)
	}
	starts, _ = os.ReadFile(filepath.Join(project, "starts"))
	if len(strings.Fields(string(starts))) != 1 {
		t.Fatal("changing the caller directory started a new server with the same configured cwd", string(starts))
	}
	starts, _ = os.ReadFile(filepath.Join(project, "starts"))
	if len(strings.Fields(string(starts))) != 1 {
		t.Fatal("changing the caller directory started a new server with the same configured cwd", string(starts))
	}
	starts, _ = os.ReadFile(filepath.Join(project, "starts"))
	if len(strings.Fields(string(starts))) != 1 {
		t.Fatal("changing the caller directory started a new server with the same configured cwd", string(starts))
	}
	out, err, code = run(project, "", "mcp", "call", "fixture", "fail", "{}")
	if code != 4 || !json.Valid([]byte(out)) || !strings.Contains(out, `"isError": true`) {
		t.Fatal(out, err, code)
	}
	args := filepath.Join(project, "args.json")
	put(t, args, request)
	out, err, code = run(project, "", "mcp", "--no-daemon", "call", "fixture", "echo", "--args-file", args)
	if code != 0 || !strings.Contains(out, "9007199254740993") {
		t.Fatal(out, err, code)
	}
	_, jsonError, jsonCode := run(project, "", "mcp", "--json", "call", "fixture", "echo", "[]")
	if jsonCode != 2 || !json.Valid([]byte(jsonError)) {
		t.Fatal("structured diagnostic invalid", jsonError, jsonCode)
	}
	_, _, code = run(project, "", "mcp", "call", "fixture", "echo", "[]")
	if code != 2 {
		t.Fatal("bad JSON did not return 2", code)
	}
	_, _, code = run(project, "", "mcp", "--timeout", "100ms", "call", "fixture", "sleep", `{"millis":2000}`)
	if code != 124 {
		t.Fatal("timeout did not return 124", code)
	}
	out, err, code = run(project, "", "mcp", "--json", "status")
	if code != 0 || !json.Valid([]byte(out)) || strings.Contains(out, `"secret"`) {
		t.Fatal(out, err, code)
	}
	var states []State
	if e := json.Unmarshal([]byte(out), &states); e != nil || len(states) != 1 {
		t.Fatal(out, e)
	}
	id := states[0].ID
	out, err, code = run(project, "", "mcp", "--json", "start", "fixture")
	var started OperationResult
	if e := json.Unmarshal([]byte(out), &started); e != nil || code != 0 || started.Result != "already_running" || started.State.ID != id {
		t.Fatal(out, err, code, e)
	}
	out, err, code = run(project, "", "mcp", "--json", "status", "--id", id)
	if code != 0 || !strings.Contains(out, id) {
		t.Fatal(out, err, code)
	}
	out, err, code = run(project, "", "mcp", "--json", "restart", "fixture")
	if e := json.Unmarshal([]byte(out), &started); e != nil || code != 0 || started.Result != "restarted" || started.State.ID == id {
		t.Fatal(out, err, code, e)
	}
	// status/stop filter metadata without requiring configuration parsing.
	configPath := filepath.Join(project, "mcp_servers.json")
	configBytes, _ := os.ReadFile(configPath)
	put(t, configPath, "broken")
	out, err, code = run(project, "", "mcp", "--config", configPath, "--json", "status")
	if code != 0 || !strings.Contains(out, started.State.ID) {
		t.Fatal(out, err, code)
	}
	put(t, configPath, string(configBytes))
	for _, args := range [][]string{
		{"mcp", "status", "fixture", "--id", id},
		{"mcp", "--no-daemon", "start", "fixture"},
		{"mcp", "--no-daemon", "status"},
		{"mcp", "restart", "fixture", "--drain-timeout", "0"},
		{"mcp", "start"},
	} {
		if _, _, code = run(project, "", args...); code != 2 {
			t.Fatal("invalid management options accepted", args, code)
		}
	}
	out, err, code = run(project, "", "mcp", "--json", "stop", "--id", started.State.ID)
	if code != 0 {
		t.Fatal(out, err, code)
	}
	var stopped []OperationResult
	if e := json.Unmarshal([]byte(out), &stopped); e != nil || len(stopped) != 1 || stopped[0].Result != "stopped" {
		t.Fatal(out, e)
	}

	// Per-server configuration errors do not hide successful discovery results.
	configFile := filepath.Join(project, "mcp_servers.json")
	data, _ := os.ReadFile(configFile)
	var config map[string]map[string]json.RawMessage
	json.Unmarshal(data, &config)
	config["mcpServers"]["broken"] = json.RawMessage(`{"command":"${TAVI_TEST_UNSET_TOKEN}"}`)
	encoded, _ := json.Marshal(config)
	put(t, configFile, string(encoded))
	os.Unsetenv("TAVI_TEST_UNSET_TOKEN")
	out, err, code = run(project, "", "mcp", "--json", "info")
	if code != 3 || !json.Valid([]byte(out)) || !strings.Contains(out, "MISSING_ENV_VAR") || !strings.Contains(out, `"instance"`) {
		t.Fatal(out, err, code)
	}
	out, err, code = run(project, "", "mcp", "info", "fixture")
	if code != 0 {
		t.Fatal(out, err, code)
	}

	// No JVM/Maven setup is needed for MCP commands, nor do old CLI syntaxes return.
	_, _, code = run(project, "", "mcp", "call", "fixture", "echo", "{}", "--args-file", args)
	if code != 2 {
		t.Fatal("conflicting input sources accepted")
	}
	_, _, code = run(project, "", "clean", "install")
	if code != 1 {
		t.Fatal("implicit Maven entrypoint accepted")
	}
	// Unreachable live workers must never be printed as successfully stopped.
	s := State{ID: randomID(), Key: digest("unavailable"), Slot: digest("unavailable-slot"), Name: "unavailable", Project: project, PID: os.Getpid(), Token: randomID(), Started: time.Now()}
	s.Endpoint = endpoint(p.Runtime, s.Key)
	if e := saveState(p.Runtime, s); e != nil {
		t.Fatal(e)
	}
	defer os.Remove(statePath(p.Runtime, s.Key))
	out, err, code = run(project, "", "mcp", "stop", "unavailable")
	if code != 3 || !strings.Contains(out, "Failed unavailable") || strings.Contains(out, "Stopped unavailable") {
		t.Fatal(out, err, code)
	}
	out, err, code = run(project, "", "mcp", "--json", "stop", "unavailable")
	if e := json.Unmarshal([]byte(out), &stopped); e != nil || code != 3 || len(stopped) != 1 || stopped[0].Result != "failed" {
		t.Fatal(out, err, code, e)
	}
}
