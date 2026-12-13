package process

import (
	"context"
	"os/exec"
	"path/filepath"

	"tavi/internal/i18n"
)

func ForegroundCommand(ctx context.Context, dir, executable string, args []string) (*exec.Cmd, string, error) {
	if filepath.Base(executable) != executable && !filepath.IsAbs(executable) {
		executable = filepath.Join(dir, executable)
	}
	path, err := exec.LookPath(executable)
	if err != nil {
		return nil, "", i18n.Errorf("resolve executable %q: %w", executable, err)
	}
	command, err := foregroundCommand(ctx, path, args)
	if err != nil {
		return nil, "", err
	}
	command.Dir = dir
	return command, path, nil
}
