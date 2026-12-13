package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"tavi/internal/config"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "__mcp_worker":
			if RunWorker(os.Stdin) != nil {
				os.Exit(3)
			}
			os.Exit(0)
		case "__mock_stdio":
			if path := os.Getenv("MCP_FIXTURE_STARTS"); path != "" {
				appendRecord(path)
			}
			if fixture().Run(context.Background(), &mcp.StdioTransport{}) != nil {
				os.Exit(1)
			}
			os.Exit(0)
		case "__mock_hang":
			if path := os.Getenv("MCP_FIXTURE_PID"); path != "" {
				os.WriteFile(path, []byte(fmt.Sprint(os.Getpid())), 0600)
			}
			io.Copy(io.Discard, os.Stdin)
			os.Exit(0)
		case "__mock_child":
			time.Sleep(24 * time.Hour)
			os.Exit(0)
		}
	}
	os.Setenv("TAVI_LANG", "en")
	os.Exit(m.Run())
}
func appendRecord(path string) {
	f, e := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if e == nil {
		fmt.Fprintln(f, os.Getpid())
		f.Close()
	}
}
func fixture() *mcp.Server {
	instance := randomID()
	options := &mcp.ServerOptions{PageSize: 2, Instructions: "Fixture only"}
	if os.Getenv("MCP_FIXTURE_TOOL_CATALOG") != "" {
		options.SetCacheable = func(_ context.Context, _ mcp.Request, cache *mcp.Cacheable) {
			*cache = mcp.Cacheable{TTLMs: 30000, CacheScope: "private"}
		}
	}
	server := mcp.NewServer(&mcp.Implementation{Name: "tavi-fixture", Version: "1"}, options)
	if lists := os.Getenv("MCP_FIXTURE_LISTS"); lists != "" {
		server.AddReceivingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
			return func(ctx context.Context, method string, request mcp.Request) (mcp.Result, error) {
				if method == "tools/list" {
					appendRecord(lists)
				}
				return next(ctx, method, request)
			}
		})
	}
	for _, name := range []string{"instance", "echo", "sleep", "fail", "disconnect", "spawn_child", "large"} {
		name := name
		server.AddTool(&mcp.Tool{Name: name, Description: "fixture " + name, InputSchema: json.RawMessage(`{"type":"object"}`)}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
			if path := os.Getenv("MCP_FIXTURE_CALLS"); path != "" {
				appendRecord(path)
			}
			var args struct {
				Millis int `json:"millis"`
			}
			json.Unmarshal(req.Params.Arguments, &args)
			text := ""
			result := &mcp.CallToolResult{}
			switch name {
			case "instance":
				cwd, _ := os.Getwd()
				b, _ := json.Marshal(map[string]any{"pid": os.Getpid(), "instance": instance, "cwd": cwd, "value": os.Getenv("MCP_FIXTURE_VALUE"), "args": os.Args[2:]})
				text = string(b)
			case "echo":
				text = string(req.Params.Arguments)
				result.StructuredContent = map[string]any{"ok": true}
				result.Content = []mcp.Content{&mcp.ImageContent{MIMEType: "image/png", Data: []byte{1, 2, 3}}}
			case "sleep":
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-time.After(time.Duration(args.Millis) * time.Millisecond):
				}
				text = "slept"
			case "fail":
				result.IsError = true
				text = "fixture tool failure"
			case "disconnect":
				os.Exit(0)
			case "spawn_child":
				child := exec.Command(os.Args[0], "__mock_child")
				if e := child.Start(); e != nil {
					return nil, e
				}
				go child.Wait()
				text = fmt.Sprintf(`{"pid":%d}`, child.Process.Pid)
			case "large":
				text = strings.Repeat("large-result-", 30000)
			}
			result.Content = append(result.Content, &mcp.TextContent{Text: text})
			return result, nil
		})
	}
	return server
}
func fixtureConfig(t *testing.T, provider Provider, project string, idle string) (*Config, Resolved) {
	t.Helper()
	binary, _ := os.Executable()
	file := config.Path(project, config.MCPFile)
	b, _ := json.Marshal(map[string]any{"mcpServers": map[string]any{"fixture": ServerConfig{Command: binary, Args: []string{"__mock_stdio"}, Cwd: ".", Env: map[string]string{"MCP_FIXTURE_STARTS": filepath.Join(project, "starts"), "MCP_FIXTURE_CALLS": filepath.Join(project, "calls"), "MCP_FIXTURE_VALUE": "value"}, IdleTimeout: idle}}})
	put(t, file, string(b))
	cfg, e := LoadConfig(file, project, t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	r, e := cfg.Resolve("fixture")
	if e != nil {
		t.Fatal(e)
	}
	return cfg, r
}
func fixtureProvider(t *testing.T) Provider {
	t.Helper()
	dir, e := os.MkdirTemp(runtimeBase(), "jt-mcp-")
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	t.Setenv("TAVI_MCP_RUNTIME_DIR", dir)
	p, e := NewProvider()
	if e != nil {
		t.Fatal(e)
	}
	p.ConnectTimeout = 5 * time.Second
	p.StartTimeout = 10 * time.Second
	return p
}
func cleanupWorkers(t *testing.T, p Provider, project string) {
	t.Helper()
	t.Cleanup(func() {
		ctx, done := context.WithTimeout(context.Background(), 8*time.Second)
		defer done()
		p.Stop(ctx, Selector{Project: project})
		waitFor(t, 5*time.Second, func() bool { s, _ := p.Inspect(ctx, Selector{Project: project}); return len(s) == 0 })
	})
}
func waitFor(t *testing.T, timeout time.Duration, check func() bool) {
	t.Helper()
	limit := time.Now().Add(timeout)
	for time.Now().Before(limit) {
		if check() {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("condition did not become true before deadline")
}
func instanceOf(t *testing.T, c Connection) map[string]any {
	t.Helper()
	raw, e := c.Call(context.Background(), "instance", json.RawMessage(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	var result struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	if e = json.Unmarshal(raw, &result); e != nil {
		t.Fatal(e)
	}
	var out map[string]any
	if len(result.Content) == 0 || json.Unmarshal([]byte(result.Content[0].Text), &out) != nil {
		t.Fatalf("bad instance result %s", raw)
	}
	return out
}
func TestMCPIntegrationDirectStdio(t *testing.T) {
	p := fixtureProvider(t)
	p.Direct = true
	project := t.TempDir()
	_, r := fixtureConfig(t, p, project, "60s")
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	c, e := p.Acquire(ctx, r)
	if e != nil {
		t.Fatal(e)
	}
	list, e := c.List(ctx)
	if e != nil || len(list.Tools) != 7 || list.Instructions != "Fixture only" {
		t.Fatalf("pagination/instructions: %#v %v", list, e)
	}
	raw, e := c.Call(ctx, "echo", json.RawMessage(`{"n":9007199254740993,"s":"中文"}`))
	if e != nil || !bytes.Contains(raw, []byte("9007199254740993")) || !bytes.Contains(raw, []byte("structuredContent")) || !bytes.Contains(raw, []byte("image/png")) {
		t.Fatalf("result lost data: %s %v", raw, e)
	}
	raw, e = c.Call(ctx, "fail", json.RawMessage(`{}`))
	var local *Error
	if !errors.As(e, &local) || local.Exit != 4 || !bytes.Contains(raw, []byte(`"isError":true`)) {
		t.Fatalf("tool error: %s %v", raw, e)
	}
	pid := int(instanceOf(t, c)["pid"].(float64))
	c.Close()
	waitFor(t, time.Second, func() bool { return !processAlive(pid) })
}
func TestMCPIntegrationWorkerReuseAndConcurrentStart(t *testing.T) {
	p := fixtureProvider(t)
	project := t.TempDir()
	_, r := fixtureConfig(t, p, project, "60s")
	cleanupWorkers(t, p, project)
	var wg sync.WaitGroup
	ids := make(chan string, 6)
	errs := make(chan error, 6)
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c, e := p.Acquire(context.Background(), r)
			if e != nil {
				errs <- e
				return
			}
			defer c.Close()
			raw, e := c.Call(context.Background(), "instance", json.RawMessage(`{}`))
			if e != nil {
				errs <- e
				return
			}
			ids <- string(raw)
		}()
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	close(ids)
	first := ""
	for id := range ids {
		if first == "" {
			first = id
		}
		if first != id {
			t.Fatal("concurrent calls created distinct servers")
		}
	}
	starts, _ := os.ReadFile(filepath.Join(project, "starts"))
	if len(strings.Fields(string(starts))) != 1 {
		t.Fatalf("started %s", starts)
	}
	states, e := p.Inspect(context.Background(), Selector{Project: project})
	if e != nil || len(states) != 1 {
		t.Fatalf("states %v %v", states, e)
	}
	b, _ := json.Marshal(states)
	if states[0].Token != "" || bytes.Contains(b, []byte(`"secret"`)) || bytes.Contains(b, []byte(`"token"`)) {
		t.Fatal("status leaked token")
	}
}
func TestMCPIntegrationIdleAndLongRequest(t *testing.T) {
	p := fixtureProvider(t)
	project := t.TempDir()
	_, r := fixtureConfig(t, p, project, "200ms")
	cleanupWorkers(t, p, project)
	c, e := p.Acquire(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	first := instanceOf(t, c)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, e = c.Call(ctx, "sleep", json.RawMessage(`{"millis":650}`)); e != nil {
		t.Fatal("idle killed active request:", e)
	}
	if second := instanceOf(t, c); first["instance"] != second["instance"] {
		t.Fatal("server changed during active request")
	}
	c.Close()
	waitFor(t, 5*time.Second, func() bool { s, _ := p.Inspect(context.Background(), Selector{Project: project}); return len(s) == 0 })
	c, e = p.Acquire(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if second := instanceOf(t, c); first["instance"] == second["instance"] {
		t.Fatal("idle server was not recycled")
	}
}
func TestMCPIntegrationProjectAndConfigurationIsolation(t *testing.T) {
	p := fixtureProvider(t)
	a := t.TempDir()
	b := t.TempDir()
	_, ra := fixtureConfig(t, p, a, "60s")
	_, rb := fixtureConfig(t, p, b, "60s")
	cleanupWorkers(t, p, a)
	cleanupWorkers(t, p, b)
	ca, e := p.Acquire(context.Background(), ra)
	if e != nil {
		t.Fatal(e)
	}
	defer ca.Close()
	cb, e := p.Acquire(context.Background(), rb)
	if e != nil {
		t.Fatal(e)
	}
	defer cb.Close()
	before := instanceOf(t, ca)
	if before["instance"] == instanceOf(t, cb)["instance"] {
		t.Fatal("projects shared server")
	}
	changed := ra
	changed.Server.Env = map[string]string{"MCP_FIXTURE_VALUE": "new"}
	for i, v := range changed.Environment {
		if strings.HasPrefix(v, "MCP_FIXTURE_VALUE=") {
			changed.Environment = append([]string(nil), changed.Environment...)
			changed.Environment[i] = "MCP_FIXTURE_VALUE=new"
		}
	}
	fresh, e := p.Acquire(context.Background(), changed)
	if e != nil {
		t.Fatal(e)
	}
	defer fresh.Close()
	after := instanceOf(t, fresh)
	if before["instance"] == after["instance"] || after["value"] != "new" {
		t.Fatal("configuration was not invalidated", after)
	}
}
func TestMCPIntegrationLostResponseIsNotReplayed(t *testing.T) {
	p := fixtureProvider(t)
	project := t.TempDir()
	_, r := fixtureConfig(t, p, project, "60s")
	cleanupWorkers(t, p, project)
	c, e := p.Acquire(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	ctx, done := context.WithTimeout(context.Background(), 5*time.Second)
	defer done()
	_, e = c.Call(ctx, "disconnect", json.RawMessage(`{}`))
	var local *Error
	if !errors.As(e, &local) || local.Code != "CALL_OUTCOME_UNKNOWN" {
		t.Fatalf("expected unknown outcome, got %v", e)
	}
	calls, _ := os.ReadFile(filepath.Join(project, "calls"))
	if len(strings.Fields(string(calls))) != 1 {
		t.Fatalf("call replayed: %s", calls)
	}
}
func TestMCPIntegrationCancellationAndTreeCleanup(t *testing.T) {
	p := fixtureProvider(t)
	project := t.TempDir()
	_, r := fixtureConfig(t, p, project, "60s")
	cleanupWorkers(t, p, project)
	c, e := p.Acquire(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	ctx, done := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer done()
	_, e = c.Call(ctx, "sleep", json.RawMessage(`{"millis":5000}`))
	var local *Error
	if !errors.As(e, &local) || local.Exit != 124 {
		t.Fatal("timeout not reported", e)
	}
	// Subsequent calls still use the shared connection.
	parent := int(instanceOf(t, c)["pid"].(float64))
	raw, e := c.Call(context.Background(), "spawn_child", json.RawMessage(`{}`))
	if e != nil {
		t.Fatal(e)
	}
	var result struct {
		Content []struct {
			Text string `json:"text"`
		} `json:"content"`
	}
	json.Unmarshal(raw, &result)
	var child struct {
		PID int `json:"pid"`
	}
	json.Unmarshal([]byte(result.Content[0].Text), &child)
	if !processAlive(child.PID) {
		t.Fatal("fixture child did not start")
	}
	p.Stop(context.Background(), Selector{Project: project})
	waitFor(t, 6*time.Second, func() bool { return !processAlive(parent) && !processAlive(child.PID) })
}
func TestMCPIntegrationHTTPAndToolFilters(t *testing.T) {
	srv := fixture()
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer fixture-token" {
			w.WriteHeader(401)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer httpServer.Close()
	p := fixtureProvider(t)
	p.Direct = true
	r := Resolved{Name: "http", Project: t.TempDir(), Server: ServerConfig{URL: httpServer.URL, Headers: map[string]string{"Authorization": "Bearer fixture-token"}, AllowedTools: []string{"echo", "fail"}, DisabledTools: []string{"fail"}}}
	ctx, done := context.WithTimeout(context.Background(), 8*time.Second)
	defer done()
	c, e := p.Acquire(ctx, r)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	list, e := c.List(ctx)
	if e != nil || len(list.Tools) != 1 || list.Tools[0].Name != "echo" {
		t.Fatal(list, e)
	}
	if _, e = c.Call(ctx, "fail", json.RawMessage(`{}`)); e == nil {
		t.Fatal("disabled tool was called")
	}
	if raw, e := c.Call(ctx, "echo", json.RawMessage(`{"ok":true}`)); e != nil || !bytes.Contains(raw, []byte("structuredContent")) {
		t.Fatal(string(raw), e)
	}
}

func TestMCPIntegrationHTTPWorkerAndAuthenticationRotation(t *testing.T) {
	srv := fixture()
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return srv }, nil)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if token := r.Header.Get("Authorization"); token != "Bearer one" && token != "Bearer two" {
			w.WriteHeader(401)
			return
		}
		handler.ServeHTTP(w, r)
	}))
	defer httpServer.Close()
	p := fixtureProvider(t)
	project := t.TempDir()
	cleanupWorkers(t, p, project)
	r := Resolved{Name: "http", ConfigPath: "fixture", Project: project, Idle: 60 * time.Second, Server: ServerConfig{Cwd: project, URL: httpServer.URL, Headers: map[string]string{"Authorization": "Bearer one"}}}
	c, e := p.Acquire(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	if _, e = c.Call(context.Background(), "echo", json.RawMessage(`{}`)); e != nil {
		t.Fatal(e)
	}
	oldStates, e := p.Inspect(context.Background(), Selector{Project: project})
	if e != nil || len(oldStates) != 1 {
		t.Fatal(oldStates, e)
	}
	r.Server.Headers = map[string]string{"Authorization": "Bearer two"}
	next, e := p.Acquire(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	defer next.Close()
	if _, e = next.List(context.Background()); e != nil {
		t.Fatal(e)
	}
	waitFor(t, 5*time.Second, func() bool {
		states, _ := p.Inspect(context.Background(), Selector{Project: project})
		return len(states) == 1 && states[0].Key != oldStates[0].Key
	})
	// Stopping the client worker must leave the remote HTTP server usable.
	if _, e = p.Stop(context.Background(), Selector{Project: project}); e != nil {
		t.Fatal(e)
	}
	p.Direct = true
	fresh, e := p.Acquire(context.Background(), r)
	if e != nil {
		t.Fatal("remote was stopped", e)
	}
	fresh.Close()
}
func TestMCPIntegrationLargeIPCAndUnauthorizedPeer(t *testing.T) {
	p := fixtureProvider(t)
	project := t.TempDir()
	_, r := fixtureConfig(t, p, project, "60s")
	cleanupWorkers(t, p, project)
	c, e := p.Acquire(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	state := c.(*remote).state
	state.Token = "wrong"
	ctx, done := context.WithTimeout(context.Background(), time.Second)
	defer done()
	if _, e = rpc(ctx, state, "stop", "", nil); e == nil {
		t.Fatal("unauthorized stop accepted")
	}
	raw, e := c.Call(context.Background(), "large", json.RawMessage(`{}`))
	if e != nil || len(raw) < 300000 {
		t.Fatalf("large IPC result: bytes=%d %v", len(raw), e)
	}
	if _, e = c.List(context.Background()); e != nil {
		t.Fatal("unauthorized peer disrupted worker", e)
	}
}
func TestMCPIntegrationRetiresDeadServerWithoutReplaying(t *testing.T) {
	p := fixtureProvider(t)
	project := t.TempDir()
	_, r := fixtureConfig(t, p, project, "0")
	cleanupWorkers(t, p, project)
	c, e := p.Acquire(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	first := instanceOf(t, c)
	if _, e = c.Call(context.Background(), "disconnect", json.RawMessage(`{}`)); e == nil {
		t.Fatal("disconnect reported success")
	}
	c.Close()
	waitFor(t, 5*time.Second, func() bool { _, e := os.Stat(statePath(p.Runtime, r.Key(p.Binary))); return os.IsNotExist(e) })
	next, e := p.Acquire(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	defer next.Close()
	if instanceOf(t, next)["instance"] == first["instance"] {
		t.Fatal("dead connection reused")
	}
}

func TestMCPIntegrationExplicitStopCancelsInFlight(t *testing.T) {
	p := fixtureProvider(t)
	project := t.TempDir()
	_, r := fixtureConfig(t, p, project, "60s")
	cleanupWorkers(t, p, project)
	c, e := p.Acquire(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	done := make(chan error, 1)
	go func() { _, e := c.Call(context.Background(), "sleep", json.RawMessage(`{"millis":10000}`)); done <- e }()
	waitFor(t, 3*time.Second, func() bool {
		states, _ := p.Inspect(context.Background(), Selector{Project: project})
		return len(states) == 1 && states[0].Active > 0
	})
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	if _, e = p.Stop(ctx, Selector{Project: project}); e != nil {
		t.Fatal(e)
	}
	select {
	case e := <-done:
		var local *Error
		if !errors.As(e, &local) || local.Exit != 130 {
			t.Fatal("stop did not report cancellation", e)
		}
	case <-ctx.Done():
		t.Fatal("stop left in-flight call alive")
	}
}
func TestMCPIntegrationExplicitClientCancellation(t *testing.T) {
	p := fixtureProvider(t)
	project := t.TempDir()
	_, r := fixtureConfig(t, p, project, "60s")
	cleanupWorkers(t, p, project)
	c, e := p.Acquire(context.Background(), r)
	if e != nil {
		t.Fatal(e)
	}
	defer c.Close()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, e := c.Call(ctx, "sleep", json.RawMessage(`{"millis":10000}`)); done <- e }()
	waitFor(t, 3*time.Second, func() bool {
		states, _ := p.Inspect(context.Background(), Selector{Project: project})
		return len(states) == 1 && states[0].Active > 0
	})
	cancel()
	select {
	case e := <-done:
		var local *Error
		if !errors.As(e, &local) || local.Exit != 130 {
			t.Fatal(e)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("cancel blocked")
	}
	instanceOf(t, c)
}

func TestMCPIntegrationHTTPResponseLossDoesNotReplay(t *testing.T) {
	var executed atomic.Int32
	server := fixture()
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	httpServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			data, _ := io.ReadAll(r.Body)
			r.Body.Close()
			var envelope struct {
				Method string `json:"method"`
			}
			json.Unmarshal(data, &envelope)
			if envelope.Method == "tools/call" {
				executed.Add(1)
				connection, _, e := w.(http.Hijacker).Hijack()
				if e == nil {
					connection.Close()
				}
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(data))
		}
		handler.ServeHTTP(w, r)
	}))
	defer httpServer.Close()
	p := fixtureProvider(t)
	p.Direct = true
	r := Resolved{Name: "http", Project: t.TempDir(), Server: ServerConfig{URL: httpServer.URL}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, e := p.Acquire(ctx, r)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	_, e = conn.Call(ctx, "echo", json.RawMessage(`{}`))
	var local *Error
	if !errors.As(e, &local) || local.Code != "CALL_OUTCOME_UNKNOWN" {
		t.Fatal("expected unknown HTTP call outcome", e)
	}
	if executed.Load() != 1 {
		t.Fatalf("HTTP call replayed %d times", executed.Load())
	}
}

func TestMCPIntegrationStartupCancellationCleansServer(t *testing.T) {
	p := fixtureProvider(t)
	p.StartTimeout = 10 * time.Second
	p.ConnectTimeout = 10 * time.Second
	project := t.TempDir()
	cleanupWorkers(t, p, project)
	binary, _ := os.Executable()
	pidFile := filepath.Join(project, "pid")
	config := &Config{Path: config.Path(project, config.MCPFile), Project: project, Dir: project, Servers: map[string]json.RawMessage{}}
	raw, _ := json.Marshal(ServerConfig{Command: binary, Args: []string{"__mock_hang"}, Env: map[string]string{"MCP_FIXTURE_PID": pidFile}})
	config.Servers["hang"] = raw
	r, e := config.Resolve("hang")
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, e := p.Acquire(ctx, r); done <- e }()
	waitFor(t, 5*time.Second, func() bool { _, e := os.Stat(pidFile); return e == nil })
	cancel()
	select {
	case e = <-done:
		if e == nil {
			t.Fatal("unresponsive server connected")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("startup cancellation did not return")
	}
	data, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	var pid int
	fmt.Sscan(string(data), &pid)
	waitFor(t, 5*time.Second, func() bool { return !processAlive(pid) })
}
