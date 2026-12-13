package logging

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestDefaultDirectoryUsesUnifiedXDGStatePath(t *testing.T) {
	home := t.TempDir()
	t.Setenv("TAVI_LOG_DIR", "")
	state := filepath.Join(home, "state")
	t.Setenv("XDG_STATE_HOME", state)
	if got, want := DefaultDirectory(home), filepath.Join(state, "tavi", "logs"); got != want {
		t.Fatalf("DefaultDirectory with XDG_STATE_HOME = %q, want %q", got, want)
	}
	t.Setenv("XDG_STATE_HOME", "relative")
	if got, want := DefaultDirectory(home), filepath.Join(home, ".local", "state", "tavi", "logs"); got != want {
		t.Fatalf("DefaultDirectory fallback = %q, want %q", got, want)
	}
}

func TestConfigDefaultsAndSave(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	loaded, err := Load(home)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Source != SourceDefault || !loaded.Config.Enabled || loaded.Config.Level != "info" {
		t.Fatalf("unexpected defaults: %#v", loaded)
	}
	loaded.Config.Level = "debug"
	if err := Save(home, loaded.Config); err != nil {
		t.Fatal(err)
	}
	again, err := Load(home)
	if err != nil || again.Source != SourceFile || again.Config.Level != "debug" {
		t.Fatalf("saved config did not reload: %#v %v", again, err)
	}
	info, err := os.Stat(UserConfigPath(home))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatalf("config permissions: %o", info.Mode().Perm())
	}
}

func TestLoggerWritesCommonFieldsAndRotates(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.Directory = dir
	cfg.MaxFileSizeMB = 1
	logger, err := Open(t.TempDir(), cfg, "ssh-worker", "ssh", "req-1")
	if err != nil {
		t.Fatal(err)
	}
	logger.Event(context.Background(), "info", "session.ready", "SSH session is ready", "success", map[string]any{"session_id": "s-1", "duration_ms": int64(12), "profile": "production/api", "error": map[string]any{"code": "OK", "retryable": false}})
	if err := logger.Close(); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Fatalf("expected one log file, got %d", len(entries))
	}
	data, err := os.ReadFile(filepath.Join(dir, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	var record map[string]any
	if err := json.Unmarshal(data, &record); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"schema_version", "timestamp", "level", "component", "command", "event", "message", "request_id", "session_id", "duration_ms", "status", "error", "attributes"} {
		if _, ok := record[key]; !ok {
			t.Fatalf("missing common field %q: %s", key, data)
		}
	}
	if _, ok := record["msg"]; ok {
		t.Fatalf("internal slog msg leaked into record: %s", data)
	}
	if strings.Contains(string(data), "secret") {
		t.Fatal("log contained a secret")
	}
}

func TestReadFiltersAndSortsRecords(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.Directory = dir
	logger, err := Open(t.TempDir(), cfg, "cli", "mvn", "req-1")
	if err != nil {
		t.Fatal(err)
	}
	logger.Event(context.Background(), "info", "command.started", "started", "started", map[string]any{"profile": "one"})
	logger.Event(context.Background(), "error", "command.failed", "failed", "failed", map[string]any{"profile": "two"})
	_ = logger.Close()
	records, err := Read(dir, Query{Level: "error", Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || records[0].Event != "command.failed" {
		t.Fatalf("unexpected records: %#v", records)
	}
}

func TestFollowDoesNotRepeatInitialRecords(t *testing.T) {
	dir := t.TempDir()
	cfg := DefaultConfig()
	cfg.Directory = dir
	logger, err := Open(t.TempDir(), cfg, "cli", "version", "req-1")
	if err != nil {
		t.Fatal(err)
	}
	logger.Event(context.Background(), "info", "command.started", "started", "started", nil)
	_ = logger.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	records := make(chan Record, 4)
	done := make(chan error, 1)
	go func() { done <- Follow(ctx, dir, Query{}, func(r Record) error { records <- r; return nil }) }()
	select {
	case <-time.After(2 * time.Second):
		t.Fatal("follow did not emit initial record")
	case <-records:
	}
	logger, err = Open(t.TempDir(), cfg, "cli", "version", "req-2")
	if err != nil {
		t.Fatal(err)
	}
	logger.Event(context.Background(), "info", "command.finished", "finished", "success", nil)
	_ = logger.Close()
	select {
	case <-time.After(2 * time.Second):
		t.Fatal("follow did not emit appended record")
	case r := <-records:
		if r.Event != "command.finished" {
			t.Fatalf("unexpected appended event: %#v", r)
		}
	}
	cancel()
	<-done
}
