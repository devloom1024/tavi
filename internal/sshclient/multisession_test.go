package sshclient

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestConfigNestedGroupsRoundTripAndValidation(t *testing.T) {
	// SplitProfileName and ValidateGroupName edge cases.
	for _, tc := range []struct {
		in    string
		group string
		leaf  string
		ok    bool
	}{
		{"production/api", "production", "api", true},
		{"测试/B端/109", "测试/B端", "109", true},
		{"a/b/c/d", "a/b/c", "d", true},
		{"//测试//B端//109//", "测试/B端", "109", true},
		{"onlyname", "", "", false},
		{"/onlyname/", "", "", false},
		{"测试/ /109", "", "", false},
		{"测试\\B端/109", "", "", false},
	} {
		g, l, ok := SplitProfileName(tc.in)
		if ok != tc.ok || g != tc.group || l != tc.leaf {
			t.Fatalf("SplitProfileName(%q) = (%q, %q, %v), want (%q, %q, %v)", tc.in, g, l, ok, tc.group, tc.leaf, tc.ok)
		}
	}

	path := filepath.Join(t.TempDir(), "ssh", "config.toml")
	cfg := &Config{Path: path, Groups: map[string]Group{}, Connections: map[string]Profile{}}

	if err := cfg.Add("测试/B端/109", Profile{Host: "192.168.98.109", User: "ticket"}); err != nil {
		t.Fatalf("add nested profile failed: %v", err)
	}
	if err := cfg.Add("a/b/c/db", Profile{Host: "10.0.0.5", User: "ops"}); err != nil {
		t.Fatalf("add 4-segment profile failed: %v", err)
	}
	// Adding an existing nested group via AddGroup must normalize and preserve existing connections.
	if norm, err := cfg.AddGroup("//测试//B端//"); err != nil || norm != "测试/B端" {
		t.Fatalf("AddGroup normalized unexpectedly: norm=%q err=%v", norm, err)
	}
	if len(cfg.Groups["测试/B端"].Connections) != 1 || cfg.Groups["测试/B端"].Connections[0] != "测试/B端/109" {
		t.Fatalf("AddGroup overwrote existing connections: %#v", cfg.Groups["测试/B端"])
	}
	if _, err := cfg.AddGroup("bad\\group"); err == nil {
		t.Fatal("AddGroup accepted backslash group name")
	}

	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	content := string(raw)
	if !strings.Contains(content, "group = \"测试/B端\"\nname = \"109\"") {
		t.Fatalf("TOML did not serialize nested group and leaf name cleanly:\n%s", content)
	}
	if !strings.Contains(content, "group = \"a/b/c\"\nname = \"db\"") {
		t.Fatalf("TOML did not serialize 3-level nested group cleanly:\n%s", content)
	}

	reloaded, err := LoadConfig(path, t.TempDir())
	if err != nil {
		t.Fatalf("reload nested config failed: %v", err)
	}
	if groups := reloaded.GroupsList(); len(groups) != 2 || groups[0] != "a/b/c" || groups[1] != "测试/B端" {
		t.Fatalf("unexpected reloaded groups: %v", groups)
	}
	name, p, err := reloaded.ResolveProfile("测试/B端/109")
	if err != nil || name != "测试/B端/109" || p.Host != "192.168.98.109" || p.ID != 1 {
		t.Fatalf("resolve nested profile by name failed: name=%q p=%#v err=%v", name, p, err)
	}
	nameByID, _, err := reloaded.ResolveProfile("2")
	if err != nil || nameByID != "a/b/c/db" {
		t.Fatalf("resolve nested profile by ID failed: name=%q err=%v", nameByID, err)
	}

	if err := reloaded.Remove("测试/B端/109"); err != nil {
		t.Fatalf("remove nested profile failed: %v", err)
	}
	if len(reloaded.Groups["测试/B端"].Connections) != 0 {
		t.Fatalf("nested group connections not cleaned on remove: %#v", reloaded.Groups["测试/B端"])
	}
}

func TestConfigEntriesInGroupPrefixBoundary(t *testing.T) {
	cfg := &Config{Groups: map[string]Group{}, Connections: map[string]Profile{}}
	for _, name := range []string{
		"测试/B端/109",
		"测试/B端/子组/110",
		"测试/C端/111",
		"测试/B端2/112",
		"测试2/A端/113",
		"prod/api",
	} {
		if err := cfg.Add(name, Profile{Host: "10.0.0.1", User: "u"}); err != nil {
			t.Fatal(err)
		}
	}

	gotRoot, err := cfg.EntriesInGroup("//测试/")
	if err != nil {
		t.Fatal(err)
	}
	if len(gotRoot) != 4 {
		t.Fatalf("EntriesInGroup(测试) got %d entries, want 4: %#v", len(gotRoot), gotRoot)
	}
	for _, e := range gotRoot {
		if strings.HasPrefix(e.Name, "测试2/") || strings.HasPrefix(e.Name, "prod/") {
			t.Fatalf("EntriesInGroup(测试) leaked unrelated profile: %s", e.Name)
		}
	}

	gotSub, err := cfg.EntriesInGroup("测试/B端")
	if err != nil {
		t.Fatal(err)
	}
	if len(gotSub) != 2 || gotSub[0].Name != "测试/B端/109" || gotSub[1].Name != "测试/B端/子组/110" {
		t.Fatalf("EntriesInGroup(测试/B端) unexpected entries: %#v", gotSub)
	}

	if _, err := cfg.EntriesInGroup("bad\\group"); err == nil {
		t.Fatal("EntriesInGroup accepted invalid backslash group")
	}
	if _, err := cfg.EntriesInGroup("   "); err == nil {
		t.Fatal("EntriesInGroup accepted blank group")
	}
}

func TestConfigPersistentProfileIDsNeverDriftOrReuse(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ssh", "config.toml")
	cfg := &Config{Path: path, Groups: map[string]Group{}, Connections: map[string]Profile{}}
	if err := cfg.Add("production/api", Profile{Host: "10.0.0.1", User: "deploy"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Add("production/db", Profile{Host: "10.0.0.2", User: "ops"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Add("staging/web", Profile{Host: "10.0.0.3", User: "ubuntu"}); err != nil {
		t.Fatal(err)
	}
	if err := cfg.Save(); err != nil {
		t.Fatal(err)
	}

	reloaded, err := LoadConfig(path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	name, p, err := reloaded.ResolveProfile("2")
	if err != nil || name != "production/db" || p.ID != 2 {
		t.Fatalf("resolve by numeric ID failed: name=%q p=%#v err=%v", name, p, err)
	}

	// Remove ID 2 and add an alphabetically earlier profile ("alpha/box").
	// Existing IDs (1, 3) must remain unchanged and the new profile must get ID 4.
	if err := reloaded.Remove("2"); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.Add("alpha/box", Profile{Host: "10.0.0.4", User: "admin"}); err != nil {
		t.Fatal(err)
	}
	if err := reloaded.Save(); err != nil {
		t.Fatal(err)
	}

	after, err := LoadConfig(path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := after.ResolveName("2"); err == nil {
		t.Fatal("removed profile ID 2 should not resolve")
	}
	if got, err := after.ResolveName("3"); err != nil || got != "staging/web" {
		t.Fatalf("existing ID 3 drifted: got=%q err=%v", got, err)
	}
	if got, err := after.ResolveName("4"); err != nil || got != "alpha/box" {
		t.Fatalf("new profile did not receive monotonic ID 4: got=%q err=%v", got, err)
	}
}

func TestConfigLegacyTOMLAutoAssignsDeterministicIDs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.toml")
	raw := "[[connections]]\ngroup=\"prod\"\nname=\"db\"\nhost=\"10.0.0.2\"\nuser=\"ops\"\n\n[[connections]]\ngroup=\"prod\"\nname=\"api\"\nhost=\"10.0.0.1\"\nuser=\"deploy\"\n"
	if err := os.WriteFile(path, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadConfig(path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	entries := cfg.Entries()
	if len(entries) != 2 || entries[0].ID != 1 || entries[0].Name != "prod/api" || entries[1].ID != 2 || entries[1].Name != "prod/db" {
		t.Fatalf("unexpected legacy auto-assigned entries: %#v", entries)
	}
}

func TestRuntimeManagerMultiSessionAliasShortIDAndProfileOps(t *testing.T) {
	fixture := newSSHFixture(t, "secret", false)
	knownHosts := fixture.KnownHosts(t, fixture.hostKey)
	profile := fixture.Profile("password")
	profile.KnownHosts = knownHosts
	cfg := testConfig()
	if err := cfg.Add("production/api", profile); err != nil {
		t.Fatal(err)
	}
	keychain := &fakeKeychain{values: map[string]string{"production/api": "secret"}, errors: map[string]error{}}
	broker := NewCredentialBroker(keychain, time.Minute)
	runtimeDir := shortRuntimeDir(t)
	manager := NewRuntimeManager(cfg, broker, runtimeDir, "")
	manager.StartTimeout = 5 * time.Second

	// Start first session by numeric profile ID "1" with alias "logs".
	s1, err := manager.StartWithOptions(context.Background(), "1", StartOptions{Name: "logs"})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manager.Kill(context.Background(), s1.ID) }()
	if s1.Profile != "production/api" || s1.Name != "logs" {
		t.Fatalf("unexpected first session state: %#v", s1)
	}

	// Duplicate active alias must fail with SESSION_CONFLICT.
	if _, err := manager.StartWithOptions(context.Background(), "1", StartOptions{Name: "logs"}); err == nil {
		t.Fatal("duplicate active session alias was accepted")
	} else if err := assertCode(err, CodeSessionConflict); err != nil {
		t.Fatal(err)
	}

	// Default start creates a second independent session for the same profile.
	s2, err := manager.Start(context.Background(), "production/api")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manager.Kill(context.Background(), s2.ID) }()
	if s2.ID == s1.ID || s2.PID == s1.PID {
		t.Fatalf("second session was not independent: s1=%#v s2=%#v", s1, s2)
	}

	// --reuse returns one of the existing active sessions without spawning a third.
	reused, err := manager.StartWithOptions(context.Background(), "1", StartOptions{Reuse: true})
	if err != nil {
		t.Fatal(err)
	}
	if reused.ID != s1.ID && reused.ID != s2.ID {
		t.Fatalf("--reuse created a third session instead of reusing: %s", reused.ID)
	}

	// ActiveSessions returns both active sessions.
	active, err := manager.ActiveSessions(context.Background(), "1")
	if err != nil || len(active) != 2 {
		t.Fatalf("expected 2 active sessions for profile 1: got=%#v err=%v", active, err)
	}

	// Exec by profile ID succeeds without ambiguity, and Exec by session alias & short prefix work.
	if res, err := manager.ExecProfileArgs(context.Background(), "1", []string{"echo", "via-profile"}); err != nil || string(res.Stdout) != "'echo' 'via-profile'" {
		t.Fatalf("exec by profile ID failed: %#v %v", res, err)
	}
	if res, err := manager.ExecSessionArgs(context.Background(), "logs", []string{"echo", "via-alias"}); err != nil || string(res.Stdout) != "'echo' 'via-alias'" {
		t.Fatalf("exec by alias failed: %#v %v", res, err)
	}
	if res, err := manager.ExecSessionArgs(context.Background(), ShortID(s2.ID), []string{"echo", "via-prefix"}); err != nil || string(res.Stdout) != "'echo' 'via-prefix'" {
		t.Fatalf("exec by short ID failed: %#v %v", res, err)
	}

	// Restart by alias preserves profile and alias while creating a fresh ID.
	restarted, err := manager.Restart(context.Background(), "logs", false)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = manager.Kill(context.Background(), restarted.ID) }()
	if restarted.ID == s1.ID || restarted.Name != "logs" || restarted.Profile != "production/api" {
		t.Fatalf("restart did not preserve alias with new ID: old=%s new=%#v", s1.ID, restarted)
	}

	// StopByProfile using numeric profile ID stops all active sessions for that profile.
	stopped, err := manager.StopByProfile(context.Background(), "1")
	if err != nil || len(stopped) != 2 {
		t.Fatalf("StopByProfile did not stop both sessions: stopped=%#v err=%v", stopped, err)
	}
	remaining, err := manager.ActiveSessions(context.Background(), "1")
	if err != nil || len(remaining) != 0 {
		t.Fatalf("expected 0 remaining sessions after StopByProfile: %#v %v", remaining, err)
	}
}

func TestWorkerCleanShellExitAutoStopsSession(t *testing.T) {
	conn := &fakeConnection{}
	w := &workerRuntime{
		State:   workerDiskState{State: State{ID: "clean-exit", Profile: "production/api", Status: StatusReady}},
		Token:   "token",
		Conn:    conn,
		Runtime: t.TempDir(),
		Idle:    time.Minute,
		Clock:   time.Now,
	}
	client, resp, err := attachPipe(t, w)
	if err != nil || resp.Error != nil {
		t.Fatalf("attach failed: %#v %v", resp, err)
	}
	defer client.Close()
	// Simulate clean remote exit (exit status 0 -> shell.Wait() returns nil).
	conn.shell.wait <- nil
	if err := waitForStatus(w, StatusStopped); err != nil {
		t.Fatalf("clean shell exit did not auto-stop idle worker: %v", err)
	}
}

func TestResolveSessionAmbiguousShortPrefixCarriesCandidates(t *testing.T) {
	dir := shortRuntimeDir(t)
	m := &RuntimeManager{Config: testConfig(), Runtime: dir}
	_ = m.writeState(workerDiskState{State: State{ID: "3f8a1c2d0001", Name: "logs", Profile: "production/api", Status: StatusAttached}, Endpoint: filepath.Join(dir, "1.sock")}, "t1")
	_ = m.writeState(workerDiskState{State: State{ID: "3f8a99990002", Profile: "production/api", Status: StatusDetached}, Endpoint: filepath.Join(dir, "2.sock")}, "t2")

	_, err := m.ResolveSession("3f8a")
	var typed *Error
	if !errors.As(err, &typed) || typed.Code != CodeSessionAmbiguous || typed.Exit != 2 || len(typed.Candidates) != 2 {
		t.Fatalf("expected SESSION_AMBIGUOUS with 2 candidates, got: %#v", err)
	}
	// Longer prefix uniquely matches.
	got, err := m.ResolveSession("3f8a1")
	if err != nil || got.ID != "3f8a1c2d0001" {
		t.Fatalf("unique longer prefix failed: %#v %v", got, err)
	}
}
