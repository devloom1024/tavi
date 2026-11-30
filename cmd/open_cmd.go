package cmd

import (
	"fmt"

	"github.com/spf13/cobra"

	"tavi/internal/i18n"
	"tavi/internal/tools/editor"
)

func newOpenCommand() *cobra.Command {
	var executable string
	command := &cobra.Command{
		Use:           "open <vscode|idea> [directory]",
		Short:         "Open a directory in VS Code or IntelliJ IDEA",
		Args:          cobra.RangeArgs(1, 2),
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("exe") && executable == "" {
				return i18n.Errorf("--exe requires an executable path")
			}
			directory := "."
			if len(args) == 2 {
				directory = args[1]
			}
			return editor.Open(cmd.Context(), args[0], directory, executable, cmd.ErrOrStderr())
		},
	}
	command.Flags().StringVar(&executable, "exe", "", "Override the editor executable for this launch")
	var savedExecutable string
	configure := &cobra.Command{
		Use:   "config <vscode|idea>",
		Short: "Save an explicit or automatically discovered editor executable",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if cmd.Flags().Changed("exe") && savedExecutable == "" {
				return i18n.Errorf("--exe requires an executable path")
			}
			path, err := editor.Save(args[0], savedExecutable)
			if err != nil {
				return err
			}
			_, err = fmt.Fprintln(cmd.OutOrStdout(), path)
			return err
		},
	}
	configure.Flags().StringVar(&savedExecutable, "exe", "", "Executable to save (defaults to automatic discovery)")
	command.AddCommand(configure)
	command.CompletionOptions.DisableDefaultCmd = true
	return command
}
