package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"sync"
	"time"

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
	Call(context.Context, string, json.RawMessage) (json.RawMessage, error)
	Close() error
}
type direct struct {
	session  *mcp.ClientSession
	resolved Resolved
	cleanup  func()
	once     sync.Once
}
type headerTransport struct {
	base    http.RoundTripper
	headers map[string]string
}

func (t headerTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	copy := req.Clone(req.Context())
	copy.Header = req.Header.Clone()
	for k, v := range t.headers {
		copy.Header.Set(k, v)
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
	client := mcp.NewClient(&mcp.Implementation{Name: "tavi", Version: ClientVersion}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}, Logger: slog.New(slog.NewTextHandler(io.Discard, nil))})
	var transport mcp.Transport
	cleanup := func() {}
	if r.Server.URL != "" {
		base := http.DefaultTransport.(*http.Transport).Clone()
		cleanup = base.CloseIdleConnections
		transport = &mcp.StreamableClientTransport{Endpoint: r.Server.URL, HTTPClient: &http.Client{Transport: headerTransport{base, r.Server.Headers}, CheckRedirect: func(*http.Request, []*http.Request) error { return errors.New("redirects are not followed") }}, MaxRetries: -1, DisableStandaloneSSE: true, MaxEventSize: MaxMessage}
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
		transport = &mcp.IOTransport{Reader: stdout, Writer: stdin, MaxLineLength: MaxMessage}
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
		return nil, failure("CONNECT_FAILED", "cannot establish MCP connection (check endpoint, credentials and server executable)", 3)
	}
	if logger != nil {
		logger.Event(ctx, "info", "server.connected", "MCP server connected", "success", map[string]any{"server": r.Name, "duration_ms": time.Since(started).Milliseconds()})
	}
	return &direct{session: session, resolved: r, cleanup: cleanup}, nil
}
func (d *direct) Close() error { d.once.Do(func() { d.session.Close(); d.cleanup() }); return nil }
func (d *direct) List(ctx context.Context) (ToolList, error) {
	out := ToolList{Tools: []Tool{}, Instructions: d.session.InitializeResult().Instructions}
	seen := map[string]bool{}
	cursor := ""
	for {
		page, err := d.session.ListTools(ctx, &mcp.ListToolsParams{Cursor: cursor})
		if err != nil {
			if ctx.Err() != nil {
				return out, ContextError(ctx, false)
			}
			return out, failure("LIST_FAILED", "MCP tools/list failed", 3)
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
	return out, nil
}
func (d *direct) Call(ctx context.Context, name string, args json.RawMessage) (json.RawMessage, error) {
	if !d.resolved.Allows(name) {
		return nil, failure("TOOL_DISABLED", "tool is disabled by configuration", 2)
	}
	tools, err := d.List(ctx)
	if err != nil {
		return nil, err
	}
	found := false
	for _, t := range tools.Tools {
		if t.Name == name {
			found = true
			break
		}
	}
	if !found {
		return nil, failure("TOOL_NOT_FOUND", "tool not found; inspect server tools with tavi mcp info", 2)
	}
	result, err := d.session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err != nil {
		if ctx.Err() != nil {
			return nil, ContextError(ctx, true)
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
