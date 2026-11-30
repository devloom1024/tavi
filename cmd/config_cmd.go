package cmd

import (
	"github.com/spf13/cobra"

	"tavi/internal/configview"
	"tavi/internal/i18n"
)

type commandModule struct {
	command *cobra.Command
	config  *configQuery
}

type configQuery struct {
	command *cobra.Command
	summary func() (configview.Report, error)
}

func registerModules(root *cobra.Command, modules ...commandModule) {
	command := &cobra.Command{
		Use:   "config",
		Short: "Show configuration files and resolved settings",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var result error
			for _, module := range modules {
				if module.config == nil {
					continue
				}
				report, err := module.config.summary()
				if err != nil {
					report.Warn(err)
					result = i18n.Errorf("some configuration could not be read")
				}
				if err := configview.Write(cmd.OutOrStdout(), cmd.ErrOrStderr(), commandTranslator(cmd), module.command.Name(), report); err != nil {
					return err
				}
			}
			return result
		},
	}
	for _, module := range modules {
		root.AddCommand(module.command)
		if module.config != nil {
			command.AddCommand(module.config.command)
		}
	}
	root.AddCommand(command)
}

func writeConfigReport(cmd *cobra.Command, name string, report configview.Report, queryErr error) error {
	err := configview.Write(cmd.OutOrStdout(), cmd.ErrOrStderr(), commandTranslator(cmd), name, report)
	if err != nil {
		return err
	}
	return queryErr
}

func newConfigQuery(name, description string, inspect func(bool) (configview.Report, error)) *configQuery {
	return &configQuery{
		command: &cobra.Command{
			Use: name, Short: description, Args: cobra.NoArgs,
			RunE: func(cmd *cobra.Command, _ []string) error {
				report, err := inspect(true)
				return writeConfigReport(cmd, name, report, err)
			},
		},
		summary: func() (configview.Report, error) { return inspect(false) },
	}
}
