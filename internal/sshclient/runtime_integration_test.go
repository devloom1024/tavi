package sshclient

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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
	workerScript := filepath.Join(runtimeDir, "worker.sh")
	script := fmt.Sprintf("#!/bin/sh\nexec \"$TAVI_SSH_TEST_BINARY\" -test.run=TestSSHWorkerHelper -- \"$@\"\n")
	if err := os.WriteFile(workerScript, []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TAVI_SSH_TEST_BINARY", os.Args[0])
	t.Setenv("TAVI_SSH_WORKER_HELPER", "1")
	manager := NewRuntimeManager(cfg, broker, runtimeDir, workerScript)
	manager.StartTimeout = 5 * time.Second
	state, err := manager.Start(context.Background(), "production/api")
	if err != nil {
		t.Fatal(err)
	}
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
