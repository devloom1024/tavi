package updater

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseProxyURL(t *testing.T) {
	u, err := ParseProxyURL("127.0.0.1:7890")
	if err != nil || u.String() != "http://127.0.0.1:7890" {
		t.Fatalf("default scheme failed: %v, %v", u, err)
	}
	u, err = ParseProxyURL("socks5://user:secret@127.0.0.1:7891")
	if err != nil || u.Scheme != "socks5" || !strings.Contains(u.Redacted(), "xxxxx") {
		t.Fatalf("socks5 parse failed: %v, %v", u, err)
	}
	if _, err := ParseProxyURL("ftp://127.0.0.1:21"); err == nil {
		t.Fatal("expected error for unsupported scheme")
	}
	if _, err := ParseProxyURL("   "); err == nil {
		t.Fatal("expected error for empty proxy")
	}
}

func TestParseScutilProxy(t *testing.T) {
	sample := `<dictionary> {
  ExceptionsList : <array> {
    0 : *.local
    1 : 169.254/16
    2 : localhost
    3 : 127.0.0.1
  }
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  SOCKSEnable : 1
  SOCKSPort : 7891
  SOCKSProxy : 127.0.0.1
}
`
	cfg := parseScutilProxy(sample)
	if cfg.HTTP != "http://127.0.0.1:7890" || cfg.HTTPS != "http://127.0.0.1:7890" || cfg.SOCKS != "socks5://127.0.0.1:7891" {
		t.Fatalf("unexpected scutil parsed config: %+v", cfg)
	}
	if len(cfg.Bypass) != 4 || cfg.Bypass[0] != "*.local" {
		t.Fatalf("unexpected scutil bypass list: %+v", cfg.Bypass)
	}
}

func TestParseWindowsProxySettings(t *testing.T) {
	single := parseWindowsProxySettings("127.0.0.1:7890", "localhost;127.*;<local>")
	if single.HTTP != "http://127.0.0.1:7890" || single.HTTPS != "http://127.0.0.1:7890" || len(single.Bypass) != 3 {
		t.Fatalf("unexpected single windows proxy: %+v", single)
	}
	multi := parseWindowsProxySettings("http=10.0.0.1:8080;https=10.0.0.2:8443;socks=10.0.0.3:1080", "*.corp.internal;<local>")
	if multi.HTTP != "http://10.0.0.1:8080" || multi.HTTPS != "http://10.0.0.2:8443" || multi.SOCKS != "socks5://10.0.0.3:1080" {
		t.Fatalf("unexpected multi windows proxy: %+v", multi)
	}
}

func TestResolveProxyPrecedenceAndBypass(t *testing.T) {
	origEnv := lookupProxyEnv
	origSys := systemProxyDetector
	t.Cleanup(func() {
		lookupProxyEnv = origEnv
		systemProxyDetector = origSys
	})

	envMap := map[string]string{}
	lookupProxyEnv = func(key string) (string, bool) {
		v, ok := envMap[key]
		return v, ok
	}
	systemProxyDetector = func(context.Context) systemProxyConfig {
		return systemProxyConfig{
			HTTPS:  "http://127.0.0.1:7890",
			Bypass: []string{"*.local", "<local>", "example.org"},
		}
	}

	// 1. Conflicting flags fail.
	if _, _, _, err := resolveProxy(context.Background(), Options{ProxyURL: "http://127.0.0.1:8080", NoProxy: true}, DefaultBaseURL); err == nil {
		t.Fatal("expected error when both --proxy and --no-proxy are set")
	}

	// 2. --no-proxy disables system proxy.
	fn, summary, source, err := resolveProxy(context.Background(), Options{NoProxy: true}, DefaultBaseURL)
	if err != nil || fn != nil || summary != "" || source != ProxySourceDirect {
		t.Fatalf("expected direct proxy, got fn=%v summary=%q source=%q err=%v", fn != nil, summary, source, err)
	}

	// 3. --proxy overrides env and system proxy, redacting credentials.
	fn, summary, source, err = resolveProxy(context.Background(), Options{ProxyURL: "http://alice:secret@127.0.0.1:9000"}, DefaultBaseURL)
	if err != nil || source != ProxySourceFlag || summary != "http://alice:xxxxx@127.0.0.1:9000" {
		t.Fatalf("unexpected flag proxy: summary=%q source=%q err=%v", summary, source, err)
	}
	req, _ := http.NewRequest(http.MethodGet, "https://github.com/devloom1024/tavi", nil)
	gotURL, _ := fn(req)
	if gotURL == nil || gotURL.Host != "127.0.0.1:9000" {
		t.Fatalf("expected flag proxy URL, got %v", gotURL)
	}

	// 4. Environment ALL_PROXY + NO_PROXY overrides system proxy.
	envMap["ALL_PROXY"] = "socks5://127.0.0.1:1080"
	envMap["NO_PROXY"] = "github.internal,10.0.0.0/8"
	fn, summary, source, err = resolveProxy(context.Background(), Options{}, DefaultBaseURL)
	if err != nil || source != ProxySourceEnv || summary != "socks5://127.0.0.1:1080" {
		t.Fatalf("unexpected env proxy: summary=%q source=%q err=%v", summary, source, err)
	}
	bypassReq, _ := http.NewRequest(http.MethodGet, "https://api.github.internal/test", nil)
	if u, _ := fn(bypassReq); u != nil {
		t.Fatalf("expected NO_PROXY bypass, got %v", u)
	}
	cidrReq, _ := http.NewRequest(http.MethodGet, "https://10.1.2.3/test", nil)
	if u, _ := fn(cidrReq); u != nil {
		t.Fatalf("expected CIDR NO_PROXY bypass, got %v", u)
	}

	// 5. Fallback to system proxy when no env vars are set; loopback and bypass rules are respected.
	envMap = map[string]string{}
	fn, summary, source, err = resolveProxy(context.Background(), Options{}, DefaultBaseURL)
	if err != nil || source != ProxySourceSystem || summary != "http://127.0.0.1:7890" {
		t.Fatalf("unexpected system proxy: summary=%q source=%q err=%v", summary, source, err)
	}
	loopReq, _ := http.NewRequest(http.MethodGet, "http://127.0.0.1:12345/test", nil)
	if u, _ := fn(loopReq); u != nil {
		t.Fatalf("expected loopback bypass for system proxy, got %v", u)
	}
	exReq, _ := http.NewRequest(http.MethodGet, "https://sub.example.org/test", nil)
	if u, _ := fn(exReq); u != nil {
		t.Fatalf("expected exception bypass for system proxy, got %v", u)
	}
}

func TestRunCheckUsesExplicitProxy(t *testing.T) {
	proxyHit := false
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		proxyHit = true
		w.Header().Set("Location", "http://example.test/devloom1024/tavi/releases/tag/v0.9.0")
		w.WriteHeader(http.StatusFound)
	}))
	defer proxySrv.Close()

	res, err := Run(context.Background(), Options{
		CurrentVersion: "0.5.0",
		CheckOnly:      true,
		BaseURL:        "http://example.test",
		ProxyURL:       proxySrv.URL,
	})
	if err != nil {
		t.Fatalf("Run with explicit proxy failed: %v", err)
	}
	if !proxyHit {
		t.Fatal("expected request to be routed through explicit proxy")
	}
	if res.TargetVersion != "v0.9.0" || res.ProxySource != ProxySourceFlag || res.ProxyURL != proxySrv.URL {
		t.Fatalf("unexpected result: %+v", res)
	}
}
