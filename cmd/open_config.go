package cmd

import (
	"github.com/spf13/cobra"

	"tavi/internal/configview"
	"tavi/internal/tools/editor"
)

func newOpenModule() commandModule {
	query := &cobra.Command{
		Use: "open [vscode|idea]", Short: "Show editor launcher configuration",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			var name string
			if len(args) == 1 {
				name = args[0]
			}
			report, err := editor.Inspect(name, true)
			return writeConfigReport(cmd, "open", report, err)
		},
	}
	return commandModule{
		command: newOpenCommand(),
		config: &configQuery{
			command: query,
			summary: func() (configview.Report, error) { return editor.Inspect("", false) },
		},
	}
}
