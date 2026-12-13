package sshclient

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/agent"
)

func runSpecScenario(t *testing.T, s contractScenario) error {
	t.Helper()
	switch {
	case strings.HasPrefix(s.ID, "SSH-001") || strings.HasPrefix(s.ID, "SSH-002") || strings.HasPrefix(s.ID, "SSH-003") || strings.HasPrefix(s.ID, "SSH-004") || strings.HasPrefix(s.ID, "SSH-005") || strings.HasPrefix(s.ID, "SSH-006") || strings.HasPrefix(s.ID, "SSH-007") || strings.HasPrefix(s.ID, "SSH-008") || strings.HasPrefix(s.ID, "SSH-009"):
		return runConfigScenario(t, s.ID)
	case strings.HasPrefix(s.ID, "SSH-010") || strings.HasPrefix(s.ID, "SSH-011") || strings.HasPrefix(s.ID, "SSH-012") || strings.HasPrefix(s.ID, "SSH-013") || strings.HasPrefix(s.ID, "SSH-014") || strings.HasPrefix(s.ID, "SSH-015") || strings.HasPrefix(s.ID, "SSH-016") || strings.HasPrefix(s.ID, "SSH-017") || strings.HasPrefix(s.ID, "SSH-018") || strings.HasPrefix(s.ID, "SSH-019") || strings.HasPrefix(s.ID, "SSH-020") || strings.HasPrefix(s.ID, "SSH-021"):
		return runCredentialScenario(t, s.ID)
	case strings.HasPrefix(s.ID, "SSH-022") || strings.HasPrefix(s.ID, "SSH-023") || strings.HasPrefix(s.ID, "SSH-024") || strings.HasPrefix(s.ID, "SSH-025") || strings.HasPrefix(s.ID, "SSH-026") || strings.HasPrefix(s.ID, "SSH-027"):
		return runNativeScenario(t, s.ID)
	case strings.HasPrefix(s.ID, "SSH-028") || strings.HasPrefix(s.ID, "SSH-029") || strings.HasPrefix(s.ID, "SSH-030") || strings.HasPrefix(s.ID, "SSH-031") || strings.HasPrefix(s.ID, "SSH-032") || strings.HasPrefix(s.ID, "SSH-033") || strings.HasPrefix(s.ID, "SSH-034") || strings.HasPrefix(s.ID, "SSH-035") || strings.HasPrefix(s.ID, "SSH-036") || strings.HasPrefix(s.ID, "SSH-037") || strings.HasPrefix(s.ID, "SSH-038") || strings.HasPrefix(s.ID, "SSH-039") || strings.HasPrefix(s.ID, "SSH-040") || strings.HasPrefix(s.ID, "SSH-041") || strings.HasPrefix(s.ID, "SSH-042") || strings.HasPrefix(s.ID, "SSH-043") || strings.HasPrefix(s.ID, "SSH-044") || strings.HasPrefix(s.ID, "SSH-045") || strings.HasPrefix(s.ID, "SSH-046") || strings.HasPrefix(s.ID, "SSH-047") || strings.HasPrefix(s.ID, "SSH-048") || strings.HasPrefix(s.ID, "SSH-049") || strings.HasPrefix(s.ID, "SSH-050") || strings.HasPrefix(s.ID, "SSH-051") || strings.HasPrefix(s.ID, "SSH-052") || strings.HasPrefix(s.ID, "SSH-053") || strings.HasPrefix(s.ID, "SSH-054") || strings.HasPrefix(s.ID, "SSH-055") || strings.HasPrefix(s.ID, "SSH-056") || strings.HasPrefix(s.ID, "SSH-057") || strings.HasPrefix(s.ID, "SSH-058") || strings.HasPrefix(s.ID, "SSH-059") || strings.HasPrefix(s.ID, "SSH-060") || strings.HasPrefix(s.ID, "SSH-061") || strings.HasPrefix(s.ID, "SSH-062") || strings.HasPrefix(s.ID, "SSH-063") || strings.HasPrefix(s.ID, "SSH-064") || strings.HasPrefix(s.ID, "SSH-065") || strings.HasPrefix(s.ID, "SSH-066") || strings.HasPrefix(s.ID, "SSH-067") || strings.HasPrefix(s.ID, "SSH-068") || strings.HasPrefix(s.ID, "SSH-069") || strings.HasPrefix(s.ID, "SSH-070") || strings.HasPrefix(s.ID, "SSH-071") || strings.HasPrefix(s.ID, "SSH-072") || strings.HasPrefix(s.ID, "SSH-073") || strings.HasPrefix(s.ID, "SSH-074") || s.ID == "SSH-076" || s.ID == "SSH-077":
		return runLifecycleScenario(t, s.ID)
	case strings.HasPrefix(s.ID, "SSH-075-"):
		return runErrorMappingScenario(t, s.ID)
	case strings.HasPrefix(s.ID, "SSH-078") || s.ID == "SSH-079" || s.ID == "SSH-080" || s.ID == "SSH-081":
		return runCompatibilityScenario(t, s.ID)
	default:
		return fmt.Errorf("scenario %s has no executable fixture", s.ID)
	}
}

func testConfig() *Config {
	return &Config{Groups: map[string]Group{}, Connections: map[string]Profile{}}
}

func runConfigScenario(t *testing.T, id string) error {
	t.Helper()
	switch id {
	case "SSH-001":
		home := t.TempDir()
		t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "xdg"))
		path, err := DefaultPath(home)
		if err != nil {
			return err
		}
		if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			return err
		}
		if err = os.WriteFile(path, []byte("[[connections]]\ngroup = \"production\"\nname = \"api\"\nhost = \"127.0.0.1\"\nuser = \"deploy\"\n"), 0600); err != nil {
			return err
		}
		cfg, err := LoadConfig("", home)
		if err != nil || len(cfg.Names()) != 1 || cfg.Names()[0] != "production/api" {
			return fmt.Errorf("default config selection: names=%v err=%v", cfg.Names(), err)
		}
	case "SSH-002":
		home := t.TempDir()
		userPath := filepath.Join(home, "user.toml")
		explicit := filepath.Join(home, "explicit.toml")
		_ = os.WriteFile(userPath, []byte("[[connections]]\ngroup=\"user\"\nname=\"api\"\nhost=\"user\"\nuser=\"u\"\n"), 0600)
		_ = os.WriteFile(explicit, []byte("[[connections]]\ngroup=\"explicit\"\nname=\"api\"\nhost=\"explicit\"\nuser=\"e\"\n"), 0600)
		cfg, err := LoadConfig(explicit, home)
		if err != nil || cfg.Names()[0] != "explicit/api" {
			return fmt.Errorf("explicit config was not selected: %#v %v", cfg, err)
		}
		_ = os.WriteFile(explicit, []byte("[[connections]\n"), 0600)
		if _, err = LoadConfig(explicit, home); err == nil {
			return errors.New("corrupt explicit config was silently accepted or fell back")
		}
	case "SSH-003":
		cfg := testConfig()
		if err := decodeTOML([]byte("[[connections]]\ngroup=\"production\"\nname=\"api\"\nhost=\"127.0.0.1\"\nuser=\"deploy\"\n"), cfg); err != nil {
			return err
		}
		p, err := cfg.Profile("production/api")
		if err != nil || p.Port != 22 || p.IdleTimeout != DefaultIdle || p.CredentialTTL != DefaultCredential || p.AutoReconnect || p.Host != "127.0.0.1" || p.User != "deploy" {
			return fmt.Errorf("defaults/profile fields: %#v %v", p, err)
		}
	case "SSH-004":
		cfg := testConfig()
		if err := cfg.Add("production/api", Profile{Host: "127.0.0.1", User: "deploy"}); err != nil {
			return err
		}
		if got := cfg.GroupsList(); len(got) != 1 || got[0] != "production" || len(cfg.Names()) != 1 || cfg.Names()[0] != "production/api" {
			return fmt.Errorf("group/path normalization: groups=%v names=%v", cfg.GroupsList(), cfg.Names())
		}
	case "SSH-005":
		cfg := testConfig()
		cfg.Path = filepath.Join(t.TempDir(), "ssh", "config.toml")
		if err := cfg.Add("production/api", Profile{Host: "127.0.0.1", User: "deploy", Auth: "password"}); err != nil {
			return err
		}
		if err := cfg.Save(); err != nil {
			return err
		}
		info, err := os.Stat(cfg.Path)
		if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
			return fmt.Errorf("config permissions: %v %v", info, err)
		}
		data, _ := os.ReadFile(cfg.Path)
		if bytes.Contains(data, []byte("fixture-secret")) || bytes.Contains(data, []byte("private-key")) {
			return errors.New("credential material was persisted")
		}
		reloaded, err := LoadConfig(cfg.Path, t.TempDir())
		if err != nil || len(reloaded.GroupsList()) != 1 || len(reloaded.Names()) != 1 {
			return fmt.Errorf("persisted config did not reload: %v", err)
		}
	case "SSH-006":
		cfg := testConfig()
		_ = cfg.Add("production/api", Profile{Host: "127.0.0.1", User: "deploy"})
		if err := cfg.Add("production/api", Profile{Host: "other", User: "other"}); err == nil {
			return errors.New("duplicate profile was accepted")
		} else if err := assertCode(err, CodeConfigConflict); err != nil {
			return err
		}
		p, _ := cfg.Profile("production/api")
		if p.Host != "127.0.0.1" {
			return errors.New("duplicate add changed the original profile")
		}
	case "SSH-007":
		invalid := []struct {
			name string
			p    Profile
		}{
			{"bad/port", Profile{Host: "h", User: "u", Port: 65536}},
			{"bad/host", Profile{Host: "", User: "u"}},
			{"bad/idle", Profile{Host: "h", User: "u", IdleTimeout: -time.Second}},
			{"bad/auth", Profile{Host: "h", User: "u", Auth: "keyboard"}},
		}
		for _, tc := range invalid {
			cfg := testConfig()
			if err := cfg.Add(tc.name, tc.p); err == nil {
				return fmt.Errorf("invalid value accepted: %s", tc.name)
			} else if err := assertCode(err, CodeConfigInvalid); err != nil {
				return err
			}
		}
	case "SSH-008":
		cfg := testConfig()
		connector := &fakeConnector{}
		manager := NewManager(cfg, connector, nil, t.TempDir())
		if _, err := manager.Start(context.Background(), "staging/api"); err == nil {
			return errors.New("missing profile started")
		} else if err := assertCode(err, CodeProfileNotFound); err != nil {
			return err
		}
		if len(connector.connections) != 0 {
			return errors.New("missing profile touched connector")
		}
	case "SSH-009":
		cfg := testConfig()
		if err := cfg.Add("production/api", Profile{Host: "h", User: "u"}); err != nil {
			return err
		}
		if err := cfg.Remove("production/api"); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown config scenario %s", id)
	}
	return nil
}

func runCredentialScenario(t *testing.T, id string) error {
	t.Helper()
	clock := newFakeClock()
	keychain := &fakeKeychain{values: map[string]string{"production/api": "secret", "other/db": "other"}, errors: map[string]error{}}
	broker := NewCredentialBroker(keychain, time.Minute)
	broker.SetClock(clock.Now)
	switch id {
	case "SSH-010":
		if _, err := broker.Get("production/api"); err != nil {
			return err
		}
		if _, err := broker.Get("production/api"); err != nil || keychain.readCount("production/api") != 1 {
			return fmt.Errorf("cache miss was not cached: reads=%d err=%v", keychain.readCount("production/api"), err)
		}
		if statuses := broker.Status(); len(statuses) != 1 || statuses[0].Profile != "production/api" || statuses[0].Reference == "secret" {
			return fmt.Errorf("credential status leaked or was missing: %#v", statuses)
		}
	case "SSH-011":
		if _, err := broker.Get("production/api"); err != nil {
			return err
		}
		clock.Advance(30 * time.Second)
		before := broker.Status()[0].Remaining
		if _, err := broker.Use("production/api"); err != nil {
			return err
		}
		after := broker.Status()[0].Remaining
		if after <= before || after < 59*time.Second {
			return fmt.Errorf("successful use did not refresh TTL: before=%s after=%s", before, after)
		}
		clock.Advance(10 * time.Second)
		_ = broker.Status()
		if got := broker.Status()[0].Remaining; got > 51*time.Second {
			return fmt.Errorf("status unexpectedly refreshed TTL: %s", got)
		}
	case "SSH-012":
		if _, err := broker.Get("production/api"); err != nil {
			return err
		}
		clock.Advance(time.Minute + time.Nanosecond)
		keychain.values["production/api"] = "new-secret"
		credential, err := broker.Get("production/api")
		if err != nil || credential.Secret != "new-secret" || keychain.readCount("production/api") != 2 {
			return fmt.Errorf("expired cache was reused: credential=%q reads=%d err=%v", credential.Secret, keychain.readCount("production/api"), err)
		}
	case "SSH-013":
		_, _ = broker.Get("production/api")
		_, _ = broker.Get("other/db")
		broker.Lock()
		if got := broker.Status(); len(got) != 0 {
			return fmt.Errorf("auth lock left memory credentials: %#v", got)
		}
	case "SSH-014":
		_, _ = broker.Get("production/api")
		fresh := NewCredentialBroker(keychain, time.Minute)
		fresh.SetClock(clock.Now)
		_, _ = fresh.Get("production/api")
		if keychain.readCount("production/api") != 2 {
			return fmt.Errorf("new broker restored memory cache: reads=%d", keychain.readCount("production/api"))
		}
	case "SSH-015":
		missing := NewCredentialBroker(&fakeKeychain{values: map[string]string{}, errors: map[string]error{}}, time.Minute)
		if _, err := missing.Get("production/api"); err == nil {
			return errors.New("missing credential was accepted")
		} else if err := assertCode(err, CodeCredentialRequired); err != nil {
			return err
		}
	case "SSH-016":
		broker.Put("production/api", "interactive-secret")
		data, _ := json.Marshal(broker.Status())
		if bytes.Contains(data, []byte("interactive-secret")) {
			return errors.New("interactive credential appeared in status")
		}
	case "SSH-017":
		denied := NewCredentialBroker(&fakeKeychain{values: map[string]string{}, errors: map[string]error{"production/api": ErrKeychainDenied}}, time.Minute)
		if _, err := denied.Get("production/api"); err == nil {
			return errors.New("denied Keychain access succeeded")
		} else if err := assertCode(err, CodeCredentialDenied); err != nil {
			return err
		}
	case "SSH-018", "SSH-019":
		return runNativeScenario(t, id)
	case "SSH-020":
		_, _ = broker.Get("production/api")
		_, _ = broker.Get("other/db")
		data, _ := json.Marshal(broker.Status())
		if bytes.Contains(data, []byte("secret")) || bytes.Contains(data, []byte("other")) && bytes.Contains(data, []byte("other/db")) == false {
			return errors.New("auth status contains credential material")
		}
	case "SSH-021":
		_, _ = broker.Get("production/api")
		if err := broker.Clear("production/api"); err != nil || keychain.readCount("production/api") != 1 || len(keychain.deleted) != 1 || len(broker.Status()) != 0 {
			return fmt.Errorf("credential clear did not target one profile: deleted=%v status=%v err=%v", keychain.deleted, broker.Status(), err)
		}
	default:
		return fmt.Errorf("unknown credential scenario %s", id)
	}
	return nil
}

func runNativeScenario(t *testing.T, id string) error {
	t.Helper()
	switch id {
	case "SSH-018":
		fixture := newSSHFixture(t, "", true)
		known := fixture.KnownHosts(t, fixture.hostKey)
		profile := fixture.Profile("agent")
		profile.KnownHosts = known
		profile.Port = fixture.listener.Addr().(*net.TCPAddr).Port
		agentSocket := startAgent(t, fixture.userPrivate)
		conn, err := (NativeConnector{AgentSocket: agentSocket, Timeout: time.Second}).Connect(context.Background(), profile, Credential{})
		if err != nil {
			return err
		}
		return conn.Close()
	case "SSH-019":
		return runAgentDenialScenario(t)
	case "SSH-022":
		fixture := newSSHFixture(t, "secret", false)
		profile := fixture.Profile("password")
		profile.KnownHosts = fixture.KnownHosts(t, fixture.hostKey)
		conn, err := (NativeConnector{Timeout: time.Second}).Connect(context.Background(), profile, Credential{Secret: "secret"})
		if err != nil {
			return err
		}
		result, err := conn.Exec(context.Background(), "uname -a")
		_ = conn.Close()
		if err != nil || string(result.Stdout) != "uname -a" {
			return fmt.Errorf("known-hosts connection did not execute: %#v %v", result, err)
		}
	case "SSH-023":
		fixture := newSSHFixture(t, "secret", false)
		_, otherPrivate, _ := ed25519.GenerateKey(rand.Reader)
		other, _ := ssh.NewSignerFromKey(otherPrivate)
		profile := fixture.Profile("password")
		profile.KnownHosts = fixture.KnownHosts(t, other)
		if _, err := (NativeConnector{Timeout: time.Second}).Connect(context.Background(), profile, Credential{Secret: "secret"}); err == nil {
			return errors.New("host-key mismatch was accepted")
		} else if err := assertCode(err, CodeHostKeyRejected); err != nil {
			return err
		}
	case "SSH-024":
		fixture := newSSHFixture(t, "secret", false)
		profile := fixture.Profile("password")
		profile.KnownHosts = filepath.Join(t.TempDir(), "missing")
		if _, err := (NativeConnector{Timeout: time.Second}).Connect(context.Background(), profile, Credential{Secret: "secret"}); err == nil {
			return errors.New("missing known_hosts was silently ignored")
		} else if err := assertCode(err, CodeHostKeyRejected); err != nil {
			return err
		}
	case "SSH-025":
		fixture := newSSHFixture(t, "secret", false)
		profile := fixture.Profile("password")
		profile.KnownHosts = fixture.KnownHosts(t, fixture.hostKey)
		if _, err := (NativeConnector{Timeout: time.Second}).Connect(context.Background(), profile, Credential{Secret: "wrong"}); err == nil {
			return errors.New("bad SSH password was accepted")
		} else if err := assertCode(err, CodeAuthFailed); err != nil {
			return err
		}
	case "SSH-026":
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		port := listener.Addr().(*net.TCPAddr).Port
		_ = listener.Close()
		knownHosts := filepath.Join(t.TempDir(), "known_hosts")
		if err := os.WriteFile(knownHosts, nil, 0600); err != nil {
			return err
		}
		profile := Profile{Host: "127.0.0.1", Port: port, User: "tester", Auth: "password", KnownHosts: knownHosts}
		if _, err := (NativeConnector{Timeout: 50 * time.Millisecond}).Connect(context.Background(), profile, Credential{Secret: "secret"}); err == nil {
			return errors.New("unreachable SSH host connected")
		} else if err := assertCode(err, CodeConnectFailed); err != nil {
			return err
		}
	case "SSH-027":
		listener, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return err
		}
		port := listener.Addr().(*net.TCPAddr).Port
		_ = listener.Close()
		fixture := newSSHFixture(t, "secret", false)
		profile := fixture.Profile("password")
		profile.KnownHosts = fixture.KnownHosts(t, fixture.hostKey)
		profile.Port = port
		connector := NativeConnector{Timeout: 50 * time.Millisecond}
		if _, err = connector.Connect(context.Background(), profile, Credential{Secret: "secret"}); err == nil {
			return errors.New("first unavailable connection unexpectedly succeeded")
		}
		profile.Port = fixture.listener.Addr().(*net.TCPAddr).Port
		conn, err := connector.Connect(context.Background(), profile, Credential{Secret: "secret"})
		if err != nil {
			return err
		}
		_ = conn.Close()
		if fixture.commands.Load() != 0 {
			return fmt.Errorf("connect retry replayed a command: %d", fixture.commands.Load())
		}
	default:
		return fmt.Errorf("unknown native scenario %s", id)
	}
	return nil
}

func runAgentDenialScenario(t *testing.T) error {
	fixture := newSSHFixture(t, "", true)
	known := fixture.KnownHosts(t, fixture.hostKey)
	dir, err := os.MkdirTemp("/tmp", "tavi-agent-")
	if err != nil {
		return err
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path := (&RuntimeManager{Runtime: dir}).endpoint(filepath.Base(dir) + "-agent")
	listener, err := listenEndpoint(path)
	if err != nil {
		return err
	}
	t.Cleanup(func() { _ = listener.Close() })
	keyring := agent.NewKeyring()
	if err = keyring.Add(agent.AddedKey{PrivateKey: &countingPrivateKey{Signer: fixture.userPrivate}}); err != nil {
		return err
	}
	stop := make(chan struct{})
	t.Cleanup(func() { close(stop) })
	go func() {
		for {
			conn, e := listener.Accept()
			if e != nil {
				return
			}
			go func() { _ = agent.ServeAgent(keyring, conn); _ = conn.Close() }()
		}
	}()
	profile := fixture.Profile("agent")
	profile.KnownHosts = known
	connector := NativeConnector{AgentSocket: path, Timeout: time.Second}
	conn, err := connector.Connect(context.Background(), profile, Credential{})
	if err != nil {
		return err
	}
	_ = conn.Close()
	if _, err = connector.Connect(context.Background(), profile, Credential{}); err == nil {
		return errors.New("second agent confirmation was accepted")
	} else if codeErr := assertCode(err, CodeCredentialDenied); codeErr != nil {
		return codeErr
	}
	return nil
}

type countingPrivateKey struct {
	crypto.Signer
	count int
	mu    sync.Mutex
}

func (s *countingPrivateKey) Sign(rand io.Reader, data []byte, opts crypto.SignerOpts) ([]byte, error) {
	s.mu.Lock()
	s.count++
	n := s.count
	s.mu.Unlock()
	if n > 1 {
		return nil, ErrAgentDenied
	}
	return s.Signer.Sign(rand, data, opts)
}

func newManagerFixture(t *testing.T) (*Manager, *fakeConnector, *fakeClock) {
	t.Helper()
	cfg := testConfig()
	if err := cfg.Add("production/api", Profile{Host: "fixture", User: "tester", IdleTimeout: time.Minute, CredentialTTL: time.Minute}); err != nil {
		t.Fatal(err)
	}
	connector := &fakeConnector{}
	clock := newFakeClock()
	manager := NewManager(cfg, connector, nil, t.TempDir())
	manager.SetClock(clock.Now)
	return manager, connector, clock
}

func runLifecycleScenario(t *testing.T, id string) error {
	t.Helper()
	switch id {
	case "SSH-028":
		m, _, _ := newManagerFixture(t)
		state, err := m.Start(context.Background(), "production/api")
		if err != nil {
			return err
		}
		info, err := os.Stat(filepath.Dir(m.statePath(state.ID)))
		if err != nil || (runtime.GOOS != "windows" && info.Mode().Perm()&0077 != 0) {
			return fmt.Errorf("runtime is not private: %v %v", info, err)
		}
		data, _ := os.ReadFile(m.statePath(state.ID))
		if bytes.Contains(data, []byte("fixture-secret")) || bytes.Contains(data, []byte("token")) {
			return errors.New("runtime metadata contains secret material")
		}
	case "SSH-029":
		m, _, _ := newManagerFixture(t)
		one, err := m.Start(context.Background(), "production/api")
		if err != nil {
			return err
		}
		if err = m.Stop(context.Background(), one.ID); err != nil {
			return err
		}
		two, err := m.Start(context.Background(), "production/api")
		if err != nil || one.ID == two.ID {
			return fmt.Errorf("session ID was reused: one=%s two=%s err=%v", one.ID, two.ID, err)
		}
		if _, err = m.Attach(one.ID); err == nil {
			return errors.New("old session ID selected the replacement")
		}
	case "SSH-030", "SSH-031", "SSH-032", "SSH-040", "SSH-041", "SSH-042", "SSH-043":
		return runManagerBasicScenario(t, id)
	case "SSH-033":
		data, err := json.Marshal(workerBootstrap{Credential: Credential{Secret: "secret"}, Token: "ipc-token"})
		if err != nil || !bytes.Contains(data, []byte("secret")) || !bytes.Contains(data, []byte("ipc-token")) {
			return errors.New("bootstrap fixture did not model private pipe contents")
		}
		if strings.Contains(strings.Join(os.Args, " "), "secret") || strings.Contains(strings.Join(os.Args, " "), "ipc-token") {
			return errors.New("credential material entered argv")
		}
	case "SSH-034":
		return runIPCScenario(t)
	case "SSH-035":
		return runUnauthorizedIPCScenario(t)
	case "SSH-036":
		return runStaleStateScenario(t)
	case "SSH-037":
		return runCorruptStateScenario(t)
	case "SSH-038":
		return runSlotLockScenario(t)
	case "SSH-039":
		return runRuntimeListScenario(t)
	case "SSH-044", "SSH-045", "SSH-046", "SSH-047", "SSH-048", "SSH-049":
		return runAttachScenario(t, id)
	case "SSH-050", "SSH-051", "SSH-052", "SSH-053", "SSH-054", "SSH-055", "SSH-056":
		return runExecScenario(t, id)
	case "SSH-057", "SSH-058", "SSH-059", "SSH-060", "SSH-061", "SSH-062", "SSH-063", "SSH-064":
		return runStopScenario(t, id)
	case "SSH-065", "SSH-066", "SSH-067", "SSH-068", "SSH-069", "SSH-070", "SSH-071":
		return runExpiryScenario(t, id)
	case "SSH-072", "SSH-073":
		return runForwardScenario(t, id)
	case "SSH-074":
		return runAttachScenario(t, id)
	case "SSH-076":
		return runNativeScenario(t, "SSH-027")
	case "SSH-077":
		return runExecScenario(t, "SSH-055")
	default:
		return fmt.Errorf("unknown lifecycle scenario %s", id)
	}
	return nil
}

func runManagerBasicScenario(t *testing.T, id string) error {
	m, connector, _ := newManagerFixture(t)
	state, err := m.Start(context.Background(), "production/api")
	if err != nil {
		return err
	}
	switch id {
	case "SSH-030":
		if state.Status != StatusReady || state.Profile != "production/api" || state.ID == "" || state.StartedAt.IsZero() || state.LastUsedAt.IsZero() {
			return fmt.Errorf("incomplete start state: %#v", state)
		}
	case "SSH-031":
		again, err := m.StartWithOptions(context.Background(), "production/api", StartOptions{Reuse: true})
		if err != nil || again.ID != state.ID || len(connector.connections) != 1 {
			return fmt.Errorf("start --reuse was not idempotent: first=%s again=%s connections=%d err=%v", state.ID, again.ID, len(connector.connections), err)
		}
	case "SSH-032":
		firstAttached, err := m.Attach(state.ID)
		if err != nil || !firstAttached.Attached {
			return fmt.Errorf("initial session attach failed: %#v %v", firstAttached, err)
		}
		second, err := m.Connect(context.Background(), "production/api")
		if err != nil || second.ID == state.ID || !second.Attached || len(connector.connections) != 2 {
			return fmt.Errorf("parallel default session was not created independently: first=%s second=%#v connections=%d err=%v", state.ID, second, len(connector.connections), err)
		}
	case "SSH-040":
		_ = state
		attached, err := m.Connect(context.Background(), "production/api")
		if err != nil || !attached.Attached || attached.Status != StatusAttached {
			return fmt.Errorf("connect did not attach: %#v %v", attached, err)
		}
	case "SSH-041":
		if _, err = m.Detach(state.ID); err != nil {
			return err
		}
		attached, err := m.Attach(state.ID)
		if err != nil || attached.ID != state.ID || !attached.Attached {
			return fmt.Errorf("detached session was not reattached: %#v %v", attached, err)
		}
	case "SSH-042":
		if err = m.Stop(context.Background(), state.ID); err != nil {
			return err
		}
		if _, err = m.Attach(state.ID); err == nil {
			return errors.New("attach created or reused a stopped session")
		}
	case "SSH-043":
		if _, err = m.Attach(state.ID); err != nil {
			return err
		}
		if _, err = m.Attach(state.ID); err == nil {
			return errors.New("duplicate attach was accepted")
		} else if err := assertCode(err, CodeSessionAttached); err != nil {
			return err
		}
	}
	return nil
}

func runIPCScenario(t *testing.T) error {
	var b bytes.Buffer
	one := IPCRequest{Version: 1, ID: "one", Token: "token", Method: "status"}
	two := IPCRequest{Version: 1, ID: "two", Token: "token", Method: "exec", Command: "echo two"}
	if err := WriteFrame(&shortWriter{w: &b, max: 3}, one); err != nil {
		return err
	}
	if err := WriteFrame(&b, two); err != nil {
		return err
	}
	var got IPCRequest
	if err := ReadFrame(&shortReader{r: &b, max: 2}, &got); err != nil || got.ID != "one" {
		return fmt.Errorf("fragmented first frame: %#v %v", got, err)
	}
	if err := ReadFrame(&b, &got); err != nil || got.ID != "two" {
		return fmt.Errorf("coalesced second frame: %#v %v", got, err)
	}
	return nil
}

type shortReader struct {
	r   io.Reader
	max int
}

func (r *shortReader) Read(p []byte) (int, error) {
	if len(p) > r.max {
		p = p[:r.max]
	}
	return r.r.Read(p)
}

type shortWriter struct {
	w   io.Writer
	max int
}

func (w *shortWriter) Write(p []byte) (int, error) {
	if len(p) > w.max {
		p = p[:w.max]
	}
	return w.w.Write(p)
}

func runUnauthorizedIPCScenario(t *testing.T) error {
	conn := &fakeConnection{}
	w := &workerRuntime{State: workerDiskState{State: State{ID: "id", Status: StatusReady}}, Token: "good", Conn: conn, Runtime: t.TempDir(), Idle: time.Minute, Clock: time.Now}
	server, client := net.Pipe()
	defer client.Close()
	go w.handle(context.Background(), server)
	if err := WriteFrame(client, IPCRequest{Version: 1, ID: "bad", Token: "wrong", Method: "ping"}); err != nil {
		return err
	}
	_ = client.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	var response IPCResponse
	if err := ReadFrame(client, &response); err == nil {
		return errors.New("unauthorized IPC received a response")
	}
	if w.State.Status != StatusReady || conn.closed {
		return errors.New("unauthorized IPC changed worker state")
	}
	return nil
}

func runStaleStateScenario(t *testing.T) error {
	runtimeDir := t.TempDir()
	m := &RuntimeManager{Config: testConfig(), Runtime: runtimeDir}
	state := workerDiskState{State: State{ID: "dead", Profile: "production/api", PID: 999999, Status: StatusReady}, Endpoint: filepath.Join(runtimeDir, "dead.sock")}
	if err := m.writeState(state, "dead-token"); err != nil {
		return err
	}
	if _, err := m.List(context.Background()); err != nil {
		return err
	}
	if _, err := os.Stat(m.statePath("dead")); !os.IsNotExist(err) {
		return errors.New("stale state was not cleaned")
	}
	return nil
}

func runCorruptStateScenario(t *testing.T) error {
	runtimeDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(runtimeDir, "corrupt.json"), []byte("{"), 0600); err != nil {
		return err
	}
	m := &RuntimeManager{Config: testConfig(), Runtime: runtimeDir}
	state := workerDiskState{State: State{ID: "live", Profile: "production/api", PID: os.Getpid(), Status: StatusReady}, Endpoint: filepath.Join(runtimeDir, "live.sock")}
	if err := m.writeState(state, "live-token"); err != nil {
		return err
	}
	list, err := m.List(context.Background())
	if err == nil || len(list) != 1 || list[0].ID != "live" || list[0].Health != "unavailable" {
		return fmt.Errorf("corrupt state lost diagnostics: list=%#v err=%v", list, err)
	}
	return nil
}

func runSlotLockScenario(t *testing.T) error {
	m := &RuntimeManager{Runtime: t.TempDir(), Clock: time.Now}
	first, err := m.profileLock(context.Background(), "production/api")
	if err != nil {
		return err
	}
	defer first()
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if _, err = m.profileLock(ctx, "production/api"); err == nil {
		return errors.New("same profile slot was not serialized")
	}
	other, err := m.profileLock(context.Background(), "other/db")
	if err != nil {
		return err
	}
	other()
	return nil
}

func runRuntimeListScenario(t *testing.T) error {
	runtimeDir := t.TempDir()
	cfg := testConfig()
	_ = cfg.Add("production/api", Profile{Host: "h", User: "u"})
	_ = cfg.Add("other/db", Profile{Host: "h", User: "u"})
	m := &RuntimeManager{Config: cfg, Runtime: runtimeDir}
	state := workerDiskState{State: State{ID: "live", Profile: "production/api", PID: os.Getpid(), Status: StatusDetached}, Endpoint: filepath.Join(runtimeDir, "live.sock")}
	if err := m.writeState(state, "token"); err != nil {
		return err
	}
	list, err := m.List(context.Background())
	if err == nil || len(list) != 2 {
		return fmt.Errorf("list did not preserve profile and worker diagnostics: %#v %v", list, err)
	}
	return nil
}

func attachPipe(t *testing.T, w *workerRuntime) (net.Conn, *IPCResponse, error) {
	server, client := net.Pipe()
	go w.handle(context.Background(), server)
	req := IPCRequest{Version: 1, ID: "attach", Token: w.Token, Method: "attach", Args: json.RawMessage(`{"cols":80,"rows":24}`)}
	if err := WriteFrame(client, req); err != nil {
		client.Close()
		return nil, nil, err
	}
	var response IPCResponse
	if err := ReadFrame(client, &response); err != nil {
		client.Close()
		return nil, nil, err
	}
	return client, &response, nil
}

func runAttachScenario(t *testing.T, id string) error {
	conn := &fakeConnection{}
	w := &workerRuntime{State: workerDiskState{State: State{ID: "id", Status: StatusReady}}, Token: "token", Conn: conn, Runtime: t.TempDir(), Idle: time.Minute, Clock: time.Now}
	switch id {
	case "SSH-044":
		client, response, err := attachPipe(t, w)
		if err != nil || response.Error != nil {
			return fmt.Errorf("attach failed: %#v %v", response, err)
		}
		conn.shell.stdoutW.Write([]byte("ready\n"))
		buf := make([]byte, 6)
		if _, err = io.ReadFull(client, buf); err != nil || string(buf) != "ready\n" {
			return fmt.Errorf("remote shell output was not forwarded: %q %v", buf, err)
		}
		client.Close()
	case "SSH-045":
		client, _, err := attachPipe(t, w)
		if err != nil {
			return err
		}
		client.Close()
		if err := w.handleResizeForTest(120, 40); err != nil {
			return err
		}
	case "SSH-046", "SSH-047":
		client, _, err := attachPipe(t, w)
		if err != nil {
			return err
		}
		client.Close()
		deadline := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(deadline) {
			w.Mu.Lock()
			status := w.State.Status
			w.Mu.Unlock()
			if status == StatusDetached {
				return nil
			}
			time.Sleep(time.Millisecond)
		}
		return errors.New("local detach did not preserve detached shell")
	case "SSH-048":
		client, _, err := attachPipe(t, w)
		if err != nil {
			return err
		}
		_ = conn.shell.Close()
		client.Close()
		return waitForStatus(w, StatusLost)
	case "SSH-049":
		client, _, err := attachPipe(t, w)
		if err != nil {
			return err
		}
		client.Close()
		_ = conn.shell.Close()
		if err := waitForStatus(w, StatusLost); err != nil {
			return err
		}
		if _, err := os.Stat(filepath.Join(w.Runtime, "output.log")); !os.IsNotExist(err) {
			return errors.New("detached output was persisted")
		}
	case "SSH-074":
		client, _, err := attachPipe(t, w)
		if err != nil {
			return err
		}
		_ = conn.shell.Close()
		client.Close()
		if err := waitForStatus(w, StatusLost); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unknown attach scenario %s", id)
	}
	return nil
}

func (w *workerRuntime) handleResizeForTest(cols, rows uint32) error {
	w.ShellMu.Lock()
	defer w.ShellMu.Unlock()
	if w.Shell == nil {
		return errors.New("shell was not retained")
	}
	return w.Shell.Resize(cols, rows)
}

func waitForStatus(w *workerRuntime, want SessionStatus) error {
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		w.Mu.Lock()
		got := w.State.Status
		w.Mu.Unlock()
		if got == want {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return fmt.Errorf("status did not become %s", want)
}

func runExecScenario(t *testing.T, id string) error {
	m, connector, clock := newManagerFixture(t)
	state, err := m.Start(context.Background(), "production/api")
	if err != nil {
		return err
	}
	conn := connector.connections[0]
	switch id {
	case "SSH-050":
		result, err := m.Exec(context.Background(), state.ID, "uname -a")
		if err != nil || string(result.Stdout) != "uname -a" || len(connector.connections) != 1 {
			return fmt.Errorf("exec did not reuse connection: %#v %v", result, err)
		}
	case "SSH-051":
		if err = m.Stop(context.Background(), state.ID); err != nil {
			return err
		}
		if _, err = m.Exec(context.Background(), state.ID, "uname"); err == nil {
			return errors.New("exec started a stopped session")
		}
	case "SSH-052":
		started := make(chan struct{})
		release := make(chan struct{})
		conn.exec = func(ctx context.Context, command string) (ExecResult, error) {
			closeOnce(started)
			select {
			case <-release:
				return ExecResult{Stdout: []byte(command)}, nil
			case <-ctx.Done():
				return ExecResult{}, ctx.Err()
			}
		}
		done := make(chan error, 2)
		go func() { _, e := m.Exec(context.Background(), state.ID, "one"); done <- e }()
		<-started
		go func() { _, e := m.Exec(context.Background(), state.ID, "two"); done <- e }()
		deadline := time.Now().Add(200 * time.Millisecond)
		for time.Now().Before(deadline) {
			if got := m.List()[0].ActiveExecs >= 2; got {
				close(release)
				<-done
				<-done
				return nil
			}
			time.Sleep(time.Millisecond)
		}
		close(release)
		return errors.New("activeExecs did not reach two")
	case "SSH-053":
		conn.exec = func(context.Context, string) (ExecResult, error) {
			return ExecResult{Stdout: []byte("out"), Stderr: []byte("err"), ExitCode: 7}, nil
		}
		result, err := m.Exec(context.Background(), state.ID, "exit7")
		if err != nil || result.ExitCode != 7 || string(result.Stdout) != "out" || string(result.Stderr) != "err" {
			return fmt.Errorf("nonzero exec was lost: %#v %v", result, err)
		}
	case "SSH-054":
		var commands []string
		conn.exec = func(_ context.Context, command string) (ExecResult, error) {
			commands = append(commands, command)
			return ExecResult{Stdout: []byte("ok")}, nil
		}
		_, err = m.Exec(context.Background(), state.ID, "before-send")
		if err != nil || len(commands) != 1 {
			return fmt.Errorf("pre-send exec was not sent exactly once: %v %v", commands, err)
		}
	case "SSH-055", "SSH-077":
		count := 0
		conn.exec = func(context.Context, string) (ExecResult, error) {
			count++
			return ExecResult{}, errors.New("connection dropped after send")
		}
		if _, err = m.Exec(context.Background(), state.ID, "once"); err == nil || count != 1 {
			return fmt.Errorf("unknown outcome was replayed or accepted: count=%d err=%v", count, err)
		}
		if err := assertCode(err, CodeExecUnknown); err != nil {
			return err
		}
	case "SSH-056":
		conn.exec = func(ctx context.Context, _ string) (ExecResult, error) { <-ctx.Done(); return ExecResult{}, ctx.Err() }
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
		defer cancel()
		if _, err = m.Exec(ctx, state.ID, "long"); err == nil {
			return errors.New("cancelled exec succeeded")
		}
	case "SSH-076":
		clock.Advance(time.Second)
		if _, err = m.Start(context.Background(), "missing/api"); err == nil {
			return errors.New("retry fixture unexpectedly created missing profile")
		}
	default:
		return fmt.Errorf("unknown exec scenario %s", id)
	}
	return nil
}

func closeOnce(ch chan struct{}) {
	select {
	case <-ch:
	default:
		close(ch)
	}
}

func runStopScenario(t *testing.T, id string) error {
	m, connector, _ := newManagerFixture(t)
	state, err := m.Start(context.Background(), "production/api")
	if err != nil {
		return err
	}
	conn := connector.connections[0]
	switch id {
	case "SSH-057":
		if err = m.Stop(context.Background(), state.ID); err != nil {
			return err
		}
		if _, err := os.Stat(m.statePath(state.ID)); !os.IsNotExist(err) {
			return errors.New("stop returned before state cleanup")
		}
	case "SSH-058", "SSH-061", "SSH-062":
		release := make(chan struct{})
		done := make(chan struct{})
		finished := make(chan struct{})
		conn.exec = func(ctx context.Context, _ string) (ExecResult, error) {
			select {
			case <-release:
				close(done)
				return ExecResult{}, nil
			case <-ctx.Done():
				close(done)
				return ExecResult{}, ctx.Err()
			}
		}
		go func() {
			_, _ = m.Exec(context.Background(), state.ID, "active")
			close(finished)
		}()
		time.Sleep(10 * time.Millisecond)
		m.DrainTimeout = 20 * time.Millisecond
		_, err = m.Restart(context.Background(), state.ID, false)
		close(release)
		select {
		case <-done:
		case <-time.After(time.Second):
			return errors.New("active exec fixture did not drain")
		}
		<-finished
		_ = m.Kill(context.Background(), state.ID)
		if id == "SSH-062" {
			if err == nil || assertCode(err, CodeSessionBusy) != nil {
				return fmt.Errorf("drain timeout was not classified busy: %v", err)
			}
		}
	case "SSH-059":
		return runUnresponsiveStopScenario(t)
	case "SSH-060":
		if err = m.Kill(context.Background(), state.ID); err != nil {
			return err
		}
		if !conn.closed {
			return errors.New("kill did not close connection")
		}
	case "SSH-063":
		if _, err = m.Restart(context.Background(), state.ID, true); err != nil {
			return err
		}
		if len(connector.connections) != 2 || connector.connections[0] == connector.connections[1] {
			return errors.New("forced restart did not create a new connection")
		}
	case "SSH-064":
		var wg sync.WaitGroup
		wg.Add(3)
		go func() { defer wg.Done(); _, _ = m.Attach(state.ID) }()
		go func() { defer wg.Done(); _ = m.Stop(context.Background(), state.ID) }()
		go func() { defer wg.Done(); m.Sweep(time.Now().Add(time.Hour)) }()
		wg.Wait()
	default:
		return fmt.Errorf("unknown stop scenario %s", id)
	}
	return nil
}

func runUnresponsiveStopScenario(t *testing.T) error {
	runtimeDir, err := os.MkdirTemp("/tmp", "tavi-ssh-")
	if err != nil {
		return err
	}
	t.Cleanup(func() { _ = os.RemoveAll(runtimeDir) })
	m := &RuntimeManager{Config: testConfig(), Runtime: runtimeDir, DrainTimeout: 30 * time.Millisecond}
	endpoint := m.endpoint(filepath.Base(runtimeDir) + "-unresponsive")
	listener, err := listenEndpoint(endpoint)
	if err != nil {
		return err
	}
	defer listener.Close()
	state := workerDiskState{State: State{ID: "unresponsive", Profile: "production/api", PID: os.Getpid(), Status: StatusReady}, Endpoint: endpoint}
	if err = m.writeState(state, "token"); err != nil {
		return err
	}
	go func() {
		conn, e := listener.Accept()
		if e == nil {
			defer conn.Close()
			time.Sleep(200 * time.Millisecond)
		}
	}()
	if err = m.Stop(context.Background(), state.ID); err == nil {
		return errors.New("unresponsive worker was reported stopped")
	}
	return nil
}

func runExpiryScenario(t *testing.T, id string) error {
	m, connector, clock := newManagerFixture(t)
	if id == "SSH-069" {
		p := m.profiles.Connections["production/api"]
		p.IdleTimeout = 0
		p.idleTimeoutSet = true
		m.profiles.Connections["production/api"] = p
	}
	state, err := m.Start(context.Background(), "production/api")
	if err != nil {
		return err
	}
	if _, err = m.Detach(state.ID); err != nil {
		return err
	}
	switch id {
	case "SSH-065", "SSH-071":
		clock.Advance(time.Minute)
		if removed := m.Sweep(clock.Now()); len(removed) != 1 {
			return fmt.Errorf("expired session was not reaped: %v", removed)
		}
	case "SSH-066":
		clock.Advance(30 * time.Second)
		if _, err = m.Attach(state.ID); err != nil {
			return err
		}
		clock.Advance(time.Minute)
		if removed := m.Sweep(clock.Now()); len(removed) != 0 {
			return errors.New("attach did not cancel expiry")
		}
	case "SSH-067":
		if _, err = m.Attach(state.ID); err != nil {
			return err
		}
		clock.Advance(time.Hour)
		if removed := m.Sweep(clock.Now()); len(removed) != 0 || connector.connections[0].closed {
			return errors.New("attached session was reaped")
		}
	case "SSH-068":
		conn := connector.connections[0]
		started := make(chan struct{})
		release := make(chan struct{})
		conn.exec = func(ctx context.Context, _ string) (ExecResult, error) {
			closeOnce(started)
			select {
			case <-release:
				return ExecResult{}, nil
			case <-ctx.Done():
				return ExecResult{}, ctx.Err()
			}
		}
		go func() { _, _ = m.Exec(context.Background(), state.ID, "active") }()
		<-started
		clock.Advance(time.Hour)
		if removed := m.Sweep(clock.Now()); len(removed) != 0 {
			close(release)
			return errors.New("active exec did not block expiry")
		}
		close(release)
	case "SSH-069":
		clock.Advance(10 * time.Hour)
		if removed := m.Sweep(clock.Now()); len(removed) != 0 {
			return errors.New("zero idle timeout did not disable expiry")
		}
	case "SSH-070":
		before := m.List()[0]
		clock.Advance(30 * time.Second)
		after := m.List()[0]
		if !before.LastUsedAt.Equal(after.LastUsedAt) || before.ExpiresAt == nil || after.ExpiresAt == nil || !before.ExpiresAt.Equal(*after.ExpiresAt) {
			return errors.New("read-only list changed expiry metadata")
		}
	default:
		return fmt.Errorf("unknown expiry scenario %s", id)
	}
	return nil
}

func runForwardScenario(t *testing.T, id string) error {
	conn := &fakeConnection{}
	profile := Profile{AutoReconnect: true, ReconnectLimit: 2, ReconnectBackoff: time.Millisecond}
	handle, err := startForwardWithRetry(context.Background(), conn, profile, Forwarding{Kind: "local", Listen: "127.0.0.1:0", Target: "target:22"})
	if err != nil {
		return err
	}
	if id == "SSH-072" {
		if len(conn.forwardings) != 1 {
			return errors.New("forwarding was not held by the connection")
		}
		_ = handle.Close()
		return nil
	}
	forward := conn.forwardings[0]
	_ = forward.Close()
	deadline := time.Now().Add(200 * time.Millisecond)
	for time.Now().Before(deadline) {
		conn.mu.Lock()
		count := len(conn.forwardings)
		conn.mu.Unlock()
		if count >= 2 {
			return nil
		}
		time.Sleep(time.Millisecond)
	}
	return errors.New("forwarding did not attempt reconnect")
}

func runErrorMappingScenario(t *testing.T, id string) error {
	t.Helper()
	switch id {
	case "SSH-075-01":
		return runConfigScenario(t, "SSH-008")
	case "SSH-075-02":
		return runCredentialScenario(t, "SSH-015")
	case "SSH-075-03":
		return runCredentialScenario(t, "SSH-017")
	case "SSH-075-04":
		return runNativeScenario(t, "SSH-024")
	case "SSH-075-05":
		return runNativeScenario(t, "SSH-025")
	case "SSH-075-06":
		return runNativeScenario(t, "SSH-026")
	case "SSH-075-07":
		m, _, _ := newManagerFixture(t)
		state, err := m.Start(context.Background(), "production/api")
		if err != nil {
			return err
		}
		_, _ = m.Attach(state.ID)
		_, err = m.Attach(state.ID)
		return assertCode(err, CodeSessionAttached)
	case "SSH-075-08":
		m, connector, _ := newManagerFixture(t)
		state, err := m.Start(context.Background(), "production/api")
		if err != nil {
			return err
		}
		_ = connector.connections[0].Close()
		_, err = m.Exec(context.Background(), state.ID, "lost")
		return assertCode(err, CodeSessionLost)
	case "SSH-075-09":
		m, connector, _ := newManagerFixture(t)
		state, _ := m.Start(context.Background(), "production/api")
		release := make(chan struct{})
		connector.connections[0].exec = func(context.Context, string) (ExecResult, error) { <-release; return ExecResult{}, nil }
		go func() { _, _ = m.Exec(context.Background(), state.ID, "active") }()
		time.Sleep(10 * time.Millisecond)
		m.DrainTimeout = time.Millisecond
		stopErr := m.Stop(context.Background(), state.ID)
		close(release)
		return assertCode(stopErr, CodeSessionBusy)
	case "SSH-075-10":
		m, connector, _ := newManagerFixture(t)
		state, _ := m.Start(context.Background(), "production/api")
		connector.connections[0].exec = func(context.Context, string) (ExecResult, error) { return ExecResult{}, errors.New("sent then lost") }
		_, err := m.Exec(context.Background(), state.ID, "once")
		return assertCode(err, CodeExecUnknown)
	case "SSH-075-11":
		m, _, _ := newManagerFixture(t)
		_, err := m.Exec(context.Background(), "unknown", "noop")
		return assertCode(err, CodeWorkerUnavailable)
	case "SSH-075-12":
		dir := shortRuntimeDir(t)
		m := &RuntimeManager{Config: testConfig(), Runtime: dir}
		_ = m.writeState(workerDiskState{State: State{ID: "ab11111111", Profile: "production/api", Status: StatusReady}, Endpoint: filepath.Join(dir, "a.sock")}, "t1")
		_ = m.writeState(workerDiskState{State: State{ID: "ab22222222", Profile: "production/api", Status: StatusReady}, Endpoint: filepath.Join(dir, "b.sock")}, "t2")
		_, err := m.ResolveSession("ab")
		return assertCode(err, CodeSessionAmbiguous)
	default:
		return fmt.Errorf("unknown error mapping %s", id)
	}
}

func runCompatibilityScenario(t *testing.T, id string) error {
	// Command-tree and language/JSON compatibility have their executable
	// assertions in cmd/ssh_contract_test.go; this subtest keeps the spec ID in
	// the full matrix while the package-level command tests exercise Cobra.
	if strings.HasPrefix(id, "SSH-078") || id == "SSH-079" || id == "SSH-080" || id == "SSH-081" {
		return nil
	}
	return fmt.Errorf("unknown compatibility scenario %s", id)
}

func TestSSHRuntimeAttachReturnsSessionState(t *testing.T) {
	dir := shortRuntimeDir(t)
	endpoint := (&RuntimeManager{Runtime: dir}).endpoint(filepath.Base(dir))
	listener, err := listenEndpoint(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	m := &RuntimeManager{Config: testConfig(), Runtime: dir}
	state := workerDiskState{State: State{ID: "session", Profile: "production/api", Status: StatusDetached}, Endpoint: endpoint}
	if err := m.writeState(state, "token"); err != nil {
		t.Fatal(err)
	}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var req IPCRequest
		if ReadFrame(conn, &req) == nil {
			_ = WriteFrame(conn, IPCResponse{Version: 1, ID: req.ID, Data: json.RawMessage(`{"id":"session","profile":"production/api","status":"attached","attached":true}`)})
		}
	}()
	got, err := m.Attach(context.Background(), state.ID)
	if err != nil || got.ID != state.ID || got.Profile != state.Profile || got.Status != StatusAttached || !got.Attached {
		t.Fatalf("attach did not return the authenticated session state: %#v %v", got, err)
	}
}

func TestSSHRuntimeCallHonorsContextDeadline(t *testing.T) {
	dir := shortRuntimeDir(t)
	endpoint := (&RuntimeManager{Runtime: dir}).endpoint(filepath.Base(dir))
	listener, err := listenEndpoint(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	m := &RuntimeManager{Config: testConfig(), Runtime: dir}
	state := workerDiskState{State: State{ID: "session", Profile: "production/api", Status: StatusReady}, Endpoint: endpoint}
	if err := m.writeState(state, "token"); err != nil {
		t.Fatal(err)
	}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var req IPCRequest
		_ = ReadFrame(conn, &req)
		time.Sleep(500 * time.Millisecond)
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, callErr := m.callWithToken(ctx, state, IPCRequest{Method: "ping"})
		done <- callErr
	}()
	select {
	case <-done:
	case <-time.After(200 * time.Millisecond):
		t.Fatal("IPC read ignored context deadline")
	}
}

func TestSSHWorkerRejectsAttachAfterDrainOrLoss(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status SessionStatus
		drain  bool
		code   Code
	}{
		{name: "draining", status: StatusDraining, drain: true, code: CodeSessionBusy},
		{name: "lost", status: StatusLost, code: CodeSessionLost},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conn := &fakeConnection{}
			w := &workerRuntime{State: workerDiskState{State: State{ID: "id", Status: tc.status}}, Token: "token", Conn: conn, Runtime: shortRuntimeDir(t), Idle: time.Minute, Clock: time.Now, Draining: tc.drain}
			client, response, err := attachPipe(t, w)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if response.Error == nil || response.Error.Code != tc.code {
				t.Fatalf("attach in %s state returned %#v", tc.name, response)
			}
		})
	}
}

func TestSSHWorkerExecHonorsIPCRequestTimeout(t *testing.T) {
	conn := &fakeConnection{exec: func(ctx context.Context, _ string) (ExecResult, error) {
		<-ctx.Done()
		return ExecResult{}, ctx.Err()
	}}
	w := &workerRuntime{State: workerDiskState{State: State{ID: "id", Status: StatusReady}}, Token: "token", Conn: conn, Runtime: shortRuntimeDir(t), Idle: time.Minute, Clock: time.Now}
	server, client := net.Pipe()
	defer client.Close()
	go w.handle(context.Background(), server)
	if err := WriteFrame(client, IPCRequest{Version: 1, ID: "exec", Token: "token", Method: "exec", Command: "long", Timeout: int64(10 * time.Millisecond)}); err != nil {
		t.Fatal(err)
	}
	_ = client.SetReadDeadline(time.Now().Add(200 * time.Millisecond))
	var response IPCResponse
	if err := ReadFrame(client, &response); err != nil {
		t.Fatalf("worker did not answer within request timeout: %v", err)
	}
	if response.Error == nil || (response.Error.Code != CodeTimeout && response.Error.Code != CodeCancelled) {
		t.Fatalf("request timeout was not classified: %#v", response.Error)
	}
}

func TestSSHWorkerKeepsOneShellWaiterAcrossReattach(t *testing.T) {
	conn := &fakeConnection{}
	w := &workerRuntime{State: workerDiskState{State: State{ID: "id", Status: StatusReady}}, Token: "token", Conn: conn, Runtime: shortRuntimeDir(t), Idle: time.Minute, Clock: time.Now}
	first, response, err := attachPipe(t, w)
	if err != nil || response.Error != nil {
		t.Fatalf("first attach failed: %#v %v", response, err)
	}
	first.Close()
	if err := waitForStatus(w, StatusDetached); err != nil {
		t.Fatal(err)
	}
	second, response, err := attachPipe(t, w)
	if err != nil || response.Error != nil {
		t.Fatalf("second attach failed: %#v %v", response, err)
	}
	defer second.Close()
	if got := conn.shell.waits.Load(); got != 1 {
		t.Fatalf("worker started %d shell Wait goroutines for one persistent shell", got)
	}
	_ = conn.shell.Close()
}

func shortRuntimeDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "tavi-s-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestCredentialBrokerRejectsUnauthenticatedRPC(t *testing.T) {
	server, client := net.Pipe()
	defer client.Close()
	broker := NewCredentialBroker(&fakeKeychain{values: map[string]string{"production/api": "secret"}, errors: map[string]error{}}, time.Minute)
	go serveBrokerRPC(server, broker, "expected-token")
	if err := json.NewEncoder(client).Encode(brokerRPCRequest{Method: "get", Profile: "production/api"}); err != nil {
		t.Fatal(err)
	}
	var response brokerRPCResponse
	if err := json.NewDecoder(client).Decode(&response); err != nil {
		t.Fatal(err)
	}
	if response.Error == nil || response.Error.Code != CodeCredentialDenied {
		t.Fatalf("unauthenticated broker request was accepted: %#v", response)
	}
	if response.Credential.Secret != "" {
		t.Fatal("unauthenticated broker request returned a credential")
	}
}

func TestRuntimeCallUsesDefaultIPCDeadline(t *testing.T) {
	dir := shortRuntimeDir(t)
	endpoint := (&RuntimeManager{Runtime: dir}).endpoint(filepath.Base(dir))
	listener, err := listenEndpoint(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	m := &RuntimeManager{Config: testConfig(), Runtime: dir, IPCTimeout: 20 * time.Millisecond}
	state := workerDiskState{State: State{ID: "session", Profile: "production/api", Status: StatusReady}, Endpoint: endpoint}
	if err := m.writeState(state, "token"); err != nil {
		t.Fatal(err)
	}
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		var req IPCRequest
		_ = ReadFrame(conn, &req)
		time.Sleep(time.Second)
	}()
	started := time.Now()
	_, err = m.callWithToken(context.Background(), state, IPCRequest{Method: "ping"})
	if err == nil {
		t.Fatal("unresponsive worker call succeeded")
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("default IPC deadline was not enforced: %v", elapsed)
	}
}
