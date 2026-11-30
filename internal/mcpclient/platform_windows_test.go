//go:build windows

package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestMCPIntegrationWindowsBatchLauncher(t *testing.T) {
	p := fixtureProvider(t)
	p.Direct = true
	project := t.TempDir()
	binary, _ := os.Executable()
	script := filepath.Join(project, "server with spaces.cmd")
	put(t, script, "@echo off\r\n\""+binary+"\" __mock_stdio %*\r\n")
	c := &Config{Path: filepath.Join(project, "mcp_servers.json"), Project: project, Dir: project, Servers: map[string]json.RawMessage{}}
	args := []string{"words with spaces", "& echo should_remain_literal", "!notexpanded!", "中文", ""}
	raw, _ := json.Marshal(ServerConfig{Command: script, Args: args})
	c.Servers["batch"] = raw
	r, e := c.Resolve("batch")
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, e := p.Acquire(ctx, r)
	if e != nil {
		t.Fatal(e)
	}
	defer conn.Close()
	instance := instanceOf(t, conn)
	got := []string{}
	for _, v := range instance["args"].([]any) {
		got = append(got, v.(string))
	}
	if !reflect.DeepEqual(got, args) {
		t.Fatalf("batch argument corruption: %#v", got)
	}
}
func TestWindowsBatchRejectsUnsafeArgumentBeforeStarting(t *testing.T) {
	for _, arg := range []string{`has"quote`, "%TOKEN%", "new\nline"} {
		_, e := commandFor(Resolved{Server: ServerConfig{Command: "server.cmd", Args: []string{arg}}})
		var local *Error
		if !errors.As(e, &local) || local.Exit != 2 {
			t.Fatal("unsafe argument accepted", arg, e)
		}
	}
}

func TestWindowsShutdownWaitHandlesSharingViolation(t *testing.T) {
	p := fixtureProvider(t)
	s := State{Key: digest("locked-state"), Token: randomID(), PID: os.Getpid()}
	s.Endpoint = endpoint(p.Runtime, s.Key)
	if err := saveState(p.Runtime, s); err != nil {
		t.Fatal(err)
	}
	path, err := windows.UTF16PtrFromString(statePath(p.Runtime, s.Key))
	if err != nil {
		t.Fatal(err)
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_READ, 0, nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if handle != windows.InvalidHandle {
			windows.CloseHandle(handle)
		}
	}()
	if _, err = readState(p.Runtime, s.Key); !errors.Is(err, windows.ERROR_SHARING_VIOLATION) {
		t.Fatalf("fixture did not produce sharing violation: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- p.waitStopped(ctx, s) }()
	select {
	case err = <-done:
		t.Fatal("sharing violation ended shutdown wait", err)
	case <-time.After(60 * time.Millisecond):
	}
	windows.CloseHandle(handle)
	handle = windows.InvalidHandle
	if err = os.Remove(statePath(p.Runtime, s.Key)); err != nil {
		t.Fatal(err)
	}
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}
