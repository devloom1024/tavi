package cmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/spf13/cobra"
	"tavi/internal/sshclient"
)

func TestSSH078CommandSurfaceAndJSONFlag(t *testing.T) {
	root := newSSHCommand()
	for _, path := range [][]string{
		{"list"}, {"ps"}, {"start"}, {"connect"}, {"attach"}, {"detach"}, {"exec"}, {"stop"}, {"restart"}, {"kill"},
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
	if groupAdd, _, err := root.Find([]string{"group", "add"}); err != nil || groupAdd.Flags().Lookup("name") != nil {
		t.Fatalf("group add should not expose unused --name flag: err=%v", err)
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

func TestSSHFirstRunWithoutConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("TAVI_SSH_RUNTIME_DIR", filepath.Join(home, "runtime"))
	path := filepath.Join(home, ".config", "tavi", "ssh", "config.toml")

	run := func(args ...string) (string, error) {
		root := newSSHCommand()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(args)
		err := root.Execute()
		return out.String(), err
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"list"}, "No SSH profiles configured."},
		{[]string{"list", "--json"}, `{"error":null,"profiles":[],"sessions":[]}`},
		{[]string{"ps"}, "No active SSH sessions."},
		{[]string{"group", "list"}, "No SSH groups configured."},
	} {
		if out, err := run(tc.args...); err != nil || strings.TrimSpace(out) != tc.want {
			t.Fatalf("ssh %v: output = %q, error = %v", tc.args, out, err)
		}
	}
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("read-only commands should leave the config absent, stat error = %v", err)
	}
	if _, err := run("list", "--config", path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("missing explicit file: %v", err)
	}
	if out, err := run("add", "dev/api", "--host", "fixture", "--user", "tester"); err != nil || !strings.Contains(out, "id: 1") {
		t.Fatalf("add first profile: output = %q, error = %v", out, err)
	}
	if out, err := run("list"); err != nil || !strings.Contains(out, "dev/api") {
		t.Fatalf("list persisted profile: output = %q, error = %v", out, err)
	}
	if err := os.WriteFile(path, []byte("[[connections]\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var configErr *sshclient.Error
	if _, err := run("list"); !errors.As(err, &configErr) || configErr.Code != sshclient.CodeConfigInvalid {
		t.Fatalf("invalid default file: %v", err)
	}
}

func shortSSHRuntimeDir(t *testing.T) string {
	t.Helper()
	base := "/tmp"
	if runtime.GOOS == "windows" {
		base = ""
	}
	dir, err := os.MkdirTemp(base, "tavi-cmd-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestSSHExecStripsDelimiterAndPropagatesRemoteExit(t *testing.T) {
	runtimeDir := shortSSHRuntimeDir(t)
	t.Setenv("TAVI_SSH_RUNTIME_DIR", runtimeDir)
	listener, endpoint, err := listenTestSSHWorker(runtimeDir, "worker")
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
	runtimeDir := shortSSHRuntimeDir(t)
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

func TestSSHListAndPSTableAndProfileIDCLI(t *testing.T) {
	runtimeDir := shortSSHRuntimeDir(t)
	t.Setenv("TAVI_SSH_RUNTIME_DIR", runtimeDir)
	configPath := filepath.Join(runtimeDir, "config.toml")

	run := func(args ...string) (string, error) {
		root := newSSHCommand()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		if err := root.PersistentFlags().Set("config", configPath); err != nil {
			return "", err
		}
		root.SetArgs(args)
		err := root.Execute()
		return out.String(), err
	}

	if out, err := run("add", "prod/api", "--host", "10.0.0.8", "--user", "deploy", "--auth", "agent", "--notes", "core"); err != nil || !strings.Contains(out, "id: 1") {
		t.Fatalf("add prod/api failed: out=%q err=%v", out, err)
	}
	if out, err := run("add", "prod/db", "--host", "10.0.0.9", "--user", "ops", "--auth", "key"); err != nil || !strings.Contains(out, "id: 2") {
		t.Fatalf("add prod/db failed: out=%q err=%v", out, err)
	}
	if _, err := run("update", "2", "--port", "2222"); err != nil {
		t.Fatalf("update by profile ID 2 failed: %v", err)
	}

	// Start a mock worker listener answering ping for one active session on prod/api.
	listener, endpoint, err := listenTestSSHWorker(runtimeDir, "3f8a1c2d0001")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	sessState := sshclient.State{
		ID:        "3f8a1c2d0001",
		Name:      "logs",
		Profile:   "prod/api",
		PID:       os.Getpid(),
		Status:    sshclient.StatusAttached,
		Attached:  true,
		StartedAt: time.Now().Add(-5 * time.Minute),
	}
	diskBytes, _ := json.Marshal(map[string]any{
		"id": sessState.ID, "name": sessState.Name, "profile": sessState.Profile,
		"pid": sessState.PID, "status": sessState.Status, "attached": true,
		"startedAt": sessState.StartedAt, "endpoint": endpoint,
	})
	_ = os.WriteFile(filepath.Join(runtimeDir, sessState.ID+".json"), diskBytes, 0600)
	_ = os.WriteFile(filepath.Join(runtimeDir, sessState.ID+".token"), []byte("tok"), 0600)
	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var req sshclient.IPCRequest
				if sshclient.ReadFrame(c, &req) != nil {
					return
				}
				payload, _ := json.Marshal(sessState)
				_ = sshclient.WriteFrame(c, sshclient.IPCResponse{Version: 1, ID: req.ID, Data: payload})
			}(conn)
		}
	}()

	listOut, err := run("list")
	if err != nil {
		t.Fatalf("ssh list failed: %v (out=%s)", err, listOut)
	}
	for _, want := range []string{"ID", "PROFILE", "TARGET", "SESSIONS", "prod/api", "deploy@10.0.0.8:22", "1 active", "ops@10.0.0.9:2222", "core"} {
		if !strings.Contains(listOut, want) {
			t.Errorf("ssh list table missing %q:\n%s", want, listOut)
		}
	}

	psOut, err := run("ps", "--profile", "1")
	if err != nil {
		t.Fatalf("ssh ps --profile 1 failed: %v (out=%s)", err, psOut)
	}
	for _, want := range []string{"SESSION", "NAME", "PROFILE", "STATUS", "3f8a1c2d", "logs", "prod/api", "attached"} {
		if !strings.Contains(psOut, want) {
			t.Errorf("ssh ps table missing %q:\n%s", want, psOut)
		}
	}

	psEmpty, err := run("ps", "--profile", "2")
	if err != nil || !strings.Contains(psEmpty, "No active SSH sessions.") {
		t.Fatalf("ssh ps --profile 2 expected empty table, got out=%q err=%v", psEmpty, err)
	}

	// Remove profile 2 by ID and verify next add gets ID 3 (never reuses 2).
	if _, err := run("remove", "2"); err != nil {
		t.Fatalf("remove by profile ID 2 failed: %v", err)
	}
	if out, err := run("add", "alpha/box", "--host", "10.0.0.10", "--user", "root"); err != nil || !strings.Contains(out, "id: 3") {
		t.Fatalf("new profile after remove did not get monotonic ID 3: out=%q err=%v", out, err)
	}
}

func TestSSHExecBySessionShortIDAndProfileID(t *testing.T) {
	runtimeDir := shortSSHRuntimeDir(t)
	t.Setenv("TAVI_SSH_RUNTIME_DIR", runtimeDir)
	configPath := filepath.Join(runtimeDir, "config.toml")
	if err := os.WriteFile(configPath, []byte("next_id = 2\n[[connections]]\nid = 1\ngroup=\"production\"\nname=\"api\"\nhost=\"fixture\"\nuser=\"tester\"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	listener, endpoint, err := listenTestSSHWorker(runtimeDir, "9b4e701a0001")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	state, _ := json.Marshal(map[string]any{"id": "9b4e701a0001", "name": "ops", "profile": "production/api", "status": "ready", "endpoint": endpoint})
	_ = os.WriteFile(filepath.Join(runtimeDir, "9b4e701a0001.json"), state, 0600)
	_ = os.WriteFile(filepath.Join(runtimeDir, "9b4e701a0001.token"), []byte("tok"), 0600)

	go func() {
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				var req sshclient.IPCRequest
				if sshclient.ReadFrame(c, &req) != nil {
					return
				}
				payload, _ := json.Marshal(sshclient.ExecResult{Stdout: []byte("hello:" + req.Command), ExitCode: 0})
				_ = sshclient.WriteFrame(c, sshclient.IPCResponse{Version: 1, ID: req.ID, Data: payload})
			}(conn)
		}
	}()

	// Exec by numeric profile ID.
	root1 := newSSHCommand()
	var out1 bytes.Buffer
	root1.SetOut(&out1)
	root1.SetErr(&out1)
	_ = root1.PersistentFlags().Set("config", configPath)
	root1.SetArgs([]string{"exec", "1", "--", "uname"})
	if err := root1.Execute(); err != nil || out1.String() != "hello:'uname'" {
		t.Fatalf("exec by profile ID failed: out=%q err=%v", out1.String(), err)
	}

	// Exec by --session short ID prefix.
	root2 := newSSHCommand()
	var out2 bytes.Buffer
	root2.SetOut(&out2)
	root2.SetErr(&out2)
	_ = root2.PersistentFlags().Set("config", configPath)
	root2.SetArgs([]string{"exec", "--session", "9b4e", "--", "id"})
	if err := root2.Execute(); err != nil || out2.String() != "hello:'id'" {
		t.Fatalf("exec by --session short prefix failed: out=%q err=%v", out2.String(), err)
	}
}

func TestSSHAmbiguousSelectionNonInteractiveAndInteractive(t *testing.T) {
	runtimeDir := shortSSHRuntimeDir(t)
	t.Setenv("TAVI_SSH_RUNTIME_DIR", runtimeDir)
	configPath := filepath.Join(runtimeDir, "config.toml")
	if err := os.WriteFile(configPath, []byte("next_id = 2\n[[connections]]\nid = 1\ngroup=\"prod\"\nname=\"api\"\nhost=\"fixture\"\nuser=\"tester\"\n"), 0600); err != nil {
		t.Fatal(err)
	}

	for _, id := range []string{"aa1111110001", "aa2222220002"} {
		data, _ := json.Marshal(map[string]any{"id": id, "profile": "prod/api", "status": "detached", "endpoint": filepath.Join(runtimeDir, id+".sock")})
		_ = os.WriteFile(filepath.Join(runtimeDir, id+".json"), data, 0600)
		_ = os.WriteFile(filepath.Join(runtimeDir, id+".token"), []byte("tok"), 0600)
	}

	// Non-interactive ambiguous short prefix returns SESSION_AMBIGUOUS (exit 2).
	root := newSSHCommand()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	_ = root.PersistentFlags().Set("config", configPath)
	root.SetArgs([]string{"detach", "aa"})
	err := root.Execute()
	var coded interface{ ExitCode() int }
	if err == nil || !errors.As(err, &coded) || coded.ExitCode() != 2 || !strings.Contains(err.Error(), string(sshclient.CodeSessionAmbiguous)) {
		t.Fatalf("non-interactive ambiguous prefix did not return SESSION_AMBIGUOUS exit 2: %v", err)
	}

	// Stop validation rejects missing target/profile and both specified.
	for _, args := range [][]string{{"stop"}, {"stop", "aa11", "--profile", "1"}} {
		r := newSSHCommand()
		r.SetOut(&bytes.Buffer{})
		r.SetErr(&bytes.Buffer{})
		_ = r.PersistentFlags().Set("config", configPath)
		r.SetArgs(args)
		if e := r.Execute(); e == nil || !strings.Contains(e.Error(), string(sshclient.CodeConfigInvalid)) {
			t.Fatalf("stop %v should fail with CONFIG_INVALID, got: %v", args, e)
		}
	}

	// Interactive TTY hook: empty/q input cancels cleanly (exit 130).
	origInteractive := sshIsInteractive
	sshIsInteractive = func(_ *cobra.Command, jsonMode bool) bool { return !jsonMode }
	defer func() { sshIsInteractive = origInteractive }()

	rootCancel := newSSHCommand()
	var cancelOut bytes.Buffer
	rootCancel.SetIn(strings.NewReader("q\n"))
	rootCancel.SetOut(&cancelOut)
	rootCancel.SetErr(&cancelOut)
	_ = rootCancel.PersistentFlags().Set("config", configPath)
	rootCancel.SetArgs([]string{"detach", "aa"})
	err = rootCancel.Execute()
	if err == nil || !errors.As(err, &coded) || coded.ExitCode() != 130 || !strings.Contains(err.Error(), string(sshclient.CodeCancelled)) {
		t.Fatalf("interactive cancel did not return CANCELLED exit 130: err=%v out=%s", err, cancelOut.String())
	}
	if !strings.Contains(cancelOut.String(), "aa111111") || !strings.Contains(cancelOut.String(), "aa222222") {
		t.Fatalf("interactive prompt did not list ambiguous candidates:\n%s", cancelOut.String())
	}
}

func TestSSHNestedGroupCLIWorkflow(t *testing.T) {
	runtimeDir := shortSSHRuntimeDir(t)
	t.Setenv("TAVI_SSH_RUNTIME_DIR", runtimeDir)
	configPath := filepath.Join(t.TempDir(), "config.toml")
	run := func(args ...string) (string, error) {
		root := newSSHCommand()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		_ = root.PersistentFlags().Set("config", configPath)
		root.SetArgs(args)
		err := root.Execute()
		return out.String(), err
	}

	if out, err := run("group", "add", "测试/B端"); err != nil {
		t.Fatalf("group add nested failed: out=%q err=%v", out, err)
	}
	if out, err := run("add", "测试/B端/109", "--host", "192.168.98.109", "--user", "ticket"); err != nil || !strings.Contains(out, "Added 测试/B端/109 (id: 1)") {
		t.Fatalf("add nested profile failed: out=%q err=%v", out, err)
	}
	if out, err := run("group", "list"); err != nil || strings.TrimSpace(out) != "测试/B端" {
		t.Fatalf("group list unexpected: out=%q err=%v", out, err)
	}
	if out, err := run("list"); err != nil || !strings.Contains(out, "测试/B端/109") || !strings.Contains(out, "ticket@192.168.98.109:22") {
		t.Fatalf("list nested profile unexpected: out=%q err=%v", out, err)
	}
	if out, err := run("add", "测试/C端/110", "--host", "192.168.98.110", "--user", "ticket"); err != nil {
		t.Fatalf("add second nested profile failed: out=%q err=%v", out, err)
	}
	if out, err := run("add", "测试2/B端/111", "--host", "192.168.98.111", "--user", "ticket"); err != nil {
		t.Fatalf("add sibling prefix profile failed: out=%q err=%v", out, err)
	}

	// --group 测试 matches 测试/B端/109 and 测试/C端/110, but NOT 测试2/B端/111.
	if out, err := run("list", "--group", "测试"); err != nil ||
		!strings.Contains(out, "测试/B端/109") ||
		!strings.Contains(out, "测试/C端/110") ||
		strings.Contains(out, "测试2/B端/111") {
		t.Fatalf("list --group 测试 unexpected: out=%q err=%v", out, err)
	}
	// --group 测试/B端 matches only 测试/B端/109 (JSON mode too).
	if out, err := run("list", "--group", "测试/B端", "--json"); err != nil {
		t.Fatalf("list --group 测试/B端 --json failed: out=%q err=%v", out, err)
	} else {
		var payload struct {
			Profiles []struct {
				Profile string `json:"profile"`
			} `json:"profiles"`
		}
		if err := json.Unmarshal([]byte(out), &payload); err != nil || len(payload.Profiles) != 1 || payload.Profiles[0].Profile != "测试/B端/109" {
			t.Fatalf("list --group 测试/B端 --json unexpected payload: out=%q err=%v", out, err)
		}
	}
	// Empty match reports clear group-scoped message.
	if out, err := run("list", "--group", "不存在"); err != nil || !strings.Contains(out, "No SSH profiles in group 不存在.") {
		t.Fatalf("list --group 不存在 unexpected: out=%q err=%v", out, err)
	}
	// Invalid --group fails with CONFIG_INVALID.
	if _, err := run("list", "--group", ""); err == nil || !strings.Contains(err.Error(), string(sshclient.CodeConfigInvalid)) {
		t.Fatalf("list --group '' should fail with CONFIG_INVALID, got: %v", err)
	}

	if out, err := run("remove", "测试/B端/109"); err != nil {
		t.Fatalf("remove nested profile failed: out=%q err=%v", out, err)
	}
	if out, err := run("remove", "测试/C端/110"); err != nil {
		t.Fatalf("remove second nested profile failed: out=%q err=%v", out, err)
	}
	if out, err := run("remove", "测试2/B端/111"); err != nil {
		t.Fatalf("remove third nested profile failed: out=%q err=%v", out, err)
	}
	if out, err := run("list"); err != nil || !strings.Contains(out, "No SSH profiles configured.") {
		t.Fatalf("list after remove unexpected: out=%q err=%v", out, err)
	}
}
