//go:build !windows

package process

import (
	"context"
	"os/exec"
)

func foregroundCommand(ctx context.Context, executable string, args []string) (*exec.Cmd, error) {
	return exec.CommandContext(ctx, executable, args...), nil
}
