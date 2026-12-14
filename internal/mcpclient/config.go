package mcpclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"time"

	"tavi/internal/config"
)

const MaxMessage = 16 * 1024 * 1024
const ClientVersion = "mcp-client-3"

type OAuthConfig struct {
	Enabled                  *bool    `json:"enabled,omitempty"`
	ClientID                 string   `json:"clientId,omitempty"`
	ClientSecret             string   `json:"clientSecret,omitempty"`
	ClientIDMetadataDocument string   `json:"clientIdMetadataDocument,omitempty"`
	Scopes                   []string `json:"scopes,omitempty"`
	CallbackPort             int      `json:"callbackPort,omitempty"`
}

type ServerConfig struct {
	Profile       string            `json:"profile,omitempty"`
	Command       string            `json:"command,omitempty"`
	Args          []string          `json:"args,omitempty"`
	Cwd           string            `json:"cwd,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	URL           string            `json:"url,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	OAuth         *OAuthConfig      `json:"oauth,omitempty"`
	AllowedTools  []string          `json:"allowedTools,omitempty"`
	DisabledTools []string          `json:"disabledTools,omitempty"`
	IdleTimeout   string            `json:"idleTimeout,omitempty"`
}
type Config struct {
	Servers  map[string]json.RawMessage `json:"mcpServers"`
	Profiles map[string]json.RawMessage `json:"mcpServerProfiles"`
	Path     string                     `json:"-"`
	Project  string                     `json:"-"`
	Dir      string                     `json:"-"`

	projectConfigDir string
}
type Resolved struct {
	Name          string        `json:"name"`
	ConfigPath    string        `json:"configPath"`
	Project       string        `json:"project"`
	Server        ServerConfig  `json:"server"`
	Environment   []string      `json:"environment,omitempty"`
	Idle          time.Duration `json:"idle"`
	CatalogDir    string        `json:"catalogDir,omitempty"`
	OAuthDir      string        `json:"oauthDir,omitempty"`
	SkillRevision string        `json:"skillRevision,omitempty"`
}

var variable = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func ProjectRoot(dir string) string {
	if root := config.GitRoot(dir); root != "" {
		return root
	}
	return dir
}
func LoadConfig(explicit, dir, home string) (*Config, error) {
	cfg, _, err := loadConfig(explicit, dir, home)
	return cfg, err
}

type configFile struct {
	path, source string
}

func loadConfig(explicit, dir, home string) (*Config, configFile, error) {
	dir, err := filepath.Abs(dir)
	if err != nil {
		return nil, configFile{}, err
	}
	dir, _ = filepath.EvalSymlinks(dir)
	if dir == "" {
		return nil, configFile{}, failure("CONFIG_PATH", "working directory does not exist", 2)
	}
	project := ProjectRoot(dir)
	file := configFile{path: explicit, source: "--config"}
	if file.path == "" {
		file = configFile{path: os.Getenv("TAVI_MCP_CONFIG"), source: "TAVI_MCP_CONFIG"}
	}
	automatic := file.path == ""
	if automatic {
		file, err = defaultConfigPath(dir, home)
		if err != nil {
			return nil, file, failure("CONFIG_PATH", err.Error(), 2)
		}
	}
	selected := file.path
	if !filepath.IsAbs(selected) {
		selected = filepath.Join(dir, selected)
	}
	selected = filepath.Clean(selected)
	file.path = selected
	data, err := os.ReadFile(selected)
	if err != nil {
		if automatic && os.IsNotExist(err) {
			if exists, statErr := config.Exists(selected); !exists && statErr == nil {
				return &Config{Path: selected, Project: project, Dir: dir}, file, nil
			}
		}
		return nil, file, failure("CONFIG_NOT_FOUND", fmt.Sprintf("cannot read configuration: %s", selected), 2)
	}
	if len(data) > MaxMessage {
		return nil, file, failure("CONFIG_TOO_LARGE", fmt.Sprintf("configuration %q exceeds 16 MiB", selected), 2)
	}
	var cfg Config
	if err = json.Unmarshal(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}), &cfg); err != nil || (cfg.Servers == nil && cfg.Profiles == nil) {
		return nil, file, failure("CONFIG_INVALID", fmt.Sprintf("configuration %q: expected JSON object with mcpServers or mcpServerProfiles", selected), 2)
	}
	cfg.Path, err = filepath.EvalSymlinks(selected)
	if err != nil {
		return nil, file, err
	}
	cfg.Project = project
	cfg.Dir = dir
	configDir := filepath.Dir(selected)
	if filepath.Base(selected) == config.MCPFile && filepath.Base(configDir) == "configs" {
		base := filepath.Dir(filepath.Dir(configDir))
		if config.Path(base, config.MCPFile) == selected && !config.IsHome(base, home) {
			cfg.projectConfigDir = base
		}
	}
	return &cfg, file, nil
}

func defaultConfigPath(dir, home string) (configFile, error) {
	if path, _, err := config.FindProject(dir, home, config.MCPFile); path != "" || err != nil {
		return configFile{path: path, source: "project"}, err
	}
	path, err := config.UserConfig(home, config.MCPFile)
	return configFile{path: path, source: "user"}, err
}
func (c *Config) Names() []string {
	names := make([]string, 0, len(c.Servers))
	for n := range c.Servers {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}
func (c *Config) readServer(name string) (ServerConfig, error) {
	raw, ok := c.Servers[name]
	if !ok {
		return ServerConfig{}, failure("SERVER_NOT_FOUND", fmt.Sprintf("unknown server %q; available: %s", name, strings.Join(c.Names(), ", ")), 2)
	}
	var server ServerConfig
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || raw[0] != '{' || json.Unmarshal(raw, &server) != nil {
		return ServerConfig{}, failure("CONFIG_INVALID", "invalid server configuration: "+name, 2)
	}
	return server, nil
}

func (c *Config) Resolve(name string) (Resolved, error) {
	server, err := c.readServer(name)
	if err != nil {
		return Resolved{}, err
	}
	expand := func(s string) (string, error) {
		var missing string
		v := variable.ReplaceAllStringFunc(s, func(match string) string {
			key := variable.FindStringSubmatch(match)[1]
			value, ok := os.LookupEnv(key)
			if !ok {
				missing = key
			}
			return value
		})
		if missing != "" {
			return "", failure("MISSING_ENV_VAR", "missing environment variable "+missing+" for "+name, 2)
		}
		return v, nil
	}
	for key := range server.Env {
		if key == "" || strings.ContainsAny(key, "=\x00") {
			return Resolved{}, failure("CONFIG_INVALID", "invalid server environment variable name", 2)
		}
	}
	for _, v := range []*string{&server.Command, &server.Cwd, &server.URL} {
		*v, err = expand(*v)
		if err != nil {
			return Resolved{}, err
		}
	}
	for i := range server.Args {
		server.Args[i], err = expand(server.Args[i])
		if err != nil {
			return Resolved{}, err
		}
	}
	for _, values := range []map[string]string{server.Env, server.Headers} {
		for k, v := range values {
			values[k], err = expand(v)
			if err != nil {
				return Resolved{}, err
			}
		}
	}
	if server.OAuth != nil {
		oauthCfg := *server.OAuth
		for _, v := range []*string{&oauthCfg.ClientID, &oauthCfg.ClientSecret, &oauthCfg.ClientIDMetadataDocument} {
			*v, err = expand(*v)
			if err != nil {
				return Resolved{}, err
			}
		}
		if len(oauthCfg.Scopes) > 0 {
			scopes := make([]string, 0, len(oauthCfg.Scopes))
			for _, s := range oauthCfg.Scopes {
				expanded, err := expand(s)
				if err != nil {
					return Resolved{}, err
				}
				expanded = strings.TrimSpace(expanded)
				if expanded == "" || strings.ContainsAny(expanded, " \t\r\n") {
					return Resolved{}, failure("CONFIG_INVALID", "oauth scopes must be non-empty tokens without whitespace", 2)
				}
				scopes = append(scopes, expanded)
			}
			oauthCfg.Scopes = scopes
		}
		server.OAuth = &oauthCfg
	}
	var skillRevision string
	if server.Profile != "" {
		if server.Command != "" || server.URL != "" || len(server.Args) > 0 || len(server.Env) > 0 || len(server.Headers) > 0 || server.OAuth != nil {
			return Resolved{}, failure("CONFIG_INVALID", "a profile reference cannot specify command, url, args, env, headers or oauth: "+name, 2)
		}
		home, err := os.UserHomeDir()
		if err != nil {
			return Resolved{}, err
		}
		library, err := OpenSkillLibrary(c, home)
		if err != nil {
			return Resolved{}, err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		profile, sources, err := library.publication(ctx, server.Profile)
		cancel()
		if err != nil {
			return Resolved{}, err
		}
		skillRevision = digest([]any{profile, sources})
		server.Command, err = os.Executable()
		if err != nil {
			return Resolved{}, err
		}
		server.Args = []string{"mcp-server", "--config", c.Path, "run", "--transport", "stdio", "--", server.Profile}
	}
	if (server.Command == "") == (server.URL == "") {
		return Resolved{}, failure("CONFIG_INVALID", "server must specify exactly one of command, url or profile: "+name, 2)
	}
	if server.URL != "" {
		u, e := url.Parse(server.URL)
		if e != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.Fragment != "" {
			return Resolved{}, failure("CONFIG_INVALID", "expected HTTP(S) MCP endpoint without userinfo or fragment", 2)
		}
		if len(server.Args) > 0 || len(server.Env) > 0 || server.Cwd != "" {
			return Resolved{}, failure("CONFIG_INVALID", "HTTP server cannot specify args/env/cwd", 2)
		}
		if err = validateOAuthConfig(server); err != nil {
			return Resolved{}, err
		}
	} else {
		if len(server.Headers) > 0 {
			return Resolved{}, failure("CONFIG_INVALID", "stdio server cannot specify headers", 2)
		}
		if server.OAuth != nil {
			return Resolved{}, failure("CONFIG_INVALID", "stdio server cannot specify oauth", 2)
		}
	}
	if server.Cwd == "" {
		server.Cwd = c.Dir
	} else if !filepath.IsAbs(server.Cwd) {
		base := c.projectConfigDir
		if base == "" {
			base = filepath.Dir(c.Path)
		}
		server.Cwd = filepath.Join(base, server.Cwd)
	}
	server.Cwd = filepath.Clean(server.Cwd)
	if server.Command != "" && (strings.ContainsAny(server.Command, "/\\") && !filepath.IsAbs(server.Command)) {
		server.Command = filepath.Join(server.Cwd, server.Command)
	}
	if err = validatePatterns(server.AllowedTools, server.DisabledTools); err != nil {
		return Resolved{}, err
	}
	idle := 60 * time.Second
	if server.IdleTimeout != "" {
		idle, err = time.ParseDuration(server.IdleTimeout)
		if err != nil || idle < 0 {
			return Resolved{}, failure("CONFIG_INVALID", "idleTimeout must be a nonnegative duration (0 disables expiry)", 2)
		}
	}
	env := map[string]string{}
	// Keep the inherited environment (except TAVI_LANG) for launching the worker
	// or stdio server; Resolved.Key narrows what participates in identity.
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok && envKey(key) != envKey("TAVI_LANG") {
			env[envKey(key)] = value
		}
	}
	if runtime.GOOS != "windows" && server.Command != "" {
		// Keep the inherited PWD aligned with the stdio server's working directory.
		env["PWD"] = server.Cwd
	}
	for k, v := range server.Env {
		env[envKey(k)] = v
	}
	environment := make([]string, 0, len(env))
	for k, v := range env {
		environment = append(environment, k+"="+v)
	}
	sort.Strings(environment)
	return Resolved{Name: name, ConfigPath: c.Path, Project: c.Project, Server: server, Environment: environment, Idle: idle, CatalogDir: hostCatalogDir(), OAuthDir: hostOAuthDir(), SkillRevision: skillRevision}, nil
}

func hasAuthorizationHeader(headers map[string]string) bool {
	for k := range headers {
		if strings.EqualFold(strings.TrimSpace(k), "Authorization") {
			return true
		}
	}
	return false
}

func validateOAuthConfig(server ServerConfig) error {
	if server.OAuth == nil {
		return nil
	}
	cfg := server.OAuth
	if cfg.CallbackPort < 0 || cfg.CallbackPort > 65535 {
		return failure("CONFIG_INVALID", "oauth callbackPort must be between 0 and 65535", 2)
	}
	if cfg.ClientSecret != "" && cfg.ClientID == "" {
		return failure("CONFIG_INVALID", "oauth clientSecret requires clientId", 2)
	}
	if cfg.ClientIDMetadataDocument != "" {
		u, err := url.Parse(cfg.ClientIDMetadataDocument)
		if err != nil || u.Scheme != "https" || u.Host == "" || u.Path == "" || u.Path == "/" || u.User != nil || u.Fragment != "" {
			return failure("CONFIG_INVALID", "oauth clientIdMetadataDocument must be a non-root HTTPS URL", 2)
		}
	}
	enabled := cfg.Enabled == nil || *cfg.Enabled
	if enabled && hasAuthorizationHeader(server.Headers) {
		return failure("CONFIG_INVALID", "HTTP server cannot configure both Authorization header and oauth", 2)
	}
	return nil
}

func (r Resolved) HasStaticAuthorization() bool {
	return hasAuthorizationHeader(r.Server.Headers)
}

func (r Resolved) OAuthEnabled() bool {
	if r.Server.URL == "" || r.HasStaticAuthorization() {
		return false
	}
	if r.Server.OAuth != nil && r.Server.OAuth.Enabled != nil {
		return *r.Server.OAuth.Enabled
	}
	return true
}
func validatePatterns(lists ...[]string) error {
	for _, list := range lists {
		for _, pattern := range list {
			if strings.ContainsAny(pattern, "[]\\") {
				return failure("CONFIG_INVALID", "tool patterns support only literals, * and ?", 2)
			}
		}
	}
	return nil
}
func Match(pattern, name string) bool {
	var b strings.Builder
	b.WriteString("^")
	for _, r := range pattern {
		switch r {
		case '*':
			b.WriteString(".*")
		case '?':
			b.WriteByte('.')
		default:
			b.WriteString(regexp.QuoteMeta(string(r)))
		}
	}
	b.WriteString("$")
	return regexp.MustCompile(b.String()).MatchString(name)
}
func (r Resolved) Allows(name string) bool {
	for _, p := range r.Server.DisabledTools {
		if Match(p, name) {
			return false
		}
	}
	if len(r.Server.AllowedTools) == 0 {
		return true
	}
	for _, p := range r.Server.AllowedTools {
		if Match(p, name) {
			return true
		}
	}
	return false
}
func digest(v any) string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}
func (r Resolved) Slot() string {
	return digest([]string{r.Project, r.ConfigPath, r.Name, r.Server.Cwd})
}
func (r Resolved) Key(binary string) string {
	stamp := ""
	if s, e := os.Stat(binary); e == nil {
		stamp = fmt.Sprintf("%d/%d", s.Size(), s.ModTime().UnixNano())
	}
	normalized := r
	normalized.Environment = r.fingerprintEnvironment()
	return digest([]any{ClientVersion, binary, stamp, normalized})
}

func (r Resolved) fingerprintEnvironment() []string {
	if len(r.Environment) == 0 {
		return nil
	}
	env := make([]string, 0, len(r.Environment))
	if r.Server.URL != "" {
		// Remote HTTP connections only depend on transport proxy/TLS settings
		// from the inherited environment; URL and headers are already expanded.
		for _, entry := range r.Environment {
			key, _, ok := strings.Cut(entry, "=")
			if ok && isHTTPTransportEnv(key) {
				env = append(env, entry)
			}
		}
		sort.Strings(env)
		return env
	}
	// Stdio servers inherit the environment, so keep all variables except
	// volatile shell, terminal, and per-invocation agent bookkeeping metadata.
	// Any explicit override in Server.Env is already hashed in r.Server.
	for _, entry := range r.Environment {
		key, _, ok := strings.Cut(entry, "=")
		if !ok || isVolatileEnv(key) {
			continue
		}
		env = append(env, entry)
	}
	sort.Strings(env)
	return env
}

func isHTTPTransportEnv(key string) bool {
	switch strings.ToUpper(key) {
	case "HTTP_PROXY", "HTTPS_PROXY", "NO_PROXY", "ALL_PROXY",
		"SSL_CERT_FILE", "SSL_CERT_DIR", "GODEBUG":
		return true
	default:
		return false
	}
}

func isVolatileEnv(key string) bool {
	switch strings.ToUpper(key) {
	case "_", "SHLVL", "OLDPWD", "PWD",
		"TAVI_LANG", "TAVI_REQUEST_ID",
		"TERM_SESSION_ID", "ITERM_SESSION_ID", "WT_SESSION", "TMUX_PANE", "WINDOWID", "KONSOLE_DBUS_SESSION",
		"ANTIGRAVITY_SOURCE_METADATA", "ANTIGRAVITY_TRAJECTORY_ID", "ANTIGRAVITY_CONVERSATION_ID", "ANTIGRAVITY_CSRF_TOKEN",
		"KETTU_MCP_SESSION",
		"CODEX_THREAD_ID", "CODEX_TURN_ID",
		"CLAUDE_SESSION_ID", "CURSOR_TRACE_ID":
		return true
	default:
		return false
	}
}
func ParseArguments(reader io.Reader) (json.RawMessage, error) {
	data, err := io.ReadAll(io.LimitReader(reader, MaxMessage+1))
	if err != nil {
		return nil, failure("INVALID_INPUT", "cannot read JSON arguments", 2)
	}
	data = bytes.TrimSpace(bytes.TrimPrefix(data, []byte{0xef, 0xbb, 0xbf}))
	if len(data) == 0 {
		return json.RawMessage("{}"), nil
	}
	if len(data) > MaxMessage {
		return nil, failure("INPUT_TOO_LARGE", "arguments exceed 16 MiB", 2)
	}
	if data[0] != '{' || !json.Valid(data) {
		return nil, failure("INVALID_JSON_ARGUMENTS", "tool arguments must be a JSON object", 2)
	}
	return json.RawMessage(data), nil
}
