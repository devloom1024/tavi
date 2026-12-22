package cmd

import (
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"tavi/internal/i18n"
	"tavi/internal/process"
	"tavi/internal/runproc"
)

var newRunManager = func(home string) *runproc.Manager {
	return runproc.NewManager(home)
}

type detachOptions struct {
	detach  bool
	name    string
	replace bool
	wait    string
	jsonOut bool
}

func (o *detachOptions) bindFlags(cmd *cobra.Command) {
	cmd.Flags().BoolVarP(&o.detach, "detach", "d", false, "Run in the background as a managed process")
	cmd.Flags().StringVar(&o.name, "name", "", "Set a custom name for the managed process")
	cmd.Flags().BoolVar(&o.replace, "replace", false, "Stop any existing managed process with the same name before starting")
	cmd.Flags().StringVar(&o.wait, "wait", "", "Wait until the managed process enters running state (default 30s)")
	if f := cmd.Flags().Lookup("wait"); f != nil {
		f.NoOptDefVal = "30s"
	}
	cmd.Flags().BoolVar(&o.jsonOut, "json", false, "Output structured JSON")
}

func (o detachOptions) validate(cmd *cobra.Command, list, dryRun bool) (runproc.StartOptions, error) {
	waitChanged := cmd.Flags().Changed("wait")
	if !o.detach {
		if o.name != "" || o.replace || waitChanged || o.jsonOut {
			return runproc.StartOptions{}, i18n.Errorf("--name, --replace, --wait and --json require --detach")
		}
		return runproc.StartOptions{}, nil
	}
	if list || dryRun {
		return runproc.StartOptions{}, i18n.Errorf("--detach cannot be combined with --list or --dry-run")
	}
	opts := runproc.StartOptions{
		Replace: o.replace,
		Wait:    waitChanged,
	}
	if waitChanged {
		d, err := time.ParseDuration(strings.TrimSpace(o.wait))
		if err != nil || d <= 0 {
			return runproc.StartOptions{}, i18n.Errorf("invalid --wait duration %q", o.wait)
		}
		opts.WaitTimeout = d
	}
	return opts, nil
}

func newRunCommand() *cobra.Command {
	group := &cobra.Command{
		Use:   "run",
		Short: "Run application entry points and manage processes",
		Args:  cobra.NoArgs,
		RunE:  func(cmd *cobra.Command, _ []string) error { return cmd.Help() },
	}
	group.AddCommand(
		newJavaRunCommand(),
		newCommandRun(),
		newRunPSCommand(),
		newRunLogsCommand(),
		newRunStopCommand(),
		newRunKillCommand(),
		newRunRestartCommand(),
		newRunPruneCommand(),
	)
	return group
}

func currentRunProjectRoot() (string, error) {
	dir, err := deps.getwd()
	if err != nil {
		return "", err
	}
	return runproc.ResolveProjectRoot(dir, deps.userHomeDir()), nil
}

func resolveRunInstance(cmd *cobra.Command, mgr *runproc.Manager, query, root string, global bool, scopeFlag string) (runproc.Instance, error) {
	inst, err := mgr.Resolve(query, root, global)
	coded, ok := err.(*runproc.CodedError)
	if !ok || coded.Code != runproc.ErrCodeNotFound || coded.Exit != 1 {
		return inst, err
	}

	t := commandTranslator(cmd)
	switch len(coded.Candidates) {
	case 0:
		coded.Message = t.Sprintf("instance %q not found", query)
	case 1:
		match := coded.Candidates[0]
		coded.Message = t.Sprintf("instance %q was not found in this project. Found a match in %q. Use tavi run %s %s or add %s to search all projects",
			query, match.ProjectRoot, cmd.Name(), match.ID, scopeFlag)
	default:
		coded.Message = t.Sprintf("instance %q was not found in this project. Found %d matches in other projects. Run tavi run ps --all --status all to check projects and IDs", query, len(coded.Candidates))
	}
	return inst, coded
}

func writeRunJSON(w io.Writer, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(w, string(data))
	return err
}

func writeStartedInstance(cmd *cobra.Command, inst runproc.Instance, jsonOut bool) error {
	if jsonOut {
		return writeRunJSON(cmd.OutOrStdout(), inst)
	}
	t := commandTranslator(cmd)
	w := cmd.OutOrStdout()
	_, err := fmt.Fprintf(w, "%s: %s (%s)\n%s: %s\n%s: %s\n%s: %s\n",
		t.Text("Started"), inst.Name, inst.ShortID,
		t.Text("Status"), inst.Status,
		t.Text("Log"), inst.LogPath,
		t.Text("Follow logs"), fmt.Sprintf("tavi run logs %s -f", inst.ShortID),
	)
	return err
}

func newRunPSCommand() *cobra.Command {
	var all, jsonOut bool
	var status string
	c := &cobra.Command{
		Use:   "ps",
		Short: "List managed processes",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			projectRoot := ""
			if !all {
				var err error
				projectRoot, err = currentRunProjectRoot()
				if err != nil {
					return err
				}
			}
			mgr := newRunManager(deps.userHomeDir())
			instances, err := mgr.List(projectRoot, all, status)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeRunJSON(cmd.OutOrStdout(), instances)
			}
			return writeInstancesTable(cmd, cmd.OutOrStdout(), instances, all)
		},
	}
	c.Flags().BoolVar(&all, "all", false, "Show managed processes across all projects")
	c.Flags().StringVar(&status, "status", "all", "Filter by status: all, running, exited")
	c.Flags().BoolVar(&jsonOut, "json", false, "Output structured JSON")
	return c
}

func writeInstancesTable(cmd *cobra.Command, out io.Writer, instances []runproc.Instance, showProject bool) error {
	t := commandTranslator(cmd)
	if len(instances) == 0 {
		_, err := fmt.Fprintln(out, t.Text("No managed processes"))
		return err
	}
	tw := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	if showProject {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			t.Text("ID"), t.Text("Name"), t.Text("Kind"), t.Text("Mode"), t.Text("Status"),
			t.Text("PID"), t.Text("Uptime"), t.Text("Exit"), t.Text("Project"))
	} else {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			t.Text("ID"), t.Text("Name"), t.Text("Kind"), t.Text("Mode"), t.Text("Status"),
			t.Text("PID"), t.Text("Uptime"), t.Text("Exit"))
	}
	now := time.Now()
	for _, inst := range instances {
		pid := "-"
		if inst.ChildPID > 0 {
			pid = strconv.Itoa(inst.ChildPID)
		} else if inst.WorkerPID > 0 && inst.Status.Active() {
			pid = strconv.Itoa(inst.WorkerPID)
		}
		exit := "-"
		if inst.ExitCode != nil {
			exit = strconv.Itoa(*inst.ExitCode)
		}
		uptime := formatInstanceDuration(inst, now)
		if showProject {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				inst.ShortID, inst.Name, inst.Kind, inst.EffectiveMode(), inst.Status, pid, uptime, exit, inst.ProjectRoot)
		} else {
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				inst.ShortID, inst.Name, inst.Kind, inst.EffectiveMode(), inst.Status, pid, uptime, exit)
		}
	}
	return tw.Flush()
}

func formatInstanceDuration(inst runproc.Instance, now time.Time) string {
	start := inst.CreatedAt
	if inst.StartedAt != nil && !inst.StartedAt.IsZero() {
		start = *inst.StartedAt
	}
	if start.IsZero() {
		return "-"
	}
	end := now
	if inst.FinishedAt != nil && !inst.FinishedAt.IsZero() {
		end = *inst.FinishedAt
	}
	d := end.Sub(start)
	if d < 0 {
		d = 0
	}
	d = d.Round(time.Second)
	return d.String()
}

func newRunLogsCommand() *cobra.Command {
	var tail int
	var follow, all, jsonOut bool
	c := &cobra.Command{
		Use:   "logs <instance>",
		Short: "Inspect or follow logs of a managed process",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if tail < 0 {
				return i18n.Errorf("--tail must be non-negative")
			}
			if follow && jsonOut {
				return i18n.Errorf("--follow cannot be combined with --json")
			}
			projectRoot := ""
			if !all {
				var err error
				projectRoot, err = currentRunProjectRoot()
				if err != nil {
					return err
				}
			}
			mgr := newRunManager(deps.userHomeDir())
			inst, err := resolveRunInstance(cmd, mgr, args[0], projectRoot, all, "--all")
			if err != nil {
				return err
			}
			if inst.IsForeground() || inst.LogPath == "" {
				return i18n.Errorf("instance %q (%s) is running in the foreground; logs are streamed directly to its terminal", inst.Name, inst.ShortID)
			}
			if follow {
				return runproc.FollowLogs(cmd.Context(), inst.LogPath, tail, func() bool {
					latest, getErr := mgr.Get(inst.ID)
					return getErr == nil && latest.Status.Active()
				}, cmd.OutOrStdout())
			}
			lines, err := runproc.ReadTail(inst.LogPath, tail)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeRunJSON(cmd.OutOrStdout(), map[string]any{
					"instance": inst,
					"lines":    lines,
				})
			}
			for _, line := range lines {
				if _, err := fmt.Fprintln(cmd.OutOrStdout(), line); err != nil {
					return err
				}
			}
			return nil
		},
	}
	c.Flags().IntVarP(&tail, "tail", "n", 100, "Number of lines to show from the end of logs; 0 shows all")
	c.Flags().BoolVarP(&follow, "follow", "f", false, "Follow new log output until the process exits")
	c.Flags().BoolVar(&all, "all", false, "Search managed processes across all projects")
	c.Flags().BoolVar(&jsonOut, "json", false, "Output structured JSON")
	return c
}

func newRunStopCommand() *cobra.Command {
	return newRunTerminateCommand("stop", "Gracefully stop managed processes", false)
}

func newRunKillCommand() *cobra.Command {
	return newRunTerminateCommand("kill", "Forcefully terminate managed processes", true)
}

func newRunTerminateCommand(use, short string, force bool) *cobra.Command {
	var all, global, jsonOut bool
	var timeout time.Duration
	c := &cobra.Command{
		Use:   use + " [instance]",
		Short: short,
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if all && len(args) > 0 {
				return i18n.Errorf("--all cannot be combined with an instance identifier")
			}
			if !all && len(args) == 0 {
				return i18n.Errorf("provide an instance identifier or use --all")
			}
			if !force && timeout <= 0 {
				return i18n.Errorf("--timeout must be positive")
			}
			projectRoot := ""
			if !global {
				var err error
				projectRoot, err = currentRunProjectRoot()
				if err != nil {
					return err
				}
			}
			mgr := newRunManager(deps.userHomeDir())
			var targets []runproc.Instance
			if all {
				list, err := mgr.List(projectRoot, global, "running")
				if err != nil {
					return err
				}
				targets = list
			} else {
				inst, err := resolveRunInstance(cmd, mgr, args[0], projectRoot, global, "--global")
				if err != nil {
					return err
				}
				targets = []runproc.Instance{inst}
			}

			updated := make([]runproc.Instance, 0, len(targets))
			for _, inst := range targets {
				var res runproc.Instance
				var err error
				if force {
					res, err = mgr.Kill(cmd.Context(), inst)
				} else {
					res, err = mgr.Stop(cmd.Context(), inst, timeout)
				}
				if err != nil {
					return err
				}
				updated = append(updated, res)
			}

			if jsonOut {
				if !all && len(updated) == 1 {
					return writeRunJSON(cmd.OutOrStdout(), updated[0])
				}
				return writeRunJSON(cmd.OutOrStdout(), updated)
			}
			t := commandTranslator(cmd)
			if len(updated) == 0 {
				_, err := fmt.Fprintln(cmd.OutOrStdout(), t.Text("No active managed processes"))
				return err
			}
			for _, inst := range updated {
				if _, err := fmt.Fprintf(cmd.OutOrStdout(), "%s %s (%s): %s\n", t.Text("Stopped"), inst.Name, inst.ShortID, inst.Status); err != nil {
					return err
				}
			}
			return nil
		},
	}
	c.Flags().BoolVar(&all, "all", false, "Target all active managed processes in the current project")
	c.Flags().BoolVar(&global, "global", false, "Operate across all projects instead of only the current project")
	if !force {
		c.Flags().DurationVar(&timeout, "timeout", process.DefaultGracePeriod, "Graceful shutdown timeout before force killing")
	}
	c.Flags().BoolVar(&jsonOut, "json", false, "Output structured JSON")
	return c
}

func newRunRestartCommand() *cobra.Command {
	var all, jsonOut bool
	var wait string
	c := &cobra.Command{
		Use:   "restart <instance>",
		Short: "Restart a managed process with its saved launch configuration",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			opts := runproc.StartOptions{Replace: true}
			if cmd.Flags().Changed("wait") {
				d, err := time.ParseDuration(strings.TrimSpace(wait))
				if err != nil || d <= 0 {
					return i18n.Errorf("invalid --wait duration %q", wait)
				}
				opts.Wait = true
				opts.WaitTimeout = d
			}
			projectRoot := ""
			if !all {
				var err error
				projectRoot, err = currentRunProjectRoot()
				if err != nil {
					return err
				}
			}
			mgr := newRunManager(deps.userHomeDir())
			inst, err := resolveRunInstance(cmd, mgr, args[0], projectRoot, all, "--all")
			if err != nil {
				return err
			}
			if inst.IsForeground() {
				return i18n.Errorf("cannot restart foreground instance %q (%s); start with --detach to manage restarts", inst.Name, inst.ShortID)
			}
			restarted, err := mgr.Restart(cmd.Context(), inst, opts)
			if err != nil {
				return err
			}
			return writeStartedInstance(cmd, restarted, jsonOut)
		},
	}
	c.Flags().BoolVar(&all, "all", false, "Search managed processes across all projects")
	c.Flags().StringVar(&wait, "wait", "", "Wait until the restarted process enters running state (default 30s)")
	if f := c.Flags().Lookup("wait"); f != nil {
		f.NoOptDefVal = "30s"
	}
	c.Flags().BoolVar(&jsonOut, "json", false, "Output structured JSON")
	return c
}

func newRunPruneCommand() *cobra.Command {
	var all, jsonOut bool
	c := &cobra.Command{
		Use:   "prune",
		Short: "Remove exited managed process records and logs",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			projectRoot := ""
			if !all {
				var err error
				projectRoot, err = currentRunProjectRoot()
				if err != nil {
					return err
				}
			}
			mgr := newRunManager(deps.userHomeDir())
			removed, err := mgr.Prune(projectRoot, all)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeRunJSON(cmd.OutOrStdout(), removed)
			}
			t := commandTranslator(cmd)
			_, err = fmt.Fprintf(cmd.OutOrStdout(), "%s: %d\n", t.Text("Pruned managed processes"), len(removed))
			return err
		},
	}
	c.Flags().BoolVar(&all, "all", false, "Prune exited managed processes across all projects")
	c.Flags().BoolVar(&jsonOut, "json", false, "Output structured JSON")
	return c
}
