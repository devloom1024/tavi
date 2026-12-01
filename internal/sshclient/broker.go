package sshclient

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"
)

var ErrKeychainDenied = errors.New("keychain access denied")
var ErrCredentialMissing = errors.New("credential is missing")
var ErrAgentDenied = errors.New("agent signature denied")

type Keychain interface {
	Get(profile string) (string, error)
	Delete(profile string) error
}
type Agent interface {
	Sign(profile string, data []byte) ([]byte, error)
}
type Credential struct {
	Secret    string
	Reference string
	ExpiresAt time.Time
}
type CredentialStatus struct {
	Profile   string        `json:"profile"`
	Reference string        `json:"reference"`
	ExpiresAt time.Time     `json:"expiresAt"`
	Remaining time.Duration `json:"remaining"`
}

type unlockMarker struct {
	Profile   string    `json:"profile"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type CredentialBroker struct {
	mu       sync.Mutex
	clock    func() time.Time
	keychain Keychain
	cache    map[string]Credential
	TTL      time.Duration
	runtime  string
	remote   string
}

func NewCredentialBroker(keychain Keychain, ttl time.Duration) *CredentialBroker {
	return NewCredentialBrokerWithRuntime(keychain, ttl, os.Getenv("TAVI_SSH_RUNTIME_DIR"))
}

func NewCredentialBrokerWithRuntime(keychain Keychain, ttl time.Duration, runtimeDir string) *CredentialBroker {
	if ttl == 0 {
		ttl = DefaultCredential
	}
	return &CredentialBroker{keychain: keychain, cache: map[string]Credential{}, TTL: ttl, clock: time.Now, runtime: runtimeDir}
}

func NewRemoteCredentialBroker(keychain Keychain, ttl time.Duration, runtimeDir string) *CredentialBroker {
	b := NewCredentialBrokerWithRuntime(keychain, ttl, runtimeDir)
	b.remote = brokerSocket(runtimeDir)
	return b
}
func (b *CredentialBroker) now() time.Time {
	if b.clock != nil {
		return b.clock()
	}
	return time.Now()
}
func (b *CredentialBroker) SetClock(clock func() time.Time) {
	b.mu.Lock()
	b.clock = clock
	b.mu.Unlock()
}
func (b *CredentialBroker) Get(profile string) (Credential, error) {
	if b.remote != "" {
		response, err := b.remoteCall(context.Background(), brokerRPCRequest{Method: "get", Profile: profile, TTL: b.TTL})
		if err == nil {
			return response.Credential, nil
		}
		var typed *Error
		if errors.As(err, &typed) {
			return Credential{}, typed
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	if c, ok := b.cache[profile]; ok && (c.ExpiresAt.IsZero() || now.Before(c.ExpiresAt)) {
		return c, nil
	}
	delete(b.cache, profile)
	if b.keychain == nil {
		return Credential{}, sshError(CodeCredentialRequired, "credential is required", 3, ErrCredentialMissing)
	}
	secret, err := b.keychain.Get(profile)
	if err != nil {
		if errors.Is(err, ErrKeychainDenied) {
			return Credential{}, sshError(CodeCredentialDenied, "credential access was denied", 3, err)
		}
		if errors.Is(err, ErrCredentialMissing) {
			return Credential{}, sshError(CodeCredentialRequired, "credential is required", 3, err)
		}
		return Credential{}, sshError(CodeCredentialDenied, "credential access failed", 3, err)
	}
	if secret == "" {
		return Credential{}, sshError(CodeCredentialRequired, "credential is required", 3, ErrCredentialMissing)
	}
	c := Credential{Secret: secret, Reference: profile, ExpiresAt: now.Add(b.TTL)}
	b.cache[profile] = c
	return c, nil
}
func (b *CredentialBroker) Put(profile, secret string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cache[profile] = Credential{Secret: secret, Reference: profile, ExpiresAt: b.now().Add(b.TTL)}
}
func (b *CredentialBroker) Use(profile string) (Credential, error) {
	return b.use(profile, b.TTL)
}

// UseFor applies a profile's credential_ttl without changing the broker-wide
// default used by other profiles.
func (b *CredentialBroker) UseFor(profile string, ttl time.Duration) (Credential, error) {
	if ttl <= 0 {
		ttl = b.TTL
	}
	return b.use(profile, ttl)
}

// Unlock warms the in-memory cache and records only an authorization marker
// under the private runtime directory. The secret remains in the system
// keychain, allowing a later CLI process to reuse the unlocked profile without
// recovering plaintext from disk.
func (b *CredentialBroker) Unlock(profile string) (Credential, error) {
	if b.remote != "" {
		response, err := b.remoteCall(context.Background(), brokerRPCRequest{Method: "unlock", Profile: profile, TTL: b.TTL})
		if err == nil {
			return response.Credential, nil
		}
		var typed *Error
		if errors.As(err, &typed) {
			return Credential{}, typed
		}
	}
	c, err := b.Use(profile)
	if err != nil {
		return Credential{}, err
	}
	if b.runtime != "" {
		if err := os.MkdirAll(b.runtime, 0700); err != nil {
			return Credential{}, err
		}
		if err := os.Chmod(b.runtime, 0700); err != nil {
			return Credential{}, err
		}
		marker, _ := json.Marshal(unlockMarker{Profile: profile, ExpiresAt: b.now().Add(b.TTL)})
		if err := os.WriteFile(b.unlockPath(profile), marker, 0600); err != nil {
			return Credential{}, err
		}
	}
	return c, nil
}

func (b *CredentialBroker) unlockPath(profile string) string {
	sum := sha256.Sum256([]byte(profile))
	return filepath.Join(b.runtime, ".auth-"+hex.EncodeToString(sum[:8])+".unlock")
}

func (b *CredentialBroker) use(profile string, ttl time.Duration) (Credential, error) {
	c, err := b.Get(profile)
	if err != nil {
		return Credential{}, err
	}
	b.mu.Lock()
	c.ExpiresAt = b.now().Add(ttl)
	b.cache[profile] = c
	b.mu.Unlock()
	return c, nil
}
func (b *CredentialBroker) Lock() {
	if b.remote != "" {
		_, _ = b.remoteCall(context.Background(), brokerRPCRequest{Method: "lock"})
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cache = map[string]Credential{}
	if b.runtime != "" {
		matches, _ := filepath.Glob(filepath.Join(b.runtime, ".auth-*.unlock"))
		for _, path := range matches {
			_ = os.Remove(path)
		}
	}
}
func (b *CredentialBroker) Clear(profile string) error {
	if b.remote != "" {
		if _, err := b.remoteCall(context.Background(), brokerRPCRequest{Method: "clear", Profile: profile}); err == nil {
			return nil
		} else {
			var typed *Error
			if errors.As(err, &typed) {
				return typed
			}
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.cache, profile)
	if b.runtime != "" {
		_ = os.Remove(b.unlockPath(profile))
	}
	if b.keychain != nil {
		if err := b.keychain.Delete(profile); err != nil && !errors.Is(err, ErrCredentialMissing) {
			return err
		}
	}
	return nil
}
func (b *CredentialBroker) Status() []CredentialStatus {
	if b.remote != "" {
		if response, err := b.remoteCall(context.Background(), brokerRPCRequest{Method: "status"}); err == nil {
			return response.Statuses
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	now := b.now()
	out := make([]CredentialStatus, 0, len(b.cache))
	for name, c := range b.cache {
		if !c.ExpiresAt.IsZero() && !now.Before(c.ExpiresAt) {
			delete(b.cache, name)
			continue
		}
		out = append(out, CredentialStatus{Profile: name, Reference: c.Reference, ExpiresAt: c.ExpiresAt, Remaining: c.ExpiresAt.Sub(now)})
	}
	if b.runtime != "" {
		matches, _ := filepath.Glob(filepath.Join(b.runtime, ".auth-*.unlock"))
		known := make(map[string]bool, len(out))
		for _, status := range out {
			known[status.Profile] = true
		}
		for _, path := range matches {
			data, err := os.ReadFile(path)
			if err != nil {
				continue
			}
			var marker unlockMarker
			if json.Unmarshal(data, &marker) != nil || marker.Profile == "" || (!marker.ExpiresAt.IsZero() && !now.Before(marker.ExpiresAt)) {
				_ = os.Remove(path)
				continue
			}
			if !known[marker.Profile] {
				out = append(out, CredentialStatus{Profile: marker.Profile, Reference: marker.Profile, ExpiresAt: marker.ExpiresAt, Remaining: marker.ExpiresAt.Sub(now)})
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Profile < out[j].Profile })
	return out
}
