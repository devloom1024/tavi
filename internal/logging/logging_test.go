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

func TestFollowWritesDuringInitialOutput(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.jsonl")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(`{"event":"initial"}` + "\r\n"); err != nil {
		t.Fatal(err)
	}

	// Writing synchronously from emit forces both writes to land between
	// reading the history and starting the first poll, regardless of scheduling.
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var events []string
	err = Follow(ctx, dir, Query{}, func(r Record) error {
		events = append(events, r.Event)
		switch len(events) {
		case 1:
			if _, err := file.WriteString(`{"event":"appended"}` + "\n"); err != nil {
				return err
			}
			return os.WriteFile(filepath.Join(dir, "b.jsonl"), []byte(`{"event":"new-file"}`+"\n"), 0600)
		case 3:
			cancel()
		}
		return nil
	})
	if err != context.Canceled || strings.Join(events, ",") != "initial,appended,new-file" {
		t.Fatalf("Follow returned %v, events = %q", err, events)
	}
}

func TestFollowResumesIncompleteJSONLines(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "test.jsonl")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	appendLog := func(data string) {
		t.Helper()
		if _, err := file.WriteString(data); err != nil {
			t.Fatal(err)
		}
	}

	// Filtered records still advance the cursor. Leave the next line unfinished.
	appendLog(`{"event":"filtered","level":"info"}` + "\r\n" + `{"event":"first`)
	query := Query{Level: "error"}
	offsets := make(map[string]int64)
	initial, err := readRecords(dir, query, offsets)
	if err != nil || len(initial) != 0 {
		t.Fatalf("initial read: records=%v, err=%v", initial, err)
	}
	var events []string
	poll := func(want string) {
		t.Helper()
		err := readNew(path, offsets, query, func(r Record) error {
			events = append(events, r.Event)
			return nil
		})
		if err != nil || strings.Join(events, ",") != want {
			t.Fatalf("poll: events=%q, want %q, err=%v", events, want, err)
		}
	}
	appendLog(`","level":"error"}` + "\r\n" + `{"event":"second`)
	poll("first")
	poll("first")
	appendLog(`","level":"error"}` + "\n")
	poll("first,second")
	poll("first,second")
}
