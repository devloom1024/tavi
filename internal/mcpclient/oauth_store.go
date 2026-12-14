package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/oauth2"

	"tavi/internal/config"
)

const (
	oauthRecordVersion = 1
	maxOAuthRecordSize = 1024 * 1024
	oauthExpiryDelta   = 30 * time.Second
)

// OAuthRecord holds persisted OAuth 2.1 client registration and token state.
// Never serialize this struct to CLI status output or worker metadata.
type OAuthRecord struct {
	Version       int              `json:"version"`
	Key           string           `json:"key"`
	Endpoint      string           `json:"endpoint"`
	Resource      string           `json:"resource,omitempty"`
	Issuer        string           `json:"issuer,omitempty"`
	TokenEndpoint string           `json:"tokenEndpoint"`
	AuthStyle     oauth2.AuthStyle `json:"authStyle"`
	ClientID      string           `json:"clientId"`
	ClientSecret  string           `json:"clientSecret,omitempty"`
	Scopes        []string         `json:"scopes,omitempty"`
	Token         *oauth2.Token    `json:"token"`
	UpdatedAt     time.Time        `json:"updatedAt"`
}

func hostOAuthDir() string {
	if dir := strings.TrimSpace(os.Getenv("TAVI_MCP_OAUTH_DIR")); dir != "" {
		if abs, err := filepath.Abs(dir); err == nil {
			return abs
		}
		return dir
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return ""
	}
	return config.UserStatePath(home, "mcp-oauth")
}

// NormalizeEndpoint canonicalizes an HTTP(S) MCP server URL for OAuth key derivation.
func NormalizeEndpoint(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", failure("CONFIG_INVALID", "expected HTTP(S) MCP endpoint without userinfo or fragment", 2)
	}
	u.Scheme = strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	port := u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		if strings.Contains(host, ":") {
			u.Host = "[" + host + "]:" + port
		} else {
			u.Host = host + ":" + port
		}
	} else {
		if strings.Contains(host, ":") {
			u.Host = "[" + host + "]"
		} else {
			u.Host = host
		}
	}
	u.Fragment = ""
	return u.String(), nil
}

// oauthStoreKey derives a cross-project credential key from the normalized endpoint
// plus any explicit static OAuth identity overrides (clientId, CIMD URL, scopes).
func oauthStoreKey(r Resolved) (string, string, error) {
	endpoint, err := NormalizeEndpoint(r.Server.URL)
	if err != nil {
		return "", "", err
	}
	identity := struct {
		Endpoint string   `json:"endpoint"`
		ClientID string   `json:"clientId,omitempty"`
		CIMD     string   `json:"cimd,omitempty"`
		Scopes   []string `json:"scopes,omitempty"`
	}{
		Endpoint: endpoint,
	}
	if r.Server.OAuth != nil {
		identity.ClientID = r.Server.OAuth.ClientID
		identity.CIMD = r.Server.OAuth.ClientIDMetadataDocument
		if len(r.Server.OAuth.Scopes) > 0 {
			scopes := append([]string(nil), r.Server.OAuth.Scopes...)
			sort.Strings(scopes)
			identity.Scopes = scopes
		}
	}
	return digest(identity), endpoint, nil
}

func oauthRecordPath(dir, key string) string {
	return filepath.Join(dir, key+".json")
}

func oauthLockPath(dir, key string) string {
	return filepath.Join(dir, key+".lock")
}

func ensureOAuthDir(dir string) error {
	if dir == "" {
		return failure("OAUTH_STORE", "cannot determine OAuth state directory", 2)
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return failure("OAUTH_STORE", "cannot create OAuth state directory", 2)
	}
	if err := protectDir(dir); err != nil {
		return failure("OAUTH_STORE", "OAuth state directory must be private and owned by the current user", 2)
	}
	return nil
}

func readOAuthRecord(dir, key string) (*OAuthRecord, error) {
	if dir == "" || key == "" {
		return nil, os.ErrNotExist
	}
	path := oauthRecordPath(dir, key)
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > maxOAuthRecordSize {
		return nil, fmt.Errorf("invalid OAuth credential file")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, maxOAuthRecordSize+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxOAuthRecordSize {
		return nil, fmt.Errorf("OAuth credential file too large")
	}
	var rec OAuthRecord
	if err := json.Unmarshal(raw, &rec); err != nil {
		return nil, err
	}
	if rec.Version != oauthRecordVersion || rec.Key != key || rec.Token == nil {
		return nil, fmt.Errorf("invalid OAuth credential record")
	}
	return &rec, nil
}

func saveOAuthRecord(dir string, rec *OAuthRecord) error {
	if err := ensureOAuthDir(dir); err != nil {
		return err
	}
	copyRec := *rec
	copyRec.Version = oauthRecordVersion
	if copyRec.UpdatedAt.IsZero() {
		copyRec.UpdatedAt = time.Now().UTC()
	}
	data, err := json.Marshal(copyRec)
	if err != nil {
		return err
	}
	target := oauthRecordPath(dir, copyRec.Key)
	tmp := target + "." + randomID()
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	defer os.Remove(tmp)
	return os.Rename(tmp, target)
}

func deleteOAuthRecord(ctx context.Context, dir, key string) (bool, error) {
	if dir == "" || key == "" {
		return false, nil
	}
	if _, err := os.Lstat(oauthRecordPath(dir, key)); os.IsNotExist(err) {
		return false, nil
	}
	if err := ensureOAuthDir(dir); err != nil {
		return false, err
	}
	unlock, err := withLock(ctx, oauthLockPath(dir, key))
	if err != nil {
		return false, err
	}
	err = os.Remove(oauthRecordPath(dir, key))
	unlock()
	_ = os.Remove(oauthLockPath(dir, key))
	if os.IsNotExist(err) {
		return false, nil
	}
	if err != nil {
		return false, failure("OAUTH_STORE", "cannot remove OAuth credentials", 3)
	}
	return true, nil
}

func deleteAllOAuthRecords(ctx context.Context, dir string) (int, error) {
	if dir == "" {
		return 0, nil
	}
	paths, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil {
		return 0, err
	}
	removed := 0
	for _, p := range paths {
		key := strings.TrimSuffix(filepath.Base(p), ".json")
		ok, err := deleteOAuthRecord(ctx, dir, key)
		if err != nil {
			return removed, err
		}
		if ok {
			removed++
		}
	}
	return removed, nil
}

func tokenValidAt(tok *oauth2.Token, now time.Time) bool {
	if tok == nil || tok.AccessToken == "" {
		return false
	}
	if tok.Expiry.IsZero() {
		return true
	}
	return now.Add(oauthExpiryDelta).Before(tok.Expiry)
}

func cloneToken(tok *oauth2.Token) *oauth2.Token {
	if tok == nil {
		return nil
	}
	cp := *tok
	return &cp
}

func cloneRecord(rec *OAuthRecord) *OAuthRecord {
	if rec == nil {
		return nil
	}
	cp := *rec
	cp.Scopes = append([]string(nil), rec.Scopes...)
	cp.Token = cloneToken(rec.Token)
	return &cp
}

// persistentTokenSource coordinates cross-process token refreshes via a file lock
// so rotating refresh tokens are not consumed twice concurrently.
type persistentTokenSource struct {
	mu         sync.Mutex
	dir        string
	key        string
	httpClient *http.Client
	record     *OAuthRecord
	now        func() time.Time
}

func newPersistentTokenSource(dir, key string, httpClient *http.Client, initial *OAuthRecord) *persistentTokenSource {
	if httpClient == nil {
		httpClient = http.DefaultClient
	}
	return &persistentTokenSource{
		dir:        dir,
		key:        key,
		httpClient: httpClient,
		record:     cloneRecord(initial),
		now:        time.Now,
	}
}

func (s *persistentTokenSource) Token() (*oauth2.Token, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	now := s.now()
	if s.record != nil && tokenValidAt(s.record.Token, now) {
		return cloneToken(s.record.Token), nil
	}

	return s.refreshLocked(context.Background(), "")
}

// ReloadForRetry checks disk (and refreshes if needed) after a 401 response.
// It returns true only if a distinct usable access token was obtained.
func (s *persistentTokenSource) ReloadForRetry(ctx context.Context, failedAccessToken string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	tok, err := s.refreshLocked(ctx, failedAccessToken)
	if err != nil || tok == nil || tok.AccessToken == "" {
		return false
	}
	return tok.AccessToken != failedAccessToken
}

func (s *persistentTokenSource) refreshLocked(ctx context.Context, failedAccessToken string) (*oauth2.Token, error) {
	if err := ensureOAuthDir(s.dir); err != nil {
		return nil, err
	}
	lockCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	unlock, err := withLock(lockCtx, oauthLockPath(s.dir, s.key))
	if err != nil {
		return nil, err
	}
	defer unlock()

	latest, err := readOAuthRecord(s.dir, s.key)
	if err != nil {
		s.record = nil
		if os.IsNotExist(err) {
			return nil, &oauth2.RetrieveError{
				ErrorCode:        "invalid_grant",
				ErrorDescription: "stored OAuth credentials not found",
			}
		}
		return nil, &oauth2.RetrieveError{
			ErrorCode:        "invalid_grant",
			ErrorDescription: "stored OAuth credentials are unreadable",
		}
	}
	s.record = latest

	now := s.now()
	if tokenValidAt(latest.Token, now) && (failedAccessToken == "" || latest.Token.AccessToken != failedAccessToken) {
		return cloneToken(latest.Token), nil
	}
	if latest.Token == nil || latest.Token.RefreshToken == "" || latest.TokenEndpoint == "" {
		return nil, &oauth2.RetrieveError{
			ErrorCode:        "invalid_grant",
			ErrorDescription: "OAuth access token expired and no refresh token is available",
		}
	}

	refreshed, err := refreshOAuthToken(lockCtx, s.httpClient, latest, now)
	if err != nil {
		return nil, err
	}
	if refreshed.RefreshToken == "" {
		refreshed.RefreshToken = latest.Token.RefreshToken
	}
	latest.Token = refreshed
	latest.UpdatedAt = now.UTC()
	if err := saveOAuthRecord(s.dir, latest); err != nil {
		return nil, err
	}
	s.record = latest
	return cloneToken(refreshed), nil
}

// refreshOAuthToken performs an OAuth 2.1 refresh_token exchange including RFC 8707 resource.
func refreshOAuthToken(ctx context.Context, client *http.Client, rec *OAuthRecord, now time.Time) (*oauth2.Token, error) {
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rec.Token.RefreshToken},
	}
	if rec.Resource != "" {
		form.Set("resource", rec.Resource)
	}

	useBasic := rec.AuthStyle == oauth2.AuthStyleInHeader && rec.ClientSecret != ""
	if !useBasic && rec.ClientID != "" {
		form.Set("client_id", rec.ClientID)
		if rec.ClientSecret != "" {
			form.Set("client_secret", rec.ClientSecret)
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rec.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	if useBasic {
		req.SetBasicAuth(rec.ClientID, rec.ClientSecret)
	}

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxOAuthRecordSize))
	if err != nil {
		return nil, err
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		rErr := &oauth2.RetrieveError{
			Response: resp,
			Body:     body,
		}
		var errPayload struct {
			Error            string `json:"error"`
			ErrorDescription string `json:"error_description"`
			ErrorURI         string `json:"error_uri"`
		}
		if json.Unmarshal(body, &errPayload) == nil {
			rErr.ErrorCode = errPayload.Error
			rErr.ErrorDescription = errPayload.ErrorDescription
			rErr.ErrorURI = errPayload.ErrorURI
		}
		if rErr.ErrorCode == "" && (resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusBadRequest) {
			rErr.ErrorCode = "invalid_grant"
		}
		return nil, rErr
	}

	var tokenPayload struct {
		AccessToken  string          `json:"access_token"`
		TokenType    string          `json:"token_type"`
		RefreshToken string          `json:"refresh_token"`
		ExpiresIn    json.RawMessage `json:"expires_in"`
	}
	if err := json.Unmarshal(body, &tokenPayload); err != nil {
		return nil, fmt.Errorf("invalid token refresh response: %w", err)
	}
	if tokenPayload.AccessToken == "" {
		return nil, errors.New("token refresh response omitted access_token")
	}
	tokenType := tokenPayload.TokenType
	if tokenType == "" {
		tokenType = "Bearer"
	}
	var expiry time.Time
	if secs, ok := parseExpiresIn(tokenPayload.ExpiresIn); ok && secs > 0 {
		expiry = now.Add(time.Duration(secs) * time.Second)
	}
	return &oauth2.Token{
		AccessToken:  tokenPayload.AccessToken,
		TokenType:    tokenType,
		RefreshToken: tokenPayload.RefreshToken,
		Expiry:       expiry,
	}, nil
}

func parseExpiresIn(raw json.RawMessage) (int64, bool) {
	s := strings.TrimSpace(string(raw))
	if s == "" || s == "null" {
		return 0, false
	}
	if strings.HasPrefix(s, `"`) && strings.HasSuffix(s, `"`) {
		s = strings.Trim(s, `"`)
	}
	v, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}
