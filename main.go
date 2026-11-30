package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"tavi/cmd"
	"tavi/internal/mcpclient"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "__mcp_worker" {
		if err := mcpclient.RunWorker(os.Stdin); err != nil {
			os.Exit(exitCodeForError(err))
		}
		return
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	cmd.SetBuildVersion(version)
	if err := cmd.Execute(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(exitCodeForError(err))
	}
}

type exitCoder interface {
	error
	ExitCode() int
}

func exitCodeForError(err error) int {
	if err == nil {
		return 0
	}
	var coded exitCoder
	if errors.As(err, &coded) {
		return coded.ExitCode()
	}
	return 1
}
