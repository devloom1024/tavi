package sshclient

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/BurntSushi/toml"

	"tavi/internal/config"
)

const (
	DefaultPort       = 22
	DefaultIdle       = 10 * time.Minute
	DefaultCredential = 10 * time.Minute
)

type Config struct {
	NextID      int                `toml:"next_id,omitempty"`
	Groups      map[string]Group   `toml:"-"`
	Connections map[string]Profile `toml:"-"`
	Path        string             `toml:"-"`
}

type ProfileEntry struct {
	ID      int     `json:"id"`
	Name    string  `json:"name"`
	Profile Profile `json:"profile"`
}

type Group struct {
	Connections []string `json:"connections,omitempty"`
}

type Profile struct {
	ID               int           `toml:"id,omitempty" json:"id,omitempty"`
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
	idleTimeoutSet   bool
	credentialTTLSet bool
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
	if p.IdleTimeout == 0 && !p.idleTimeoutSet {
		p.IdleTimeout = DefaultIdle
	}
	if p.CredentialTTL == 0 && !p.credentialTTLSet {
		p.CredentialTTL = DefaultCredential
	}
	if p.ReconnectLimit < 0 {
		p.ReconnectLimit = 0
	}
	return p
}
func (p Profile) validate(name string) error {
	if _, _, ok := SplitProfileName(name); !ok {
		return sshError(CodeConfigInvalid, "name must be group/name (supports nested groups like a/b/name)", 2, nil)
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
	if strings.TrimSpace(p.ProxyJump) != "" {
		return sshError(CodeConfigInvalid, "proxy_jump is not supported yet", 2, nil)
	}
	if strings.TrimSpace(p.Startup) != "" {
		return sshError(CodeConfigInvalid, "startup is not supported yet", 2, nil)
	}
	for _, f := range p.Forwardings {
		if f.Kind != "local" && f.Kind != "remote" && f.Kind != "dynamic" {
			return sshError(CodeConfigInvalid, "unsupported forwarding kind", 2, nil)
		}
		if strings.TrimSpace(f.Listen) == "" {
			return sshError(CodeConfigInvalid, "forwarding listen address is required", 2, nil)
		}
		if f.Kind != "dynamic" && strings.TrimSpace(f.Target) == "" {
			return sshError(CodeConfigInvalid, "forwarding target is required", 2, nil)
		}
	}
	return nil
}
func NormalizeName(name string) string {
	return strings.Trim(strings.Join(strings.FieldsFunc(name, func(r rune) bool { return r == '/' }), "/"), "/")
}

// ValidateGroupName validates and normalizes a single- or multi-level group path
// (e.g. "production" or "test/b-end").
func ValidateGroupName(name string) (string, error) {
	if strings.ContainsAny(name, "\\") {
		return "", sshError(CodeConfigInvalid, "invalid group name", 2, nil)
	}
	norm := NormalizeName(name)
	if norm == "" {
		return "", sshError(CodeConfigInvalid, "group name is required", 2, nil)
	}
	for _, part := range strings.Split(norm, "/") {
		if strings.TrimSpace(part) == "" {
			return "", sshError(CodeConfigInvalid, "invalid group name", 2, nil)
		}
	}
	return norm, nil
}

// SplitProfileName splits a profile path into its (possibly nested) group path
// and leaf connection name.
func SplitProfileName(name string) (group, leaf string, ok bool) {
	if strings.ContainsAny(name, "\\") {
		return "", "", false
	}
	norm := NormalizeName(name)
	parts := strings.Split(norm, "/")
	if len(parts) < 2 {
		return "", "", false
	}
	for _, part := range parts {
		if strings.TrimSpace(part) == "" {
			return "", "", false
		}
	}
	return strings.Join(parts[:len(parts)-1], "/"), parts[len(parts)-1], true
}

// MatchGroupPrefix reports whether profileName belongs to groupPrefix or any of its subgroups.
// Matching is performed on "/" segment boundaries so "test" matches "test/a/1" but not "test2/a/1".
func MatchGroupPrefix(profileName, groupPrefix string) bool {
	prefix := NormalizeName(groupPrefix)
	if prefix == "" {
		return true
	}
	group, _, ok := SplitProfileName(profileName)
	if !ok {
		return false
	}
	return group == prefix || strings.HasPrefix(group, prefix+"/")
}
func DefaultPath(home string) (string, error) {
	path := config.UserPath(home, filepath.Join("ssh", "config.toml"))
	if path == "" {
		return "", fmt.Errorf("home directory must be absolute")
	}
	return path, nil
}

func LoadConfig(path, home string) (*Config, error) {
	return loadConfig(path, home, path == "")
}

// LoadConfigForAdd allows add commands to create a new configuration at an explicit path.
func LoadConfigForAdd(path, home string) (*Config, error) {
	return loadConfig(path, home, true)
}

func loadConfig(path, home string, allowMissing bool) (*Config, error) {
	if path == "" {
		var err error
		path, err = DefaultPath(home)
		if err != nil {
			return nil, err
		}
	}
	c := &Config{NextID: 1, Groups: map[string]Group{}, Connections: map[string]Profile{}, Path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		if allowMissing && os.IsNotExist(err) {
			if exists, statErr := config.Exists(path); !exists && statErr == nil {
				return c, nil
			}
		}
		return nil, sshError(CodeConfigInvalid, fmt.Sprintf("cannot read SSH configuration: %s", path), 2, err)
	}
	if err = decodeTOML(data, c); err != nil {
		return nil, sshError(CodeConfigInvalid, "invalid SSH TOML configuration", 2, err)
	}
	return c, nil
}

func decodeTOML(data []byte, c *Config) error {
	var doc map[string]any
	if _, err := toml.Decode(string(data), &doc); err != nil {
		return err
	}
	if v, ok := doc["next_id"]; ok {
		if n, ok := number(v); ok && n > 0 {
			c.NextID = n
		} else {
			return sshError(CodeConfigInvalid, "next_id must be a positive integer", 2, nil)
		}
	}
	if groups, ok := doc["groups"]; ok {
		if err := decodeGroups(groups, c); err != nil {
			return err
		}
	}
	if connections, ok := doc["connections"]; ok {
		decodeConnections(connections, c)
	}
	for name, p := range c.Connections {
		p = p.withDefaults()
		if p.ID < 0 {
			return sshError(CodeConfigInvalid, "profile id must be positive", 2, nil)
		}
		if err := p.validate(name); err != nil {
			return err
		}
		c.Connections[NormalizeName(name)] = p
		if NormalizeName(name) != name {
			delete(c.Connections, name)
		}
	}
	if err := c.ensureIDs(); err != nil {
		return err
	}
	return nil
}
func decodeGroups(value any, c *Config) error {
	switch x := value.(type) {
	case map[string]any:
		for name, raw := range x {
			norm, err := ValidateGroupName(name)
			if err != nil {
				return err
			}
			row, _ := raw.(map[string]any)
			g := Group{}
			if a, ok := row["connections"].([]any); ok {
				for _, v := range a {
					if s, ok := v.(string); ok {
						g.Connections = append(g.Connections, NormalizeName(s))
					}
				}
			}
			c.Groups[norm] = g
		}
	case []map[string]any:
		for _, row := range x {
			if name, ok := row["name"].(string); ok {
				norm, err := ValidateGroupName(name)
				if err != nil {
					return err
				}
				g := Group{}
				if a, ok := row["connections"].([]any); ok {
					for _, v := range a {
						if s, ok := v.(string); ok {
							g.Connections = append(g.Connections, NormalizeName(s))
						}
					}
				}
				c.Groups[norm] = g
			}
		}
	}
	return nil
}
func decodeConnections(value any, c *Config) {
	switch x := value.(type) {
	case map[string]any:
		for name, raw := range x {
			row, _ := raw.(map[string]any)
			c.Connections[NormalizeName(name)] = profileFromMap(row)
		}
	case []map[string]any:
		for _, row := range x {
			group, _ := row["group"].(string)
			name, _ := row["name"].(string)
			if group != "" && name != "" {
				c.Connections[NormalizeName(group+"/"+name)] = profileFromMap(row)
			}
		}
	}
}
func profileFromMap(row map[string]any) Profile {
	p := Profile{}
	if v, ok := number(row["id"]); ok {
		p.ID = v
	}
	if v, ok := row["host"].(string); ok {
		p.Host = v
	}
	if v, ok := number(row["port"]); ok {
		p.Port = v
	}
	if v, ok := row["user"].(string); ok {
		p.User = v
	}
	if v, ok := row["auth"].(string); ok {
		p.Auth = v
	}
	if v, ok := row["identity_file"].(string); ok {
		p.IdentityFile = v
	}
	if v, ok := row["known_hosts"].(string); ok {
		p.KnownHosts = v
	}
	if v, ok := row["proxy_jump"].(string); ok {
		p.ProxyJump = v
	}
	if v, ok := duration(row["idle_timeout"]); ok {
		p.IdleTimeout = v
		p.idleTimeoutSet = true
	}
	if v, ok := duration(row["credential_ttl"]); ok {
		p.CredentialTTL = v
		p.credentialTTLSet = true
	}
	if v, ok := row["auto_reconnect"].(bool); ok {
		p.AutoReconnect = v
	}
	if v, ok := number(row["reconnect_limit"]); ok {
		p.ReconnectLimit = v
	}
	if v, ok := duration(row["reconnect_backoff"]); ok {
		p.ReconnectBackoff = v
	}
	if v, ok := row["notes"].(string); ok {
		p.Notes = v
	}
	if v, ok := row["startup"].(string); ok {
		p.Startup = v
	}
	if a, ok := row["tags"].([]any); ok {
		for _, v := range a {
			if s, ok := v.(string); ok {
				p.Tags = append(p.Tags, s)
			}
		}
	}
	if a, ok := row["forwarding"].([]map[string]any); ok {
		for _, v := range a {
			p.Forwardings = append(p.Forwardings, Forwarding{Kind: stringValue(v["kind"]), Listen: stringValue(v["listen"]), Target: stringValue(v["target"])})
		}
	}
	if a, ok := row["forwarding"].([]any); ok {
		for _, raw := range a {
			if v, ok := raw.(map[string]any); ok {
				p.Forwardings = append(p.Forwardings, Forwarding{Kind: stringValue(v["kind"]), Listen: stringValue(v["listen"]), Target: stringValue(v["target"])})
			}
		}
	}
	return p
}
func stringValue(v any) string { s, _ := v.(string); return s }
func number(v any) (int, bool) {
	switch n := v.(type) {
	case int64:
		return int(n), true
	case int:
		return n, true
	case float64:
		return int(n), true
	}
	return 0, false
}
func duration(v any) (time.Duration, bool) {
	if n, ok := number(v); ok {
		return time.Duration(n), true
	}
	if s, ok := v.(string); ok {
		d, e := time.ParseDuration(s)
		return d, e == nil
	}
	return 0, false
}

func (c *Config) Validate() error {
	if err := c.ensureIDs(); err != nil {
		return err
	}
	for name := range c.Groups {
		if _, err := ValidateGroupName(name); err != nil {
			return err
		}
	}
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
	tmp, err := os.CreateTemp(filepath.Dir(c.Path), ".ssh-config-*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if err = tmp.Chmod(0600); err == nil {
		_, err = tmp.Write(encodeTOML(c))
	}
	if e := tmp.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(name, c.Path)
}
func encodeTOML(c *Config) []byte {
	_ = c.ensureIDs()
	var b bytes.Buffer
	if c.NextID > 0 {
		fmt.Fprintf(&b, "next_id = %d\n\n", c.NextID)
	}
	for _, name := range c.GroupsList() {
		fmt.Fprintf(&b, "[[groups]]\nname = %q\n", name)
		if members := c.Groups[name].Connections; len(members) > 0 {
			fmt.Fprintf(&b, "connections = [%s]\n", quoted(members))
		}
		b.WriteString("\n")
	}
	for _, entry := range c.Entries() {
		name := entry.Name
		p := entry.Profile
		group, leaf, _ := SplitProfileName(name)
		fmt.Fprintf(&b, "[[connections]]\nid = %d\ngroup = %q\nname = %q\nhost = %q\nport = %d\nuser = %q\n", p.ID, group, leaf, p.Host, p.Port, p.User)
		if p.Auth != "" {
			fmt.Fprintf(&b, "auth = %q\n", p.Auth)
		}
		if p.IdentityFile != "" {
			fmt.Fprintf(&b, "identity_file = %q\n", p.IdentityFile)
		}
		if p.KnownHosts != "" {
			fmt.Fprintf(&b, "known_hosts = %q\n", p.KnownHosts)
		}
		if p.ProxyJump != "" {
			fmt.Fprintf(&b, "proxy_jump = %q\n", p.ProxyJump)
		}
		fmt.Fprintf(&b, "idle_timeout = %q\ncredential_ttl = %q\nauto_reconnect = %t\n", p.IdleTimeout.String(), p.CredentialTTL.String(), p.AutoReconnect)
		if p.ReconnectLimit > 0 {
			fmt.Fprintf(&b, "reconnect_limit = %d\n", p.ReconnectLimit)
		}
		if p.ReconnectBackoff > 0 {
			fmt.Fprintf(&b, "reconnect_backoff = %q\n", p.ReconnectBackoff.String())
		}
		if len(p.Tags) > 0 {
			fmt.Fprintf(&b, "tags = [%s]\n", quoted(p.Tags))
		}
		if p.Notes != "" {
			fmt.Fprintf(&b, "notes = %q\n", p.Notes)
		}
		if p.Startup != "" {
			fmt.Fprintf(&b, "startup = %q\n", p.Startup)
		}
		if len(p.Forwardings) > 0 {
			parts := make([]string, 0, len(p.Forwardings))
			for _, f := range p.Forwardings {
				parts = append(parts, fmt.Sprintf("{ kind = %q, listen = %q, target = %q }", f.Kind, f.Listen, f.Target))
			}
			fmt.Fprintf(&b, "forwarding = [%s]\n", strings.Join(parts, ", "))
		}
		b.WriteString("\n")
	}
	return b.Bytes()
}
func quoted(v []string) string {
	out := make([]string, len(v))
	for i, s := range v {
		out[i] = fmt.Sprintf("%q", s)
	}
	return strings.Join(out, ",")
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
func (c *Config) ensureIDs() error {
	if c == nil {
		return nil
	}
	seen := map[int]string{}
	maxID := 0
	for _, name := range c.Names() {
		p := c.Connections[name]
		if p.ID < 0 {
			return sshError(CodeConfigInvalid, "profile id must be positive", 2, nil)
		}
		if p.ID > 0 {
			if prev, dup := seen[p.ID]; dup {
				return sshError(CodeConfigConflict, fmt.Sprintf("duplicate SSH profile id %d (%s and %s)", p.ID, prev, name), 2, nil)
			}
			seen[p.ID] = name
			if p.ID > maxID {
				maxID = p.ID
			}
		}
	}
	next := c.NextID
	if next <= maxID {
		next = maxID + 1
	}
	if next < 1 {
		next = 1
	}
	for _, name := range c.Names() {
		p := c.Connections[name]
		if p.ID == 0 {
			p.ID = next
			next++
			c.Connections[name] = p
		}
	}
	c.NextID = next
	return nil
}

func (c *Config) Entries() []ProfileEntry {
	if c == nil {
		return nil
	}
	_ = c.ensureIDs()
	out := make([]ProfileEntry, 0, len(c.Connections))
	for _, name := range c.Names() {
		p := c.Connections[name].withDefaults()
		out = append(out, ProfileEntry{ID: p.ID, Name: name, Profile: p})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].ID != out[j].ID {
			return out[i].ID < out[j].ID
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// EntriesInGroup returns profiles belonging to groupPrefix or any nested subgroup under it.
func (c *Config) EntriesInGroup(groupPrefix string) ([]ProfileEntry, error) {
	norm, err := ValidateGroupName(groupPrefix)
	if err != nil {
		return nil, err
	}
	all := c.Entries()
	out := make([]ProfileEntry, 0, len(all))
	for _, e := range all {
		if MatchGroupPrefix(e.Name, norm) {
			out = append(out, e)
		}
	}
	return out, nil
}

func (c *Config) ResolveName(ref string) (string, error) {
	if c == nil {
		return "", sshError(CodeProfileNotFound, "SSH profile not found: "+ref, 2, nil)
	}
	_ = c.ensureIDs()
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return "", sshError(CodeProfileNotFound, "SSH profile not found: "+ref, 2, nil)
	}
	if id, err := strconv.Atoi(trimmed); err == nil && id > 0 && strconv.Itoa(id) == trimmed {
		for _, name := range c.Names() {
			if c.Connections[name].ID == id {
				return name, nil
			}
		}
		return "", sshError(CodeProfileNotFound, "SSH profile not found: "+trimmed, 2, nil)
	}
	name := NormalizeName(trimmed)
	if _, ok := c.Connections[name]; !ok {
		return "", sshError(CodeProfileNotFound, "SSH profile not found: "+name, 2, nil)
	}
	return name, nil
}

func (c *Config) ResolveProfile(ref string) (string, Profile, error) {
	name, err := c.ResolveName(ref)
	if err != nil {
		return "", Profile{}, err
	}
	return name, c.Connections[name].withDefaults(), nil
}

func (c *Config) Profile(name string) (Profile, error) {
	_, p, err := c.ResolveProfile(name)
	return p, err
}

func (c *Config) AddGroup(name string) (string, error) {
	norm, err := ValidateGroupName(name)
	if err != nil {
		return "", err
	}
	if c.Groups == nil {
		c.Groups = map[string]Group{}
	}
	if _, ok := c.Groups[norm]; !ok {
		c.Groups[norm] = Group{}
	}
	return norm, nil
}

func (c *Config) Add(name string, p Profile) error {
	name = NormalizeName(name)
	p = p.withDefaults()
	if err := p.validate(name); err != nil {
		return err
	}
	if c.Connections == nil {
		c.Connections = map[string]Profile{}
	}
	if c.Groups == nil {
		c.Groups = map[string]Group{}
	}
	if err := c.ensureIDs(); err != nil {
		return err
	}
	if _, ok := c.Connections[name]; ok {
		return sshError(CodeConfigConflict, "SSH profile already exists: "+name, 2, nil)
	}
	if p.ID <= 0 {
		p.ID = c.NextID
		c.NextID++
	} else {
		for existingName, existing := range c.Connections {
			if existing.ID == p.ID {
				return sshError(CodeConfigConflict, fmt.Sprintf("SSH profile id %d already used by %s", p.ID, existingName), 2, nil)
			}
		}
		if p.ID >= c.NextID {
			c.NextID = p.ID + 1
		}
	}
	c.Connections[name] = p
	group, _, _ := SplitProfileName(name)
	if _, ok := c.Groups[group]; !ok {
		c.Groups[group] = Group{}
	}
	c.Groups[group] = Group{Connections: append(c.Groups[group].Connections, name)}
	return nil
}

func (c *Config) Remove(ref string) error {
	name, err := c.ResolveName(ref)
	if err != nil {
		return err
	}
	delete(c.Connections, name)
	group, _, _ := SplitProfileName(name)
	if g, ok := c.Groups[group]; ok {
		next := g.Connections[:0]
		for _, member := range g.Connections {
			if NormalizeName(member) != name {
				next = append(next, member)
			}
		}
		g.Connections = next
		c.Groups[group] = g
	}
	return nil
}
