package updater

import (
	"context"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"tavi/internal/i18n"
)

const (
	ProxySourceDirect = "direct"
	ProxySourceFlag   = "flag"
	ProxySourceEnv    = "env"
	ProxySourceSystem = "system"
)

type systemProxyConfig struct {
	HTTP   string
	HTTPS  string
	SOCKS  string
	Bypass []string
}

func (c systemProxyConfig) empty() bool {
	return c.HTTP == "" && c.HTTPS == "" && c.SOCKS == ""
}

// Package-level hooks for deterministic unit testing.
var (
	lookupProxyEnv      = os.LookupEnv
	systemProxyDetector = detectSystemProxy
)

// ParseProxyURL validates and normalizes a proxy URL (http, https, socks5, socks5h).
func ParseProxyURL(raw string) (*url.URL, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, i18n.Errorf("invalid proxy URL %q", raw)
	}
	if strings.ContainsAny(s, "\r\n\t ") {
		return nil, i18n.Errorf("invalid proxy URL %q", raw)
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	parsed, err := url.Parse(s)
	if err != nil || parsed.Host == "" {
		return nil, i18n.Errorf("invalid proxy URL %q", raw)
	}
	switch strings.ToLower(parsed.Scheme) {
	case "http", "https", "socks5", "socks5h":
		parsed.Scheme = strings.ToLower(parsed.Scheme)
	default:
		return nil, i18n.Errorf("unsupported proxy scheme %q in %q", parsed.Scheme, raw)
	}
	if parsed.Hostname() == "" {
		return nil, i18n.Errorf("invalid proxy URL %q", raw)
	}
	return parsed, nil
}

func buildHTTPClient(ctx context.Context, opts Options, targetBaseURL string) (*http.Client, string, string, error) {
	proxyFunc, summaryURL, source, err := resolveProxy(ctx, opts, targetBaseURL)
	if err != nil {
		return nil, "", "", err
	}
	if opts.HTTPClient != nil {
		return opts.HTTPClient, summaryURL, source, nil
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = proxyFunc
	return &http.Client{
		Timeout:   2 * time.Minute,
		Transport: transport,
	}, summaryURL, source, nil
}

func resolveProxy(ctx context.Context, opts Options, targetBaseURL string) (func(*http.Request) (*url.URL, error), string, string, error) {
	flagProxy := strings.TrimSpace(opts.ProxyURL)
	if opts.NoProxy && flagProxy != "" {
		return nil, "", "", i18n.Errorf("--proxy cannot be combined with --no-proxy")
	}
	if opts.NoProxy {
		return nil, "", ProxySourceDirect, nil
	}
	if flagProxy != "" {
		parsed, err := ParseProxyURL(flagProxy)
		if err != nil {
			return nil, "", "", err
		}
		return http.ProxyURL(parsed), parsed.Redacted(), ProxySourceFlag, nil
	}

	// Check environment variables (HTTPS_PROXY, HTTP_PROXY, ALL_PROXY, NO_PROXY).
	envCfg, hasEnv := readEnvProxyConfig()
	if hasEnv {
		fn := makeProxyFunc(envCfg, false)
		summary := previewProxyForURL(fn, targetBaseURL)
		source := ""
		if summary != "" {
			source = ProxySourceEnv
		}
		return fn, summary, source, nil
	}

	// Auto-detect OS system proxy settings.
	sysCfg := systemProxyDetector(ctx)
	if !sysCfg.empty() {
		fn := makeProxyFunc(sysCfg, true)
		summary := previewProxyForURL(fn, targetBaseURL)
		source := ""
		if summary != "" {
			source = ProxySourceSystem
		}
		return fn, summary, source, nil
	}

	return nil, "", "", nil
}

func readEnvProxyConfig() (systemProxyConfig, bool) {
	get := func(keys ...string) string {
		for _, k := range keys {
			if v, ok := lookupProxyEnv(k); ok && strings.TrimSpace(v) != "" {
				return strings.TrimSpace(v)
			}
		}
		return ""
	}
	httpsProxy := get("HTTPS_PROXY", "https_proxy")
	httpProxy := get("HTTP_PROXY", "http_proxy")
	allProxy := get("ALL_PROXY", "all_proxy")
	noProxy := get("NO_PROXY", "no_proxy")

	if httpsProxy == "" && httpProxy == "" && allProxy == "" {
		return systemProxyConfig{}, false
	}

	cfg := systemProxyConfig{
		HTTP:  httpProxy,
		HTTPS: httpsProxy,
	}
	if allProxy != "" {
		if strings.HasPrefix(strings.ToLower(allProxy), "socks") {
			cfg.SOCKS = allProxy
		} else {
			if cfg.HTTP == "" {
				cfg.HTTP = allProxy
			}
			if cfg.HTTPS == "" {
				cfg.HTTPS = allProxy
			}
		}
	}
	if noProxy != "" {
		for _, item := range strings.Split(noProxy, ",") {
			if trimmed := strings.TrimSpace(item); trimmed != "" {
				cfg.Bypass = append(cfg.Bypass, trimmed)
			}
		}
	}
	return cfg, true
}

func makeProxyFunc(cfg systemProxyConfig, bypassLoopback bool) func(*http.Request) (*url.URL, error) {
	httpURL, _ := ParseProxyURL(cfg.HTTP)
	httpsURL, _ := ParseProxyURL(cfg.HTTPS)
	socksURL, _ := ParseProxyURL(cfg.SOCKS)

	return func(req *http.Request) (*url.URL, error) {
		if req == nil || req.URL == nil {
			return nil, nil
		}
		host := req.URL.Hostname()
		if bypassLoopback && isLoopbackHost(host) {
			return nil, nil
		}
		if shouldBypassProxy(req.URL.Host, cfg.Bypass) {
			return nil, nil
		}
		switch strings.ToLower(req.URL.Scheme) {
		case "https":
			if httpsURL != nil {
				return httpsURL, nil
			}
			if socksURL != nil {
				return socksURL, nil
			}
			// System proxies (e.g. Windows single ProxyServer or macOS HTTP-only proxy) often serve HTTPS via CONNECT.
			if httpURL != nil && bypassLoopback {
				return httpURL, nil
			}
			return nil, nil
		case "http":
			if httpURL != nil {
				return httpURL, nil
			}
			if socksURL != nil {
				return socksURL, nil
			}
			return nil, nil
		default:
			if socksURL != nil {
				return socksURL, nil
			}
			return nil, nil
		}
	}
}

func previewProxyForURL(fn func(*http.Request) (*url.URL, error), rawURL string) string {
	if fn == nil || rawURL == "" {
		return ""
	}
	req, err := http.NewRequest(http.MethodGet, rawURL, nil)
	if err != nil {
		return ""
	}
	u, err := fn(req)
	if err != nil || u == nil {
		return ""
	}
	return u.Redacted()
}

func isLoopbackHost(host string) bool {
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "localhost" {
		return true
	}
	if ip := net.ParseIP(h); ip != nil && ip.IsLoopback() {
		return true
	}
	return false
}

func shouldBypassProxy(hostPort string, rules []string) bool {
	if len(rules) == 0 {
		return false
	}
	host := hostPort
	port := ""
	if h, p, err := net.SplitHostPort(hostPort); err == nil {
		host, port = h, p
	} else {
		host = strings.Trim(hostPort, "[]")
	}
	lowerHost := strings.ToLower(strings.TrimSpace(host))
	ip := net.ParseIP(lowerHost)

	for _, rawRule := range rules {
		rule := strings.ToLower(strings.TrimSpace(rawRule))
		if rule == "" {
			continue
		}
		if rule == "*" {
			return true
		}
		if rule == "<local>" {
			if !strings.Contains(lowerHost, ".") || (ip != nil && ip.IsLoopback()) {
				return true
			}
			continue
		}
		if ip != nil {
			if _, cidr, err := net.ParseCIDR(rule); err == nil {
				if cidr.Contains(ip) {
					return true
				}
				continue
			}
			if ruleIP := net.ParseIP(strings.Trim(rule, "[]")); ruleIP != nil {
				if ruleIP.Equal(ip) {
					return true
				}
				continue
			}
		}

		ruleHost := rule
		rulePort := ""
		if h, p, err := net.SplitHostPort(rule); err == nil {
			ruleHost, rulePort = h, p
		}
		if rulePort != "" && rulePort != port {
			continue
		}
		ruleHost = strings.TrimPrefix(ruleHost, "*")
		if strings.HasPrefix(ruleHost, ".") {
			suffix := ruleHost
			if lowerHost == strings.TrimPrefix(suffix, ".") || strings.HasSuffix(lowerHost, suffix) {
				return true
			}
			continue
		}
		if lowerHost == ruleHost || strings.HasSuffix(lowerHost, "."+ruleHost) {
			return true
		}
	}
	return false
}

// parseScutilProxy parses the text output of macOS `scutil --proxy`.
func parseScutilProxy(output string) systemProxyConfig {
	values := map[string]string{}
	var exceptions []string
	inExceptions := false

	for _, rawLine := range strings.Split(output, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "ExceptionsList") {
			inExceptions = true
			continue
		}
		if inExceptions {
			if line == "}" {
				inExceptions = false
				continue
			}
			if idx := strings.IndexByte(line, ':'); idx >= 0 {
				val := strings.TrimSpace(line[idx+1:])
				if val != "" {
					exceptions = append(exceptions, val)
				}
			}
			continue
		}
		if idx := strings.IndexByte(line, ':'); idx >= 0 {
			key := strings.TrimSpace(line[:idx])
			val := strings.TrimSpace(line[idx+1:])
			values[key] = val
		}
	}

	var cfg systemProxyConfig
	cfg.Bypass = exceptions
	if values["HTTPSEnable"] == "1" && values["HTTPSProxy"] != "" {
		cfg.HTTPS = formatHostPortURL("http", values["HTTPSProxy"], values["HTTPSPort"])
	}
	if values["HTTPEnable"] == "1" && values["HTTPProxy"] != "" {
		cfg.HTTP = formatHostPortURL("http", values["HTTPProxy"], values["HTTPPort"])
	}
	if values["SOCKSEnable"] == "1" && values["SOCKSProxy"] != "" {
		cfg.SOCKS = formatHostPortURL("socks5", values["SOCKSProxy"], values["SOCKSPort"])
	}
	return cfg
}

// parseWindowsProxySettings parses Windows Internet Settings ProxyServer and ProxyOverride values.
func parseWindowsProxySettings(proxyServer, proxyOverride string) systemProxyConfig {
	var cfg systemProxyConfig
	server := strings.TrimSpace(proxyServer)
	if server == "" {
		return cfg
	}

	if strings.Contains(server, "=") {
		for _, entry := range strings.Split(server, ";") {
			entry = strings.TrimSpace(entry)
			if entry == "" {
				continue
			}
			parts := strings.SplitN(entry, "=", 2)
			if len(parts) != 2 {
				continue
			}
			scheme := strings.ToLower(strings.TrimSpace(parts[0]))
			addr := strings.TrimSpace(parts[1])
			if addr == "" {
				continue
			}
			switch scheme {
			case "http":
				cfg.HTTP = normalizeSchemeURL("http", addr)
			case "https":
				cfg.HTTPS = normalizeSchemeURL("http", addr)
			case "socks", "socks5":
				cfg.SOCKS = normalizeSchemeURL("socks5", addr)
			}
		}
	} else {
		u := normalizeSchemeURL("http", server)
		cfg.HTTP = u
		cfg.HTTPS = u
	}

	for _, item := range strings.Split(proxyOverride, ";") {
		if trimmed := strings.TrimSpace(item); trimmed != "" {
			cfg.Bypass = append(cfg.Bypass, trimmed)
		}
	}
	return cfg
}

func formatHostPortURL(scheme, host, port string) string {
	h := strings.TrimSpace(host)
	p := strings.TrimSpace(port)
	if h == "" {
		return ""
	}
	if strings.Contains(h, "://") {
		return h
	}
	if p != "" && p != "0" {
		return scheme + "://" + net.JoinHostPort(h, p)
	}
	return scheme + "://" + h
}

func normalizeSchemeURL(defaultScheme, raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	if strings.Contains(s, "://") {
		return s
	}
	return defaultScheme + "://" + s
}
