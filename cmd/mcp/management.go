package mcpcli

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"tavi/internal/i18n"
	"tavi/internal/mcpclient"
)

func addManagement(root *cobra.Command, o *options) {
	for _, action := range []string{"status", "stop"} {
		var id string
		var all bool
		cmd := &cobra.Command{Use: action + " [server]", Args: count(0, 1)}
		if action == "status" {
			cmd.Short = "Inspect existing workers without starting a server"
		} else {
			cmd.Short = "Stop workers and cancel their active requests"
		}
		cmd.Flags().StringVar(&id, "id", "", "Select one exact worker ID")
		cmd.Flags().BoolVar(&all, "all-projects", false, "Include workers from every project in this runtime directory")
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			if id != "" && len(args) > 0 {
				return invalid("--id and server name are mutually exclusive")
			}
			if o.direct {
				return invalid("worker management does not support --no-daemon")
			}
			cwd, err := os.Getwd()
			if err != nil {
				return err
			}
			cwd, err = filepath.EvalSymlinks(cwd)
			if err != nil {
				return err
			}
			q := mcpclient.Selector{Project: mcpclient.ProjectRoot(cwd), ID: id, AllProjects: all}
			if len(args) > 0 {
				q.Name = args[0]
			}
			// Inspection must work even when a configuration has been deleted or broken.
			// An explicit path filters metadata; automatic config discovery is not used.
			if o.config != "" {
				q.ConfigPath, err = filepath.Abs(o.config)
				if err != nil {
					return err
				}
				if canonical, e := filepath.EvalSymlinks(q.ConfigPath); e == nil {
					q.ConfigPath = canonical
				}
			}
			p, err := mcpclient.NewProvider()
			if err != nil {
				return err
			}
			ctx, cancel := context.WithTimeout(cmd.Context(), o.timeout)
			defer cancel()
			if action == "status" {
				states, err := p.Inspect(ctx, q)
				if o.json {
					if e := writeJSON(cmd.OutOrStdout(), states); e != nil {
						return e
					}
				} else {
					if len(states) == 0 {
						fmt.Fprintln(cmd.OutOrStdout(), i18n.FromContext(cmd.Root().Context()).Text("No matching workers"))
					}
					for _, state := range states {
						printState(cmd, state)
					}
				}
				return err
			}
			results, err := p.Stop(ctx, q)
			if o.json {
				if e := writeJSON(cmd.OutOrStdout(), results); e != nil {
					return e
				}
			} else {
				if len(results) == 0 {
					fmt.Fprintln(cmd.OutOrStdout(), i18n.FromContext(cmd.Root().Context()).Text("No matching workers"))
				}
				for _, result := range results {
					printOperation(cmd, result)
				}
			}
			return err
		}
		root.AddCommand(cmd)
	}
	for _, action := range []string{"start", "restart"} {
		var cancelActive bool
		var drain time.Duration
		cmd := &cobra.Command{Use: action + " <server>", Args: count(1, 1)}
		if action == "start" {
			cmd.Short = "Establish or reuse a worker connection without calling tools"
		} else {
			cmd.Short = "Replace the selected connection after active requests finish"
			cmd.Flags().BoolVar(&cancelActive, "cancel-active", false, "Cancel active requests instead of waiting for them")
			cmd.Flags().DurationVar(&drain, "drain-timeout", 30*time.Second, "Maximum wait for active requests; preserve connection on timeout")
		}
		cmd.RunE = func(cmd *cobra.Command, args []string) error {
			if o.direct {
				return invalid("start/restart require background workers; remove --no-daemon")
			}
			if action == "restart" && drain <= 0 {
				return invalid("drain-timeout must be positive")
			}
			cfg, p, err := o.load()
			if err != nil {
				return err
			}
			r, err := o.resolve(cfg, args[0])
			if err != nil {
				return err
			}
			p.DrainTimeout = drain
			ctx, cancel := context.WithTimeout(cmd.Context(), o.timeout)
			defer cancel()
			var result mcpclient.OperationResult
			if action == "start" {
				result, err = p.Start(ctx, r)
			} else {
				result, err = p.Restart(ctx, r, cancelActive)
			}
			if o.json {
				if e := writeJSON(cmd.OutOrStdout(), result); e != nil {
					return e
				}
			} else {
				printOperation(cmd, result)
			}
			return err
		}
		root.AddCommand(cmd)
	}
}

func printState(cmd *cobra.Command, s mcpclient.State) {
	t := i18n.FromContext(cmd.Root().Context())
	expires := t.Text("none")
	if s.ExpiresAt != nil {
		expires = s.ExpiresAt.Format(time.RFC3339)
	}
	last := t.Text("unknown")
	if !s.LastActivity.IsZero() {
		last = s.LastActivity.Format(time.RFC3339)
	}
	fmt.Fprintf(cmd.OutOrStdout(), t.Text("%s id=%s pid=%d health=%s active=%d uptime=%s\n  project=%s\n  config=%s\n  cwd=%s transport=%s\n  last_activity=%s idle_timeout=%s expires_at=%s\n"), s.Name, s.ID, s.PID, t.Text(s.Health), s.Active, (time.Duration(s.UptimeSeconds) * time.Second).String(), s.Project, s.ConfigPath, s.Cwd, s.Transport, last, s.IdleTimeout, expires)
}

func printOperation(cmd *cobra.Command, r mcpclient.OperationResult) {
	t := i18n.FromContext(cmd.Root().Context())
	label := strings.ReplaceAll(r.Result, "_", " ")
	if len(label) > 0 {
		label = strings.ToUpper(label[:1]) + label[1:]
	}
	fmt.Fprintf(cmd.OutOrStdout(), "%s %s id=%s pid=%d\n", t.Text(label), r.State.Name, r.State.ID, r.State.PID)
	if r.Error != nil {
		fmt.Fprintln(cmd.OutOrStdout(), "  "+t.ErrorText(r.Error))
	}
}
