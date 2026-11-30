package mcpclient

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func startFixture(t *testing.T, p Provider, project string) Resolved {
	t.Helper()
	_, r := fixtureConfig(t, p, project, "60s")
	cleanupWorkers(t, p, project)
	result, err := p.Start(context.Background(), r)
	if err != nil || result.Result != "started" {
		t.Fatalf("start: %+v %v", result, err)
	}
	return r
}

func activeFixture(t *testing.T, p Provider, r Resolved, millis int) (Connection, <-chan error) {
	t.Helper()
	c, err := p.Acquire(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Close() })
	done := make(chan error, 1)
	go func() {
		args, _ := json.Marshal(map[string]int{"millis": millis})
		_, err := c.Call(context.Background(), "sleep", args)
		done <- err
	}()
	waitFor(t, 3*time.Second, func() bool {
		states, err := p.Inspect(context.Background(), Selector{Project: r.Project})
		return err == nil && len(states) == 1 && states[0].Active == 1
	})
	waitFor(t, time.Second, func() bool {
		data, _ := os.ReadFile(filepath.Join(r.Project, "calls"))
		return len(strings.Fields(string(data))) > 0
	})
	return c, done
}

func TestManagementStartSelectorsAndStop(t *testing.T) {
	p := fixtureProvider(t)
	a, b := t.TempDir(), t.TempDir()
	ra := startFixture(t, p, a)
	rb := startFixture(t, p, b)
	again, err := p.Start(context.Background(), ra)
	if err != nil || again.Result != "already_running" {
		t.Fatal(again, err)
	}
	local, err := p.Inspect(context.Background(), Selector{Project: a})
	if err != nil || len(local) != 1 {
		t.Fatal(local, err)
	}
	s := local[0]
	if s.ID == "" || s.ID == s.Key || s.Token != "" || s.Cwd != ra.Server.Cwd || s.Health != "responsive" || s.ExpiresAt == nil || s.IdleTimeout != ra.Idle || s.LastActivity.IsZero() {
		t.Fatalf("incomplete status: %+v", s)
	}
	if _, err = os.Stat(filepath.Join(a, "calls")); !os.IsNotExist(err) {
		t.Fatal("start invoked a business tool")
	}
	all, err := p.Inspect(context.Background(), Selector{AllProjects: true})
	if err != nil || len(all) != 2 {
		t.Fatal(all, err)
	}
	wrong, err := p.Inspect(context.Background(), Selector{Project: b, ID: s.ID})
	if err != nil || len(wrong) != 0 {
		t.Fatal("ID bypassed project boundary", wrong, err)
	}
	filtered, err := p.Inspect(context.Background(), Selector{AllProjects: true, ConfigPath: rb.ConfigPath})
	if err != nil || len(filtered) != 1 || filtered[0].Project != rb.Project {
		t.Fatal(filtered, err)
	}
	// A different effective cwd forms a separate slot in the same project.
	changed := ra
	changed.Server.Cwd = filepath.Join(a, "sub")
	os.Mkdir(changed.Server.Cwd, 0700)
	if _, err = p.Start(context.Background(), changed); err != nil {
		t.Fatal(err)
	}
	results, err := p.Stop(context.Background(), Selector{Project: a, ID: s.ID})
	if err != nil || len(results) != 1 || results[0].Result != "stopped" {
		t.Fatal(results, err)
	}
	if _, err = os.Stat(statePath(p.Runtime, s.Key)); !os.IsNotExist(err) {
		t.Fatal("success before metadata cleanup")
	}
	remaining, err := p.Inspect(context.Background(), Selector{AllProjects: true})
	if err != nil || len(remaining) != 2 {
		t.Fatal(remaining, err)
	}
	results, err = p.Stop(context.Background(), Selector{Project: a, Name: "fixture"})
	if err != nil || len(results) != 1 {
		t.Fatal(results, err)
	}
	remaining, err = p.Inspect(context.Background(), Selector{Project: b})
	if err != nil || len(remaining) != 1 {
		t.Fatal("other project affected", remaining, err)
	}
}

func TestManagementSelectorsMatchSymlinkAliases(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("creating symlinks on Windows can require elevated permissions")
	}
	provider := fixtureProvider(t)
	project, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	alias := filepath.Join(t.TempDir(), "alias")
	if err = os.Symlink(project, alias); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(project, "removed.json")
	state := State{
		ID: randomID(), Key: digest("symlink-selector"), Name: "fixture",
		Project: alias, ConfigPath: configPath, Token: randomID(),
	}
	state.Endpoint = endpoint(provider.Runtime, state.Key)
	if err = saveState(provider.Runtime, state); err != nil {
		t.Fatal(err)
	}
	states, err := provider.selected(Selector{Project: project, ConfigPath: filepath.Join(alias, "removed.json")})
	if err != nil || len(states) != 1 || states[0].ID != state.ID {
		t.Fatalf("expected worker for the aliased paths: %v, %v", states, err)
	}
}

func TestManagementRestartDrainsAndSerializesStart(t *testing.T) {
	p := fixtureProvider(t)
	r := startFixture(t, p, t.TempDir())
	before, _ := p.Inspect(context.Background(), Selector{Project: r.Project})
	c, callDone := activeFixture(t, p, r, 1000)
	type outcome struct {
		result OperationResult
		err    error
	}
	done := make(chan outcome, 1)
	go func() { result, err := p.Restart(context.Background(), r, false); done <- outcome{result, err} }()
	waitFor(t, time.Second, func() bool {
		states, _ := p.Inspect(context.Background(), Selector{Project: r.Project})
		return len(states) == 1 && states[0].Draining && states[0].ExpiresAt == nil
	})
	if _, err := c.Call(context.Background(), "echo", json.RawMessage(`{}`)); err == nil {
		t.Fatal("new request admitted during drain")
	}
	var wg sync.WaitGroup
	starts := make(chan outcome, 4)
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			result, err := p.Start(context.Background(), r)
			starts <- outcome{result, err}
		}()
	}
	if err := <-callDone; err != nil {
		t.Fatal("drain cancelled existing request", err)
	}
	result := <-done
	if result.err != nil || result.result.Result != "restarted" || result.result.State.ID == before[0].ID {
		t.Fatal(result)
	}
	wg.Wait()
	close(starts)
	for start := range starts {
		if start.err != nil || start.result.State.ID != result.result.State.ID {
			t.Fatal("duplicate replacement", start)
		}
	}
	// The previous ID must never select the new lifetime, even with the same key.
	stopped, err := p.Stop(context.Background(), Selector{Project: r.Project, ID: before[0].ID})
	if err != nil || len(stopped) != 0 {
		t.Fatal(stopped, err)
	}
	lines, _ := os.ReadFile(filepath.Join(r.Project, "starts"))
	if len(strings.Fields(string(lines))) != 2 {
		t.Fatal("unexpected server starts", string(lines))
	}
}

func TestManagementBusyRestartPreservesConnection(t *testing.T) {
	p := fixtureProvider(t)
	p.DrainTimeout = 80 * time.Millisecond
	r := startFixture(t, p, t.TempDir())
	before, _ := p.Inspect(context.Background(), Selector{Project: r.Project})
	c, done := activeFixture(t, p, r, 500)
	result, err := p.Restart(context.Background(), r, false)
	if err == nil || result.Result != "failed" || result.Error.Code != "WORKER_BUSY" {
		t.Fatal(result, err)
	}
	states, err := p.Inspect(context.Background(), Selector{Project: r.Project})
	if err != nil || len(states) != 1 || states[0].ID != before[0].ID || states[0].Draining || states[0].Retiring || states[0].Active != 1 {
		t.Fatal(states, err)
	}
	if _, err = c.Call(context.Background(), "echo", json.RawMessage(`{}`)); err != nil {
		t.Fatal("worker did not resume admission", err)
	}
	if err = <-done; err != nil {
		t.Fatal("busy restart cancelled active request", err)
	}
	lines, _ := os.ReadFile(filepath.Join(r.Project, "starts"))
	if len(strings.Fields(string(lines))) != 1 {
		t.Fatal("busy restart started replacement", string(lines))
	}
}

func TestManagementCancelledDrainPreservesConnection(t *testing.T) {
	p := fixtureProvider(t)
	r := startFixture(t, p, t.TempDir())
	_, callDone := activeFixture(t, p, r, 600)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { _, err := p.Restart(ctx, r, false); done <- err }()
	waitFor(t, time.Second, func() bool {
		states, _ := p.Inspect(context.Background(), Selector{Project: r.Project})
		return len(states) == 1 && states[0].Draining
	})
	cancel()
	if err := <-done; err == nil {
		t.Fatal("cancellation not reported")
	}
	waitFor(t, time.Second, func() bool {
		states, _ := p.Inspect(context.Background(), Selector{Project: r.Project})
		return len(states) == 1 && !states[0].Draining && !states[0].Retiring
	})
	if err := <-callDone; err != nil {
		t.Fatal("cancelled restart killed active call", err)
	}
}

func TestManagementForcedRestartCancelsWithoutReplay(t *testing.T) {
	p := fixtureProvider(t)
	r := startFixture(t, p, t.TempDir())
	before, _ := p.Inspect(context.Background(), Selector{Project: r.Project})
	_, done := activeFixture(t, p, r, 5000)
	result, err := p.Restart(context.Background(), r, true)
	if err != nil || result.Result != "restarted" || result.State.ID == before[0].ID {
		t.Fatal(result, err)
	}
	if err = <-done; err == nil {
		t.Fatal("forced restart did not cancel request")
	}
	calls, _ := os.ReadFile(filepath.Join(r.Project, "calls"))
	if len(strings.Fields(string(calls))) != 1 {
		t.Fatal("request replayed", string(calls))
	}
	states, err := p.Inspect(context.Background(), Selector{Project: r.Project})
	if err != nil || len(states) != 1 || states[0].Active != 0 {
		t.Fatal(states, err)
	}
	lines, _ := os.ReadFile(filepath.Join(r.Project, "starts"))
	if len(strings.Fields(string(lines))) != 2 {
		t.Fatal("unexpected starts", string(lines))
	}
}

func TestManagementUnavailableAndInvalidMetadata(t *testing.T) {
	p := fixtureProvider(t)
	project := t.TempDir()
	_, r := fixtureConfig(t, p, project, "60s")
	s := State{ID: randomID(), Key: r.Key(p.Binary), Slot: r.Slot(), Project: project, ConfigPath: r.ConfigPath, Name: r.Name, PID: os.Getpid(), Token: randomID(), Started: time.Now()}
	s.Endpoint = endpoint(p.Runtime, s.Key)
	if err := saveState(p.Runtime, s); err != nil {
		t.Fatal(err)
	}
	results, err := p.Stop(context.Background(), Selector{Project: project})
	if err == nil || len(results) != 1 || results[0].Result != "failed" || results[0].Error == nil {
		t.Fatal("unavailable worker reported stopped", results, err)
	}
	result, err := p.Restart(context.Background(), r, true)
	if err == nil || result.Result != "failed" {
		t.Fatal(result, err)
	}
	if _, err = os.Stat(filepath.Join(project, "starts")); !os.IsNotExist(err) {
		t.Fatal("created duplicate without confirmed shutdown")
	}
	put(t, filepath.Join(p.Runtime, "broken.json"), `{"secret":"do-not-print",broken`)
	states, err := p.Inspect(context.Background(), Selector{Project: project})
	if err == nil || len(states) != 1 || states[0].Health != "unavailable" || strings.Contains(err.Error(), "do-not-print") {
		t.Fatal(states, err)
	}
	// Metadata for a dead process yields an explicit per-instance result.
	s.PID = -1
	if err = saveState(p.Runtime, s); err != nil {
		t.Fatal(err)
	}
	results, err = p.Stop(context.Background(), Selector{Project: project, ID: s.ID})
	if err == nil || len(results) != 1 || results[0].Result != "already_stopped" {
		t.Fatal("invalid metadata should retain nonzero aggregate error", results, err)
	}
}

func TestManagementStartIdleAndStatusDoesNotKeepAlive(t *testing.T) {
	p := fixtureProvider(t)
	project := t.TempDir()
	_, r := fixtureConfig(t, p, project, "180ms")
	cleanupWorkers(t, p, project)
	result, err := p.Start(context.Background(), r)
	if err != nil || result.State.ExpiresAt == nil {
		t.Fatal(result, err)
	}
	last := result.State.LastActivity
	waitFor(t, 4*time.Second, func() bool {
		states, _ := p.Inspect(context.Background(), Selector{Project: project})
		if len(states) == 0 {
			return true
		}
		if !states[0].LastActivity.Equal(last) {
			t.Fatal("status extended idle period")
		}
		return false
	})
	if _, err = os.Stat(filepath.Join(project, "calls")); !os.IsNotExist(err) {
		t.Fatal("start/status executed tool")
	}
}

func TestManagementHTTPConnectionLifecycle(t *testing.T) {
	var calls atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "management-http", Version: "1"}, nil)
	server.AddTool(&mcp.Tool{Name: "check", InputSchema: json.RawMessage(`{"type":"object"}`)}, func(context.Context, *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		calls.Add(1)
		return &mcp.CallToolResult{}, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, nil)
	httpServer := httptest.NewServer(handler)
	defer httpServer.Close()
	p := fixtureProvider(t)
	project := t.TempDir()
	cleanupWorkers(t, p, project)
	r := Resolved{Name: "http", Project: project, ConfigPath: filepath.Join(project, "mcp_servers.json"), Idle: time.Minute, Server: ServerConfig{URL: httpServer.URL, Cwd: project}}
	first, err := p.Start(context.Background(), r)
	if err != nil || first.State.Transport != "streamable-http" {
		t.Fatal(first, err)
	}
	second, err := p.Restart(context.Background(), r, false)
	if err != nil || second.State.ID == first.State.ID || calls.Load() != 0 {
		t.Fatal(second, err, calls.Load())
	}
	if _, err = p.Stop(context.Background(), Selector{Project: project}); err != nil {
		t.Fatal(err)
	}
	// Stopping the worker leaves the remote server available for a new client.
	p.Direct = true
	c, err := p.Acquire(context.Background(), r)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err = c.Call(context.Background(), "check", json.RawMessage(`{}`)); err != nil || calls.Load() != 1 {
		t.Fatal("remote service stopped or call replayed", err, calls.Load())
	}
}

func TestManagementStopRequiresCleanupAfterAcknowledgement(t *testing.T) {
	p := fixtureProvider(t)
	project := t.TempDir()
	_, r := fixtureConfig(t, p, project, "60s")
	s := State{ID: randomID(), Key: r.Key(p.Binary), Slot: r.Slot(), Project: project, ConfigPath: r.ConfigPath, Name: r.Name, PID: os.Getpid(), Token: randomID(), Started: time.Now()}
	s.Endpoint = endpoint(p.Runtime, s.Key)
	listener, err := listenLocal(s.Endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer removeEndpoint(s.Endpoint)
	defer listener.Close()
	if err = saveState(p.Runtime, s); err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			var req wireRequest
			if readFrame(c, &req) == nil {
				writeFrame(c, wireResponse{Version: wireVersion, ID: req.ID, Data: json.RawMessage(`{"stopping":true}`)})
			}
			c.Close()
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	results, err := p.Stop(ctx, Selector{Project: project})
	if err == nil || len(results) != 1 || results[0].Result != "failed" || results[0].Error.Exit != 124 {
		t.Fatal("acknowledgement mistaken for cleanup", results, err)
	}
	ctx2, cancel2 := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel2()
	result, err := p.Restart(ctx2, r, true)
	if err == nil || result.Result != "failed" {
		t.Fatal(result, err)
	}
	if _, err = os.Stat(filepath.Join(project, "starts")); !os.IsNotExist(err) {
		t.Fatal("replacement started before confirmed cleanup")
	}
}
