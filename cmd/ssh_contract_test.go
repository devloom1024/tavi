package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tavi/internal/sshclient"
)

func TestSSH078CommandSurfaceAndJSONFlag(t *testing.T) {
	root := newSSHCommand()
	for _, path := range [][]string{
		{"list"}, {"start"}, {"connect"}, {"attach"}, {"detach"}, {"exec"}, {"stop"}, {"restart"}, {"kill"},
		{"add"}, {"update"}, {"remove"}, {"group", "list"}, {"group", "add"},
		{"auth", "status"}, {"auth", "unlock"}, {"auth", "lock"}, {"auth", "clear"},
	} {
		if _, _, err := root.Find(path); err != nil {
			t.Fatalf("missing ssh command %s: %v", strings.Join(path, " "), err)
		}
	}
	if root.Flag("json") == nil || root.Flag("config") == nil {
		t.Fatal("SSH root did not expose --json and --config")
	}
	execCmd, _, err := root.Find([]string{"exec"})
	if err != nil || !execCmd.DisableFlagParsing {
		t.Fatal("ssh exec must preserve raw command argument boundaries")
	}
}

func TestSSH079JSONStatusIsStructuredAndRedacted(t *testing.T) {
	root := newSSHCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"--json", "auth", "status"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &decoded); err != nil {
		t.Fatalf("status output is not JSON: %s (%v)", out.String(), err)
	}
	if decoded["running"] != true {
		t.Fatalf("status did not report broker state: %#v", decoded)
	}
	if strings.Contains(out.String(), "secret") || strings.Contains(out.String(), "private") || strings.Contains(out.String(), "token") {
		t.Fatalf("status output leaked credential material: %s", out.String())
	}
}

func TestSSH080MavenAndEditorCommandsRemainInRootTree(t *testing.T) {
	root := NewRootCmd()
	for _, name := range []string{"mvn", "mcp", "open", "toolchain"} {
		if _, _, err := root.Find([]string{name}); err != nil {
			t.Fatalf("existing command %q disappeared after SSH integration: %v", name, err)
		}
	}
}

func TestSSH081JSONProtocolDoesNotDependOnHumanLocale(t *testing.T) {
	for _, lang := range []string{"zh-CN", "en"} {
		t.Run(lang, func(t *testing.T) {
			t.Setenv("TAVI_LANG", lang)
			root := newSSHCommand()
			var out bytes.Buffer
			root.SetOut(&out)
			root.SetErr(&out)
			root.SetArgs([]string{"--json", "auth", "status"})
			if err := root.Execute(); err != nil {
				t.Fatal(err)
			}
			var got map[string]any
			if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &got); err != nil {
				t.Fatal(err)
			}
			if _, ok := got["running"]; !ok {
				t.Fatalf("missing protocol field for %s: %#v", lang, got)
			}
		})
	}
}

func TestSSHExecStripsDelimiterAndPropagatesRemoteExit(t *testing.T) {
	runtimeDir, err := os.MkdirTemp("/tmp", "tavi-cmd-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(runtimeDir)
	t.Setenv("TAVI_SSH_RUNTIME_DIR", runtimeDir)
	endpoint := filepath.Join(runtimeDir, "worker.sock")
	listener, err := net.Listen("unix", endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	state := map[string]any{"id": "session", "profile": "production/api", "status": "ready", "endpoint": endpoint}
	data, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(runtimeDir, "session.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, "session.token"), []byte("token"), 0600); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(runtimeDir, "config.toml")
	if err := os.WriteFile(configPath, []byte("[[connections]]\ngroup=\"production\"\nname=\"api\"\nhost=\"fixture\"\nuser=\"tester\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	command := make(chan string, 1)
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var req sshclient.IPCRequest
		if err = sshclient.ReadFrame(conn, &req); err != nil {
			return
		}
		command <- req.Command
		payload, _ := json.Marshal(sshclient.ExecResult{Stdout: []byte("out"), Stderr: []byte("err"), ExitCode: 7})
		_ = sshclient.WriteFrame(conn, sshclient.IPCResponse{Version: 1, ID: req.ID, Data: payload})
	}()
	root := newSSHCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	if err := root.PersistentFlags().Set("config", configPath); err != nil {
		t.Fatal(err)
	}
	if err := root.PersistentFlags().Set("json", "true"); err != nil {
		t.Fatal(err)
	}
	root.SetArgs([]string{"exec", "production/api", "--", "exit7"})
	err = root.Execute()
	select {
	case got := <-command:
		if got != "'exit7'" {
			t.Errorf("exec delimiter was sent to the remote command: %q", got)
		}
	case <-time.After(time.Second):
		t.Fatalf("ssh exec did not reach the worker fixture: err=%v output=%s", err, out.String())
	}
	var coded interface{ ExitCode() int }
	if err == nil || !errors.As(err, &coded) || coded.ExitCode() != 7 {
		t.Fatalf("remote exit code was not propagated: err=%v output=%s", err, out.String())
	}
}

func TestSSHRemoveRejectsActiveSession(t *testing.T) {
	runtimeDir, err := os.MkdirTemp("/tmp", "tavi-cmd-")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(runtimeDir)
	t.Setenv("TAVI_SSH_RUNTIME_DIR", runtimeDir)
	configPath := filepath.Join(runtimeDir, "config.toml")
	if err := os.WriteFile(configPath, []byte("[[connections]]\ngroup=\"production\"\nname=\"api\"\nhost=\"fixture\"\nuser=\"tester\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	state, _ := json.Marshal(map[string]any{"id": "session", "profile": "production/api", "pid": os.Getpid(), "status": "ready", "endpoint": filepath.Join(runtimeDir, "missing.sock")})
	if err := os.WriteFile(filepath.Join(runtimeDir, "session.json"), state, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(runtimeDir, "session.token"), []byte("token"), 0600); err != nil {
		t.Fatal(err)
	}
	root := newSSHCommand()
	if err := root.PersistentFlags().Set("config", configPath); err != nil {
		t.Fatal(err)
	}
	root.SetArgs([]string{"remove", "production/api"})
	if err := root.Execute(); err == nil {
		t.Fatal("active SSH profile was removed")
	} else {
		var coded interface{ ExitCode() int }
		if !errors.As(err, &coded) || coded.ExitCode() != 3 || !strings.Contains(err.Error(), string(sshclient.CodeSessionBusy)) {
			t.Fatalf("active profile returned wrong diagnostic: %v", err)
		}
	}
	if _, err := sshclient.LoadConfig(configPath, t.TempDir()); err != nil {
		t.Fatalf("active profile config became unreadable: %v", err)
	}
}
