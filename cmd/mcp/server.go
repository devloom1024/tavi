package mcpcli

import (
	"os"

	"github.com/spf13/cobra"

	"tavi/internal/mcpclient"
)

func NewServerCommand() *cobra.Command {
	var configPath string
	root := &cobra.Command{
		Use: "mcp-server", Short: "Run and configure MCP server profiles", Args: count(0, 0),
		RunE: func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	root.PersistentFlags().StringVarP(&configPath, "config", "c", "", "MCP JSON configuration path")
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return invalid(err.Error()) })
	var transport mcpclient.ServerTransport
	run := &cobra.Command{
		Use:   "run <profile>",
		Short: "Run an MCP server profile",
		Args:  count(1, 1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if transport.Type != "streamable-http" && (cmd.Flags().Changed("listen") || cmd.Flags().Changed("token-env")) {
				return invalid("--listen and --token-env require --transport streamable-http")
			}
			cfg, home, err := loadServerConfig(configPath)
			if err != nil {
				return err
			}
			return mcpclient.ServeProfile(cmd.Context(), cfg, home, args[0], transport, cmd.InOrStdin(), cmd.OutOrStdout())
		},
	}
	run.Flags().StringVar(&transport.Type, "transport", "", "MCP transport (stdio or streamable-http)")
	run.Flags().StringVar(&transport.Listen, "listen", "", "HTTP listen address (default 127.0.0.1:8765)")
	run.Flags().StringVar(&transport.TokenEnv, "token-env", "", "Environment variable containing the HTTP bearer token")
	_ = run.MarkFlagRequired("transport")
	root.AddCommand(run)
	addSkills(root, &configPath)
	return root
}

func loadServerConfig(explicit string) (*mcpclient.Config, string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return nil, "", err
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, "", err
	}
	cfg, err := mcpclient.LoadConfig(explicit, dir, home)
	return cfg, home, err
}
