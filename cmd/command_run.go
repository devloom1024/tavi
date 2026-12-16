package cmd

import (
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"text/tabwriter"

	"github.com/spf13/cobra"

	"tavi/internal/i18n"
	"tavi/internal/javarun"
	"tavi/internal/process"
	"tavi/internal/runproc"
)

func newCommandRun() *cobra.Command {
	var name string
	var list, dryRun bool
	var detach detachOptions
	command := &cobra.Command{
		Use:   "cmd [-- executable or additional arguments...]",
		Short: "Run configured targets and standalone commands",
		RunE: func(c *cobra.Command, args []string) error {
			dash := c.ArgsLenAtDash()
			if len(args) > 0 && dash != 0 {
				return i18n.Errorf("place command arguments after --")
			}
			if list && (name != "" || dryRun || dash >= 0) {
				return i18n.Errorf("--list cannot be combined with target selection, preview or command arguments")
			}
			startOpts, err := detach.validate(c, list, dryRun)
			if err != nil {
				return err
			}
			dir, err := deps.getwd()
			if err != nil {
				return err
			}
			if name == "" && dash >= 0 {
				if len(args) == 0 {
					return i18n.Errorf("provide an executable after --")
				}
				target := javarun.CommandTarget{Command: args[0], Args: args[1:]}
				if detach.detach {
					return launchDetachedCommandTarget(c, dir, "", target, detach, startOpts)
				}
				return launchCommandTarget(c, dir, "", target, dryRun)
			}
			cfg, err := javarun.LoadCommands(dir, deps.userHomeDir())
			if err != nil {
				return err
			}
			if list {
				return listCommandTargets(c, cfg)
			}
			if name == "" {
				name = cfg.Default
				if name == "" {
					if len(cfg.Targets) != 1 {
						return i18n.Errorf("select a command target with --target or supply an executable after --")
					}
					for key := range cfg.Targets {
						name = key
					}
				}
			}
			target, ok := cfg.Targets[name]
			if !ok {
				return i18n.Errorf("unknown command target %q. Use --list to see available targets", name)
			}
			target.Args = append(slices.Clone(target.Args), args...)
			if detach.detach {
				return launchDetachedCommandTarget(c, cfg.Root, name, target, detach, startOpts)
			}
			return launchCommandTarget(c, cfg.Root, name, target, dryRun)
		},
	}
	command.Flags().StringVar(&name, "target", "", "Select a configured command target")
	command.Flags().BoolVar(&list, "list", false, "List configured command targets")
	command.Flags().BoolVar(&dryRun, "dry-run", false, "Preview the command launch")
	detach.bindFlags(command)
	return command
}

func listCommandTargets(c *cobra.Command, cfg javarun.CommandConfig) error {
	t := commandTranslator(c)
	if len(cfg.Targets) == 0 {
		_, err := fmt.Fprintln(c.OutOrStdout(), t.Text("No configured command targets"))
		return err
	}
	table := tabwriter.NewWriter(c.OutOrStdout(), 0, 0, 2, ' ', 0)
	fmt.Fprintf(table, "%s\t%s\t%s\n", t.Text("Target"), t.Text("Working directory"), t.Text("Source"))
	for _, name := range slices.Sorted(maps.Keys(cfg.Targets)) {
		target := cfg.Targets[name]
		if err := target.Validate(); err != nil {
			return i18n.Errorf("invalid command target %q: %w", name, err)
		}
		source := t.Text("configured")
		if name == cfg.Default {
			source = t.Text("configured (default)")
		}
		fmt.Fprintf(table, "%s\t%s\t%s\n", name, filepath.Clean(target.WorkDir), source)
	}
	return table.Flush()
}

func launchCommandTarget(c *cobra.Command, root, targetName string, target javarun.CommandTarget, dryRun bool) error {
	if err := target.Validate(); err != nil {
		return err
	}
	dir := filepath.Join(root, target.WorkDir)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return i18n.Errorf("command working directory does not exist: %q", dir)
	}
	command, executable, err := process.ForegroundCommand(c.Context(), dir, target.Command, target.Args)
	if err != nil {
		return err
	}
	if dryRun {
		if _, err := fmt.Fprintf(c.OutOrStdout(), "%s: %s\n", commandTranslator(c).Text("Working directory"), dir); err != nil {
			return err
		}
		_, err := fmt.Fprintf(c.OutOrStdout(), "%q %q\n", executable, target.Args)
		return err
	}
	spec := buildCommandLaunchSpec(root, targetName, "", dir, executable, target, command)
	mgr := newRunManager(deps.userHomeDir())
	return mgr.RunForeground(c.Context(), spec, runproc.ForegroundIO{
		Stdin:  c.InOrStdin(),
		Stdout: c.OutOrStdout(),
		Stderr: c.ErrOrStderr(),
	})
}

func launchDetachedCommandTarget(c *cobra.Command, root, targetName string, target javarun.CommandTarget, detach detachOptions, startOpts runproc.StartOptions) error {
	if err := target.Validate(); err != nil {
		return err
	}
	dir := filepath.Join(root, target.WorkDir)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return i18n.Errorf("command working directory does not exist: %q", dir)
	}
	command, executable, err := process.ForegroundCommand(c.Context(), dir, target.Command, target.Args)
	if err != nil {
		return err
	}
	spec := buildCommandLaunchSpec(root, targetName, detach.name, dir, executable, target, command)
	mgr := newRunManager(deps.userHomeDir())
	inst, err := mgr.Start(c.Context(), spec, startOpts)
	if err != nil {
		return err
	}
	return writeStartedInstance(c, inst, detach.jsonOut)
}

func buildCommandLaunchSpec(root, targetName, customName, dir, executable string, target javarun.CommandTarget, command *exec.Cmd) runproc.LaunchSpec {
	instanceName := customName
	if instanceName == "" {
		instanceName = runproc.DeriveName(targetName, target.Command)
	}
	return runproc.LaunchSpec{
		Kind:        runproc.KindCmd,
		Name:        instanceName,
		Target:      targetName,
		ProjectRoot: runproc.ResolveProjectRoot(root, deps.userHomeDir()),
		CommandLine: process.Render(command),
		Cmd: &runproc.CmdLaunchSpec{
			Executable: executable,
			Args:       append([]string(nil), target.Args...),
			WorkDir:    dir,
			Env:        maps.Clone(target.Env),
		},
	}
}
