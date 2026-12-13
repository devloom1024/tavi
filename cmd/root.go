package cmd

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	mcpcli "tavi/cmd/mcp"
	"tavi/internal/application"
	"tavi/internal/i18n"
	"tavi/internal/logging"
	"tavi/internal/sshclient"
)

func NewRootCmd() *cobra.Command {
	var dryRun bool
	root := &cobra.Command{
		Use:          "tavi",
		Short:        "Command-line tools for agents",
		Long:         "tavi is a command-line toolkit for agents. It calls MCP tools, runs Maven with a selected Java toolchain, and opens directories in editors.",
		Example:      "  tavi mvn clean test\n  tavi --dry-run mvn clean test\n  tavi config mvn\n  tavi mcp info\n  tavi open idea .\n  tavi toolchain info",
		SilenceUsage: true, SilenceErrors: true, TraverseChildren: true,
		Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error { return c.Help() },
	}
	root.CompletionOptions.DisableDefaultCmd = true
	worker := &cobra.Command{Use: "__ssh_worker", Hidden: true, Args: cobra.NoArgs, RunE: func(c *cobra.Command, _ []string) error { return sshclient.RunWorker(c.Context(), c.InOrStdin()) }}
	root.AddCommand(worker)
	brokerRuntime := ""
	broker := &cobra.Command{Use: "__ssh_broker", Hidden: true, Args: cobra.NoArgs,
		RunE: func(c *cobra.Command, _ []string) error {
			if brokerRuntime == "" {
				brokerRuntime = os.Getenv("TAVI_SSH_RUNTIME_DIR")
				if brokerRuntime == "" {
					brokerRuntime = filepath.Join(os.TempDir(), "tavi-ssh")
				}
			}
			return sshclient.RunCredentialBroker(c.Context(), brokerRuntime, sshclient.SystemKeychain{}, c.InOrStdin())
		},
	}
	broker.Flags().StringVar(&brokerRuntime, "runtime", "", "SSH runtime directory")
	root.AddCommand(broker)
	root.AddCommand(newLogsCommand())
	mvn := newMavenCommand(&dryRun)
	root.Flags().BoolVar(&dryRun, "dry-run", false, "Preview Maven execution; use before mvn")
	checkRootFlags := func(c *cobra.Command, _ []string) error {
		for parent := c.Parent(); parent != nil; parent = parent.Parent() {
			if help, _ := parent.Flags().GetBool("help"); help {
				return pflag.ErrHelp
			}
		}
		if root.Flags().Changed("dry-run") && c != mvn {
			return i18n.Errorf("--dry-run 仅用于 tavi --dry-run mvn <Maven 参数...>")
		}
		return nil
	}
	root.PersistentPreRunE = checkRootFlags
	mcp := mcpcli.NewCommand()
	validateMCP := mcp.PersistentPreRunE
	mcp.PersistentPreRunE = func(c *cobra.Command, args []string) error {
		if err := checkRootFlags(c, args); err != nil {
			return err
		}
		return validateMCP(c, args)
	}
	registerModules(root,
		commandModule{command: mvn, config: newMavenConfigQuery()},
		commandModule{command: newRunCommand()},
		commandModule{command: mcp, config: &configQuery{command: mcpcli.NewConfigCommand(), summary: mcpcli.ConfigSummary}},
		commandModule{command: mcpcli.NewServerCommand()},
		newOpenModule(),
		newToolchainModule(),
		commandModule{command: newSSHCommand()},
		commandModule{command: newUpdateCommand()},
		commandModule{command: &cobra.Command{
			Use: "version", Short: "Print tavi version", Args: cobra.NoArgs,
			RunE: func(c *cobra.Command, _ []string) error { return handleVersion(c) },
		}},
	)
	for _, group := range root.Commands() {
		if group.HasSubCommands() {
			addGroupHelp(group)
		}
	}
	addGroupHelp(root)
	initializeHelpFlags(root)
	t := i18n.Detect()
	applyLocalization(root, t)
	root.Long += "\n\n" + t.Text("Set TAVI_LANG=zh-CN or TAVI_LANG=en to override the display language.")
	return root
}

func newMavenCommand(dryRun *bool) *cobra.Command {
	return &cobra.Command{
		Use:                "mvn [Maven arguments...]",
		Short:              "Run Maven with the selected JDK and Maven installation",
		Long:               "Run Maven with the shared toolchain and Maven execution settings.\nAll arguments after mvn are passed unchanged to Maven, including --help.\nUse tavi --dry-run mvn <arguments...> to preview execution.",
		Example:            "  tavi mvn clean install\n  tavi mvn -pl module -am test\n  tavi --dry-run mvn clean test",
		DisableFlagParsing: true,
		RunE: func(c *cobra.Command, args []string) error {
			return runTool(c, application.Request{Tool: "mvn", Args: append([]string(nil), args...), DryRun: *dryRun})
		},
	}
}

func initializeHelpFlags(command *cobra.Command) {
	command.InitDefaultHelpFlag()
	for _, child := range command.Commands() {
		initializeHelpFlags(child)
	}
}

func addGroupHelp(group *cobra.Command) {
	help := &cobra.Command{Use: "help [command...]", Short: "Help about a command in this group",
		RunE: func(_ *cobra.Command, args []string) error {
			target, rest, err := group.Find(args)
			if err != nil {
				return err
			}
			if len(rest) > 0 {
				return i18n.Errorf("unknown help topic %q for %s", rest, group.CommandPath())
			}
			target.InitDefaultHelpFlag()
			return target.Help()
		},
	}
	if group.Parent() == nil {
		help.Short = "Help about any command"
		group.SetHelpCommand(help)
	} else {
		group.AddCommand(help)
	}
}

// Execute is the CLI boundary. Discovery is used only to retain MCP diagnostics
// when parsing fails before a leaf command executes.
func Execute(ctx context.Context, args []string, in io.Reader, out, diagnostics io.Writer) error {
	root := NewRootCmd()
	t := i18n.FromContext(root.Context())
	root.SetContext(i18n.WithTranslator(ctx, t))
	root.SetIn(in)
	root.SetOut(out)
	root.SetErr(diagnostics)
	root.SetArgs(args)
	selected, _, _ := root.Find(args)
	commandName := "tavi"
	if selected != nil && selected.Name() != "" {
		commandName = selected.Name()
	}
	requestID := logging.NewRequestID()
	commandCtx := logging.WithRequestID(root.Context(), requestID)
	var logger *logging.Logger
	var closeLogger func()
	if len(args) == 0 || args[0] != "logs" {
		home, homeErr := os.UserHomeDir()
		loaded := logging.LoadedConfig{Config: logging.DefaultConfig(), Source: logging.SourceDefault}
		if homeErr == nil {
			loaded, homeErr = logging.Load(home)
		}
		if homeErr != nil {
			_, _ = fmt.Fprintf(diagnostics, "warning: logging configuration unavailable: %v\n", homeErr)
			loaded.Config = logging.DefaultConfig()
		}
		if homeErr == nil || loaded.Config.Enabled {
			if opened, err := logging.Open(home, loaded.Config, "cli", commandName, requestID); err == nil {
				logger = opened
				closeLogger = func() { _ = logger.Close() }
			} else {
				_, _ = fmt.Fprintf(diagnostics, "warning: logging is unavailable: %v\n", err)
			}
		}
	}
	commandCtx = logging.WithLogger(commandCtx, logger)
	root.SetContext(commandCtx)
	if logger != nil {
		logger.Event(commandCtx, "info", "command.started", "Tavi command started", "started", map[string]any{"arguments_count": len(args)})
	}
	started := time.Now()
	_, err := root.ExecuteC()
	if logger != nil {
		status := "success"
		level := "info"
		if err != nil {
			status = "failed"
			level = "error"
		}
		attrs := map[string]any{"duration_ms": time.Since(started).Milliseconds()}
		if err != nil {
			attrs["error"] = logging.ErrorDetails(err)
		}
		logger.Event(commandCtx, level, "command.finished", "Tavi command finished", status, attrs)
		closeLogger()
	}
	return t.Error(mcpcli.FormatError(selected, err))
}
