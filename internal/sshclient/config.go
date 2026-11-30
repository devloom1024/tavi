package sshclient

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	DefaultPort       = 22
	DefaultIdle       = 10 * time.Minute
	DefaultCredential = 10 * time.Minute
)

type Config struct {
	Groups      map[string]Group   `toml:"groups"`
	Connections map[string]Profile `toml:"connections"`
	Path        string             `toml:"-"`
}

type Group struct {
	Connections []string `toml:"connections,omitempty"`
}

type Profile struct {
	Host             string        `toml:"host" json:"host"`
	Port             int           `toml:"port" json:"port"`
	User             string        `toml:"user" json:"user"`
	Auth             string        `toml:"auth" json:"auth"`
	IdentityFile     string        `toml:"identity_file,omitempty" json:"identityFile,omitempty"`
	KnownHosts       string        `toml:"known_hosts,omitempty" json:"knownHosts,omitempty"`
	ProxyJump        string        `toml:"proxy_jump,omitempty" json:"proxyJump,omitempty"`
	IdleTimeout      time.Duration `toml:"idle_timeout,omitempty" json:"idleTimeout"`
	CredentialTTL    time.Duration `toml:"credential_ttl,omitempty" json:"credentialTTL"`
	AutoReconnect    bool          `toml:"auto_reconnect,omitempty" json:"autoReconnect"`
	ReconnectLimit   int           `toml:"reconnect_limit,omitempty" json:"reconnectLimit,omitempty"`
	ReconnectBackoff time.Duration `toml:"reconnect_backoff,omitempty" json:"reconnectBackoff,omitempty"`
	Forwardings      []Forwarding  `toml:"forwarding,omitempty" json:"forwarding,omitempty"`
	Tags             []string      `toml:"tags,omitempty" json:"tags,omitempty"`
	Notes            string        `toml:"notes,omitempty" json:"notes,omitempty"`
	Startup          string        `toml:"startup,omitempty" json:"startup,omitempty"`
}

type Forwarding struct {
	Kind   string `toml:"kind" json:"kind"`
	Listen string `toml:"listen" json:"listen"`
	Target string `toml:"target" json:"target"`
}

func (p Profile) withDefaults() Profile {
	if p.Port == 0 {
		p.Port = DefaultPort
	}
	if p.IdleTimeout == 0 {
		p.IdleTimeout = DefaultIdle
	}
	if p.CredentialTTL == 0 {
		p.CredentialTTL = DefaultCredential
	}
	if p.ReconnectLimit < 0 {
		p.ReconnectLimit = 0
	}
	return p
}

func (p Profile) validate(name string) error {
	if strings.TrimSpace(name) == "" || strings.ContainsAny(name, "\\") || strings.HasSuffix(name, "/") || strings.Contains(name, "//") {
		return sshError(CodeConfigInvalid, "name must be a non-empty group/name path", 2, nil)
	}
	parts := strings.Split(name, "/")
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" || parts[0] == "." || parts[1] == "." || parts[0] == ".." || parts[1] == ".." {
		return sshError(CodeConfigInvalid, "name must be group/name", 2, nil)
	}
	if strings.TrimSpace(p.Host) == "" {
		return sshError(CodeConfigInvalid, "host is required", 2, nil)
	}
	if p.Port < 1 || p.Port > 65535 {
		return sshError(CodeConfigInvalid, "port must be between 1 and 65535", 2, nil)
	}
	if strings.TrimSpace(p.User) == "" {
		return sshError(CodeConfigInvalid, "user is required", 2, nil)
	}
	if p.IdleTimeout < 0 {
		return sshError(CodeConfigInvalid, "idle_timeout must be non-negative", 2, nil)
	}
	if p.CredentialTTL < 0 {
		return sshError(CodeConfigInvalid, "credential_ttl must be non-negative", 2, nil)
	}
	if p.Auth != "" && p.Auth != "password" && p.Auth != "key" && p.Auth != "agent" {
		return sshError(CodeConfigInvalid, "unsupported auth method", 2, nil)
	}
	return nil
}

func NormalizeName(name string) string {
	return strings.Trim(strings.Join(strings.FieldsFunc(name, func(r rune) bool { return r == '/' }), "/"), "/")
}

func DefaultPath(home string) (string, error) {
	base := os.Getenv("XDG_CONFIG_HOME")
	if !filepath.IsAbs(base) {
		if !filepath.IsAbs(home) {
			return "", fmt.Errorf("home directory must be absolute")
		}
		base = filepath.Join(home, ".config")
	}
	return filepath.Join(base, "tavi", "ssh", "config.toml"), nil
}

func LoadConfig(path, home string) (*Config, error) {
	if path == "" {
		var err error
		path, err = DefaultPath(home)
		if err != nil {
			return nil, err
		}
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, sshError(CodeConfigInvalid, fmt.Sprintf("cannot read SSH configuration: %s", path), 2, err)
	}
	cfg := &Config{Groups: map[string]Group{}, Connections: map[string]Profile{}, Path: path}
	if err = decodeTOML(data, cfg); err != nil {
		return nil, sshError(CodeConfigInvalid, "invalid SSH TOML configuration", 2, err)
	}
	if cfg.Groups == nil {
		cfg.Groups = map[string]Group{}
	}
	if cfg.Connections == nil {
		cfg.Connections = map[string]Profile{}
	}
	for name, profile := range cfg.Connections {
		profile = profile.withDefaults()
		if err := profile.validate(name); err != nil {
			return nil, err
		}
		cfg.Connections[NormalizeName(name)] = profile
		if NormalizeName(name) != name {
			delete(cfg.Connections, name)
		}
	}
	return cfg, nil
}

func (c *Config) Validate() error {
	for name, p := range c.Connections {
		if err := p.withDefaults().validate(NormalizeName(name)); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) Save() error {
	if c == nil || c.Path == "" {
		return sshError(CodeConfigInvalid, "SSH configuration path is required", 2, nil)
	}
	if err := c.Validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.Path), 0700); err != nil {
		return err
	}
	data := encodeTOML(c)
	tmp, err := os.CreateTemp(filepath.Dir(c.Path), ".ssh-config-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	if err = tmp.Chmod(0600); err == nil {
		_, err = tmp.Write(data)
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(tmpName, c.Path); err != nil {
		return err
	}
	return nil
}

// decodeTOML intentionally supports the small, stable SSH configuration
// vocabulary without making SSH parsing depend on the Maven configuration
// library. It accepts [groups.name], [connections."group/name"], strings,
// integers, booleans and duration strings.
func decodeTOML(data []byte, c *Config) error {
	section := ""
	scanner := bufio.NewScanner(strings.NewReader(string(data)))
	for scanner.Scan() {
		line := strings.TrimSpace(strings.SplitN(scanner.Text(), "#", 2)[0])
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") && strings.HasSuffix(line, "]") {
			section = strings.TrimSpace(line[1 : len(line)-1])
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !ok {
			return fmt.Errorf("invalid TOML line")
		}
		key = strings.Trim(strings.TrimSpace(key), "\"")
		value = strings.TrimSpace(value)
		if strings.HasPrefix(section, "connections.") {
			name := strings.Trim(strings.TrimPrefix(section, "connections."), "\"")
			p := c.Connections[name]
			if err := setProfileField(&p, key, value); err != nil {
				return err
			}
			c.Connections[name] = p
		} else if strings.HasPrefix(section, "groups.") {
			name := strings.Trim(strings.TrimPrefix(section, "groups."), "\"")
			g := c.Groups[name]
			if key == "connections" {
				v, err := parseStringArray(value)
				if err != nil {
					return err
				}
				g.Connections = v
			}
			c.Groups[name] = g
		}
	}
	return scanner.Err()
}
func parseValue(v string) string { return strings.Trim(strings.TrimSpace(v), "\"") }
func parseDurationValue(v string) (time.Duration, error) {
	raw := parseValue(v)
	if raw == "" {
		return 0, nil
	}
	if d, err := time.ParseDuration(raw); err == nil {
		return d, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	return time.Duration(n), err
}
func parseStringArray(v string) ([]string, error) {
	v = strings.TrimSpace(v)
	if len(v) < 2 || v[0] != '[' || v[len(v)-1] != ']' {
		return nil, fmt.Errorf("invalid string array")
	}
	var out []string
	for _, x := range strings.Split(v[1:len(v)-1], ",") {
		x = strings.TrimSpace(x)
		if x != "" {
			out = append(out, parseValue(x))
		}
	}
	return out, nil
}
func setProfileField(p *Profile, key, v string) error {
	switch key {
	case "host":
		p.Host = parseValue(v)
	case "port":
		n, e := strconv.Atoi(parseValue(v))
		if e != nil {
			return e
		}
		p.Port = n
	case "user":
		p.User = parseValue(v)
	case "auth":
		p.Auth = parseValue(v)
	case "identity_file":
		p.IdentityFile = parseValue(v)
	case "known_hosts":
		p.KnownHosts = parseValue(v)
	case "proxy_jump":
		p.ProxyJump = parseValue(v)
	case "idle_timeout":
		d, e := parseDurationValue(v)
		if e != nil {
			return e
		}
		p.IdleTimeout = d
	case "credential_ttl":
		d, e := parseDurationValue(v)
		if e != nil {
			return e
		}
		p.CredentialTTL = d
	case "auto_reconnect":
		b, e := strconv.ParseBool(parseValue(v))
		if e != nil {
			return e
		}
		p.AutoReconnect = b
	case "reconnect_limit":
		n, e := strconv.Atoi(parseValue(v))
		if e != nil {
			return e
		}
		p.ReconnectLimit = n
	case "reconnect_backoff":
		d, e := parseDurationValue(v)
		if e != nil {
			return e
		}
		p.ReconnectBackoff = d
	case "tags":
		a, e := parseStringArray(v)
		if e != nil {
			return e
		}
		p.Tags = a
	case "notes":
		p.Notes = parseValue(v)
	case "startup":
		p.Startup = parseValue(v)
	}
	return nil
}
func quote(v string) string { return strconv.Quote(v) }
func encodeTOML(c *Config) []byte {
	var b strings.Builder
	names := c.GroupsList()
	for _, n := range names {
		b.WriteString("[groups." + quote(n) + "]\n\n")
	}
	for _, name := range c.Names() {
		p := c.Connections[name]
		b.WriteString("[connections." + quote(name) + "]\n")
		b.WriteString("host = " + quote(p.Host) + "\nport = " + strconv.Itoa(p.Port) + "\nuser = " + quote(p.User) + "\n")
		if p.Auth != "" {
			b.WriteString("auth = " + quote(p.Auth) + "\n")
		}
		if p.IdleTimeout != DefaultIdle {
			b.WriteString("idle_timeout = " + quote(p.IdleTimeout.String()) + "\n")
		}
		if p.CredentialTTL != DefaultCredential {
			b.WriteString("credential_ttl = " + quote(p.CredentialTTL.String()) + "\n")
		}
		if p.AutoReconnect {
			b.WriteString("auto_reconnect = true\n")
		}
		b.WriteString("\n")
	}
	return []byte(b.String())
}

func (c *Config) Names() []string {
	out := make([]string, 0, len(c.Connections))
	for n := range c.Connections {
		out = append(out, NormalizeName(n))
	}
	sort.Strings(out)
	return out
}
func (c *Config) GroupsList() []string {
	out := make([]string, 0, len(c.Groups))
	for n := range c.Groups {
		out = append(out, n)
	}
	sort.Strings(out)
	return out
}
func (c *Config) Profile(name string) (Profile, error) {
	name = NormalizeName(name)
	p, ok := c.Connections[name]
	if !ok {
		return Profile{}, sshError(CodeProfileNotFound, "SSH profile not found: "+name, 2, nil)
	}
	return p.withDefaults(), nil
}
func (c *Config) Add(name string, p Profile) error {
	name = NormalizeName(name)
	p = p.withDefaults()
	if err := p.validate(name); err != nil {
		return err
	}
	if _, ok := c.Connections[name]; ok {
		return sshError(CodeConfigConflict, "SSH profile already exists: "+name, 2, nil)
	}
	c.Connections[name] = p
	group := strings.Split(name, "/")[0]
	if _, ok := c.Groups[group]; !ok {
		c.Groups[group] = Group{}
	}
	return nil
}
func (c *Config) Remove(name string) error {
	name = NormalizeName(name)
	if _, ok := c.Connections[name]; !ok {
		return sshError(CodeProfileNotFound, "SSH profile not found: "+name, 2, nil)
	}
	delete(c.Connections, name)
	return nil
}
