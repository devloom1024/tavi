package cmd

import (
	"os/exec"
	"time"

	"github.com/spf13/cobra"

	"tavi/internal/application"
	"tavi/internal/logging"
)

func runTool(cmd *cobra.Command, request application.Request) error {
	logger := logging.FromContext(cmd.Context())
	if logger != nil {
		logger = logger.WithComponent(request.Tool)
		logger.Event(cmd.Context(), "info", "process.started", "Tool process started", "started", map[string]any{"arguments_count": len(request.Args), "dry_run": request.DryRun})
	}
	started := time.Now()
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
	err := runner.Run(request)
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
		logger.Event(cmd.Context(), level, "process.finished", "Tool process finished", status, attrs)
	}
	return err
}
