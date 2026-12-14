package mcpclient

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/jsonrpc"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func (d *direct) Request(ctx context.Context, method string, input json.RawMessage) (json.RawMessage, error) {
	if method == "" || strings.ContainsAny(method, " \t\r\n") || strings.HasPrefix(method, "notifications/") {
		return nil, failure("INVALID_COMMAND", "expected an MCP request method", 2)
	}
	params, err := ParseArguments(bytes.NewReader(input))
	if err != nil {
		return nil, err
	}
	session := d.session
	switch method {
	case "tools/call":
		var fields mcp.CallToolParams
		// Decode arguments separately so the original JSON number precision is preserved.
		var wire struct {
			*mcp.CallToolParams
			Arguments json.RawMessage `json:"arguments"`
		}
		wire.CallToolParams = &fields
		if json.Unmarshal(params, &wire) != nil || fields.Name == "" {
			return nil, failure("INVALID_ARGUMENTS", "tools/call requires a tool name", 2)
		}
		arguments, err := ParseArguments(bytes.NewReader(wire.Arguments))
		if err != nil {
			return nil, err
		}
		fields.Arguments = arguments
		return d.callTool(ctx, &fields)
	case "tools/list":
		return requestResult(ctx, params, func(ctx context.Context, p *mcp.ListToolsParams) (*mcp.ListToolsResult, error) {
			page, err := session.ListTools(ctx, p)
			if err == nil {
				tools := make([]*mcp.Tool, 0, len(page.Tools))
				for _, tool := range page.Tools {
					if d.resolved.Allows(tool.Name) {
						tools = append(tools, tool)
					}
				}
				filtered := *page
				filtered.Tools = tools
				page = &filtered
			}
			return page, err
		})
	case "resources/list":
		return requestResult(ctx, params, session.ListResources)
	case "resources/templates/list":
		return requestResult(ctx, params, session.ListResourceTemplates)
	case "resources/read":
		return requestResult(ctx, params, session.ReadResource)
	case "resources/subscribe":
		return emptyRequestResult(ctx, params, session.Subscribe)
	case "resources/unsubscribe":
		return emptyRequestResult(ctx, params, session.Unsubscribe)
	case "prompts/list":
		return requestResult(ctx, params, session.ListPrompts)
	case "prompts/get":
		return requestResult(ctx, params, session.GetPrompt)
	case "completion/complete":
		return requestResult(ctx, params, session.Complete)
	case "logging/setLevel":
		return emptyRequestResult(ctx, params, session.SetLoggingLevel)
	case "ping":
		return emptyRequestResult(ctx, params, session.Ping)
	case "initialize", "server/discover", "subscriptions/listen":
		return nil, failure("INVALID_COMMAND", "the MCP client manages this session method", 2)
	default:
		return d.extensionRequest(ctx, method, params)
	}
}

func requestResult[P, R any](ctx context.Context, raw json.RawMessage, call func(context.Context, *P) (R, error)) (json.RawMessage, error) {
	var params P
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if decoder.Decode(&params) != nil {
		return nil, failure("INVALID_ARGUMENTS", "invalid MCP request parameters", 2)
	}
	result, err := call(ctx, &params)
	if err != nil {
		return nil, requestError(ctx, err)
	}
	data, err := json.Marshal(result)
	if err != nil {
		return nil, failure("INVALID_RESULT", "cannot encode MCP request result", 3)
	}
	return data, nil
}

func emptyRequestResult[P any](ctx context.Context, params json.RawMessage, call func(context.Context, *P) error) (json.RawMessage, error) {
	return requestResult(ctx, params, func(ctx context.Context, p *P) (struct{}, error) {
		return struct{}{}, call(ctx, p)
	})
}

// Merge the session metadata added by the SDK into the original extension parameters.
type extensionParams struct {
	mcp.ParamsBase
	fields map[string]json.RawMessage
}

func (p *extensionParams) MarshalJSON() ([]byte, error) {
	if meta := p.GetMeta(); len(meta) > 0 {
		data, err := json.Marshal(meta)
		if err != nil {
			return nil, err
		}
		p.fields["_meta"] = data
	}
	return json.Marshal(p.fields)
}

type extensionResult struct {
	mcp.ResultBase
	raw json.RawMessage
}

func (r *extensionResult) UnmarshalJSON(data []byte) error {
	r.raw = bytes.Clone(data)
	return nil
}

func (d *direct) extensionRequest(ctx context.Context, method string, raw json.RawMessage) (json.RawMessage, error) {
	var params extensionParams
	if err := json.Unmarshal(raw, &params.fields); err != nil {
		return nil, failure("INVALID_ARGUMENTS", "invalid MCP request parameters", 2)
	}
	if meta, ok := params.fields["_meta"]; ok {
		decoder := json.NewDecoder(bytes.NewReader(meta))
		decoder.UseNumber()
		if decoder.Decode(&params.Meta) != nil {
			return nil, failure("INVALID_ARGUMENTS", "_meta must be a JSON object", 2)
		}
	}
	if _, ok := d.extensions.Load(method); !ok {
		if err := d.prepareExtension(ctx, method); err != nil {
			return nil, err
		}
	}
	result, err := mcp.CallCustomMethod[*extensionParams, *extensionResult](ctx, d.session, method, &params)
	if err != nil {
		return nil, requestError(ctx, err)
	}
	return result.raw, nil
}

func (d *direct) registerExtension(method string) error {
	if err := mcp.AddSendingCustomMethod[*extensionParams, *extensionResult](d.client, method); err != nil {
		return err
	}
	d.extensions.Store(method, struct{}{})
	return nil
}

func (d *direct) prepareExtension(ctx context.Context, method string) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for !d.sendMu.TryLock() {
		select {
		case <-ctx.Done():
			return ContextError(ctx, false)
		case <-ticker.C:
		}
	}
	defer d.sendMu.Unlock()
	if _, ok := d.extensions.Load(method); ok {
		return nil
	}
	if err := d.registerExtension(method); err != nil {
		return failure("INVALID_COMMAND", "the MCP client does not expose this session method", 2)
	}
	return nil
}

func requestError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ContextError(ctx, false)
	}
	var local *Error
	if errors.As(err, &local) {
		return local
	}
	var rpc *jsonrpc.Error
	if errors.As(err, &rpc) {
		return failure("REQUEST_FAILED", fmt.Sprintf("MCP error %d: %s", rpc.Code, rpc.Message), 3)
	}
	return failure("REQUEST_FAILED", "MCP request did not return a result", 3)
}
