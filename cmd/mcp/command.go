// Package mcpcli implements the MCP client command group independently of Maven.
package mcpcli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"

	"tavi/internal/i18n"
	"tavi/internal/mcpclient"
)

type options struct {
	config                  string
	json                    bool
	direct                  bool
	idle                    string
	timeout, connect, start time.Duration
	concurrency             int
}
type serverView struct {
	Server       string    `json:"server"`
	Transport    string    `json:"transport"`
	Tools        []summary `json:"tools"`
	Instructions string    `json:"instructions,omitempty"`
	Catalog      string    `json:"catalog,omitempty"`
}
type summary struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}
type serverError struct {
	Server string           `json:"server"`
	Error  *mcpclient.Error `json:"error"`
}
type discovery struct {
	Servers []serverView  `json:"servers"`
	Errors  []serverError `json:"errors"`
}

func invalid(message string) error {
	return &mcpclient.Error{Code: "INVALID_COMMAND", Message: message, Exit: 2}
}
func count(min, max int) cobra.PositionalArgs {
	return func(_ *cobra.Command, args []string) error {
		if len(args) < min || len(args) > max {
			return invalid(fmt.Sprintf("expected %d..%d arguments", min, max))
		}
		return nil
	}
}
func NewCommand() *cobra.Command {
	var o options
	root := &cobra.Command{Use: "mcp", Short: "Discover and call MCP server tools", SilenceErrors: true, SilenceUsage: true, Args: count(0, 0)}
	root.SetFlagErrorFunc(func(_ *cobra.Command, e error) error { return invalid(e.Error()) })
	f := root.PersistentFlags()
	f.StringVarP(&o.config, "config", "c", "", "MCP JSON configuration path")
	f.BoolVar(&o.json, "json", false, "Output structured JSON")
	f.BoolVar(&o.direct, "no-daemon", false, "Use a fresh connection and close it afterwards")
	f.StringVar(&o.idle, "idle-timeout", "", "Worker idle duration, e.g. 60s; 0 disables expiry")
	f.DurationVar(&o.timeout, "timeout", 120*time.Second, "Tool/list/stdin and management operation timeout")
	f.DurationVar(&o.connect, "connect-timeout", 30*time.Second, "MCP connection timeout")
	f.DurationVar(&o.start, "start-timeout", 45*time.Second, "Worker startup timeout")
	f.IntVar(&o.concurrency, "concurrency", 5, "Maximum parallel server discovery connections")
	root.PersistentPreRunE = func(cmd *cobra.Command, _ []string) error {
		if o.timeout <= 0 || o.connect <= 0 || o.start <= 0 || o.concurrency < 1 || o.concurrency > 64 {
			return invalid("timeouts must be positive; concurrency must be between 1 and 64")
		}
		if o.idle != "" {
			d, e := time.ParseDuration(o.idle)
			if e != nil || d < 0 {
				return invalid("idle-timeout must be a nonnegative duration")
			}
		}
		return nil
	}
	discover := func(cmd *cobra.Command, args []string) error { return o.discover(cmd, args, "", false) }
	root.RunE = discover
	info := &cobra.Command{Use: "info [server] [tool]", Short: "List tools or inspect a tool schema", Args: count(0, 2), RunE: discover}
	var grepServer string
	var cached bool
	grep := &cobra.Command{Use: "grep <pattern>", Short: "Search server/tool names (* and ?)", Args: count(1, 1), RunE: func(c *cobra.Command, a []string) error {
		var servers []string
		if grepServer != "" {
			servers = []string{grepServer}
		}
		return o.discover(c, servers, a[0], cached)
	}}
	grep.Flags().StringVar(&grepServer, "server", "", "Search only the selected server")
	grep.Flags().BoolVar(&cached, "cached", false, "Read local tool catalogs without connecting")
	var argsFile string
	request := &cobra.Command{Use: "request <server> <method> [json]", Short: "Send an MCP request; output the result as JSON", Args: count(2, 3), RunE: func(c *cobra.Command, a []string) error {
		if len(a) == 3 && argsFile != "" {
			return invalid("inline JSON and --args-file are mutually exclusive")
		}
		var reader io.Reader = c.InOrStdin()
		if len(a) == 3 {
			reader = strings.NewReader(a[2])
		} else if argsFile != "" {
			file, e := os.Open(argsFile)
			if e != nil {
				return invalid("cannot open arguments file")
			}
			defer file.Close()
			reader = file
		} else if file, ok := reader.(*os.File); ok && (isatty.IsTerminal(file.Fd()) || isatty.IsCygwinTerminal(file.Fd())) {
			reader = strings.NewReader("{}")
		}
		readCtx, cancel := context.WithTimeout(c.Context(), o.timeout)
		type inputResult struct {
			data json.RawMessage
			err  error
		}
		done := make(chan inputResult, 1)
		go func() { b, e := mcpclient.ParseArguments(reader); done <- inputResult{b, e} }()
		var parsed inputResult
		select {
		case parsed = <-done:
			cancel()
		case <-readCtx.Done():
			e := mcpclient.ContextError(readCtx, false)
			cancel()
			return e
		}
		if parsed.err != nil {
			return parsed.err
		}
		cfg, p, e := o.load()
		if e != nil {
			return e
		}
		r, e := o.resolve(cfg, a[0])
		if e != nil {
			return e
		}
		connection, e := p.Acquire(c.Context(), r)
		if e != nil {
			return e
		}
		defer connection.Close()
		requestCtx, finish := context.WithTimeout(c.Context(), o.timeout)
		defer finish()
		result, e := connection.Request(requestCtx, a[1], parsed.data)
		if len(result) > 0 {
			if outputErr := writeJSON(c.OutOrStdout(), result); outputErr != nil {
				return outputErr
			}
		}
		return e
	}}
	request.Flags().StringVar(&argsFile, "args-file", "", "Read JSON arguments from a file")
	root.AddCommand(info, grep, request)
	addManagement(root, &o)
	addAuth(root, &o)
	root.CompletionOptions.DisableDefaultCmd = true
	return root
}

// FormatError retains MCP's exit codes and optional JSON diagnostics.
func FormatError(cmd *cobra.Command, err error) error {
	if err == nil {
		return nil
	}
	selected := cmd
	for cmd != nil && ((cmd.Name() != "mcp" && cmd.Name() != "mcp-server") || cmd.Parent() != cmd.Root()) {
		cmd = cmd.Parent()
	}
	if cmd == nil {
		return err
	}
	jsonOutput, _ := cmd.PersistentFlags().GetBool("json")
	if cmd.Name() == "mcp-server" {
		jsonOutput, _ = selected.Flags().GetBool("json")
	}
	var typed *mcpclient.Error
	if !errors.As(err, &typed) {
		if cmd.Root().Context().Err() != nil {
			err = mcpclient.ContextError(cmd.Root().Context(), false)
			_ = errors.As(err, &typed)
		} else {
			typed = &mcpclient.Error{Code: "INVALID_COMMAND", Message: err.Error(), Exit: 2}
		}
	}
	if jsonOutput {
		return jsonDiagnostic{typed}
	}
	return typed
}
func writeJSON(w io.Writer, v any) error {
	e := json.NewEncoder(w)
	e.SetIndent("", "  ")
	if err := e.Encode(v); err != nil {
		return &mcpclient.Error{Code: "OUTPUT_FAILED", Message: "cannot write command output", Exit: 1}
	}
	return nil
}

type jsonDiagnostic struct{ error *mcpclient.Error }

func (e jsonDiagnostic) Error() string     { data, _ := json.Marshal(e.error); return string(data) }
func (e jsonDiagnostic) ExitCode() int     { return e.error.Exit }
func (e jsonDiagnostic) PreserveLanguage() {}

func (o options) loadConfig() (*mcpclient.Config, error) {
	dir, e := os.Getwd()
	if e != nil {
		return nil, e
	}
	home, e := os.UserHomeDir()
	if e != nil {
		return nil, e
	}
	return mcpclient.LoadConfig(o.config, dir, home)
}

func (o options) load() (*mcpclient.Config, mcpclient.Provider, error) {
	cfg, e := o.loadConfig()
	if e != nil {
		return nil, mcpclient.Provider{}, e
	}
	p, e := mcpclient.NewProvider()
	p.Direct = o.direct
	p.ConnectTimeout = o.connect
	p.StartTimeout = o.start
	return cfg, p, e
}
func (o options) resolve(c *mcpclient.Config, name string) (mcpclient.Resolved, error) {
	r, e := c.Resolve(name)
	if e == nil && o.idle != "" {
		r.Idle, _ = time.ParseDuration(o.idle)
	}
	return r, e
}
func (o options) discover(cmd *cobra.Command, args []string, pattern string, cached bool) error {
	var cfg *mcpclient.Config
	var p mcpclient.Provider
	var e error
	if cached {
		cfg, e = o.loadConfig()
		p.Binary, _ = os.Executable()
	} else {
		cfg, p, e = o.load()
	}
	if e != nil {
		return e
	}
	names := cfg.Names()
	if len(args) > 0 {
		names = []string{args[0]}
	}
	if len(args) == 2 {
		r, e := o.resolve(cfg, args[0])
		if e != nil {
			return e
		}
		list, _ := mcpclient.CachedTools(r, p.Binary)
		tool, found := list.Find(args[1])
		if !found {
			list, e = o.listTools(cmd.Context(), p, r)
			if e != nil {
				return e
			}
			tool, found = list.Find(args[1])
		}
		if found {
			return writeJSON(cmd.OutOrStdout(), struct {
				Server string          `json:"server"`
				Tool   json.RawMessage `json:"tool"`
			}{args[0], tool.Definition})
		}
		return &mcpclient.Error{Code: "TOOL_NOT_FOUND", Message: "tool is not available in the selected server", Exit: 2}
	}
	output := discovery{Servers: []serverView{}, Errors: []serverError{}}
	var mu sync.Mutex
	var wg sync.WaitGroup
	limit := make(chan struct{}, o.concurrency)
	for _, name := range names {
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			select {
			case limit <- struct{}{}:
			case <-cmd.Context().Done():
				return
			}
			defer func() { <-limit }()
			view := serverView{Server: name, Tools: []summary{}}
			r, e := o.resolve(cfg, name)
			if e == nil {
				view.Transport = "stdio"
				if r.Server.URL != "" {
					view.Transport = "http"
				}
				var list mcpclient.ToolList
				if cached {
					list, view.Catalog = mcpclient.CachedTools(r, p.Binary)
				} else {
					list, e = o.listTools(cmd.Context(), p, r)
				}
				if e == nil {
					if !cached {
						view.Instructions = list.Instructions
					}
					for _, tool := range list.Tools {
						if pattern == "" || mcpclient.Match(pattern, tool.Name) || mcpclient.Match(pattern, name+"/"+tool.Name) {
							view.Tools = append(view.Tools, summary{tool.Name, tool.Description})
						}
					}
				}
			}
			mu.Lock()
			defer mu.Unlock()
			if e != nil {
				var typed *mcpclient.Error
				if !errors.As(e, &typed) {
					typed = &mcpclient.Error{Code: "SERVER_FAILED", Message: "server discovery failed", Exit: 3}
				}
				output.Errors = append(output.Errors, serverError{name, typed})
			} else {
				output.Servers = append(output.Servers, view)
			}
		}(name)
	}
	wg.Wait()
	if cmd.Context().Err() != nil {
		return mcpclient.ContextError(cmd.Context(), false)
	}
	sort.Slice(output.Servers, func(i, j int) bool { return output.Servers[i].Server < output.Servers[j].Server })
	sort.Slice(output.Errors, func(i, j int) bool { return output.Errors[i].Server < output.Errors[j].Server })
	if o.json {
		if e = writeJSON(cmd.OutOrStdout(), output); e != nil {
			return e
		}
	} else {
		for _, server := range output.Servers {
			if cached && server.Catalog != "ready" {
				fmt.Fprintf(cmd.ErrOrStderr(), "%s: tool catalog %s\n", server.Server, server.Catalog)
			}
			if pattern == "" {
				fmt.Fprintln(cmd.OutOrStdout(), server.Server+" ("+server.Transport+")")
			}
			for _, tool := range server.Tools {
				fmt.Fprintf(cmd.OutOrStdout(), "  %s/%s", server.Server, tool.Name)
				if tool.Description != "" {
					fmt.Fprint(cmd.OutOrStdout(), " - "+tool.Description)
				}
				fmt.Fprintln(cmd.OutOrStdout())
			}
		}
		for _, failure := range output.Errors {
			fmt.Fprintf(cmd.ErrOrStderr(), "%s: %s\n", failure.Server, i18n.FromContext(cmd.Root().Context()).ErrorText(failure.Error))
		}
	}
	if len(output.Errors) > 0 {
		return &mcpclient.Error{Code: "DISCOVERY_INCOMPLETE", Message: "one or more servers could not be inspected", Exit: 3}
	}
	return nil
}

func (o options) listTools(ctx context.Context, p mcpclient.Provider, r mcpclient.Resolved) (mcpclient.ToolList, error) {
	conn, err := p.Acquire(ctx, r)
	if err != nil {
		return mcpclient.ToolList{}, err
	}
	defer conn.Close()
	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()
	return conn.List(ctx)
}
