package process

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"tavi/internal/i18n"
)

func foregroundCommand(ctx context.Context, executable string, args []string) (*exec.Cmd, error) {
	switch strings.ToLower(filepath.Ext(executable)) {
	case ".bat", ".cmd":
	default:
		return exec.CommandContext(ctx, executable, args...), nil
	}
	// cmd.exe is required for Windows batch launchers such as pnpm.cmd.
	quoted := make([]string, 0, len(args)+1)
	for _, arg := range append([]string{executable}, args...) {
		if strings.ContainsAny(arg, "\"%\r\n\x00") {
			return nil, i18n.Errorf("Windows batch launch does not support quotes, percent signs or line breaks in arguments")
		}
		quoted = append(quoted, `"`+arg+`"`)
	}
	shell := filepath.Join(os.Getenv("SystemRoot"), "System32", "cmd.exe")
	command := exec.CommandContext(ctx, shell)
	command.SysProcAttr = &syscall.SysProcAttr{CmdLine: syscall.EscapeArg(shell) + ` /d /v:off /s /c "` + strings.Join(quoted, " ") + `"`}
	return command, nil
}
