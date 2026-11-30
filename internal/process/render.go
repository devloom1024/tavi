package process

import (
	"os/exec"
	"strings"
)

// Render is a readable preview, not a command intended for shell evaluation.
func Render(cmd *exec.Cmd) string {
	return strings.Join(append([]string{cmd.Path}, cmd.Args[1:]...), " ")
}
