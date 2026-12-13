package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type upstreamTools struct {
	config   *Config
	provider Provider
	routes   map[string]serverUpstream
	names    []string
}

type toolSelector struct {
	Server string `json:"server"`
	Tool   string `json:"tool"`
}

type toolSearch struct {
	Query  string `json:"query"`
	Server string `json:"server,omitempty"`
	Limit  int    `json:"limit,omitempty"`
}

type toolSummary struct {
	toolSelector
	Description string `json:"description,omitempty"`
}

type toolSearchError struct {
	Server string `json:"server"`
	Code   string `json:"code"`
}

func addUpstreamTools(server *mcp.Server, cfg *Config, routes map[string]serverUpstream) error {
	gateway := upstreamTools{config: cfg, routes: routes, names: make([]string, 0, len(routes))}
	for name, route := range routes {
		upstream, err := cfg.readServer(name)
		if err != nil {
			return err
		}
		if upstream.Profile != "" {
			return failure("CONFIG_INVALID", "a gateway upstream must use command or url: "+name, 2)
		}
		if len(route.AllowedTools) == 0 || slices.Contains(route.AllowedTools, "") {
			return failure("CONFIG_INVALID", "an upstream requires a nonempty allowedTools list: "+name, 2)
		}
		if err := validatePatterns(route.AllowedTools); err != nil {
			return err
		}
		gateway.names = append(gateway.names, name)
	}
	sort.Strings(gateway.names)
	provider, err := NewProvider()
	if err != nil {
		return err
	}
	gateway.provider = provider
	mcp.AddTool(server, &mcp.Tool{
		Name:        "search_tools",
		Description: "Find upstream tools by name or description without loading their schemas.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, gateway.search)
	mcp.AddTool(server, &mcp.Tool{
		Name:        "describe_tool",
		Description: "Load the definition and input schema for an upstream tool.",
		Annotations: &mcp.ToolAnnotations{ReadOnlyHint: true},
	}, gateway.describe)
	server.AddTool(&mcp.Tool{
		Name:        "invoke_tool",
		Description: "Invoke an allowed upstream tool using the arguments from its schema.",
		InputSchema: map[string]any{
			"type": "object",
			"properties": map[string]any{
				"server":    map[string]string{"type": "string"},
				"tool":      map[string]string{"type": "string"},
				"arguments": map[string]string{"type": "object"},
			},
			"required": []string{"server", "tool"},
		},
	}, gateway.invoke)
	return nil
}

func (route serverUpstream) allows(tool string) bool {
	return slices.ContainsFunc(route.AllowedTools, func(pattern string) bool { return Match(pattern, tool) })
}

func (g upstreamTools) resolveTool(input toolSelector) (Resolved, error) {
	if input.Tool == "" || !g.routes[input.Server].allows(input.Tool) {
		return Resolved{}, failure("TOOL_DISABLED", "tool is outside the profile's allowedTools", 2)
	}
	resolved, err := g.config.Resolve(input.Server)
	if err != nil {
		return resolved, err
	}
	if !resolved.Allows(input.Tool) {
		return Resolved{}, failure("TOOL_DISABLED", "tool is disabled by upstream configuration", 2)
	}
	return resolved, nil
}

func (g upstreamTools) list(ctx context.Context, resolved Resolved) (ToolList, error) {
	connection, err := g.provider.Acquire(ctx, resolved)
	if err != nil {
		return ToolList{}, err
	}
	defer connection.Close()
	return connection.List(ctx)
}

func (g upstreamTools) search(ctx context.Context, _ *mcp.CallToolRequest, input toolSearch) (*mcp.CallToolResult, any, error) {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	names := g.names
	if input.Server != "" {
		if _, ok := g.routes[input.Server]; !ok {
			return nil, nil, failure("SERVER_NOT_FOUND", "server is outside the profile's upstreams", 2)
		}
		names = []string{input.Server}
	}
	limit := input.Limit
	if limit == 0 {
		limit = 20
	}
	if limit < 1 || limit > 100 {
		return nil, nil, failure("INVALID_ARGUMENTS", "limit must be between 1 and 100", 2)
	}
	type searchResult struct {
		tools ToolList
		err   error
	}
	results := make([]searchResult, len(names))
	slots := make(chan struct{}, 5)
	var pending sync.WaitGroup
	for i, name := range names {
		if err := ctx.Err(); err != nil {
			results[i].err = ContextError(ctx, false)
			continue
		}
		slots <- struct{}{}
		pending.Go(func() {
			defer func() { <-slots }()
			resolved, err := g.config.Resolve(name)
			if err == nil {
				if cached, status := CachedTools(resolved, g.provider.Binary); status == "ready" {
					results[i].tools = cached
				} else {
					results[i].tools, err = g.list(ctx, resolved)
				}
			}
			results[i].err = err
		})
	}
	pending.Wait()
	tools := make([]toolSummary, 0, limit)
	failures := []toolSearchError{}
	query := strings.ToLower(strings.TrimSpace(input.Query))
	for i, result := range results {
		name := names[i]
		if result.err != nil {
			failures = append(failures, toolSearchError{name, upstreamError(result.err).Code})
			continue
		}
		for _, tool := range result.tools.Tools {
			if len(tools) == limit {
				break
			}
			if g.routes[name].allows(tool.Name) &&
				(strings.Contains(strings.ToLower(name+"/"+tool.Name), query) || strings.Contains(strings.ToLower(tool.Description), query)) {
				tools = append(tools, toolSummary{toolSelector{name, tool.Name}, tool.Description})
			}
		}
	}
	return nil, struct {
		Tools  []toolSummary     `json:"tools"`
		Errors []toolSearchError `json:"errors"`
	}{tools, failures}, nil
}

func (g upstreamTools) describe(ctx context.Context, _ *mcp.CallToolRequest, input toolSelector) (*mcp.CallToolResult, any, error) {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	resolved, err := g.resolveTool(input)
	if err != nil {
		return nil, nil, upstreamError(err)
	}
	list, _ := CachedTools(resolved, g.provider.Binary)
	tool, ok := list.Find(input.Tool)
	if !ok {
		list, err = g.list(ctx, resolved)
		if err != nil {
			return nil, nil, upstreamError(err)
		}
		tool, ok = list.Find(input.Tool)
	}
	if !ok {
		return nil, nil, failure("TOOL_NOT_FOUND", "tool is not available on the selected upstream", 2)
	}
	return nil, struct {
		Server string          `json:"server"`
		Tool   json.RawMessage `json:"tool"`
	}{input.Server, tool.Definition}, nil
}

func (g upstreamTools) invoke(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	ctx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	var input struct {
		toolSelector
		Arguments json.RawMessage `json:"arguments"`
	}
	if json.Unmarshal(req.Params.Arguments, &input) != nil {
		return upstreamToolError(failure("INVALID_ARGUMENTS", "expected server, tool and an arguments object", 2))
	}
	args, err := ParseArguments(bytes.NewReader(input.Arguments))
	if err != nil {
		return upstreamToolError(err)
	}
	resolved, err := g.resolveTool(input.toolSelector)
	if err != nil {
		return upstreamToolError(err)
	}
	conn, err := g.provider.Acquire(ctx, resolved)
	if err != nil {
		return upstreamToolError(err)
	}
	defer conn.Close()
	raw, err := conn.Call(ctx, input.Tool, args)
	if err != nil && upstreamError(err).Code != "TOOL_ERROR" {
		return upstreamToolError(err)
	}
	var result mcp.CallToolResult
	var payload struct {
		StructuredContent json.RawMessage `json:"structuredContent"`
	}
	if json.Unmarshal(raw, &result) != nil || json.Unmarshal(raw, &payload) != nil {
		return upstreamToolError(failure("INVALID_RESULT", "cannot decode upstream tool result", 3))
	}
	if len(payload.StructuredContent) > 0 {
		result.StructuredContent = payload.StructuredContent
	}
	return &result, nil
}

func upstreamToolError(err error) (*mcp.CallToolResult, error) {
	result := &mcp.CallToolResult{}
	result.SetError(upstreamError(err))
	return result, nil
}

func upstreamError(err error) *Error {
	var typed *Error
	if errors.As(err, &typed) {
		return typed
	}
	return failure("SERVER_FAILED", "upstream operation failed", 3)
}
