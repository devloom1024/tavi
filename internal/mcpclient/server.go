package mcpclient

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type ServerProfile struct {
	Skills    []string                  `json:"skills,omitempty"`
	Upstreams map[string]serverUpstream `json:"upstreams,omitempty"`
}

type ServerTransport struct {
	Type, Listen, TokenEnv string
}

type serverUpstream struct {
	AllowedTools []string `json:"allowedTools"`
}

func parseServerProfile(name string, raw json.RawMessage) (ServerProfile, error) {
	raw = bytes.TrimSpace(raw)
	var profile ServerProfile
	if len(raw) == 0 {
		return profile, failure("PROFILE_NOT_FOUND", "unknown MCP server profile: "+name, 2)
	}
	if raw[0] != '{' || json.Unmarshal(raw, &profile) != nil {
		return profile, failure("CONFIG_INVALID", "invalid MCP server profile: "+name, 2)
	}
	seen := make(map[string]bool, len(profile.Skills))
	for _, skill := range profile.Skills {
		if !validSkillName(skill) || seen[skill] {
			return profile, failure("CONFIG_INVALID", "invalid or duplicate skill in profile: "+name, 2)
		}
		seen[skill] = true
	}
	return profile, nil
}

func ServeProfile(ctx context.Context, cfg *Config, home, name string, transport ServerTransport, in io.Reader, out io.Writer) error {
	library, err := OpenSkillLibrary(cfg, home)
	if err != nil {
		return err
	}
	profile, sources, err := library.publication(ctx, name)
	if err != nil {
		return err
	}
	var token string
	switch transport.Type {
	case "stdio":
		if transport.Listen != "" || transport.TokenEnv != "" {
			return failure("CONFIG_INVALID", "--listen and --token-env require --transport streamable-http", 2)
		}
	case "streamable-http":
		if transport.Listen == "" {
			transport.Listen = "127.0.0.1:8765"
		}
		host, port, err := net.SplitHostPort(transport.Listen)
		if err != nil || port == "" {
			return failure("CONFIG_INVALID", "listen must be an address in host:port form", 2)
		}
		if transport.TokenEnv != "" {
			token = os.Getenv(transport.TokenEnv)
			if token == "" || strings.ContainsAny(token, " \t\r\n") {
				return failure("CONFIG_INVALID", "tokenEnv must contain a valid bearer token", 2)
			}
		}
		if token == "" && !strings.EqualFold(host, "localhost") && !net.ParseIP(host).IsLoopback() {
			return failure("CONFIG_INVALID", "a non-loopback listener requires tokenEnv", 2)
		}
	default:
		return failure("CONFIG_INVALID", "--transport must be stdio or streamable-http", 2)
	}

	var snapshots []skillSnapshot
	if profile.Skills != nil {
		snapshots, err = library.snapshots(profile.Skills, sources)
	}
	if err != nil {
		return err
	}
	server, err := newPublisher("tavi-"+name, snapshots)
	if err != nil {
		return err
	}
	if len(profile.Upstreams) > 0 {
		if err := addUpstreamTools(server, cfg, profile.Upstreams); err != nil {
			return err
		}
	}
	if transport.Type == "stdio" {
		return serveStdio(ctx, server, in, out)
	}
	return serveHTTP(ctx, server, transport.Listen, token)
}

func serverHTTPHandler(server *mcp.Server, token string) http.Handler {
	var handler http.Handler = mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server {
		return server
	}, &mcp.StreamableHTTPOptions{
		Stateless:                    true,
		JSONResponse:                 true,
		MaxRequestBodyBytes:          MaxMessage,
		PropagateRequestCancellation: true,
	})
	if token != "" {
		want := sha256.Sum256([]byte(token))
		next := handler
		handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			scheme, value, _ := strings.Cut(r.Header.Get("Authorization"), " ")
			got := sha256.Sum256([]byte(value))
			if !strings.EqualFold(scheme, "Bearer") || subtle.ConstantTimeCompare(want[:], got[:]) != 1 {
				w.Header().Set("WWW-Authenticate", "Bearer")
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
	mux := http.NewServeMux()
	mux.Handle("/mcp", http.NewCrossOriginProtection().Handler(handler))
	return mux
}

func serveHTTP(ctx context.Context, server *mcp.Server, address, token string) error {
	listener, err := new(net.ListenConfig).Listen(ctx, "tcp", address)
	if err != nil {
		return failure("SERVER_LISTEN_FAILED", err.Error(), 3)
	}
	httpServer := &http.Server{
		Handler:           serverHTTPHandler(server, token),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	done := make(chan error, 1)
	go func() { done <- httpServer.Serve(listener) }()
	select {
	case err := <-done:
		return failure("SERVER_LISTEN_FAILED", err.Error(), 3)
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdown); err != nil {
			_ = httpServer.Close()
			return failure("SERVER_SHUTDOWN_FAILED", err.Error(), 3)
		}
		if err := <-done; err != nil && !errors.Is(err, http.ErrServerClosed) {
			return failure("SERVER_LISTEN_FAILED", err.Error(), 3)
		}
		return nil
	}
}
