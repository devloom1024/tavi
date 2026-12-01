package cmd

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLogsCommandTreeAndJSONView(t *testing.T) {
	root := NewRootCmd()
	for _, path := range [][]string{{"logs"}, {"logs", "view"}, {"logs", "follow"}, {"logs", "config"}, {"logs", "config", "show"}, {"logs", "config", "set"}, {"logs", "config", "reset"}} {
		if _, _, err := root.Find(path); err != nil {
			t.Fatalf("missing logs command %v: %v", path, err)
		}
	}
	dir := t.TempDir()
	t.Setenv("TAVI_LOG_DIR", dir)
	path := filepath.Join(dir, "tavi-test.jsonl")
	record := `{"schema_version":1,"timestamp":"2026-12-01T14:00:00Z","level":"INFO","component":"cli","command":"version","event":"command.finished","message":"done","status":"success"}` + "\n"
	if err := os.WriteFile(path, []byte(record), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"logs", "view", "--json"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(bytes.TrimSpace(out.Bytes()), &got); err != nil {
		t.Fatalf("invalid log JSON: %v; %s", err, out.String())
	}
	if got["message"] != "done" || got["event"] != "command.finished" {
		t.Fatalf("unexpected log record: %#v", got)
	}
}

func TestLogsConfigSetWritesUserConfig(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("TAVI_LOG_DIR", filepath.Join(home, "logs"))
	root := NewRootCmd()
	var out bytes.Buffer
	root.SetOut(&out)
	root.SetErr(&out)
	root.SetArgs([]string{"logs", "config", "set", "level", "debug"})
	if err := root.Execute(); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, "config", "tavi", "config.log.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "level = \"debug\"") {
		t.Fatalf("config did not persist level: %s", data)
	}
	if !strings.Contains(string(data), `directory = ""`) {
		t.Fatalf("temporary environment directory was persisted: %s", data)
	}
}

func TestExecuteDoesNotWriteLogForLogCommand(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("TAVI_LOG_DIR", dir)
	var out, diag bytes.Buffer
	if err := Execute(context.Background(), []string{"logs", "config", "show"}, strings.NewReader(""), &out, &diag); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Fatalf("logs command wrote diagnostic logs: %v", entries)
	}
}
