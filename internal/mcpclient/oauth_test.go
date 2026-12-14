package mcpclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"golang.org/x/oauth2"
)

type mockOAuthMCPServer struct {
	server *httptest.Server
	base   string

	mu              sync.Mutex
	registeredID    string
	registeredSec   string
	authCodes       map[string]mockAuthCode
	activeTokens    map[string]bool
	activeRefresh   map[string]bool
	tokenCounter    int
	refreshCalls    atomic.Int32
	wellKnownCalls  atomic.Int32
	leakedMCPHeader atomic.Bool
	rejectRefresh   bool
}

type mockAuthCode struct {
	clientID      string
	redirectURI   string
	codeChallenge string
	resource      string
	scope         string
}

func newMockOAuthMCPServer(t *testing.T) *mockOAuthMCPServer {
	t.Helper()
	m := &mockOAuthMCPServer{
		authCodes:     map[string]mockAuthCode{},
		activeTokens:  map[string]bool{},
		activeRefresh: map[string]bool{},
	}

	mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "mock-oauth-docs", Version: "1.0.0"}, nil)
	mcp.AddTool(mcpSrv, &mcp.Tool{Name: "search_docs", Description: "Search Espressif docs"}, func(_ context.Context, _ *mcp.CallToolRequest, in struct {
		Query string `json:"query"`
	}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{
			Content: []mcp.Content{&mcp.TextContent{Text: "docs:" + in.Query}},
		}, nil, nil
	})
	mcpHandler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, nil)

	mux := http.NewServeMux()
	checkNoMCPHeader := func(r *http.Request) {
		if r.Header.Get("X-MCP-Only") != "" {
			m.leakedMCPHeader.Store(true)
		}
	}

	// RFC 9728 Protected Resource Metadata at /docs path
	mux.HandleFunc("/.well-known/oauth-protected-resource/docs", func(w http.ResponseWriter, r *http.Request) {
		m.wellKnownCalls.Add(1)
		checkNoMCPHeader(r)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"resource":                 m.base + "/docs",
			"authorization_servers":    []string{m.base + "/docs"},
			"scopes_supported":         []string{"read:user"},
			"bearer_methods_supported": []string{"header"},
		})
	})

	// RFC 8414 Authorization Server Metadata (path insertion rule, matching espressif-docs)
	mux.HandleFunc("/.well-known/oauth-authorization-server/docs", func(w http.ResponseWriter, r *http.Request) {
		m.wellKnownCalls.Add(1)
		checkNoMCPHeader(r)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"issuer":                                m.base + "/docs",
			"authorization_endpoint":                m.base + "/docs/authorize",
			"token_endpoint":                        m.base + "/docs/token",
			"registration_endpoint":                 m.base + "/docs/register",
			"scopes_supported":                      []string{"read:user"},
			"response_types_supported":              []string{"code"},
			"grant_types_supported":                 []string{"authorization_code", "refresh_token"},
			"token_endpoint_auth_methods_supported": []string{"client_secret_post", "client_secret_basic"},
			"code_challenge_methods_supported":      []string{"S256"},
		})
	})

	// RFC 7591 Dynamic Client Registration
	mux.HandleFunc("/docs/register", func(w http.ResponseWriter, r *http.Request) {
		checkNoMCPHeader(r)
		if r.Method != http.MethodPost {
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var body struct {
			RedirectURIs []string `json:"redirect_uris"`
			GrantTypes   []string `json:"grant_types"`
			ClientName   string   `json:"client_name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || len(body.RedirectURIs) == 0 {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		m.mu.Lock()
		m.registeredID = "dcr-client-id"
		m.registeredSec = "dcr-client-secret"
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"client_id":                  "dcr-client-id",
			"client_secret":              "dcr-client-secret",
			"redirect_uris":              body.RedirectURIs,
			"grant_types":                body.GrantTypes,
			"response_types":             []string{"code"},
			"token_endpoint_auth_method": "client_secret_basic",
		})
	})

	// Authorization Endpoint
	mux.HandleFunc("/docs/authorize", func(w http.ResponseWriter, r *http.Request) {
		checkNoMCPHeader(r)
		q := r.URL.Query()
		clientID := q.Get("client_id")
		redirectURI := q.Get("redirect_uri")
		state := q.Get("state")
		challenge := q.Get("code_challenge")
		method := q.Get("code_challenge_method")
		resource := q.Get("resource")
		scope := q.Get("scope")

		m.mu.Lock()
		validClient := clientID != "" && clientID == m.registeredID
		m.mu.Unlock()
		if !validClient || redirectURI == "" || method != "S256" || challenge == "" || resource != m.base+"/docs" {
			w.WriteHeader(http.StatusBadRequest)
			fmt.Fprintf(w, "invalid authorize params")
			return
		}
		code := "auth-code-" + randomID()[:8]
		m.mu.Lock()
		m.authCodes[code] = mockAuthCode{
			clientID:      clientID,
			redirectURI:   redirectURI,
			codeChallenge: challenge,
			resource:      resource,
			scope:         scope,
		}
		m.mu.Unlock()

		target, err := url.Parse(redirectURI)
		if err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		rq := target.Query()
		rq.Set("code", code)
		rq.Set("state", state)
		rq.Set("iss", m.base+"/docs")
		target.RawQuery = rq.Encode()
		http.Redirect(w, r, target.String(), http.StatusFound)
	})

	// Token Endpoint
	mux.HandleFunc("/docs/token", func(w http.ResponseWriter, r *http.Request) {
		checkNoMCPHeader(r)
		if err := r.ParseForm(); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		clientID, clientSecret, ok := r.BasicAuth()
		if !ok {
			clientID = r.FormValue("client_id")
			clientSecret = r.FormValue("client_secret")
		}
		m.mu.Lock()
		validAuth := clientID == m.registeredID && clientSecret == m.registeredSec
		m.mu.Unlock()
		if !validAuth {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_client"})
			return
		}

		grantType := r.FormValue("grant_type")
		switch grantType {
		case "authorization_code":
			code := r.FormValue("code")
			verifier := r.FormValue("code_verifier")
			resource := r.FormValue("resource")
			m.mu.Lock()
			entry, exists := m.authCodes[code]
			delete(m.authCodes, code)
			m.mu.Unlock()
			sum := sha256.Sum256([]byte(verifier))
			computed := base64.RawURLEncoding.EncodeToString(sum[:])
			if !exists || computed != entry.codeChallenge || resource != m.base+"/docs" {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusBadRequest)
				_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant"})
				return
			}
			m.mu.Lock()
			m.tokenCounter++
			access := fmt.Sprintf("access-%d", m.tokenCounter)
			refresh := fmt.Sprintf("refresh-%d", m.tokenCounter)
			m.activeTokens[access] = true
			m.activeRefresh[refresh] = true
			m.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  access,
				"token_type":    "Bearer",
				"refresh_token": refresh,
				"expires_in":    3600,
				"scope":         entry.scope,
			})
		case "refresh_token":
			m.refreshCalls.Add(1)
			rt := r.FormValue("refresh_token")
			resource := r.FormValue("resource")
			m.mu.Lock()
			rejected := m.rejectRefresh || !m.activeRefresh[rt] || resource != m.base+"/docs"
			if !rejected {
				// Rotating refresh token: invalidate previous one immediately.
				delete(m.activeRefresh, rt)
				m.tokenCounter++
				access := fmt.Sprintf("access-%d", m.tokenCounter)
				refresh := fmt.Sprintf("refresh-%d", m.tokenCounter)
				m.activeTokens[access] = true
				m.activeRefresh[refresh] = true
				m.mu.Unlock()
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(map[string]any{
					"access_token":  access,
					"token_type":    "Bearer",
					"refresh_token": refresh,
					"expires_in":    3600,
				})
				return
			}
			m.mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant", "error_description": "refresh token expired or reused"})
		default:
			w.WriteHeader(http.StatusBadRequest)
		}
	})

	// Protected MCP endpoint at /docs
	mux.HandleFunc("/docs", func(w http.ResponseWriter, r *http.Request) {
		authz := r.Header.Get("Authorization")
		token := strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		m.mu.Lock()
		valid := strings.HasPrefix(authz, "Bearer ") && m.activeTokens[token]
		m.mu.Unlock()
		if !valid {
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("WWW-Authenticate", fmt.Sprintf(`Bearer error="invalid_token", resource_metadata="%s/.well-known/oauth-protected-resource/docs"`, m.base))
			w.WriteHeader(http.StatusUnauthorized)
			_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_token"})
			return
		}
		mcpHandler.ServeHTTP(w, r)
	})

	m.server = httptest.NewServer(mux)
	m.base = m.server.URL
	t.Cleanup(m.server.Close)
	return m
}

func (m *mockOAuthMCPServer) endpoint() string { return m.base + "/docs" }

func (m *mockOAuthMCPServer) revokeAllTokens(rejectRefresh bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activeTokens = map[string]bool{}
	m.rejectRefresh = rejectRefresh
}

func (m *mockOAuthMCPServer) addToken(tok string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.activeTokens[tok] = true
}

// loopbackHTTPClient provides a custom DialContext so oauthex discovery allows
// talking to the local httptest server during unit tests.
func loopbackHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.DialContext = (&net.Dialer{Timeout: 10 * time.Second}).DialContext
	return &http.Client{Transport: transport, Timeout: 15 * time.Second}
}

func TestOAuthConfigValidationAndSharedKey(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	projA := filepath.Join(tmp, "projA")
	projB := filepath.Join(tmp, "projB")
	for _, d := range []string{home, projA, projB} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	t.Setenv("TEST_OAUTH_ID", "my-client")
	t.Setenv("TEST_OAUTH_SEC", "my-secret")

	cfgFile := filepath.Join(tmp, "config.mcp.json")
	write := func(body string) {
		if err := os.WriteFile(cfgFile, []byte(body), 0644); err != nil {
			t.Fatal(err)
		}
	}

	write(`{
		"mcpServers": {
			"stdio-bad": {"command": "echo", "oauth": {"clientId": "x"}},
			"conflict": {"url": "https://mcp.example.com/mcp", "headers": {"Authorization": "Bearer abc"}, "oauth": {"clientId": "x"}},
			"secret-only": {"url": "https://mcp.example.com/mcp", "oauth": {"clientSecret": "only"}},
			"bad-port": {"url": "https://mcp.example.com/mcp", "oauth": {"callbackPort": 70000}},
			"bad-cimd": {"url": "https://mcp.example.com/mcp", "oauth": {"clientIdMetadataDocument": "http://example.com/meta.json"}},
			"bad-scope": {"url": "https://mcp.example.com/mcp", "oauth": {"scopes": ["read write"]}},
			"good-static": {"url": "https://mcp.example.com/mcp", "oauth": {"clientId": "${TEST_OAUTH_ID}", "clientSecret": "${TEST_OAUTH_SEC}", "scopes": ["read:user"]}},
			"a": {"url": "HTTPS://MCP.ESPRESSIF.COM:443/docs"},
			"b": {"url": "https://mcp.espressif.com/docs"}
		}
	}`)

	cfgA, err := LoadConfig(cfgFile, projA, home)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"stdio-bad", "conflict", "secret-only", "bad-port", "bad-cimd", "bad-scope"} {
		if _, err := cfgA.Resolve(name); err == nil {
			t.Fatalf("expected CONFIG_INVALID for %s", name)
		} else {
			var typed *Error
			if !errors.As(err, &typed) || typed.Code != "CONFIG_INVALID" {
				t.Fatalf("%s: got %v, want CONFIG_INVALID", name, err)
			}
		}
	}

	resolvedStatic, err := cfgA.Resolve("good-static")
	if err != nil {
		t.Fatalf("resolve good-static: %v", err)
	}
	if resolvedStatic.Server.OAuth.ClientID != "my-client" || resolvedStatic.Server.OAuth.ClientSecret != "my-secret" {
		t.Fatalf("env expansion failed: %+v", resolvedStatic.Server.OAuth)
	}

	// Verify normalized cross-project shared store key.
	cfgB, err := LoadConfig(cfgFile, projB, home)
	if err != nil {
		t.Fatal(err)
	}
	rA, err := cfgA.Resolve("a")
	if err != nil {
		t.Fatal(err)
	}
	rB, err := cfgB.Resolve("b")
	if err != nil {
		t.Fatal(err)
	}
	keyA, epA, err := oauthStoreKey(rA)
	if err != nil {
		t.Fatal(err)
	}
	keyB, epB, err := oauthStoreKey(rB)
	if err != nil {
		t.Fatal(err)
	}
	if epA != "https://mcp.espressif.com/docs" || epA != epB || keyA != keyB {
		t.Fatalf("expected shared normalized key: (%q,%q) vs (%q,%q)", epA, keyA, epB, keyB)
	}
}

func TestOAuthEndToEndPathAwareDCRRefreshAndCrossProjectSharing(t *testing.T) {
	mock := newMockOAuthMCPServer(t)
	tmp := t.TempDir()
	oauthDir := filepath.Join(tmp, "oauth-state")
	t.Setenv("TAVI_MCP_OAUTH_DIR", oauthDir)

	resolvedA := Resolved{
		Name:       "espressif-docs",
		ConfigPath: filepath.Join(tmp, "projA", "config.mcp.json"),
		Project:    filepath.Join(tmp, "projA"),
		Server: ServerConfig{
			URL:     mock.endpoint(),
			Headers: map[string]string{"X-MCP-Only": "mcp-secret-header"},
		},
		OAuthDir: oauthDir,
	}
	resolvedB := Resolved{
		Name:       "docs-alias-in-other-project",
		ConfigPath: filepath.Join(tmp, "projB", "config.mcp.json"),
		Project:    filepath.Join(tmp, "projB"),
		Server: ServerConfig{
			URL: mock.endpoint(),
		},
		OAuthDir: oauthDir,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// 1. Before login: AuthStatus is missing and Connect fails fast with AUTH_REQUIRED.
	st := AuthStatus(resolvedA)
	if st.AuthMode != "oauth" || st.Status != "missing" {
		t.Fatalf("unexpected initial status: %+v", st)
	}
	if _, err := Connect(ctx, resolvedA); err == nil {
		t.Fatal("expected Connect to fail before login")
	} else {
		var typed *Error
		if !errors.As(err, &typed) || typed.Code != "AUTH_REQUIRED" {
			t.Fatalf("got %v, want AUTH_REQUIRED", err)
		}
	}

	// 2. Interactive Login using simulated browser redirect to loopback callback.
	var openedCount atomic.Int32
	var promptedURL string
	loginRes, err := Login(ctx, resolvedA, LoginOptions{
		HTTPClient: loopbackHTTPClient(),
		Prompt: func(u string) {
			promptedURL = u
		},
		OpenBrowser: func(authURL string) error {
			openedCount.Add(1)
			go func() {
				resp, err := http.Get(authURL)
				if err == nil {
					resp.Body.Close()
				}
			}()
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Login failed: %v", err)
	}
	if loginRes.Status != "authenticated" || !loginRes.HasRefreshToken {
		t.Fatalf("unexpected login result: %+v", loginRes)
	}
	if promptedURL == "" || openedCount.Load() != 1 {
		t.Fatalf("expected prompt and 1 browser launch, got prompt=%q count=%d", promptedURL, openedCount.Load())
	}
	if mock.leakedMCPHeader.Load() {
		t.Fatal("MCP custom header leaked to OAuth discovery/DCR/token endpoints")
	}

	// 3. Re-running Login without --force detects already_authenticated without opening browser.
	again, err := Login(ctx, resolvedA, LoginOptions{
		HTTPClient: loopbackHTTPClient(),
		OpenBrowser: func(string) error {
			openedCount.Add(1)
			return nil
		},
	})
	if err != nil {
		t.Fatalf("second Login failed: %v", err)
	}
	if again.Status != "already_authenticated" || openedCount.Load() != 1 {
		t.Fatalf("expected already_authenticated without re-opening browser: %+v count=%d", again, openedCount.Load())
	}

	// 4. Cross-project sharing: resolvedB connects and calls a tool without logging in again.
	connB, err := Connect(ctx, resolvedB)
	if err != nil {
		t.Fatalf("cross-project Connect failed: %v", err)
	}
	defer connB.Close()
	list, err := connB.List(ctx)
	if err != nil || len(list.Tools) != 1 || list.Tools[0].Name != "search_docs" {
		t.Fatalf("unexpected tool list: %+v err=%v", list, err)
	}
	raw, err := connB.Call(ctx, "search_docs", json.RawMessage(`{"query":"esp32"}`))
	if err != nil || !strings.Contains(string(raw), "docs:esp32") {
		t.Fatalf("unexpected tool call result: %s err=%v", raw, err)
	}

	// 5. Concurrent refresh with rotating refresh_token: must call /token only once.
	key, _, err := oauthStoreKey(resolvedA)
	if err != nil {
		t.Fatal(err)
	}
	rec, err := readOAuthRecord(oauthDir, key)
	if err != nil {
		t.Fatal(err)
	}
	rec.Token.Expiry = time.Now().Add(-time.Minute)
	if err := saveOAuthRecord(oauthDir, rec); err != nil {
		t.Fatal(err)
	}

	stExpired := AuthStatus(resolvedA)
	if stExpired.Status != "expired_refreshable" {
		t.Fatalf("expected expired_refreshable, got %+v", stExpired)
	}

	const workers = 8
	var wg sync.WaitGroup
	tokens := make([]string, workers)
	errs := make([]error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			ts := newPersistentTokenSource(oauthDir, key, loopbackHTTPClient(), rec)
			tok, e := ts.Token()
			if e != nil {
				errs[idx] = e
				return
			}
			tokens[idx] = tok.AccessToken
		}(i)
	}
	wg.Wait()
	for i, e := range errs {
		if e != nil {
			t.Fatalf("concurrent refresh worker %d failed: %v", i, e)
		}
		if tokens[i] == "" || tokens[i] != tokens[0] {
			t.Fatalf("concurrent refresh mismatch: %v", tokens)
		}
	}
	if got := mock.refreshCalls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 refresh_token request under lock, got %d", got)
	}

	// 6. Hot recovery when another process writes a fresh token after revocation.
	mock.revokeAllTokens(false)
	mock.addToken("fresh-external-token")
	updated, err := readOAuthRecord(oauthDir, key)
	if err != nil {
		t.Fatal(err)
	}
	updated.Token = &oauth2.Token{
		AccessToken:  "fresh-external-token",
		TokenType:    "Bearer",
		RefreshToken: updated.Token.RefreshToken,
		Expiry:       time.Now().Add(time.Hour),
	}
	if err := saveOAuthRecord(oauthDir, updated); err != nil {
		t.Fatal(err)
	}
	if _, err := connB.List(ctx); err != nil {
		t.Fatalf("expected hot recovery after external token update, got: %v", err)
	}

	// 7. Revocation + rejected refresh returns AUTH_REQUIRED on live connection.
	mock.revokeAllTokens(true)
	if _, err := connB.List(ctx); err == nil {
		t.Fatal("expected AUTH_REQUIRED after revocation")
	} else {
		var typed *Error
		if !errors.As(err, &typed) || typed.Code != "AUTH_REQUIRED" {
			t.Fatalf("got %v, want AUTH_REQUIRED", err)
		}
	}

	// 8. Logout removes credentials.
	out, err := Logout(ctx, resolvedA)
	if err != nil || out.Removed != 1 {
		t.Fatalf("unexpected logout result: %+v err=%v", out, err)
	}
	if st := AuthStatus(resolvedB); st.Status != "missing" {
		t.Fatalf("expected missing after shared logout, got %+v", st)
	}
}

func TestOAuthDoesNotInterfereWithPublicOrStaticHeaderServers(t *testing.T) {
	var seenWellKnown atomic.Int32
	mcpSrv := mcp.NewServer(&mcp.Implementation{Name: "public-mcp", Version: "1.0.0"}, nil)
	mcp.AddTool(mcpSrv, &mcp.Tool{Name: "ping_tool"}, func(_ context.Context, _ *mcp.CallToolRequest, _ struct{}) (*mcp.CallToolResult, any, error) {
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: "ok"}}}, nil, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return mcpSrv }, nil)

	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/", func(w http.ResponseWriter, _ *http.Request) {
		seenWellKnown.Add(1)
		w.WriteHeader(http.StatusNotFound)
	})
	mux.Handle("/public", handler)
	mux.HandleFunc("/static", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer static-secret" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler.ServeHTTP(w, r)
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	oauthDir := filepath.Join(t.TempDir(), "oauth")

	pub := Resolved{
		Name:     "public",
		Server:   ServerConfig{URL: srv.URL + "/public"},
		OAuthDir: oauthDir,
	}
	conn, err := Connect(ctx, pub)
	if err != nil {
		t.Fatalf("public Connect failed: %v", err)
	}
	conn.Close()
	if seenWellKnown.Load() != 0 {
		t.Fatalf("public server should not trigger OAuth discovery, got %d requests", seenWellKnown.Load())
	}

	res, err := Login(ctx, pub, LoginOptions{NoBrowser: true, HTTPClient: loopbackHTTPClient()})
	if err != nil || res.Status != "not_required" {
		t.Fatalf("expected not_required for public server, got %+v err=%v", res, err)
	}

	staticSrv := Resolved{
		Name: "static",
		Server: ServerConfig{
			URL:     srv.URL + "/static",
			Headers: map[string]string{"Authorization": "Bearer static-secret"},
		},
		OAuthDir: oauthDir,
	}
	if st := AuthStatus(staticSrv); st.AuthMode != "static_header" || st.Status != "not_applicable" {
		t.Fatalf("unexpected static header status: %+v", st)
	}
	if _, err := Login(ctx, staticSrv, LoginOptions{NoBrowser: true}); err == nil {
		t.Fatal("expected AUTH_NOT_APPLICABLE for static header server")
	} else {
		var typed *Error
		if !errors.As(err, &typed) || typed.Code != "AUTH_NOT_APPLICABLE" {
			t.Fatalf("got %v, want AUTH_NOT_APPLICABLE", err)
		}
	}
	conn2, err := Connect(ctx, staticSrv)
	if err != nil {
		t.Fatalf("static header Connect failed: %v", err)
	}
	conn2.Close()
}

func TestWorkerPropagatesAuthRequiredAndCLIMCPAuthCommands(t *testing.T) {
	mock := newMockOAuthMCPServer(t)
	p := fixtureProvider(t)
	binary := buildMCPTestCLI(t)
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	project := filepath.Join(tmp, "project")
	runtimeDir := p.Runtime
	oauthDir := filepath.Join(tmp, "oauth")
	for _, d := range []string{home, project} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}
	cleanupWorkers(t, p, project)
	cfgPath := filepath.Join(project, ".tavi", "configs", "config.mcp.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0755); err != nil {
		t.Fatal(err)
	}
	cfgJSON := fmt.Sprintf(`{"mcpServers":{"docs":{"url":%q}}}`, mock.endpoint())
	if err := os.WriteFile(cfgPath, []byte(cfgJSON), 0644); err != nil {
		t.Fatal(err)
	}

	runCLI := func(extraEnv []string, args ...string) (string, string, int) {
		cmd := exec.Command(binary, args...)
		cmd.Dir = project
		cmd.Env = append(os.Environ(),
			"HOME="+home,
			"USERPROFILE="+home,
			"TAVI_MCP_RUNTIME_DIR="+runtimeDir,
			"TAVI_MCP_OAUTH_DIR="+oauthDir,
			"TAVI_LANG=en",
		)
		cmd.Env = append(cmd.Env, extraEnv...)
		var out, errBuf bytes.Buffer
		cmd.Stdout = &out
		cmd.Stderr = &errBuf
		err := cmd.Run()
		code := 0
		if err != nil {
			var exitErr *exec.ExitError
			if errors.As(err, &exitErr) {
				code = exitErr.ExitCode()
			} else {
				t.Fatalf("run %v: %v", args, err)
			}
		}
		return out.String(), errBuf.String(), code
	}

	// 1. Default worker path propagates AUTH_REQUIRED cleanly.
	stdout, _, code := runCLI(nil, "mcp", "info", "docs", "--json")
	if code != 3 {
		t.Fatalf("expected exit 3 for unauthenticated worker info, got %d stdout=%s", code, stdout)
	}
	var disc struct {
		Errors []struct {
			Server string `json:"server"`
			Error  Error  `json:"error"`
		} `json:"errors"`
	}
	if err := json.Unmarshal([]byte(stdout), &disc); err != nil || len(disc.Errors) != 1 || disc.Errors[0].Error.Code != "AUTH_REQUIRED" {
		t.Fatalf("expected AUTH_REQUIRED in worker discovery output, got stdout=%s", stdout)
	}

	// 2. Chinese localization preserves code and translates prompt.
	_, stderrZH, codeZH := runCLI([]string{"TAVI_LANG=zh-CN"}, "mcp", "info", "docs")
	if codeZH != 3 || !strings.Contains(stderrZH, "AUTH_REQUIRED") || !strings.Contains(stderrZH, "tavi mcp auth login docs") {
		t.Fatalf("unexpected zh-CN output: code=%d stderr=%s", codeZH, stderrZH)
	}

	// 3. Seed a valid credential and confirm auth status never leaks secrets.
	cfg, err := LoadConfig(cfgPath, project, home)
	if err != nil {
		t.Fatal(err)
	}
	r, err := cfg.Resolve("docs")
	if err != nil {
		t.Fatal(err)
	}
	r.OAuthDir = oauthDir
	key, ep, err := oauthStoreKey(r)
	if err != nil {
		t.Fatal(err)
	}
	mock.addToken("super-secret-access-token")
	if err := saveOAuthRecord(oauthDir, &OAuthRecord{
		Key:           key,
		Endpoint:      ep,
		Resource:      ep,
		TokenEndpoint: mock.base + "/docs/token",
		ClientID:      "dcr-client-id",
		ClientSecret:  "super-secret-client-secret",
		Scopes:        []string{"read:user"},
		Token: &oauth2.Token{
			AccessToken:  "super-secret-access-token",
			TokenType:    "Bearer",
			RefreshToken: "super-secret-refresh-token",
			Expiry:       time.Now().Add(time.Hour),
		},
	}); err != nil {
		t.Fatal(err)
	}

	statusOut, statusErr, statusCode := runCLI(nil, "mcp", "auth", "status", "--json")
	if statusCode != 0 {
		t.Fatalf("auth status failed: code=%d stderr=%s", statusCode, statusErr)
	}
	for _, secret := range []string{"super-secret-access-token", "super-secret-client-secret", "super-secret-refresh-token"} {
		if strings.Contains(statusOut, secret) {
			t.Fatalf("auth status leaked secret %q: %s", secret, statusOut)
		}
	}
	var statuses []AuthServerStatus
	if err := json.Unmarshal([]byte(statusOut), &statuses); err != nil || len(statuses) != 1 || statuses[0].Status != "authenticated" {
		t.Fatalf("unexpected auth status JSON: %s", statusOut)
	}

	// 4. Worker now succeeds using the stored OAuth credential.
	infoOut, infoErr, infoCode := runCLI(nil, "mcp", "info", "docs", "--json")
	if infoCode != 0 || !strings.Contains(infoOut, "search_docs") {
		t.Fatalf("expected authenticated worker info to succeed: code=%d stdout=%s stderr=%s", infoCode, infoOut, infoErr)
	}

	// 5. Logout clears credentials and stops running worker; next call gets AUTH_REQUIRED again.
	logoutOut, logoutErr, logoutCode := runCLI(nil, "mcp", "auth", "logout", "docs", "--json")
	if logoutCode != 0 || !strings.Contains(logoutOut, `"removed": 1`) {
		t.Fatalf("unexpected logout output: code=%d stdout=%s stderr=%s", logoutCode, logoutOut, logoutErr)
	}
	afterOut, _, afterCode := runCLI(nil, "mcp", "info", "docs", "--json")
	if afterCode != 3 || !strings.Contains(afterOut, "AUTH_REQUIRED") {
		t.Fatalf("expected AUTH_REQUIRED after logout, got code=%d stdout=%s", afterCode, afterOut)
	}
}
