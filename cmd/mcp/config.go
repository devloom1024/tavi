package mcpcli

import (
	"os"

	"github.com/spf13/cobra"

	"tavi/internal/configview"
	"tavi/internal/i18n"
	"tavi/internal/mcpclient"
)

func NewConfigCommand() *cobra.Command {
	var explicit string
	command := &cobra.Command{
		Use: "mcp [server]", Short: "Show MCP configuration without connecting",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var name string
			if len(args) == 1 {
				name = args[0]
			}
			report, err := inspect(explicit, name, true)
			t := i18n.FromContext(cmd.Root().Context())
			if outputErr := configview.Write(cmd.OutOrStdout(), cmd.ErrOrStderr(), t, "mcp", report); outputErr != nil {
				return outputErr
			}
			return err
		},
	}
	command.Flags().StringVarP(&explicit, "config", "c", "", "MCP JSON configuration path")
	return command
}

func ConfigSummary() (configview.Report, error) {
	return inspect("", "", false)
}

func inspect(explicit, name string, detail bool) (configview.Report, error) {
	dir, err := os.Getwd()
	if err != nil {
		return configview.Report{}, err
	}
	userDir, err := os.UserHomeDir()
	if err != nil {
		return configview.Report{}, err
	}
	return mcpclient.InspectConfig(explicit, dir, userDir, name, detail)
}
