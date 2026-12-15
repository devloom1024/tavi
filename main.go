package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"tavi/cmd"
	"tavi/internal/logging"
	"tavi/internal/mcpclient"
	"tavi/internal/runproc"
)

var version = "dev"

func main() {
	if len(os.Args) > 1 && os.Args[1] == "__run_worker" {
		started := time.Now()
		var logger *logging.Logger
		if home, err := os.UserHomeDir(); err == nil {
			loaded, loadErr := logging.Load(home)
			if loadErr == nil {
				logger, _ = logging.Open(home, loaded.Config, "run-worker", "__run_worker", os.Getenv("TAVI_REQUEST_ID"))
			}
		}
		if logger != nil {
			logger.Event(context.Background(), "info", "process.started", "Run worker started", "started", nil)
			defer logger.Close()
		}
		err := runproc.RunWorker(context.Background(), os.Stdin)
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
			logger.Event(context.Background(), level, "process.finished", "Run worker finished", status, attrs)
		}
		if err != nil {
			os.Exit(exitCodeForError(err))
		}
		return
	}
	if len(os.Args) > 1 && os.Args[1] == "__mcp_worker" {
		started := time.Now()
		var logger *logging.Logger
		if home, err := os.UserHomeDir(); err == nil {
			loaded, loadErr := logging.Load(home)
			if loadErr == nil {
				logger, _ = logging.Open(home, loaded.Config, "mcp-worker", "__mcp_worker", os.Getenv("TAVI_REQUEST_ID"))
			}
		}
		if logger != nil {
			logger.Event(context.Background(), "info", "process.started", "MCP worker started", "started", nil)
			defer logger.Close()
		}
		err := mcpclient.RunWorker(os.Stdin)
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
			logger.Event(context.Background(), level, "process.finished", "MCP worker finished", status, attrs)
		}
		if err != nil {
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
