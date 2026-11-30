package application

import (
	"fmt"
	"io"
	"os/exec"

	"tavi/internal/i18n"
	"tavi/internal/process"
)

type Request struct {
	Tool   string
	Args   []string
	DryRun bool
}

// Tool prepares a process; each adapter owns its configuration and validation.
type Tool struct {
	Prepare func([]string) (*exec.Cmd, error)
}

type Runner struct {
	Tools   map[string]Tool
	Output  io.Writer
	Execute func(*exec.Cmd) error
}

func (r Runner) Run(request Request) error {
	tool, ok := r.Tools[request.Tool]
	if !ok {
		return i18n.Errorf("unknown tool: %s", request.Tool)
	}
	command, err := tool.Prepare(request.Args)
	if err != nil {
		return err
	}
	if request.DryRun {
		_, err = fmt.Fprintln(r.Output, process.Render(command))
		return err
	}
	return r.Execute(command)
}
