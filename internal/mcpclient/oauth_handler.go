package mcpclient

import (
	"context"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
)

// AuthServerStatus describes the OAuth credential state of one MCP server.
// It intentionally excludes tokens, client secrets, and raw credentials.
type AuthServerStatus struct {
	Server          string     `json:"server"`
	Endpoint        string     `json:"endpoint,omitempty"`
	AuthMode        string     `json:"authMode"`
	Status          string     `json:"status"`
	HasRefreshToken bool       `json:"hasRefreshToken,omitempty"`
	ExpiresAt       *time.Time `json:"expiresAt,omitempty"`
	Scopes          []string   `json:"scopes,omitempty"`
	UpdatedAt       *time.Time `json:"updatedAt,omitempty"`
}

// LoginOptions configures an interactive OAuth authorization flow.
type LoginOptions struct {
	NoBrowser    bool
	CallbackPort int
	Force        bool
	Prompt       func(authURL string)
	OpenBrowser  func(targetURL string) error
	HTTPClient   *http.Client
}

// LoginResult summarizes the outcome of a login attempt.
type LoginResult struct {
	Server          string     `json:"server"`
	Endpoint        string     `json:"endpoint"`
	Status          string     `json:"status"`
	HasRefreshToken bool       `json:"hasRefreshToken,omitempty"`
	ExpiresAt       *time.Time `json:"expiresAt,omitempty"`
	Scopes          []string   `json:"scopes,omitempty"`
}

// LogoutResult summarizes the outcome of removing stored OAuth credentials.
type LogoutResult struct {
	Server   string `json:"server,omitempty"`
	Endpoint string `json:"endpoint,omitempty"`
	Removed  int    `json:"removed"`
}

// newOAuthHTTPClient creates a dedicated HTTP client for OAuth discovery, DCR,
// token exchange, and token refresh. It never attaches MCP custom headers.
func newOAuthHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	return &http.Client{
		Transport: transport,
		Timeout:   30 * time.Second,
	}
}

func authRequiredError(serverName string, insufficientScope bool) *Error {
	if insufficientScope {
		return failure("AUTH_REQUIRED", fmt.Sprintf("MCP server %q requires additional OAuth scopes; run: tavi mcp auth login %s --force", serverName, serverName), 3)
	}
	return failure("AUTH_REQUIRED", fmt.Sprintf("MCP server %q requires OAuth authentication; run: tavi mcp auth login %s", serverName, serverName), 3)
}

// storedOAuthHandler implements auth.OAuthHandler for non-interactive CLI and
// background worker connections. It never launches a browser.
type storedOAuthHandler struct {
	mu         sync.Mutex
	serverName string
	dir        string
	key        string
	httpClient *http.Client
	source     *persistentTokenSource
}

var _ auth.OAuthHandler = (*storedOAuthHandler)(nil)

func newStoredOAuthHandler(r Resolved, oauthClient *http.Client) (*storedOAuthHandler, error) {
	if !r.OAuthEnabled() {
		return nil, nil
	}
	key, _, err := oauthStoreKey(r)
	if err != nil {
		return nil, err
	}
	if oauthClient == nil {
		oauthClient = newOAuthHTTPClient()
	}
	return &storedOAuthHandler{
		serverName: r.Name,
		dir:        r.OAuthDir,
		key:        key,
		httpClient: oauthClient,
	}, nil
}

func (h *storedOAuthHandler) TokenSource(_ context.Context) (oauth2.TokenSource, error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.source != nil {
		return h.source, nil
	}
	rec, err := readOAuthRecord(h.dir, h.key)
	if err != nil {
		return nil, nil
	}
	h.source = newPersistentTokenSource(h.dir, h.key, h.httpClient, rec)
	return h.source, nil
}

func (h *storedOAuthHandler) Authorize(ctx context.Context, req *http.Request, resp *http.Response) error {
	if resp != nil && resp.Body != nil {
		defer resp.Body.Close()
		defer io.Copy(io.Discard, resp.Body)
	}

	var insufficientScope bool
	if resp != nil && resp.StatusCode == http.StatusForbidden {
		challenges, err := oauthex.ParseWWWAuthenticate(resp.Header[http.CanonicalHeaderKey("WWW-Authenticate")])
		if err != nil {
			return nil
		}
		if challengeError(challenges) != "insufficient_scope" {
			// Preserve non-scope 403 responses for the MCP connection layer.
			return nil
		}
		insufficientScope = true
	}

	failedToken := ""
	if req != nil {
		if authz := req.Header.Get("Authorization"); strings.HasPrefix(authz, "Bearer ") {
			failedToken = strings.TrimSpace(strings.TrimPrefix(authz, "Bearer "))
		}
	}

	h.mu.Lock()
	src := h.source
	if src == nil {
		if rec, err := readOAuthRecord(h.dir, h.key); err == nil {
			src = newPersistentTokenSource(h.dir, h.key, h.httpClient, rec)
			h.source = src
		}
	}
	h.mu.Unlock()

	// If another CLI/terminal refreshed or re-logged in after this worker started,
	// pick up the newer credential and allow the transport to retry once.
	if !insufficientScope && src != nil && src.ReloadForRetry(ctx, failedToken) {
		return nil
	}

	return authRequiredError(h.serverName, insufficientScope)
}

func challengeError(challenges []oauthex.Challenge) string {
	for _, c := range challenges {
		if strings.EqualFold(c.Scheme, "bearer") && c.Params["error"] != "" {
			return c.Params["error"]
		}
	}
	return ""
}

// AuthStatus inspects stored OAuth state for a resolved server without making network calls.
func AuthStatus(r Resolved) AuthServerStatus {
	if r.Server.URL == "" {
		return AuthServerStatus{
			Server:   r.Name,
			AuthMode: "stdio",
			Status:   "not_applicable",
		}
	}
	endpoint, err := NormalizeEndpoint(r.Server.URL)
	if err != nil {
		endpoint = r.Server.URL
	}
	if r.HasStaticAuthorization() {
		return AuthServerStatus{
			Server:   r.Name,
			Endpoint: endpoint,
			AuthMode: "static_header",
			Status:   "not_applicable",
		}
	}
	if !r.OAuthEnabled() {
		return AuthServerStatus{
			Server:   r.Name,
			Endpoint: endpoint,
			AuthMode: "disabled",
			Status:   "not_applicable",
		}
	}
	status := AuthServerStatus{
		Server:   r.Name,
		Endpoint: endpoint,
		AuthMode: "oauth",
		Status:   "missing",
	}
	key, _, err := oauthStoreKey(r)
	if err != nil {
		return status
	}
	rec, err := readOAuthRecord(r.OAuthDir, key)
	if err != nil {
		if !os.IsNotExist(err) {
			status.Status = "corrupted"
		}
		return status
	}
	status.Scopes = append([]string(nil), rec.Scopes...)
	if !rec.UpdatedAt.IsZero() {
		u := rec.UpdatedAt
		status.UpdatedAt = &u
	}
	if rec.Token != nil {
		status.HasRefreshToken = rec.Token.RefreshToken != ""
		if !rec.Token.Expiry.IsZero() {
			exp := rec.Token.Expiry
			status.ExpiresAt = &exp
		}
		switch {
		case tokenValidAt(rec.Token, time.Now()):
			status.Status = "authenticated"
		case rec.Token.RefreshToken != "":
			status.Status = "expired_refreshable"
		default:
			status.Status = "expired"
		}
	}
	return status
}

// Logout removes stored OAuth credentials for one resolved server.
func Logout(ctx context.Context, r Resolved) (LogoutResult, error) {
	if r.Server.URL == "" {
		return LogoutResult{}, failure("AUTH_NOT_APPLICABLE", "OAuth is only supported for HTTP MCP servers", 2)
	}
	key, endpoint, err := oauthStoreKey(r)
	if err != nil {
		return LogoutResult{}, err
	}
	removed, err := deleteOAuthRecord(ctx, r.OAuthDir, key)
	if err != nil {
		return LogoutResult{}, err
	}
	count := 0
	if removed {
		count = 1
	}
	return LogoutResult{Server: r.Name, Endpoint: endpoint, Removed: count}, nil
}

// LogoutAll removes all stored MCP OAuth credentials from the user state directory.
func LogoutAll(ctx context.Context, oauthDir string) (LogoutResult, error) {
	if oauthDir == "" {
		oauthDir = hostOAuthDir()
	}
	removed, err := deleteAllOAuthRecords(ctx, oauthDir)
	if err != nil {
		return LogoutResult{}, err
	}
	return LogoutResult{Removed: removed}, nil
}

// Login runs an interactive OAuth 2.1 authorization code flow and persists the resulting credentials.
func Login(ctx context.Context, r Resolved, opts LoginOptions) (LoginResult, error) {
	if r.Server.URL == "" {
		return LoginResult{}, failure("AUTH_NOT_APPLICABLE", "OAuth is only supported for HTTP MCP servers", 2)
	}
	if r.HasStaticAuthorization() {
		return LoginResult{}, failure("AUTH_NOT_APPLICABLE", "server uses a static Authorization header; remove it to use OAuth", 2)
	}
	if !r.OAuthEnabled() {
		return LoginResult{}, failure("AUTH_NOT_APPLICABLE", "OAuth is disabled for this server", 2)
	}

	key, endpoint, err := oauthStoreKey(r)
	if err != nil {
		return LoginResult{}, err
	}
	if err := ensureOAuthDir(r.OAuthDir); err != nil {
		return LoginResult{}, err
	}

	oauthHTTP := opts.HTTPClient
	if oauthHTTP == nil {
		oauthHTTP = newOAuthHTTPClient()
	}

	// If not forcing re-authentication and stored credentials already work,
	// avoid opening a browser unnecessarily.
	if !opts.Force {
		if rec, err := readOAuthRecord(r.OAuthDir, key); err == nil {
			if conn, err := connectWithOAuthHandler(ctx, r, &storedOAuthHandler{
				serverName: r.Name,
				dir:        r.OAuthDir,
				key:        key,
				httpClient: oauthHTTP,
				source:     newPersistentTokenSource(r.OAuthDir, key, oauthHTTP, rec),
			}, oauthHTTP); err == nil {
				conn.Close()
				latest, readErr := readOAuthRecord(r.OAuthDir, key)
				if readErr == nil {
					rec = latest
				}
				return loginResultFromRecord(r.Name, endpoint, "already_authenticated", rec), nil
			}
		}
	}

	callbackPort := opts.CallbackPort
	if callbackPort == 0 && r.Server.OAuth != nil {
		callbackPort = r.Server.OAuth.CallbackPort
	}
	if callbackPort < 0 || callbackPort > 65535 {
		return LoginResult{}, failure("INVALID_COMMAND", "callback-port must be between 0 and 65535", 2)
	}

	callbackSrv, err := startOAuthCallbackServer(callbackPort)
	if err != nil {
		return LoginResult{}, failure("AUTH_FAILED", "cannot start local OAuth callback listener: "+err.Error(), 3)
	}
	defer callbackSrv.Close()

	var (
		capturedMu       sync.Mutex
		capturedResource string
		savedRecord      *OAuthRecord
	)

	openFn := opts.OpenBrowser
	if openFn == nil {
		openFn = openBrowser
	}

	handlerCfg := &auth.AuthorizationCodeHandlerConfig{
		RedirectURL:           callbackSrv.URL,
		RequestRefreshToken:   true,
		AcceptUnadvertisedIss: true,
		Client:                oauthHTTP,
		AuthorizationCodeFetcher: func(fetchCtx context.Context, args *auth.AuthorizationArgs) (*auth.AuthorizationResult, error) {
			if parsed, err := url.Parse(args.URL); err == nil {
				if res := parsed.Query().Get("resource"); res != "" {
					capturedMu.Lock()
					capturedResource = res
					capturedMu.Unlock()
				}
			}
			if opts.Prompt != nil {
				opts.Prompt(args.URL)
			}
			if !opts.NoBrowser {
				_ = openFn(args.URL)
			}
			return callbackSrv.Wait(fetchCtx)
		},
		NewTokenSource: func(_ context.Context, cfg *oauth2.Config, tok *oauth2.Token) (oauth2.TokenSource, error) {
			capturedMu.Lock()
			resource := capturedResource
			capturedMu.Unlock()
			if resource == "" {
				resource = endpoint
			}
			rec := &OAuthRecord{
				Version:       oauthRecordVersion,
				Key:           key,
				Endpoint:      endpoint,
				Resource:      resource,
				TokenEndpoint: cfg.Endpoint.TokenURL,
				AuthStyle:     cfg.Endpoint.AuthStyle,
				ClientID:      cfg.ClientID,
				ClientSecret:  cfg.ClientSecret,
				Scopes:        append([]string(nil), cfg.Scopes...),
				Token:         cloneToken(tok),
				UpdatedAt:     time.Now().UTC(),
			}
			lockCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()
			unlock, err := withLock(lockCtx, oauthLockPath(r.OAuthDir, key))
			if err != nil {
				return nil, err
			}
			err = saveOAuthRecord(r.OAuthDir, rec)
			unlock()
			if err != nil {
				return nil, err
			}
			capturedMu.Lock()
			savedRecord = cloneRecord(rec)
			capturedMu.Unlock()
			return newPersistentTokenSource(r.OAuthDir, key, oauthHTTP, rec), nil
		},
	}

	if r.Server.OAuth != nil && len(r.Server.OAuth.Scopes) > 0 {
		configuredScopes := append([]string(nil), r.Server.OAuth.Scopes...)
		handlerCfg.ScopeFilter = func([]string) []string {
			return append([]string(nil), configuredScopes...)
		}
	}

	configureClientRegistration(handlerCfg, r.Server.OAuth, callbackSrv.URL)

	handler, err := auth.NewAuthorizationCodeHandler(handlerCfg)
	if err != nil {
		return LoginResult{}, failure("AUTH_FAILED", "invalid OAuth configuration: "+err.Error(), 3)
	}

	conn, err := connectWithOAuthHandler(ctx, r, handler, oauthHTTP)
	if err != nil {
		if ctx.Err() != nil {
			return LoginResult{}, ContextError(ctx, false)
		}
		var typed *Error
		if errors.As(err, &typed) {
			return LoginResult{}, typed
		}
		return LoginResult{}, failure("AUTH_FAILED", "OAuth login failed: "+err.Error(), 3)
	}
	conn.Close()

	capturedMu.Lock()
	rec := savedRecord
	capturedMu.Unlock()
	if rec == nil {
		return LoginResult{
			Server:   r.Name,
			Endpoint: endpoint,
			Status:   "not_required",
		}, nil
	}
	return loginResultFromRecord(r.Name, endpoint, "authenticated", rec), nil
}

func configureClientRegistration(cfg *auth.AuthorizationCodeHandlerConfig, oauthCfg *OAuthConfig, callbackURL string) {
	if oauthCfg != nil && oauthCfg.ClientIDMetadataDocument != "" {
		cfg.ClientIDMetadataDocumentConfig = &auth.ClientIDMetadataDocumentConfig{
			URL: oauthCfg.ClientIDMetadataDocument,
		}
	}
	if oauthCfg != nil && oauthCfg.ClientID != "" {
		creds := &oauthex.ClientCredentials{
			ClientID: oauthCfg.ClientID,
		}
		if oauthCfg.ClientSecret != "" {
			creds.ClientSecretAuth = &oauthex.ClientSecretAuth{
				ClientSecret: oauthCfg.ClientSecret,
			}
		}
		cfg.PreregisteredClient = creds
		return
	}
	cfg.DynamicClientRegistrationConfig = &auth.DynamicClientRegistrationConfig{
		Metadata: &oauthex.ClientRegistrationMetadata{
			ClientName:    "tavi",
			RedirectURIs:  []string{callbackURL},
			GrantTypes:    []string{"authorization_code", "refresh_token"},
			ResponseTypes: []string{"code"},
		},
	}
}

func loginResultFromRecord(server, endpoint, status string, rec *OAuthRecord) LoginResult {
	res := LoginResult{
		Server:   server,
		Endpoint: endpoint,
		Status:   status,
	}
	if rec != nil {
		res.Scopes = append([]string(nil), rec.Scopes...)
		if rec.Token != nil {
			res.HasRefreshToken = rec.Token.RefreshToken != ""
			if !rec.Token.Expiry.IsZero() {
				exp := rec.Token.Expiry
				res.ExpiresAt = &exp
			}
		}
	}
	return res
}

func connectWithOAuthHandler(ctx context.Context, r Resolved, handler auth.OAuthHandler, transportBase *http.Client) (*mcp.ClientSession, error) {
	var base *http.Transport
	if transportBase != nil {
		if t, ok := transportBase.Transport.(*http.Transport); ok {
			base = t.Clone()
		}
	}
	if base == nil {
		base = http.DefaultTransport.(*http.Transport).Clone()
	}
	stream := base.Clone()
	stream.ResponseHeaderTimeout = 30 * time.Second
	if deadline, ok := ctx.Deadline(); ok {
		stream.ResponseHeaderTimeout = max(time.Millisecond, time.Until(deadline))
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "tavi", Version: ClientVersion}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{},
		Logger:       slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	transport := &mcp.StreamableClientTransport{
		Endpoint: r.Server.URL,
		HTTPClient: &http.Client{
			Transport:     headerTransport{base: base, stream: stream, headers: r.Server.Headers},
			CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirects are not followed") },
		},
		OAuthHandler: handler,
		MaxRetries:   -1,
		MaxEventSize: maxSkillTransportMessage,
	}
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		base.CloseIdleConnections()
		stream.CloseIdleConnections()
		return nil, err
	}
	return session, nil
}

type oauthCallbackResult struct {
	result *auth.AuthorizationResult
	err    error
}

type oauthCallbackServer struct {
	URL      string
	server   *http.Server
	listener net.Listener
	ch       chan oauthCallbackResult
	once     sync.Once
}

func startOAuthCallbackServer(port int) (*oauthCallbackServer, error) {
	ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return nil, err
	}
	addr := ln.Addr().(*net.TCPAddr)
	cb := &oauthCallbackServer{
		URL:      fmt.Sprintf("http://127.0.0.1:%d/callback", addr.Port),
		listener: ln,
		ch:       make(chan oauthCallbackResult, 1),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/callback", cb.handleCallback)
	cb.server = &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		_ = cb.server.Serve(ln)
	}()
	return cb, nil
}

func (s *oauthCallbackServer) handleCallback(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	if errCode := q.Get("error"); errCode != "" {
		desc := q.Get("error_description")
		msg := errCode
		if desc != "" {
			msg += ": " + desc
		}
		s.once.Do(func() {
			s.ch <- oauthCallbackResult{err: fmt.Errorf("authorization server returned %s", msg)}
		})
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprintf(w, "<!doctype html><html><body><h2>Authentication failed</h2><p>%s</p><p>You may close this tab and return to the terminal.</p></body></html>", html.EscapeString(msg))
		return
	}
	code := q.Get("code")
	if code == "" {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, "<!doctype html><html><body><h2>Missing authorization code</h2><p>You may close this tab and return to the terminal.</p></body></html>")
		return
	}
	s.once.Do(func() {
		s.ch <- oauthCallbackResult{
			result: &auth.AuthorizationResult{
				Code:  code,
				State: q.Get("state"),
				Iss:   q.Get("iss"),
			},
		}
	})
	w.WriteHeader(http.StatusOK)
	fmt.Fprint(w, "<!doctype html><html><body><h2>Authentication complete</h2><p>You may close this tab and return to the terminal.</p></body></html>")
}

func (s *oauthCallbackServer) Wait(ctx context.Context) (*auth.AuthorizationResult, error) {
	select {
	case res := <-s.ch:
		return res.result, res.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *oauthCallbackServer) Close() {
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_ = s.server.Shutdown(shutdownCtx)
	_ = s.listener.Close()
}
