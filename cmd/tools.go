package cmd

import (
	"os/exec"

	"github.com/spf13/cobra"

	"tavi/internal/application"
)

func runTool(cmd *cobra.Command, request application.Request) error {
	runner := application.Runner{
		Tools: map[string]application.Tool{
			"mvn": {Prepare: func(args []string) (*exec.Cmd, error) {
				_, resolved, err := resolveCommandConfig()
				if err != nil {
					return nil, err
				}
				if err := deps.validateResolved(resolved); err != nil {
					return nil, err
				}
				return deps.buildCommand(resolved, args)
			}},
		},
		Output:  cmd.OutOrStdout(),
		Execute: deps.executeCommand,
	}
	return runner.Run(request)
}
