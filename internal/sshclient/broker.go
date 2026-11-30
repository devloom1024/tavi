package sshclient

import (
	"errors"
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

type CredentialBroker struct {
	mu       sync.Mutex
	clock    func() time.Time
	keychain Keychain
	cache    map[string]Credential
	TTL      time.Duration
}

func NewCredentialBroker(keychain Keychain, ttl time.Duration) *CredentialBroker {
	if ttl == 0 {
		ttl = DefaultCredential
	}
	return &CredentialBroker{keychain: keychain, cache: map[string]Credential{}, TTL: ttl, clock: time.Now}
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
	b.mu.Lock()
	defer b.mu.Unlock()
	b.cache = map[string]Credential{}
}
func (b *CredentialBroker) Clear(profile string) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.cache, profile)
	if b.keychain != nil {
		if err := b.keychain.Delete(profile); err != nil && !errors.Is(err, ErrCredentialMissing) {
			return err
		}
	}
	return nil
}
func (b *CredentialBroker) Status() []CredentialStatus {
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
	return out
}
