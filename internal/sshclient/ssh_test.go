package sshclient

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"
	"time"
)

type fakeKeychain struct {
	mu             sync.Mutex
	value          string
	reads, deletes int
}

func (k *fakeKeychain) Get(string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.reads++
	if k.value == "" {
		return "", ErrCredentialMissing
	}
	return k.value, nil
}
func (k *fakeKeychain) Delete(string) error { k.mu.Lock(); k.deletes++; k.mu.Unlock(); return nil }

func TestCredentialBrokerCachesAndLocksWithoutSecretInStatus(t *testing.T) {
	k := &fakeKeychain{value: "secret"}
	b := NewCredentialBroker(k, time.Minute)
	now := time.Unix(100, 0)
	b.SetClock(func() time.Time { return now })
	if _, err := b.Use("prod/api"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.Use("prod/api"); err != nil {
		t.Fatal(err)
	}
	if k.reads != 1 {
		t.Fatalf("reads=%d", k.reads)
	}
	status := b.Status()
	if len(status) != 1 || status[0].Remaining != time.Minute {
		t.Fatalf("unexpected status %#v", status)
	}
	for _, s := range status {
		if s.Reference == "secret" {
			t.Fatal("secret leaked in status")
		}
	}
	b.Lock()
	if len(b.Status()) != 0 {
		t.Fatal("lock did not clear cache")
	}
}

type fakeConnector struct {
	conn *MemoryConnection
	got  Credential
}

func (c *fakeConnector) Connect(_ context.Context, _ Profile, cred Credential) (Connection, error) {
	c.got = cred
	return c.conn, nil
}

func TestManagerLifecycleAndExpiry(t *testing.T) {
	cfg := &Config{Connections: map[string]Profile{"prod/api": {Host: "127.0.0.1", User: "deploy", IdleTimeout: time.Minute}}, Groups: map[string]Group{}}
	k := &fakeKeychain{value: "secret"}
	b := NewCredentialBroker(k, time.Minute)
	now := time.Unix(100, 0)
	b.SetClock(func() time.Time { return now })
	c := &fakeConnector{conn: &MemoryConnection{ExecFunc: func(context.Context, string) (ExecResult, error) { return ExecResult{ExitCode: 0}, nil }}}
	m := NewManager(cfg, c, b, t.TempDir())
	m.SetClock(func() time.Time { return now })
	s, err := m.Start(context.Background(), "prod/api")
	if err != nil {
		t.Fatal(err)
	}
	if s.Status != StatusReady || s.ID == "" {
		t.Fatalf("bad state %#v", s)
	}
	if again, err := m.Start(context.Background(), "prod/api"); err != nil || again.ID != s.ID {
		t.Fatalf("start was not idempotent: %#v %v", again, err)
	}
	if _, err := m.Attach(s.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Detach(s.ID); err != nil {
		t.Fatal(err)
	}
	now = now.Add(time.Minute)
	expired := m.Sweep(now)
	if len(expired) != 1 || expired[0] != s.ID {
		t.Fatalf("expired=%v", expired)
	}
	if err := m.Stop(context.Background(), s.ID); err != nil {
		t.Fatal("stop should be idempotent", err)
	}
}

func TestConfigDefaultsAndExplicitPath(t *testing.T) {
	path := t.TempDir() + "/config.toml"
	if err := os.WriteFile(path, []byte("[connections.\"prod/api\"]\nhost = \"localhost\"\nuser = \"deploy\"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(path, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Profile("prod/api")
	if err != nil {
		t.Fatal(err)
	}
	if p.Port != DefaultPort || p.IdleTimeout != DefaultIdle || p.CredentialTTL != DefaultCredential {
		t.Fatalf("defaults not applied %#v", p)
	}
	var typed *Error
	if _, err := c.Profile("missing/api"); err == nil || !errors.As(err, &typed) {
		t.Fatalf("expected profile error: %v", err)
	}
}
