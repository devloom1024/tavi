package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"tavi/internal/logging"
)

type Tool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Schema      json.RawMessage `json:"inputSchema"`
	Definition  json.RawMessage `json:"definition,omitempty"`
}
type ToolList struct {
	Tools        []Tool `json:"tools"`
	Instructions string `json:"instructions,omitempty"`
}
type Connection interface {
	List(context.Context) (ToolList, error)
	Request(context.Context, string, json.RawMessage) (json.RawMessage, error)
	Call(context.Context, string, json.RawMessage) (json.RawMessage, error)
	Close() error
}
type direct struct {
	client     *mcp.Client
	sendMu     sync.RWMutex
	extensions sync.Map
	session    *mcp.ClientSession
	resolved   Resolved
	cleanup    func()
	once       sync.Once
	catalog    string
}
type headerTransport struct {
	base    http.RoundTripper
	stream  http.RoundTripper
	headers map[string]string
}

func (t headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.Header = req.Header.Clone()
	for k, v := range t.headers {
		copy.Header.Set(k, v)
	}
	if copy.Method == http.MethodGet && t.stream != nil {
		return t.stream.RoundTrip(copy)
	}
	return t.base.RoundTrip(copy)
}
func Connect(ctx context.Context, r Resolved) (Connection, error) {
	logger := logging.FromContext(ctx)
	if logger != nil {
		logger = logger.WithComponent("mcp-client")
		logger.Event(ctx, "info", "server.connecting", "MCP server connection is starting", "started", map[string]any{"server": r.Name})
	}
	started := time.Now()
	binary, _ := os.Executable()
	d := &direct{resolved: r, catalog: catalogPath(r, binary)}
	client := mcp.NewClient(&mcp.Implementation{Name: "tavi", Version: ClientVersion}, &mcp.ClientOptions{
		Capabilities: &mcp.ClientCapabilities{}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil)),
		ToolListChangedHandler: func(ctx context.Context, _ *mcp.ToolListChangedRequest) {
			invalidateToolCatalog(context.WithoutCancel(ctx), d.catalog)
		},
	})
	d.client = client
	// In this SDK version method dispatch reads the registry during a send.
	client.AddSendingMiddleware(func(next mcp.MethodHandler) mcp.MethodHandler {
		return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
			d.sendMu.RLock()
			defer d.sendMu.RUnlock()
			return next(ctx, method, req)
		}
	})
	for _, method := range []string{skillsList, skillsGet, "resources/directory/read"} {
		if err := d.registerExtension(method); err != nil {
			return nil, fmt.Errorf("register MCP extension: %w", err)
		}
	}
	var transport mcp.Transport
	cleanup := func() {}
	if r.Server.URL != "" {
		base := http.DefaultTransport.(*http.Transport).Clone()
		stream := base.Clone()
		// The SDK detaches its optional legacy GET stream from setup.
		// Bound its headers without timing out the stream itself or tool POSTs.
		stream.ResponseHeaderTimeout = 30 * time.Second
		if deadline, ok := ctx.Deadline(); ok {
			stream.ResponseHeaderTimeout = max(time.Millisecond, time.Until(deadline))
		}
		var oauthHandler auth.OAuthHandler
		var oauthClient *http.Client
		if r.OAuthEnabled() {
			oauthClient = newOAuthHTTPClient()
			h, err := newStoredOAuthHandler(r, oauthClient)
			if err != nil {
				base.CloseIdleConnections()
				stream.CloseIdleConnections()
				oauthClient.CloseIdleConnections()
				return nil, err
			}
			oauthHandler = h
		}
		cleanup = func() {
			base.CloseIdleConnections()
			stream.CloseIdleConnections()
			if oauthClient != nil {
				oauthClient.CloseIdleConnections()
			}
		}
		transport = &mcp.StreamableClientTransport{
			Endpoint: r.Server.URL,
			HTTPClient: &http.Client{
				Transport:     headerTransport{base: base, stream: stream, headers: r.Server.Headers},
				CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirects are not followed") },
			},
			OAuthHandler: oauthHandler,
			MaxRetries:   -1,
			MaxEventSize: maxSkillTransportMessage,
		}
	} else {
		command, err := commandFor(r)
		if err != nil {
			return nil, err
		}
		command.Dir = r.Server.Cwd
		command.Env = r.Environment
		command.Stderr = io.Discard
		stdout, err := command.StdoutPipe()
		if err != nil {
			return nil, failure("SERVER_START_FAILED", "cannot open server output", 3)
		}
		stdin, err := command.StdinPipe()
		if err != nil {
			stdout.Close()
			return nil, failure("SERVER_START_FAILED", "cannot open server input", 3)
		}
		kill, err := startOwned(command)
		if err != nil {
			stdin.Close()
			stdout.Close()
			var local *Error
			if errors.As(err, &local) {
				return nil, local
			}
			return nil, failure("SERVER_START_FAILED", "cannot start configured server executable", 3)
		}
		done := make(chan error, 1)
		go func() { done <- command.Wait() }()
		var once sync.Once
		cleanup = func() {
			once.Do(func() {
				stdin.Close()
				select {
				case <-done:
				case <-time.After(2 * time.Second):
					kill()
					<-done
				}
				kill()
				stdout.Close()
			})
		}
		transport = &mcp.IOTransport{Reader: stdout, Writer: stdin, MaxLineLength: maxSkillTransportMessage}
	}
	session, err := client.Connect(ctx, transport, nil)
	if err != nil {
		cleanup()
		if logger != nil {
			logger.Event(ctx, "error", "server.failed", "MCP server connection failed", "failed", map[string]any{"server": r.Name, "duration_ms": time.Since(started).Milliseconds()})
		}
		if ctx.Err() != nil {
			return nil, ContextError(ctx, false)
		}
		var local *Error
		if errors.As(err, &local) {
			return nil, local
		}
		return nil, failure("CONNECT_FAILED", "cannot establish MCP connection (check endpoint, credentials and server executable)", 3)
	}
	if logger != nil {
		logger.Event(ctx, "info", "server.connected", "MCP server connected", "success", map[string]any{"server": r.Name, "duration_ms": time.Since(started).Milliseconds()})
	}
	d.session, d.cleanup = session, cleanup
	return d, nil
}
func (d *direct) Close() error { d.once.Do(func() { d.session.Close(); d.cleanup() }); return nil }

func (d *direct) List(ctx context.Context) (ToolList, error) {
	generation := catalogGeneration(d.catalog)
	out := ToolList{Tools: []Tool{}, Instructions: d.session.InitializeResult().Instructions}
	seen := map[string]bool{}
	cursor := ""
	var expires time.Time
	for {
		page, err := d.session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			if ctx.Err() != nil {
				return out, ContextError(ctx, false)
			}
			var local *Error
			if errors.As(err, &local) {
				return out, local
			}
			return out, failure("LIST_FAILED", "MCP tools/list failed", 3)
		}
		ttl := legacyCatalogTTL
		if d.session.InitializeResult().ProtocolVersion >= "2026-07-28" || page.CacheScope != "" || page.TTLMs != 0 {
			ttl = time.Duration(max(0, min(page.TTLMs, 300_000))) * time.Millisecond
		}
		deadline := time.Now().Add(ttl)
		if expires.IsZero() || deadline.Before(expires) {
			expires = deadline
		}
		for _, tool := range page.Tools {
			if !d.resolved.Allows(tool.Name) {
				continue
			}
			raw, _ := json.Marshal(tool)
			schema, _ := json.Marshal(tool.InputSchema)
			out.Tools = append(out.Tools, Tool{Name: tool.Name, Description: tool.Description, Schema: schema, Definition: raw})
		}
		if page.NextCursor == "" {
			break
		}
		if seen[page.NextCursor] {
			return out, failure("INVALID_PAGINATION", "server repeated pagination cursor", 3)
		}
		seen[page.NextCursor] = true
		cursor = page.NextCursor
	}
	sort.Slice(out.Tools, func(i, j int) bool { return out.Tools[i].Name < out.Tools[j].Name })
	saveToolCatalog(ctx, d.catalog, generation, out, expires)
	return out, nil
}
func (d *direct) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	return d.callTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
}

func (d *direct) callTool(ctx context.Context, params *mcp.CallToolParams) (json.RawMessage, error) {
	name := params.Name
	if !d.resolved.Allows(name) {
		return nil, failure("TOOL_DISABLED", "tool is disabled by configuration", 2)
	}
	tools, _ := readToolCatalog(d.catalog)
	if _, found := tools.Find(name); !found {
		var err error
		tools, err = d.List(ctx)
		if err != nil {
			return nil, err
		}
	}
	if _, found := tools.Find(name); !found {
		return nil, failure("TOOL_NOT_FOUND", "tool not found; inspect server tools with tavi mcp info", 2)
	}
	result, err := d.session.CallTool(ctx, params)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ContextError(ctx, true)
		}
		var local *Error
		if errors.As(err, &local) {
			return nil, local
		}
		return nil, failure("CALL_OUTCOME_UNKNOWN", "MCP call failed; outcome may be unknown; do not retry automatically", 3)
	}
	raw, err := json.Marshal(result)
	if err != nil {
		return nil, failure("INVALID_RESULT", "cannot encode MCP tool result", 3)
	}
	if result.NeedsInput() {
		return raw, failure("INPUT_REQUIRED", "tool requires an interactive client capability not supported by this CLI", 3)
	}
	if result.IsError {
		return raw, failure("TOOL_ERROR", "MCP tool reported isError", 4)
	}
	return raw, nil
}
