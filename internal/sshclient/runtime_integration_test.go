package sshclient

import (
	"context"
	"os"
	"testing"
	"time"
)

func TestSSHRuntimeManagerStartsRealWorkerPIDAndIPC(t *testing.T) {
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
	state, err := manager.Start(context.Background(), "production/api")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = manager.Kill(context.Background(), state.ID) })
	if state.PID == 0 || state.PID == os.Getpid() || state.Status != StatusReady {
		t.Fatalf("worker was not a separate ready process: %#v", state)
	}
	result, err := manager.Exec(context.Background(), state.ID, "uname -a")
	if err != nil || string(result.Stdout) != "uname -a" {
		t.Fatalf("real worker IPC exec failed: %#v %v", result, err)
	}
	if err := manager.Stop(context.Background(), state.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(manager.statePath(state.ID)); !os.IsNotExist(err) {
		t.Fatalf("worker metadata survived confirmed stop: %v", err)
	}
}
